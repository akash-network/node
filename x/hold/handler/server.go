package handler

import (
	"context"

	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"

	types "pkg.akt.dev/go/node/hold/v1"

	"pkg.akt.dev/node/v2/x/hold/keeper"
)

var _ types.MsgServer = msgServer{}

type msgServer struct {
	keeper keeper.Keeper
}

// NewMsgServerImpl returns an implementation of the hold MsgServer interface
// for the provided Keeper.
func NewMsgServerImpl(k keeper.Keeper) types.MsgServer {
	return &msgServer{
		keeper: k,
	}
}

// FreezeAddress freezes the wallet msg names. The SDK takes the signer from
// its address, so only the wallet's key, or a grantee it authorized through
// authz, can freeze it.
func (ms msgServer) FreezeAddress(ctx context.Context, msg *types.MsgFreeze) (*types.MsgFreezeResponse, error) {
	wallet, err := sdk.AccAddressFromBech32(msg.Address)
	if err != nil {
		return nil, sdkerrors.ErrInvalidAddress.Wrapf("address: %s", err)
	}

	if err := ms.keeper.FreezeWallet(sdk.UnwrapSDKContext(ctx), wallet); err != nil {
		return nil, err
	}

	return &types.MsgFreezeResponse{}, nil
}

func (ms msgServer) UpdateParams(ctx context.Context, req *types.MsgUpdateParams) (*types.MsgUpdateParamsResponse, error) {
	if ms.keeper.GetAuthority() != req.Authority {
		return nil, govtypes.ErrInvalidSigner.Wrapf("invalid authority; expected %s, got %s", ms.keeper.GetAuthority(), req.Authority)
	}

	sdkCtx := sdk.UnwrapSDKContext(ctx)
	if err := ms.keeper.SetParams(sdkCtx, req.Params); err != nil {
		return nil, err
	}

	return &types.MsgUpdateParamsResponse{}, nil
}
