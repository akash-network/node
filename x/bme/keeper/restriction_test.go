package keeper

import (
	"bytes"
	"context"
	"strings"
	"testing"

	storetypes "cosmossdk.io/store/types"
	"github.com/cosmos/cosmos-sdk/codec"
	addresscodec "github.com/cosmos/cosmos-sdk/codec/address"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/testutil"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
	"github.com/stretchr/testify/require"

	types "pkg.akt.dev/go/node/bme/v1"
	emodule "pkg.akt.dev/go/node/escrow/module"
	"pkg.akt.dev/go/sdkutil"

	bmeimports "pkg.akt.dev/node/v2/x/bme/imports"
)

// fakeAccounts returns the accounts set stores and counts its lookups. Each
// lookup charges ctx's gas meter, as the auth keeper's store read does, so
// tests see which meter pays.
type fakeAccounts struct {
	bmeimports.AccountKeeper
	accounts map[string]sdk.AccountI
	lookups  int
}

func (a *fakeAccounts) set(acc sdk.AccountI) {
	a.accounts[acc.GetAddress().String()] = acc
}

func (a *fakeAccounts) GetAccount(ctx context.Context, addr sdk.AccAddress) sdk.AccountI {
	a.lookups++
	sdk.UnwrapSDKContext(ctx).GasMeter().ConsumeGas(storetypes.KVGasConfig().ReadCostFlat, storetypes.GasReadCostFlatDesc)

	return a.accounts[addr.String()]
}

// fakeBank reports the denoms whose sends are disabled and counts its
// lookups. Each lookup charges ctx's gas meter, as the bank keeper's store
// read does.
type fakeBank struct {
	bmeimports.BankKeeper
	disabled map[string]bool
	lookups  int
}

func (b *fakeBank) IsSendEnabledDenom(ctx context.Context, denom string) bool {
	b.lookups++
	sdk.UnwrapSDKContext(ctx).GasMeter().ConsumeGas(storetypes.KVGasConfig().ReadCostFlat, storetypes.GasReadCostFlatDesc)

	return !b.disabled[denom]
}

type restrictionEnv struct {
	ctx      sdk.Context
	k        Keeper
	bank     *fakeBank
	accounts *fakeAccounts
}

// newRestrictionEnv returns a keeper whose bank has ACT sends disabled, as on
// mainnet. Its auth keeper knows the accounts 1 and 2, and the escrow, bme,
// distribution and fee collector module accounts.
func newRestrictionEnv(t *testing.T) *restrictionEnv {
	t.Helper()

	key := storetypes.NewKVStoreKey(types.StoreKey)
	tkey := storetypes.NewTransientStoreKey(types.TStoreKey)
	accounts := &fakeAccounts{accounts: map[string]sdk.AccountI{}}
	env := &restrictionEnv{
		ctx:      testutil.DefaultContext(key, tkey),
		bank:     &fakeBank{disabled: map[string]bool{sdkutil.DenomUact: true}},
		accounts: accounts,
	}

	for _, name := range []string{emodule.ModuleName, types.ModuleName, distrtypes.ModuleName, authtypes.FeeCollectorName} {
		accounts.set(authtypes.NewEmptyModuleAccount(name))
	}

	accounts.set(authtypes.NewBaseAccountWithAddress(testAddr(1)))
	accounts.set(authtypes.NewBaseAccountWithAddress(testAddr(2)))

	cdc := codec.NewProtoCodec(codectypes.NewInterfaceRegistry())
	ac := addresscodec.NewBech32Codec(sdkutil.Bech32PrefixAccAddr)
	authority := authtypes.NewModuleAddress(govtypes.ModuleName).String()
	env.k = NewKeeper(cdc, key, tkey, ac, authority, accounts, env.bank, nil)
	require.NoError(t, env.k.SetParams(env.ctx, types.DefaultParams()))

	return env
}

// bech32 encodes addr with akash's account prefix, as act_dest lists it.
func bech32(addr sdk.AccAddress) string {
	return sdk.MustBech32ifyAddressBytes(sdkutil.Bech32PrefixAccAddr, addr)
}

func testAddr(b byte) sdk.AccAddress {
	return sdk.AccAddress(bytes.Repeat([]byte{b}, 20))
}

// actAmount and aktAmount return a few coins of each denom. The restriction
// looks only at which denoms a send carries.
func actAmount() sdk.Coins {
	return sdk.NewCoins(sdk.NewInt64Coin(sdkutil.DenomUact, 5))
}

func aktAmount() sdk.Coins {
	return sdk.NewCoins(sdk.NewInt64Coin(sdkutil.DenomUakt, 5))
}

// TestSendRestriction sends coins from accounts and module accounts while ACT
// sends are disabled, unless a case enables them. Address 3 has no account.
// act_dest holds its default, escrow and bme, unless a case sets dest.
func TestSendRestriction(t *testing.T) {
	user, other, stranger, listed := testAddr(1), testAddr(2), testAddr(3), testAddr(9)
	escrow := authtypes.NewModuleAddress(emodule.ModuleName)
	bme := authtypes.NewModuleAddress(types.ModuleName)
	distr := authtypes.NewModuleAddress(distrtypes.ModuleName)
	fees := authtypes.NewModuleAddress(authtypes.FeeCollectorName)

	tests := []struct {
		name        string
		from        sdk.AccAddress
		to          sdk.AccAddress
		amt         sdk.Coins
		dest        []string
		sendEnabled bool
		wantErr     bool
	}{
		{name: "listed account", from: user, to: listed, amt: actAmount(), dest: append(types.DefaultParams().ActDest, bech32(listed))},
		{name: "uppercase entry", from: user, to: listed, amt: actAmount(), dest: []string{strings.ToUpper(bech32(listed))}},
		{name: "escrow not listed", from: user, to: escrow, amt: actAmount(), dest: []string{bech32(bme)}, wantErr: true},
		{name: "empty list", from: user, to: escrow, amt: actAmount(), dest: []string{}, wantErr: true},
		{name: "module payout with empty list", from: distr, to: user, amt: actAmount(), dest: []string{}},
		{name: "undecodable entry skipped", from: user, to: escrow, amt: actAmount(), dest: []string{"garbage", bech32(escrow)}},
		{name: "ACT beside AKT into escrow", from: user, to: escrow, amt: actAmount().Add(aktAmount()...)},
		{name: "AKT from an account", from: user, to: distr, amt: aktAmount()},
		{name: "zero amount", from: user, to: distr, amt: sdk.NewCoins()},
		{name: "deposit into escrow", from: user, to: escrow, amt: actAmount()},
		{name: "burn in bme", from: user, to: bme, amt: actAmount()},
		{name: "escrow payout", from: escrow, to: user, amt: actAmount()},
		{name: "bme payout", from: bme, to: user, amt: actAmount()},
		{name: "distribution payout", from: distr, to: user, amt: actAmount()},
		{name: "fee sweep", from: fees, to: distr, amt: actAmount()},
		{name: "account to account", from: user, to: other, amt: actAmount(), wantErr: true},
		{name: "account to distribution", from: user, to: distr, amt: actAmount(), wantErr: true},
		{name: "fee", from: user, to: fees, amt: actAmount(), wantErr: true},
		{name: "ACT beside AKT", from: user, to: distr, amt: actAmount().Add(aktAmount()...), wantErr: true},
		{name: "sender without an account", from: stranger, to: distr, amt: actAmount(), wantErr: true},
		{name: "ACT sends enabled", from: user, to: distr, amt: actAmount(), sendEnabled: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := newRestrictionEnv(t)
			env.bank.disabled[sdkutil.DenomUact] = !tc.sendEnabled

			if tc.dest != nil {
				params := types.DefaultParams()
				params.ActDest = tc.dest
				require.NoError(t, env.k.SetParams(env.ctx, params))
			}

			to, err := env.k.SendRestriction(env.ctx, tc.from, tc.to, tc.amt)
			if tc.wantErr {
				require.ErrorIs(t, err, banktypes.ErrSendDisabled)
				require.ErrorContains(t, err, sdkutil.DenomUact)

				return
			}

			require.NoError(t, err)
			require.Equal(t, tc.to, to)
		})
	}
}

// A send without ACT returns before any lookup, so ordinary transfers cost
// nothing extra.
func TestSendRestrictionSkipsSendsWithoutACT(t *testing.T) {
	env := newRestrictionEnv(t)

	for _, amt := range []sdk.Coins{aktAmount(), sdk.NewCoins()} {
		to, err := env.k.SendRestriction(env.ctx, testAddr(1), testAddr(2), amt)
		require.NoError(t, err)
		require.Equal(t, testAddr(2), to)
	}

	require.Zero(t, env.accounts.lookups)
	require.Zero(t, env.bank.lookups)
}

// The restriction runs on every bank send, so its lookups charge no gas,
// whether the send goes through or is rejected.
func TestSendRestrictionNoGas(t *testing.T) {
	env := newRestrictionEnv(t)
	ctx := env.ctx.WithGasMeter(storetypes.NewGasMeter(1_000_000))
	escrow := authtypes.NewModuleAddress(emodule.ModuleName)
	distr := authtypes.NewModuleAddress(distrtypes.ModuleName)

	_, err := env.k.SendRestriction(ctx, escrow, testAddr(1), actAmount())
	require.NoError(t, err)
	require.Zero(t, ctx.GasMeter().GasConsumed())

	_, err = env.k.SendRestriction(ctx, testAddr(1), distr, actAmount())
	require.ErrorIs(t, err, banktypes.ErrSendDisabled)
	require.Zero(t, ctx.GasMeter().GasConsumed())
}
