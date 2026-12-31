// Package v3_0_0
// nolint revive
package v3_0_0

import (
	mv1 "pkg.akt.dev/go/node/market/v1"
	ptypes "pkg.akt.dev/go/node/provider/v1beta4"

	utypes "pkg.akt.dev/node/v2/upgrades/types"
)

func init() {
	utypes.RegisterMigration(mv1.ModuleName, 9, newMarketV10Migration)
	utypes.RegisterMigration(ptypes.ModuleName, 3, newProviderMigration)
}
