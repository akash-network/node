package keeper

import (
	"cosmossdk.io/collections"
)

var (
	BalancesPrefix       = collections.NewPrefix([]byte{0x01, 0x00})
	PendingWalletsPrefix = collections.NewPrefix([]byte{0x01, 0x01})

	ParamsKey = collections.NewPrefix(0x09) // key for hold module params
)
