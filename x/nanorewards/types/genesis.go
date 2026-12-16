package types

import (
	"fmt"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

// DefaultGenesis has no release. The v4.3 upgrade starts the module from
// it.
func DefaultGenesis() *GenesisState {
	return &GenesisState{Releases: []NanoRewardRelease{}}
}

// CanonicalAddress decodes s as an account address and returns it, or
// ErrInvalidAddress, naming field, unless s is the address's canonical
// bech32 form (the form String gives). Records are keyed by the address
// bytes, so a non-canonical spelling of an address that is stored could
// otherwise be read back as another text.
func CanonicalAddress(field, s string) (sdk.AccAddress, error) {
	addr, err := sdk.AccAddressFromBech32(s)
	if err != nil {
		return nil, ErrInvalidAddress.Wrapf("%s %q: %s", field, s, err)
	}
	if addr.String() != s {
		return nil, ErrInvalidAddress.Wrapf("%s %q is not in canonical form (%s)", field, s, addr)
	}
	return addr, nil
}

// Validate checks every release on its own: the operator and released_by
// are canonical addresses, hold_start_date is a valid date, released_height
// is not negative, and no (operator, hold_start_date) appears twice. It does
// not look at licenses: a release stays valid after its licenses are
// revoked.
func (gs GenesisState) Validate() error {
	type key struct {
		operator string
		day      uint32
	}
	seen := make(map[key]struct{}, len(gs.Releases))
	for i, r := range gs.Releases {
		if err := r.Validate(); err != nil {
			return fmt.Errorf("releases[%d]: %w: %w", i, err, ErrInvalidGenesis)
		}
		k := key{r.Operator, r.HoldStartDate}
		if _, dup := seen[k]; dup {
			return ErrInvalidGenesis.Wrapf("releases[%d]: %s is released twice for %s", i, FormatDay(r.HoldStartDate), r.Operator)
		}
		seen[k] = struct{}{}
	}
	return nil
}

// Validate checks one stored release on its own (see GenesisState.Validate).
func (r NanoRewardRelease) Validate() error {
	if _, err := CanonicalAddress("operator", r.Operator); err != nil {
		return err
	}
	if _, err := CanonicalAddress("released_by", r.ReleasedBy); err != nil {
		return err
	}
	if !ValidDay(r.HoldStartDate) {
		return ErrInvalidDate.Wrapf("hold_start_date %d is not the day of a date from 1970-01-01 to 9999-12-31", r.HoldStartDate)
	}
	if r.ReleasedHeight < 0 {
		return ErrInvalidGenesis.Wrapf("released_height %d is negative", r.ReleasedHeight)
	}
	return nil
}
