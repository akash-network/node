package keeper

import (
	"context"
	"errors"

	"cosmossdk.io/collections"
	errorsmod "cosmossdk.io/errors"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"

	types "pkg.akt.dev/go/node/hold/v1"
)

// IsFrozen reports whether wallet is frozen: it may sign, and pay fees for,
// only the allowed messages, the send restriction keeps transfers out of it,
// and its staking and distribution payouts are held.
func (k *keeper) IsFrozen(ctx context.Context, wallet sdk.AccAddress) (bool, error) {
	return k.frozenWallets.Has(ctx, wallet)
}

// FreezeWallet freezes wallet for MsgFreeze. It rejects a wallet already
// frozen, and one without an account that can sign, so a passed proposal
// naming gov fails instead of freezing it.
func (k *keeper) FreezeWallet(ctx sdk.Context, wallet sdk.AccAddress) error {
	if err := sdk.VerifyAddressFormat(wallet); err != nil {
		return errorsmod.Wrap(err, "frozen wallet")
	}

	frozen, err := k.frozenWallets.Has(ctx, wallet)
	if err != nil {
		return err
	}

	if frozen {
		return types.ErrFrozenWallet.Wrapf("%s is already frozen", wallet)
	}

	if !k.canSign(ctx, wallet) {
		return sdkerrors.ErrInvalidRequest.Wrapf("%s is not an account that can sign", wallet)
	}

	return k.freeze(ctx, wallet)
}

// FreezeWallets freezes each wallet for upgrade handlers. A wallet already
// frozen is skipped, so later upgrades may list it again. Listed wallets may
// never have signed, so they need no account that can sign.
func (k *keeper) FreezeWallets(ctx sdk.Context, wallets []sdk.AccAddress) error {
	for _, wallet := range wallets {
		if err := sdk.VerifyAddressFormat(wallet); err != nil {
			return errorsmod.Wrap(err, "frozen wallet")
		}

		frozen, err := k.frozenWallets.Has(ctx, wallet)
		if err != nil {
			return err
		}

		if frozen {
			continue
		}

		if err := k.freeze(ctx, wallet); err != nil {
			return err
		}
	}

	return nil
}

// canSign reports whether wallet's account can sign a transaction: it exists,
// is not a module account, and has a public key. The ante handler sets a
// signer's public key before its messages run.
func (k *keeper) canSign(ctx context.Context, wallet sdk.AccAddress) bool {
	acc := k.accounts.GetAccount(ctx, wallet)
	if acc == nil {
		return false
	}

	if _, ok := acc.(sdk.ModuleAccountI); ok {
		return false
	}

	return acc.GetPubKey() != nil
}

// freeze holds the future staking and distribution payouts of wallet. A
// custom withdraw address is cleared, so rewards are paid to the wallet itself
// and redirected to hold.
func (k *keeper) freeze(ctx sdk.Context, wallet sdk.AccAddress) error {
	if err := k.frozenWallets.Set(ctx, wallet); err != nil {
		return err
	}

	if err := ctx.EventManager().EmitTypedEvent(&types.EventPendingWalletAdded{Wallet: wallet.String()}); err != nil {
		return err
	}

	return k.resetWithdrawAddress(ctx, wallet)
}

// resetWithdrawAddress clears a frozen wallet's custom withdraw address, so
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
