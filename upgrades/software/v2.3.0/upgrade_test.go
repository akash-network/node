package v2_3_0_test

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"cosmossdk.io/log"
	storetypes "cosmossdk.io/store/types"
	upgradetypes "cosmossdk.io/x/upgrade/types"
	addresscodec "github.com/cosmos/cosmos-sdk/codec/address"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/gogoproto/proto"
	"github.com/stretchr/testify/require"

	htypes "pkg.akt.dev/go/node/hold/v1"
	"pkg.akt.dev/go/sdkutil"

	"pkg.akt.dev/node/v2/app"
	"pkg.akt.dev/node/v2/testutil/state"
	upgrade "pkg.akt.dev/node/v2/upgrades/software/v2.3.0"
	utypes "pkg.akt.dev/node/v2/upgrades/types"
	holdkeeper "pkg.akt.dev/node/v2/x/hold/keeper"
)

var akashCodec = addresscodec.NewBech32Codec(sdkutil.Bech32PrefixAccAddr)

func address(t *testing.T, b byte) (sdk.AccAddress, string) {
	t.Helper()

	addr := sdk.AccAddress(bytes.Repeat([]byte{b}, 20))
	str, err := akashCodec.BytesToString(addr)
	require.NoError(t, err)

	return addr, str
}

func TestParsePendingWallets(t *testing.T) {
	a, aStr := address(t, 1)
	b, bStr := address(t, 2)

	wallets, err := upgrade.ParsePendingWallets([]string{aStr, bStr}, akashCodec)
	require.NoError(t, err)
	require.Equal(t, []sdk.AccAddress{a, b}, wallets)

	// An upper-case address is valid on its own, so the case-variant row
	// below fails as a duplicate of the same bytes, not as malformed input.
	wallets, err = upgrade.ParsePendingWallets([]string{strings.ToUpper(aStr)}, akashCodec)
	require.NoError(t, err)
	require.Equal(t, []sdk.AccAddress{a}, wallets)

	cosmosStr, err := addresscodec.NewBech32Codec(sdk.Bech32MainPrefix).BytesToString(a)
	require.NoError(t, err)

	invalid := []struct {
		name    string
		wallets []string
		want    string
	}{
		{name: "malformed", wallets: []string{aStr, "akash1bad"}, want: "pendingWallets[1]"},
		{name: "empty", wallets: []string{""}, want: "pendingWallets[0]"},
		{name: "padded", wallets: []string{" " + aStr}, want: "pendingWallets[0]"},
		{name: "duplicate", wallets: []string{bStr, aStr, aStr}, want: "pendingWallets[2] " + aStr + " duplicates pendingWallets[1]"},
		{name: "case variant", wallets: []string{aStr, strings.ToUpper(aStr)}, want: "duplicates pendingWallets[0]"},
		{name: "wrong prefix", wallets: []string{cosmosStr}, want: "pendingWallets[0]"},
	}

	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			_, err := upgrade.ParsePendingWallets(tc.wallets, akashCodec)
			require.ErrorContains(t, err, tc.want)
		})
	}
}

// preHold returns an app context that looks like the chain just before the
// upgrade: an empty hold store and no account at the hold address.
func preHold(t *testing.T) (*app.AkashApp, sdk.Context) {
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

	for _, key := range holdKeys(t, a, ctx) {
		ctx.KVStore(a.GetKey(htypes.StoreKey)).Delete(key)
	}

	ak := a.Keepers.Cosmos.Acct
	if acc := ak.GetAccount(ctx, holdkeeper.Address()); acc != nil {
		ak.RemoveAccount(ctx, acc)
	}

	require.Empty(t, holdKeys(t, a, ctx))
	require.Nil(t, ak.GetAccount(ctx, holdkeeper.Address()))

	return a, ctx
}

func holdKeys(t *testing.T, a *app.AkashApp, ctx sdk.Context) [][]byte {
	t.Helper()

	it := storetypes.KVStorePrefixIterator(ctx.KVStore(a.GetKey(htypes.StoreKey)), nil)
	defer func() { require.NoError(t, it.Close()) }()

	var keys [][]byte
	for ; it.Valid(); it.Next() {
		keys = append(keys, bytes.Clone(it.Key()))
	}

	return keys
}

func versionsWithoutHold(a *app.AkashApp) map[string]uint64 {
	from := a.MM.GetVersionMap()
	delete(from, htypes.ModuleName)

	return from
}

func holdEvents(t *testing.T, ctx sdk.Context) []proto.Message {
	t.Helper()

	pkg := reflect.TypeOf(htypes.Params{}).PkgPath()
	var out []proto.Message
	for _, event := range ctx.EventManager().ABCIEvents() {
		if proto.MessageType(event.Type) == nil {
			continue
		}

		msg, err := sdk.ParseTypedEvent(event)
		require.NoError(t, err)

		if reflect.TypeOf(msg).Elem().PkgPath() == pkg {
			out = append(out, msg)
		}
	}

	return out
}

// The registered upgrade installs hold and loads every wallet in
// pendingWallets. It fails on a malformed or repeated entry, and when the list
// is not the reviewed size.
func TestUpgradeInstallsHold(t *testing.T) {
	a, ctx := preHold(t)

	factory := utypes.GetUpgradesList()[upgrade.UpgradeName]
	require.NotNil(t, factory)

	up, err := factory(log.NewNopLogger(), a.App)
	require.NoError(t, err)
	require.Equal(t, &storetypes.StoreUpgrades{Added: []string{htypes.StoreKey}, Deleted: []string{}}, up.StoreLoader())

	plan := upgradetypes.Plan{Name: upgrade.UpgradeName, Height: ctx.BlockHeight()}
	versions, err := up.UpgradeHandler()(ctx, plan, versionsWithoutHold(a))
	require.NoError(t, err)
	require.Equal(t, a.MM.GetVersionMap(), versions)

	acc, ok := a.Keepers.Cosmos.Acct.GetAccount(ctx, holdkeeper.Address()).(sdk.ModuleAccountI)
	require.True(t, ok)
	require.Equal(t, htypes.ModuleName, acc.GetName())

	var added []string
	for _, event := range holdEvents(t, ctx) {
		if e, ok := event.(*htypes.EventPendingWalletAdded); ok {
			added = append(added, e.Wallet)
		}
	}

	// The reviewed size of pendingWallets, so a wallet the upgrade drops is
	// caught. Update it together with the list.
	const listed = 5773
	require.Len(t, added, listed, "upgrades/software/v2.3.0/pending_wallets.go must list the %d compromised wallets", listed)

	// The hold store holds exactly the wallets the upgrade announced.
	genesis, err := a.Keepers.Akash.Hold.ExportGenesis(ctx)
	require.NoError(t, err)

	stored := slices.Clone(genesis.PendingWallets)
	slices.Sort(stored)
	slices.Sort(added)
	require.Equal(t, added, stored)
}

func TestUpgradeRejectsPresentHold(t *testing.T) {
	a, ctx := preHold(t)

	up, err := upgrade.NewUpgrade(log.NewNopLogger(), a.App)
	require.NoError(t, err)

	_, err = up.UpgradeHandler()(ctx, upgradetypes.Plan{Name: upgrade.UpgradeName}, a.MM.GetVersionMap())
	require.ErrorContains(t, err, "already present")
}
