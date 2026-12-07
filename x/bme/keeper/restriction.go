package keeper

import (
	"context"

	storetypes "cosmossdk.io/store/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"

	"pkg.akt.dev/go/sdkutil"
)

// SendRestriction is a bank send restriction that keeps ACT on its path while
// bank's send-enabled flag for ACT is off, as it is on mainnet. Bank checks the
// flag only in MsgSend and MsgMultiSend; IBC transfers, contract funds and
// vesting accounts check it themselves. Other modules that move an account's
// coins call SendCoins, which runs only the send restrictions, so without this
// one distribution's MsgDepositValidatorRewardsPool would hand ACT to a
// validator's delegators, MsgFundCommunityPool to whoever governance pays, and
// a fee paid in ACT to every validator and delegator.
//
// An account may send ACT only to the addresses in bme's act_dest param,
// which governance sets: by default escrow, for deposits, and bme, for burns.
// Any other send of ACT from an account, a contract or an address without an
// account fails with ErrSendDisabled. An act_dest entry that does not decode
// matches nothing.
//
// Payouts from module accounts always go through: escrow's refunds and
// provider earnings, the ACT bme mints, and ACT already in distribution, which
// withdrawals, delegation changes and the fee sweep at the start of every
// block pay out. Rejecting those would lock delegators out of their rewards
// and, in BeginBlock or EndBlock, halt the chain. So ACT still moves between
// accounts through escrow, by design: a tenant's deposit pays the provider of
// its lease, which any account can register as, and the rest is refunded to
// the depositor. bme pays only the account minting or burning ACT. Any other
// module account holds only ACT that reached it while act_dest listed it, or
// before this restriction applied, such as the ACT already in distribution.
//
// It runs for every bank send, so its lookups charge no gas, and a send
// without ACT returns before any lookup.
func (k *keeper) SendRestriction(ctx context.Context, from, to sdk.AccAddress, amt sdk.Coins) (sdk.AccAddress, error) {
	if amt.AmountOf(sdkutil.DenomUact).IsZero() {
		return to, nil
	}

	free := sdk.UnwrapSDKContext(ctx).WithGasMeter(storetypes.NewInfiniteGasMeter())

	if _, ok := k.accKeeper.GetAccount(free, from).(sdk.ModuleAccountI); ok {
		return to, nil
	}

	if k.bankKeeper.IsSendEnabledDenom(free, sdkutil.DenomUact) {
		return to, nil
	}

	params, err := k.Params.Get(free)
	if err != nil {
		return nil, err
	}

	for _, entry := range params.ActDest {
		dest, err := sdk.GetFromBech32(entry, sdkutil.Bech32PrefixAccAddr)
		if err == nil && to.Equals(sdk.AccAddress(dest)) {
			return to, nil
		}
	}

	return nil, banktypes.ErrSendDisabled.Wrapf("%s transfers are currently disabled, except to the addresses in bme's act_dest param", sdkutil.DenomUact)
}
