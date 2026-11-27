package keeper

import (
	"context"
	"fmt"

	sdk "github.com/cosmos/cosmos-sdk/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	types "pkg.akt.dev/go/node/hold/v1"
)

// EndBlocker moves the coins staking paid out for completed unbondings of
// pending wallets into the hold module account. It runs right after staking's
// EndBlocker and reads the complete_unbonding events staking emitted on the
// EndBlock event manager the module manager shares between modules.
//
// It always returns nil, because an EndBlock error halts the chain. A failure
// leaves the coins in the wallet, is logged and is emitted as EventHoldFailed.
//
// Once every event is handled, each pending wallet the events named whose
// sweeps all succeeded is untracked if it holds no coins and has nothing left
// in staking.
func (k *keeper) EndBlocker(ctx context.Context) error {
	sctx := sdk.UnwrapSDKContext(ctx)

	// The pending wallets the events name, in first-seen order, and those
	// with a failed sweep.
	var named []sdk.AccAddress
	seen := make(map[string]bool)
	failed := make(map[string]bool)

	// Snapshot first: each sweep appends its own events.
	events := sctx.EventManager().Events()
	for _, event := range events {
		if event.Type != stakingtypes.EventTypeCompleteUnbonding {
			continue
		}

		wallet, pending, ok := k.captureUnbonding(sctx, event)
		if wallet == nil {
			continue
		}

		// A failure counts against the wallet even when it struck before its
		// pending status was known.
		if !ok {
			failed[string(wallet)] = true
		}

		if pending && !seen[string(wallet)] {
			seen[string(wallet)] = true
			named = append(named, wallet)
		}
	}

	// Staking completes all of a wallet's mature unbondings before hold runs,
	// and each of them must be swept before the wallet is untracked. Check
	// each wallet once, after every event is handled.
	for _, wallet := range named {
		if !failed[string(wallet)] {
			k.untrackIfDrained(sctx, wallet)
		}
	}

	return nil
}

// captureUnbonding sweeps one complete_unbonding event. It returns the
// delegator's address once parsed, whether that wallet is pending, and
// whether the event was handled without failure. A failure is emitted as
// EventHoldFailed.
func (k *keeper) captureUnbonding(ctx sdk.Context, event sdk.Event) (sdk.AccAddress, bool, bool) {
	addr, pending, wallet, coins, err := k.tryCapture(ctx, event)
	if err != nil {
		k.holdFailed(ctx, wallet, coins, err.Error())
		return addr, pending, false
	}

	return addr, pending, true
}

// tryCapture sweeps one complete_unbonding event. It returns the delegator's
// address once parsed and whether it is pending, and for the failure report
// the delegator as staking reported it and the coins once parsed. A panic
// anywhere in it, store lookups included, becomes an error, so it cannot halt
// the chain; a sweep cut short never writes its cache.
func (k *keeper) tryCapture(ctx sdk.Context, event sdk.Event) (addr sdk.AccAddress, pending bool, wallet string, coins sdk.Coins, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()

	delegator, hasDelegator := event.GetAttribute(stakingtypes.AttributeKeyDelegator)
	wallet = delegator.Value
	if !hasDelegator {
		return nil, false, wallet, nil, fmt.Errorf("malformed %s event: missing delegator", event.Type)
	}

	parsed, err := sdk.AccAddressFromBech32(wallet)
	if err != nil {
		return nil, false, wallet, nil, fmt.Errorf("parse delegator: %w", err)
	}

	addr = parsed

	pending, err = k.pendingWallets.Has(ctx, addr)
	if err != nil {
		return addr, false, wallet, nil, err
	}

	amount, hasAmount := event.GetAttribute(sdk.AttributeKeyAmount)
	if !hasAmount {
		return addr, pending, wallet, nil, fmt.Errorf("malformed %s event: missing amount", event.Type)
	}

	if !pending {
		return addr, false, wallet, nil, nil
	}

	coins, err = sdk.ParseCoinsNormalized(amount.Value)
	if err != nil {
		return addr, true, wallet, nil, fmt.Errorf("parse amount %q: %w", amount.Value, err)
	}

	if coins.IsZero() {
		return addr, true, wallet, nil, nil
	}

	return addr, true, wallet, coins, k.sweep(ctx, addr, coins)
}

// untrackIfDrained stops tracking wallet once it holds no coins and has
// nothing left in staking. Its held balance stays recorded. An error or panic
// keeps it tracked and is logged; it never halts the chain.
func (k *keeper) untrackIfDrained(ctx sdk.Context, wallet sdk.AccAddress) {
	if err := k.tryUntrack(ctx, wallet); err != nil {
		k.Logger(ctx).Error("failed to check whether a pending wallet has funds left", "wallet", wallet.String(), "error", err)
	}
}

func (k *keeper) tryUntrack(ctx sdk.Context, wallet sdk.AccAddress) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()

	funded, err := k.hasFunds(ctx, wallet)
	if err != nil || funded {
		return err
	}

	return k.pendingWallets.Remove(ctx, wallet)
}

// sweep moves coins from wallet into the hold module account and records them,
// all or nothing: changes stay in a cache that is written only on success.
func (k *keeper) sweep(ctx sdk.Context, wallet sdk.AccAddress, coins sdk.Coins) error {
	cache, write := ctx.CacheContext()

	if err := k.bank.SendCoinsFromAccountToModule(cache, wallet, types.ModuleName, coins); err != nil {
		return err
	}

	if err := k.recordHeld(cache, wallet, coins, types.SourceUnbonding); err != nil {
		return err
	}

	write()

	return nil
}

func (k *keeper) holdFailed(ctx sdk.Context, wallet string, coins sdk.Coins, reason string) {
	k.Logger(ctx).Error("failed to hold unbonded coins", "wallet", wallet, "amount", coins.String(), "reason", reason)

	err := ctx.EventManager().EmitTypedEvent(&types.EventHoldFailed{
		Wallet: wallet,
		Amount: coins,
		Reason: reason,
	})
	if err != nil {
		k.Logger(ctx).Error("failed to emit hold failure event", "error", err)
	}
}
