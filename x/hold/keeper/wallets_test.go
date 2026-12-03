package keeper

import (
	"testing"

	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
	"github.com/cosmos/gogoproto/proto"
	"github.com/stretchr/testify/require"

	types "pkg.akt.dev/go/node/hold/v1"
	"pkg.akt.dev/go/sdkutil"
)

func TestFreezeWallet(t *testing.T) {
	env := newTestEnv(t)
	key := secp256k1.GenPrivKeyFromSecret([]byte("hold frozen wallet"))
	a, x := sdk.AccAddress(key.PubKey().Address()), testAddr(9)
	env.accounts.set(authtypes.NewBaseAccount(a, key.PubKey(), 0, 0))
	env.distr.withdraw[a.String()] = x

	require.NoError(t, env.k.FreezeWallet(env.ctx, a))

	requireFrozen(t, env, a, true)
	require.NotContains(t, env.distr.withdraw, a.String())
	require.Equal(t, []proto.Message{
		&types.EventPendingWalletAdded{Wallet: a.String()},
		&types.EventWithdrawAddressReset{Wallet: a.String(), Previous: x.String()},
	}, typedEvents(t, env.ctx))

	ctx := env.ctx.WithEventManager(sdk.NewEventManager())
	require.ErrorIs(t, env.k.FreezeWallet(ctx, a), types.ErrFrozenWallet)
	require.Empty(t, typedEvents(t, ctx))

	require.ErrorIs(t, env.k.FreezeWallet(ctx, nil), sdkerrors.ErrUnknownAddress)

	// Only an account that can sign is frozen. A passed proposal naming gov
	// must fail, or every later deposit to gov would be a rejected transfer.
	// A module account is rejected even if it holds a public key.
	missing, noKey := testAddr(2), testAddr(3)
	gov := authtypes.NewEmptyModuleAccount(govtypes.ModuleName)
	keyed := authtypes.NewModuleAccount(authtypes.NewBaseAccount(testAddr(4), secp256k1.GenPrivKey().PubKey(), 0, 0), "keyed")
	env.accounts.set(authtypes.NewBaseAccountWithAddress(noKey))
	env.accounts.set(gov)
	env.accounts.set(keyed)

	for _, wallet := range []sdk.AccAddress{missing, noKey, gov.GetAddress(), keyed.GetAddress()} {
		require.ErrorIs(t, env.k.FreezeWallet(ctx, wallet), sdkerrors.ErrInvalidRequest, wallet.String())
		requireFrozen(t, env, wallet, false)
	}

	require.Empty(t, typedEvents(t, ctx))
}

func TestFreezeWallets(t *testing.T) {
	env := newTestEnv(t)
	a, b, c, x := testAddr(1), testAddr(2), testAddr(3), testAddr(9)
	env.distr.withdraw[a.String()] = x

	require.NoError(t, env.k.FreezeWallets(env.ctx, []sdk.AccAddress{a, b}))

	requireFrozen(t, env, a, true)
	requireFrozen(t, env, b, true)
	requireFrozen(t, env, c, false)

	require.NotContains(t, env.distr.withdraw, a.String())
	require.Equal(t, []proto.Message{
		&types.EventPendingWalletAdded{Wallet: a.String()},
		&types.EventWithdrawAddressReset{Wallet: a.String(), Previous: x.String()},
		&types.EventPendingWalletAdded{Wallet: b.String()},
	}, typedEvents(t, env.ctx))

	// A later upgrade may list a wallet again; that is a no-op.
	ctx := env.ctx.WithEventManager(sdk.NewEventManager())
	require.NoError(t, env.k.FreezeWallets(ctx, []sdk.AccAddress{a}))
	require.Empty(t, typedEvents(t, ctx))

	// Listed wallets may never have signed, so one with no account at all is
	// frozen too.
	d := testAddr(4)
	require.NoError(t, env.k.FreezeWallets(ctx, []sdk.AccAddress{d}))
	requireFrozen(t, env, d, true)

	require.ErrorIs(t, env.k.FreezeWallets(ctx, []sdk.AccAddress{nil}), sdkerrors.ErrUnknownAddress)
}

func TestRecordHeldAccumulates(t *testing.T) {
	env := newTestEnv(t)
	a, c := testAddr(1), testAddr(3)
	uact := sdk.NewCoins(sdk.NewInt64Coin(sdkutil.DenomUact, 2))

	require.NoError(t, env.k.recordHeld(env.ctx, a, uakt(5), types.SourceUnbonding))
	require.NoError(t, env.k.recordHeld(env.ctx, a, uakt(5), types.SourceUnbonding))
	require.NoError(t, env.k.recordHeld(env.ctx, a, uact, types.SourceDistribution))

	held, err := env.k.GetBalance(env.ctx, a)
	require.NoError(t, err)
	require.Equal(t, sdk.NewCoins(sdk.NewInt64Coin(sdkutil.DenomUact, 2), sdk.NewInt64Coin(sdkutil.DenomUakt, 10)), held)

	none, err := env.k.GetBalance(env.ctx, c)
	require.NoError(t, err)
	require.True(t, none.IsZero())

	require.Equal(t, []proto.Message{
		&types.EventFundsHeld{Wallet: a.String(), Amount: uakt(5), Source: types.SourceUnbonding},
		&types.EventFundsHeld{Wallet: a.String(), Amount: uakt(5), Source: types.SourceUnbonding},
		&types.EventFundsHeld{Wallet: a.String(), Amount: uact, Source: types.SourceDistribution},
	}, typedEvents(t, env.ctx))
}
