package keeper

import (
	"context"
	"errors"

	"cosmossdk.io/collections"
	errorsmod "cosmossdk.io/errors"
	sdk "github.com/cosmos/cosmos-sdk/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	types "pkg.akt.dev/go/node/hold/v1"
)

// IsPending reports whether the staking and distribution payouts of wallet
// are held.
func (k *keeper) IsPending(ctx context.Context, wallet sdk.AccAddress) (bool, error) {
	return k.pendingWallets.Has(ctx, wallet)
}

// AddPendingWallets holds the future staking and distribution payouts of each
// wallet. A wallet already pending is skipped, so later upgrades may list it
// again. A custom withdraw address is cleared, so rewards are paid to the
// wallet itself and redirected to hold.
func (k *keeper) AddPendingWallets(ctx sdk.Context, wallets []sdk.AccAddress) error {
	for _, wallet := range wallets {
		if err := sdk.VerifyAddressFormat(wallet); err != nil {
			return errorsmod.Wrap(err, "pending wallet")
		}

		pending, err := k.pendingWallets.Has(ctx, wallet)
		if err != nil {
			return err
		}

		if pending {
			continue
		}

		if err := k.pendingWallets.Set(ctx, wallet); err != nil {
			return err
		}

		if err := ctx.EventManager().EmitTypedEvent(&types.EventPendingWalletAdded{Wallet: wallet.String()}); err != nil {
			return err
		}

		if err := k.resetWithdrawAddress(ctx, wallet); err != nil {
			return err
		}
	}

	return nil
}

// hasFunds reports whether wallet still has anything that keeps it tracked:
// coins of any denom, a delegation, an unbonding entry, or a validator it
// operates, which keeps earning commission.
func (k *keeper) hasFunds(ctx context.Context, wallet sdk.AccAddress) (bool, error) {
	// Bank stores no zero balances, so the first coin settles it; reading
	// every denom would cost more for wallets holding many.
	holdsCoins := false
	k.bank.IterateAccountBalances(ctx, wallet, func(coin sdk.Coin) bool {
		holdsCoins = !coin.IsZero()
		return holdsCoins
	})

	if holdsCoins {
		return true, nil
	}

	delegations, err := k.staking.GetDelegatorDelegations(ctx, wallet, 1)
	if err != nil {
		return false, err
	}

	if len(delegations) > 0 {
		return true, nil
	}

	unbonding, err := k.staking.GetUnbondingDelegations(ctx, wallet, 1)
	if err != nil {
		return false, err
	}

	if len(unbonding) > 0 {
		return true, nil
	}

	_, err = k.staking.GetValidator(ctx, sdk.ValAddress(wallet))
	if errors.Is(err, stakingtypes.ErrNoValidatorFound) {
		return false, nil
	}

	return err == nil, err
}

// resetWithdrawAddress clears a pending wallet's custom withdraw address, so
// distribution pays its rewards and commission to the wallet itself, where the
// send restriction redirects them to hold.
func (k *keeper) resetWithdrawAddress(ctx sdk.Context, wallet sdk.AccAddress) error {
	withdraw, err := k.distr.GetDelegatorWithdrawAddr(ctx, wallet)
	if err != nil {
		return err
	}

	if withdraw.Equals(wallet) {
		return nil
	}

	if err := k.distr.DeleteDelegatorWithdrawAddr(ctx, wallet, withdraw); err != nil {
		return err
	}

	return ctx.EventManager().EmitTypedEvent(&types.EventWithdrawAddressReset{
		Wallet:   wallet.String(),
		Previous: withdraw.String(),
	})
}

// GetBalance returns the coins held for wallet, empty when nothing is held.
func (k *keeper) GetBalance(ctx context.Context, wallet sdk.AccAddress) (sdk.Coins, error) {
	held, err := k.balances.Get(ctx, wallet)
	if errors.Is(err, collections.ErrNotFound) {
		return sdk.NewCoins(), nil
	}

	return held, err
}

// recordHeld adds amt to the coins held for wallet. The caller has already
// moved amt into the hold module account.
func (k *keeper) recordHeld(ctx sdk.Context, wallet sdk.AccAddress, amt sdk.Coins, source types.Source) error {
	held, err := k.GetBalance(ctx, wallet)
	if err != nil {
		return err
	}

	if err := k.balances.Set(ctx, wallet, held.Add(amt...)); err != nil {
		return err
	}

	return ctx.EventManager().EmitTypedEvent(&types.EventFundsHeld{
		Wallet: wallet.String(),
		Amount: amt,
		Source: source,
	})
}
