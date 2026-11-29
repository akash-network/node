package v2_3_0

import (
	"fmt"

	"cosmossdk.io/core/address"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

// ParsePendingWallets decodes the bech32 addresses in wallets, keeping their
// order. A malformed address, or a repeat of an earlier one compared by
// decoded bytes, is an error naming its index in pendingWallets.
func ParsePendingWallets(wallets []string, ac address.Codec) ([]sdk.AccAddress, error) {
	addrs := make([]sdk.AccAddress, 0, len(wallets))
	seen := make(map[string]int, len(wallets))

	for i, wallet := range wallets {
		bz, err := ac.StringToBytes(wallet)
		if err != nil {
			return nil, fmt.Errorf("pendingWallets[%d] %q: %w", i, wallet, err)
		}

		if first, ok := seen[string(bz)]; ok {
			return nil, fmt.Errorf("pendingWallets[%d] %s duplicates pendingWallets[%d]", i, wallet, first)
		}

		seen[string(bz)] = i
		addrs = append(addrs, sdk.AccAddress(bz))
	}

	return addrs, nil
}
