package keeper

import (
	"context"
	"errors"
	"fmt"

	"cosmossdk.io/collections"
	"cosmossdk.io/core/address"
	storetypes "cosmossdk.io/core/store"

	"github.com/cosmos/cosmos-sdk/codec"
	sdk "github.com/cosmos/cosmos-sdk/types"

	licensetypes "github.com/nodelabs-sdk/nodelabs/x/license/types"

	"github.com/TrustedSmartChain/tsc/v4/x/nanorewards/types"
)

// Keeper keeps TSC's Nano reward releases (the TSC Distro Module's
// Technical reference, section 8). It has no store of its own: it is built
// on the distro module's KVStoreService and keeps its one collection at
// types.ReleasesPrefix (128), the first prefix the distro module leaves to a
// network's own collections.
//
// It is the claim check TSC passes the distro keeper (CheckClaim), which
// reads only this keeper's store, so it works as soon as the keeper is
// built. The release message also needs the distro keeper, to check the
// signer's action, and the distro keeper needs the claim check to be built:
// so the app builds this keeper first, passes it to the distro keeper, then
// gives it the distro keeper with SetActionKeeper. Copies of the keeper share
// that late setting.
type Keeper struct {
	addressCodec  address.Codec
	licenseKeeper types.LicenseKeeper
	actions       *actionKeeperRef

	Schema collections.Schema
	// Releases is NanoRewardReleases: (operator address bytes,
	// hold_start_date) -> NanoRewardRelease. Keyed by the address bytes, so
	// one operator can have one record for a date, however its address was
	// spelled. Never changed or deleted.
	Releases collections.Map[collections.Pair[sdk.AccAddress, uint32], types.NanoRewardRelease]
}

// actionKeeperRef holds the distro keeper's action check once the app has
// built it (SetActionKeeper).
type actionKeeperRef struct{ k types.ActionKeeper }

// NewKeeper builds the keeper on distroStore, the distro module's
// KVStoreService. addressCodec is the account address codec; licenseKeeper
// reads the operators' active Nano licenses.
func NewKeeper(cdc codec.BinaryCodec, distroStore storetypes.KVStoreService, addressCodec address.Codec, licenseKeeper types.LicenseKeeper) Keeper {
	if distroStore == nil || addressCodec == nil || licenseKeeper == nil {
		panic("nanorewards: NewKeeper needs the distro store, the address codec and the license keeper")
	}
	sb := collections.NewSchemaBuilder(distroStore)
	k := Keeper{
		addressCodec:  addressCodec,
		licenseKeeper: licenseKeeper,
		actions:       &actionKeeperRef{},
		Releases: collections.NewMap(sb, types.ReleasesPrefix, "nano_reward_releases",
			collections.PairKeyCodec(sdk.AccAddressKey, collections.Uint32Key), codec.CollValue[types.NanoRewardRelease](cdc)),
	}
	schema, err := sb.Build()
	if err != nil {
		panic(err)
	}
	k.Schema = schema
	return k
}

// SetActionKeeper gives the keeper the distro keeper's action check, which
// MsgReleaseNanoRewards needs. It must be called once, after the distro
// keeper is built.
func (k Keeper) SetActionKeeper(ak types.ActionKeeper) {
	if ak == nil {
		panic("nanorewards: SetActionKeeper needs the distro keeper")
	}
	if k.actions.k != nil {
		panic("nanorewards: SetActionKeeper called twice")
	}
	k.actions.k = ak
}

// requireRelease returns an error unless signer holds the unscoped action
// tsc.rewards.nano.release in the distro module's access control.
func (k Keeper) requireRelease(ctx context.Context, signer string) error {
	if k.actions.k == nil {
		return errors.New("nanorewards: the distro keeper is not set (SetActionKeeper)")
	}
	return k.actions.k.RequireAction(ctx, signer, types.ActionRelease, "")
}

// canonical decodes s with the address codec and returns its bytes and its
// canonical text, or ErrInvalidAddress naming field.
func (k Keeper) canonical(field, s string) (sdk.AccAddress, string, error) {
	bz, err := k.addressCodec.StringToBytes(s)
	if err != nil {
		return nil, "", types.ErrInvalidAddress.Wrapf("%s %q: %s", field, s, err)
	}
	text, err := k.addressCodec.BytesToString(bz)
	if err != nil {
		return nil, "", types.ErrInvalidAddress.Wrapf("%s %q: %s", field, s, err)
	}
	return bz, text, nil
}

// IsReleased reports whether hold start date day is released for operator.
func (k Keeper) IsReleased(ctx context.Context, operator sdk.AccAddress, day uint32) (bool, error) {
	return k.Releases.Has(ctx, collections.Join(operator, day))
}

// hasActiveNanoLicense reports whether operator (canonical text) holds at
// least one active tsc.node.nano license whose start_date is date
// (canonical YYYY-MM-DD), compared as text.
func (k Keeper) hasActiveNanoLicense(ctx context.Context, operator, date string) (bool, error) {
	found := false
	err := k.licenseKeeper.IterateActiveLicenses(ctx, operator, types.NanoLicenseType, func(l licensetypes.License) bool {
		if l.Type == types.NanoLicenseType && l.StartDate == date {
			found = true
		}
		return found
	})
	if err != nil {
		return false, fmt.Errorf("read the %s licenses of %s: %w", types.NanoLicenseType, operator, err)
	}
	return found, nil
}
