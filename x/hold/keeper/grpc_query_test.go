package keeper

import (
	"testing"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/query"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	types "pkg.akt.dev/go/node/hold/v1"
)

func TestQueryPendingWalletsPaginates(t *testing.T) {
	env := newTestEnv(t)
	a, b, c := testAddr(1), testAddr(2), testAddr(3)
	require.NoError(t, env.k.AddPendingWallets(env.ctx, []sdk.AccAddress{c, a, b}))
	q := env.k.NewQuerier()

	first, err := q.PendingWallets(env.ctx, &types.QueryPendingWalletsRequest{
		Pagination: &query.PageRequest{Limit: 2, CountTotal: true},
	})
	require.NoError(t, err)
	require.Equal(t, []string{a.String(), b.String()}, first.Wallets)
	require.NotNil(t, first.Pagination.NextKey)
	require.Equal(t, uint64(3), first.Pagination.Total)

	second, err := q.PendingWallets(env.ctx, &types.QueryPendingWalletsRequest{
		Pagination: &query.PageRequest{Key: first.Pagination.NextKey},
	})
	require.NoError(t, err)
	require.Equal(t, []string{c.String()}, second.Wallets)
	require.Nil(t, second.Pagination.NextKey)
}

func TestQueryBalance(t *testing.T) {
	env := newTestEnv(t)
	a, d := testAddr(1), testAddr(4)
	require.NoError(t, env.k.AddPendingWallets(env.ctx, []sdk.AccAddress{a}))
	require.NoError(t, env.k.recordHeld(env.ctx, a, uakt(5), types.SourceUnbonding))
	q := env.k.NewQuerier()

	res, err := q.Balance(env.ctx, &types.QueryBalanceRequest{Address: a.String()})
	require.NoError(t, err)
	require.Equal(t, types.Balance{Address: a.String(), Coins: uakt(5)}, res.Balance)
	require.True(t, res.Pending)

	res, err = q.Balance(env.ctx, &types.QueryBalanceRequest{Address: d.String()})
	require.NoError(t, err)
	require.Equal(t, d.String(), res.Balance.Address)
	require.True(t, res.Balance.Coins.IsZero())
	require.False(t, res.Pending)

	_, err = q.Balance(env.ctx, &types.QueryBalanceRequest{Address: "bad"})
	require.Equal(t, codes.InvalidArgument, status.Code(err))
}

func TestQueryBalancesPaginates(t *testing.T) {
	env := newTestEnv(t)
	a, b := testAddr(1), testAddr(2)
	require.NoError(t, env.k.recordHeld(env.ctx, b, uakt(7), types.SourceDistribution))
	require.NoError(t, env.k.recordHeld(env.ctx, a, uakt(5), types.SourceUnbonding))
	q := env.k.NewQuerier()

	first, err := q.Balances(env.ctx, &types.QueryBalancesRequest{Pagination: &query.PageRequest{Limit: 1}})
	require.NoError(t, err)
	require.Equal(t, []types.Balance{{Address: a.String(), Coins: uakt(5)}}, first.Balances)
	require.NotNil(t, first.Pagination.NextKey)

	second, err := q.Balances(env.ctx, &types.QueryBalancesRequest{
		Pagination: &query.PageRequest{Key: first.Pagination.NextKey, Limit: 1},
	})
	require.NoError(t, err)
	require.Equal(t, []types.Balance{{Address: b.String(), Coins: uakt(7)}}, second.Balances)
	require.Nil(t, second.Pagination.NextKey)
}

func TestQueryNilRequests(t *testing.T) {
	env := newTestEnv(t)
	q := env.k.NewQuerier()

	_, err := q.Params(env.ctx, nil)
	require.Equal(t, codes.InvalidArgument, status.Code(err))

	_, err = q.PendingWallets(env.ctx, nil)
	require.Equal(t, codes.InvalidArgument, status.Code(err))

	_, err = q.Balance(env.ctx, nil)
	require.Equal(t, codes.InvalidArgument, status.Code(err))

	_, err = q.Balances(env.ctx, nil)
	require.Equal(t, codes.InvalidArgument, status.Code(err))
}
