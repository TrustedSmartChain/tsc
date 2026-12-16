package types

import (
	"cosmossdk.io/collections"

	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"
)

// The nanorewards module is TSC's own code for holding Nano rewards until
// they are released (the TSC Distro Module's Technical reference, section 8;
// TSC decisions D-17 and D-18). The SDK's distro and license modules know
// nothing about it: it reaches the distro module only through the claim
// check and the network action TSC passes the distro keeper, and through the
// distro store, where its releases are kept.
const (
	// ModuleName is the module's name. It has no store key of its own: its
	// state is in the distro module's store (ReleasesPrefix).
	ModuleName = "nanorewards"

	// RouterKey and QuerierRoute are the module's name.
	RouterKey    = ModuleName
	QuerierRoute = ModuleName
)

// ReleasesPrefix is the collection prefix of NanoRewardReleases in the
// distro store: the first prefix the distro module leaves to a network's own
// collections. The distro module's own prefixes are all below it.
var ReleasesPrefix = collections.NewPrefix(int(distrotypes.FirstNetworkPrefix))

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

// Names this module shares with the distro and license modules.
const (
	// ActionRelease is TSC's own distro action, unscoped, that a
	// MsgReleaseNanoRewards signer must hold (D-18). The distro module's
	// owner grants it like the module's own actions.
	ActionRelease = "tsc.rewards.nano.release"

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

// The claim check's reasons (Technical reference, section 8.4).
const (
	// ReasonTooEarly: hold_start_date plus HoldPeriodDays is after the
	// block's UTC date.
	ReasonTooEarly = "tsc.claim.too_early"
	// ReasonNotReleased: no release is stored for the reward's recipient and
	// hold_start_date.
	ReasonNotReleased = "tsc.claim.not_released"
)
