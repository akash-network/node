package types

import (
	"context"

	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	ibctransfertypes "github.com/cosmos/ibc-go/v10/modules/apps/transfer/types"
	channeltypes "github.com/cosmos/ibc-go/v10/modules/core/04-channel/types"

	sdkutil "pkg.akt.dev/go/sdkutil"
)

// AccountGetter resolves an address to its account.
type AccountGetter interface {
	GetAccount(context.Context, sdk.AccAddress) sdk.AccountI
}

// ChannelLister lists the open IBC channels.
type ChannelLister interface {
	GetAllChannels(sdk.Context) []channeltypes.IdentifiedChannel
}

// NewUactSendRestriction keeps uact non-transferable at the transfer layer. The
// bank SendEnabled flag only guards MsgSend/MsgMultiSend, so every module that
// moves coins through SendCoins (distribution pools, community pool, fees, IBC)
// would otherwise be a transfer channel.
//
// It allows the intended ACT flows: a module account on either side, or an
// ICS-20 channel escrow address (escrow and unescrow). That keeps bme
// mint/burn, escrow deposits and refunds, hold, sink, IBC and pre-existing
// distribution payouts working, while plain wallet-to-wallet sends are
// rejected. distribution, fee_collector and the transfer module stay allowed as
// senders only: they may pay ACT out, but cannot be used to park it and hand it
// to a different wallet later.
func NewUactSendRestriction(ak AccountGetter, ck ChannelLister) banktypes.SendRestrictionFn {
	blockedTo := map[string]struct{}{
		authtypes.NewModuleAddress(distrtypes.ModuleName).String():       {},
		authtypes.NewModuleAddress(authtypes.FeeCollectorName).String():  {},
		authtypes.NewModuleAddress(ibctransfertypes.ModuleName).String(): {},
	}

	return func(ctx context.Context, from, to sdk.AccAddress, amt sdk.Coins) (sdk.AccAddress, error) {
		if amt.AmountOf(sdkutil.DenomUact).IsZero() {
			return to, nil
		}

		if isModuleAccount(ctx, ak, from) {
			return to, nil
		}

		sctx := sdk.UnwrapSDKContext(ctx)

		if isIbcEscrow(sctx, ck, from) {
			return to, nil
		}

		if _, ok := blockedTo[to.String()]; ok {
			return nil, banktypes.ErrSendDisabled.Wrapf("%s is not transferable", sdkutil.DenomUact)
		}

		if isModuleAccount(ctx, ak, to) || isIbcEscrow(sctx, ck, to) {
			return to, nil
		}

		return nil, banktypes.ErrSendDisabled.Wrapf("%s is not transferable", sdkutil.DenomUact)
	}
}

func isModuleAccount(ctx context.Context, ak AccountGetter, addr sdk.AccAddress) bool {
	acc := ak.GetAccount(ctx, addr)
	if acc == nil {
		return false
	}

	_, ok := acc.(sdk.ModuleAccountI)
	return ok
}

// isIbcEscrow reports whether addr is the ICS-20 escrow address of an open
// channel. Escrow addresses are derived per channel, not module accounts, so
// they must be matched explicitly.
func isIbcEscrow(ctx sdk.Context, ck ChannelLister, addr sdk.AccAddress) bool {
	for _, channel := range ck.GetAllChannels(ctx) {
		if addr.Equals(ibctransfertypes.GetEscrowAddress(channel.PortId, channel.ChannelId)) {
			return true
		}
	}

	return false
}
