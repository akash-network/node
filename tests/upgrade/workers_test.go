//go:build e2e.upgrade

package upgrade

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	errorsmod "cosmossdk.io/errors"
	upgradetypes "cosmossdk.io/x/upgrade/types"
	abci "github.com/cometbft/cometbft/abci/types"
	cmtbytes "github.com/cometbft/cometbft/libs/bytes"
	coretypes "github.com/cometbft/cometbft/rpc/core/types"
	cmttypes "github.com/cometbft/cometbft/types"
	sdkclient "github.com/cosmos/cosmos-sdk/client"
	sdk "github.com/cosmos/cosmos-sdk/types"
	grpctypes "github.com/cosmos/cosmos-sdk/types/grpc"
	sdkquery "github.com/cosmos/cosmos-sdk/types/query"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	"github.com/cosmos/gogoproto/proto"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/metadata"

	cflags "pkg.akt.dev/go/cli/flags"
	atypes "pkg.akt.dev/go/node/audit/v1"
	arpcclient "pkg.akt.dev/go/node/client"
	client "pkg.akt.dev/go/node/client/discovery"
	cltypes "pkg.akt.dev/go/node/client/types"
	clt "pkg.akt.dev/go/node/client/v1beta3"
	dv1 "pkg.akt.dev/go/node/deployment/v1"
	dvbeta "pkg.akt.dev/go/node/deployment/v1beta4"
	htypes "pkg.akt.dev/go/node/hold/v1"
	mv1 "pkg.akt.dev/go/node/market/v1"
	mvbeta "pkg.akt.dev/go/node/market/v1beta5"
	ptypes "pkg.akt.dev/go/node/provider/v1beta4"
	depositv1 "pkg.akt.dev/go/node/types/deposit/v1"
	"pkg.akt.dev/go/sdkutil"
	"pkg.akt.dev/go/sdl"

	akash "pkg.akt.dev/node/v2/app"
	uttypes "pkg.akt.dev/node/v2/tests/upgrade/types"
	v240 "pkg.akt.dev/node/v2/upgrades/software/v2.4.0"
)

func init() {
	uttypes.RegisterPostUpgradeWorker(v240.UpgradeName, &postUpgrade{})
}

const (
	// fees is the uakt validator0 gives test2 and test4 for their fees: 10
	// AKT, 200 txs at txGas and 0.025uakt.
	fees int64 = 10_000_000
	// txGas covers every tx the worker sends, multi-message ones included.
	txGas = 2_000_000
	// txDeadline bounds the wait for a tx to reach a block, about 12 blocks.
	txDeadline = 60 * time.Second
	// txPoll is how often a tx's block is looked for.
	txPoll = 500 * time.Millisecond
)

// postUpgrade tests wallet freezes on the network v2.4.0 upgraded. No test
// key can be pending before the upgrade, so it checks the wallets v2.3.0 left
// pending on the snapshot, then has test2 freeze itself with a lease open and
// close the lease and its deployment.
type postUpgrade struct{}

var _ uttypes.TestWorker = (*postUpgrade)(nil)

func (pu *postUpgrade) Run(ctx context.Context, t *testing.T, params uttypes.TestParams) {
	// The harness passes its top-level t (upgrade_test.go), whose FailNow
	// must not run on this goroutine, so every check runs in a subtest.
	t.Run("hold", func(t *testing.T) {
		newHoldTest(ctx, t, params).run(t)
	})
}

// holdTest carries the clients and what each step leaves for the next ones.
type holdTest struct {
	ctx  context.Context
	cctx sdkclient.Context
	opts []cltypes.ClientOption

	// sdlPath is x/deployment/testdata/deployment.yaml in the sources tested.
	sdlPath string

	// val0 signs as validator0, which funds the test keys.
	val0  clt.Client
	query clt.QueryClient
	hold  htypes.QueryClient

	val0Addr sdk.AccAddress

	// test2 is the tenant that freezes itself; test4 is its provider.
	test2, test4 sdk.AccAddress

	// Set by the setup step.
	tenant   clt.Client // signs as test2
	provider clt.Client // signs as test4
	lease    mv1.LeaseID
}

type holdStep struct {
	name  string
	needs []string
	run   func(t *testing.T)
}

func newHoldTest(ctx context.Context, t *testing.T, params uttypes.TestParams) *holdTest {
	t.Helper()

	encCfg := sdkutil.MakeEncodingConfig()
	akash.ModuleBasics().RegisterInterfaces(encCfg.InterfaceRegistry)

	rpcClient, err := arpcclient.NewClient(ctx, params.Node)
	require.NoError(t, err)

	cctx := sdkclient.Context{}.
		WithCodec(encCfg.Codec).
		WithInterfaceRegistry(encCfg.InterfaceRegistry).
		WithTxConfig(encCfg.TxConfig).
		WithLegacyAmino(encCfg.Amino).
		WithAccountRetriever(authtypes.AccountRetriever{}).
		WithBroadcastMode(cflags.BroadcastBlock).
		WithHomeDir(params.Home).
		WithChainID(params.ChainID).
		WithNodeURI(params.Node).
		WithClient(rpcClient).
		WithSkipConfirmation(true).
		WithKeyringDir(params.Home).
		WithSignModeStr("direct")

	kr, err := sdkclient.NewKeyringFromBackend(cctx, params.KeyringBackend)
	require.NoError(t, err)

	h := &holdTest{
		ctx:  ctx,
		cctx: cctx.WithKeyring(kr),
		opts: []cltypes.ClientOption{
			cltypes.WithGasPrices("0.025uakt"),
			cltypes.WithGas(cltypes.GasSetting{Gas: txGas}),
			cltypes.WithGasAdjustment(2),
		},
		sdlPath: deploymentSDL(params.SourceDir),
	}

	h.val0Addr = h.keyAddress(t, params.From)
	h.test2 = h.keyAddress(t, "test2")
	h.test4 = h.keyAddress(t, "test4")

	h.val0 = h.signer(t, params.From, h.val0Addr)
	h.query = h.val0.Query()
	h.hold = htypes.NewQueryClient(h.cctx)

	return h
}

// run runs the steps in order. A step whose prerequisite did not pass is
// skipped.
func (h *holdTest) run(t *testing.T) {
	steps := []holdStep{
		{name: "carry-over", run: h.carryOver},
		{name: "setup", run: h.setup},
		{name: "freeze", needs: []string{"setup"}, run: h.freeze},
		{name: "close", needs: []string{"freeze"}, run: h.closeDeployment},
	}

	passed := make(map[string]bool, len(steps))
	for _, s := range steps {
		ok := false
		t.Run(s.name, func(t *testing.T) {
			for _, need := range s.needs {
				if !passed[need] {
					t.Skipf("needs %q, which did not pass", need)
				}
			}

			s.run(t)
			ok = !t.Failed()
		})
		passed[s.name] = ok
	}
}

// carryOver checks that the wallets v2.3.0 left pending read as frozen after
// the upgrade, that the upgrade set the params that let them close their
// leases and deployments, and that nobody can send to them.
func (h *holdTest) carryOver(t *testing.T) {
	plan, err := h.query.Upgrade().AppliedPlan(h.ctx, &upgradetypes.QueryAppliedPlanRequest{Name: v240.UpgradeName})
	require.NoError(t, err)
	require.Positivef(t, plan.Height, "upgrade %s has not been applied", v240.UpgradeName)

	before := h.pendingList(t, h.at(plan.Height-1))
	require.NotEmptyf(t, before, "no pending wallets at height %d, before the upgrade", plan.Height-1)

	height := h.committed(t)
	now := h.at(height)
	require.Emptyf(t, walletsDiff(before, h.pendingList(t, now), 5), "pending wallets at height %d, before the upgrade, and at height %d", plan.Height-1, height)

	first := sdk.MustAccAddressFromBech32(before[0])
	last := sdk.MustAccAddressFromBech32(before[len(before)-1])
	for _, w := range []sdk.AccAddress{first, last} {
		require.Truef(t, h.held(t, now, w).Pending, "%s is not frozen at height %d", w, height)
	}

	res, err := h.hold.Params(now, &htypes.QueryParamsRequest{})
	require.NoError(t, err)
	require.Equal(t, htypes.DefaultParams().AllowedMsgs, res.Params.AllowedMsgs, "allowed messages")

	h.sendFails(t, h.val0, htypes.ErrFrozenWallet, banktypes.NewMsgSend(h.val0Addr, first, uakt(1)))

	t.Logf("upgrade %s ran at height %d and carried over %d pending wallets", v240.UpgradeName, plan.Height, len(before))
}

// setup funds test2 and test4, then has test2 lease test4's bid on a
// deployment of x/deployment/testdata/deployment.yaml. test2's uact, which
// bank sends cannot move, comes from tests/upgrade/testnet.json.
func (h *holdTest) setup(t *testing.T) {
	dparams, err := h.query.Deployment().Params(h.ctx, &dvbeta.QueryParamsRequest{})
	require.NoError(t, err)
	deposit, err := dparams.Params.MinDepositFor(sdkutil.DenomUact)
	require.NoError(t, err)

	mparams, err := h.query.Market().Params(h.ctx, &mvbeta.QueryParamsRequest{})
	require.NoError(t, err)
	bidDeposit := sdk.NewCoin(sdkutil.DenomUakt, mparams.Params.BidMinDeposits.AmountOf(sdkutil.DenomUakt))
	require.Truef(t, bidDeposit.IsPositive(), "the market params take no uakt bid deposit: %s", mparams.Params.BidMinDeposits)

	h.send(t, h.val0,
		banktypes.NewMsgSend(h.val0Addr, h.test2, uakt(fees)),
		banktypes.NewMsgSend(h.val0Addr, h.test4, uakt(fees).Add(bidDeposit)),
	)

	uact := h.balances(t, h.ctx, h.test2).AmountOf(sdkutil.DenomUact)
	require.Truef(t, uact.GTE(deposit.Amount), "test2 holds %suact, less than the deployment deposit %s; tests/upgrade/testnet.json funds it", uact, deposit)

	h.tenant = h.signer(t, "test2", h.test2)
	h.provider = h.signer(t, "test4", h.test4)

	groups, hash := sdlGroups(t, h.sdlPath)
	did := dv1.DeploymentID{Owner: h.test2.String(), DSeq: uint64(h.committed(t))} //nolint:gosec // heights are positive
	h.send(t, h.tenant, newDeployment(did, groups, hash, deposit))

	order := h.openOrder(t, did)
	bid := newBid(order, h.test4, bidDeposit)
	h.send(t, h.provider, newProvider(h.test4, order.Spec), bid)

	h.send(t, h.tenant, &mvbeta.MsgCreateLease{BidID: bid.ID})
	h.lease = bid.ID.LeaseID()

	res, err := h.query.Market().Lease(h.ctx, &mvbeta.QueryLeaseRequest{ID: h.lease})
	require.NoError(t, err)
	require.Equalf(t, mv1.LeaseActive, res.Lease.State, "lease %s", h.lease)

	t.Logf("test2 leased %s, deposit %s", h.lease, deposit)
}

// freeze has test2 freeze itself with its lease open, then checks that it
// can neither freeze again nor send, and that nobody can send to it.
func (h *holdTest) freeze(t *testing.T) {
	freeze := &htypes.MsgFreeze{Address: h.test2.String()}

	h.send(t, h.tenant, freeze)
	require.True(t, h.held(t, h.ctx, h.test2).Pending, "test2 is frozen")

	h.sendFails(t, h.tenant, htypes.ErrFrozenWallet, freeze)
	h.sendFails(t, h.tenant, htypes.ErrFrozenWallet, banktypes.NewMsgSend(h.test2, h.val0Addr, uakt(1)))
	h.sendFails(t, h.val0, htypes.ErrFrozenWallet, banktypes.NewMsgSend(h.val0Addr, h.test2, uakt(1)))
}

// closeDeployment checks that test2, frozen, can still close its lease and
// then its deployment, and that the deployment's deposit comes back to it.
func (h *holdTest) closeDeployment(t *testing.T) {
	// The freeze step's CheckTx rejections left the old client's sequence ahead of the chain's.
	h.tenant = h.signer(t, "test2", h.test2)

	before := h.balances(t, h.ctx, h.test2).AmountOf(sdkutil.DenomUact)

	h.send(t, h.tenant, &mvbeta.MsgCloseLease{ID: h.lease, Reason: mv1.LeaseClosedReasonOwner})
	h.send(t, h.tenant, &dvbeta.MsgCloseDeployment{ID: h.lease.DeploymentID()})

	after := h.balances(t, h.ctx, h.test2).AmountOf(sdkutil.DenomUact)
	require.Truef(t, after.GT(before), "test2 held %suact before closing its lease and deployment and %suact after", before, after)

	t.Logf("closing the deployment returned %suact to test2", after.Sub(before))
}

func (h *holdTest) keyAddress(t *testing.T, name string) sdk.AccAddress {
	t.Helper()

	rec, err := h.cctx.Keyring.Key(name)
	require.NoError(t, err)
	addr, err := rec.GetAddress()
	require.NoError(t, err)

	return addr
}

// signer returns a client that signs as the key name. Its account must exist.
func (h *holdTest) signer(t *testing.T, name string, addr sdk.AccAddress) clt.Client {
	t.Helper()

	cctx := h.cctx.WithFrom(name).WithFromName(name).WithFromAddress(addr)

	cl, err := client.DiscoverClient(h.ctx, cctx, h.opts...)
	require.NoError(t, err)

	return cl
}

// at pins the queries made with the returned context to height.
func (h *holdTest) at(height int64) context.Context {
	return metadata.AppendToOutgoingContext(h.ctx, grpctypes.GRPCBlockHeightHeader, strconv.FormatInt(height, 10))
}

// committed returns the height of the last block the app committed. The
// node's status reports the blocks it stored, which runs ahead of the app
// while it executes and commits a block, and the app refuses queries above
// its committed height.
func (h *holdTest) committed(t *testing.T) int64 {
	t.Helper()

	height, err := h.committedHeight(h.ctx)
	require.NoError(t, err)

	return height
}

func (h *holdTest) committedHeight(ctx context.Context) (int64, error) {
	info, err := h.cctx.Client.ABCIInfo(ctx)
	if err != nil {
		return 0, err
	}

	return info.Response.LastBlockHeight, nil
}

func (h *holdTest) balances(t *testing.T, ctx context.Context, addr sdk.AccAddress) sdk.Coins {
	t.Helper()

	res, err := h.query.Bank().AllBalances(ctx, &banktypes.QueryAllBalancesRequest{Address: addr.String()})
	require.NoError(t, err)

	return res.Balances
}

// held returns hold's record of wallet: the coins it holds for the wallet and
// whether the wallet is frozen.
func (h *holdTest) held(t *testing.T, ctx context.Context, wallet sdk.AccAddress) *htypes.QueryBalanceResponse {
	t.Helper()

	res, err := h.hold.Balance(ctx, &htypes.QueryBalanceRequest{Address: wallet.String()})
	require.NoError(t, err)

	return res
}

// pendingList returns hold's pending wallets at the height ctx pins, in key
// order.
func (h *holdTest) pendingList(t *testing.T, ctx context.Context) []string {
	t.Helper()

	var wallets []string
	var next []byte
	for {
		res, err := h.hold.PendingWallets(ctx, &htypes.QueryPendingWalletsRequest{Pagination: &sdkquery.PageRequest{Key: next, Limit: 1000}})
		require.NoError(t, err)

		wallets = append(wallets, res.Wallets...)

		if res.Pagination == nil || len(res.Pagination.NextKey) == 0 {
			return wallets
		}
		next = res.Pagination.NextKey
	}
}

// walletsDiff describes how the wallet list after differs from before, naming
// at most limit wallets each way, or returns "" if the lists are equal. Lists
// of thousands of wallets would make a full diff unreadable.
func walletsDiff(before, after []string, limit int) string {
	if slices.Equal(before, after) {
		return ""
	}

	first := 0
	for first < len(before) && first < len(after) && before[first] == after[first] {
		first++
	}

	return fmt.Sprintf("%d wallets before, %d after, first difference at index %d; missing after: %s; new after: %s",
		len(before), len(after), first,
		listWallets(missingWallets(before, after), limit),
		listWallets(missingWallets(after, before), limit))
}

// missingWallets returns the wallets of from that in does not list, in from's
// order.
func missingWallets(from, in []string) []string {
	listed := make(map[string]bool, len(in))
	for _, wallet := range in {
		listed[wallet] = true
	}

	var missing []string
	for _, wallet := range from {
		if !listed[wallet] {
			missing = append(missing, wallet)
		}
	}

	return missing
}

// listWallets formats at most limit of wallets, and how many it leaves out.
func listWallets(wallets []string, limit int) string {
	if len(wallets) <= limit {
		return fmt.Sprint(wallets)
	}

	return fmt.Sprintf("%v and %d more", wallets[:limit], len(wallets)-limit)
}

// openOrder returns the open order of the deployment's only group.
func (h *holdTest) openOrder(t *testing.T, id dv1.DeploymentID) mvbeta.Order {
	t.Helper()

	res, err := h.query.Market().Orders(h.ctx, &mvbeta.QueryOrdersRequest{
		Filters: mvbeta.OrderFilters{Owner: id.Owner, DSeq: id.DSeq, State: mvbeta.OrderOpen.String()},
	})
	require.NoError(t, err)
	require.Lenf(t, res.Orders, 1, "open orders of deployment %s", id)

	return res.Orders[0]
}

// findTx scans the blocks committed from height on for the tx with hash,
// until deadline, and returns the tx's result. The test network keeps block
// results but does not index txs, so a tx's outcome can only be read from
// the block that committed it.
func (h *holdTest) findTx(ctx context.Context, hash string, height int64, deadline time.Time) (*sdk.TxResponse, error) {
	for {
		committed, err := h.committedHeight(ctx)
		if err != nil {
			return nil, err
		}

		for ; height <= committed; height++ {
			block, err := h.cctx.Client.Block(ctx, &height)
			if err != nil {
				return nil, fmt.Errorf("block %d: %w", height, err)
			}

			for i, tx := range block.Block.Txs {
				if !strings.EqualFold(cmtbytes.HexBytes(tx.Hash()).String(), hash) {
					continue
				}

				results, err := h.cctx.Client.BlockResults(ctx, &height)
				if err != nil {
					return nil, fmt.Errorf("results of block %d: %w", height, err)
				}

				if i >= len(results.TxsResults) {
					return nil, fmt.Errorf("block %d has %d txs but %d tx results", height, len(block.Block.Txs), len(results.TxsResults))
				}

				r := results.TxsResults[i]

				return &sdk.TxResponse{
					Height:    height,
					TxHash:    hash,
					Codespace: r.Codespace,
					Code:      r.Code,
					RawLog:    r.Log,
					GasWanted: r.GasWanted,
					GasUsed:   r.GasUsed,
					Events:    r.Events,
				}, nil
			}
		}

		if !time.Now().Before(deadline) {
			return nil, fmt.Errorf("tx %s is in no block up to the committed height %d at %s", hash, committed, deadline.Format(time.RFC3339))
		}

		time.Sleep(txPoll)
	}
}

// broadcast sends msgs signed by cl without waiting on the node, then reads
// the tx's result from the block that commits it. broadcast_tx_commit gives
// up after 10s, and with tx indexing off the client cannot look the tx up
// afterwards, so a slow block would fail a tx that went through. An error
// means the tx reached no block: CheckTx rejected it or the broadcast failed.
func (h *holdTest) broadcast(t *testing.T, cl clt.Client, msgs ...sdk.Msg) (*sdk.TxResponse, error) {
	t.Helper()

	from := h.committed(t)

	resp, err := cl.Tx().BroadcastMsgs(h.ctx, msgs, clt.WithBroadcastMode(clt.BroadcastSync))
	res, _ := resp.(*sdk.TxResponse)
	if err != nil {
		return res, err
	}
	require.NotNilf(t, res, "tx response is a %T", resp)

	found, err := h.findTx(h.ctx, res.TxHash, from+1, time.Now().Add(txDeadline))
	require.NoError(t, err)

	return found, nil
}

// send broadcasts msgs signed by cl and requires the tx to succeed.
func (h *holdTest) send(t *testing.T, cl clt.Client, msgs ...sdk.Msg) *sdk.TxResponse {
	t.Helper()

	res, err := h.broadcast(t, cl, msgs...)
	if res != nil {
		require.NoErrorf(t, err, "tx rejected (%s %d): %s", res.Codespace, res.Code, res.RawLog)
	} else {
		require.NoError(t, err)
	}

	require.Zerof(t, res.Code, "tx failed in block %d (%s %d): %s", res.Height, res.Codespace, res.Code, res.RawLog)

	return res
}

// sendFails broadcasts msgs signed by cl and requires the tx to fail with
// want, in CheckTx or in the block that commits it.
func (h *holdTest) sendFails(t *testing.T, cl clt.Client, want *errorsmod.Error, msgs ...sdk.Msg) {
	t.Helper()

	res, err := h.broadcast(t, cl, msgs...)
	if err != nil {
		require.ErrorIs(t, err, want)
	}

	require.NotNil(t, res, "tx response")
	require.Equal(t, want.Codespace(), res.Codespace, res.RawLog)
	require.Equal(t, want.ABCICode(), res.Code, res.RawLog)
}

// deploymentSDL returns the path of the SDL the setup step deploys, in the
// sources at root.
func deploymentSDL(root string) string {
	return filepath.Join(root, "x", "deployment", "testdata", "deployment.yaml")
}

// sdlGroups returns the deployment groups of the SDL at path and its version
// hash.
func sdlGroups(t *testing.T, path string) (dvbeta.GroupSpecs, []byte) {
	t.Helper()

	m, err := sdl.ReadFile(path)
	require.NoErrorf(t, err, "read %s", path)

	groups, err := m.DeploymentGroups()
	require.NoError(t, err)

	hash, err := m.Version()
	require.NoError(t, err)

	return groups, hash
}

// newDeployment creates the deployment id of groups, paying deposit from the
// owner's balance.
func newDeployment(id dv1.DeploymentID, groups dvbeta.GroupSpecs, hash []byte, deposit sdk.Coin) *dvbeta.MsgCreateDeployment {
	return &dvbeta.MsgCreateDeployment{
		ID:      id,
		Groups:  groups,
		Hash:    hash,
		Deposit: depositv1.Deposit{Amount: deposit, Sources: depositv1.Sources{depositv1.SourceBalance}},
	}
}

// newProvider registers owner as a provider with the attributes the group's
// placement requires, so it can bid on the group's orders.
func newProvider(owner sdk.AccAddress, group dvbeta.GroupSpec) *ptypes.MsgCreateProvider {
	return &ptypes.MsgCreateProvider{
		Owner:      owner.String(),
		HostURI:    "https://provider.localakash:8443",
		Attributes: group.Requirements.Attributes,
	}
}

// newBid bids the order's price for the order's resources, paying deposit
// from the provider's balance.
func newBid(order mvbeta.Order, provider sdk.AccAddress, deposit sdk.Coin) *mvbeta.MsgCreateBid {
	offer := make(mvbeta.ResourcesOffer, 0, len(order.Spec.Resources))
	for _, ru := range order.Spec.Resources {
		offer = append(offer, mvbeta.ResourceOffer{Resources: ru.Resources, Count: ru.Count})
	}

	return &mvbeta.MsgCreateBid{
		ID:             mv1.MakeBidID(order.ID, provider),
		Price:          order.Price(),
		Deposit:        depositv1.Deposit{Amount: deposit, Sources: depositv1.Sources{depositv1.SourceBalance}},
		ResourcesOffer: offer,
	}
}

func uakt(n int64) sdk.Coins {
	return sdk.NewCoins(sdk.NewInt64Coin(sdkutil.DenomUakt, n))
}

// fakeNode answers the CometBFT RPC calls the worker's helpers make; any
// other call panics. Each ABCIInfo call commits the next height in
// committed, and the last one repeats. Blocks and their results are served
// only up to the height committed so far.
type fakeNode struct {
	sdkclient.CometRPC

	stored    int64
	committed []int64
	calls     int
	current   int64
	txs       map[int64]cmttypes.Txs
	results   map[int64][]*abci.ExecTxResult
}

func (f *fakeNode) Status(context.Context) (*coretypes.ResultStatus, error) {
	return &coretypes.ResultStatus{SyncInfo: coretypes.SyncInfo{LatestBlockHeight: f.stored}}, nil
}

func (f *fakeNode) ABCIInfo(context.Context) (*coretypes.ResultABCIInfo, error) {
	f.current = f.committed[min(f.calls, len(f.committed)-1)]
	f.calls++

	return &coretypes.ResultABCIInfo{Response: abci.ResponseInfo{LastBlockHeight: f.current}}, nil
}

func (f *fakeNode) Block(_ context.Context, height *int64) (*coretypes.ResultBlock, error) {
	if *height > f.current {
		return nil, fmt.Errorf("block %d is not committed; committed height is %d", *height, f.current)
	}

	return &coretypes.ResultBlock{Block: &cmttypes.Block{Data: cmttypes.Data{Txs: f.txs[*height]}}}, nil
}

func (f *fakeNode) BlockResults(_ context.Context, height *int64) (*coretypes.ResultBlockResults, error) {
	if *height > f.current {
		return nil, fmt.Errorf("no results for height %d; committed height is %d", *height, f.current)
	}

	return &coretypes.ResultBlockResults{Height: *height, TxsResults: f.results[*height]}, nil
}

// Pinned reads use the height the app committed. The node stores a block
// before the app executes and commits it, and the app refuses queries above
// its committed height.
func TestHoldPinsCommittedHeight(t *testing.T) {
	node := &fakeNode{stored: 101, committed: []int64{100}}
	h := &holdTest{ctx: context.Background(), cctx: sdkclient.Context{}.WithClient(node)}

	require.Equal(t, int64(100), h.committed(t))
}

// findTx reads a tx's result from the block that committed it, waiting for
// that block, and never reads past the committed height.
func TestHoldFindsTxInCommittedBlocks(t *testing.T) {
	ours := cmttypes.Tx("ours")
	held := abci.Event{
		Type:       proto.MessageName(&htypes.EventFundsHeld{}),
		Attributes: []abci.EventAttribute{{Key: "wallet", Value: `"akash1lrnw4zp0etztt3yjvfpct3vmz0tztr9lgz4zwf"`}},
	}

	node := &fakeNode{
		stored:    13,
		committed: []int64{10, 11, 12},
		txs: map[int64]cmttypes.Txs{
			11: {cmttypes.Tx("other")},
			12: {cmttypes.Tx("first"), ours},
		},
		results: map[int64][]*abci.ExecTxResult{
			11: {{}},
			12: {{}, {Code: 4, Codespace: "sdk", Log: "unauthorized", Events: []abci.Event{held}}},
		},
	}
	h := &holdTest{ctx: context.Background(), cctx: sdkclient.Context{}.WithClient(node)}

	res, err := h.findTx(h.ctx, cmtbytes.HexBytes(ours.Hash()).String(), 11, time.Now().Add(time.Minute))
	require.NoError(t, err)
	require.Equal(t, int64(12), res.Height)
	require.Equal(t, "sdk", res.Codespace)
	require.Equal(t, uint32(4), res.Code)
	require.Equal(t, "unauthorized", res.RawLog)
	require.Equal(t, []abci.Event{held}, res.Events)
}

// findTx gives up at its deadline and names the tx it waited for.
func TestHoldFindTxGivesUp(t *testing.T) {
	node := &fakeNode{
		stored:    11,
		committed: []int64{11},
		txs:       map[int64]cmttypes.Txs{11: {cmttypes.Tx("other")}},
		results:   map[int64][]*abci.ExecTxResult{11: {{}}},
	}
	h := &holdTest{ctx: context.Background(), cctx: sdkclient.Context{}.WithClient(node)}
	hash := cmtbytes.HexBytes(cmttypes.Tx("ours").Hash()).String()

	_, err := h.findTx(h.ctx, hash, 11, time.Now())
	require.ErrorContains(t, err, hash)
}

// A mismatch between the pending lists before and after the upgrade, each of
// thousands of wallets, names a few wallets each way instead of both lists.
func TestHoldWalletsDiff(t *testing.T) {
	before := make([]string, 0, 100)
	for i := range 100 {
		before = append(before, fmt.Sprintf("w%03d", i))
	}

	require.Empty(t, walletsDiff(before, slices.Clone(before), 3))

	after := append(slices.Clone(before[:10]), before[11:]...)
	after = append(after, "x")
	require.Equal(t,
		"100 wallets before, 100 after, first difference at index 10; missing after: [w010]; new after: [x]",
		walletsDiff(before, after, 3))

	require.Equal(t,
		"100 wallets before, 0 after, first difference at index 0; missing after: [w000 w001 w002] and 97 more; new after: []",
		walletsDiff(before, nil, 3))
}

// The messages the setup step builds from x/deployment/testdata/deployment.yaml
// pass the checks the deployment and market handlers make: the deployment is
// priced and deposited in uact, and a new provider, with no audited
// attributes, meets the order and bids within it.
func TestHoldSetupMatchesSDL(t *testing.T) {
	groups, hash := sdlGroups(t, deploymentSDL(filepath.Join("..", "..")))
	require.Len(t, groups, 1)
	require.Equal(t, sdkutil.DenomUact, groups[0].Price().Denom)

	tenant := sdk.AccAddress(bytes.Repeat([]byte{2}, 20))
	provider := sdk.AccAddress(bytes.Repeat([]byte{4}, 20))

	deployment := newDeployment(dv1.DeploymentID{Owner: tenant.String(), DSeq: 1}, groups, hash, sdk.NewInt64Coin(sdkutil.DenomUact, 500_000))
	require.NoError(t, deployment.ValidateBasic())

	order := mvbeta.Order{
		ID:    mv1.MakeOrderID(dv1.MakeGroupID(deployment.ID, 1), 1),
		State: mvbeta.OrderOpen,
		Spec:  groups[0],
	}

	create := newProvider(provider, order.Spec)
	require.NoError(t, create.ValidateBasic())
	require.True(t, order.MatchRequirements([]atypes.AuditedProvider{{Owner: create.Owner, Attributes: create.Attributes}}), "the provider meets the placement")
	require.True(t, order.MatchResourcesRequirements(create.Attributes), "the provider has the capabilities the resources need")

	bid := newBid(order, provider, sdk.NewInt64Coin(sdkutil.DenomUakt, 500_000))
	require.NoError(t, bid.ValidateBasic())
	require.False(t, order.Price().IsLT(bid.Price), "the bid is within the order's price")
	require.True(t, bid.ResourcesOffer.MatchGSpec(order.Spec), "the bid offers the order's resources")
}
