package handler_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
	"github.com/stretchr/testify/require"

	types "pkg.akt.dev/go/node/hold/v1"

	"pkg.akt.dev/node/v2/app"
	"pkg.akt.dev/node/v2/testutil/state"
	"pkg.akt.dev/node/v2/x/hold/handler"
)

func newApp(t *testing.T) (*app.AkashApp, sdk.Context) {
	t.Helper()

	root, err := filepath.Abs(filepath.Join("..", "..", "..", ".cache", "hold-test-homes"))
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(root, 0o700))
	t.Setenv("TMPDIR", root)

	ssuite := state.SetupTestSuite(t)
	t.Cleanup(func() { require.NoError(t, ssuite.App().Close()) })

	return ssuite.App(), ssuite.Context()
}

// signer stores an account holding the public key of a new secp256k1 key, as
// the ante handler leaves a wallet that has signed, and returns its address.
func signer(t *testing.T, a *app.AkashApp, ctx sdk.Context, secret string) sdk.AccAddress {
	t.Helper()

	key := secp256k1.GenPrivKeyFromSecret([]byte(secret))
	addr := sdk.AccAddress(key.PubKey().Address())

	acc := a.Keepers.Cosmos.Acct.NewAccountWithAddress(ctx, addr)
	require.NoError(t, acc.SetPubKey(key.PubKey()))
	a.Keepers.Cosmos.Acct.SetAccount(ctx, acc)

	return addr
}

func TestFreezeAddress(t *testing.T) {
	a, ctx := newApp(t)
	hold := a.Keepers.Akash.Hold
	server := handler.NewMsgServerImpl(hold)

	frozen := func(wallet sdk.AccAddress) bool {
		t.Helper()

		frozen, err := hold.IsFrozen(ctx, wallet)
		require.NoError(t, err)

		return frozen
	}

	w := signer(t, a, ctx, "hold freeze wallet")

	res, err := server.FreezeAddress(ctx, &types.MsgFreeze{Address: w.String()})
	require.NoError(t, err)
	require.NotNil(t, res)
	require.True(t, frozen(w))

	// The wallet is the decoded address, so either bech32 spelling names it.
	for _, address := range []string{w.String(), strings.ToUpper(w.String())} {
		_, err = server.FreezeAddress(ctx, &types.MsgFreeze{Address: address})
		require.ErrorIs(t, err, types.ErrFrozenWallet, address)
	}

	_, err = server.FreezeAddress(ctx, &types.MsgFreeze{Address: "akash1bad"})
	require.ErrorIs(t, err, sdkerrors.ErrInvalidAddress)

	// A passed proposal naming gov fails instead of freezing it.
	gov := authtypes.NewModuleAddress(govtypes.ModuleName)
	_, ok := a.Keepers.Cosmos.Acct.GetAccount(ctx, gov).(sdk.ModuleAccountI)
	require.True(t, ok, "gov holds a module account")

	_, err = server.FreezeAddress(ctx, &types.MsgFreeze{Address: gov.String()})
	require.ErrorIs(t, err, sdkerrors.ErrInvalidRequest)
	require.False(t, frozen(gov))
}

func TestUpdateParams(t *testing.T) {
	a, ctx := newApp(t)
	hold := a.Keepers.Akash.Hold
	server := handler.NewMsgServerImpl(hold)

	params := func() types.Params {
		t.Helper()

		params, err := hold.GetParams(ctx)
		require.NoError(t, err)

		return params
	}

	before := params()
	gov := authtypes.NewModuleAddress(govtypes.ModuleName).String()
	send := types.Params{AllowedMsgs: []string{"/cosmos.bank.v1beta1.MsgSend"}}

	// A mistyped proposal fails instead of silently allowing nothing.
	_, err := server.UpdateParams(ctx, &types.MsgUpdateParams{
		Authority: gov,
		Params:    types.Params{AllowedMsgs: []string{"/akash.hold.v1.MsgNope"}},
	})
	require.ErrorIs(t, err, types.ErrInvalidParam)
	require.Equal(t, before, params())

	wallet := signer(t, a, ctx, "hold params wallet")
	_, err = server.UpdateParams(ctx, &types.MsgUpdateParams{Authority: wallet.String(), Params: send})
	require.ErrorIs(t, err, govtypes.ErrInvalidSigner)
	require.Equal(t, before, params())

	_, err = server.UpdateParams(ctx, &types.MsgUpdateParams{Authority: gov, Params: send})
	require.NoError(t, err)
	require.Equal(t, send, params())
}
