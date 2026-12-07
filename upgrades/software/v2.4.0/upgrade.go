package v2_4_0

import (
	"context"
	"fmt"

	"cosmossdk.io/log"
	storetypes "cosmossdk.io/store/types"
	upgradetypes "cosmossdk.io/x/upgrade/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"

	bmetypes "pkg.akt.dev/go/node/bme/v1"
	holdtypes "pkg.akt.dev/go/node/hold/v1"

	apptypes "pkg.akt.dev/node/v2/app/types"
	utypes "pkg.akt.dev/node/v2/upgrades/types"
)

const UpgradeName = "v2.4.0"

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

// UpgradeHandler runs the module migrations, then sets hold's params to
// DefaultParams, which let a frozen wallet close its deployments and leases;
// the params v2.3.0 stored are empty. The wallets v2.3.0 made pending need no
// step: the keeper reads them as frozen wallets at the same prefix.
//
// It also sets bme's new act_dest param to its default, escrow and bme, and
// keeps bme's other params. Without it, accounts could send ACT nowhere while
// ACT sends are disabled, so ACT deposits and burns would fail.
func (up *upgrade) UpgradeHandler() upgradetypes.UpgradeHandler {
	return func(ctx context.Context, _ upgradetypes.Plan, fromVM module.VersionMap) (module.VersionMap, error) {
		sctx := sdk.UnwrapSDKContext(ctx)

		toVM, err := up.MM.RunMigrations(sctx, up.Configurator, fromVM)
		if err != nil {
			return nil, err
		}

		if err := up.Keepers.Akash.Hold.SetParams(sctx, holdtypes.DefaultParams()); err != nil {
			return nil, fmt.Errorf("set hold params: %w", err)
		}

		bmeParams, err := up.Keepers.Akash.Bme.GetParams(sctx)
		if err != nil {
			return nil, fmt.Errorf("get bme params: %w", err)
		}

		bmeParams.ActDest = bmetypes.DefaultParams().ActDest
		if err := bmeParams.Validate(); err != nil {
			return nil, fmt.Errorf("validate bme params: %w", err)
		}

		if err := up.Keepers.Akash.Bme.SetParams(sctx, bmeParams); err != nil {
			return nil, fmt.Errorf("set bme params: %w", err)
		}

		return toVM, nil
	}
}
