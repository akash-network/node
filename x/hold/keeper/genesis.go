package keeper

import (
	"fmt"

	sdk "github.com/cosmos/cosmos-sdk/types"

	types "pkg.akt.dev/go/node/hold/v1"
)

// InitGenesis stores the params, the frozen wallets (listed as
// pending_wallets) and the held balances, and creates the hold module account.
func (k *keeper) InitGenesis(ctx sdk.Context, data *types.GenesisState) error {
	if err := data.Validate(); err != nil {
		return err
	}

	if err := k.SetParams(ctx, data.Params); err != nil {
		return err
	}

	for _, wallet := range data.PendingWallets {
		addr, err := sdk.AccAddressFromBech32(wallet)
		if err != nil {
			return err
		}

		if err := k.frozenWallets.Set(ctx, addr); err != nil {
			return err
		}

		// Distribution imports its genesis first; a custom withdraw address
		// there would let the wallet's rewards bypass the send restriction.
		if err := k.resetWithdrawAddress(ctx, addr); err != nil {
			return err
		}
	}

	recorded := sdk.NewCoins()
	for _, balance := range data.Balances {
		addr, err := sdk.AccAddressFromBech32(balance.Address)
		if err != nil {
			return err
		}

		if err := k.balances.Set(ctx, addr, balance.Coins); err != nil {
			return err
		}

		recorded = recorded.Add(balance.Coins...)
	}

	// Redirected payouts need a module account at the hold address. Without
	// one, the bank keeper creates a plain account there on the first payout
	// and the next sweep into the module panics.
	if k.accounts.GetModuleAccount(ctx, types.ModuleName) == nil {
		return fmt.Errorf("%s module account is not registered", types.ModuleName)
	}

	// Bank genesis runs first. The recorded balances are claims on the module
	// account and must be backed by it. Unrecorded coins there, such as dust
	// sent to the address before the upgrade, are allowed.
	if held := k.bank.GetAllBalances(ctx, k.address); !held.IsAllGTE(recorded) {
		return types.ErrInvalidGenesis.Wrapf("%s module account holds %s, less than the %s recorded", types.ModuleName, held, recorded)
	}

	return nil
}

// ExportGenesis returns the params, the frozen wallets (as pending_wallets)
// and the held balances in key order.
func (k *keeper) ExportGenesis(ctx sdk.Context) (*types.GenesisState, error) {
	params, err := k.GetParams(ctx)
	if err != nil {
		return nil, err
	}

	g := &types.GenesisState{
		Params:         params,
		PendingWallets: []string{},
		Balances:       []types.Balance{},
	}

	err = k.frozenWallets.Walk(ctx, nil, func(wallet sdk.AccAddress) (bool, error) {
		g.PendingWallets = append(g.PendingWallets, wallet.String())
		return false, nil
	})
	if err != nil {
		return nil, err
	}

	err = k.balances.Walk(ctx, nil, func(wallet sdk.AccAddress, coins sdk.Coins) (bool, error) {
		g.Balances = append(g.Balances, types.Balance{Address: wallet.String(), Coins: coins})
		return false, nil
	})
	if err != nil {
		return nil, err
	}

	return g, nil
}
