package keeper

import (
	"testing"

	storetypes "cosmossdk.io/store/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	"github.com/cosmos/cosmos-sdk/x/authz"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
	govv1 "github.com/cosmos/cosmos-sdk/x/gov/types/v1"
	"github.com/stretchr/testify/require"
	protov2 "google.golang.org/protobuf/proto"

	types "pkg.akt.dev/go/node/hold/v1"
)

type fakeTx struct {
	msgs []sdk.Msg
}

func (tx fakeTx) GetMsgs() []sdk.Msg { return tx.msgs }

func (tx fakeTx) GetMsgsV2() ([]protov2.Message, error) { return nil, nil }

// anteRun runs the decorator over a tx holding msgs and reports whether it
// passed the tx on to the next decorator.
func anteRun(env *testEnv, ctx sdk.Context, msgs ...sdk.Msg) (bool, error) {
	called := false
	next := func(ctx sdk.Context, _ sdk.Tx, _ bool) (sdk.Context, error) {
		called = true
		return ctx, nil
	}

	_, err := NewWithdrawAddressDecorator(env.k).AnteHandle(ctx, fakeTx{msgs: msgs}, false, next)

	return called, err
}

func setWithdraw(delegator, to sdk.AccAddress) *distrtypes.MsgSetWithdrawAddress {
	return distrtypes.NewMsgSetWithdrawAddress(delegator, to)
}

func send(from, to sdk.AccAddress) *banktypes.MsgSend {
	return banktypes.NewMsgSend(from, to, uakt(1))
}

func TestWithdrawAddressDecoratorRejectsPendingWallet(t *testing.T) {
	w, x := testAddr(1), testAddr(9)
	env := pendingEnv(t, w)

	called, err := anteRun(env, env.ctx, setWithdraw(w, x))
	require.ErrorIs(t, err, types.ErrPendingWallet)
	require.False(t, called)
}

func TestWithdrawAddressDecoratorRejectsNestedExec(t *testing.T) {
	w, n, g, x := testAddr(1), testAddr(2), testAddr(3), testAddr(9)
	env := pendingEnv(t, w)

	inner := authz.NewMsgExec(g, []sdk.Msg{setWithdraw(w, x)})
	outer := authz.NewMsgExec(g, []sdk.Msg{&inner})

	called, err := anteRun(env, env.ctx, send(w, n), &outer)
	require.ErrorIs(t, err, types.ErrPendingWallet)
	require.False(t, called)
}

// Proposal messages run in gov's EndBlocker, past the ante chain. A wallet
// that granted gov authz over MsgSetWithdrawAddress could otherwise have a
// proposal change its withdraw address.
func TestWithdrawAddressDecoratorRejectsProposal(t *testing.T) {
	w, x := testAddr(1), testAddr(9)
	env := pendingEnv(t, w)
	gov := authtypes.NewModuleAddress(govtypes.ModuleName)

	exec := authz.NewMsgExec(gov, []sdk.Msg{setWithdraw(w, x)})
	proposal, err := govv1.NewMsgSubmitProposal([]sdk.Msg{&exec}, uakt(10), x.String(), "", "change withdraw address", "summary", false)
	require.NoError(t, err)

	called, err := anteRun(env, env.ctx, proposal)
	require.ErrorIs(t, err, types.ErrPendingWallet)
	require.False(t, called)
}

func TestWithdrawAddressDecoratorAllows(t *testing.T) {
	w, n, x := testAddr(1), testAddr(2), testAddr(9)
	env := pendingEnv(t, w)

	called, err := anteRun(env, env.ctx, setWithdraw(n, x))
	require.NoError(t, err)
	require.True(t, called)

	called, err = anteRun(env, env.ctx, send(w, n))
	require.NoError(t, err)
	require.True(t, called)
}

func TestWithdrawAddressDecoratorNoStoreReadForOrdinaryTx(t *testing.T) {
	w, n := testAddr(1), testAddr(2)
	env := pendingEnv(t, w)
	ctx := env.ctx.WithGasMeter(storetypes.NewGasMeter(1_000_000))

	called, err := anteRun(env, ctx, send(w, n))
	require.NoError(t, err)
	require.True(t, called)
	require.Zero(t, ctx.GasMeter().GasConsumed())
}
