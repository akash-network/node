package keeper

import (
	"testing"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	types "pkg.akt.dev/go/node/hold/v1"
	"pkg.akt.dev/go/sdkutil"
)

func TestCoinsValueRoundTrip(t *testing.T) {
	v := sdk.NewCoins(sdk.NewInt64Coin(sdkutil.DenomUact, 7), sdk.NewInt64Coin(sdkutil.DenomUakt, 5))

	bz, err := CoinsValue.Encode(v)
	require.NoError(t, err)

	got, err := CoinsValue.Decode(bz)
	require.NoError(t, err)
	require.Equal(t, v, got)

	// Stored values are a Balance with only coins set; changing that breaks
	// every balance already in state.
	var stored types.Balance
	require.NoError(t, stored.Unmarshal(bz))
	require.Empty(t, stored.Address)
	require.Equal(t, v, stored.Coins)

	js, err := CoinsValue.EncodeJSON(v)
	require.NoError(t, err)

	got, err = CoinsValue.DecodeJSON(js)
	require.NoError(t, err)
	require.Equal(t, v, got)

	require.Equal(t, "7uact,5uakt", CoinsValue.Stringify(v))
}
