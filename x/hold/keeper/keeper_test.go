package keeper

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	sdkmath "cosmossdk.io/math"
	storetypes "cosmossdk.io/store/types"
	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/testutil"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
	"github.com/cosmos/gogoproto/proto"
	"github.com/stretchr/testify/require"

	types "pkg.akt.dev/go/node/hold/v1"
	"pkg.akt.dev/go/sdkutil"
)

// fakeAccounts stands in for the auth keeper's module account lookup.
type fakeAccounts struct {
	missing bool
	created map[string]bool
}

func (a *fakeAccounts) GetModuleAccount(_ context.Context, name string) sdk.ModuleAccountI {
	if a.missing {
		return nil
	}

	a.created[name] = true

	return authtypes.NewEmptyModuleAccount(name)
}

// fakeBank keeps balances in its own store, so a discarded cache context rolls
// them back the way it rolls back the bank keeper. err and panicWith apply
// after the coins have moved.
// fakeBank keeps balances in its own store. err and panicWith apply to
// SendCoinsFromAccountToModule; readPanic makes the balance reads panic, and
// coinsRead counts the coins they return.
type fakeBank struct {
	key       *storetypes.KVStoreKey
	err       error
	panicWith any
	readPanic any
	coinsRead int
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
	if b.readPanic != nil {
		panic(b.readPanic)
	}

	coins := b.balance(ctx, addr)
	b.coinsRead += len(coins)

	return coins
}

// IterateAccountBalances yields addr's coins in denom order until cb returns
// true, as the bank keeper does.
func (b *fakeBank) IterateAccountBalances(ctx context.Context, addr sdk.AccAddress, cb func(sdk.Coin) bool) {
	if b.readPanic != nil {
		panic(b.readPanic)
	}

	for _, coin := range b.balance(ctx, addr) {
		b.coinsRead++
		if cb(coin) {
			return
		}
	}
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

// fakeStaking reports a wallet's staking records, keyed by bech32: a
// delegation, an unbonding delegation, or a validator the wallet operates.
// err and panicWith apply to every call.
type fakeStaking struct {
	delegations map[string]bool
	unbonding   map[string]bool
	validators  map[string]bool
	err         error
	panicWith   any
	calls       int
}

func (s *fakeStaking) fail() error {
	s.calls++

	if s.panicWith != nil {
		panic(s.panicWith)
	}

	return s.err
}

func (s *fakeStaking) GetDelegatorDelegations(_ context.Context, delegator sdk.AccAddress, _ uint16) ([]stakingtypes.Delegation, error) {
	if err := s.fail(); err != nil {
		return nil, err
	}

	if !s.delegations[delegator.String()] {
		return nil, nil
	}

	return []stakingtypes.Delegation{
		stakingtypes.NewDelegation(delegator.String(), sdk.ValAddress(testAddr(7)).String(), sdkmath.LegacyOneDec()),
	}, nil
}

func (s *fakeStaking) GetUnbondingDelegations(_ context.Context, delegator sdk.AccAddress, _ uint16) ([]stakingtypes.UnbondingDelegation, error) {
	if err := s.fail(); err != nil {
		return nil, err
	}

	if !s.unbonding[delegator.String()] {
		return nil, nil
	}

	return []stakingtypes.UnbondingDelegation{{
		DelegatorAddress: delegator.String(),
		ValidatorAddress: sdk.ValAddress(testAddr(7)).String(),
	}}, nil
}

func (s *fakeStaking) GetValidator(_ context.Context, addr sdk.ValAddress) (stakingtypes.Validator, error) {
	if err := s.fail(); err != nil {
		return stakingtypes.Validator{}, err
	}

	if !s.validators[sdk.AccAddress(addr).String()] {
		return stakingtypes.Validator{}, stakingtypes.ErrNoValidatorFound
	}

	return stakingtypes.Validator{OperatorAddress: addr.String()}, nil
}

type testEnv struct {
	ctx      sdk.Context
	k        *keeper
	bank     *fakeBank
	distr    *fakeDistr
	staking  *fakeStaking
	accounts *fakeAccounts
}

// stake gives each wallet a delegation.
func (env *testEnv) stake(wallets ...sdk.AccAddress) {
	for _, wallet := range wallets {
		env.staking.delegations[wallet.String()] = true
	}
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
		bank:  &fakeBank{key: bankKey},
		distr: &fakeDistr{withdraw: map[string]sdk.AccAddress{}},
		staking: &fakeStaking{
			delegations: map[string]bool{},
			unbonding:   map[string]bool{},
			validators:  map[string]bool{},
		},
		accounts: &fakeAccounts{created: map[string]bool{}},
	}

	cdc := codec.NewProtoCodec(codectypes.NewInterfaceRegistry())
	authority := authtypes.NewModuleAddress(govtypes.ModuleName).String()
	env.k = NewKeeper(cdc, key, tkey, env.accounts, env.bank, env.distr, env.staking, authority).(*keeper)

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
