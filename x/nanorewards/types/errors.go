package types

import "cosmossdk.io/errors"

// The module's errors (Technical reference, section 8.2). A signer without
// tsc.rewards.nano.release is refused with the distro module's own
// ErrUnauthorized, from its RequireAction.
var (
	ErrTooManyNanoReleases   = errors.Register(ModuleName, 1100, "a release message must release 1 to 100 pairs")
	ErrInvalidAddress        = errors.Register(ModuleName, 1101, "invalid address")
	ErrInvalidDate           = errors.Register(ModuleName, 1102, "invalid date")
	ErrNanoHoldPeriodNotOver = errors.Register(ModuleName, 1103, "the Nano hold period is not over")
	ErrNoActiveNanoLicense   = errors.Register(ModuleName, 1104, "the operator has no active Nano license with that start date")
	ErrInvalidGenesis        = errors.Register(ModuleName, 1105, "invalid genesis")
)
