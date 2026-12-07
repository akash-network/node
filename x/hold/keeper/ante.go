package keeper

import (
	storetypes "cosmossdk.io/store/types"
	"github.com/cosmos/cosmos-sdk/codec"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/x/authz"
	govv1 "github.com/cosmos/cosmos-sdk/x/gov/types/v1"

	types "pkg.akt.dev/go/node/hold/v1"
)

// FreezeDecorator rejects a transaction with ErrFrozenWallet when a frozen
// wallet does something the allowed_msgs param does not list:
//
//   - It signs a message whose type URL is not listed, directly or at any
//     depth inside authz MsgExec and gov MsgSubmitProposal. Inner messages
//     are checked whether or not their container is listed, and a
//     container's own signer counts too, so a frozen grantee or proposer is
//     rejected unless the container is listed.
//   - It pays or grants the fees of a transaction with a top-level message
//     that is not listed.
//
// A wallet that a MsgFreeze in the transaction names, at any depth, counts as
// frozen throughout the transaction: before and after that MsgFreeze, at any
// depth, inside proposals too. Otherwise the transaction could follow the
// freeze, which clears the wallet's withdraw address, with a message that sets
// a new one. Only the wallet's own MsgFreeze is exempt: the wallet may sign
// it, and pay or grant the fees of a transaction holding it beside allowed
// messages. A wallet already frozen is not exempt, so its MsgFreeze is
// rejected before the fee is deducted.
//
// Proposal messages run in gov's EndBlocker, past the ante chain, so they are
// checked when the proposal is submitted. The wasm message filter blocks
// distribution, authz and gov messages from contracts, so a contract cannot
// act for a frozen wallet through authz or gov.
//
// It runs on every transaction, so its lookups charge no gas: each signer, fee
// payer and fee granter is looked up in the frozen set once, and the params
// are read only once a frozen wallet turns up, or a wallet the transaction
// freezes does more than freeze itself. Ordinary transactions pay nothing
// extra.
type FreezeDecorator struct {
	keeper Keeper
	cdc    codec.Codec
}

func NewFreezeDecorator(k Keeper, cdc codec.Codec) FreezeDecorator {
	return FreezeDecorator{keeper: k, cdc: cdc}
}

func (d FreezeDecorator) AnteHandle(ctx sdk.Context, tx sdk.Tx, simulate bool, next sdk.AnteHandler) (sdk.Context, error) {
	c := &freezeCheck{
		keeper:   d.keeper,
		cdc:      d.cdc,
		ctx:      ctx.WithGasMeter(storetypes.NewInfiniteGasMeter()),
		frozen:   make(map[string]bool),
		freezing: make(map[string]bool),
	}

	if err := c.collectFreezes(tx.GetMsgs()); err != nil {
		return ctx, err
	}

	if err := c.checkSigners(tx.GetMsgs()); err != nil {
		return ctx, err
	}

	if err := c.checkFees(tx); err != nil {
		return ctx, err
	}

	return next(ctx, tx, simulate)
}

// freezeCheck checks one transaction. Its lookups run on ctx, which charges
// no gas. It keeps the stored frozen status of each address it has looked up,
// the wallets the transaction freezes, and the allowed type URLs once it has
// read them.
type freezeCheck struct {
	keeper   Keeper
	cdc      codec.Codec
	ctx      sdk.Context
	frozen   map[string]bool
	freezing map[string]bool
	allowed  map[string]bool
}

// walk calls fn on each message of msgs and, depth first, on the messages
// each one carries for later execution.
func walk(msgs []sdk.Msg, fn func(sdk.Msg) error) error {
	for _, msg := range msgs {
		if err := fn(msg); err != nil {
			return err
		}

		inner, err := innerMsgs(msg)
		if err != nil {
			return err
		}

		if err := walk(inner, fn); err != nil {
			return err
		}
	}

	return nil
}

// collectFreezes records the wallets that a MsgFreeze in msgs names, at any
// depth.
func (c *freezeCheck) collectFreezes(msgs []sdk.Msg) error {
	return walk(msgs, func(msg sdk.Msg) error {
		freeze, ok := msg.(*types.MsgFreeze)
		if !ok {
			return nil
		}

		wallet, err := sdk.AccAddressFromBech32(freeze.Address)
		if err != nil {
			return err
		}

		c.freezing[string(wallet)] = true

		return nil
	})
}

// checkSigners rejects msgs if a frozen wallet, or one the transaction
// freezes, signs one that is not allowed, as check decides. It walks into
// every MsgExec and MsgSubmitProposal.
func (c *freezeCheck) checkSigners(msgs []sdk.Msg) error {
	return walk(msgs, func(msg sdk.Msg) error {
		signers, _, err := c.cdc.GetMsgV1Signers(msg)
		if err != nil {
			return err
		}

		for _, signer := range signers {
			if err := c.check(signer, msg, "sign"); err != nil {
				return err
			}
		}

		return nil
	})
}

// innerMsgs returns the messages that msg carries for later execution: those
// of an authz MsgExec or a gov MsgSubmitProposal.
func innerMsgs(msg sdk.Msg) ([]sdk.Msg, error) {
	switch m := msg.(type) {
	case *authz.MsgExec:
		return m.GetMessages()
	case *govv1.MsgSubmitProposal:
		return m.GetMsgs()
	default:
		return nil, nil
	}
}

// checkFees rejects tx if a frozen wallet, or one the transaction freezes,
// pays or grants its fees and one of its top-level messages is not allowed,
// as check decides.
func (c *freezeCheck) checkFees(tx sdk.Tx) error {
	feeTx, ok := tx.(sdk.FeeTx)
	if !ok {
		return nil
	}

	payers := []struct {
		addr   sdk.AccAddress
		action string
	}{
		{addr: feeTx.FeePayer(), action: "pay the fees of"},
		{addr: feeTx.FeeGranter(), action: "grant the fees of"},
	}

	for _, payer := range payers {
		if payer.addr.Empty() {
			continue
		}

		for _, msg := range tx.GetMsgs() {
			if err := c.check(payer.addr, msg, payer.action); err != nil {
				return err
			}
		}
	}

	return nil
}

// check returns ErrFrozenWallet, naming addr, action and msg's type URL, if
// addr is frozen, or the transaction freezes it, and msg is not allowed. A
// wallet the transaction freezes, not frozen yet, is exempt for its own
// MsgFreeze.
func (c *freezeCheck) check(addr sdk.AccAddress, msg sdk.Msg, action string) error {
	frozen, err := c.isFrozen(addr)
	if err != nil {
		return err
	}

	if !frozen {
		if !c.freezing[string(addr)] || freezes(msg, addr) {
			return nil
		}
	}

	url := sdk.MsgTypeURL(msg)

	allowed, err := c.isAllowed(url)
	if err != nil {
		return err
	}

	if allowed {
		return nil
	}

	if !frozen {
		return types.ErrFrozenWallet.Wrapf("%s cannot %s %s in the transaction that freezes it", addr, action, url)
	}

	return types.ErrFrozenWallet.Wrapf("%s cannot %s %s", addr, action, url)
}

// freezes reports whether msg is a MsgFreeze of wallet.
func freezes(msg sdk.Msg, wallet sdk.AccAddress) bool {
	freeze, ok := msg.(*types.MsgFreeze)
	if !ok {
		return false
	}

	addr, err := sdk.AccAddressFromBech32(freeze.Address)

	return err == nil && addr.Equals(wallet)
}

func (c *freezeCheck) isFrozen(addr sdk.AccAddress) (bool, error) {
	if frozen, ok := c.frozen[string(addr)]; ok {
		return frozen, nil
	}

	frozen, err := c.keeper.IsFrozen(c.ctx, addr)
	if err != nil {
		return false, err
	}

	c.frozen[string(addr)] = frozen

	return frozen, nil
}

// isAllowed reads the params on its first call, which comes only once a
// frozen wallet has turned up, or a wallet the transaction freezes does more
// than freeze itself.
func (c *freezeCheck) isAllowed(url string) (bool, error) {
	if c.allowed == nil {
		params, err := c.keeper.GetParams(c.ctx)
		if err != nil {
			return false, err
		}

		c.allowed = make(map[string]bool, len(params.AllowedMsgs))
		for _, msg := range params.AllowedMsgs {
			c.allowed[msg] = true
		}
	}

	return c.allowed[url], nil
}
