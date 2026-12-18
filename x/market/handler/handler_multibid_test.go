package handler_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"

	dtypes "pkg.akt.dev/go/node/deployment/v1beta4"
	etypes "pkg.akt.dev/go/node/escrow/types/v1"
	mv1 "pkg.akt.dev/go/node/market/v1"
	mvbeta "pkg.akt.dev/go/node/market/v1beta5"
	deposit "pkg.akt.dev/go/node/types/deposit/v1"
	"pkg.akt.dev/go/sdkutil"
	"pkg.akt.dev/go/testutil"
)

func setupSequencedBids(t *testing.T) (*testSuite, mv1.BidID) {
	t.Helper()

	suite := setupTestSuite(t)
	prepareBlanketMocks(suite)
	ctx := suite.Context()
	market := suite.MarketKeeper()
	escrow := suite.EscrowKeeper()

	deployment := testutil.Deployment(t)
	group := testutil.DeploymentGroup(t, deployment.ID, 1)
	group.GroupSpec.Resources = testutil.Resources(t, testutil.WithDenom(sdkutil.DenomUact))
	require.NoError(t, suite.DeploymentKeeper().Create(ctx, deployment, []dtypes.Group{group}))
	order, err := market.CreateOrder(ctx, group.ID, group.GroupSpec, nil)
	require.NoError(t, err)

	provider := suite.createProvider(group.GroupSpec.Requirements.Attributes)
	id := mv1.MakeBidID(order.ID, sdk.MustAccAddressFromBech32(provider.Owner))
	price := sdk.NewDecCoin(sdkutil.DenomUact, sdkmath.NewInt(1))
	funds := deposit.Deposit{
		Amount:  mvbeta.DefaultBidMinDepositACT,
		Sources: deposit.Sources{deposit.SourceBalance},
	}

	for _, seq := range []uint32{0, 1, 2} {
		id.BSeq = seq
		msg := mvbeta.NewMsgCreateBid(id, price, funds, nil)
		require.NoError(t, msg.ValidateBasic())
		_, err = suite.handler(ctx, msg)
		require.NoError(t, err, "create bid %d", seq)
		account, err := escrow.GetAccount(ctx, id.ToEscrowAccountID())
		require.NoError(t, err)
		require.Equal(t, etypes.StateOpen, account.State.State)
		require.NotEmpty(t, account.State.Deposits)
	}

	winner, found := market.GetBid(ctx, id)
	require.True(t, found)
	suite.setupEscrowAccount(winner, order)
	return suite, winner.ID
}

func TestSequencedBidEscrow(t *testing.T) {
	suite, winner := setupSequencedBids(t)
	ctx := suite.Context()
	market := suite.MarketKeeper()
	escrow := suite.EscrowKeeper()

	_, err := suite.handler(ctx, mvbeta.NewMsgCreateLease(winner))
	require.NoError(t, err)

	for _, seq := range []uint32{0, 1} {
		id := winner
		id.BSeq = seq
		bid, found := market.GetBid(ctx, id)
		require.True(t, found)
		require.Equal(t, mvbeta.BidLost, bid.State, "losing bid %d", seq)
		account, err := escrow.GetAccount(ctx, id.ToEscrowAccountID())
		require.NoError(t, err)
		require.Equal(t, etypes.StateClosed, account.State.State)
		require.Empty(t, account.State.Deposits)
	}

	suite.BankKeeper().AssertNumberOfCalls(t, "SendCoinsFromModuleToAccount", 2)
	account, err := escrow.GetAccount(ctx, winner.ToEscrowAccountID())
	require.NoError(t, err)
	require.Equal(t, etypes.StateOpen, account.State.State)
	require.NotEmpty(t, account.State.Deposits)

	// Closing the payment must find the winning sequence in the market hook.
	lid := winner.LeaseID()
	require.NoError(t, escrow.PaymentClose(ctx, lid.ToEscrowPaymentID()))
	lease, found := market.GetLease(ctx, lid)
	require.True(t, found)
	require.Equal(t, mv1.LeaseClosed, lease.State)
	suite.BankKeeper().AssertNumberOfCalls(t, "SendCoinsFromModuleToAccount", 3)
	account, err = escrow.GetAccount(ctx, winner.ToEscrowAccountID())
	require.NoError(t, err)
	require.Equal(t, etypes.StateClosed, account.State.State)
	require.Empty(t, account.State.Deposits)
}

func TestCreateLeaseReturnsLosingBidEscrowError(t *testing.T) {
	suite, winner := setupSequencedBids(t)
	closeErr := errors.New("bid escrow close failed")
	suite.EscrowKeeper().AddOnAccountClosedHook(func(sdk.Context, etypes.Account) error {
		return closeErr
	})

	_, err := suite.handler(suite.Context(), mvbeta.NewMsgCreateLease(winner))
	require.ErrorIs(t, err, closeErr)
}
