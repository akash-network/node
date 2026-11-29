package keeper

import (
	"context"

	"cosmossdk.io/collections"
	"cosmossdk.io/collections/corecompat"
	"cosmossdk.io/core/store"
	"cosmossdk.io/log"
	storetypes "cosmossdk.io/store/types"
	"github.com/cosmos/cosmos-sdk/codec"
	"github.com/cosmos/cosmos-sdk/runtime"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	types "pkg.akt.dev/go/node/hold/v1"
)

// AccountKeeper creates and returns the hold module account.
type AccountKeeper interface {
	GetModuleAccount(context.Context, string) sdk.ModuleAccountI
}

// BankKeeper moves the unbonded coins of pending wallets into the hold module
// account, reports what that account holds at genesis, and tells whether a
// wallet holds any coins.
type BankKeeper interface {
	SendCoinsFromAccountToModule(context.Context, sdk.AccAddress, string, sdk.Coins) error
	GetAllBalances(context.Context, sdk.AccAddress) sdk.Coins
	IterateAccountBalances(context.Context, sdk.AccAddress, func(sdk.Coin) bool)
}

// DistributionKeeper clears the custom withdraw address of a wallet that
// becomes pending, so its rewards are paid to the wallet and redirected.
type DistributionKeeper interface {
	GetDelegatorWithdrawAddr(context.Context, sdk.AccAddress) (sdk.AccAddress, error)
	DeleteDelegatorWithdrawAddr(context.Context, sdk.AccAddress, sdk.AccAddress) error
}

// StakingKeeper reports whether a wallet has anything left in staking for
// hold to capture.
type StakingKeeper interface {
	GetDelegatorDelegations(context.Context, sdk.AccAddress, uint16) ([]stakingtypes.Delegation, error)
	GetUnbondingDelegations(context.Context, sdk.AccAddress, uint16) ([]stakingtypes.UnbondingDelegation, error)
	GetValidator(context.Context, sdk.ValAddress) (stakingtypes.Validator, error)
}

type Keeper interface {
	Schema() collections.Schema
	StoreKey() storetypes.StoreKey
	Codec() codec.BinaryCodec
	GetAuthority() string

	NewQuerier() Querier

	EndBlocker(ctx context.Context) error
	GetParams(sdk.Context) (types.Params, error)
	SetParams(sdk.Context, types.Params) error

	IsPending(context.Context, sdk.AccAddress) (bool, error)
	AddPendingWallets(sdk.Context, []sdk.AccAddress) error
	GetBalance(context.Context, sdk.AccAddress) (sdk.Coins, error)
	SendRestriction(ctx context.Context, from, to sdk.AccAddress, amt sdk.Coins) (sdk.AccAddress, error)

	InitGenesis(sdk.Context, *types.GenesisState) error
	ExportGenesis(sdk.Context) (*types.GenesisState, error)
}

// keeper of the hold store
type keeper struct {
	cdc  codec.BinaryCodec
	skey *storetypes.KVStoreKey
	ssvc store.KVStoreService
	tsvc store.TransientStoreService

	accounts AccountKeeper
	bank     BankKeeper
	distr    DistributionKeeper
	staking  StakingKeeper

	// address is the hold module account. distrAddr is the distribution
	// module account, whose payouts to pending wallets are redirected.
	address   sdk.AccAddress
	distrAddr sdk.AccAddress

	// The address capable of executing a MsgUpdateParams message.
	// This should be the x/gov module account.
	authority string

	schema  collections.Schema
	tschema collections.Schema

	Params         collections.Item[types.Params]
	balances       collections.Map[sdk.AccAddress, sdk.Coins]
	pendingWallets collections.KeySet[sdk.AccAddress]
}

// NewKeeper creates and returns an instance of hold keeper
func NewKeeper(
	cdc codec.BinaryCodec,
	skey *storetypes.KVStoreKey,
	tkey *storetypes.TransientStoreKey,
	accounts AccountKeeper,
	bank BankKeeper,
	distr DistributionKeeper,
	staking StakingKeeper,
	authority string,
) Keeper {
	ssvc := runtime.NewKVStoreService(skey)
	tsvc := runtime.NewTransientStoreService(tkey)

	sb := collections.NewSchemaBuilder(ssvc)

	tsb := collections.NewSchemaBuilderFromAccessor(func(ctx context.Context) corecompat.KVStore {
		return tsvc.OpenTransientStore(ctx)
	})

	k := &keeper{
		cdc:       cdc,
		skey:      skey,
		ssvc:      ssvc,
		tsvc:      tsvc,
		accounts:  accounts,
		bank:      bank,
		distr:     distr,
		staking:   staking,
		address:   Address(),
		distrAddr: authtypes.NewModuleAddress(distrtypes.ModuleName),
		authority: authority,

		Params:         collections.NewItem(sb, ParamsKey, "params", codec.CollValue[types.Params](cdc)),
		balances:       collections.NewMap(sb, BalancesPrefix, "balances", sdk.AccAddressKey, CoinsValue),
		pendingWallets: collections.NewKeySet(sb, PendingWalletsPrefix, "pending_wallets", sdk.AccAddressKey),
	}

	schema, err := sb.Build()
	if err != nil {
		panic(err)
	}

	tschema, err := tsb.Build()
	if err != nil {
		panic(err)
	}

	k.schema = schema
	k.tschema = tschema

	return k
}

// Address returns the hold module account address.
func Address() sdk.AccAddress {
	return authtypes.NewModuleAddress(types.ModuleName)
}

func (k *keeper) Schema() collections.Schema {
	return k.schema
}

// Codec returns keeper codec
func (k *keeper) Codec() codec.BinaryCodec {
	return k.cdc
}

func (k *keeper) StoreKey() storetypes.StoreKey {
	return k.skey
}

func (k *keeper) Logger(sctx sdk.Context) log.Logger {
	return sctx.Logger().With("module", "x/"+types.ModuleName)
}

func (k *keeper) NewQuerier() Querier {
	return Querier{k: k}
}

// GetAuthority returns the x/hold module's authority.
func (k *keeper) GetAuthority() string {
	return k.authority
}

// GetParams returns the current x/hold module parameters.
func (k *keeper) GetParams(ctx sdk.Context) (types.Params, error) {
	return k.Params.Get(ctx)
}

// SetParams sets the x/hold module parameters.
func (k *keeper) SetParams(ctx sdk.Context, p types.Params) error {
	if err := p.Validate(); err != nil {
		return err
	}

	return k.Params.Set(ctx, p)
}
