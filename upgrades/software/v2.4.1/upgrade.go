package v2_4_1

import (
	"context"
	"fmt"

	"cosmossdk.io/log"
	storetypes "cosmossdk.io/store/types"
	upgradetypes "cosmossdk.io/x/upgrade/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"

	bmetypes "pkg.akt.dev/go/node/bme/v1"
	"pkg.akt.dev/go/sdkutil"

	apptypes "pkg.akt.dev/node/v2/app/types"
	utypes "pkg.akt.dev/node/v2/upgrades/types"
)

const (
	UpgradeName = "v2.4.1"

	mainnetChainID = "akashnet-2"

	// vaultDeposit is the uakt moved to the BME vault, 300,000 AKT as stated
	// in the upgrade proposal.
	vaultDeposit int64 = 300_000_000_000
)

type upgrade struct {
	*apptypes.App
	log log.Logger
}

func NewUpgrade(logger log.Logger, app *apptypes.App) (utypes.IUpgrade, error) {
	return &upgrade{App: app, log: logger}, nil
}

func (*upgrade) StoreLoader() *storetypes.StoreUpgrades {
	return &storetypes.StoreUpgrades{
		Added:   []string{},
		Deleted: []string{},
	}
}

// UpgradeHandler runs the module migrations, then moves vaultDeposit from the
// community pool to the BME vault, as v2.0.0 did to seed it. That raises the
// collateral ratio, which has stopped ACT mints since it fell below the halt
// threshold.
func (up *upgrade) UpgradeHandler() upgradetypes.UpgradeHandler {
	return func(ctx context.Context, _ upgradetypes.Plan, fromVM module.VersionMap) (module.VersionMap, error) {
		sctx := sdk.UnwrapSDKContext(ctx)

		toVM, err := up.MM.RunMigrations(sctx, up.Configurator, fromVM)
		if err != nil {
			return nil, err
		}

		if err := up.fundVault(sctx); err != nil {
			return nil, fmt.Errorf("fund bme vault: %w", err)
		}

		return toVM, nil
	}
}

// fundVault moves vaultDeposit from the community pool to the BME vault. A pool
// that cannot cover it fails the upgrade on mainnet. Other networks, whose
// pools may be small, skip the deposit.
func (up *upgrade) fundVault(sctx sdk.Context) error {
	deposit := sdk.NewInt64Coin(sdkutil.DenomUakt, vaultDeposit)

	feePool, err := up.Keepers.Cosmos.Distr.FeePool.Get(sctx)
	if err != nil {
		return fmt.Errorf("get fee pool: %w", err)
	}

	// The community pool is a share of the distribution module account's
	// balance, so it is reduced separately from the transfer.
	remaining, short := feePool.CommunityPool.SafeSub(sdk.NewDecCoinsFromCoins(deposit))
	if short {
		if sctx.ChainID() == mainnetChainID {
			return distrtypes.ErrBadDistribution.Wrapf("community pool %s does not cover %s", feePool.CommunityPool, deposit)
		}

		up.log.Info("community pool does not cover the bme vault deposit, skipping it", "deposit", deposit.String())

		return nil
	}

	bank := up.Keepers.Cosmos.Bank
	if err := bank.SendCoinsFromModuleToModule(sctx, distrtypes.ModuleName, bmetypes.ModuleName, sdk.NewCoins(deposit)); err != nil {
		return fmt.Errorf("transfer %s: %w", deposit, err)
	}

	feePool.CommunityPool = remaining
	if err := up.Keepers.Cosmos.Distr.FeePool.Set(sctx, feePool); err != nil {
		return fmt.Errorf("set fee pool: %w", err)
	}

	acct := up.Keepers.Cosmos.Acct

	return sctx.EventManager().EmitTypedEvent(&bmetypes.EventVaultFunded{
		Amount:          deposit,
		Source:          acct.GetModuleAddress(distrtypes.ModuleName).String(),
		NewVaultBalance: bank.GetBalance(sctx, acct.GetModuleAddress(bmetypes.ModuleName), deposit.Denom),
	})
}
