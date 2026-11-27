package v2_3_0

import (
	"context"
	"fmt"

	"cosmossdk.io/log"
	storetypes "cosmossdk.io/store/types"
	upgradetypes "cosmossdk.io/x/upgrade/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"

	holdtypes "pkg.akt.dev/go/node/hold/v1"

	apptypes "pkg.akt.dev/node/v2/app/types"
	utypes "pkg.akt.dev/node/v2/upgrades/types"
)

const UpgradeName = "v2.3.0"

type upgrade struct {
	*apptypes.App
	log log.Logger
}

func NewUpgrade(logger log.Logger, app *apptypes.App) (utypes.IUpgrade, error) {
	return &upgrade{App: app, log: logger}, nil
}

func (*upgrade) StoreLoader() *storetypes.StoreUpgrades {
	return &storetypes.StoreUpgrades{
		Added:   []string{holdtypes.StoreKey},
		Deleted: []string{},
	}
}

// UpgradeHandler installs x/hold, whose InitGenesis creates the hold module
// account, and loads the pending wallets, clearing their custom withdraw
// addresses. All of it commits together or not at all.
func (up *upgrade) UpgradeHandler() upgradetypes.UpgradeHandler {
	return func(ctx context.Context, _ upgradetypes.Plan, fromVM module.VersionMap) (module.VersionMap, error) {
		if _, exists := fromVM[holdtypes.ModuleName]; exists {
			return nil, fmt.Errorf("%s is already present in the pre-upgrade version map", holdtypes.ModuleName)
		}

		sctx := sdk.UnwrapSDKContext(ctx)

		holdAddr := authtypes.NewModuleAddress(holdtypes.ModuleName)
		if acc := up.Keepers.Cosmos.Acct.GetAccount(sctx, holdAddr); acc != nil {
			if _, ok := acc.(sdk.ModuleAccountI); !ok {
				base := authtypes.NewBaseAccount(holdAddr, nil, acc.GetAccountNumber(), acc.GetSequence())
				up.Keepers.Cosmos.Acct.SetModuleAccount(sctx, authtypes.NewModuleAccount(base, holdtypes.ModuleName))
			}
		}

		toVM, err := up.MM.RunMigrations(sctx, up.Configurator, fromVM)
		if err != nil {
			return nil, err
		}

		wallets, err := ParsePendingWallets(pendingWallets, up.AC)
		if err != nil {
			return nil, fmt.Errorf("pending wallets: %w", err)
		}

		if err := up.Keepers.Akash.Hold.AddPendingWallets(sctx, wallets); err != nil {
			return nil, fmt.Errorf("load pending wallets: %w", err)
		}

		up.log.Info("listed pending wallets handed to x/hold", "count", len(wallets))

		return toVM, nil
	}
}
