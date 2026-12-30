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

	"github.com/TrustedSmartChain/tsc/v4/x/tscdistro/types"
)

// Keeper keeps TSC's Nano reward releases and wallet holds (the TSC Distro
// Module's Technical reference, sections 8 and 10). It is built on the
// module's own store, tscdistro, and keeps its collections at
// types.WalletHoldsPrefix (101) and types.ReleasesPrefix (104).
//
// It is the claim check TSC passes the distro keeper (CheckClaim), which
// reads only this keeper's store, so it works as soon as the keeper is
// built. The messages also need the distro keeper, to check the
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
	// hold_start_date as YYYY-MM-DD text) -> NanoRewardRelease. Keyed by the
	// address bytes, so one operator can have one record for a date, however
	// its address was spelled; only a date in exactly the YYYY-MM-DD form is
	// stored (types.ParseDate), so a date has one key, and the text sorts in
	// date order. Never changed or deleted.
	Releases collections.Map[collections.Pair[sdk.AccAddress, string], types.NanoRewardRelease]
	// WalletHolds is the wallets on hold: wallet address bytes ->
	// WalletHold. Keyed by the address bytes, the form a claim's recipient
	// has. Releasing a hold deletes it.
	WalletHolds collections.Map[sdk.AccAddress, types.WalletHold]
}

// actionKeeperRef holds the distro keeper's action check once the app has
// built it (SetActionKeeper).
type actionKeeperRef struct{ k types.ActionKeeper }

// NewKeeper builds the keeper on storeService, the KVStoreService of the
// module's own store (types.StoreKey). addressCodec is the account address codec; licenseKeeper
// reads the operators' active Nano licenses.
func NewKeeper(cdc codec.BinaryCodec, storeService storetypes.KVStoreService, addressCodec address.Codec, licenseKeeper types.LicenseKeeper) Keeper {
	if storeService == nil || addressCodec == nil || licenseKeeper == nil {
		panic("tscdistro: NewKeeper needs the module's store, the address codec and the license keeper")
	}
	sb := collections.NewSchemaBuilder(storeService)
	k := Keeper{
		addressCodec:  addressCodec,
		licenseKeeper: licenseKeeper,
		actions:       &actionKeeperRef{},
		Releases: collections.NewMap(sb, types.ReleasesPrefix, "nano_reward_releases",
			collections.PairKeyCodec(sdk.AccAddressKey, collections.StringKey), codec.CollValue[types.NanoRewardRelease](cdc)),
		WalletHolds: collections.NewMap(sb, types.WalletHoldsPrefix, "wallet_holds",
			sdk.AccAddressKey, codec.CollValue[types.WalletHold](cdc)),
	}
	schema, err := sb.Build()
	if err != nil {
		panic(err)
	}
	k.Schema = schema
	return k
}

// SetActionKeeper gives the keeper the distro keeper's action check, which
// MsgReleaseNanoRewards, MsgHoldWallets and MsgReleaseWallets need. It must
// be called once, after the distro keeper is built.
func (k Keeper) SetActionKeeper(ak types.ActionKeeper) {
	if ak == nil {
		panic("tscdistro: SetActionKeeper needs the distro keeper")
	}
	if k.actions.k != nil {
		panic("tscdistro: SetActionKeeper called twice")
	}
	k.actions.k = ak
}

// requireAction returns an error unless signer holds the action (one of
// TSC's own: tsc.rewards.nano.release, tsc.rewards.wallet.hold or
// tsc.rewards.wallet.release) in the distro module's access control.
func (k Keeper) requireAction(ctx context.Context, signer, action string) error {
	if k.actions.k == nil {
		return errors.New("tscdistro: the distro keeper is not set (SetActionKeeper)")
	}
	return k.actions.k.RequireAction(ctx, signer, action)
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

// IsWalletHeld reports whether wallet is on hold.
func (k Keeper) IsWalletHeld(ctx context.Context, wallet sdk.AccAddress) (bool, error) {
	return k.WalletHolds.Has(ctx, wallet)
}

// IsReleased reports whether hold start date date (YYYY-MM-DD) is released
// for operator.
func (k Keeper) IsReleased(ctx context.Context, operator sdk.AccAddress, date string) (bool, error) {
	return k.Releases.Has(ctx, collections.Join(operator, date))
}

// hasActiveNanoLicense reports whether operator (canonical text) holds at
// least one active tsc.node.nano license whose start_date is date
// (canonical YYYY-MM-DD), compared as text.
func (k Keeper) hasActiveNanoLicense(ctx context.Context, operator, date string) (bool, error) {
	found := false
	err := k.licenseKeeper.IterateActiveLicenses(ctx, operator, types.NanoLicenseType, func(l licensetypes.License) bool {
		if l.StartDate == date {
			found = true
		}
		return found
	})
	if err != nil {
		return false, fmt.Errorf("read the %s licenses of %s: %w", types.NanoLicenseType, operator, err)
	}
	return found, nil
}
