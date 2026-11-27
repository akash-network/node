package keeper

import (
	"context"

	"cosmossdk.io/collections"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/query"

	types "pkg.akt.dev/go/node/hold/v1"
)

// Querier serves the hold gRPC queries.
type Querier struct {
	k *keeper
}

var _ types.QueryServer = Querier{}

func (q Querier) Params(ctx context.Context, req *types.QueryParamsRequest) (*types.QueryParamsResponse, error) {
	if req == nil {
		return nil, status.Errorf(codes.InvalidArgument, "empty request")
	}

	sdkCtx := sdk.UnwrapSDKContext(ctx)
	params, err := q.k.GetParams(sdkCtx)

	if err != nil {
		return nil, err
	}

	return &types.QueryParamsResponse{Params: params}, nil
}

// PendingWallets returns a page of pending wallets in key order.
func (q Querier) PendingWallets(ctx context.Context, req *types.QueryPendingWalletsRequest) (*types.QueryPendingWalletsResponse, error) {
	if req == nil {
		return nil, status.Errorf(codes.InvalidArgument, "empty request")
	}

	wallets, page, err := query.CollectionPaginate(ctx, q.k.pendingWallets, req.Pagination,
		func(wallet sdk.AccAddress, _ collections.NoValue) (string, error) {
			return wallet.String(), nil
		})
	if err != nil {
		return nil, err
	}

	return &types.QueryPendingWalletsResponse{Wallets: wallets, Pagination: page}, nil
}

// Balance returns the coins held for one wallet and whether its payouts are
// held. A wallet with nothing held gets empty coins, not an error.
func (q Querier) Balance(ctx context.Context, req *types.QueryBalanceRequest) (*types.QueryBalanceResponse, error) {
	if req == nil {
		return nil, status.Errorf(codes.InvalidArgument, "empty request")
	}

	wallet, err := sdk.AccAddressFromBech32(req.Address)
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "invalid address: %s", err)
	}

	held, err := q.k.GetBalance(ctx, wallet)
	if err != nil {
		return nil, err
	}

	pending, err := q.k.IsPending(ctx, wallet)
	if err != nil {
		return nil, err
	}

	return &types.QueryBalanceResponse{
		Balance: types.Balance{Address: wallet.String(), Coins: held},
		Pending: pending,
	}, nil
}

// Balances returns a page of held balances in key order.
func (q Querier) Balances(ctx context.Context, req *types.QueryBalancesRequest) (*types.QueryBalancesResponse, error) {
	if req == nil {
		return nil, status.Errorf(codes.InvalidArgument, "empty request")
	}

	balances, page, err := query.CollectionPaginate(ctx, q.k.balances, req.Pagination,
		func(wallet sdk.AccAddress, coins sdk.Coins) (types.Balance, error) {
			return types.Balance{Address: wallet.String(), Coins: coins}, nil
		})
	if err != nil {
		return nil, err
	}

	return &types.QueryBalancesResponse{Balances: balances, Pagination: page}, nil
}
