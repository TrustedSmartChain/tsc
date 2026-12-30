package types

import (
	"context"

	licensetypes "github.com/nodelabs-sdk/nodelabs/x/license/types"
)

// LicenseKeeper is the x/license read a release needs: one holder's active
// licenses of one type. holder is the canonical bech32 string.
type LicenseKeeper interface {
	IterateActiveLicenses(ctx context.Context, holder, licenseType string, fn func(license licensetypes.License) (stop bool)) error
}

// ActionKeeper is the distro keeper's check of an access action: an error
// (the distro module's ErrUnauthorized) unless address holds action. No
// action of the module takes a scope. The owner grants TSC's own actions as
// the module's own.
type ActionKeeper interface {
	RequireAction(ctx context.Context, address, action string) error
}
