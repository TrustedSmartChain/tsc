package ante

import (
	errorsmod "cosmossdk.io/errors"
	storetypes "cosmossdk.io/store/types"
	txsigning "cosmossdk.io/x/tx/signing"

	"github.com/cosmos/cosmos-sdk/codec"
	errortypes "github.com/cosmos/cosmos-sdk/types/errors"
	"github.com/cosmos/cosmos-sdk/types/tx/signing"
	"github.com/cosmos/cosmos-sdk/x/auth/ante"
	authkeeper "github.com/cosmos/cosmos-sdk/x/auth/keeper"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	bankkeeper "github.com/cosmos/cosmos-sdk/x/bank/keeper"

	evmante "github.com/cosmos/evm/ante"
	anteinterfaces "github.com/cosmos/evm/ante/interfaces"

	ibckeeper "github.com/cosmos/ibc-go/v10/modules/core/keeper"

	feeexemptante "github.com/nodelabs-sdk/nodelabs/feeexempt/ante"
)

// HandlerOptions defines the list of module keepers required to run the Cosmos EVM
// AnteHandler decorators.
type HandlerOptions struct {
	Cdc                    codec.BinaryCodec
	AccountKeeper          authkeeper.AccountKeeper
	BankKeeper             bankkeeper.Keeper
	IBCKeeper              *ibckeeper.Keeper
	FeeMarketKeeper        anteinterfaces.FeeMarketKeeper
	EvmKeeper              anteinterfaces.EVMKeeper
	FeegrantKeeper         ante.FeegrantKeeper
	ExtensionOptionChecker ante.ExtensionOptionChecker
	SignModeHandler        *txsigning.HandlerMap
	SigGasConsumer         func(meter storetypes.GasMeter, sig signing.SignatureV2, params authtypes.Params) error
	MaxTxGasWanted         uint64
	// DynamicFeeChecker must be true: the Cosmos ante chain uses the dynamic
	// fee checker as the fee-exemption gate's delegate for paid
	// transactions, and has no other. Validate rejects false.
	DynamicFeeChecker bool
	PendingTxListener evmante.PendingTxListener

	// FeeExempt is the fee-exemption gate: it decides which transactions
	// are zero-fee (the network, attestation and distro modules' lists) and
	// provides the decorators and fee checker that treat them so. Every
	// message it lists has an admission check by construction.
	FeeExempt *feeexemptante.Gate
}

// Validate checks if the keepers are defined
func (options HandlerOptions) Validate() error {
	if options.Cdc == nil {
		return errorsmod.Wrap(errortypes.ErrLogic, "codec is required for AnteHandler")
	}
	if options.BankKeeper == nil {
		return errorsmod.Wrap(errortypes.ErrLogic, "bank keeper is required for AnteHandler")
	}
	if options.SigGasConsumer == nil {
		return errorsmod.Wrap(errortypes.ErrLogic, "signature gas consumer is required for AnteHandler")
	}
	if options.SignModeHandler == nil {
		return errorsmod.Wrap(errortypes.ErrLogic, "sign mode handler is required for AnteHandler")
	}
	if options.FeeMarketKeeper == nil {
		return errorsmod.Wrap(errortypes.ErrLogic, "fee market keeper is required for AnteHandler")
	}
	if options.EvmKeeper == nil {
		return errorsmod.Wrap(errortypes.ErrLogic, "evm keeper is required for AnteHandler")
	}
	if options.FeeExempt == nil {
		return errorsmod.Wrap(errortypes.ErrLogic, "fee-exemption gate is required for AnteHandler")
	}
	if len(options.FeeExempt.Messages()) == 0 {
		return errorsmod.Wrap(errortypes.ErrLogic, "fee-exemption gate lists no messages")
	}
	if !options.DynamicFeeChecker {
		return errorsmod.Wrap(errortypes.ErrLogic, "dynamic fee checker is required for AnteHandler: the fee-exemption gate delegates paid transactions to it")
	}

	return nil
}
