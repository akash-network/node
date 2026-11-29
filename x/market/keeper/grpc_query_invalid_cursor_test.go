package keeper_test

import (
	"context"
	"testing"

	abci "github.com/cometbft/cometbft/abci/types"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	sdkquery "github.com/cosmos/cosmos-sdk/types/query"

	mvbeta "pkg.akt.dev/go/node/market/v1beta5"
	"pkg.akt.dev/node/v2/util/query"
)

// invalidCursorKey wraps an inner primary key that no current codec can decode
// in a well-formed pagination envelope, reproducing a cursor persisted before a
// node upgrade changed the primary key format.
func invalidCursorKey(t *testing.T) []byte {
	t.Helper()

	key, err := query.EncodePaginationKey([]byte{1}, []byte("cursor"), []byte("legacy-undecodable-payload"), []byte{1})
	require.NoError(t, err)

	return key
}

func TestGRPCQueryBidsRejectsInvalidCursorKey(t *testing.T) {
	suite := setupTest(t)

	req := &mvbeta.QueryBidsRequest{
		Pagination: &sdkquery.PageRequest{
			Key:   invalidCursorKey(t),
			Limit: 1,
		},
	}

	t.Run("gRPC", func(t *testing.T) {
		_, err := suite.queryClient.Bids(suite.ctx, req)
		require.Error(t, err)
		require.Equal(t, codes.InvalidArgument, status.Code(err), err)
	})

	t.Run("ABCI", func(t *testing.T) {
		_, err := suite.App().FinalizeBlock(&abci.RequestFinalizeBlock{
			Height: 1,
		})
		require.NoError(t, err)
		_, err = suite.App().Commit()
		require.NoError(t, err)

		data, err := req.Marshal()
		require.NoError(t, err)
		res, err := suite.App().Query(context.Background(), &abci.RequestQuery{
			Path: "/akash.market.v1beta5.Query/Bids",
			Data: data,
		})
		require.NoError(t, err)
		require.NotEmpty(t, res.Log)
		require.Equal(t, sdkerrors.ErrInvalidRequest.ABCICode(), res.Code, res.Log)
	})
}

func TestGRPCQueryLeasesRejectsInvalidCursorKey(t *testing.T) {
	suite := setupTest(t)

	req := &mvbeta.QueryLeasesRequest{
		Pagination: &sdkquery.PageRequest{
			Key:   invalidCursorKey(t),
			Limit: 1,
		},
	}

	t.Run("gRPC", func(t *testing.T) {
		_, err := suite.queryClient.Leases(suite.ctx, req)
		require.Error(t, err)
		require.Equal(t, codes.InvalidArgument, status.Code(err), err)
	})

	t.Run("ABCI", func(t *testing.T) {
		_, err := suite.App().FinalizeBlock(&abci.RequestFinalizeBlock{
			Height: 1,
		})
		require.NoError(t, err)
		_, err = suite.App().Commit()
		require.NoError(t, err)

		data, err := req.Marshal()
		require.NoError(t, err)
		res, err := suite.App().Query(context.Background(), &abci.RequestQuery{
			Path: "/akash.market.v1beta5.Query/Leases",
			Data: data,
		})
		require.NoError(t, err)
		require.NotEmpty(t, res.Log)
		require.Equal(t, sdkerrors.ErrInvalidRequest.ABCICode(), res.Code, res.Log)
	})
}
