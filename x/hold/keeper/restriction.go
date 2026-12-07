package keeper

import (
	"context"

	storetypes "cosmossdk.io/store/types"
	sdk "github.com/cosmos/cosmos-sdk/types"

	types "pkg.akt.dev/go/node/hold/v1"
)

// SendRestriction is a bank send restriction that keeps transfers out of
// frozen wallets. A distribution payout to a frozen wallet (rewards,
// commission, community-pool spends) is redirected to the hold module account
// and recorded for the wallet. A payout from any other module account except
// IBC transfer's (escrow refunds and earnings, gov deposit refunds, bme and
// sink settlements) is delivered. Any other transfer to a frozen wallet is
// rejected with ErrFrozenWallet: from users, contracts, IBC escrow addresses,
// and the IBC transfer module account, which delivers IBC receives.
//
// It runs for every bank send, so its lookups charge no gas: every non-zero
// send checks its recipient against the frozen set, and only a send to a
// frozen wallet also looks up the sender's account. Ordinary transfers pay
// nothing extra. It also runs inside EndBlock, for commission paid when a
// validator is removed, gov deposit refunds and bme settlements. Those are
// module payouts, which it never rejects, so there it fails only when the
// store does.
func (k *keeper) SendRestriction(ctx context.Context, from, to sdk.AccAddress, amt sdk.Coins) (sdk.AccAddress, error) {
	if amt.IsZero() {
		return to, nil
	}

	sctx := sdk.UnwrapSDKContext(ctx)
	free := sctx.WithGasMeter(storetypes.NewInfiniteGasMeter())

	frozen, err := k.IsFrozen(free, to)
	if err != nil {
		return nil, err
	}

	if !frozen {
		return to, nil
	}

	if from.Equals(k.distrAddr) {
		if err := k.recordHeld(sctx, to, amt, types.SourceDistribution); err != nil {
			return nil, err
		}

		return k.address, nil
	}

	if !from.Equals(k.transferAddr) {
		if _, ok := k.accounts.GetAccount(free, from).(sdk.ModuleAccountI); ok {
			return to, nil
		}
	}

	return nil, types.ErrFrozenWallet.Wrapf("%s cannot receive transfers", to)
}
