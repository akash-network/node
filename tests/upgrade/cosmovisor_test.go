//go:build e2e.upgrade

package upgrade

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// Cosmovisor may download binaries only for a release upgrade, whose binary
// is not installed beforehand. A local upgrade's binary is, so a stale
// upgrade record fails the node instead of having cosmovisor download the
// release the record names.
func TestCosmovisorDownloadsOnlyReleases(t *testing.T) {
	require.False(t, allowBinaryDownloads("local"), "local upgrade")
	require.True(t, allowBinaryDownloads("v2.4.0"), "release upgrade")
}

// A validator home must not hold an upgrade record, such as the one a
// snapshot of an upgraded network carries: cosmovisor would act on it at
// start.
func TestCosmovisorRefusesPendingUpgrade(t *testing.T) {
	home := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(home, "data"), 0o700))
	require.NoError(t, requireNoPendingUpgrade(home), "no upgrade record")

	record := filepath.Join(home, "data", "upgrade-info.json")
	require.NoError(t, os.WriteFile(record, []byte(`{"name":"v2.3.0","time":"0001-01-01T00:00:00Z","height":6519756}`), 0o600))

	err := requireNoPendingUpgrade(home)
	require.ErrorContains(t, err, `"v2.3.0"`)
	require.ErrorContains(t, err, record)
	require.ErrorContains(t, err, "cosmovisor")

	require.NoError(t, os.WriteFile(record, []byte("{"), 0o600))
	require.ErrorContains(t, requireNoPendingUpgrade(home), record, "unreadable upgrade record")
}
