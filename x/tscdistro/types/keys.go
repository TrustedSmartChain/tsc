package types

import (
	"cosmossdk.io/collections"
)

// The tscdistro module is TSC's one module for everything TSC adds to the
// Distro Module (the TSC Distro Module's Technical reference, sections 7,
// 8 and 10; the Network Implementation Guide, section 8.1). Today that is
// holding Nano rewards until they are released (TSC decisions D-17 and
// D-18) and holding wallets (D-26): the SDK has no wallet holds of its own
// (its D-204). The SDK's distro and license modules know nothing about it:
// it reaches the distro module only through the claim check and the
// network actions TSC passes the distro keeper. Its state is in its own
// store, tscdistro, never in the distro store.
const (
	// ModuleName is the module's name.
	ModuleName = "tscdistro"

	// StoreKey is the module's own store, named like the module. The v4.3
	// upgrade adds it. No other store's name may be a whole prefix of it,
	// nor it of another's: such an app does not start.
	StoreKey = ModuleName

	// RouterKey and QuerierRoute are the module's name.
	RouterKey    = ModuleName
	QuerierRoute = ModuleName
)

// The module's collection prefixes in its store. TSC numbers its
// collections from 101, above every prefix the SDK uses (all under 100), so
// that code opening the wrong store by mistake finds nothing (Network
// Implementation Guide, section 8.1). A number is never reused, even after
// its collection is removed.
//
//   - 101: WalletHolds (WalletHoldsPrefix; Technical reference, section 10).
//   - 102: reserved for the replacement wallets of held wallets (FB-2).
//   - 103: reserved for ineligible licenses (FB-1).
//   - 104: NanoRewardReleases (ReleasesPrefix).
//
// Nothing is defined at 102 or 103 yet.
var (
	// WalletHoldsPrefix is the collection prefix of WalletHolds.
	WalletHoldsPrefix = collections.NewPrefix(101)
	// ReleasesPrefix is the collection prefix of NanoRewardReleases.
	ReleasesPrefix = collections.NewPrefix(104)
)

// TSC's values for Nano reward releases, in code: a change takes a software
// upgrade (Technical reference, section 8.1).
const (
	// HoldPeriodDays is the Nano hold period: a reward with a
	// hold_start_date may be released, and claimed, only once that date
	// plus this many days is on or before the block's UTC date. A change
	// applies to every release and claim from then on, existing rewards
	// included (D-17).
	HoldPeriodDays = 90

	// MaxReleasesPerMsg is the most pairs one MsgReleaseNanoRewards may
	// release.
	MaxReleasesPerMsg = 100
)

// TSC's values for wallet holds, in code: a change takes a software upgrade
// (Technical reference, section 10).
const (
	// MaxWalletsPerMsg is the most wallets one MsgHoldWallets or
	// MsgReleaseWallets may name.
	MaxWalletsPerMsg = 100

	// MaxWalletReasonBytes is the longest reason a MsgHoldWallets or
	// MsgReleaseWallets may give, in bytes.
	MaxWalletReasonBytes = 512
)

// Names this module shares with the distro and license modules.
const (
	// ActionRelease is TSC's own distro action, unscoped, that a
	// MsgReleaseNanoRewards signer must hold (D-18). The distro module's
	// owner grants it like the module's own actions.
	ActionRelease = "tsc.rewards.nano.release"

	// ActionWalletHold and ActionWalletRelease are TSC's own distro
	// actions, unscoped, that a MsgHoldWallets or a MsgReleaseWallets
	// signer must hold (D-26). They are separate: holding one does not allow
	// the other. The distro module's owner grants them like the module's own
	// actions.
	ActionWalletHold    = "tsc.rewards.wallet.hold"
	ActionWalletRelease = "tsc.rewards.wallet.release"

	// NanoRewardType is the reward type the claim check looks at.
	NanoRewardType = "network.node.nano"

	// HoldStartDateField is the network.node.nano attribute field that names
	// the start date a reward is held under: an optional date, with no value
	// once that date is released for the operator.
	HoldStartDateField = "hold_start_date"

	// NanoLicenseType is the license type whose active licenses a release
	// needs: one of the operator's, with the released start date.
	NanoLicenseType = "tsc.node.nano"
)

// The claim check's reasons (Technical reference, sections 8.4 and 10).
const (
	// ReasonTooEarly: hold_start_date plus HoldPeriodDays is after the
	// block's UTC date.
	ReasonTooEarly = "tsc.claim.too_early"
	// ReasonNotReleased: no release is stored for the reward's recipient and
	// hold_start_date.
	ReasonNotReleased = "tsc.claim.not_released"
	// ReasonWalletHold: the reward's recipient is on hold (WalletHolds),
	// for any date, distribution type or reward type.
	ReasonWalletHold = "tsc.claim.wallet_hold"
)
