package types

import (
	"fmt"

	accesstypes "github.com/nodelabs-sdk/nodelabs/access/types"
	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"
)

// DefaultGenesis has no release and no wallet hold. The v4.3 upgrade starts
// the module from it.
func DefaultGenesis() *GenesisState {
	return &GenesisState{Releases: []NanoRewardRelease{}, WalletHolds: []WalletHold{}}
}

// Validate checks every release on its own: the operator and released_by
// are canonical addresses, hold_start_date is a valid date, released_height
// is not negative, and no (operator, hold_start_date) appears twice. It does
// not look at licenses: a release stays valid after its licenses are
// revoked. Then every wallet hold (WalletHold.Validate), no wallet held
// twice.
func (gs GenesisState) Validate() error {
	if err := gs.validateReleases(); err != nil {
		return err
	}
	seen := make(map[string]struct{}, len(gs.WalletHolds))
	for i, h := range gs.WalletHolds {
		addr, err := h.Validate()
		if err != nil {
			return fmt.Errorf("wallet_holds[%d]: %w: %w", i, err, ErrInvalidGenesis)
		}
		if _, dup := seen[string(addr)]; dup {
			return ErrInvalidGenesis.Wrapf("wallet_holds[%d]: %s is held twice", i, h.Wallet)
		}
		seen[string(addr)] = struct{}{}
	}
	return nil
}

// validateReleases checks the releases (see Validate).
func (gs GenesisState) validateReleases() error {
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
			return ErrInvalidGenesis.Wrapf("releases[%d]: %s is released twice for %s", i, distrotypes.DateFromDay(r.HoldStartDate), r.Operator)
		}
		seen[k] = struct{}{}
	}
	return nil
}

// Validate checks one stored release on its own (see GenesisState.Validate).
// The addresses must be in their canonical bech32 form (the form String
// gives): records are keyed by the address bytes, so a non-canonical
// spelling of a stored address could otherwise be read back as another text.
func (r NanoRewardRelease) Validate() error {
	if err := accesstypes.ValidateCanonicalAddress("operator", r.Operator); err != nil {
		return ErrInvalidAddress.Wrap(err.Error())
	}
	if err := accesstypes.ValidateCanonicalAddress("released_by", r.ReleasedBy); err != nil {
		return ErrInvalidAddress.Wrap(err.Error())
	}
	if !ValidDay(r.HoldStartDate) {
		return ErrInvalidDate.Wrapf("hold_start_date %d is not the day of a date from 1970-01-01 to 9999-12-31", r.HoldStartDate)
	}
	if r.ReleasedHeight < 0 {
		return ErrInvalidGenesis.Wrapf("released_height %d is negative", r.ReleasedHeight)
	}
	return nil
}
