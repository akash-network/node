package keeper

import (
	"testing"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/gogoproto/proto"
	"github.com/stretchr/testify/require"

	types "pkg.akt.dev/go/node/hold/v1"
	"pkg.akt.dev/go/sdkutil"
)

func TestGenesisRoundTrip(t *testing.T) {
	env := newTestEnv(t)
	a, b := testAddr(1), testAddr(2)

	// Listed in key order, which is the order the export walks.
	g := &types.GenesisState{
		Params:         types.DefaultParams(),
		PendingWallets: []string{a.String(), b.String()},
		Balances:       []types.Balance{{Address: a.String(), Coins: uakt(5)}},
	}

	env.bank.setBalance(env.ctx, holdAddress, uakt(5))

	require.NoError(t, env.k.InitGenesis(env.ctx, g))
	require.True(t, env.accounts.created[types.ModuleName])

	got, err := env.k.ExportGenesis(env.ctx)
	require.NoError(t, err)
	require.Equal(t, g, got)
}

// Recorded balances are claims on the hold module account; a genesis whose
// account holds less than they add up to records coins that do not exist.
func TestInitGenesisRejectsUnbackedBalances(t *testing.T) {
	env := newTestEnv(t)
	a, b := testAddr(1), testAddr(2)
	env.bank.setBalance(env.ctx, holdAddress, uakt(8))

	g := types.DefaultGenesisState()
	g.Balances = []types.Balance{{Address: a.String(), Coins: uakt(5)}, {Address: b.String(), Coins: uakt(4)}}

	require.ErrorIs(t, env.k.InitGenesis(env.ctx, g), types.ErrInvalidGenesis)
}

// Coins at the hold address with no record, such as dust sent there before the
// upgrade, are unclaimed but harmless, and do not block a restart.
func TestInitGenesisAllowsUnrecordedFunds(t *testing.T) {
	env := newTestEnv(t)
	a := testAddr(1)
	env.bank.setBalance(env.ctx, holdAddress, sdk.NewCoins(sdk.NewInt64Coin(sdkutil.DenomUact, 1), sdk.NewInt64Coin(sdkutil.DenomUakt, 7)))

	g := types.DefaultGenesisState()
	g.Balances = []types.Balance{{Address: a.String(), Coins: uakt(5)}}

	require.NoError(t, env.k.InitGenesis(env.ctx, g))
}

// Distribution imports its genesis before hold. A pending wallet arriving
// with a custom withdraw address would have its rewards paid there, past the
// restriction, and the ante decorator would stop it from ever changing it.
func TestInitGenesisClearsWithdrawAddresses(t *testing.T) {
	env := newTestEnv(t)
	a, x := testAddr(1), testAddr(9)
	env.distr.withdraw[a.String()] = x

	g := types.DefaultGenesisState()
	g.PendingWallets = []string{a.String()}

	require.NoError(t, env.k.InitGenesis(env.ctx, g))
	require.NotContains(t, env.distr.withdraw, a.String())
	require.Equal(t, []proto.Message{
		&types.EventWithdrawAddressReset{Wallet: a.String(), Previous: x.String()},
	}, typedEvents(t, env.ctx))
}

func TestInitGenesisNeedsModuleAccount(t *testing.T) {
	env := newTestEnv(t)
	env.accounts.missing = true

	require.ErrorContains(t, env.k.InitGenesis(env.ctx, types.DefaultGenesisState()), "module account")
}

func TestInitGenesisRejectsInvalid(t *testing.T) {
	env := newTestEnv(t)
	a := testAddr(1).String()

	g := types.DefaultGenesisState()
	g.PendingWallets = []string{a, a}

	require.ErrorIs(t, env.k.InitGenesis(env.ctx, g), types.ErrInvalidGenesis)
}
