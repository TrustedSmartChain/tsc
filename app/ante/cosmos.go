package ante

import (
	cosmosante "github.com/cosmos/evm/ante/cosmos"
	evmante "github.com/cosmos/evm/ante/evm"
	evmtypes "github.com/cosmos/evm/x/vm/types"
	ibcante "github.com/cosmos/ibc-go/v10/modules/core/ante"

	distroante "github.com/nodelabs-sdk/nodelabs/x/distro/ante"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/x/auth/ante"
	sdkvesting "github.com/cosmos/cosmos-sdk/x/auth/vesting/types"
)

// newCosmosAnteHandler creates the default ante handler for Cosmos
// transactions, composed with the fee-exemption gate:
//
//   - the caps decorator rejects a zero-fee tx over any of its four limits
//     (quantity per message type, message size, declared gas, tx size)
//     before SetUpContextDecorator hands out a gas meter;
//   - the distro memo decorator refuses a memo on a tx carrying distro msgs
//     other than claims;
//   - MinGasPriceDecorator is skipped for zero-fee txs;
//   - the TxFeeChecker clears zero-fee txs at zero fee and delegates paid
//     txs to the dynamic fee checker;
//   - the admission decorator, after signature verification, checks signer
//     standing and burns the per-signer daily quota — committed even when
//     the msg handler later fails.
func newCosmosAnteHandler(ctx sdk.Context, options HandlerOptions) sdk.AnteHandler {
	return sdk.ChainAnteDecorators(CosmosDecorators(ctx, options)...)
}

// CosmosDecorators returns the decorators of the Cosmos ante chain, in
// order. It is exported so the app's tests can fix that order: the
// fee-exemption caps run before SetUpContextDecorator, MinGasPriceDecorator
// is wrapped in the zero-fee skip, and the admission decorator runs after
// signature verification.
func CosmosDecorators(ctx sdk.Context, options HandlerOptions) []sdk.AnteDecorator {
	feemarketParams := options.FeeMarketKeeper.GetParams(ctx)
	var txFeeChecker ante.TxFeeChecker
	if options.DynamicFeeChecker {
		txFeeChecker = evmante.NewDynamicFeeChecker(&feemarketParams)
	}
	txFeeChecker = options.FeeExempt.FeeChecker(txFeeChecker)

	return []sdk.AnteDecorator{
		NewRedelegationMarkerDecorator(),
		NewMinSelfDelegationDecorator(),
		cosmosante.NewRejectMessagesDecorator(), // reject MsgEthereumTxs
		cosmosante.NewAuthzLimiterDecorator( // disable the Msg types that cannot be included on an authz.MsgExec msgs field
			sdk.MsgTypeURL(&evmtypes.MsgEthereumTx{}),
			sdk.MsgTypeURL(&sdkvesting.MsgCreateVestingAccount{}),
		),
		options.FeeExempt.CapsDecorator(),
		ante.NewSetUpContextDecorator(),
		ante.NewExtensionOptionsDecorator(options.ExtensionOptionChecker),
		ante.NewValidateBasicDecorator(),
		ante.NewTxTimeoutHeightDecorator(),
		ante.NewValidateMemoDecorator(options.AccountKeeper),
		distroante.NewMemoDecorator(), // no memo with distro msgs other than claims
		options.FeeExempt.SkipIfZeroFee(cosmosante.NewMinGasPriceDecorator(&feemarketParams)),
		ante.NewConsumeGasForTxSizeDecorator(options.AccountKeeper),
		ante.NewDeductFeeDecorator(options.AccountKeeper, options.BankKeeper, options.FeegrantKeeper, txFeeChecker),
		// SetPubKeyDecorator must be called before all signature verification decorators
		ante.NewSetPubKeyDecorator(options.AccountKeeper),
		ante.NewValidateSigCountDecorator(options.AccountKeeper),
		ante.NewSigGasConsumeDecorator(options.AccountKeeper, options.SigGasConsumer),
		ante.NewSigVerificationDecorator(options.AccountKeeper, options.SignModeHandler),
		ante.NewIncrementSequenceDecorator(options.AccountKeeper),
		ibcante.NewRedundantRelayDecorator(options.IBCKeeper),
		options.FeeExempt.AdmissionDecorator(),
	}
}
