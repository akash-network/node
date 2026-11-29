package keeper

import (
	"testing"

	storetypes "cosmossdk.io/store/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	"github.com/cosmos/gogoproto/proto"
	"github.com/stretchr/testify/require"

	types "pkg.akt.dev/go/node/hold/v1"
)

var (
	distrAddress = authtypes.NewModuleAddress(distrtypes.ModuleName)
	holdAddress  = authtypes.NewModuleAddress(types.ModuleName)
)

// pendingEnv returns a test environment in which wallets are pending, with
// the events of adding them discarded. Each holds a delegation, so a sweep
// never untracks it unless the test drains it (drainedEnv).
func pendingEnv(t *testing.T, wallets ...sdk.AccAddress) *testEnv {
	t.Helper()

	env := newTestEnv(t)
	env.stake(wallets...)
	require.NoError(t, env.k.AddPendingWallets(env.ctx, wallets))
	env.ctx = env.ctx.WithEventManager(sdk.NewEventManager())

	return env
}

func requireNothingHeld(t *testing.T, env *testEnv, wallet sdk.AccAddress) {
	t.Helper()

	held, err := env.k.GetBalance(env.ctx, wallet)
	require.NoError(t, err)
	require.True(t, held.IsZero(), held.String())
}

func TestSendRestrictionIgnoresOtherSenders(t *testing.T) {
	w, n := testAddr(1), testAddr(2)
	env := pendingEnv(t, w)
	ctx := env.ctx.WithGasMeter(storetypes.NewGasMeter(1_000_000))

	to, err := env.k.SendRestriction(ctx, n, w, uakt(5))
	require.NoError(t, err)
	require.Equal(t, w, to)

	// Ordinary transfers pay nothing for hold: no store access at all.
	require.Zero(t, ctx.GasMeter().GasConsumed())
	require.Empty(t, typedEvents(t, ctx))
	requireNothingHeld(t, env, w)
}

func TestSendRestrictionRedirectsPendingWallet(t *testing.T) {
	w := testAddr(1)
	env := pendingEnv(t, w)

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

func TestSendRestrictionLeavesNonPending(t *testing.T) {
	w, n := testAddr(1), testAddr(2)
	env := pendingEnv(t, w)

	to, err := env.k.SendRestriction(env.ctx, distrAddress, n, uakt(5))
	require.NoError(t, err)
	require.Equal(t, n, to)
	require.Empty(t, typedEvents(t, env.ctx))
	requireNothingHeld(t, env, n)
}

func TestSendRestrictionZeroAmount(t *testing.T) {
	w := testAddr(1)
	env := pendingEnv(t, w)

	to, err := env.k.SendRestriction(env.ctx, distrAddress, w, sdk.NewCoins())
	require.NoError(t, err)
	require.Equal(t, w, to)
	require.Empty(t, typedEvents(t, env.ctx))
	requireNothingHeld(t, env, w)
}
