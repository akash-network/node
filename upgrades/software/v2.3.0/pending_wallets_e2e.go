//go:build e2e.upgrade

package v2_3_0

// The network-upgrade test (tests/upgrade) signs as pending wallets, so it
// lists two of its own keys, test2 and test3 from tests/upgrade/config.json.
// Only builds with the e2e.upgrade tag include this file: the upgrade binary
// make test-bins builds for that test, and the test itself. Release builds
// never list them; TestUpgradeInstallsHold pins the production size and runs
// without the tag.
func init() {
	pendingWallets = append(pendingWallets,
		"akash1lrnw4zp0etztt3yjvfpct3vmz0tztr9lgz4zwf", // test2
		"akash1pmvlt7jkta68ahlvpx67rh6q5pfdl2wqle8v32", // test3
	)
}
