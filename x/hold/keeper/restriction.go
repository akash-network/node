package keeper

import (
	"context"

	sdk "github.com/cosmos/cosmos-sdk/types"

	types "pkg.akt.dev/go/node/hold/v1"
)

// SendRestriction is a bank send restriction that redirects distribution
// payouts addressed to a pending wallet (rewards, commission, community-pool
// spends) to the hold module account and records them for the wallet.
//
// It runs for every bank send. Sends from anyone but the distribution module
// return before touching the store, so ordinary transfers pay nothing extra.
// It also runs inside EndBlock (commission paid when a validator is removed),
// so it only fails when the store does.
func (k *keeper) SendRestriction(ctx context.Context, from, to sdk.AccAddress, amt sdk.Coins) (sdk.AccAddress, error) {
	if !from.Equals(k.distrAddr) || amt.IsZero() {
		return to, nil
	}

	sctx := sdk.UnwrapSDKContext(ctx)

	pending, err := k.pendingWallets.Has(ctx, to)
	if err != nil {
		return nil, err
	}

	if !pending {
		return to, nil
	}

	if err := k.recordHeld(sctx, to, amt, types.SourceDistribution); err != nil {
		return nil, err
	}

	return k.address, nil
}
