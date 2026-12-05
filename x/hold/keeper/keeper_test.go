package keeper

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	storetypes "cosmossdk.io/store/types"
	"github.com/cosmos/cosmos-sdk/codec"
	"github.com/cosmos/cosmos-sdk/std"
	"github.com/cosmos/cosmos-sdk/testutil"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	"github.com/cosmos/cosmos-sdk/x/authz"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
	govv1 "github.com/cosmos/cosmos-sdk/x/gov/types/v1"
	"github.com/cosmos/gogoproto/proto"
	"github.com/stretchr/testify/require"

	dvbeta "pkg.akt.dev/go/node/deployment/v1beta4"
	types "pkg.akt.dev/go/node/hold/v1"
	mvbeta "pkg.akt.dev/go/node/market/v1beta5"
	"pkg.akt.dev/go/sdkutil"
)

// fakeAccounts stands in for the auth keeper's module account lookup, and
// returns the accounts set stores, keyed by bech32.
type fakeAccounts struct {
	missing  bool
	created  map[string]bool
	accounts map[string]sdk.AccountI
}

func (a *fakeAccounts) GetModuleAccount(_ context.Context, name string) sdk.ModuleAccountI {
	if a.missing {
		return nil
	}

	a.created[name] = true

	return authtypes.NewEmptyModuleAccount(name)
}

func (a *fakeAccounts) set(acc sdk.AccountI) {
	a.accounts[acc.GetAddress().String()] = acc
}

// GetAccount charges ctx's gas meter for the read, as the auth keeper's store
// read does, so tests see which meter pays for a lookup.
func (a *fakeAccounts) GetAccount(ctx context.Context, addr sdk.AccAddress) sdk.AccountI {
	sdk.UnwrapSDKContext(ctx).GasMeter().ConsumeGas(storetypes.KVGasConfig().ReadCostFlat, storetypes.GasReadCostFlatDesc)

	return a.accounts[addr.String()]
}

// fakeBank keeps balances in its own store, so a discarded cache context rolls
// them back the way it rolls back the bank keeper. err and panicWith apply to
// SendCoinsFromAccountToModule, after the coins have moved.
type fakeBank struct {
	key       *storetypes.KVStoreKey
	err       error
	panicWith any
}

func (b *fakeBank) setBalance(ctx context.Context, addr sdk.AccAddress, coins sdk.Coins) {
	bz, err := json.Marshal(coins)
	if err != nil {
		panic(err)
	}

	sdk.UnwrapSDKContext(ctx).KVStore(b.key).Set(addr, bz)
}

func (b *fakeBank) balance(ctx context.Context, addr sdk.AccAddress) sdk.Coins {
	bz := sdk.UnwrapSDKContext(ctx).KVStore(b.key).Get(addr)
	if bz == nil {
		return sdk.NewCoins()
	}

	var coins sdk.Coins
	if err := json.Unmarshal(bz, &coins); err != nil {
		panic(err)
	}

	return coins
}

func (b *fakeBank) GetAllBalances(ctx context.Context, addr sdk.AccAddress) sdk.Coins {
	return b.balance(ctx, addr)
}

func (b *fakeBank) SendCoinsFromAccountToModule(ctx context.Context, from sdk.AccAddress, module string, amt sdk.Coins) error {
	have := b.balance(ctx, from)
	rest, negative := have.SafeSub(amt...)
	if negative {
		return fmt.Errorf("insufficient funds: %s < %s", have, amt)
	}

	to := authtypes.NewModuleAddress(module)
	b.setBalance(ctx, from, rest)
	b.setBalance(ctx, to, b.balance(ctx, to).Add(amt...))

	if b.panicWith != nil {
		panic(b.panicWith)
	}

	return b.err
}

// fakeDistr keeps custom withdraw addresses keyed by delegator bech32. A
// delegator without one withdraws to itself, as in the distribution keeper.
type fakeDistr struct {
	withdraw map[string]sdk.AccAddress
}

func (d *fakeDistr) GetDelegatorWithdrawAddr(_ context.Context, del sdk.AccAddress) (sdk.AccAddress, error) {
	if addr, ok := d.withdraw[del.String()]; ok {
		return addr, nil
	}

	return del, nil
}

func (d *fakeDistr) DeleteDelegatorWithdrawAddr(_ context.Context, del, _ sdk.AccAddress) error {
	delete(d.withdraw, del.String())

	return nil
}

type testEnv struct {
	ctx      sdk.Context
	cdc      codec.Codec
	k        *keeper
	bank     *fakeBank
	distr    *fakeDistr
	accounts *fakeAccounts
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()

	key := storetypes.NewKVStoreKey(types.StoreKey)
	tkey := storetypes.NewTransientStoreKey(types.TStoreKey)
	bankKey := storetypes.NewKVStoreKey("bank")

	env := &testEnv{
		ctx: testutil.DefaultContextWithKeys(
			map[string]*storetypes.KVStoreKey{types.StoreKey: key, "bank": bankKey},
			map[string]*storetypes.TransientStoreKey{types.TStoreKey: tkey},
			nil,
		),
		bank:     &fakeBank{key: bankKey},
		distr:    &fakeDistr{withdraw: map[string]sdk.AccAddress{}},
		accounts: &fakeAccounts{created: map[string]bool{}, accounts: map[string]sdk.AccountI{}},
	}

	// Built as the app builds its codec, with akash's custom signers. The
	// registry holds the messages the default params allow and those the
	// tests name.
	env.cdc = sdkutil.NewCodecOptions().NewCodec()
	ir := env.cdc.InterfaceRegistry()
	std.RegisterInterfaces(ir)
	types.RegisterInterfaces(ir)
	banktypes.RegisterInterfaces(ir)
	distrtypes.RegisterInterfaces(ir)
	authz.RegisterInterfaces(ir)
	govv1.RegisterInterfaces(ir)
	dvbeta.RegisterInterfaces(ir)
	mvbeta.RegisterInterfaces(ir)

	authority := authtypes.NewModuleAddress(govtypes.ModuleName).String()
	env.k = NewKeeper(env.cdc, key, tkey, env.accounts, env.bank, env.distr, authority).(*keeper)

	return env
}

func testAddr(b byte) sdk.AccAddress {
	return sdk.AccAddress(bytes.Repeat([]byte{b}, 20))
}

func uakt(n int64) sdk.Coins {
	return sdk.NewCoins(sdk.NewInt64Coin(sdkutil.DenomUakt, n))
}

// typedEvents decodes the hold events emitted on ctx, in order.
func typedEvents(t *testing.T, ctx sdk.Context) []proto.Message {
	t.Helper()

	pkg := reflect.TypeOf(types.Params{}).PkgPath()
	var out []proto.Message
	for _, event := range ctx.EventManager().ABCIEvents() {
		if proto.MessageType(event.Type) == nil {
			continue
		}

		msg, err := sdk.ParseTypedEvent(event)
		require.NoError(t, err)

		if reflect.TypeOf(msg).Elem().PkgPath() == pkg {
			out = append(out, msg)
		}
	}

	return out
}
