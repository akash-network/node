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

	types "pkg.akt.dev/go/node/bme/v1"
	"pkg.akt.dev/node/v2/util/query"
)

func TestGRPCQueryLedgerRecordsRejectsInvalidCursorKey(t *testing.T) {
	suite := setupTest(t)

	// a well-formed pagination envelope around an inner primary key the ledger
	// record codec cannot decode, as a cursor persisted before a node upgrade
	// changed the primary key format would produce
	key, err := query.EncodePaginationKey([]byte{1}, []byte("cursor"), []byte("legacy-undecodable-payload"), []byte{1})
	require.NoError(t, err)

	req := &types.QueryLedgerRecordsRequest{
		Pagination: &sdkquery.PageRequest{
			Key:   key,
			Limit: 1,
		},
	}

	t.Run("gRPC", func(t *testing.T) {
		_, err := suite.queryClient.LedgerRecords(suite.ctx, req)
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
			Path: "/akash.bme.v1.Query/LedgerRecords",
			Data: data,
		})
		require.NoError(t, err)
		require.NotEmpty(t, res.Log)
		require.Equal(t, sdkerrors.ErrInvalidRequest.ABCICode(), res.Code, res.Log)
	})
}
