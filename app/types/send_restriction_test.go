package types //nolint: revive

import (
	"context"
	"testing"

	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	ibctransfertypes "github.com/cosmos/ibc-go/v10/modules/apps/transfer/types"
	channeltypes "github.com/cosmos/ibc-go/v10/modules/core/04-channel/types"
	"github.com/stretchr/testify/require"

	sdkutil "pkg.akt.dev/go/sdkutil"
)

type fakeAccounts map[string]sdk.AccountI

func (f fakeAccounts) GetAccount(_ context.Context, addr sdk.AccAddress) sdk.AccountI {
	return f[addr.String()]
}

func newFakeAccounts(modules ...string) fakeAccounts {
	f := make(fakeAccounts, len(modules))
	for _, name := range modules {
		addr := authtypes.NewModuleAddress(name)
		f[addr.String()] = authtypes.NewModuleAccount(authtypes.NewBaseAccountWithAddress(addr), name)
	}

	return f
}

type fakeChannels []channeltypes.IdentifiedChannel

func (f fakeChannels) GetAllChannels(sdk.Context) []channeltypes.IdentifiedChannel {
	return f
}

func uact(amount int64) sdk.Coins {
	return sdk.NewCoins(sdk.NewInt64Coin(sdkutil.DenomUact, amount))
}

func TestNewUactSendRestrictionRejectsWalletToWallet(t *testing.T) {
	r := NewUactSendRestriction(newFakeAccounts(), fakeChannels{})

	from := sdk.AccAddress("from________________")
	to := sdk.AccAddress("to__________________")

	_, err := r(sdk.Context{}, from, to, uact(1))
	require.ErrorIs(t, err, banktypes.ErrSendDisabled)
}

func TestNewUactSendRestrictionAllowsModuleFlows(t *testing.T) {
	modules := []string{
		"bme",
		"escrow",
		authtypes.FeeCollectorName,
		distrtypes.ModuleName,
		ibctransfertypes.ModuleName,
	}
	r := NewUactSendRestriction(newFakeAccounts(modules...), fakeChannels{})

	bme := authtypes.NewModuleAddress("bme")
	escrow := authtypes.NewModuleAddress("escrow")
	user := sdk.AccAddress("user________________")

	for _, module := range modules {
		addr := authtypes.NewModuleAddress(module)
		to, err := r(sdk.Context{}, addr, user, uact(1))
		require.NoError(t, err)
		require.Equal(t, user, to)
	}

	to, err := r(sdk.Context{}, bme, user, uact(1))
	require.NoError(t, err)
	require.Equal(t, user, to)

	to, err = r(sdk.Context{}, user, escrow, uact(1))
	require.NoError(t, err)
	require.Equal(t, escrow, to)
}

func TestNewUactSendRestrictionAllowsIbcEscrow(t *testing.T) {
	escrow := ibctransfertypes.GetEscrowAddress(ibctransfertypes.PortID, "channel-0")
	r := NewUactSendRestriction(newFakeAccounts(), fakeChannels{{
		PortId:    ibctransfertypes.PortID,
		ChannelId: "channel-0",
	}})

	user := sdk.AccAddress("user________________")

	to, err := r(sdk.Context{}, user, escrow, uact(1))
	require.NoError(t, err)
	require.Equal(t, escrow, to)

	to, err = r(sdk.Context{}, escrow, user, uact(1))
	require.NoError(t, err)
	require.Equal(t, user, to)

	// an address that is not an escrow of an open channel is still rejected
	_, err = r(sdk.Context{}, user, sdk.AccAddress("other_______________"), uact(1))
	require.ErrorIs(t, err, banktypes.ErrSendDisabled)
}

func TestNewUactSendRestrictionBlocksParkingModules(t *testing.T) {
	r := NewUactSendRestriction(newFakeAccounts(), fakeChannels{})

	user := sdk.AccAddress("user________________")

	for _, module := range []string{distrtypes.ModuleName, authtypes.FeeCollectorName, ibctransfertypes.ModuleName} {
		to, err := r(sdk.Context{}, user, authtypes.NewModuleAddress(module), uact(1))
		require.ErrorIs(t, err, banktypes.ErrSendDisabled)
		require.Nil(t, to)
	}
}

func TestNewUactSendRestrictionIgnoresUakt(t *testing.T) {
	r := NewUactSendRestriction(newFakeAccounts(), fakeChannels{})

	from := sdk.AccAddress("from________________")
	to := sdk.AccAddress("to__________________")

	_, err := r(sdk.Context{}, from, to, sdk.NewCoins(sdk.NewInt64Coin(sdkutil.DenomUakt, 1)))
	require.NoError(t, err)

	_, err = r(sdk.Context{}, from, to, sdk.NewCoins(
		sdk.NewInt64Coin(sdkutil.DenomUakt, 1),
		sdk.NewInt64Coin(sdkutil.DenomUact, 1),
	))
	require.ErrorIs(t, err, banktypes.ErrSendDisabled)
}
