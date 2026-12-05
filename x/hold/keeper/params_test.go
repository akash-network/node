package keeper

import (
	"testing"

	"github.com/stretchr/testify/require"

	types "pkg.akt.dev/go/node/hold/v1"
)

func requireParams(t *testing.T, env *testEnv, want types.Params) {
	t.Helper()

	params, err := env.k.GetParams(env.ctx)
	require.NoError(t, err)
	require.Equal(t, want, params)
}

func TestSetParams(t *testing.T) {
	env := newTestEnv(t)

	require.NoError(t, env.k.SetParams(env.ctx, types.DefaultParams()))
	requireParams(t, env, types.DefaultParams())

	// A mistyped proposal fails instead of silently allowing nothing. Every
	// entry is checked before anything is stored.
	for _, msgs := range [][]string{
		{"/akash.hold.v1.MsgNope"},
		{"/cosmos.bank.v1beta1.MsgSend", "/akash.hold.v1.MsgNope"},
	} {
		err := env.k.SetParams(env.ctx, types.Params{AllowedMsgs: msgs})
		require.ErrorIs(t, err, types.ErrInvalidParam, msgs)
		require.ErrorContains(t, err, "/akash.hold.v1.MsgNope is not a registered message")
		requireParams(t, env, types.DefaultParams())
	}

	// A type the registry knows that is not a message allows nothing either.
	pubKey := "/cosmos.crypto.secp256k1.PubKey"
	_, err := env.cdc.InterfaceRegistry().Resolve(pubKey)
	require.NoError(t, err, "the registry knows %s", pubKey)
	err = env.k.SetParams(env.ctx, types.Params{AllowedMsgs: []string{pubKey}})
	require.ErrorIs(t, err, types.ErrInvalidParam)
	require.ErrorContains(t, err, pubKey+" is not a registered message")
	requireParams(t, env, types.DefaultParams())

	err = env.k.SetParams(env.ctx, types.Params{AllowedMsgs: []string{"/cosmos.distribution.v1beta1.MsgSetWithdrawAddress"}})
	require.ErrorIs(t, err, types.ErrInvalidParam)
	requireParams(t, env, types.DefaultParams())

	send := types.Params{AllowedMsgs: []string{"/cosmos.bank.v1beta1.MsgSend"}}
	require.NoError(t, env.k.SetParams(env.ctx, send))
	requireParams(t, env, send)
}
