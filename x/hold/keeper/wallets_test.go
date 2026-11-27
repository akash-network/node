package keeper

import (
	"testing"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/gogoproto/proto"
	"github.com/stretchr/testify/require"

	types "pkg.akt.dev/go/node/hold/v1"
	"pkg.akt.dev/go/sdkutil"
)

func TestAddPendingWallets(t *testing.T) {
	env := newTestEnv(t)
	a, b, c, x := testAddr(1), testAddr(2), testAddr(3), testAddr(9)
	env.distr.withdraw[a.String()] = x

	require.NoError(t, env.k.AddPendingWallets(env.ctx, []sdk.AccAddress{a, b}))

	for _, wallet := range []sdk.AccAddress{a, b} {
		pending, err := env.k.IsPending(env.ctx, wallet)
		require.NoError(t, err)
		require.True(t, pending, wallet.String())
	}

	pending, err := env.k.IsPending(env.ctx, c)
	require.NoError(t, err)
	require.False(t, pending)

	require.NotContains(t, env.distr.withdraw, a.String())
	require.Equal(t, []proto.Message{
		&types.EventPendingWalletAdded{Wallet: a.String()},
		&types.EventWithdrawAddressReset{Wallet: a.String(), Previous: x.String()},
		&types.EventPendingWalletAdded{Wallet: b.String()},
	}, typedEvents(t, env.ctx))

	// A later upgrade may list a wallet again; that is a no-op.
	ctx := env.ctx.WithEventManager(sdk.NewEventManager())
	require.NoError(t, env.k.AddPendingWallets(ctx, []sdk.AccAddress{a}))
	require.Empty(t, typedEvents(t, ctx))

	require.Error(t, env.k.AddPendingWallets(ctx, []sdk.AccAddress{nil}))
}

func TestRecordHeldAccumulates(t *testing.T) {
	env := newTestEnv(t)
	a, c := testAddr(1), testAddr(3)
	uact := sdk.NewCoins(sdk.NewInt64Coin(sdkutil.DenomUact, 2))

	require.NoError(t, env.k.recordHeld(env.ctx, a, uakt(5), types.SourceUnbonding))
	require.NoError(t, env.k.recordHeld(env.ctx, a, uakt(5), types.SourceUnbonding))
	require.NoError(t, env.k.recordHeld(env.ctx, a, uact, types.SourceDistribution))

	held, err := env.k.GetBalance(env.ctx, a)
	require.NoError(t, err)
	require.Equal(t, sdk.NewCoins(sdk.NewInt64Coin(sdkutil.DenomUact, 2), sdk.NewInt64Coin(sdkutil.DenomUakt, 10)), held)

	none, err := env.k.GetBalance(env.ctx, c)
	require.NoError(t, err)
	require.True(t, none.IsZero())

	require.Equal(t, []proto.Message{
		&types.EventFundsHeld{Wallet: a.String(), Amount: uakt(5), Source: types.SourceUnbonding},
		&types.EventFundsHeld{Wallet: a.String(), Amount: uakt(5), Source: types.SourceUnbonding},
		&types.EventFundsHeld{Wallet: a.String(), Amount: uact, Source: types.SourceDistribution},
	}, typedEvents(t, env.ctx))
}
