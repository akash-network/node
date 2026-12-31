package upgrades

import (
	"fmt"
	"strings"
	"testing"

	sdkmodule "github.com/cosmos/cosmos-sdk/types/module"
	"github.com/stretchr/testify/require"
	"golang.org/x/mod/semver"

	mv1 "pkg.akt.dev/go/node/market/v1"
	ptypes "pkg.akt.dev/go/node/provider/v1beta4"

	utypes "pkg.akt.dev/node/v2/upgrades/types"
)

func TestUpgradesRegistered(t *testing.T) {
	for _, version := range []string{"v2.1.0", "v2.2.0", "v2.3.0", "v2.4.0", "v2.4.1"} {
		require.Contains(t, utypes.GetUpgradesList(), version)
	}
}

func TestVerificationMigrationVersions(t *testing.T) {
	versions := func(module string) []uint64 {
		var result []uint64
		utypes.ModuleMigrations(module, nil, func(_ string, version uint64, _ sdkmodule.MigrationHandler) {
			result = append(result, version)
		})
		return result
	}

	require.ElementsMatch(t, []uint64{8, 9}, versions(mv1.ModuleName))
	require.ElementsMatch(t, []uint64{3}, versions(ptypes.ModuleName))
}

func TestUpgradesName(t *testing.T) {
	upgrades := utypes.GetUpgradesList()
	require.NotNil(t, upgrades)

	for name := range upgrades {
		// NOTE this is the only exception to the upgrade name
		// Rest MUST be compliant with SEMVER
		if name == "akash_v0.15.0_cosmos_v0.44.x" {
			continue
		}

		require.True(t, strings.HasPrefix(name, "v"), "upgrade name must start with \"v\"")

		require.True(t, semver.IsValid(name), fmt.Sprintf("upgrade name \"%s\" must be valid Semver", name))
	}
}
