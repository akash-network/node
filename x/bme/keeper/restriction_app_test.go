package keeper_test

import (
	"bytes"
	"testing"

	abci "github.com/cometbft/cometbft/abci/types"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	"github.com/cosmos/cosmos-sdk/x/auth/ante"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	distrkeeper "github.com/cosmos/cosmos-sdk/x/distribution/keeper"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	minttypes "github.com/cosmos/cosmos-sdk/x/mint/types"
	stakingkeeper "github.com/cosmos/cosmos-sdk/x/staking/keeper"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	"github.com/stretchr/testify/require"

	types "pkg.akt.dev/go/node/bme/v1"
	dv1 "pkg.akt.dev/go/node/deployment/v1"
	emodule "pkg.akt.dev/go/node/escrow/module"
	etypes "pkg.akt.dev/go/node/escrow/types/v1"
	deposit "pkg.akt.dev/go/node/types/deposit/v1"
	"pkg.akt.dev/go/sdkutil"

	"pkg.akt.dev/node/v2/app"
	"pkg.akt.dev/node/v2/testutil/state"
	bmehandler "pkg.akt.dev/node/v2/x/bme/handler"
	holdkeeper "pkg.akt.dev/node/v2/x/hold/keeper"
)

var (
	distrAddr        = authtypes.NewModuleAddress(distrtypes.ModuleName)
	feeCollectorAddr = authtypes.NewModuleAddress(authtypes.FeeCollectorName)
	escrowAddr       = authtypes.NewModuleAddress(emodule.ModuleName)
)

// actSuite runs the app's own keepers, so every bank send passes through the
// send restrictions the app registers. ACT sends are disabled, as on mainnet,
// and holder holds ACT, as after minting it or an escrow refund.
type actSuite struct {
	app    *app.AkashApp
	ctx    sdk.Context
	holder sdk.AccAddress
}

func setupACTSuite(t *testing.T) *actSuite {
	t.Helper()

	// Transactions run from height 1, and bme's ledger IDs need a height.
	ssuite := state.SetupTestSuite(t)
	s := &actSuite{
		app:    ssuite.App(),
		ctx:    ssuite.Context().WithBlockHeight(1),
		holder: sdk.AccAddress(bytes.Repeat([]byte{1}, 20)),
	}

	s.app.Keepers.Cosmos.Bank.SetSendEnabled(s.ctx, sdkutil.DenomUact, false)
	s.fund(t, s.holder, sdk.NewCoins(actCoin(1_000_000), aktCoin(10_000_000)))

	return s
}

func actCoin(n int64) sdk.Coin {
	return sdk.NewInt64Coin(sdkutil.DenomUact, n)
}

func aktCoin(n int64) sdk.Coin {
	return sdk.NewInt64Coin(sdkutil.DenomUakt, n)
}

// fund mints coins to addr. The mint module pays them out, as bme pays out the
// ACT it mints.
func (s *actSuite) fund(t *testing.T, addr sdk.AccAddress, coins sdk.Coins) {
	t.Helper()

	bank := s.app.Keepers.Cosmos.Bank
	require.NoError(t, bank.MintCoins(s.ctx, minttypes.ModuleName, coins))
	require.NoError(t, bank.SendCoinsFromModuleToAccount(s.ctx, minttypes.ModuleName, addr, coins))
}

func (s *actSuite) actBalance(addr sdk.AccAddress) sdk.Coin {
	return s.app.Keepers.Cosmos.Bank.GetBalance(s.ctx, addr, sdkutil.DenomUact)
}

func (s *actSuite) validator(t *testing.T) stakingtypes.Validator {
	t.Helper()

	vals, err := s.app.Keepers.Cosmos.Staking.GetAllValidators(s.ctx)
	require.NoError(t, err)
	require.Len(t, vals, 1)

	return vals[0]
}

// nextBlock moves to the next block height. Distribution pays a delegation no
// rewards in the block it starts, and each withdrawal starts it again.
func (s *actSuite) nextBlock() {
	s.ctx = s.ctx.WithBlockHeight(s.ctx.BlockHeight() + 1)
}

// reward hands coins to the validator's delegators through distribution, as
// the deposits made into its rewards pool before the restriction did.
func (s *actSuite) reward(t *testing.T, coins sdk.Coins) {
	t.Helper()

	bank := s.app.Keepers.Cosmos.Bank
	require.NoError(t, bank.MintCoins(s.ctx, minttypes.ModuleName, coins))
	require.NoError(t, bank.SendCoinsFromModuleToModule(s.ctx, minttypes.ModuleName, distrtypes.ModuleName, coins))
	require.NoError(t, s.app.Keepers.Cosmos.Distr.AllocateTokensToValidator(s.ctx, s.validator(t), sdk.NewDecCoinsFromCoins(coins...)))
}

// A holder cannot move ACT into distribution: neither into a validator's
// rewards pool, which the validator's delegators withdraw, nor into the
// community pool, which governance spends.
func TestACTStaysOutOfDistribution(t *testing.T) {
	s := setupACTSuite(t)
	msgs := distrkeeper.NewMsgServerImpl(s.app.Keepers.Cosmos.Distr)
	amt := sdk.NewCoins(actCoin(1_000_000))

	_, err := msgs.DepositValidatorRewardsPool(s.ctx,
		distrtypes.NewMsgDepositValidatorRewardsPool(s.holder.String(), s.validator(t).GetOperator(), amt))
	require.ErrorIs(t, err, banktypes.ErrSendDisabled)

	_, err = msgs.FundCommunityPool(s.ctx, distrtypes.NewMsgFundCommunityPool(amt, s.holder.String()))
	require.ErrorIs(t, err, banktypes.ErrSendDisabled)

	require.Equal(t, actCoin(1_000_000), s.actBalance(s.holder))
	require.True(t, s.actBalance(distrAddr).IsZero())
}

// A holder cannot pay fees in ACT: the fees a block collects are shared out to
// every validator and delegator.
func TestACTCannotPayFees(t *testing.T) {
	s := setupACTSuite(t)
	acc := s.app.Keepers.Cosmos.Acct.GetAccount(s.ctx, s.holder)

	err := ante.DeductFees(s.app.Keepers.Cosmos.Bank, s.ctx, acc, sdk.NewCoins(aktCoin(5_000), actCoin(1)))
	require.ErrorIs(t, err, sdkerrors.ErrInsufficientFunds)
	require.ErrorContains(t, err, banktypes.ErrSendDisabled.Error())

	require.Equal(t, actCoin(1_000_000), s.actBalance(s.holder))
	require.True(t, s.actBalance(feeCollectorAddr).IsZero())
}

// ACT still moves along its own path, through the keepers that carry it: into
// escrow as a deployment's deposit and back out as a refund when the
// deployment's escrow account closes, and into bme as a request to burn it.
func TestACTMovesThroughEscrowAndBME(t *testing.T) {
	s := setupACTSuite(t)
	escrow := s.app.Keepers.Akash.Escrow
	id := dv1.DeploymentID{Owner: s.holder.String(), DSeq: 1}.ToEscrowAccountID()

	require.NoError(t, escrow.AccountCreate(s.ctx, id, s.holder, []etypes.Depositor{{
		Owner:   s.holder.String(),
		Height:  s.ctx.BlockHeight(),
		Source:  deposit.SourceBalance,
		Balance: sdk.NewDecCoinFromCoin(actCoin(600_000)),
	}}))
	require.Equal(t, actCoin(400_000), s.actBalance(s.holder))
	require.Equal(t, actCoin(600_000), s.actBalance(escrowAddr))

	require.NoError(t, escrow.AccountClose(s.ctx, id))
	require.Equal(t, actCoin(1_000_000), s.actBalance(s.holder))

	msgs := bmehandler.NewMsgServerImpl(s.app.Keepers.Akash.Bme, s.app.Keepers.Cosmos.Acct, s.app.Keepers.Cosmos.Bank)
	_, err := msgs.BurnACT(s.ctx, &types.MsgBurnACT{
		Owner:       s.holder.String(),
		To:          s.holder.String(),
		CoinsToBurn: actCoin(300_000),
	})
	require.NoError(t, err)
	require.Equal(t, actCoin(700_000), s.actBalance(s.holder))
}

// ACT already in distribution when the restriction takes effect, as on
// mainnet, still pays out. Delegators withdraw it, and a delegation change,
// which withdraws the delegator's rewards first, still goes through.
func TestACTInDistributionPaysOut(t *testing.T) {
	s := setupACTSuite(t)
	staking := stakingkeeper.NewMsgServerImpl(s.app.Keepers.Cosmos.Staking)
	distr := distrkeeper.NewMsgServerImpl(s.app.Keepers.Cosmos.Distr)
	val := s.validator(t).GetOperator()

	// The holder's stake matches the validator's genesis stake, so the
	// holder earns half of the validator's rewards.
	_, err := staking.Delegate(s.ctx, stakingtypes.NewMsgDelegate(s.holder.String(), val, aktCoin(1_000_000)))
	require.NoError(t, err)

	s.nextBlock()
	s.reward(t, sdk.NewCoins(actCoin(1_000_000)))
	_, err = distr.WithdrawDelegatorReward(s.ctx, distrtypes.NewMsgWithdrawDelegatorReward(s.holder.String(), val))
	require.NoError(t, err)
	require.Equal(t, actCoin(1_500_000), s.actBalance(s.holder))

	s.nextBlock()
	s.reward(t, sdk.NewCoins(actCoin(1_000_000)))
	_, err = staking.Delegate(s.ctx, stakingtypes.NewMsgDelegate(s.holder.String(), val, aktCoin(1_000_000)))
	require.NoError(t, err)
	require.Equal(t, actCoin(2_000_000), s.actBalance(s.holder))
}

// ACT that distribution pays a frozen wallet is held for it. The hold
// restriction, which runs first, sends the payout into the hold module account
// instead, and this one lets it through, as it comes from distribution.
func TestACTPayoutToFrozenWalletIsHeld(t *testing.T) {
	s := setupACTSuite(t)
	staking := stakingkeeper.NewMsgServerImpl(s.app.Keepers.Cosmos.Staking)
	distr := distrkeeper.NewMsgServerImpl(s.app.Keepers.Cosmos.Distr)
	hold := s.app.Keepers.Akash.Hold
	val := s.validator(t).GetOperator()

	_, err := staking.Delegate(s.ctx, stakingtypes.NewMsgDelegate(s.holder.String(), val, aktCoin(1_000_000)))
	require.NoError(t, err)
	require.NoError(t, hold.FreezeWallets(s.ctx, []sdk.AccAddress{s.holder}))

	s.nextBlock()
	s.reward(t, sdk.NewCoins(actCoin(1_000_000)))
	_, err = distr.WithdrawDelegatorReward(s.ctx, distrtypes.NewMsgWithdrawDelegatorReward(s.holder.String(), val))
	require.NoError(t, err)

	held, err := hold.GetBalance(s.ctx, s.holder)
	require.NoError(t, err)
	require.Equal(t, sdk.NewCoins(actCoin(500_000)), held)
	require.Equal(t, actCoin(500_000), s.actBalance(holdkeeper.Address()))
	require.Equal(t, actCoin(1_000_000), s.actBalance(s.holder))
}

// ACT fees collected before the restriction took effect are still swept into
// distribution. The sweep starts every block, so a failed one halts the chain.
func TestACTFeesCollectedEarlierAreSwept(t *testing.T) {
	s := setupACTSuite(t)
	bank := s.app.Keepers.Cosmos.Bank
	fees := sdk.NewCoins(actCoin(1_000))
	require.NoError(t, bank.MintCoins(s.ctx, minttypes.ModuleName, fees))
	require.NoError(t, bank.SendCoinsFromModuleToModule(s.ctx, minttypes.ModuleName, authtypes.FeeCollectorName, fees))

	val := s.validator(t)
	consAddr, err := val.GetConsAddr()
	require.NoError(t, err)
	power := val.GetConsensusPower(sdk.DefaultPowerReduction)
	votes := []abci.VoteInfo{{
		Validator:   abci.Validator{Address: consAddr, Power: power},
		BlockIdFlag: cmtproto.BlockIDFlagCommit,
	}}

	require.NoError(t, s.app.Keepers.Cosmos.Distr.AllocateTokens(s.ctx, power, votes))
	require.True(t, s.actBalance(feeCollectorAddr).IsZero())
	require.Equal(t, actCoin(1_000), s.actBalance(distrAddr))
}

// Governance changes act_dest with bme's MsgUpdateParams. Once it lists
// distribution's address, accounts can fund the community pool with ACT.
func TestACTDestSetByGovernance(t *testing.T) {
	s := setupACTSuite(t)
	bme := s.app.Keepers.Akash.Bme

	params, err := bme.GetParams(s.ctx)
	require.NoError(t, err)
	params.ActDest = append(params.ActDest, distrAddr.String())

	msgs := bmehandler.NewMsgServerImpl(bme, s.app.Keepers.Cosmos.Acct, s.app.Keepers.Cosmos.Bank)
	_, err = msgs.UpdateParams(s.ctx, &types.MsgUpdateParams{Authority: bme.GetAuthority(), Params: params})
	require.NoError(t, err)

	distr := distrkeeper.NewMsgServerImpl(s.app.Keepers.Cosmos.Distr)
	_, err = distr.FundCommunityPool(s.ctx, distrtypes.NewMsgFundCommunityPool(sdk.NewCoins(actCoin(10)), s.holder.String()))
	require.NoError(t, err)
	require.Equal(t, actCoin(999_990), s.actBalance(s.holder))
}

// The restriction follows bank's send-enabled flag for ACT: once governance
// enables ACT sends, ACT moves freely, through distribution too.
func TestACTMovesFreelyOnceSendsEnabled(t *testing.T) {
	s := setupACTSuite(t)
	s.app.Keepers.Cosmos.Bank.SetSendEnabled(s.ctx, sdkutil.DenomUact, true)
	msgs := distrkeeper.NewMsgServerImpl(s.app.Keepers.Cosmos.Distr)

	_, err := msgs.FundCommunityPool(s.ctx, distrtypes.NewMsgFundCommunityPool(sdk.NewCoins(actCoin(10)), s.holder.String()))
	require.NoError(t, err)
	require.Equal(t, actCoin(999_990), s.actBalance(s.holder))
}
