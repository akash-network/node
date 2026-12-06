package hold_test

import (
	"testing"

	sdk "github.com/cosmos/cosmos-sdk/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	"github.com/stretchr/testify/require"

	"pkg.akt.dev/go/sdkutil"
)

func TestUactSendRestrictionWired(t *testing.T) {
	h, a, b, _ := newStakingSuite(t)
	val := h.validator(t).GetOperator()

	h.fund(t, a.addr, sdk.NewCoins(sdk.NewInt64Coin(sdkutil.DenomUact, 1_000_000)))

	res := h.deliver(t, a.key, banktypes.NewMsgSend(a.addr, b.addr, sdk.NewCoins(sdk.NewInt64Coin(sdkutil.DenomUact, 1))))
	require.Equal(t, banktypes.ErrSendDisabled.ABCICode(), res.Code, res.Log)

	res = h.deliver(t, a.key, distrtypes.NewMsgDepositValidatorRewardsPool(a.addr.String(), val, sdk.NewCoins(sdk.NewInt64Coin(sdkutil.DenomUact, 1_000_000))))
	require.Equal(t, banktypes.ErrSendDisabled.ABCICode(), res.Code, res.Log)

	// module -> wallet still works
	require.NoError(t, h.a.Keepers.Cosmos.Bank.MintCoins(h.ctx(), "mint", sdk.NewCoins(sdk.NewInt64Coin(sdkutil.DenomUact, 5))))
	require.NoError(t, h.a.Keepers.Cosmos.Bank.SendCoinsFromModuleToAccount(h.ctx(), "mint", b.addr, sdk.NewCoins(sdk.NewInt64Coin(sdkutil.DenomUact, 5))))
}
