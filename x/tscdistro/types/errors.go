package types

import "cosmossdk.io/errors"

// The module's errors (Technical reference, sections 8.2 and 10). A signer
// without tsc.rewards.nano.release, tsc.rewards.wallet.hold or
// tsc.rewards.wallet.release is refused with the distro module's own
// ErrUnauthorized, from its RequireAction. A code is never reused.
var (
	ErrTooManyNanoReleases   = errors.Register(ModuleName, 1100, "a release message must release 1 to 100 pairs")
	ErrInvalidAddress        = errors.Register(ModuleName, 1101, "invalid address")
	ErrInvalidDate           = errors.Register(ModuleName, 1102, "invalid date")
	ErrNanoHoldPeriodNotOver = errors.Register(ModuleName, 1103, "the Nano hold period is not over")
	ErrNoActiveNanoLicense   = errors.Register(ModuleName, 1104, "the operator has no active Nano license with that start date")
	ErrInvalidGenesis        = errors.Register(ModuleName, 1105, "invalid genesis")
	ErrNoWallets             = errors.Register(ModuleName, 1106, "no wallet given")
	ErrTooManyWallets        = errors.Register(ModuleName, 1107, "too many wallets")
	ErrDuplicateWallet       = errors.Register(ModuleName, 1108, "a wallet is listed twice")
	ErrWalletAlreadyOnHold   = errors.Register(ModuleName, 1109, "wallet already on hold")
	ErrWalletHoldNotFound    = errors.Register(ModuleName, 1110, "wallet not on hold")

	// 1111 was ErrInvalidReason, for a wallet hold's or release's reason.
	// Wallet holds have no reason any more (task T-24). The code is retired
	// rather than reused.
)
