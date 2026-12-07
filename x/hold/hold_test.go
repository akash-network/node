package hold_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	abci "github.com/cometbft/cometbft/abci/types"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	"github.com/cosmos/cosmos-sdk/codec"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	"github.com/cosmos/cosmos-sdk/types/tx/signing"
	authsign "github.com/cosmos/cosmos-sdk/x/auth/signing"
	"github.com/cosmos/cosmos-sdk/x/authz"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
	minttypes "github.com/cosmos/cosmos-sdk/x/mint/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	"github.com/cosmos/gogoproto/proto"
	ibctransfertypes "github.com/cosmos/ibc-go/v10/modules/apps/transfer/types"
	"github.com/stretchr/testify/require"

	dv1 "pkg.akt.dev/go/node/deployment/v1"
	dvbeta "pkg.akt.dev/go/node/deployment/v1beta4"
	htypes "pkg.akt.dev/go/node/hold/v1"
	"pkg.akt.dev/go/sdkutil"

	"pkg.akt.dev/node/v2/app"
	"pkg.akt.dev/node/v2/testutil/state"
	"pkg.akt.dev/node/v2/x/hold"
	holdkeeper "pkg.akt.dev/node/v2/x/hold/keeper"
)

// suite drives a full app through FinalizeBlock and Commit, so EndBlock
// ordering, the ante chain and bank restrictions all run as on a chain.
type suite struct {
	t      *testing.T
	a      *app.AkashApp
	height int64
	now    time.Time
}

func newSuite(t *testing.T) *suite {
	t.Helper()

	root, err := filepath.Abs(filepath.Join("..", "..", ".cache", "hold-test-homes"))
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(root, 0o700))
	t.Setenv("TMPDIR", root)

	ssuite := state.SetupTestSuite(t)
	t.Cleanup(func() { require.NoError(t, ssuite.App().Close()) })

	return &suite{
		t:   t,
		a:   ssuite.App(),
		now: time.Unix(1_750_000_000, 0).UTC(),
	}
}

func (h *suite) ctx() sdk.Context {
	if h.height == 0 {
		return h.a.NewContext(false)
	}

	return h.a.NewUncachedContext(false, cmtproto.Header{
		Height: h.height,
		Time:   h.now,
	})
}

// fund mints coins to addr.
func (h *suite) fund(t *testing.T, addr sdk.AccAddress, coins sdk.Coins) {
	t.Helper()

	ctx := h.ctx()
	require.NoError(t, h.a.Keepers.Cosmos.Bank.MintCoins(ctx, minttypes.ModuleName, coins))
	require.NoError(t, h.a.Keepers.Cosmos.Bank.SendCoinsFromModuleToAccount(ctx, minttypes.ModuleName, addr, coins))
}

// tx signs msgs with key in direct mode, paying a 10uakt fee.
func (h *suite) tx(t *testing.T, key *secp256k1.PrivKey, msgs ...sdk.Msg) []byte {
	t.Helper()

	sender := sdk.AccAddress(key.PubKey().Address())
	cfg := h.a.TxConfig()
	b := cfg.NewTxBuilder()
	require.NoError(t, b.SetMsgs(msgs...))
	b.SetGasLimit(1_000_000)
	b.SetFeeAmount(sdk.NewCoins(sdk.NewInt64Coin(sdkutil.DenomUakt, 10)))

	account := h.a.Keepers.Cosmos.Acct.GetAccount(h.ctx(), sender)
	require.NotNil(t, account, sender.String())

	sig := signing.SignatureV2{
		PubKey:   key.PubKey(),
		Data:     &signing.SingleSignatureData{SignMode: signing.SignMode_SIGN_MODE_DIRECT},
		Sequence: account.GetSequence(),
	}
	require.NoError(t, b.SetSignatures(sig))

	signBytes, err := authsign.GetSignBytesAdapter(context.Background(), cfg.SignModeHandler(), signing.SignMode_SIGN_MODE_DIRECT,
		authsign.SignerData{
			Address:       sender.String(),
			ChainID:       "akash-1",
			AccountNumber: account.GetAccountNumber(),
			Sequence:      account.GetSequence(),
			PubKey:        key.PubKey(),
		}, b.GetTx())
	require.NoError(t, err)

	signature, err := key.Sign(signBytes)
	require.NoError(t, err)
	sig.Data.(*signing.SingleSignatureData).Signature = signature
	require.NoError(t, b.SetSignatures(sig))

	bz, err := cfg.TxEncoder()(b.GetTx())
	require.NoError(t, err)

	return bz
}

// commitBlock finalizes and commits the next block at time at.
func (h *suite) commitBlock(t *testing.T, at time.Time, txs ...[]byte) *abci.ResponseFinalizeBlock {
	t.Helper()

	h.height++
	h.now = at
	res, err := h.a.FinalizeBlock(&abci.RequestFinalizeBlock{
		Height: h.height,
		Time:   h.now,
		Txs:    txs,
	})
	require.NoError(t, err)
	require.Len(t, res.TxResults, len(txs))

	_, err = h.a.Commit()
	require.NoError(t, err)

	return res
}

// deliver commits a block, one second after the last, holding one tx.
func (h *suite) deliver(t *testing.T, key *secp256k1.PrivKey, msgs ...sdk.Msg) *abci.ExecTxResult {
	t.Helper()

	return h.commitBlock(t, h.now.Add(time.Second), h.tx(t, key, msgs...)).TxResults[0]
}

// holdEvents decodes the hold events among events. BaseApp appends
// mode=EndBlock to block events, which is not JSON, so it is dropped first.
func holdEvents(t *testing.T, events []abci.Event) []proto.Message {
	t.Helper()

	pkg := reflect.TypeOf(htypes.Params{}).PkgPath()
	var out []proto.Message
	for _, event := range events {
		if proto.MessageType(event.Type) == nil {
			continue
		}

		attrs := make([]abci.EventAttribute, 0, len(event.Attributes))
		for _, attr := range event.Attributes {
			if attr.Key != "mode" {
				attrs = append(attrs, attr)
			}
		}

		event.Attributes = attrs
		msg, err := sdk.ParseTypedEvent(event)
		require.NoError(t, err)

		if reflect.TypeOf(msg).Elem().PkgPath() == pkg {
			out = append(out, msg)
		}
	}

	return out
}

func coin(n int64) sdk.Coin {
	return sdk.NewInt64Coin(sdkutil.DenomUakt, n)
}

type actor struct {
	key  *secp256k1.PrivKey
	addr sdk.AccAddress
}

func newActor(secret string) actor {
	key := secp256k1.GenPrivKeyFromSecret([]byte(secret))

	return actor{key: key, addr: sdk.AccAddress(key.PubKey().Address())}
}

// newStakingSuite returns a suite with a 10s unbonding time and three funded
// wallets: w (to become pending), b (a bystander) and g (a grantee).
func newStakingSuite(t *testing.T) (*suite, actor, actor, actor) {
	t.Helper()

	h := newSuite(t)
	ctx := h.ctx()

	denom, err := h.a.Keepers.Cosmos.Staking.BondDenom(ctx)
	require.NoError(t, err)
	require.Equal(t, sdkutil.DenomUakt, denom)

	params, err := h.a.Keepers.Cosmos.Staking.GetParams(ctx)
	require.NoError(t, err)
	params.UnbondingTime = 10 * time.Second
	require.NoError(t, h.a.Keepers.Cosmos.Staking.SetParams(ctx, params))

	w, b, g := newActor("hold pending wallet"), newActor("hold bystander"), newActor("hold grantee")
	for _, a := range []actor{w, b, g} {
		h.fund(t, a.addr, sdk.NewCoins(coin(10_000_000)))
	}

	return h, w, b, g
}

func (h *suite) validator(t *testing.T) stakingtypes.Validator {
	t.Helper()

	vals, err := h.a.Keepers.Cosmos.Staking.GetAllValidators(h.ctx())
	require.NoError(t, err)
	require.Len(t, vals, 1)

	return vals[0]
}

func (h *suite) balance(addr sdk.AccAddress) sdk.Coin {
	return h.a.Keepers.Cosmos.Bank.GetBalance(h.ctx(), addr, sdkutil.DenomUakt)
}

func (h *suite) held(t *testing.T, wallet sdk.AccAddress) sdk.Coins {
	t.Helper()

	held, err := h.a.Keepers.Akash.Hold.GetBalance(h.ctx(), wallet)
	require.NoError(t, err)

	return held
}

func (h *suite) pending(t *testing.T, wallet sdk.AccAddress) bool {
	t.Helper()

	frozen, err := h.a.Keepers.Akash.Hold.IsFrozen(h.ctx(), wallet)
	require.NoError(t, err)

	return frozen
}

func (h *suite) addPending(t *testing.T, wallets ...sdk.AccAddress) {
	t.Helper()

	require.NoError(t, h.a.Keepers.Akash.Hold.FreezeWallets(h.ctx(), wallets))
}

// allow lets frozen wallets sign msgs on top of the default allowed messages,
// as governance may. Otherwise they cannot sign the staking and distribution
// messages that trigger payouts.
func (h *suite) allow(t *testing.T, msgs ...sdk.Msg) {
	t.Helper()

	params := htypes.DefaultParams()
	for _, msg := range msgs {
		params.AllowedMsgs = append(params.AllowedMsgs, sdk.MsgTypeURL(msg))
	}

	require.NoError(t, h.a.Keepers.Akash.Hold.SetParams(h.ctx(), params))
}

// spendAll moves every coin wallet holds to to, leaving wallet empty.
func (h *suite) spendAll(t *testing.T, wallet, to sdk.AccAddress) {
	t.Helper()

	ctx := h.ctx()
	bank := h.a.Keepers.Cosmos.Bank
	require.NoError(t, bank.SendCoins(ctx, wallet, to, bank.GetAllBalances(ctx, wallet)))
}

// allocateRewards hands 1_000_000uakt of rewards to the validator's
// delegators through distribution, as fee allocation does.
func (h *suite) allocateRewards(t *testing.T) {
	t.Helper()

	ctx := h.ctx()
	rewards := sdk.NewCoins(coin(1_000_000))
	require.NoError(t, h.a.Keepers.Cosmos.Bank.MintCoins(ctx, minttypes.ModuleName, rewards))
	require.NoError(t, h.a.Keepers.Cosmos.Bank.SendCoinsFromModuleToModule(ctx, minttypes.ModuleName, distrtypes.ModuleName, rewards))
	require.NoError(t, h.a.Keepers.Cosmos.Distr.AllocateTokensToValidator(ctx, h.validator(t), sdk.NewDecCoinsFromCoins(rewards...)))
}

// requireInvariant checks that the hold module account holds exactly the sum
// of the recorded balances.
func (h *suite) requireInvariant(t *testing.T) {
	t.Helper()

	ctx := h.ctx()
	res, err := h.a.Keepers.Akash.Hold.NewQuerier().Balances(ctx, &htypes.QueryBalancesRequest{})
	require.NoError(t, err)

	total := sdk.NewCoins()
	for _, balance := range res.Balances {
		total = total.Add(balance.Coins...)
	}

	actual := h.a.Keepers.Cosmos.Bank.GetAllBalances(ctx, holdkeeper.Address())
	require.True(t, total.Equal(actual), "recorded %s, module account holds %s", total, actual)
}

// requireFrozenWalletErr checks that a transaction failed with ErrFrozenWallet.
func requireFrozenWalletErr(t *testing.T, res *abci.ExecTxResult) {
	t.Helper()

	require.Equal(t, htypes.ModuleName, res.Codespace, res.Log)
	require.Equal(t, htypes.ErrFrozenWallet.ABCICode(), res.Code, res.Log)
}

// The app's simulation includes hold, so simulated runs generate its genesis
// and compare its store. Hold's generator funds the hold module account in
// bank's genesis, so it must run after bank's.
func TestHoldIsSimulated(t *testing.T) {
	h := newSuite(t)
	sm := h.a.SimulationManager()

	require.Contains(t, sm.StoreDecoders, htypes.StoreKey)

	index := func(name string) int {
		for i, m := range sm.Modules {
			if named, ok := m.(interface{ Name() string }); ok && named.Name() == name {
				return i
			}
		}

		return -1
	}

	bank := index(banktypes.ModuleName)
	require.NotEqual(t, -1, bank)
	require.Greater(t, index(htypes.ModuleName), bank)
}

func TestHoldCapturesCompletedUnbonding(t *testing.T) {
	h, w, b, _ := newStakingSuite(t)
	val := h.validator(t).GetOperator()

	for _, a := range []actor{w, b} {
		res := h.deliver(t, a.key, stakingtypes.NewMsgDelegate(a.addr.String(), val, coin(1_000_000)))
		require.Zero(t, res.Code, res.Log)
	}

	// w's unbonding starts before w becomes pending, as unbondings already in
	// flight at the upgrade height do; what counts is when it completes.
	res := h.deliver(t, w.key, stakingtypes.NewMsgUndelegate(w.addr.String(), val, coin(400_000)))
	require.Zero(t, res.Code, res.Log)

	h.addPending(t, w.addr)

	res = h.deliver(t, b.key, stakingtypes.NewMsgUndelegate(b.addr.String(), val, coin(300_000)))
	require.Zero(t, res.Code, res.Log)

	wBefore, bBefore := h.balance(w.addr), h.balance(b.addr)

	// Both unbondings mature in this block.
	block := h.commitBlock(t, h.now.Add(11*time.Second))

	require.Contains(t, holdEvents(t, block.Events), proto.Message(&htypes.EventFundsHeld{
		Wallet: w.addr.String(),
		Amount: sdk.NewCoins(coin(400_000)),
		Source: htypes.SourceUnbonding,
	}))
	require.Equal(t, wBefore, h.balance(w.addr))
	require.Equal(t, bBefore.Add(coin(300_000)), h.balance(b.addr))
	require.Equal(t, coin(400_000), h.balance(holdkeeper.Address()))
	require.Equal(t, sdk.NewCoins(coin(400_000)), h.held(t, w.addr))
	require.True(t, h.pending(t, w.addr))
	h.requireInvariant(t)
}

// Once a wallet's last unbonding is swept and it holds no coins, it stays
// frozen, and its held balance stays recorded.
func TestHoldKeepsDrainedWalletFrozen(t *testing.T) {
	h, w, b, _ := newStakingSuite(t)
	val := h.validator(t).GetOperator()

	res := h.deliver(t, w.key, stakingtypes.NewMsgDelegate(w.addr.String(), val, coin(1_000_000)))
	require.Zero(t, res.Code, res.Log)
	res = h.deliver(t, w.key, stakingtypes.NewMsgUndelegate(w.addr.String(), val, coin(1_000_000)))
	require.Zero(t, res.Code, res.Log)

	h.addPending(t, w.addr)
	require.True(t, h.pending(t, w.addr))
	h.spendAll(t, w.addr, b.addr)

	h.commitBlock(t, h.now.Add(11*time.Second))

	require.True(t, h.balance(w.addr).IsZero())
	require.True(t, h.pending(t, w.addr), "a drained wallet stays frozen")
	require.Equal(t, sdk.NewCoins(coin(1_000_000)), h.held(t, w.addr))
	h.requireInvariant(t)
}

// A pending wallet's whole life: its rewards are captured when it undelegates
// everything, and its stake when that unbonding completes. With its own coins
// spent too, it stays frozen. Governance lets frozen wallets undelegate here.
func TestHoldCapturesRewardsAndStake(t *testing.T) {
	h, w, b, _ := newStakingSuite(t)
	val := h.validator(t).GetOperator()

	res := h.deliver(t, w.key, stakingtypes.NewMsgDelegate(w.addr.String(), val, coin(1_000_000)))
	require.Zero(t, res.Code, res.Log)

	h.addPending(t, w.addr)
	h.allow(t, &stakingtypes.MsgUndelegate{})

	// w holds half of the validator's stake, so half of the rewards.
	h.allocateRewards(t)

	res = h.deliver(t, w.key, stakingtypes.NewMsgUndelegate(w.addr.String(), val, coin(1_000_000)))
	require.Zero(t, res.Code, res.Log)
	require.Equal(t, sdk.NewCoins(coin(500_000)), h.held(t, w.addr), "rewards are paid out when the delegation is removed")
	require.True(t, h.pending(t, w.addr))
	h.spendAll(t, w.addr, b.addr)

	h.commitBlock(t, h.now.Add(11*time.Second))

	require.True(t, h.pending(t, w.addr), "a drained wallet stays frozen")
	require.Equal(t, sdk.NewCoins(coin(1_500_000)), h.held(t, w.addr))
	h.requireInvariant(t)
}

// Governance lets frozen wallets withdraw their rewards here.
func TestHoldRedirectsWithdrawnRewards(t *testing.T) {
	h, w, _, _ := newStakingSuite(t)
	val := h.validator(t).GetOperator()

	res := h.deliver(t, w.key, stakingtypes.NewMsgDelegate(w.addr.String(), val, coin(1_000_000)))
	require.Zero(t, res.Code, res.Log)

	h.addPending(t, w.addr)
	h.allow(t, &distrtypes.MsgWithdrawDelegatorReward{})

	// w holds half of the validator's stake, so half of the rewards.
	h.allocateRewards(t)
	wBefore := h.balance(w.addr)

	res = h.deliver(t, w.key, distrtypes.NewMsgWithdrawDelegatorReward(w.addr.String(), val))
	require.Zero(t, res.Code, res.Log)

	held := sdk.NewCoins(coin(500_000))
	require.Equal(t, wBefore.Sub(coin(10)), h.balance(w.addr), "only the fee leaves the wallet")
	require.Equal(t, held, h.held(t, w.addr))
	require.Equal(t, coin(500_000), h.balance(holdkeeper.Address()))
	require.Contains(t, holdEvents(t, res.Events), proto.Message(&htypes.EventFundsHeld{
		Wallet: w.addr.String(),
		Amount: held,
		Source: htypes.SourceDistribution,
	}))
	h.requireInvariant(t)
}

// Every distribution payout ends in SendCoinsFromModuleToAccount. These pin
// the paths besides a manual reward withdrawal, so a change in the fork's
// distribution code cannot route one around the restriction unnoticed.
func TestHoldRedirectsOtherDistributionPayouts(t *testing.T) {
	t.Run("rewards paid when a delegation changes", func(t *testing.T) {
		h, w, _, _ := newStakingSuite(t)
		val := h.validator(t).GetOperator()

		res := h.deliver(t, w.key, stakingtypes.NewMsgDelegate(w.addr.String(), val, coin(1_000_000)))
		require.Zero(t, res.Code, res.Log)

		// Governance lets frozen wallets delegate here.
		h.addPending(t, w.addr)
		h.allow(t, &stakingtypes.MsgDelegate{})
		h.allocateRewards(t)
		wBefore := h.balance(w.addr)

		res = h.deliver(t, w.key, stakingtypes.NewMsgDelegate(w.addr.String(), val, coin(100_000)))
		require.Zero(t, res.Code, res.Log)

		require.Equal(t, wBefore.Sub(coin(100_010)), h.balance(w.addr), "only the delegation and the fee leave the wallet")
		require.Equal(t, sdk.NewCoins(coin(500_000)), h.held(t, w.addr))
		h.requireInvariant(t)
	})

	t.Run("validator commission", func(t *testing.T) {
		h, _, _, _ := newStakingSuite(t)
		distr := h.a.Keepers.Cosmos.Distr
		valAddr, err := sdk.ValAddressFromBech32(h.validator(t).GetOperator())
		require.NoError(t, err)

		operator := sdk.AccAddress(valAddr)
		h.addPending(t, operator)

		ctx := h.ctx()
		commission := sdk.NewCoins(coin(1_000))
		dec := sdk.NewDecCoinsFromCoins(commission...)
		require.NoError(t, h.a.Keepers.Cosmos.Bank.MintCoins(ctx, minttypes.ModuleName, commission))
		require.NoError(t, h.a.Keepers.Cosmos.Bank.SendCoinsFromModuleToModule(ctx, minttypes.ModuleName, distrtypes.ModuleName, commission))
		require.NoError(t, distr.SetValidatorAccumulatedCommission(ctx, valAddr, distrtypes.ValidatorAccumulatedCommission{Commission: dec}))
		outstanding, err := distr.GetValidatorOutstandingRewards(ctx, valAddr)
		require.NoError(t, err)
		require.NoError(t, distr.SetValidatorOutstandingRewards(ctx, valAddr, distrtypes.ValidatorOutstandingRewards{Rewards: outstanding.Rewards.Add(dec...)}))

		paid, err := distr.WithdrawValidatorCommission(ctx, valAddr)
		require.NoError(t, err)
		require.Equal(t, commission, paid)

		require.True(t, h.balance(operator).IsZero())
		require.Equal(t, commission, h.held(t, operator))
		h.requireInvariant(t)
	})

	t.Run("community pool spend", func(t *testing.T) {
		h, w, b, _ := newStakingSuite(t)
		distr := h.a.Keepers.Cosmos.Distr
		h.addPending(t, w.addr)

		ctx := h.ctx()
		spend := sdk.NewCoins(coin(1_000))
		require.NoError(t, distr.FundCommunityPool(ctx, spend, b.addr))
		wBefore := h.balance(w.addr)

		require.NoError(t, distr.DistributeFromFeePool(ctx, spend, w.addr))

		require.Equal(t, wBefore, h.balance(w.addr))
		require.Equal(t, spend, h.held(t, w.addr))
		h.requireInvariant(t)
	})
}

func TestHoldRejectsWithdrawAddressChange(t *testing.T) {
	h, w, b, g := newStakingSuite(t)
	x := newActor("hold withdraw target").addr

	expiration := h.now.Add(365 * 24 * time.Hour)
	grant, err := authz.NewMsgGrant(w.addr, g.addr,
		authz.NewGenericAuthorization(sdk.MsgTypeURL(&distrtypes.MsgSetWithdrawAddress{})), &expiration)
	require.NoError(t, err)

	res := h.deliver(t, w.key, grant)
	require.Zero(t, res.Code, res.Log)

	h.addPending(t, w.addr)

	res = h.deliver(t, w.key, distrtypes.NewMsgSetWithdrawAddress(w.addr, x))
	requireFrozenWalletErr(t, res)

	exec := authz.NewMsgExec(g.addr, []sdk.Msg{distrtypes.NewMsgSetWithdrawAddress(w.addr, x)})
	res = h.deliver(t, g.key, &exec)
	requireFrozenWalletErr(t, res)

	withdraw, err := h.a.Keepers.Cosmos.Distr.GetDelegatorWithdrawAddr(h.ctx(), w.addr)
	require.NoError(t, err)
	require.Equal(t, w.addr, withdraw)

	res = h.deliver(t, b.key, distrtypes.NewMsgSetWithdrawAddress(b.addr, x))
	require.Zero(t, res.Code, res.Log)
}

func (h *suite) withdrawAddr(t *testing.T, wallet sdk.AccAddress) sdk.AccAddress {
	t.Helper()

	withdraw, err := h.a.Keepers.Cosmos.Distr.GetDelegatorWithdrawAddr(h.ctx(), wallet)
	require.NoError(t, err)

	return withdraw
}

// MsgFreeze clears w's withdraw address, so a later message in the same
// transaction could set it again and send w's rewards past hold for good. The
// transaction treats w as frozen throughout, so the ante handler rejects it
// whole, before the fee, and w stays unfrozen with its own withdraw address.
func TestHoldRejectsWithdrawAddressInFreezingTx(t *testing.T) {
	x := newActor("hold withdraw target").addr

	t.Run("signed by w", func(t *testing.T) {
		h, w, _, _ := newStakingSuite(t)
		wBefore := h.balance(w.addr)

		res := h.deliver(t, w.key, &htypes.MsgFreeze{Address: w.addr.String()}, distrtypes.NewMsgSetWithdrawAddress(w.addr, x))
		requireFrozenWalletErr(t, res)
		require.False(t, h.pending(t, w.addr), "the transaction is rolled back")
		require.Equal(t, w.addr, h.withdrawAddr(t, w.addr))
		require.Equal(t, wBefore, h.balance(w.addr), "w pays no fee")
	})

	t.Run("executed by a grantee", func(t *testing.T) {
		h, w, _, g := newStakingSuite(t)

		expiration := h.now.Add(365 * 24 * time.Hour)
		var grants []sdk.Msg
		for _, msg := range []sdk.Msg{&htypes.MsgFreeze{}, &distrtypes.MsgSetWithdrawAddress{}} {
			grant, err := authz.NewMsgGrant(w.addr, g.addr, authz.NewGenericAuthorization(sdk.MsgTypeURL(msg)), &expiration)
			require.NoError(t, err)
			grants = append(grants, grant)
		}

		res := h.deliver(t, w.key, grants...)
		require.Zero(t, res.Code, res.Log)

		gBefore := h.balance(g.addr)
		exec := authz.NewMsgExec(g.addr, []sdk.Msg{
			&htypes.MsgFreeze{Address: w.addr.String()},
			distrtypes.NewMsgSetWithdrawAddress(w.addr, x),
		})
		res = h.deliver(t, g.key, &exec)
		requireFrozenWalletErr(t, res)
		require.False(t, h.pending(t, w.addr), "the transaction is rolled back")
		require.Equal(t, w.addr, h.withdrawAddr(t, w.addr))
		require.Equal(t, gBefore, h.balance(g.addr), "g pays no fee")
	})
}

// A thief holding w's key may point w's withdraw address at their own account
// before w freezes itself. The freeze resets it, so rewards withdrawn after it
// are held, not paid to the thief. Governance lets frozen wallets withdraw
// their rewards here.
func TestHoldFreezeResetsCustomWithdrawAddress(t *testing.T) {
	h, w, _, _ := newStakingSuite(t)
	x := newActor("hold withdraw thief").addr
	val := h.validator(t).GetOperator()

	res := h.deliver(t, w.key, stakingtypes.NewMsgDelegate(w.addr.String(), val, coin(1_000_000)))
	require.Zero(t, res.Code, res.Log)

	res = h.deliver(t, w.key, distrtypes.NewMsgSetWithdrawAddress(w.addr, x))
	require.Zero(t, res.Code, res.Log)
	require.Equal(t, x, h.withdrawAddr(t, w.addr))

	res = h.deliver(t, w.key, &htypes.MsgFreeze{Address: w.addr.String()})
	require.Zero(t, res.Code, res.Log)
	require.True(t, h.pending(t, w.addr))
	require.Equal(t, w.addr, h.withdrawAddr(t, w.addr), "the freeze resets the withdraw address")

	var resets []proto.Message
	for _, event := range holdEvents(t, res.Events) {
		if _, ok := event.(*htypes.EventWithdrawAddressReset); ok {
			resets = append(resets, event)
		}
	}
	require.Equal(t, []proto.Message{&htypes.EventWithdrawAddressReset{
		Wallet:   w.addr.String(),
		Previous: x.String(),
	}}, resets)

	h.allow(t, &distrtypes.MsgWithdrawDelegatorReward{})
	h.allocateRewards(t)
	wBefore, heldBefore := h.balance(w.addr), h.held(t, w.addr)

	res = h.deliver(t, w.key, distrtypes.NewMsgWithdrawDelegatorReward(w.addr.String(), val))
	require.Zero(t, res.Code, res.Log)

	var paid sdk.Coins
	for _, event := range res.Events {
		if event.Type == distrtypes.EventTypeWithdrawRewards {
			amount, _ := sdk.Event(event).GetAttribute(sdk.AttributeKeyAmount)
			amt, err := sdk.ParseCoinsNormalized(amount.Value)
			require.NoError(t, err)
			paid = paid.Add(amt...)
		}
	}

	require.True(t, paid.IsAllPositive(), "distribution pays out w's rewards")
	require.Empty(t, h.a.Keepers.Cosmos.Bank.GetAllBalances(h.ctx(), x), "the thief receives nothing")
	require.Equal(t, heldBefore.Add(paid...), h.held(t, w.addr))
	require.Equal(t, wBefore.Sub(coin(10)), h.balance(w.addr), "only the fee leaves the wallet")
	require.Contains(t, holdEvents(t, res.Events), proto.Message(&htypes.EventFundsHeld{
		Wallet: w.addr.String(),
		Amount: paid,
		Source: htypes.SourceDistribution,
	}))
	h.requireInvariant(t)
}

// The ante handler sets a wallet's public key before its messages run, so a
// wallet that has never signed can freeze itself in its first transaction.
func TestHoldFreezeFirstTransaction(t *testing.T) {
	h := newSuite(t)
	w := newActor("hold first transaction")
	h.fund(t, w.addr, sdk.NewCoins(coin(1_000_000)))

	acct := h.a.Keepers.Cosmos.Acct
	require.Nil(t, acct.GetAccount(h.ctx(), w.addr).GetPubKey(), "w has never signed")

	res := h.deliver(t, w.key, &htypes.MsgFreeze{Address: w.addr.String()})
	require.Zero(t, res.Code, res.Log)

	require.True(t, h.pending(t, w.addr))
	require.Equal(t, w.key.PubKey(), acct.GetAccount(h.ctx(), w.addr).GetPubKey())
}

// The signer of MsgFreeze is the wallet it names, so another key cannot
// freeze it. w has signed before, so FreezeWallet would accept it: only the
// ante handler's signature checks stop n.
func TestHoldFreezeSignedByOtherKey(t *testing.T) {
	h := newSuite(t)
	w, n := newActor("hold freeze target"), newActor("hold freeze stranger")
	for _, a := range []actor{w, n} {
		h.fund(t, a.addr, sdk.NewCoins(coin(1_000_000)))
	}

	res := h.deliver(t, w.key, banktypes.NewMsgSend(w.addr, n.addr, sdk.NewCoins(coin(1))))
	require.Zero(t, res.Code, res.Log)
	require.NotNil(t, h.a.Keepers.Cosmos.Acct.GetAccount(h.ctx(), w.addr).GetPubKey())

	// The transaction carries n's public key, which does not match its
	// signer, w.
	res = h.deliver(t, n.key, &htypes.MsgFreeze{Address: w.addr.String()})
	require.Equal(t, sdkerrors.RootCodespace, res.Codespace, res.Log)
	require.Equal(t, sdkerrors.ErrInvalidPubKey.ABCICode(), res.Code, res.Log)
	require.False(t, h.pending(t, w.addr))
}

// Once w freezes itself, it can sign only the messages the params allow, and
// no account but a module account can send it coins.
func TestHoldFrozenWalletRestrictions(t *testing.T) {
	h := newSuite(t)
	w, n, m := newActor("hold frozen wallet"), newActor("hold frozen sender"), newActor("hold frozen bystander")
	for _, a := range []actor{w, n, m} {
		h.fund(t, a.addr, sdk.NewCoins(coin(1_000_000)))
	}

	res := h.deliver(t, w.key, &htypes.MsgFreeze{Address: w.addr.String()})
	require.Zero(t, res.Code, res.Log)
	require.True(t, h.pending(t, w.addr))

	amt := sdk.NewCoins(coin(1_000))
	wBefore, mBefore := h.balance(w.addr), h.balance(m.addr)

	// The ante handler rejects w's other messages, a second MsgFreeze too,
	// before the fee is deducted.
	res = h.deliver(t, w.key, banktypes.NewMsgSend(w.addr, n.addr, amt))
	requireFrozenWalletErr(t, res)
	res = h.deliver(t, w.key, &htypes.MsgFreeze{Address: w.addr.String()})
	requireFrozenWalletErr(t, res)
	require.Equal(t, wBefore, h.balance(w.addr), "w pays no fee")

	// The send restriction rejects coins sent to w. It runs after the ante
	// handler, so n still pays the fee.
	nBefore := h.balance(n.addr)
	res = h.deliver(t, n.key, banktypes.NewMsgSend(n.addr, w.addr, amt))
	requireFrozenWalletErr(t, res)
	require.Equal(t, nBefore.Sub(coin(10)), h.balance(n.addr), "n pays only the fee")
	require.Equal(t, wBefore, h.balance(w.addr))

	// A frozen recipient fails the whole multi-send.
	nBefore = h.balance(n.addr)
	multi := banktypes.NewMsgMultiSend(
		banktypes.NewInput(n.addr, amt.Add(amt...)),
		[]banktypes.Output{banktypes.NewOutput(m.addr, amt), banktypes.NewOutput(w.addr, amt)},
	)
	res = h.deliver(t, n.key, multi)
	requireFrozenWalletErr(t, res)
	require.Equal(t, nBefore.Sub(coin(10)), h.balance(n.addr), "n pays only the fee")
	require.Equal(t, mBefore, h.balance(m.addr))
	require.Equal(t, wBefore, h.balance(w.addr))

	// The params allow MsgCloseDeployment, so it passes the ante handler,
	// which deducts w's fee, and fails in the deployment module.
	res = h.deliver(t, w.key, dvbeta.NewMsgCloseDeployment(dv1.DeploymentID{Owner: w.addr.String(), DSeq: 1}))
	require.Equal(t, dv1.ModuleName, res.Codespace, res.Log)
	require.Equal(t, dv1.ErrDeploymentNotFound.ABCICode(), res.Code, res.Log)
	require.Equal(t, wBefore.Sub(coin(10)), h.balance(w.addr), "w pays the fee")
}

// A payout from a module account reaches a frozen wallet, as a gov deposit
// refund does, unless it comes from the IBC transfer module account, which
// delivers IBC receives.
func TestHoldModulePayoutsToFrozenWallet(t *testing.T) {
	h := newSuite(t)
	w := newActor("hold module payee").addr
	h.fund(t, w, sdk.NewCoins(coin(1_000_000)))
	h.addPending(t, w)
	require.True(t, h.pending(t, w))

	ctx := h.ctx()
	bank := h.a.Keepers.Cosmos.Bank
	payout := sdk.NewCoins(coin(1_000))
	wBefore := h.balance(w)

	require.NoError(t, bank.MintCoins(ctx, minttypes.ModuleName, payout))
	require.NoError(t, bank.SendCoinsFromModuleToModule(ctx, minttypes.ModuleName, govtypes.ModuleName, payout))
	require.NoError(t, bank.SendCoinsFromModuleToAccount(ctx, govtypes.ModuleName, w, payout))
	require.Equal(t, wBefore.Add(coin(1_000)), h.balance(w))
	require.True(t, h.held(t, w).IsZero())
	h.requireInvariant(t)

	require.NoError(t, bank.MintCoins(ctx, ibctransfertypes.ModuleName, payout))
	err := bank.SendCoinsFromModuleToAccount(ctx, ibctransfertypes.ModuleName, w, payout)
	require.ErrorIs(t, err, htypes.ErrFrozenWallet)
	require.Equal(t, wBefore.Add(coin(1_000)), h.balance(w))
}

func TestHoldZeroHeightExport(t *testing.T) {
	h, w, _, _ := newStakingSuite(t)
	val := h.validator(t).GetOperator()

	res := h.deliver(t, w.key, stakingtypes.NewMsgDelegate(w.addr.String(), val, coin(1_000_000)))
	require.Zero(t, res.Code, res.Log)

	h.addPending(t, w.addr)
	h.allocateRewards(t)
	h.commitBlock(t, h.now.Add(time.Second))

	// A zero-height export withdraws every reward first.
	exported, err := h.a.ExportAppStateAndValidators(true, nil, nil)
	require.NoError(t, err)

	var appState map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(exported.AppState, &appState))

	var g htypes.GenesisState
	require.NoError(t, h.a.AppCodec().UnmarshalJSON(appState[htypes.ModuleName], &g))
	require.Equal(t, []string{w.addr.String()}, g.PendingWallets)
	require.Equal(t, []htypes.Balance{{Address: w.addr.String(), Coins: sdk.NewCoins(coin(500_000))}}, g.Balances)
	require.NoError(t, g.Validate())

	// The exported bank state backs the records, so the import check passes.
	var bank banktypes.GenesisState
	require.NoError(t, h.a.AppCodec().UnmarshalJSON(appState[banktypes.ModuleName], &bank))
	var holdCoins sdk.Coins
	for _, balance := range bank.Balances {
		if balance.Address == holdkeeper.Address().String() {
			holdCoins = balance.Coins
		}
	}
	require.Equal(t, sdk.NewCoins(coin(500_000)), holdCoins)
}

// Nothing may run between staking's EndBlocker, which pays unbonded coins
// out, and hold's, which sweeps them; another module could move them first.
func TestHoldEndBlocksRightAfterStaking(t *testing.T) {
	h := newSuite(t)

	require.Equal(t,
		[]string{govtypes.ModuleName, stakingtypes.ModuleName, htypes.ModuleName},
		h.a.MM.OrderEndBlockers[:3],
	)
}

// Hold's InitGenesis clears the withdraw addresses of pending wallets, which
// only works once distribution's genesis is in place.
func TestHoldInitGenesisAfterDistribution(t *testing.T) {
	h := newSuite(t)
	order := h.a.MM.OrderInitGenesis

	require.Less(t, slices.Index(order, distrtypes.ModuleName), slices.Index(order, htypes.ModuleName))
}

func TestHoldModuleAccountAtGenesis(t *testing.T) {
	h := newSuite(t)
	ctx := h.ctx()

	acc := h.a.Keepers.Cosmos.Acct.GetAccount(ctx, holdkeeper.Address())
	macc, ok := acc.(sdk.ModuleAccountI)
	require.True(t, ok, "%T", acc)
	require.Equal(t, htypes.ModuleName, macc.GetName())
	require.Empty(t, macc.GetPermissions())
	require.True(t, h.a.Keepers.Cosmos.Bank.BlockedAddr(holdkeeper.Address()))

	g, err := h.a.Keepers.Akash.Hold.ExportGenesis(ctx)
	require.NoError(t, err)
	require.Empty(t, g.PendingWallets)
	require.Empty(t, g.Balances)
}

// The freeze decorator fails closed when the codec cannot resolve a message's
// signers, so every transaction carrying such a message would fail. Every
// message a Msg service takes must resolve its signers.
func TestHoldMessagesResolveSigners(t *testing.T) {
	h := newSuite(t)

	require.NoError(t, h.a.InterfaceRegistry().SigningContext().Validate())
}

// jsonOnly hides every method of the codec it wraps but codec.JSONCodec's, as
// a codec without an interface registry would.
type jsonOnly struct{ codec.JSONCodec }

// validate-genesis checks hold's allowed messages against the app's registry,
// as InitChain does, so a mistyped entry fails before the chain starts. The
// app builds hold's AppModuleBasic without a codec, so the check uses the one
// validate-genesis passes in; a codec without a registry skips it.
func TestHoldValidateGenesisChecksRegistry(t *testing.T) {
	h := newSuite(t)
	cdc, txCfg := h.a.AppCodec(), h.a.TxConfig()
	basic := hold.AppModuleBasic{}

	require.NoError(t, basic.ValidateGenesis(cdc, txCfg, basic.DefaultGenesis(cdc)))

	g := htypes.DefaultGenesisState()
	g.Params.AllowedMsgs = append(g.Params.AllowedMsgs, "/akash.hold.v1.MsgNope")
	bz := cdc.MustMarshalJSON(g)

	err := basic.ValidateGenesis(cdc, txCfg, bz)
	require.ErrorIs(t, err, htypes.ErrInvalidParam)
	require.ErrorContains(t, err, "/akash.hold.v1.MsgNope is not a registered message")

	require.NoError(t, basic.ValidateGenesis(jsonOnly{cdc}, txCfg, bz))
}
