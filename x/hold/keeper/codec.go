package keeper

import (
	"encoding/json"

	collcodec "cosmossdk.io/collections/codec"
	sdk "github.com/cosmos/cosmos-sdk/types"

	types "pkg.akt.dev/go/node/hold/v1"
)

// CoinsValue stores sdk.Coins as a proto-encoded types.Balance with only the
// coins set; the map key already names the wallet.
var CoinsValue collcodec.ValueCodec[sdk.Coins] = coinsValue{}

type coinsValue struct{}

func (coinsValue) Encode(value sdk.Coins) ([]byte, error) {
	balance := types.Balance{Coins: value}

	return balance.Marshal()
}

func (coinsValue) Decode(bz []byte) (sdk.Coins, error) {
	var balance types.Balance
	if err := balance.Unmarshal(bz); err != nil {
		return nil, err
	}

	return balance.Coins, nil
}

func (coinsValue) EncodeJSON(value sdk.Coins) ([]byte, error) {
	return json.Marshal(value)
}

func (coinsValue) DecodeJSON(bz []byte) (sdk.Coins, error) {
	var coins sdk.Coins
	if err := json.Unmarshal(bz, &coins); err != nil {
		return nil, err
	}

	return coins, nil
}

func (coinsValue) Stringify(value sdk.Coins) string {
	return value.String()
}

func (coinsValue) ValueType() string {
	return "sdk.Coins"
}
