package v2_4_0_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"cosmossdk.io/collections"
	"cosmossdk.io/log"
	storetypes "cosmossdk.io/store/types"
	upgradetypes "cosmossdk.io/x/upgrade/types"
	"github.com/cosmos/cosmos-sdk/runtime"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	bmetypes "pkg.akt.dev/go/node/bme/v1"
	htypes "pkg.akt.dev/go/node/hold/v1"

	"pkg.akt.dev/node/v2/app"
	"pkg.akt.dev/node/v2/testutil/state"
	upgrade "pkg.akt.dev/node/v2/upgrades/software/v2.4.0"
	utypes "pkg.akt.dev/node/v2/upgrades/types"
)

// preUpgrade returns an app context in v2.3.0's hold state: empty params, and
// wallets written through v2.3.0's KeySet "pending_wallets".
func preUpgrade(t *testing.T, wallets []sdk.AccAddress) (*app.AkashApp, sdk.Context) {
	t.Helper()

	root, err := filepath.Abs(filepath.Join("..", "..", "..", ".cache", "hold-test-homes"))
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(root, 0o700))
	t.Setenv("TMPDIR", root)

	ssuite := state.SetupTestSuite(t)
	t.Cleanup(func() { require.NoError(t, ssuite.App().Close()) })
	a := ssuite.App()

	ctx, _ := a.NewContext(false).CacheContext()
	ctx = ctx.WithBlockHeight(100).WithEventManager(sdk.NewEventManager())

	require.NoError(t, a.Keepers.Akash.Hold.SetParams(ctx, htypes.Params{}))

	sb := collections.NewSchemaBuilder(runtime.NewKVStoreService(a.GetKey(htypes.StoreKey)))
	pending := collections.NewKeySet(sb, collections.NewPrefix([]byte{0x01, 0x01}), "pending_wallets", sdk.AccAddressKey)
	_, err = sb.Build()
	require.NoError(t, err)

	for _, wallet := range wallets {
		require.NoError(t, pending.Set(ctx, wallet))
	}

	return a, ctx
}

// The wallets v2.3.0 made pending read as frozen wallets with no rewrite, and
// the upgrade replaces v2.3.0's empty params with the defaults.
func TestUpgradeFreezesPendingWallets(t *testing.T) {
	wallets := []sdk.AccAddress{
		sdk.AccAddress(bytes.Repeat([]byte{1}, 20)),
		sdk.AccAddress(bytes.Repeat([]byte{2}, 20)),
	}
	a, ctx := preUpgrade(t, wallets)

	factory := utypes.GetUpgradesList()[upgrade.UpgradeName]
	require.NotNil(t, factory)

	up, err := factory(log.NewNopLogger(), a.App)
	require.NoError(t, err)
	require.Equal(t, &storetypes.StoreUpgrades{Added: []string{}, Deleted: []string{}}, up.StoreLoader())

	plan := upgradetypes.Plan{Name: upgrade.UpgradeName, Height: ctx.BlockHeight()}
	versions, err := up.UpgradeHandler()(ctx, plan, a.MM.GetVersionMap())
	require.NoError(t, err)
	require.Equal(t, a.MM.GetVersionMap(), versions)
	// Hold has no migration: v2.3.0's entries are read in place.
	require.EqualValues(t, 1, versions[htypes.ModuleName], "hold's consensus version")

	hold := a.Keepers.Akash.Hold
	for _, wallet := range wallets {
		frozen, err := hold.IsFrozen(ctx, wallet)
		require.NoError(t, err)
		require.True(t, frozen, wallet.String())
	}

	res, err := hold.NewQuerier().PendingWallets(ctx, &htypes.QueryPendingWalletsRequest{})
	require.NoError(t, err)
	require.Equal(t, []string{wallets[0].String(), wallets[1].String()}, res.Wallets)

	params, err := hold.GetParams(ctx)
	require.NoError(t, err)
	require.Equal(t, htypes.DefaultParams(), params)
}

// v2.3.0's bme params have no act_dest, which would leave accounts unable to
// send ACT anywhere while ACT sends are disabled. The upgrade writes the
// default, escrow and bme, and keeps every other bme param.
func TestUpgradeSetsACTDest(t *testing.T) {
	a, ctx := preUpgrade(t, nil)

	before := bmetypes.DefaultParams()
	before.ActDest = nil
	before.MintSpreadBps = 30
	require.NoError(t, a.Keepers.Akash.Bme.SetParams(ctx, before))

	up, err := utypes.GetUpgradesList()[upgrade.UpgradeName](log.NewNopLogger(), a.App)
	require.NoError(t, err)

	plan := upgradetypes.Plan{Name: upgrade.UpgradeName, Height: ctx.BlockHeight()}
	_, err = up.UpgradeHandler()(ctx, plan, a.MM.GetVersionMap())
	require.NoError(t, err)

	want := before
	want.ActDest = bmetypes.DefaultParams().ActDest

	got, err := a.Keepers.Akash.Bme.GetParams(ctx)
	require.NoError(t, err)
	require.Equal(t, want, got)
}
