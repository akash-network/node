package keeper_test

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"cosmossdk.io/collections"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cosmos/cosmos-sdk/baseapp"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkquery "github.com/cosmos/cosmos-sdk/types/query"

	mv1 "pkg.akt.dev/go/node/market/v1"
	mvbeta "pkg.akt.dev/go/node/market/v1beta5"
	"pkg.akt.dev/go/testutil"

	"pkg.akt.dev/node/v2/testutil/state"
	"pkg.akt.dev/node/v2/x/market/keeper"
	"pkg.akt.dev/node/v2/x/market/keeper/keys"
)

type grpcTestSuite struct {
	*state.TestSuite
	t      *testing.T
	ctx    sdk.Context
	keeper keeper.IKeeper

	queryClient mvbeta.QueryClient
}

func setupTest(t *testing.T) *grpcTestSuite {
	ssuite := state.SetupTestSuite(t)

	suite := &grpcTestSuite{
		TestSuite: ssuite,
		t:         t,
		ctx:       ssuite.Context(),
		keeper:    ssuite.MarketKeeper(),
	}

	querier := suite.keeper.NewQuerier()

	queryHelper := baseapp.NewQueryServerTestHelper(suite.ctx, suite.App().InterfaceRegistry())
	mvbeta.RegisterQueryServer(queryHelper, querier)
	suite.queryClient = mvbeta.NewQueryClient(queryHelper)

	return suite
}

func TestGRPCQueryOrder(t *testing.T) {
	suite := setupTest(t)

	// creating order
	order, _ := createOrder(t, suite.ctx, suite.keeper)

	var (
		req      *mvbeta.QueryOrderRequest
		expOrder mvbeta.Order
	)

	testCases := []struct {
		msg      string
		malleate func()
		expPass  bool
	}{
		{
			"empty request",
			func() {
				req = &mvbeta.QueryOrderRequest{}
			},
			false,
		},
		{
			"invalid request",
			func() {
				req = &mvbeta.QueryOrderRequest{
					ID: mv1.OrderID{},
				}
			},
			false,
		},
		{
			"order not found",
			func() {
				req = &mvbeta.QueryOrderRequest{
					ID: mv1.OrderID{
						Owner: testutil.AccAddress(t).String(),
						DSeq:  32,
						GSeq:  43,
						OSeq:  25,
					},
				}
			},
			false,
		},
		{
			"success",
			func() {
				req = &mvbeta.QueryOrderRequest{ID: order.ID}
				expOrder = order
			},
			true,
		},
	}

	for _, tc := range testCases {
		t.Run(fmt.Sprintf("Case %s", tc.msg), func(t *testing.T) {
			tc.malleate()
			ctx := suite.ctx

			res, err := suite.queryClient.Order(ctx, req)

			if tc.expPass {
				require.NoError(t, err)
				require.NotNil(t, res)
				require.Equal(t, expOrder, res.Order)
			} else {
				require.Error(t, err)
				require.Nil(t, res)
			}

		})
	}
}

func TestGRPCQueryOrders(t *testing.T) {
	suite := setupTest(t)

	// creating orders with different states
	_, _ = createOrder(t, suite.ctx, suite.keeper)
	order2, _ := createOrder(t, suite.ctx, suite.keeper)
	suite.keeper.OnOrderMatched(suite.ctx, order2)

	var req *mvbeta.QueryOrdersRequest

	testCases := []struct {
		msg      string
		malleate func()
		expLen   int
	}{
		{
			"query orders without any filters and pagination",
			func() {
				req = &mvbeta.QueryOrdersRequest{}
			},
			2,
		},
		{
			"query orders with filters having non existent data",
			func() {
				req = &mvbeta.QueryOrdersRequest{
					Filters: mvbeta.OrderFilters{
						OSeq:  37,
						State: mvbeta.OrderActive.String(),
					},
				}
			},
			0,
		},
		{
			"query orders with state filter",
			func() {
				req = &mvbeta.QueryOrdersRequest{
					Filters: mvbeta.OrderFilters{State: mvbeta.OrderActive.String()},
				}
			},
			1,
		},
		{
			"query orders with pagination",
			func() {
				req = &mvbeta.QueryOrdersRequest{
					Pagination: &sdkquery.PageRequest{Limit: 1},
				}
			},
			1,
		},
	}

	for _, tc := range testCases {
		t.Run(fmt.Sprintf("Case %s", tc.msg), func(t *testing.T) {
			tc.malleate()
			ctx := suite.ctx

			res, err := suite.queryClient.Orders(ctx, req)

			require.NoError(t, err)
			require.NotNil(t, res)
			require.Equal(t, tc.expLen, len(res.Orders))
		})
	}
}

type orderFilterModifier struct {
	fieldName string
	f         func(orderID mv1.OrderID, filter mvbeta.OrderFilters) mvbeta.OrderFilters
	getField  func(orderID mv1.OrderID) interface{}
}

type bidFilterModifier struct {
	fieldName string
	f         func(bidID mv1.BidID, filter mvbeta.BidFilters) mvbeta.BidFilters
	getField  func(bidID mv1.BidID) interface{}
}

type leaseFilterModifier struct {
	fieldName string
	f         func(leaseID mv1.LeaseID, filter mv1.LeaseFilters) mv1.LeaseFilters
	getField  func(leaseID mv1.LeaseID) interface{}
}

func TestGRPCQueryOrdersWithFilter(t *testing.T) {
	suite := setupTest(t)

	// creating orders with different states
	orderA, _ := createOrder(t, suite.ctx, suite.keeper)
	orderB, _ := createOrder(t, suite.ctx, suite.keeper)
	orderC, _ := createOrder(t, suite.ctx, suite.keeper)

	orders := []mv1.OrderID{
		orderA.ID,
		orderB.ID,
		orderC.ID,
	}

	modifiers := []orderFilterModifier{
		{
			"owner",
			func(orderID mv1.OrderID, filter mvbeta.OrderFilters) mvbeta.OrderFilters {
				filter.Owner = orderID.GetOwner()
				return filter
			},
			func(orderID mv1.OrderID) interface{} {
				return orderID.Owner
			},
		},
		{
			"dseq",
			func(orderID mv1.OrderID, filter mvbeta.OrderFilters) mvbeta.OrderFilters {
				filter.DSeq = orderID.DSeq
				return filter
			},
			func(orderID mv1.OrderID) interface{} {
				return orderID.DSeq
			},
		},
		{
			"gseq",
			func(orderID mv1.OrderID, filter mvbeta.OrderFilters) mvbeta.OrderFilters {
				filter.GSeq = orderID.GSeq
				return filter
			},
			func(orderID mv1.OrderID) interface{} {
				return orderID.GSeq
			},
		},
		{
			"oseq",
			func(orderID mv1.OrderID, filter mvbeta.OrderFilters) mvbeta.OrderFilters {
				filter.OSeq = orderID.OSeq
				return filter
			},
			func(orderID mv1.OrderID) interface{} {
				return orderID.OSeq
			},
		},
	}

	ctx := suite.ctx

	for _, orderID := range orders {
		for _, m := range modifiers {
			req := &mvbeta.QueryOrdersRequest{
				Filters: m.f(orderID, mvbeta.OrderFilters{}),
			}

			res, err := suite.queryClient.Orders(ctx, req)

			require.NoError(t, err, "testing %v", m.fieldName)
			require.NotNil(t, res, "testing %v", m.fieldName)
			// At least 1 result
			require.GreaterOrEqual(t, len(res.Orders), 1, "testing %v", m.fieldName)

			for _, order := range res.Orders {
				resultOrderID := order.ID
				require.Equal(t, m.getField(orderID), m.getField(resultOrderID), "testing %v", m.fieldName)
			}
		}
	}

	limit := int(math.Pow(2, float64(len(modifiers))))

	// Use an order ID that matches absolutely nothing in any field
	bogusOrderID := mv1.OrderID{
		Owner: testutil.AccAddress(t).String(),
		DSeq:  9999999,
		GSeq:  8888888,
		OSeq:  7777777,
	}
	for i := 0; i != limit; i++ {
		modifiersToUse := make([]bool, len(modifiers))

		for j := 0; j != len(modifiers); j++ {
			mask := int(math.Pow(2, float64(j)))
			modifiersToUse[j] = (mask & i) != 0
		}

		for _, orderID := range orders {
			filter := mvbeta.OrderFilters{}
			msg := strings.Builder{}
			msg.WriteString("testing filtering on: ")
			for k, useModifier := range modifiersToUse {
				if !useModifier {
					continue
				}
				modifier := modifiers[k]
				filter = modifier.f(orderID, filter)
				msg.WriteString(modifier.fieldName)
				msg.WriteString(", ")
			}

			req := &mvbeta.QueryOrdersRequest{
				Filters: filter,
			}

			res, err := suite.queryClient.Orders(ctx, req)

			require.NoError(t, err, msg.String())
			require.NotNil(t, res, msg.String())
			// At least 1 result
			require.GreaterOrEqual(t, len(res.Orders), 1, msg.String())

			for _, order := range res.Orders {
				resultOrderID := order.ID
				for k, useModifier := range modifiersToUse {
					if !useModifier {
						continue
					}
					m := modifiers[k]
					require.Equal(t, m.getField(orderID), m.getField(resultOrderID), "testing %v", m.fieldName)
				}
			}
		}

		filter := mvbeta.OrderFilters{}
		msg := strings.Builder{}
		msg.WriteString("testing filtering on (using non matching ID): ")
		for k, useModifier := range modifiersToUse {
			if !useModifier {
				continue
			}
			modifier := modifiers[k]
			filter = modifier.f(bogusOrderID, filter)
			msg.WriteString(modifier.fieldName)
			msg.WriteString(", ")
		}

		req := &mvbeta.QueryOrdersRequest{
			Filters: filter,
		}

		res, err := suite.queryClient.Orders(ctx, req)

		require.NoError(t, err, msg.String())
		require.NotNil(t, res, msg.String())
		expected := 0
		if i == 0 {
			expected = len(orders)
		}
		require.Len(t, res.Orders, expected, msg.String())
	}

	for _, orderID := range orders {
		// Query by owner
		req := &mvbeta.QueryOrdersRequest{
			Filters: mvbeta.OrderFilters{
				Owner: orderID.Owner,
			},
		}

		res, err := suite.queryClient.Orders(ctx, req)

		require.NoError(t, err)
		require.NotNil(t, res)
		// Just 1 result
		require.Len(t, res.Orders, 1)
		orderResult := res.Orders[0]
		require.Equal(t, orderID, orderResult.ID)

		// Query with valid DSeq
		req = &mvbeta.QueryOrdersRequest{
			Filters: mvbeta.OrderFilters{
				Owner: orderID.Owner,
				DSeq:  orderID.DSeq,
			},
		}

		res, err = suite.queryClient.Orders(ctx, req)

		// Expect the same match
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Len(t, res.Orders, 1)
		orderResult = res.Orders[0]
		require.Equal(t, orderID, orderResult.ID)

		// Query with a bogus DSeq
		req = &mvbeta.QueryOrdersRequest{
			Filters: mvbeta.OrderFilters{
				Owner: orderID.Owner,
				DSeq:  orderID.DSeq + 1,
			},
		}

		res, err = suite.queryClient.Orders(ctx, req)

		require.NoError(t, err)
		require.NotNil(t, res)
		// expect nothing matches
		require.Len(t, res.Orders, 0)
	}
}

func TestGRPCQueryBidsWithFilter(t *testing.T) {
	suite := setupTest(t)

	suite.PrepareMocks(func(ts *state.TestSuite) {
		bkeeper := ts.BankKeeper()

		bkeeper.
			On("SendCoinsFromAccountToModule", mock.Anything, mock.Anything, mock.Anything, mock.Anything).
			Return(nil)
		bkeeper.
			On("SendCoinsFromModuleToAccount", mock.Anything, mock.Anything, mock.Anything, mock.Anything).
			Return(nil)
		bkeeper.
			On("SendCoinsFromModuleToModule", mock.Anything, mock.Anything, mock.Anything, mock.Anything).
			Return(nil)

		bkeeper.On("BurnCoins", mock.Anything, mock.Anything, mock.Anything).
			Return(nil)
	})

	// creating bids with different states
	bidA, _ := createBid(t, suite.TestSuite)
	bidB, _ := createBid(t, suite.TestSuite)
	bidC, _ := createBid(t, suite.TestSuite)

	bids := []mv1.BidID{
		bidA.ID,
		bidB.ID,
		bidC.ID,
	}

	modifiers := []bidFilterModifier{
		{
			"owner",
			func(bidID mv1.BidID, filter mvbeta.BidFilters) mvbeta.BidFilters {
				filter.Owner = bidID.GetOwner()
				return filter
			},
			func(bidID mv1.BidID) interface{} {
				return bidID.Owner
			},
		},
		{
			"dseq",
			func(bidID mv1.BidID, filter mvbeta.BidFilters) mvbeta.BidFilters {
				filter.DSeq = bidID.DSeq
				return filter
			},
			func(bidID mv1.BidID) interface{} {
				return bidID.DSeq
			},
		},
		{
			"gseq",
			func(bidID mv1.BidID, filter mvbeta.BidFilters) mvbeta.BidFilters {
				filter.GSeq = bidID.GSeq
				return filter
			},
			func(bidID mv1.BidID) interface{} {
				return bidID.GSeq
			},
		},
		{
			"oseq",
			func(bidID mv1.BidID, filter mvbeta.BidFilters) mvbeta.BidFilters {
				filter.OSeq = bidID.OSeq
				return filter
			},
			func(bidID mv1.BidID) interface{} {
				return bidID.OSeq
			},
		},
		{
			"provider",
			func(bidID mv1.BidID, filter mvbeta.BidFilters) mvbeta.BidFilters {
				filter.Provider = bidID.Provider
				return filter
			},
			func(bidID mv1.BidID) interface{} {
				return bidID.Provider
			},
		},
	}

	ctx := suite.ctx

	for _, bidID := range bids {
		for _, m := range modifiers {
			req := &mvbeta.QueryBidsRequest{
				Filters: m.f(bidID, mvbeta.BidFilters{}),
			}

			res, err := suite.queryClient.Bids(ctx, req)

			require.NoError(t, err, "testing %v", m.fieldName)
			require.NotNil(t, res, "testing %v", m.fieldName)
			// At least 1 result
			require.GreaterOrEqual(t, len(res.Bids), 1, "testing %v", m.fieldName)

			for _, bid := range res.Bids {
				resultBidID := bid.GetBid().ID
				require.Equal(t, m.getField(bidID), m.getField(resultBidID), "testing %v", m.fieldName)
			}
		}
	}

	limit := int(math.Pow(2, float64(len(modifiers))))

	// Use an order ID that matches absolutely nothing in any field
	bogusBidID := mv1.BidID{
		Owner:    testutil.AccAddress(t).String(),
		DSeq:     9999999,
		GSeq:     8888888,
		OSeq:     7777777,
		Provider: testutil.AccAddress(t).String(),
	}
	for i := 0; i != limit; i++ {
		modifiersToUse := make([]bool, len(modifiers))

		for j := 0; j != len(modifiers); j++ {
			mask := int(math.Pow(2, float64(j)))
			modifiersToUse[j] = (mask & i) != 0
		}

		for _, bidID := range bids {
			filter := mvbeta.BidFilters{}
			msg := strings.Builder{}
			msg.WriteString("testing filtering on: ")
			for k, useModifier := range modifiersToUse {
				if !useModifier {
					continue
				}
				modifier := modifiers[k]
				filter = modifier.f(bidID, filter)
				msg.WriteString(modifier.fieldName)
				msg.WriteString(", ")
			}

			req := &mvbeta.QueryBidsRequest{
				Filters: filter,
			}

			res, err := suite.queryClient.Bids(ctx, req)

			require.NoError(t, err, msg.String())
			require.NotNil(t, res, msg.String())
			// At least 1 result
			require.GreaterOrEqual(t, len(res.Bids), 1, msg.String())

			for _, bid := range res.Bids {
				resultBidID := bid.GetBid().ID
				for k, useModifier := range modifiersToUse {
					if !useModifier {
						continue
					}
					m := modifiers[k]
					require.Equal(t, m.getField(bidID), m.getField(resultBidID), "testing %v", m.fieldName)
				}
			}
		}

		filter := mvbeta.BidFilters{}
		msg := strings.Builder{}
		msg.WriteString("testing filtering on (using non matching ID): ")
		for k, useModifier := range modifiersToUse {
			if !useModifier {
				continue
			}
			modifier := modifiers[k]
			filter = modifier.f(bogusBidID, filter)
			msg.WriteString(modifier.fieldName)
			msg.WriteString(", ")
		}

		req := &mvbeta.QueryBidsRequest{
			Filters: filter,
		}

		res, err := suite.queryClient.Bids(ctx, req)

		require.NoError(t, err, msg.String())
		require.NotNil(t, res, msg.String())
		expected := 0
		if i == 0 {
			expected = len(bids)
		}
		require.Len(t, res.Bids, expected, msg.String())
	}

	for _, bidID := range bids {
		// Query by owner
		req := &mvbeta.QueryBidsRequest{
			Filters: mvbeta.BidFilters{
				Owner: bidID.Owner,
			},
		}

		res, err := suite.queryClient.Bids(ctx, req)

		require.NoError(t, err)
		require.NotNil(t, res)
		// Just 1 result
		require.Len(t, res.Bids, 1)
		bidResult := res.Bids[0]
		require.Equal(t, bidID, bidResult.GetBid().ID)

		// Query with valid DSeq
		req = &mvbeta.QueryBidsRequest{
			Filters: mvbeta.BidFilters{
				Owner: bidID.Owner,
				DSeq:  bidID.DSeq,
			},
		}

		res, err = suite.queryClient.Bids(ctx, req)

		// Expect the same match
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Len(t, res.Bids, 1)
		bidResult = res.Bids[0]
		require.Equal(t, bidID, bidResult.GetBid().ID)

		// Query with a bogus DSeq
		req = &mvbeta.QueryBidsRequest{
			Filters: mvbeta.BidFilters{
				Owner: bidID.Owner,
				DSeq:  bidID.DSeq + 1,
			},
		}

		res, err = suite.queryClient.Bids(ctx, req)

		require.NoError(t, err)
		require.NotNil(t, res)
		// expect nothing matches
		require.Len(t, res.Bids, 0)
	}
}

func TestGRPCQueryLeasesWithFilter(t *testing.T) {
	suite := setupTest(t)

	suite.PrepareMocks(func(ts *state.TestSuite) {
		bkeeper := ts.BankKeeper()

		bkeeper.
			On("SendCoinsFromAccountToModule", mock.Anything, mock.Anything, mock.Anything, mock.Anything).
			Return(nil)
		bkeeper.
			On("SendCoinsFromModuleToAccount", mock.Anything, mock.Anything, mock.Anything, mock.Anything).
			Return(nil)
		bkeeper.
			On("SendCoinsFromModuleToModule", mock.Anything, mock.Anything, mock.Anything, mock.Anything).
			Return(nil)

		bkeeper.On("BurnCoins", mock.Anything, mock.Anything, mock.Anything).
			Return(nil)
	})

	// creating leases with different states
	leaseA := createLease(t, suite.TestSuite)
	leaseB := createLease(t, suite.TestSuite)
	leaseC := createLease(t, suite.TestSuite)

	leases := []mv1.LeaseID{
		leaseA,
		leaseB,
		leaseC,
	}

	modifiers := []leaseFilterModifier{
		{
			"owner",
			func(leaseID mv1.LeaseID, filter mv1.LeaseFilters) mv1.LeaseFilters {
				filter.Owner = leaseID.GetOwner()
				return filter
			},
			func(leaseID mv1.LeaseID) interface{} {
				return leaseID.Owner
			},
		},
		{
			"dseq",
			func(leaseID mv1.LeaseID, filter mv1.LeaseFilters) mv1.LeaseFilters {
				filter.DSeq = leaseID.DSeq
				return filter
			},
			func(leaseID mv1.LeaseID) interface{} {
				return leaseID.DSeq
			},
		},
		{
			"gseq",
			func(leaseID mv1.LeaseID, filter mv1.LeaseFilters) mv1.LeaseFilters {
				filter.GSeq = leaseID.GSeq
				return filter
			},
			func(leaseID mv1.LeaseID) interface{} {
				return leaseID.GSeq
			},
		},
		{
			"oseq",
			func(leaseID mv1.LeaseID, filter mv1.LeaseFilters) mv1.LeaseFilters {
				filter.OSeq = leaseID.OSeq
				return filter
			},
			func(leaseID mv1.LeaseID) interface{} {
				return leaseID.OSeq
			},
		},
		{
			"provider",
			func(leaseID mv1.LeaseID, filter mv1.LeaseFilters) mv1.LeaseFilters {
				filter.Provider = leaseID.Provider
				return filter
			},
			func(leaseID mv1.LeaseID) interface{} {
				return leaseID.Provider
			},
		},
	}

	ctx := suite.ctx

	for _, leaseID := range leases {
		for _, m := range modifiers {
			req := &mvbeta.QueryLeasesRequest{
				Filters: m.f(leaseID, mv1.LeaseFilters{}),
			}

			res, err := suite.queryClient.Leases(ctx, req)

			require.NoError(t, err, "testing %v", m.fieldName)
			require.NotNil(t, res, "testing %v", m.fieldName)
			// At least 1 result
			require.GreaterOrEqual(t, len(res.Leases), 1, "testing %v", m.fieldName)

			for _, lease := range res.Leases {
				resultLeaseID := lease.Lease.ID
				require.Equal(t, m.getField(leaseID), m.getField(resultLeaseID), "testing %v", m.fieldName)
			}
		}
	}

	limit := int(math.Pow(2, float64(len(modifiers))))

	// Use an order ID that matches absolutely nothing in any field
	bogusBidID := mv1.LeaseID{
		Owner:    testutil.AccAddress(t).String(),
		DSeq:     9999999,
		GSeq:     8888888,
		OSeq:     7777777,
		Provider: testutil.AccAddress(t).String(),
	}
	for i := 0; i != limit; i++ {
		modifiersToUse := make([]bool, len(modifiers))

		for j := 0; j != len(modifiers); j++ {
			mask := int(math.Pow(2, float64(j)))
			modifiersToUse[j] = (mask & i) != 0
		}

		for _, leaseID := range leases {
			filter := mv1.LeaseFilters{}
			msg := strings.Builder{}
			msg.WriteString("testing filtering on: ")
			for k, useModifier := range modifiersToUse {
				if !useModifier {
					continue
				}
				modifier := modifiers[k]
				filter = modifier.f(leaseID, filter)
				msg.WriteString(modifier.fieldName)
				msg.WriteString(", ")
			}

			req := &mvbeta.QueryLeasesRequest{
				Filters: filter,
			}

			res, err := suite.queryClient.Leases(ctx, req)

			require.NoError(t, err, msg.String())
			require.NotNil(t, res, msg.String())
			// At least 1 result
			require.GreaterOrEqual(t, len(res.Leases), 1, msg.String())

			for _, lease := range res.Leases {
				resultLeaseID := lease.GetLease().ID
				for k, useModifier := range modifiersToUse {
					if !useModifier {
						continue
					}
					m := modifiers[k]
					require.Equal(t, m.getField(leaseID), m.getField(resultLeaseID), "testing %v", m.fieldName)
				}
			}
		}

		filter := mv1.LeaseFilters{}
		msg := strings.Builder{}
		msg.WriteString("testing filtering on (using non matching ID): ")
		for k, useModifier := range modifiersToUse {
			if !useModifier {
				continue
			}
			modifier := modifiers[k]
			filter = modifier.f(bogusBidID, filter)
			msg.WriteString(modifier.fieldName)
			msg.WriteString(", ")
		}

		req := &mvbeta.QueryLeasesRequest{
			Filters: filter,
		}

		res, err := suite.queryClient.Leases(ctx, req)

		require.NoError(t, err, msg.String())
		require.NotNil(t, res, msg.String())
		expected := 0
		if i == 0 {
			expected = len(leases)
		}
		require.Len(t, res.Leases, expected, msg.String())
	}

	for _, leaseID := range leases {
		// Query by owner
		req := &mvbeta.QueryLeasesRequest{
			Filters: mv1.LeaseFilters{
				Owner: leaseID.Owner,
			},
		}

		res, err := suite.queryClient.Leases(ctx, req)

		require.NoError(t, err)
		require.NotNil(t, res)
		// Just 1 result
		require.Len(t, res.Leases, 1)
		leaseResult := res.Leases[0]
		require.Equal(t, leaseID, leaseResult.GetLease().ID)

		// Query with valid DSeq
		req = &mvbeta.QueryLeasesRequest{
			Filters: mv1.LeaseFilters{
				Owner: leaseID.Owner,
				DSeq:  leaseID.DSeq,
			},
		}

		res, err = suite.queryClient.Leases(ctx, req)

		// Expect the same match
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Len(t, res.Leases, 1)
		leaseResult = res.Leases[0]
		require.Equal(t, leaseID, leaseResult.GetLease().ID)

		// Query with a bogus DSeq
		req = &mvbeta.QueryLeasesRequest{
			Filters: mv1.LeaseFilters{
				Owner: leaseID.Owner,
				DSeq:  leaseID.DSeq + 1,
			},
		}

		res, err = suite.queryClient.Leases(ctx, req)

		require.NoError(t, err)
		require.NotNil(t, res)
		// expect nothing matches
		require.Len(t, res.Leases, 0)
	}
}

func TestGRPCQueryBid(t *testing.T) {
	suite := setupTest(t)

	suite.PrepareMocks(func(ts *state.TestSuite) {
		bkeeper := ts.BankKeeper()

		bkeeper.
			On("SendCoinsFromAccountToModule", mock.Anything, mock.Anything, mock.Anything, mock.Anything).
			Return(nil)
		bkeeper.
			On("SendCoinsFromModuleToAccount", mock.Anything, mock.Anything, mock.Anything, mock.Anything).
			Return(nil)
		bkeeper.
			On("SendCoinsFromModuleToModule", mock.Anything, mock.Anything, mock.Anything, mock.Anything).
			Return(nil)

		bkeeper.On("BurnCoins", mock.Anything, mock.Anything, mock.Anything).
			Return(nil)
	})

	// creating bid
	bid, _ := createBid(t, suite.TestSuite)

	var (
		req    *mvbeta.QueryBidRequest
		expBid mvbeta.Bid
	)

	testCases := []struct {
		msg      string
		malleate func()
		expPass  bool
	}{
		{
			"empty request",
			func() {
				req = &mvbeta.QueryBidRequest{}
			},
			false,
		},
		{
			"invalid request",
			func() {
				req = &mvbeta.QueryBidRequest{
					ID: mv1.BidID{},
				}
			},
			false,
		},
		{
			"bid not found",
			func() {
				req = &mvbeta.QueryBidRequest{
					ID: mv1.BidID{
						Owner:    testutil.AccAddress(t).String(),
						DSeq:     32,
						GSeq:     43,
						OSeq:     25,
						Provider: testutil.AccAddress(t).String(),
					},
				}
			},
			false,
		},
		{
			"success",
			func() {
				req = &mvbeta.QueryBidRequest{ID: bid.ID}
				expBid = bid
			},
			true,
		},
	}

	for _, tc := range testCases {
		t.Run(fmt.Sprintf("Case %s", tc.msg), func(t *testing.T) {
			tc.malleate()
			ctx := suite.ctx

			res, err := suite.queryClient.Bid(ctx, req)

			if tc.expPass {
				require.NoError(t, err)
				require.NotNil(t, res)
				require.Equal(t, expBid, res.Bid)
			} else {
				require.Error(t, err)
				require.Nil(t, res)
			}

		})
	}
}

func TestGRPCQueryBids(t *testing.T) {
	suite := setupTest(t)
	suite.PrepareMocks(func(ts *state.TestSuite) {
		bkeeper := ts.BankKeeper()

		bkeeper.
			On("SendCoinsFromAccountToModule", mock.Anything, mock.Anything, mock.Anything, mock.Anything).
			Return(nil)
		bkeeper.
			On("SendCoinsFromModuleToAccount", mock.Anything, mock.Anything, mock.Anything, mock.Anything).
			Return(nil)
		bkeeper.
			On("SendCoinsFromModuleToModule", mock.Anything, mock.Anything, mock.Anything, mock.Anything).
			Return(nil)

		bkeeper.On("BurnCoins", mock.Anything, mock.Anything, mock.Anything).
			Return(nil)
	})

	// creating bids with different states
	_, _ = createBid(t, suite.TestSuite)
	bid2, _ := createBid(t, suite.TestSuite)
	suite.keeper.OnBidLost(suite.ctx, bid2)

	var req *mvbeta.QueryBidsRequest

	testCases := []struct {
		msg      string
		malleate func()
		expLen   int
	}{
		{
			"query bids without any filters and pagination",
			func() {
				req = &mvbeta.QueryBidsRequest{}
			},
			2,
		},
		{
			"query bids with filters having non existent data",
			func() {
				req = &mvbeta.QueryBidsRequest{
					Filters: mvbeta.BidFilters{
						OSeq:     37,
						State:    mvbeta.BidLost.String(),
						Provider: testutil.AccAddress(t).String(),
					},
				}
			},
			0,
		},
		{
			"query bids with state filter",
			func() {
				req = &mvbeta.QueryBidsRequest{
					Filters: mvbeta.BidFilters{State: mvbeta.BidLost.String()},
				}
			},
			1,
		},
		{
			"query bids with pagination",
			func() {
				req = &mvbeta.QueryBidsRequest{
					Pagination: &sdkquery.PageRequest{Limit: 1},
				}
			},
			1,
		},
	}

	for _, tc := range testCases {
		t.Run(fmt.Sprintf("Case %s", tc.msg), func(t *testing.T) {
			tc.malleate()
			ctx := suite.ctx

			res, err := suite.queryClient.Bids(ctx, req)

			require.NoError(t, err)
			require.NotNil(t, res)
			require.Equal(t, tc.expLen, len(res.Bids))
		})
	}
}

func TestGRPCQueryLease(t *testing.T) {
	suite := setupTest(t)
	suite.PrepareMocks(func(ts *state.TestSuite) {
		bkeeper := ts.BankKeeper()

		bkeeper.
			On("SendCoinsFromAccountToModule", mock.Anything, mock.Anything, mock.Anything, mock.Anything).
			Return(nil)
		bkeeper.
			On("SendCoinsFromModuleToAccount", mock.Anything, mock.Anything, mock.Anything, mock.Anything).
			Return(nil)
		bkeeper.
			On("SendCoinsFromModuleToModule", mock.Anything, mock.Anything, mock.Anything, mock.Anything).
			Return(nil)

		bkeeper.On("BurnCoins", mock.Anything, mock.Anything, mock.Anything).
			Return(nil)
	})

	// creating lease
	leaseID := createLease(t, suite.TestSuite)
	lease, ok := suite.keeper.GetLease(suite.ctx, leaseID)
	require.True(t, ok)

	var (
		req      *mvbeta.QueryLeaseRequest
		expLease mv1.Lease
	)

	testCases := []struct {
		msg      string
		malleate func()
		expPass  bool
	}{
		{
			"empty request",
			func() {
				req = &mvbeta.QueryLeaseRequest{}
			},
			false,
		},
		{
			"invalid request",
			func() {
				req = &mvbeta.QueryLeaseRequest{
					ID: mv1.LeaseID{},
				}
			},
			false,
		},
		{
			"lease not found",
			func() {
				req = &mvbeta.QueryLeaseRequest{
					ID: mv1.LeaseID{
						Owner:    testutil.AccAddress(t).String(),
						DSeq:     32,
						GSeq:     43,
						OSeq:     25,
						Provider: testutil.AccAddress(t).String(),
					},
				}
			},
			false,
		},
		{
			"success",
			func() {
				req = &mvbeta.QueryLeaseRequest{ID: lease.ID}
				expLease = lease
			},
			true,
		},
	}

	for _, tc := range testCases {
		t.Run(fmt.Sprintf("Case %s", tc.msg), func(t *testing.T) {
			tc.malleate()
			ctx := suite.ctx

			res, err := suite.queryClient.Lease(ctx, req)

			if tc.expPass {
				require.NoError(t, err)
				require.NotNil(t, res)
				require.Equal(t, expLease, res.Lease)
			} else {
				require.Error(t, err)
				require.Nil(t, res)
			}

		})
	}
}

func TestGRPCQueryLeases(t *testing.T) {
	suite := setupTest(t)
	suite.PrepareMocks(func(ts *state.TestSuite) {
		bkeeper := ts.BankKeeper()

		bkeeper.
			On("SendCoinsFromAccountToModule", mock.Anything, mock.Anything, mock.Anything, mock.Anything).
			Return(nil)
		bkeeper.
			On("SendCoinsFromModuleToAccount", mock.Anything, mock.Anything, mock.Anything, mock.Anything).
			Return(nil)
		bkeeper.
			On("SendCoinsFromModuleToModule", mock.Anything, mock.Anything, mock.Anything, mock.Anything).
			Return(nil)

		bkeeper.On("BurnCoins", mock.Anything, mock.Anything, mock.Anything).
			Return(nil)
	})

	// creating leases with different states
	leaseID := createLease(t, suite.TestSuite)
	_, ok := suite.keeper.GetLease(suite.ctx, leaseID)
	require.True(t, ok)

	leaseID2 := createLease(t, suite.TestSuite)
	lease2, ok := suite.keeper.GetLease(suite.ctx, leaseID2)
	require.True(t, ok)
	err := suite.keeper.OnLeaseClosed(suite.ctx, lease2, mv1.LeaseClosed, mv1.LeaseClosedReasonUnspecified)
	require.NoError(t, err)

	var req *mvbeta.QueryLeasesRequest

	testCases := []struct {
		msg      string
		malleate func()
		expLen   int
	}{
		{
			"query leases without any filters and pagination",
			func() {
				req = &mvbeta.QueryLeasesRequest{}
			},
			2,
		},
		{
			"query leases with filters having non existent data",
			func() {
				req = &mvbeta.QueryLeasesRequest{
					Filters: mv1.LeaseFilters{
						OSeq:     37,
						State:    mv1.LeaseClosed.String(),
						Provider: testutil.AccAddress(t).String(),
					},
				}
			},
			0,
		},
		{
			"query leases with state filter",
			func() {
				req = &mvbeta.QueryLeasesRequest{
					Filters: mv1.LeaseFilters{State: mv1.LeaseClosed.String()},
				}
			},
			1,
		},
		{
			"query leases with pagination",
			func() {
				req = &mvbeta.QueryLeasesRequest{
					Pagination: &sdkquery.PageRequest{Limit: 1},
				}
			},
			1,
		},
	}

	for _, tc := range testCases {
		t.Run(fmt.Sprintf("Case %s", tc.msg), func(t *testing.T) {
			tc.malleate()
			ctx := suite.ctx

			res, err := suite.queryClient.Leases(ctx, req)

			require.NoError(t, err)
			require.NotNil(t, res)
			require.Equal(t, tc.expLen, len(res.Leases))
		})
	}
}

func TestGRPCQueryProviderLeaseStats(t *testing.T) {
	suite := setupTest(t)
	provider := testutil.AccAddress(t)
	blockTime := time.Date(2026, 6, 22, 10, 0, 0, 0, time.UTC)
	suite.ctx = suite.ctx.WithBlockTime(blockTime)

	ownerClosed := saveActiveLeaseForProvider(t, suite.ctx, suite.keeper, provider)
	require.NoError(t, suite.keeper.OnLeaseClosed(suite.ctx, ownerClosed, mv1.LeaseClosed, mv1.LeaseClosedReasonOwner))

	networkClosed := saveActiveLeaseForProvider(t, suite.ctx, suite.keeper, provider)
	require.NoError(t, suite.keeper.OnLeaseClosed(suite.ctx, networkClosed, mv1.LeaseInsufficientFunds, mv1.LeaseClosedReasonInsufficientFunds))

	unstable := saveActiveLeaseForProvider(t, suite.ctx, suite.keeper, provider)
	require.NoError(t, suite.keeper.OnLeaseClosed(suite.ctx, unstable, mv1.LeaseClosed, mv1.LeaseClosedReasonUnstable))

	manifestTimeout := saveActiveLeaseForProvider(t, suite.ctx, suite.keeper, provider)
	require.NoError(t, suite.keeper.OnLeaseClosed(suite.ctx, manifestTimeout, mv1.LeaseClosed, mv1.LeaseClosedReasonManifestTimeout))

	otherProviderLease := saveActiveLeaseForProvider(t, suite.ctx, suite.keeper, testutil.AccAddress(t))
	require.NoError(t, suite.keeper.OnLeaseClosed(suite.ctx, otherProviderLease, mv1.LeaseClosed, mv1.LeaseClosedReasonUnstable))

	res, err := suite.queryClient.ProviderLeaseStats(suite.ctx, &mvbeta.QueryProviderLeaseStatsRequest{
		Provider: provider.String(),
	})
	require.NoError(t, err)
	require.Equal(t, mv1.ProviderLeaseStats{
		TotalLeases:             4,
		CompletedLeases:         2,
		ProviderFaultedLeases:   2,
		TenantClosedLeases:      1,
		InsufficientFundsLeases: 1,
		ProviderFaults: []mv1.ProviderLeaseStatsByReason{
			{
				Reason: mv1.LeaseClosedReasonUnstable,
				Count:  1,
			},
			{
				Reason: mv1.LeaseClosedReasonManifestTimeout,
				Count:  1,
			},
		},
	}, res.Stats)

	emptyProvider := testutil.AccAddress(t)
	res, err = suite.queryClient.ProviderLeaseStats(suite.ctx, &mvbeta.QueryProviderLeaseStatsRequest{
		Provider: emptyProvider.String(),
	})
	require.NoError(t, err)
	require.Equal(t, mv1.ProviderLeaseStats{}, res.Stats)

	res, err = suite.queryClient.ProviderLeaseStats(suite.ctx, &mvbeta.QueryProviderLeaseStatsRequest{
		Provider: provider.String(),
		Since:    blockTime.Add(time.Second),
	})
	require.NoError(t, err)
	require.Equal(t, mv1.ProviderLeaseStats{}, res.Stats)

	_, err = suite.queryClient.ProviderLeaseStats(suite.ctx, &mvbeta.QueryProviderLeaseStatsRequest{
		Provider: "not-an-address",
	})
	require.Error(t, err)
}

func TestProviderLeaseStatsUnreadableCount(t *testing.T) {
	suite := setupTest(t)
	provider := testutil.AccAddress(t)
	key := collections.Join3(provider.String(), suite.ctx.BlockTime().Unix(), int32(mv1.LeaseClosedReasonOwner))
	bz, err := collections.EncodeKeyWithPrefix(keys.ProviderLeaseStatsPrefix, keys.ProviderLeaseStatsKeyCodec, key)
	require.NoError(t, err)
	suite.ctx.KVStore(suite.keeper.StoreKey()).Set(bz, []byte{1})

	_, err = suite.queryClient.ProviderLeaseStats(suite.ctx, &mvbeta.QueryProviderLeaseStatsRequest{
		Provider: provider.String(),
	})
	require.Equal(t, codes.Internal, status.Code(err))
}
