package keeper

import (
	"context"
	"slices"

	"cosmossdk.io/collections"
	"cosmossdk.io/collections/corecompat"
	"cosmossdk.io/core/store"
	"cosmossdk.io/log"
	storetypes "cosmossdk.io/store/types"
	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/runtime"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	ibctransfertypes "github.com/cosmos/ibc-go/v10/modules/apps/transfer/types"

	types "pkg.akt.dev/go/node/hold/v1"
)

// AccountKeeper creates and returns the hold module account. Its account
// lookup checks that a wallet to freeze can sign, and tells the send
// restriction whether the sender of a transfer to a frozen wallet is a module
// account.
type AccountKeeper interface {
	GetModuleAccount(context.Context, string) sdk.ModuleAccountI
	GetAccount(context.Context, sdk.AccAddress) sdk.AccountI
}

// BankKeeper moves the unbonded coins of frozen wallets into the hold module
// account, and reports what that account holds at genesis.
type BankKeeper interface {
	SendCoinsFromAccountToModule(context.Context, sdk.AccAddress, string, sdk.Coins) error
	GetAllBalances(context.Context, sdk.AccAddress) sdk.Coins
}

// DistributionKeeper clears the custom withdraw address of a wallet that is
// frozen, so its rewards are paid to the wallet and redirected.
type DistributionKeeper interface {
	GetDelegatorWithdrawAddr(context.Context, sdk.AccAddress) (sdk.AccAddress, error)
	DeleteDelegatorWithdrawAddr(context.Context, sdk.AccAddress, sdk.AccAddress) error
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

	IsFrozen(context.Context, sdk.AccAddress) (bool, error)

	FreezeWallet(sdk.Context, sdk.AccAddress) error
	FreezeWallets(sdk.Context, []sdk.AccAddress) error
	GetBalance(context.Context, sdk.AccAddress) (sdk.Coins, error)
	SendRestriction(ctx context.Context, from, to sdk.AccAddress, amt sdk.Coins) (sdk.AccAddress, error)

	InitGenesis(sdk.Context, *types.GenesisState) error
	ExportGenesis(sdk.Context) (*types.GenesisState, error)
}

// keeper of the hold store
type keeper struct {
	cdc  codec.Codec
	skey *storetypes.KVStoreKey
	ssvc store.KVStoreService
	tsvc store.TransientStoreService

	accounts AccountKeeper
	bank     BankKeeper
	distr    DistributionKeeper

	// address is the hold module account. distrAddr is the distribution
	// module account, whose payouts to frozen wallets are redirected.
	// transferAddr is the IBC transfer module account, which delivers IBC
	// receives; unlike other module accounts, it cannot pay frozen wallets.
	address      sdk.AccAddress
	distrAddr    sdk.AccAddress
	transferAddr sdk.AccAddress

	// The address capable of executing a MsgUpdateParams message.
	// This should be the x/gov module account.
	authority string

	schema  collections.Schema
	tschema collections.Schema

	Params        collections.Item[types.Params]
	balances      collections.Map[sdk.AccAddress, sdk.Coins]
	frozenWallets collections.KeySet[sdk.AccAddress]
}

// NewKeeper creates and returns an instance of hold keeper
func NewKeeper(
	cdc codec.Codec,
	skey *storetypes.KVStoreKey,
	tkey *storetypes.TransientStoreKey,
	accounts AccountKeeper,
	bank BankKeeper,
	distr DistributionKeeper,
	authority string,
) Keeper {
	ssvc := runtime.NewKVStoreService(skey)
	tsvc := runtime.NewTransientStoreService(tkey)

	sb := collections.NewSchemaBuilder(ssvc)

	tsb := collections.NewSchemaBuilderFromAccessor(func(ctx context.Context) corecompat.KVStore {
		return tsvc.OpenTransientStore(ctx)
	})

	k := &keeper{
		cdc:          cdc,
		skey:         skey,
		ssvc:         ssvc,
		tsvc:         tsvc,
		accounts:     accounts,
		bank:         bank,
		distr:        distr,
		address:      Address(),
		distrAddr:    authtypes.NewModuleAddress(distrtypes.ModuleName),
		transferAddr: authtypes.NewModuleAddress(ibctransfertypes.ModuleName),
		authority:    authority,

		Params:        collections.NewItem(sb, ParamsKey, "params", codec.CollValue[types.Params](cdc)),
		balances:      collections.NewMap(sb, BalancesPrefix, "balances", sdk.AccAddressKey, CoinsValue),
		frozenWallets: collections.NewKeySet(sb, FrozenWalletsPrefix, "frozen_wallets", sdk.AccAddressKey),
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

// SetParams sets the x/hold module parameters. Every allowed message must be
// an sdk.Msg registered with the app, so a mistyped entry fails instead of
// silently allowing nothing.
func (k *keeper) SetParams(ctx sdk.Context, p types.Params) error {
	if err := p.Validate(); err != nil {
		return err
	}

	if err := ValidateAllowedMsgs(k.cdc.InterfaceRegistry(), p); err != nil {
		return err
	}

	return k.Params.Set(ctx, p)
}

// ValidateAllowedMsgs checks that every allowed message of p is an sdk.Msg
// registered with registry. SetParams and the module's genesis validation
// share it.
func ValidateAllowedMsgs(registry codectypes.InterfaceRegistry, p types.Params) error {
	registered := registry.ListImplementations(sdk.MsgInterfaceProtoName)
	for _, url := range p.AllowedMsgs {
		if !slices.Contains(registered, url) {
			return types.ErrInvalidParam.Wrapf("%s is not a registered message", url)
		}
	}

	return nil
}
