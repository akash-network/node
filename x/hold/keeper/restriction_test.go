package keeper

import (
	"testing"

	storetypes "cosmossdk.io/store/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
	"github.com/cosmos/gogoproto/proto"
	ibctransfertypes "github.com/cosmos/ibc-go/v10/modules/apps/transfer/types"
	"github.com/stretchr/testify/require"

	types "pkg.akt.dev/go/node/hold/v1"
)

var (
	distrAddress = authtypes.NewModuleAddress(distrtypes.ModuleName)
	holdAddress  = authtypes.NewModuleAddress(types.ModuleName)
)

// frozenEnv returns a test environment in which wallets are frozen, with the
// events of freezing them discarded.
func frozenEnv(t *testing.T, wallets ...sdk.AccAddress) *testEnv {
	t.Helper()

	env := newTestEnv(t)
	require.NoError(t, env.k.FreezeWallets(env.ctx, wallets))
	env.ctx = env.ctx.WithEventManager(sdk.NewEventManager())

	return env
}

func requireNothingHeld(t *testing.T, env *testEnv, wallet sdk.AccAddress) {
	t.Helper()

	held, err := env.k.GetBalance(env.ctx, wallet)
	require.NoError(t, err)
	require.True(t, held.IsZero(), held.String())
}

// TestSendRestriction sends to the frozen wallet w, or to n, which is not
// frozen, from each kind of sender but distribution, whose payouts the tests
// below cover. The escrow, gov and IBC transfer module accounts and the user
// u have accounts; the IBC escrow address has none.
func TestSendRestriction(t *testing.T) {
	w, n, u := testAddr(1), testAddr(2), testAddr(3)

	tests := []struct {
		name    string
		from    sdk.AccAddress
		to      sdk.AccAddress
		amt     sdk.Coins
		wantErr error
	}{
		{name: "recipient not frozen", from: u, to: n, amt: uakt(5)},
		{name: "escrow module account", from: authtypes.NewModuleAddress("escrow"), to: w, amt: uakt(5)},
		{name: "gov module account", from: authtypes.NewModuleAddress(govtypes.ModuleName), to: w, amt: uakt(5)},
		{
			name:    "IBC transfer module account",
			from:    authtypes.NewModuleAddress(ibctransfertypes.ModuleName),
			to:      w,
			amt:     uakt(5),
			wantErr: types.ErrFrozenWallet,
		},
		{name: "user account", from: u, to: w, amt: uakt(5), wantErr: types.ErrFrozenWallet},
		{
			name:    "no account",
			from:    ibctransfertypes.GetEscrowAddress(ibctransfertypes.PortID, "channel-0"),
			to:      w,
			amt:     uakt(5),
			wantErr: types.ErrFrozenWallet,
		},
		{name: "zero amount", from: u, to: w, amt: sdk.NewCoins()},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := frozenEnv(t, w)
			env.accounts.set(authtypes.NewEmptyModuleAccount("escrow"))
			env.accounts.set(authtypes.NewEmptyModuleAccount(govtypes.ModuleName))
			env.accounts.set(authtypes.NewEmptyModuleAccount(ibctransfertypes.ModuleName))
			env.accounts.set(authtypes.NewBaseAccountWithAddress(u))

			to, err := env.k.SendRestriction(env.ctx, tc.from, tc.to, tc.amt)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				require.ErrorContains(t, err, tc.to.String())
			} else {
				require.NoError(t, err)
				require.Equal(t, tc.to, to)
			}

			require.Empty(t, typedEvents(t, env.ctx))
			requireNothingHeld(t, env, tc.to)
		})
	}
}

// The restriction runs on every bank send, so its lookups charge no gas,
// whether the send goes through or is rejected.
func TestSendRestrictionNoGas(t *testing.T) {
	w, n, u := testAddr(1), testAddr(2), testAddr(3)
	env := frozenEnv(t, w)
	env.accounts.set(authtypes.NewBaseAccountWithAddress(u))
	ctx := env.ctx.WithGasMeter(storetypes.NewGasMeter(1_000_000))

	to, err := env.k.SendRestriction(ctx, u, n, uakt(5))
	require.NoError(t, err)
	require.Equal(t, n, to)
	require.Zero(t, ctx.GasMeter().GasConsumed())

	_, err = env.k.SendRestriction(ctx, u, w, uakt(5))
	require.ErrorIs(t, err, types.ErrFrozenWallet)
	require.Zero(t, ctx.GasMeter().GasConsumed())
}

func TestSendRestrictionRedirectsFrozenWallet(t *testing.T) {
	w := testAddr(1)
	env := frozenEnv(t, w)

	to, err := env.k.SendRestriction(env.ctx, distrAddress, w, uakt(5))
	require.NoError(t, err)
	require.Equal(t, holdAddress, to)

	held, err := env.k.GetBalance(env.ctx, w)
	require.NoError(t, err)
	require.Equal(t, uakt(5), held)
	require.Equal(t, []proto.Message{
		&types.EventFundsHeld{Wallet: w.String(), Amount: uakt(5), Source: types.SourceDistribution},
	}, typedEvents(t, env.ctx))
}

func TestSendRestrictionLeavesUnfrozen(t *testing.T) {
	w, n := testAddr(1), testAddr(2)
	env := frozenEnv(t, w)

	to, err := env.k.SendRestriction(env.ctx, distrAddress, n, uakt(5))
	require.NoError(t, err)
	require.Equal(t, n, to)
	require.Empty(t, typedEvents(t, env.ctx))
	requireNothingHeld(t, env, n)
}

func TestSendRestrictionZeroAmount(t *testing.T) {
	w := testAddr(1)
	env := frozenEnv(t, w)

	to, err := env.k.SendRestriction(env.ctx, distrAddress, w, sdk.NewCoins())
	require.NoError(t, err)
	require.Equal(t, w, to)
	require.Empty(t, typedEvents(t, env.ctx))
	requireNothingHeld(t, env, w)
}
