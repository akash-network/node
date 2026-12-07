package app

import (
	"github.com/cosmos/cosmos-sdk/codec"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	"github.com/cosmos/cosmos-sdk/x/auth/ante"
	govkeeper "github.com/cosmos/cosmos-sdk/x/gov/keeper"

	holdkeeper "pkg.akt.dev/node/v2/x/hold/keeper"
	sinkkeeper "pkg.akt.dev/node/v2/x/sink/keeper"
)

// HandlerOptions extends the SDK's AnteHandler options
type HandlerOptions struct {
	ante.HandlerOptions
	CDC        codec.Codec
	GovKeeper  *govkeeper.Keeper
	HoldKeeper holdkeeper.Keeper
}

// NewAnteHandler returns an AnteHandler that checks and increments sequence
// numbers, checks signatures & account numbers, and deducts fees from the first
// signer.
func NewAnteHandler(options HandlerOptions) (sdk.AnteHandler, error) {
	if options.AccountKeeper == nil {
		return nil, sdkerrors.ErrLogic.Wrap("account keeper is required for ante builder")
	}

	if options.BankKeeper == nil {
		return nil, sdkerrors.ErrLogic.Wrap("bank keeper is required for ante builder")
	}

	if options.SignModeHandler == nil {
		return nil, sdkerrors.ErrLogic.Wrap("sign mode handler is required for ante builder")
	}

	if options.SigGasConsumer == nil {
		return nil, sdkerrors.ErrLogic.Wrap("sig gas consumer handler is required for ante builder")
	}

	if options.GovKeeper == nil {
		return nil, sdkerrors.ErrLogic.Wrap("akash governance keeper is required for ante builder")
	}

	if options.FeegrantKeeper == nil {
		return nil, sdkerrors.ErrLogic.Wrap("akash feegrant keeper is required for ante builder")
	}

	if options.HoldKeeper == nil {
		return nil, sdkerrors.ErrLogic.Wrap("akash hold keeper is required for ante builder")
	}

	if options.CDC == nil {
		return nil, sdkerrors.ErrLogic.Wrap("codec is required for ante builder")
	}

	anteDecorators := []sdk.AnteDecorator{
		ante.NewSetUpContextDecorator(), // outermost AnteDecorator. SetUpContext must be called first
		ante.NewValidateBasicDecorator(),
		ante.NewTxTimeoutHeightDecorator(),
		ante.NewValidateMemoDecorator(options.AccountKeeper),
		sinkkeeper.NewDepositDecorator(),
		holdkeeper.NewFreezeDecorator(options.HoldKeeper, options.CDC),
		ante.NewConsumeGasForTxSizeDecorator(options.AccountKeeper),
		ante.NewDeductFeeDecorator(options.AccountKeeper, options.BankKeeper, options.FeegrantKeeper, nil),
		ante.NewSetPubKeyDecorator(options.AccountKeeper), // SetPubKeyDecorator must be called before all signature verification decorators
		ante.NewValidateSigCountDecorator(options.AccountKeeper),
		ante.NewSigGasConsumeDecorator(options.AccountKeeper, options.SigGasConsumer),
		ante.NewSigVerificationDecorator(options.AccountKeeper, options.SignModeHandler, options.SigVerifyOptions...),
		ante.NewIncrementSequenceDecorator(options.AccountKeeper),
	}

	return sdk.ChainAnteDecorators(anteDecorators...), nil
}
