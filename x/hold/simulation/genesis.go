package simulation

import (
	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
	simtypes "github.com/cosmos/cosmos-sdk/types/simulation"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"

	types "pkg.akt.dev/go/node/hold/v1"
)

const (
	// maxPendingWallets caps the pending wallets a simulated genesis lists.
	maxPendingWallets = 10
	// maxUntrackedBalances caps the held balances of wallets no longer
	// pending.
	maxUntrackedBalances = 3
)

// RandomizedGenState generates a hold genesis with default params, up to
// maxPendingWallets pending wallets, held balances for about half of them,
// and up to maxUntrackedBalances held balances of wallets no longer pending:
// a wallet v2.3.0 stopped tracking keeps its held balance.
//
// All of these are fresh addresses, never simulation accounts: hold rejects a
// pending wallet's withdraw address change, and the simulator stops on any
// rejected transaction, so no simulated transaction may come from one.
//
// A held balance must be backed by coins in the hold module account, so the
// coins are added to that account in bank's genesis, with bank's supply raised
// to match. Bank's genesis must be generated first: generated after hold's,
// it would replace that funding and the chain would fail to start. Without a
// bank genesis at all, no balance is recorded.
func RandomizedGenState(simState *module.SimulationState) {
	r := simState.Rand
	genesis := types.DefaultGenesisState()

	for _, account := range simtypes.RandomAccounts(r, r.Intn(maxPendingWallets+1)) {
		genesis.PendingWallets = append(genesis.PendingWallets, account.Address.String())
	}

	if raw, ok := simState.GenState[banktypes.ModuleName]; ok {
		var bank banktypes.GenesisState
		simState.Cdc.MustUnmarshalJSON(raw, &bank)

		held := sdk.NewCoins()
		hold := func(wallet string) {
			coins := sdk.NewCoins(sdk.NewCoin(simState.BondDenom, sdkmath.NewInt(1+r.Int63n(1_000_000))))
			genesis.Balances = append(genesis.Balances, types.Balance{Address: wallet, Coins: coins})
			held = held.Add(coins...)
		}

		for _, wallet := range genesis.PendingWallets {
			if r.Intn(2) == 1 {
				hold(wallet)
			}
		}

		for _, account := range simtypes.RandomAccounts(r, r.Intn(maxUntrackedBalances+1)) {
			hold(account.Address.String())
		}

		if !held.IsZero() {
			fundHoldAccount(&bank, held)
			simState.GenState[banktypes.ModuleName] = simState.Cdc.MustMarshalJSON(&bank)
		}
	}

	simState.GenState[types.ModuleName] = simState.Cdc.MustMarshalJSON(genesis)
}

// fundHoldAccount adds coins to the hold module account's balance in bank's
// genesis, and to bank's supply when bank states one.
func fundHoldAccount(bank *banktypes.GenesisState, coins sdk.Coins) {
	address := authtypes.NewModuleAddress(types.ModuleName).String()

	funded := false
	for i := range bank.Balances {
		if bank.Balances[i].Address == address {
			bank.Balances[i].Coins = bank.Balances[i].Coins.Add(coins...)
			funded = true

			break
		}
	}

	if !funded {
		bank.Balances = append(bank.Balances, banktypes.Balance{Address: address, Coins: coins})
	}

	if !bank.Supply.Empty() {
		bank.Supply = bank.Supply.Add(coins...)
	}
}
