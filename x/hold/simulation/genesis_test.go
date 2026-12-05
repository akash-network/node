package simulation_test

import (
	"encoding/json"
	"math/rand"
	"slices"
	"testing"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
	simtypes "github.com/cosmos/cosmos-sdk/types/simulation"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	"github.com/stretchr/testify/require"

	types "pkg.akt.dev/go/node/hold/v1"
	"pkg.akt.dev/go/sdkutil"

	"pkg.akt.dev/node/v2/x/hold/simulation"
)

var holdAddress = authtypes.NewModuleAddress(types.ModuleName).String()

// simState returns a simulation state bonding denom, with five accounts
// funded in it and, unless bank is nil, a bank genesis holding their funds
// plus the given balances, as bank's own simulation generates before hold's.
func simState(seed int64, denom string, bank []banktypes.Balance) *module.SimulationState {
	cdc := sdkutil.MakeEncodingConfig().Codec
	r := rand.New(rand.NewSource(seed)) //nolint:gosec
	state := &module.SimulationState{
		Cdc:          cdc,
		Rand:         r,
		GenState:     make(map[string]json.RawMessage),
		Accounts:     simtypes.RandomAccounts(r, 5),
		InitialStake: sdkmath.NewInt(1_000_000),
		BondDenom:    denom,
	}

	if bank == nil {
		return state
	}

	genesis := banktypes.DefaultGenesisState()
	genesis.Balances = bank
	for _, account := range state.Accounts {
		coins := sdk.NewCoins(sdk.NewCoin(state.BondDenom, state.InitialStake))
		genesis.Balances = append(genesis.Balances, banktypes.Balance{Address: account.Address.String(), Coins: coins})
	}

	for _, balance := range genesis.Balances {
		genesis.Supply = genesis.Supply.Add(balance.Coins...)
	}

	state.GenState[banktypes.ModuleName] = cdc.MustMarshalJSON(genesis)

	return state
}

func holdGenesis(t *testing.T, state *module.SimulationState) types.GenesisState {
	t.Helper()

	var hold types.GenesisState
	require.Contains(t, state.GenState, types.ModuleName)
	state.Cdc.MustUnmarshalJSON(state.GenState[types.ModuleName], &hold)
	require.NoError(t, hold.Validate())
	require.Equal(t, types.DefaultParams(), hold.Params)

	return hold
}

func bankGenesis(t *testing.T, state *module.SimulationState) banktypes.GenesisState {
	t.Helper()

	var bank banktypes.GenesisState
	require.Contains(t, state.GenState, banktypes.ModuleName)
	state.Cdc.MustUnmarshalJSON(state.GenState[banktypes.ModuleName], &bank)
	require.NoError(t, bank.Validate())

	return bank
}

func balanceOf(bank banktypes.GenesisState, address string) sdk.Coins {
	for _, balance := range bank.Balances {
		if balance.Address == address {
			return balance.Coins
		}
	}

	return sdk.NewCoins()
}

// Pending wallets and held balances belong to fresh addresses, never
// simulation accounts. Some balances belong to wallets no longer pending, as
// after v2.3.0 stopped tracking a drained wallet. Each balance is in the bond
// denom and is backed by coins in the hold module account, with bank's supply
// raised by the same amount.
func TestRandomizedGenState(t *testing.T) {
	cases := []struct {
		name     string
		denom    string
		existing sdk.Coins
	}{
		{name: "unfunded hold account", denom: sdkutil.DenomUakt, existing: sdk.NewCoins()},
		{name: "funded hold account", denom: sdkutil.DenomUakt, existing: sdk.NewCoins(sdk.NewInt64Coin(sdkutil.DenomUakt, 7))},
		{name: "other bond denom", denom: "stake", existing: sdk.NewCoins(sdk.NewInt64Coin(sdkutil.DenomUakt, 7))},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prior := []banktypes.Balance{}
			if !tc.existing.IsZero() {
				prior = append(prior, banktypes.Balance{Address: holdAddress, Coins: tc.existing})
			}

			sawWallets, sawBalances, sawUntracked := false, false, false
			for seed := range int64(20) {
				state := simState(seed, tc.denom, prior)
				before := bankGenesis(t, state)

				simulation.RandomizedGenState(state)
				hold, after := holdGenesis(t, state), bankGenesis(t, state)

				var accounts []string
				for _, account := range state.Accounts {
					accounts = append(accounts, account.Address.String())
					require.NotContains(t, hold.PendingWallets, account.Address.String())
				}

				held := sdk.NewCoins()
				for _, balance := range hold.Balances {
					require.NotContains(t, accounts, balance.Address)
					require.Equal(t, []string{tc.denom}, balance.Coins.Denoms())
					held = held.Add(balance.Coins...)
					sawUntracked = sawUntracked || !slices.Contains(hold.PendingWallets, balance.Address)
				}

				require.Equal(t, tc.existing.Add(held...), balanceOf(after, holdAddress))
				require.Equal(t, before.Supply.Add(held...), after.Supply)

				sawWallets = sawWallets || len(hold.PendingWallets) > 0
				sawBalances = sawBalances || len(hold.Balances) > 0
			}

			require.True(t, sawWallets, "no seed generated pending wallets")
			require.True(t, sawBalances, "no seed generated held balances")
			require.True(t, sawUntracked, "no seed generated a held balance for a wallet no longer pending")
		})
	}
}

// Without bank's genesis nothing can back a held balance, so none is
// recorded and no bank genesis is invented.
func TestRandomizedGenStateWithoutBank(t *testing.T) {
	sawWallets := false
	for seed := range int64(20) {
		state := simState(seed, sdkutil.DenomUakt, nil)

		simulation.RandomizedGenState(state)
		hold := holdGenesis(t, state)

		require.Empty(t, hold.Balances)
		require.NotContains(t, state.GenState, banktypes.ModuleName)
		sawWallets = sawWallets || len(hold.PendingWallets) > 0
	}

	require.True(t, sawWallets, "no seed generated pending wallets")
}

// A bank genesis that leaves its supply to be computed at InitGenesis keeps it
// empty; bank then counts the hold account's coins itself.
func TestRandomizedGenStateWithoutStatedSupply(t *testing.T) {
	sawBalances := false
	for seed := range int64(20) {
		state := simState(seed, sdkutil.DenomUakt, []banktypes.Balance{})
		bank := bankGenesis(t, state)
		bank.Supply = nil
		state.GenState[banktypes.ModuleName] = state.Cdc.MustMarshalJSON(&bank)

		simulation.RandomizedGenState(state)
		hold, after := holdGenesis(t, state), bankGenesis(t, state)

		held := sdk.NewCoins()
		for _, balance := range hold.Balances {
			held = held.Add(balance.Coins...)
		}

		require.Empty(t, after.Supply)
		require.Equal(t, held, balanceOf(after, holdAddress))
		sawBalances = sawBalances || len(hold.Balances) > 0
	}

	require.True(t, sawBalances, "no seed generated held balances")
}

// The same seed gives the same hold and bank genesis.
func TestRandomizedGenStateIsDeterministic(t *testing.T) {
	first, second := simState(7, sdkutil.DenomUakt, []banktypes.Balance{}), simState(7, sdkutil.DenomUakt, []banktypes.Balance{})

	simulation.RandomizedGenState(first)
	simulation.RandomizedGenState(second)

	require.NotEmpty(t, holdGenesis(t, first).Balances, "seed 7 must generate held balances, or the comparison skips them and their bank funding")
	require.Equal(t, first.GenState, second.GenState)
}
