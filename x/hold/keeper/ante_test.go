package keeper

import (
	"context"
	"testing"

	storetypes "cosmossdk.io/store/types"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	"github.com/cosmos/cosmos-sdk/x/authz"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
	govv1 "github.com/cosmos/cosmos-sdk/x/gov/types/v1"
	"github.com/stretchr/testify/require"
	protov2 "google.golang.org/protobuf/proto"

	dv1 "pkg.akt.dev/go/node/deployment/v1"
	dvbeta "pkg.akt.dev/go/node/deployment/v1beta4"
	types "pkg.akt.dev/go/node/hold/v1"
	mv1 "pkg.akt.dev/go/node/market/v1"
	mvbeta "pkg.akt.dev/go/node/market/v1beta5"
)

// fakeTx holds msgs, with fees that payer pays and granter grants. Either may
// be empty.
type fakeTx struct {
	msgs    []sdk.Msg
	payer   sdk.AccAddress
	granter sdk.AccAddress
}

func (tx fakeTx) GetMsgs() []sdk.Msg { return tx.msgs }

func (tx fakeTx) GetMsgsV2() ([]protov2.Message, error) { return nil, nil }

func (tx fakeTx) GetGas() uint64 { return 0 }

func (tx fakeTx) GetFee() sdk.Coins { return nil }

func (tx fakeTx) FeePayer() []byte { return tx.payer }

func (tx fakeTx) FeeGranter() []byte { return tx.granter }

// anteEnv returns a test environment in which wallets are frozen and the
// default params are stored, as on chain.
func anteEnv(t *testing.T, wallets ...sdk.AccAddress) *testEnv {
	t.Helper()

	env := frozenEnv(t, wallets...)
	require.NoError(t, env.k.SetParams(env.ctx, types.DefaultParams()))

	return env
}

// anteRunTx runs the decorator over tx and reports whether it passed the tx
// on to the next decorator.
func anteRunTx(env *testEnv, ctx sdk.Context, tx fakeTx) (bool, error) {
	called := false
	next := func(ctx sdk.Context, _ sdk.Tx, _ bool) (sdk.Context, error) {
		called = true
		return ctx, nil
	}

	_, err := NewFreezeDecorator(env.k, env.cdc).AnteHandle(ctx, tx, false, next)

	return called, err
}

// anteRun runs the decorator over a tx holding msgs, with no fee payer or
// granter, and reports whether it passed the tx on to the next decorator.
func anteRun(env *testEnv, ctx sdk.Context, msgs ...sdk.Msg) (bool, error) {
	return anteRunTx(env, ctx, fakeTx{msgs: msgs})
}

func setWithdraw(delegator, to sdk.AccAddress) *distrtypes.MsgSetWithdrawAddress {
	return distrtypes.NewMsgSetWithdrawAddress(delegator, to)
}

func send(from, to sdk.AccAddress) *banktypes.MsgSend {
	return banktypes.NewMsgSend(from, to, uakt(1))
}

func closeDeployment(owner sdk.AccAddress) *dvbeta.MsgCloseDeployment {
	return dvbeta.NewMsgCloseDeployment(dv1.DeploymentID{Owner: owner.String(), DSeq: 1})
}

func closeLease(owner, provider sdk.AccAddress) *mvbeta.MsgCloseLease {
	return mvbeta.NewMsgCloseLease(mv1.LeaseID{Owner: owner.String(), DSeq: 1, GSeq: 1, OSeq: 1, Provider: provider.String()})
}

func msgExec(grantee sdk.AccAddress, msgs ...sdk.Msg) *authz.MsgExec {
	exec := authz.NewMsgExec(grantee, msgs)
	return &exec
}

func msgFreeze(wallet sdk.AccAddress) *types.MsgFreeze {
	return &types.MsgFreeze{Address: wallet.String()}
}

func submitProposal(t *testing.T, proposer sdk.AccAddress, msgs ...sdk.Msg) *govv1.MsgSubmitProposal {
	t.Helper()

	proposal, err := govv1.NewMsgSubmitProposal(msgs, uakt(10), proposer.String(), "", "title", "summary", false)
	require.NoError(t, err)

	return proposal
}

func TestFreezeDecoratorAllowsListedMessages(t *testing.T) {
	w, p := testAddr(1), testAddr(5)
	env := anteEnv(t, w)

	for _, msg := range []sdk.Msg{closeDeployment(w), closeLease(w, p)} {
		called, err := anteRun(env, env.ctx, msg)
		require.NoError(t, err, sdk.MsgTypeURL(msg))
		require.True(t, called, sdk.MsgTypeURL(msg))
	}
}

func TestFreezeDecoratorRejectsUnlisted(t *testing.T) {
	w, n, g, x := testAddr(1), testAddr(2), testAddr(3), testAddr(9)
	gov := authtypes.NewModuleAddress(govtypes.ModuleName)

	tests := []struct {
		name string
		msgs []sdk.Msg
		url  string
	}{
		{name: "send", msgs: []sdk.Msg{send(w, n)}, url: "/cosmos.bank.v1beta1.MsgSend"},
		{name: "withdraw address", msgs: []sdk.Msg{setWithdraw(w, x)}, url: "/cosmos.distribution.v1beta1.MsgSetWithdrawAddress"},
		{
			name: "withdraw address in nested exec",
			msgs: []sdk.Msg{send(n, x), msgExec(g, msgExec(g, setWithdraw(w, x)))},
			url:  "/cosmos.distribution.v1beta1.MsgSetWithdrawAddress",
		},
		// Proposal messages run in gov's EndBlocker, past the ante chain. A
		// wallet that granted gov authz over MsgSetWithdrawAddress could
		// otherwise have a proposal change its withdraw address.
		{
			name: "withdraw address in proposal",
			msgs: []sdk.Msg{submitProposal(t, x, msgExec(gov, setWithdraw(w, x)))},
			url:  "/cosmos.distribution.v1beta1.MsgSetWithdrawAddress",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := anteEnv(t, w)

			called, err := anteRun(env, env.ctx, tc.msgs...)
			require.ErrorIs(t, err, types.ErrFrozenWallet)
			require.ErrorContains(t, err, w.String())
			require.ErrorContains(t, err, tc.url)
			require.False(t, called)
		})
	}
}

func TestFreezeDecoratorRejectsMixedTx(t *testing.T) {
	w, n := testAddr(1), testAddr(2)
	env := anteEnv(t, w)

	called, err := anteRun(env, env.ctx, closeDeployment(w), send(w, n))
	require.ErrorIs(t, err, types.ErrFrozenWallet)
	require.False(t, called)
}

// A grantee or proposer signs its container, and the wallets that inner
// messages name sign those. Each signer counts at its own depth.
func TestFreezeDecoratorChecksNestedMessages(t *testing.T) {
	w, n, x := testAddr(1), testAddr(2), testAddr(9)
	gov := authtypes.NewModuleAddress(govtypes.ModuleName)

	tests := []struct {
		name    string
		msg     sdk.Msg
		wantErr bool
	}{
		{name: "exec by n around w's close", msg: msgExec(n, closeDeployment(w))},
		{name: "exec by n around w's send", msg: msgExec(n, send(w, x)), wantErr: true},
		{name: "exec by w around n's send", msg: msgExec(w, send(n, x)), wantErr: true},
		{name: "proposal by n around gov's exec of w's send", msg: submitProposal(t, n, msgExec(gov, send(w, x))), wantErr: true},
		{name: "proposal by w", msg: submitProposal(t, w), wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := anteEnv(t, w)

			called, err := anteRun(env, env.ctx, tc.msg)
			if tc.wantErr {
				require.ErrorIs(t, err, types.ErrFrozenWallet)
				require.ErrorContains(t, err, w.String())
				require.False(t, called)
			} else {
				require.NoError(t, err)
				require.True(t, called)
			}
		})
	}
}

// Governance may allow a container. Its inner messages are still checked.
func TestFreezeDecoratorChecksInsideAllowedContainer(t *testing.T) {
	w, x := testAddr(1), testAddr(9)
	env := anteEnv(t, w)
	require.NoError(t, env.k.SetParams(env.ctx, types.Params{AllowedMsgs: []string{
		"/cosmos.authz.v1beta1.MsgExec",
		"/akash.deployment.v1beta4.MsgCloseDeployment",
	}}))

	called, err := anteRun(env, env.ctx, msgExec(w, closeDeployment(w)))
	require.NoError(t, err)
	require.True(t, called)

	called, err = anteRun(env, env.ctx, msgExec(w, send(w, x)))
	require.ErrorIs(t, err, types.ErrFrozenWallet)
	require.ErrorContains(t, err, "/cosmos.bank.v1beta1.MsgSend")
	require.False(t, called)
}

// An inner message that cannot be read fails the transaction: one of an
// unknown type with no cached value, one whose signer is not an address, and
// a MsgFreeze whose wallet is not an address.
func TestFreezeDecoratorRejectsUndecodableExec(t *testing.T) {
	w, n := testAddr(1), testAddr(2)

	tests := []struct {
		name    string
		exec    *authz.MsgExec
		wantErr error
		cause   string
	}{
		{
			name: "unknown type",
			exec: &authz.MsgExec{
				Grantee: n.String(),
				Msgs:    []*codectypes.Any{{TypeUrl: "/akash.nope.v1.MsgNope", Value: []byte{1, 2, 3}}},
			},
			wantErr: sdkerrors.ErrInvalidRequest,
			cause:   "not a sdk.MsgRequest",
		},
		{
			name:  "signer not an address",
			exec:  msgExec(n, &banktypes.MsgSend{FromAddress: "nope", ToAddress: n.String(), Amount: uakt(1)}),
			cause: "decoding bech32 failed",
		},
		{
			name:  "frozen wallet not an address",
			exec:  msgExec(n, &types.MsgFreeze{Address: "nope"}),
			cause: "decoding bech32 failed",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := anteEnv(t, w)

			var called bool
			var err error
			require.NotPanics(t, func() { called, err = anteRun(env, env.ctx, tc.exec) })
			require.NotErrorIs(t, err, types.ErrFrozenWallet)
			require.ErrorContains(t, err, tc.cause)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
			}
			require.False(t, called)
		})
	}
}

func TestFreezeDecoratorFees(t *testing.T) {
	w, n, x := testAddr(1), testAddr(2), testAddr(9)

	tests := []struct {
		name    string
		tx      fakeTx
		wantErr bool
	}{
		{name: "w pays for its close", tx: fakeTx{payer: w, msgs: []sdk.Msg{closeDeployment(w)}}},
		{name: "w pays for n's send", tx: fakeTx{payer: w, msgs: []sdk.Msg{send(n, x)}}, wantErr: true},
		// n's send passes the signer rule; only the fee rule stops it.
		{name: "w pays for its close and n's send", tx: fakeTx{payer: w, msgs: []sdk.Msg{closeDeployment(w), send(n, x)}}, wantErr: true},
		{name: "w grants the fees of n's send", tx: fakeTx{granter: w, msgs: []sdk.Msg{send(n, x)}}, wantErr: true},
		{name: "w grants the fees of n's close", tx: fakeTx{granter: w, msgs: []sdk.Msg{closeLease(n, x)}}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := anteEnv(t, w)

			called, err := anteRunTx(env, env.ctx, tc.tx)
			if tc.wantErr {
				require.ErrorIs(t, err, types.ErrFrozenWallet)
				require.ErrorContains(t, err, w.String())
				require.False(t, called)
			} else {
				require.NoError(t, err)
				require.True(t, called)
			}
		})
	}
}

// A transaction that freezes a wallet, at any depth, treats the wallet as
// frozen throughout, before and after its MsgFreeze, so it cannot also do what
// a frozen wallet cannot: here, set the withdraw address the freeze clears.
// Only that MsgFreeze is exempt, and only for a wallet not frozen yet. w and n
// are not frozen unless a row says so.
func TestFreezeDecoratorTxThatFreezes(t *testing.T) {
	w, n, x := testAddr(1), testAddr(2), testAddr(9)
	gov := authtypes.NewModuleAddress(govtypes.ModuleName)
	withdrawURL := "/cosmos.distribution.v1beta1.MsgSetWithdrawAddress"

	tests := []struct {
		name   string
		frozen []sdk.AccAddress
		tx     fakeTx
		// url is the type URL the rejection names; empty if the tx passes.
		url string
	}{
		{name: "freeze, then withdraw address", tx: fakeTx{msgs: []sdk.Msg{msgFreeze(w), setWithdraw(w, x)}}, url: withdrawURL},
		// Strict on purpose: the whole transaction treats w as frozen.
		{name: "withdraw address, then freeze", tx: fakeTx{msgs: []sdk.Msg{setWithdraw(w, x), msgFreeze(w)}}, url: withdrawURL},
		{name: "both in an exec by n", tx: fakeTx{msgs: []sdk.Msg{msgExec(n, msgFreeze(w), setWithdraw(w, x))}}, url: withdrawURL},
		{
			name: "freeze beside a proposal by n around gov's exec of w's withdraw address",
			tx:   fakeTx{msgs: []sdk.Msg{msgFreeze(w), submitProposal(t, n, msgExec(gov, setWithdraw(w, x)))}},
			url:  withdrawURL,
		},
		{name: "w pays for its freeze", tx: fakeTx{payer: w, msgs: []sdk.Msg{msgFreeze(w)}}},
		{name: "w pays for its freeze and close", tx: fakeTx{payer: w, msgs: []sdk.Msg{msgFreeze(w), closeDeployment(w)}}},
		{
			name: "w pays for its freeze and n's send",
			tx:   fakeTx{payer: w, msgs: []sdk.Msg{msgFreeze(w), send(n, x)}},
			url:  "/cosmos.bank.v1beta1.MsgSend",
		},
		// The ante handler rejects it before the fee is deducted.
		{
			name:   "w already frozen",
			frozen: []sdk.AccAddress{w},
			tx:     fakeTx{payer: w, msgs: []sdk.Msg{msgFreeze(w)}},
			url:    "/akash.hold.v1.MsgFreeze",
		},
		{name: "n freezes itself", tx: fakeTx{payer: n, msgs: []sdk.Msg{msgFreeze(n)}}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := anteEnv(t, tc.frozen...)

			called, err := anteRunTx(env, env.ctx, tc.tx)
			if tc.url != "" {
				require.ErrorIs(t, err, types.ErrFrozenWallet)
				require.ErrorContains(t, err, w.String())
				require.ErrorContains(t, err, tc.url)
				require.False(t, called)
			} else {
				require.NoError(t, err)
				require.True(t, called)
			}
		})
	}
}

func TestFreezeDecoratorFollowsParams(t *testing.T) {
	w, n := testAddr(1), testAddr(2)
	env := anteEnv(t, w)
	require.NoError(t, env.k.SetParams(env.ctx, types.Params{AllowedMsgs: []string{"/cosmos.bank.v1beta1.MsgSend"}}))

	called, err := anteRun(env, env.ctx, send(w, n))
	require.NoError(t, err)
	require.True(t, called)

	called, err = anteRun(env, env.ctx, closeDeployment(w))
	require.ErrorIs(t, err, types.ErrFrozenWallet)
	require.False(t, called)
}

func TestFreezeDecoratorAllowsUnfrozen(t *testing.T) {
	w, n, x := testAddr(1), testAddr(2), testAddr(9)
	env := anteEnv(t, w)

	for _, msg := range []sdk.Msg{send(n, x), setWithdraw(n, x)} {
		called, err := anteRun(env, env.ctx, msg)
		require.NoError(t, err, sdk.MsgTypeURL(msg))
		require.True(t, called, sdk.MsgTypeURL(msg))
	}
}

// The decorator runs on every transaction, so its lookups charge no gas, and
// the decorators after it run on the transaction's own gas meter.
func TestFreezeDecoratorNoGas(t *testing.T) {
	w, n, x := testAddr(1), testAddr(2), testAddr(9)

	tests := []struct {
		name    string
		msgs    []sdk.Msg
		wantErr bool
	}{
		{name: "ordinary", msgs: []sdk.Msg{send(n, x)}},
		{name: "frozen signer, allowed", msgs: []sdk.Msg{closeDeployment(w)}},
		{name: "frozen signer, rejected", msgs: []sdk.Msg{send(w, x)}, wantErr: true},
		{name: "signer frozen by the tx, allowed", msgs: []sdk.Msg{msgFreeze(n), closeDeployment(n)}},
		{name: "signer frozen by the tx, rejected", msgs: []sdk.Msg{msgFreeze(n), send(n, x)}, wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := anteEnv(t, w)
			meter := storetypes.NewGasMeter(1_000_000)

			var handed storetypes.GasMeter
			next := func(ctx sdk.Context, _ sdk.Tx, _ bool) (sdk.Context, error) {
				handed = ctx.GasMeter()
				return ctx, nil
			}

			_, err := NewFreezeDecorator(env.k, env.cdc).AnteHandle(env.ctx.WithGasMeter(meter), fakeTx{msgs: tc.msgs}, false, next)
			if tc.wantErr {
				require.ErrorIs(t, err, types.ErrFrozenWallet)
			} else {
				require.NoError(t, err)
				require.Same(t, meter, handed)
			}

			require.Zero(t, meter.GasConsumed())
		})
	}
}

// countingKeeper counts the decorator's lookups in the keeper it wraps.
type countingKeeper struct {
	Keeper
	frozen map[string]int
	params int
}

func (k *countingKeeper) IsFrozen(ctx context.Context, wallet sdk.AccAddress) (bool, error) {
	k.frozen[wallet.String()]++
	return k.Keeper.IsFrozen(ctx, wallet)
}

func (k *countingKeeper) GetParams(ctx sdk.Context) (types.Params, error) {
	k.params++
	return k.Keeper.GetParams(ctx)
}

// Each address is looked up once per transaction, wherever it turns up. The
// params are read once, and only for a transaction in which a frozen wallet
// turns up, or a wallet the transaction freezes does more than freeze itself.
func TestFreezeDecoratorLooksUpOnce(t *testing.T) {
	w, n, x := testAddr(1), testAddr(2), testAddr(9)
	env := anteEnv(t, w)
	next := func(ctx sdk.Context, _ sdk.Tx, _ bool) (sdk.Context, error) { return ctx, nil }

	k := &countingKeeper{Keeper: env.k, frozen: map[string]int{}}
	ordinary := fakeTx{payer: n, msgs: []sdk.Msg{send(n, x), msgExec(n, send(n, x)), setWithdraw(n, x)}}
	_, err := NewFreezeDecorator(k, env.cdc).AnteHandle(env.ctx, ordinary, false, next)
	require.NoError(t, err)
	require.Equal(t, map[string]int{n.String(): 1}, k.frozen)
	require.Zero(t, k.params)

	k = &countingKeeper{Keeper: env.k, frozen: map[string]int{}}
	frozen := fakeTx{payer: n, msgs: []sdk.Msg{msgExec(n, closeDeployment(w), closeLease(w, x)), closeDeployment(w)}}
	_, err = NewFreezeDecorator(k, env.cdc).AnteHandle(env.ctx, frozen, false, next)
	require.NoError(t, err)
	require.Equal(t, map[string]int{n.String(): 1, w.String(): 1}, k.frozen)
	require.Equal(t, 1, k.params)

	k = &countingKeeper{Keeper: env.k, frozen: map[string]int{}}
	freeze := fakeTx{payer: n, msgs: []sdk.Msg{msgFreeze(n)}}
	_, err = NewFreezeDecorator(k, env.cdc).AnteHandle(env.ctx, freeze, false, next)
	require.NoError(t, err)
	require.Equal(t, map[string]int{n.String(): 1}, k.frozen)
	require.Zero(t, k.params)

	k = &countingKeeper{Keeper: env.k, frozen: map[string]int{}}
	freezeAndClose := fakeTx{payer: n, msgs: []sdk.Msg{msgFreeze(n), closeDeployment(n), closeLease(n, x)}}
	_, err = NewFreezeDecorator(k, env.cdc).AnteHandle(env.ctx, freezeAndClose, false, next)
	require.NoError(t, err)
	require.Equal(t, map[string]int{n.String(): 1}, k.frozen)
	require.Equal(t, 1, k.params)
}
