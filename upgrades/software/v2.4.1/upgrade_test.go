package v2_4_1_test

import (
	"bytes"
	"testing"

	"cosmossdk.io/log"
	sdkmath "cosmossdk.io/math"
	storetypes "cosmossdk.io/store/types"
	upgradetypes "cosmossdk.io/x/upgrade/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	minttypes "github.com/cosmos/cosmos-sdk/x/mint/types"
	"github.com/stretchr/testify/require"

	bmetypes "pkg.akt.dev/go/node/bme/v1"
	"pkg.akt.dev/go/sdkutil"

	"pkg.akt.dev/node/v2/app"
	"pkg.akt.dev/node/v2/testutil/state"
	upgrade "pkg.akt.dev/node/v2/upgrades/software/v2.4.1"
	utypes "pkg.akt.dev/node/v2/upgrades/types"
)

const deposit int64 = 300_000_000_000

var (
	distrAddr = authtypes.NewModuleAddress(distrtypes.ModuleName)
	bmeAddr   = authtypes.NewModuleAddress(bmetypes.ModuleName)
	donor     = sdk.AccAddress(bytes.Repeat([]byte{1}, 20))
)

type suite struct {
	app *app.AkashApp
	ctx sdk.Context
}

// setup returns an app on chainID whose community pool gained pool uakt.
func setup(t *testing.T, chainID string, pool int64) *suite {
	t.Helper()

	ssuite := state.SetupTestSuite(t)
	t.Cleanup(func() { require.NoError(t, ssuite.App().Close()) })

	a := ssuite.App()
	ctx, _ := a.NewContext(false).CacheContext()
	s := &suite{
		app: a,
		ctx: ctx.WithBlockHeight(100).WithChainID(chainID).WithEventManager(sdk.NewEventManager()),
	}

	coins := sdk.NewCoins(akt(pool))
	s.fund(t, donor, coins)
	require.NoError(t, a.Keepers.Cosmos.Distr.FundCommunityPool(s.ctx, coins, donor))

	return s
}

func akt(n int64) sdk.Coin {
	return sdk.NewInt64Coin(sdkutil.DenomUakt, n)
}

func (s *suite) fund(t *testing.T, addr sdk.AccAddress, coins sdk.Coins) {
	t.Helper()

	bank := s.app.Keepers.Cosmos.Bank
	require.NoError(t, bank.MintCoins(s.ctx, minttypes.ModuleName, coins))
	require.NoError(t, bank.SendCoinsFromModuleToAccount(s.ctx, minttypes.ModuleName, addr, coins))
}

func (s *suite) balance(addr sdk.AccAddress) sdkmath.Int {
	return s.app.Keepers.Cosmos.Bank.GetBalance(s.ctx, addr, sdkutil.DenomUakt).Amount
}

func (s *suite) pool(t *testing.T) sdkmath.LegacyDec {
	t.Helper()

	feePool, err := s.app.Keepers.Cosmos.Distr.FeePool.Get(s.ctx)
	require.NoError(t, err)

	return feePool.CommunityPool.AmountOf(sdkutil.DenomUakt)
}

func (s *suite) upgrade(t *testing.T) error {
	t.Helper()

	factory := utypes.GetUpgradesList()[upgrade.UpgradeName]
	require.NotNil(t, factory)

	up, err := factory(log.NewNopLogger(), s.app.App)
	require.NoError(t, err)
	require.Equal(t, &storetypes.StoreUpgrades{Added: []string{}, Deleted: []string{}}, up.StoreLoader())

	plan := upgradetypes.Plan{Name: upgrade.UpgradeName, Height: s.ctx.BlockHeight()}
	versions, err := up.UpgradeHandler()(s.ctx, plan, s.app.MM.GetVersionMap())
	if err == nil {
		require.Equal(t, s.app.MM.GetVersionMap(), versions, "the upgrade runs no migrations")
	}

	return err
}

// The deposit leaves the community pool and the distribution account, reaches
// the vault in full, mints nothing and adds no remint credit.
func TestUpgradeFundsVault(t *testing.T) {
	for _, chainID := range []string{"akashnet-2", "localakash"} {
		t.Run(chainID, func(t *testing.T) {
			s := setup(t, chainID, 2*deposit)
			bank := s.app.Keepers.Cosmos.Bank

			pool, distr, vault := s.pool(t), s.balance(distrAddr), s.balance(bmeAddr)
			supply := bank.GetSupply(s.ctx, sdkutil.DenomUakt)
			before, err := s.app.Keepers.Akash.Bme.GetState(s.ctx)
			require.NoError(t, err)

			require.NoError(t, s.upgrade(t))

			moved := sdkmath.NewInt(deposit)
			require.Equal(t, pool.Sub(moved.ToLegacyDec()), s.pool(t))
			require.Equal(t, distr.Sub(moved), s.balance(distrAddr))
			require.Equal(t, vault.Add(moved), s.balance(bmeAddr))
			require.Equal(t, supply, bank.GetSupply(s.ctx, sdkutil.DenomUakt))

			after, err := s.app.Keepers.Akash.Bme.GetState(s.ctx)
			require.NoError(t, err)
			require.Equal(t, before.RemintCredits, after.RemintCredits)

			want, err := sdk.TypedEventToEvent(&bmetypes.EventVaultFunded{
				Amount:          akt(deposit),
				Source:          distrAddr.String(),
				NewVaultBalance: akt(vault.Int64() + deposit),
			})
			require.NoError(t, err)
			require.Contains(t, s.ctx.EventManager().Events(), want)
		})
	}
}

// A community pool short of the deposit fails the upgrade on mainnet. Any other
// network upgrades without it. Neither moves funds.
func TestUpgradePoolShort(t *testing.T) {
	for chainID, fails := range map[string]bool{"akashnet-2": true, "sandbox-2": false} {
		t.Run(chainID, func(t *testing.T) {
			s := setup(t, chainID, 1_000_000)
			require.True(t, s.pool(t).LT(sdkmath.LegacyNewDec(deposit)))
			pool, distr, vault := s.pool(t), s.balance(distrAddr), s.balance(bmeAddr)

			err := s.upgrade(t)
			if fails {
				require.ErrorIs(t, err, distrtypes.ErrBadDistribution)
			} else {
				require.NoError(t, err)
			}

			require.Equal(t, pool, s.pool(t))
			require.Equal(t, distr, s.balance(distrAddr))
			require.Equal(t, vault, s.balance(bmeAddr))
		})
	}
}

// Anyone can add AKT to the vault with an ordinary send, but ACT sends to it
// stay disabled.
func TestVaultReceivesAKT(t *testing.T) {
	s := setup(t, "akashnet-2", 2*deposit)
	require.NoError(t, s.upgrade(t))

	act := sdk.NewInt64Coin(sdkutil.DenomUact, 1_000)
	s.fund(t, donor, sdk.NewCoins(akt(1_000), act))
	s.app.Keepers.Cosmos.Bank.SetSendEnabled(s.ctx, sdkutil.DenomUact, false)

	send := func(coin sdk.Coin) error {
		msg := banktypes.NewMsgSend(donor, bmeAddr, sdk.NewCoins(coin))
		_, err := s.app.MsgServiceRouter().Handler(msg)(s.ctx, msg)

		return err
	}

	vault := s.balance(bmeAddr)
	require.NoError(t, send(akt(1_000)))
	require.Equal(t, vault.AddRaw(1_000), s.balance(bmeAddr))
	require.ErrorIs(t, send(act), banktypes.ErrSendDisabled)
}
