package keeper

import (
	"context"
	"fmt"

	sdk "github.com/cosmos/cosmos-sdk/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	types "pkg.akt.dev/go/node/hold/v1"
)

// EndBlocker moves the coins staking paid out for completed unbondings of
// frozen wallets into the hold module account. It runs right after staking's
// EndBlocker and reads the complete_unbonding events staking emitted on the
// EndBlock event manager the module manager shares between modules.
//
// It always returns nil, because an EndBlock error halts the chain. A failure
// leaves the coins in the wallet, is logged and is emitted as EventHoldFailed.
//
// It never unfreezes a wallet, however little the wallet has left: a freeze
// is permanent.
func (k *keeper) EndBlocker(ctx context.Context) error {
	sctx := sdk.UnwrapSDKContext(ctx)

	// Snapshot first: each sweep appends its own events.
	events := sctx.EventManager().Events()
	for _, event := range events {
		if event.Type != stakingtypes.EventTypeCompleteUnbonding {
			continue
		}

		k.captureUnbonding(sctx, event)
	}

	return nil
}

// captureUnbonding sweeps one complete_unbonding event. A failure is emitted
// as EventHoldFailed.
func (k *keeper) captureUnbonding(ctx sdk.Context, event sdk.Event) {
	if wallet, coins, err := k.tryCapture(ctx, event); err != nil {
		k.holdFailed(ctx, wallet, coins, err.Error())
	}
}

// tryCapture sweeps one complete_unbonding event. For the failure report it
// returns the delegator as staking reported it and the coins once parsed. A
// panic anywhere in it, store lookups included, becomes an error, so it cannot
// halt the chain; a sweep cut short never writes its cache.
func (k *keeper) tryCapture(ctx sdk.Context, event sdk.Event) (wallet string, coins sdk.Coins, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()

	delegator, hasDelegator := event.GetAttribute(stakingtypes.AttributeKeyDelegator)
	wallet = delegator.Value
	if !hasDelegator {
		return wallet, nil, fmt.Errorf("malformed %s event: missing delegator", event.Type)
	}

	addr, err := sdk.AccAddressFromBech32(wallet)
	if err != nil {
		return wallet, nil, fmt.Errorf("parse delegator: %w", err)
	}

	pending, err := k.frozenWallets.Has(ctx, addr)
	if err != nil {
		return wallet, nil, err
	}

	amount, hasAmount := event.GetAttribute(sdk.AttributeKeyAmount)
	if !hasAmount {
		return wallet, nil, fmt.Errorf("malformed %s event: missing amount", event.Type)
	}

	if !pending {
		return wallet, nil, nil
	}

	coins, err = sdk.ParseCoinsNormalized(amount.Value)
	if err != nil {
		return wallet, nil, fmt.Errorf("parse amount %q: %w", amount.Value, err)
	}

	if coins.IsZero() {
		return wallet, nil, nil
	}

	return wallet, coins, k.sweep(ctx, addr, coins)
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
