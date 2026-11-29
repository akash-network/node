package keeper_test

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	abci "github.com/cometbft/cometbft/abci/types"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	"github.com/cosmos/cosmos-sdk/baseapp"
	"github.com/cosmos/cosmos-sdk/crypto/keys/ed25519"
	sdk "github.com/cosmos/cosmos-sdk/types"
	minttypes "github.com/cosmos/cosmos-sdk/x/mint/types"
	"github.com/cosmos/cosmos-sdk/x/slashing"
	stakingkeeper "github.com/cosmos/cosmos-sdk/x/staking/keeper"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	"github.com/cosmos/gogoproto/proto"
	"github.com/stretchr/testify/require"

	htypes "pkg.akt.dev/go/node/hold/v1"
	"pkg.akt.dev/go/sdkutil"

	"pkg.akt.dev/node/v2/app"
	"pkg.akt.dev/node/v2/testutil/state"
	holdkeeper "pkg.akt.dev/node/v2/x/hold/keeper"
)

// unbondingSuite drives the real staking module against the app's own hold,
// staking, bank and distribution keepers. Each block runs staking's
// EndBlocker and then hold's on one context, as the module manager does.
type unbondingSuite struct {
	t    *testing.T
	a    *app.AkashApp
	ctx  sdk.Context
	msgs stakingtypes.MsgServer

	// sent holds, by height, the validator powers staking sent CometBFT in
	// that height's EndBlock.
	sent map[int64]map[string]int64
}

func newUnbondingSuite(t *testing.T) *unbondingSuite {
	t.Helper()

	root, err := filepath.Abs(filepath.Join("..", "..", "..", ".cache", "hold-test-homes"))
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(root, 0o700))
	t.Setenv("TMPDIR", root)

	ssuite := state.SetupTestSuite(t)
	t.Cleanup(func() { require.NoError(t, ssuite.App().Close()) })

	a := ssuite.App()
	ctx := atBlock(ssuite.Context(), 2, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))

	staking := a.Keepers.Cosmos.Staking
	denom, err := staking.BondDenom(ctx)
	require.NoError(t, err)
	require.Equal(t, sdkutil.DenomUakt, denom)

	params, err := staking.GetParams(ctx)
	require.NoError(t, err)
	params.UnbondingTime = time.Hour
	require.NoError(t, staking.SetParams(ctx, params))

	// Slashing jails a validator for downtime at the second block in a row it
	// misses, more than two blocks after it bonded, and slashes 10% of its
	// stake; a double sign slashes 20%.
	slashingParams, err := a.Keepers.Cosmos.Slashing.GetParams(ctx)
	require.NoError(t, err)
	slashingParams.SignedBlocksWindow = 2
	slashingParams.MinSignedPerWindow = sdkmath.LegacyNewDecWithPrec(5, 1)
	slashingParams.SlashFractionDowntime = sdkmath.LegacyNewDecWithPrec(1, 1)
	slashingParams.SlashFractionDoubleSign = sdkmath.LegacyNewDecWithPrec(2, 1)
	require.NoError(t, a.Keepers.Cosmos.Slashing.SetParams(ctx, slashingParams))

	return &unbondingSuite{
		t:    t,
		a:    a,
		ctx:  ctx,
		msgs: stakingkeeper.NewMsgServerImpl(staking),
		sent: make(map[int64]map[string]int64),
	}
}

// atBlock returns ctx at height and time, set in both the block header and the
// header info as a real block sets them: staking's unbonding queue reads the
// header's time, its redelegation queue the header info's.
func atBlock(ctx sdk.Context, height int64, at time.Time) sdk.Context {
	info := ctx.HeaderInfo()
	info.Height = height
	info.Time = at.UTC()

	return ctx.WithBlockHeight(height).WithBlockTime(at).WithHeaderInfo(info)
}

func coins(n int64) sdk.Coins {
	return sdk.NewCoins(sdk.NewInt64Coin(sdkutil.DenomUakt, n))
}

func coin(n int64) sdk.Coin {
	return sdk.NewInt64Coin(sdkutil.DenomUakt, n)
}

// fundsHeld is the event hold emits when it holds uakt of wallet's unbonding.
func fundsHeld(wallet sdk.AccAddress, uakt int64) proto.Message {
	return &htypes.EventFundsHeld{Wallet: wallet.String(), Amount: coins(uakt), Source: htypes.SourceUnbonding}
}

// actor returns the account bytes.Repeat(seed, 20), funded with uakt minted
// for it.
func (s *unbondingSuite) actor(seed byte, uakt int64) sdk.AccAddress {
	s.t.Helper()

	return s.actorHolding(seed, coins(uakt))
}

// actorHolding returns the account bytes.Repeat(seed, 20), funded with funds
// minted for it.
func (s *unbondingSuite) actorHolding(seed byte, funds sdk.Coins) sdk.AccAddress {
	s.t.Helper()

	addr := sdk.AccAddress(bytes.Repeat([]byte{seed}, 20))
	bank := s.a.Keepers.Cosmos.Bank
	require.NoError(s.t, bank.MintCoins(s.ctx, minttypes.ModuleName, funds))
	require.NoError(s.t, bank.SendCoinsFromModuleToAccount(s.ctx, minttypes.ModuleName, addr, funds))

	return addr
}

// validator returns the genesis validator.
func (s *unbondingSuite) validator() sdk.ValAddress {
	s.t.Helper()

	vals, err := s.a.Keepers.Cosmos.Staking.GetAllValidators(s.ctx)
	require.NoError(s.t, err)
	require.Len(s.t, vals, 1)

	val, err := sdk.ValAddressFromBech32(vals[0].GetOperator())
	require.NoError(s.t, err)

	return val
}

// newValidator creates a validator operated by bytes.Repeat(9, 20), with a
// 1_000_000uakt self-delegation. The next endBlock bonds it.
func (s *unbondingSuite) newValidator() sdk.ValAddress {
	s.t.Helper()

	const seed = 9
	val := sdk.ValAddress(s.actor(seed, 10_000_000))
	msg, err := stakingtypes.NewMsgCreateValidator(
		val.String(),
		ed25519.GenPrivKeyFromSecret([]byte{seed}).PubKey(),
		coin(1_000_000),
		stakingtypes.NewDescription(fmt.Sprintf("validator %d", seed), "", "", "", ""),
		stakingtypes.NewCommissionRates(sdkmath.LegacyNewDecWithPrec(1, 1), sdkmath.LegacyNewDecWithPrec(2, 1), sdkmath.LegacyNewDecWithPrec(1, 2)),
		sdkmath.OneInt(),
	)
	require.NoError(s.t, err)

	_, err = s.msgs.CreateValidator(s.ctx, msg)
	require.NoError(s.t, err)

	return val
}

// validatorOf returns val as staking has it.
func (s *unbondingSuite) validatorOf(val sdk.ValAddress) stakingtypes.Validator {
	s.t.Helper()

	validator, err := s.a.Keepers.Cosmos.Staking.GetValidator(s.ctx, val)
	require.NoError(s.t, err)

	return validator
}

// consAddr returns val's consensus address.
func (s *unbondingSuite) consAddr(val sdk.ValAddress) sdk.ConsAddress {
	s.t.Helper()

	cons, err := s.validatorOf(val).GetConsAddr()
	require.NoError(s.t, err)

	return cons
}

// cometSet returns the validator powers CometBFT signs block height with:
// those staking sent it ValidatorUpdateDelay + 1 blocks before.
func (s *unbondingSuite) cometSet(height int64) map[string]int64 {
	return s.sent[height-1-sdk.ValidatorUpdateDelay]
}

// cometPower returns val's power in CometBFT's validator set for block height,
// failing the test if val is not in that set: a test reports only votes and
// evidence CometBFT could.
func (s *unbondingSuite) cometPower(val sdk.ValAddress, height int64) int64 {
	s.t.Helper()

	power := s.cometSet(height)[val.String()]
	require.Positive(s.t, power, "%s is in CometBFT's validator set for block %d", val, height)

	return power
}

// missBlock runs the next block, a second on, whose BeginBlock gets CometBFT's
// report that val did not sign the block before, at the power val had there:
// slashing's BeginBlocker counts the miss, and jails val once it has missed
// too many. txs, if set, run after that, as the block's transactions.
func (s *unbondingSuite) missBlock(val sdk.ValAddress, txs func()) {
	s.t.Helper()

	absent := []abci.VoteInfo{{
		Validator:   abci.Validator{Address: s.consAddr(val), Power: s.cometPower(val, s.ctx.BlockHeight())},
		BlockIdFlag: cmtproto.BlockIDFlagAbsent,
	}}

	s.block(s.ctx.BlockTime().Add(time.Second), func(ctx sdk.Context) error {
		return slashing.BeginBlocker(ctx.WithVoteInfos(absent), s.a.Keepers.Cosmos.Slashing)
	}, txs)
}

// jail runs the two blocks in a row val misses that make slashing jail it for
// downtime and slash it. txs, if set, run in the second, where val is jailed
// but still bonded: staking starts unbonding it in that block's EndBlock.
func (s *unbondingSuite) jail(val sdk.ValAddress, txs func()) {
	s.t.Helper()

	s.missBlock(val, nil)
	require.False(s.t, s.validatorOf(val).IsJailed(), "its window allows one miss")

	s.missBlock(val, func() {
		require.True(s.t, s.validatorOf(val).IsJailed())
		require.True(s.t, s.validatorOf(val).IsBonded())
		if txs != nil {
			txs()
		}
	})

	require.True(s.t, s.validatorOf(val).IsUnbonding())
}

// doubleSign runs a block val double-signs, then the next, a second on, whose
// BeginBlock gets CometBFT's evidence of it with val's power and the set's
// total there: evidence's BeginBlocker slashes, jails and tombstones val. txs,
// if set, run after that, where val is tombstoned but still bonded: staking
// starts unbonding it in that block's EndBlock.
func (s *unbondingSuite) doubleSign(val sdk.ValAddress, txs func()) {
	s.t.Helper()

	s.endBlock(s.ctx.BlockTime().Add(time.Second))
	height := s.ctx.BlockHeight()

	var total int64
	for _, power := range s.cometSet(height) {
		total += power
	}

	info := baseapp.NewBlockInfo([]abci.Misbehavior{{
		Type:             abci.MisbehaviorType_DUPLICATE_VOTE,
		Validator:        abci.Validator{Address: s.consAddr(val), Power: s.cometPower(val, height)},
		Height:           height,
		Time:             s.ctx.BlockTime(),
		TotalVotingPower: total,
	}}, nil, nil, abci.CommitInfo{})

	s.block(s.ctx.BlockTime().Add(time.Second), func(ctx sdk.Context) error {
		return s.a.Keepers.Cosmos.Evidence.BeginBlocker(ctx.WithCometInfo(info))
	}, func() {
		require.True(s.t, s.a.Keepers.Cosmos.Slashing.IsTombstoned(s.ctx, s.consAddr(val)))
		require.True(s.t, s.validatorOf(val).IsBonded())
		if txs != nil {
			txs()
		}
	})

	require.True(s.t, s.validatorOf(val).IsUnbonding())
}

func (s *unbondingSuite) delegate(del sdk.AccAddress, val sdk.ValAddress, uakt int64) {
	s.t.Helper()

	_, err := s.msgs.Delegate(s.ctx, stakingtypes.NewMsgDelegate(del.String(), val.String(), coin(uakt)))
	require.NoError(s.t, err)
}

// undelegate starts an unbonding and returns when it completes.
func (s *unbondingSuite) undelegate(del sdk.AccAddress, val sdk.ValAddress, uakt int64) time.Time {
	s.t.Helper()

	res, err := s.msgs.Undelegate(s.ctx, stakingtypes.NewMsgUndelegate(del.String(), val.String(), coin(uakt)))
	require.NoError(s.t, err)

	return res.CompletionTime
}

func (s *unbondingSuite) list(wallets ...sdk.AccAddress) {
	s.t.Helper()

	require.NoError(s.t, s.a.Keepers.Akash.Hold.AddPendingWallets(s.ctx, wallets))
}

// endBlock runs the next block at time at with no BeginBlock and no
// transactions, and returns the hold events it emitted; see block. Messages a
// test sends outside a block run after the last block's EndBlock, at its
// height. Staking applies the validator-set changes they make (a new
// validator bonding, a jailed one starting to unbond) only in an EndBlock, so
// a test making one ends a block at the current time right after it, as the
// messages' own block would.
func (s *unbondingSuite) endBlock(at time.Time) []proto.Message {
	s.t.Helper()

	return s.block(at, nil, nil)
}

// inBlock runs the next block, a second on, with txs as its transactions.
func (s *unbondingSuite) inBlock(txs func()) {
	s.t.Helper()

	s.block(s.ctx.BlockTime().Add(time.Second), nil, txs)
}

// block runs the next block at time at in a real block's order: begin, if
// set, as its BeginBlock; txs, if set, as its transactions, at its height;
// then staking's EndBlocker and hold's. Each phase gets an event manager of its
// own, as the module manager gives it. block records the validator powers
// staking sent CometBFT and returns the hold events of the EndBlock.
func (s *unbondingSuite) block(at time.Time, begin func(sdk.Context) error, txs func()) []proto.Message {
	s.t.Helper()

	s.ctx = atBlock(s.ctx, s.ctx.BlockHeight()+1, at)
	if begin != nil {
		require.NoError(s.t, begin(s.ctx.WithEventManager(sdk.NewEventManager())))
	}

	if txs != nil {
		s.ctx = s.ctx.WithEventManager(sdk.NewEventManager())
		txs()
	}

	s.ctx = s.ctx.WithEventManager(sdk.NewEventManager())

	staking := s.a.Keepers.Cosmos.Staking
	_, err := staking.EndBlocker(s.ctx)
	require.NoError(s.t, err)
	require.NoError(s.t, s.a.Keepers.Akash.Hold.EndBlocker(s.ctx))

	sent := make(map[string]int64)
	require.NoError(s.t, staking.IterateLastValidatorPowers(s.ctx, func(val sdk.ValAddress, power int64) bool {
		sent[val.String()] = power
		return false
	}))
	s.sent[s.ctx.BlockHeight()] = sent

	pkg := reflect.TypeOf(htypes.Params{}).PkgPath()
	var events []proto.Message
	for _, event := range s.ctx.EventManager().ABCIEvents() {
		if proto.MessageType(event.Type) == nil {
			continue
		}

		msg, err := sdk.ParseTypedEvent(event)
		require.NoError(s.t, err)

		if reflect.TypeOf(msg).Elem().PkgPath() == pkg {
			events = append(events, msg)
		}
	}

	return events
}

// balance returns addr's uakt.
func (s *unbondingSuite) balance(addr sdk.AccAddress) int64 {
	return s.a.Keepers.Cosmos.Bank.GetBalance(s.ctx, addr, sdkutil.DenomUakt).Amount.Int64()
}

// allCoins returns addr's coins of every denom.
func (s *unbondingSuite) allCoins(addr sdk.AccAddress) sdk.Coins {
	return s.a.Keepers.Cosmos.Bank.GetAllBalances(s.ctx, addr)
}

func (s *unbondingSuite) held(wallet sdk.AccAddress) sdk.Coins {
	s.t.Helper()

	held, err := s.a.Keepers.Akash.Hold.GetBalance(s.ctx, wallet)
	require.NoError(s.t, err)

	return held
}

func (s *unbondingSuite) pending(wallet sdk.AccAddress) bool {
	s.t.Helper()

	pending, err := s.a.Keepers.Akash.Hold.IsPending(s.ctx, wallet)
	require.NoError(s.t, err)

	return pending
}

// stake is what a wallet has left in staking: its delegations and the uakt
// they are worth, its unbonding delegations and the uakt in them, and whether
// it operates a validator. Hold checks the records, whatever they are worth.
type stake struct {
	delegations int
	delegated   int64
	unbondings  int
	unbonding   int64
	validator   bool
}

func (s *unbondingSuite) stake(wallet sdk.AccAddress) stake {
	s.t.Helper()

	staking := s.a.Keepers.Cosmos.Staking
	delegations, err := staking.GetDelegatorDelegations(s.ctx, wallet, math.MaxUint16)
	require.NoError(s.t, err)
	delegated, err := staking.GetDelegatorBonded(s.ctx, wallet)
	require.NoError(s.t, err)
	unbondings, err := staking.GetUnbondingDelegations(s.ctx, wallet, math.MaxUint16)
	require.NoError(s.t, err)
	unbonding, err := staking.GetDelegatorUnbonding(s.ctx, wallet)
	require.NoError(s.t, err)

	_, err = staking.GetValidator(s.ctx, sdk.ValAddress(wallet))
	if !errors.Is(err, stakingtypes.ErrNoValidatorFound) {
		require.NoError(s.t, err)
	}

	return stake{
		delegations: len(delegations),
		delegated:   delegated.Int64(),
		unbondings:  len(unbondings),
		unbonding:   unbonding.Int64(),
		validator:   err == nil,
	}
}

// A pending wallet's unbonding, started before the wallet was listed (as
// unbondings in flight at the upgrade height are), is held when staking
// completes it. A delegator that is not pending, completing in the same
// block, is paid, and hold reports nothing for it.
func TestUnbondingOfPendingWalletIsHeld(t *testing.T) {
	s := newUnbondingSuite(t)
	w, b := s.actor(1, 10_000_000), s.actor(2, 10_000_000)
	val := s.validator()

	s.delegate(w, val, 1_000_000)
	s.delegate(b, val, 1_000_000)
	completion := s.undelegate(w, val, 400_000)
	s.list(w)
	s.undelegate(b, val, 300_000)

	wBefore, bBefore := s.balance(w), s.balance(b)
	events := s.endBlock(completion)

	require.Equal(t, []proto.Message{&htypes.EventFundsHeld{
		Wallet: w.String(),
		Amount: coins(400_000),
		Source: htypes.SourceUnbonding,
	}}, events)
	require.Equal(t, wBefore, s.balance(w))
	require.Equal(t, bBefore+300_000, s.balance(b))
	require.Equal(t, int64(400_000), s.balance(holdkeeper.Address()))
	require.Equal(t, coins(400_000), s.held(w))
	require.True(t, s.pending(w), "600_000 is still delegated")
}

// An unbonding that has not matured pays nothing, so nothing is held.
func TestUnbondingIsNotSweptBeforeMaturity(t *testing.T) {
	s := newUnbondingSuite(t)
	w := s.actor(1, 10_000_000)
	val := s.validator()

	s.delegate(w, val, 1_000_000)
	s.list(w)
	completion := s.undelegate(w, val, 400_000)

	require.Empty(t, s.endBlock(completion.Add(-time.Second)))
	require.Zero(t, s.balance(holdkeeper.Address()))
	require.True(t, s.held(w).IsZero())

	ubd, err := s.a.Keepers.Cosmos.Staking.GetUnbondingDelegation(s.ctx, w, val)
	require.NoError(t, err)
	require.Len(t, ubd.Entries, 1)

	s.endBlock(completion)
	require.Equal(t, int64(400_000), s.balance(holdkeeper.Address()))
	require.Equal(t, coins(400_000), s.held(w))
}

// Unbondings from several validators maturing in one block are all held. The
// wallet, then left with no coins and no stake, is no longer tracked and keeps
// its held balance.
func TestUnbondingsFromSeveralValidatorsInOneBlock(t *testing.T) {
	s := newUnbondingSuite(t)
	v1 := s.validator()
	v2 := s.newValidator()
	s.endBlock(s.ctx.BlockTime())

	w, b := s.actor(1, 10_000_000), s.actor(2, 1_000)
	s.delegate(w, v1, 500_000)
	s.delegate(w, v2, 500_000)
	s.list(w)

	completion := s.undelegate(w, v1, 500_000)
	require.Equal(t, completion, s.undelegate(w, v2, 500_000))

	bank := s.a.Keepers.Cosmos.Bank
	require.NoError(t, bank.SendCoins(s.ctx, w, b, bank.GetAllBalances(s.ctx, w)))

	var held []proto.Message
	for _, event := range s.endBlock(completion) {
		if _, ok := event.(*htypes.EventFundsHeld); ok {
			held = append(held, event)
		}
	}

	each := &htypes.EventFundsHeld{Wallet: w.String(), Amount: coins(500_000), Source: htypes.SourceUnbonding}
	require.Equal(t, []proto.Message{each, each}, held)
	require.Equal(t, coins(1_000_000), s.held(w))
	require.Equal(t, int64(1_000_000), s.balance(holdkeeper.Address()))
	require.Zero(t, s.balance(w))
	require.False(t, s.pending(w), "no coins and no stake are left")
}

// Pending wallets whose unbondings complete in the same block are each held
// their own payout and each untracked or kept on its own: the one left with
// nothing is untracked, the other stays tracked.
func TestUnbondingsOfSeveralPendingWalletsInOneBlock(t *testing.T) {
	s := newUnbondingSuite(t)
	w1, w2 := s.actor(1, 10_000_000), s.actor(2, 1_000_000)
	val := s.validator()

	s.delegate(w1, val, 1_000_000)
	s.delegate(w2, val, 1_000_000)
	s.list(w1, w2)
	completion := s.undelegate(w1, val, 400_000)
	require.Equal(t, completion, s.undelegate(w2, val, 1_000_000))

	w1Before := s.balance(w1)
	events := s.endBlock(completion)

	require.ElementsMatch(t, []proto.Message{
		&htypes.EventFundsHeld{Wallet: w1.String(), Amount: coins(400_000), Source: htypes.SourceUnbonding},
		&htypes.EventFundsHeld{Wallet: w2.String(), Amount: coins(1_000_000), Source: htypes.SourceUnbonding},
	}, events)
	require.Equal(t, coins(400_000), s.held(w1))
	require.Equal(t, coins(1_000_000), s.held(w2))
	require.Equal(t, int64(1_400_000), s.balance(holdkeeper.Address()))
	require.Equal(t, w1Before, s.balance(w1))
	require.True(t, s.allCoins(w2).IsZero())
	require.Equal(t, stake{}, s.stake(w2))
	require.True(t, s.pending(w1), "600_000 is still delegated")
	require.False(t, s.pending(w2), "no coins and no stake are left")
}

// Unbondings from one validator started in different blocks are separate
// entries. Staking pays all of the entries maturing in a block in one
// completion, and for the pair's next queue slot maturing in that block it
// emits a completion paying nothing, since an entry is still in flight. Hold
// holds the sum once and reports nothing for the empty completion.
func TestEntriesMaturingTogetherAreHeldAsOneSum(t *testing.T) {
	s := newUnbondingSuite(t)
	w := s.actor(1, 10_000_000)
	val := s.validator()

	s.delegate(w, val, 1_000_000)
	s.list(w)
	s.undelegate(w, val, 300_000)
	s.endBlock(s.ctx.BlockTime().Add(time.Second))
	together := s.undelegate(w, val, 200_000)
	s.endBlock(s.ctx.BlockTime().Add(time.Second))
	later := s.undelegate(w, val, 100_000)

	ubd, err := s.a.Keepers.Cosmos.Staking.GetUnbondingDelegation(s.ctx, w, val)
	require.NoError(t, err)
	require.Len(t, ubd.Entries, 3)

	wBefore := s.balance(w)
	events := s.endBlock(together)

	var paid []string
	for _, event := range s.ctx.EventManager().Events() {
		delegator, _ := event.GetAttribute(stakingtypes.AttributeKeyDelegator)
		if event.Type == stakingtypes.EventTypeCompleteUnbonding && delegator.Value == w.String() {
			amount, _ := event.GetAttribute(sdk.AttributeKeyAmount)
			paid = append(paid, amount.Value)
		}
	}

	require.Equal(t, []string{"500000uakt", ""}, paid, "staking's completions of w in this block")
	require.Equal(t, []proto.Message{&htypes.EventFundsHeld{
		Wallet: w.String(),
		Amount: coins(500_000),
		Source: htypes.SourceUnbonding,
	}}, events)
	require.Equal(t, coins(500_000), s.held(w))
	require.Equal(t, int64(500_000), s.balance(holdkeeper.Address()))
	require.Equal(t, wBefore, s.balance(w))

	s.endBlock(later)
	require.Equal(t, coins(600_000), s.held(w))
	require.Equal(t, wBefore, s.balance(w))
}

// A slashed unbonding pays, and hold holds, exactly its reduced amount.
func TestSlashedUnbondingIsHeldAtItsReducedAmount(t *testing.T) {
	s := newUnbondingSuite(t)
	w := s.actor(1, 10_000_000)
	val := s.validator()

	s.delegate(w, val, 1_000_000)
	s.list(w)
	height := s.ctx.BlockHeight()
	completion := s.undelegate(w, val, 1_000_000)

	staking := s.a.Keepers.Cosmos.Staking
	ubd, err := staking.GetUnbondingDelegation(s.ctx, w, val)
	require.NoError(t, err)
	slashed, err := staking.SlashUnbondingDelegation(s.ctx, ubd, height, sdkmath.LegacyNewDecWithPrec(5, 1))
	require.NoError(t, err)
	require.Equal(t, int64(500_000), slashed.Int64())

	wBefore := s.balance(w)
	s.endBlock(completion)

	require.Equal(t, coins(500_000), s.held(w))
	require.Equal(t, int64(500_000), s.balance(holdkeeper.Address()))
	require.Equal(t, wBefore, s.balance(w))
}

// A fully slashed unbonding still completes, with nothing to pay, so nothing
// is held. The wallet, then left with no coins and no stake, is no longer
// tracked.
func TestFullySlashedUnbondingHoldsNothing(t *testing.T) {
	s := newUnbondingSuite(t)
	w, b := s.actor(1, 10_000_000), s.actor(2, 1_000)
	val := s.validator()

	s.delegate(w, val, 1_000_000)
	s.list(w)
	height := s.ctx.BlockHeight()
	completion := s.undelegate(w, val, 1_000_000)

	staking := s.a.Keepers.Cosmos.Staking
	ubd, err := staking.GetUnbondingDelegation(s.ctx, w, val)
	require.NoError(t, err)
	slashed, err := staking.SlashUnbondingDelegation(s.ctx, ubd, height, sdkmath.LegacyOneDec())
	require.NoError(t, err)
	require.Equal(t, int64(1_000_000), slashed.Int64())

	bank := s.a.Keepers.Cosmos.Bank
	require.NoError(t, bank.SendCoins(s.ctx, w, b, bank.GetAllBalances(s.ctx, w)))

	require.Empty(t, s.endBlock(completion))
	_, err = staking.GetUnbondingDelegation(s.ctx, w, val)
	require.ErrorIs(t, err, stakingtypes.ErrNoUnbondingDelegation, "staking completes the entry")
	require.True(t, s.held(w).IsZero())
	require.Zero(t, s.balance(holdkeeper.Address()))
	require.False(t, s.pending(w), "no coins and no stake are left")
}

// A cancelled unbonding pays nothing: nothing is held, the delegation is back
// and the wallet stays tracked. Another delegator's unbonding, maturing in the
// same block, is paid, which shows the block did complete unbondings.
func TestCancelledUnbondingPaysNothing(t *testing.T) {
	s := newUnbondingSuite(t)
	w, b := s.actor(1, 10_000_000), s.actor(2, 10_000_000)
	val := s.validator()

	s.delegate(w, val, 1_000_000)
	s.delegate(b, val, 1_000_000)
	s.list(w)
	height := s.ctx.BlockHeight()
	completion := s.undelegate(w, val, 400_000)
	require.Equal(t, completion, s.undelegate(b, val, 300_000))

	_, err := s.msgs.CancelUnbondingDelegation(s.ctx, &stakingtypes.MsgCancelUnbondingDelegation{
		DelegatorAddress: w.String(),
		ValidatorAddress: val.String(),
		Amount:           coin(400_000),
		CreationHeight:   height,
	})
	require.NoError(t, err)

	wBefore, bBefore := s.balance(w), s.balance(b)
	require.Empty(t, s.endBlock(completion))
	require.Equal(t, bBefore+300_000, s.balance(b), "the block completes b's unbonding")
	require.True(t, s.held(w).IsZero())
	require.Equal(t, wBefore, s.balance(w))

	staking := s.a.Keepers.Cosmos.Staking
	delegation, err := staking.GetDelegation(s.ctx, w, val)
	require.NoError(t, err)
	validator, err := staking.GetValidator(s.ctx, val)
	require.NoError(t, err)
	require.Equal(t, int64(1_000_000), validator.TokensFromShares(delegation.Shares).TruncateInt64())
	require.True(t, s.pending(w))
}

// A completed redelegation pays nothing, so nothing is held. The test first
// requires that staking really completed it, or the other checks would pass
// on a redelegation that never matured.
func TestCompletedRedelegationPaysNothing(t *testing.T) {
	s := newUnbondingSuite(t)
	v1 := s.validator()
	v2 := s.newValidator()
	s.endBlock(s.ctx.BlockTime())

	w := s.actor(1, 10_000_000)
	s.delegate(w, v1, 1_000_000)
	s.list(w)

	res, err := s.msgs.BeginRedelegate(s.ctx, stakingtypes.NewMsgBeginRedelegate(w.String(), v1.String(), v2.String(), coin(1_000_000)))
	require.NoError(t, err)

	wBefore := s.balance(w)
	holdEvents := s.endBlock(res.CompletionTime)

	completed := false
	for _, event := range s.ctx.EventManager().Events() {
		if event.Type != stakingtypes.EventTypeCompleteRedelegation {
			continue
		}

		delegator, _ := event.GetAttribute(stakingtypes.AttributeKeyDelegator)
		amount, _ := event.GetAttribute(sdk.AttributeKeyAmount)
		completed = completed || (delegator.Value == w.String() && amount.Value == "1000000uakt")
	}

	require.True(t, completed, "staking completes the redelegation in this block")
	_, err = s.a.Keepers.Cosmos.Staking.GetRedelegation(s.ctx, w, v1, v2)
	require.ErrorIs(t, err, stakingtypes.ErrNoRedelegation)

	require.Empty(t, holdEvents)
	require.True(t, s.held(w).IsZero())
	require.Equal(t, wBefore, s.balance(w))
	require.True(t, s.pending(w))
}

// A wallet whose last unbonding is swept stays tracked while it has a
// delegation or coins of any denom left.
func TestSweptWalletWithAnythingLeftStaysTracked(t *testing.T) {
	uact := sdk.NewInt64Coin(sdkutil.DenomUact, 1)
	cases := []struct {
		name   string
		funds  sdk.Coins // all the wallet holds before it delegates 1_000_000uakt
		unbond int64     // what it unbonds of that delegation
		left   sdk.Coins // the coins it holds once that is swept
		stake  stake     // and its stake left then
	}{
		{name: "delegation", funds: coins(1_000_000), unbond: 400_000, stake: stake{delegations: 1, delegated: 600_000}},
		{name: "bond denom", funds: coins(1_000_001), unbond: 1_000_000, left: coins(1)},
		{name: "other denom", funds: coins(1_000_000).Add(uact), unbond: 1_000_000, left: sdk.NewCoins(uact)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newUnbondingSuite(t)
			w := s.actorHolding(1, tc.funds)
			val := s.validator()

			s.delegate(w, val, 1_000_000)
			s.list(w)
			s.endBlock(s.undelegate(w, val, tc.unbond))

			require.Equal(t, coins(tc.unbond), s.held(w))
			require.Equal(t, tc.left.String(), s.allCoins(w).String())
			require.Equal(t, tc.stake, s.stake(w))
			require.True(t, s.pending(w))
		})
	}
}

// A wallet whose unbondings mature at different times stays tracked, with no
// coins and no delegation left, until the last of them is swept.
func TestWalletStaysTrackedUntilItsLastUnbonding(t *testing.T) {
	s := newUnbondingSuite(t)
	w := s.actor(1, 1_000_000)
	val := s.validator()

	s.delegate(w, val, 1_000_000)
	s.list(w)
	first := s.undelegate(w, val, 400_000)
	s.endBlock(s.ctx.BlockTime().Add(time.Second))
	last := s.undelegate(w, val, 600_000)

	require.Equal(t, []proto.Message{&htypes.EventFundsHeld{
		Wallet: w.String(),
		Amount: coins(400_000),
		Source: htypes.SourceUnbonding,
	}}, s.endBlock(first))
	require.True(t, s.allCoins(w).IsZero())
	require.Equal(t, stake{unbondings: 1, unbonding: 600_000}, s.stake(w))
	require.True(t, s.pending(w), "its last unbonding is still in flight")

	s.endBlock(last)
	require.Equal(t, coins(1_000_000), s.held(w))
	require.True(t, s.allCoins(w).IsZero())
	require.Equal(t, stake{}, s.stake(w))
	require.False(t, s.pending(w), "no coins and no stake are left")
}

// A pending wallet operating a validator stays tracked once its last unbonding
// is swept, with no coins and no stake left, while its validator exists. Its
// own undelegation jails the validator, which then unbonds alongside it; with
// no stake left, staking would remove the validator before paying the
// operator out, so another delegator's stake keeps it.
func TestOperatorStaysTrackedWhileItsValidatorExists(t *testing.T) {
	s := newUnbondingSuite(t)
	val := s.newValidator()
	s.endBlock(s.ctx.BlockTime())

	op, b := sdk.AccAddress(val), s.actor(2, 10_000_000)
	s.delegate(b, val, 1_000_000)
	s.list(op)
	completion := s.undelegate(op, val, 1_000_000)
	require.NoError(t, s.a.Keepers.Cosmos.Bank.SendCoins(s.ctx, op, b, s.allCoins(op)))

	// The undelegation's block: staking starts unbonding the jailed validator.
	s.endBlock(s.ctx.BlockTime())

	require.Equal(t, []proto.Message{&htypes.EventFundsHeld{
		Wallet: op.String(),
		Amount: coins(1_000_000),
		Source: htypes.SourceUnbonding,
	}}, s.endBlock(completion))
	require.True(t, s.allCoins(op).IsZero())
	require.Equal(t, stake{validator: true}, s.stake(op), "b's stake keeps the validator")

	validator, err := s.a.Keepers.Cosmos.Staking.GetValidator(s.ctx, val)
	require.NoError(t, err)
	require.True(t, validator.Jailed, "its operator's undelegation jailed it")
	require.True(t, validator.IsUnbonded(), "it finished unbonding in the payout's block")
	require.True(t, s.pending(op))
}

// An undelegation from a validator jailed for downtime or tombstoned for a
// double sign pays what the delegation is worth after the validator's slash,
// and hold holds all of it, whether the wallet undelegates in the block that
// punishes the validator, where it is still bonded, while it unbonds, or once
// it has unbonded. The wallet, then left with nothing, is no longer tracked.
func TestUndelegationFromPunishedValidatorIsHeld(t *testing.T) {
	cases := []struct {
		name string
		// punish punishes val and runs undelegate in the block the name says.
		punish func(s *unbondingSuite, val sdk.ValAddress, undelegate func())
		left   int64 // what the wallet's 1_000_000uakt delegation is worth then
	}{
		{name: "jailed, in that block", punish: func(s *unbondingSuite, val sdk.ValAddress, undelegate func()) {
			s.jail(val, undelegate)
		}, left: 900_000},
		{name: "jailed, while it unbonds", punish: func(s *unbondingSuite, val sdk.ValAddress, undelegate func()) {
			s.jail(val, nil)
			s.inBlock(undelegate)
		}, left: 900_000},
		{name: "jailed, once unbonded", punish: func(s *unbondingSuite, val sdk.ValAddress, undelegate func()) {
			s.jail(val, nil)
			s.endBlock(s.validatorOf(val).UnbondingTime)
			require.True(s.t, s.validatorOf(val).IsUnbonded())
			s.inBlock(undelegate)
		}, left: 900_000},
		{name: "tombstoned, in that block", punish: func(s *unbondingSuite, val sdk.ValAddress, undelegate func()) {
			s.doubleSign(val, undelegate)
		}, left: 800_000},
		{name: "tombstoned, while it unbonds", punish: func(s *unbondingSuite, val sdk.ValAddress, undelegate func()) {
			s.doubleSign(val, nil)
			s.inBlock(undelegate)
		}, left: 800_000},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newUnbondingSuite(t)
			w := s.actor(1, 1_000_000)

			var val sdk.ValAddress
			s.inBlock(func() { val = s.newValidator() })
			s.inBlock(func() {
				s.delegate(w, val, 1_000_000)
				s.list(w)
			})
			// CometBFT signs with the validator from this block on, and with
			// the delegation from the next, which the punishments report on.
			s.endBlock(s.ctx.BlockTime().Add(time.Second))

			var completion time.Time
			tc.punish(s, val, func() {
				require.Equal(t, stake{delegations: 1, delegated: tc.left}, s.stake(w))
				completion = s.undelegate(w, val, tc.left)
			})

			require.Equal(t, []proto.Message{fundsHeld(w, tc.left)}, s.endBlock(completion))
			require.Equal(t, coins(tc.left), s.held(w))
			require.Equal(t, tc.left, s.balance(holdkeeper.Address()))
			require.True(t, s.allCoins(w).IsZero())
			require.Equal(t, stake{}, s.stake(w))
			require.False(t, s.pending(w), "no coins and no stake are left")
		})
	}
}

// An unbonding in flight when its validator is jailed for downtime or
// tombstoned for a double sign is slashed with the validator if it began at or
// after the height the infraction's stake is counted from, and hold holds each
// at what staking pays. Here that height is the later unbonding's: two blocks
// before the jailing block, or one before the double-signed block.
func TestUnbondingInFlightWhenItsValidatorIsPunished(t *testing.T) {
	cases := []struct {
		name   string
		punish func(*unbondingSuite, sdk.ValAddress)
		later  int64 // what staking pays for the later, 200_000uakt unbonding
		tokens int64 // what the validator keeps of its 1_500_000uakt
	}{
		{name: "jailed", punish: func(s *unbondingSuite, val sdk.ValAddress) {
			s.jail(val, nil)
		}, later: 180_000, tokens: 1_420_000},
		{name: "tombstoned", punish: func(s *unbondingSuite, val sdk.ValAddress) {
			s.doubleSign(val, nil)
		}, later: 160_000, tokens: 1_340_000},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newUnbondingSuite(t)
			w := s.actor(1, 10_000_000)

			var val sdk.ValAddress
			var earlier, later time.Time
			s.inBlock(func() { val = s.newValidator() })
			s.inBlock(func() {
				s.delegate(w, val, 1_000_000)
				s.list(w)
			})
			s.inBlock(func() { earlier = s.undelegate(w, val, 300_000) })
			s.inBlock(func() { later = s.undelegate(w, val, 200_000) })

			require.False(t, s.validatorOf(val).IsJailed())
			tc.punish(s, val)
			require.Equal(t, tc.tokens, s.validatorOf(val).Tokens.Int64(), "slashed at the power CometBFT had for it")

			wBefore := s.balance(w)
			require.Equal(t, []proto.Message{fundsHeld(w, 300_000)}, s.endBlock(earlier))
			require.Equal(t, []proto.Message{fundsHeld(w, tc.later)}, s.endBlock(later))
			require.Equal(t, coins(300_000+tc.later), s.held(w))
			require.Equal(t, 300_000+tc.later, s.balance(holdkeeper.Address()))
			require.Equal(t, wBefore, s.balance(w))
			require.True(t, s.pending(w), "its slashed delegation is left")
		})
	}
}
