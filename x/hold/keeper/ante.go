package keeper

import (
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/x/authz"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	govv1 "github.com/cosmos/cosmos-sdk/x/gov/types/v1"

	types "pkg.akt.dev/go/node/hold/v1"
)

// WithdrawAddressDecorator rejects a transaction that changes the withdraw
// address of a pending wallet, directly, inside authz MsgExec, or inside a
// governance proposal, at any depth. A pending wallet's rewards must keep
// going to the wallet itself, where the send restriction redirects them to
// hold. Proposal messages run in gov's EndBlocker, past the ante chain, so
// they are checked when the proposal is submitted. The wasm message filter
// blocks distribution, authz and gov messages from contracts.
type WithdrawAddressDecorator struct {
	keeper Keeper
}

func NewWithdrawAddressDecorator(k Keeper) WithdrawAddressDecorator {
	return WithdrawAddressDecorator{keeper: k}
}

func (d WithdrawAddressDecorator) AnteHandle(ctx sdk.Context, tx sdk.Tx, simulate bool, next sdk.AnteHandler) (sdk.Context, error) {
	if err := d.check(ctx, tx.GetMsgs()); err != nil {
		return ctx, err
	}

	return next(ctx, tx, simulate)
}

func (d WithdrawAddressDecorator) check(ctx sdk.Context, msgs []sdk.Msg) error {
	for _, msg := range msgs {
		switch m := msg.(type) {
		case *distrtypes.MsgSetWithdrawAddress:
			delegator, err := sdk.AccAddressFromBech32(m.DelegatorAddress)
			if err != nil {
				// The message server rejects it.
				continue
			}

			pending, err := d.keeper.IsPending(ctx, delegator)
			if err != nil {
				return err
			}

			if pending {
				return types.ErrPendingWallet.Wrapf("%s cannot change its withdraw address", m.DelegatorAddress)
			}
		case *authz.MsgExec:
			inner, err := m.GetMessages()
			if err != nil {
				return err
			}

			if err := d.check(ctx, inner); err != nil {
				return err
			}
		case *govv1.MsgSubmitProposal:
			inner, err := m.GetMsgs()
			if err != nil {
				return err
			}

			if err := d.check(ctx, inner); err != nil {
				return err
			}
		}
	}

	return nil
}
