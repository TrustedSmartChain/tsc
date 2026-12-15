package app

import (
	"encoding/json"
	"fmt"
	"time"

	"cosmossdk.io/math"

	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/codec"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/nodelabs-sdk/nodelabs/x/distro"
	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"
)

// TSC's distro network, in code (the distro module's coded config, types,
// the reward types of each algorithm version, tree format versions and limit
// rules; see the module's README, "Installation and wiring"). Changing
// any of it takes a software upgrade. The first date of the types comes from
// distro_first_dates.go.

// DistroRewardDenom is the denomination the distro module pays rewards in:
// BaseDenom (a test keeps the two equal).
const DistroRewardDenom = "aTSC"

// The distribution types and reward types.
const (
	DistroTypeNetwork = "network"
	DistroTypeStaking = "staking"

	DistroRewardNodeTrust                = "network.node.trust"
	DistroRewardNodeNano                 = "network.node.nano"
	DistroRewardStakingValidator         = "staking.validator"
	DistroRewardStakingDelegator         = "staking.delegator"
	DistroRewardStakingExtendedDelegator = "staking.extended.delegator"

	// DistroNanoLicenseType is the x/license license type whose holds the
	// network.node.nano claim rule reads. Every Nano license is held, under
	// its start_date plus DistroNanoHoldDays (the type's hold period, which
	// the v4.3 upgrade sets), and every Nano reward carries that day in its
	// DistroNanoAvailableDateField attribute: the reward is claimable once
	// x/license reports the hold (recipient, this license type, that date)
	// released. A hold is released only by MsgReleaseLicenseHold, on or after
	// its day; the chain never ends one by itself. It is the Nano license
	// type's id on mainnet.
	DistroNanoLicenseType = "tsc.node.nano"
	// DistroNanoAvailableDateField is the date attribute every
	// network.node.nano leaf carries: its license's start_date plus
	// DistroNanoHoldDays, the earliest day its hold can be released and the
	// day the hold is stored under (the product owner's decision of
	// 2026-12-14).
	DistroNanoAvailableDateField = "available_date"
	// DistroNanoHoldDays is the hold period of the tsc.node.nano license
	// type, in days: every Nano license is held under its start_date plus
	// this, and its rewards carry that day as available_date. The v4.3
	// upgrade sets it on the type (x/license's SetLicenseTypeHoldDays).
	DistroNanoHoldDays uint32 = 90
)

// DistroSupplyCap is TSC's fixed supply, 21,000,000 TSC in aTSC: the distro
// module's emission settings carry it as supply_cap, so emitted_before plus
// what the module mints can never pass it. It is the cap the removed
// module compiled in (its MaxSupply) since v4.2.
var DistroSupplyCap = math.NewIntWithDecimal(21_000_000, 18)

// DistroChallengeBondTSC is the distro challenge bond, in whole TSC: what a
// challenger pays to file a challenge, returned when the challenge is upheld
// and slashed, in whole or in part, to the community pool when it is
// rejected. 100 TSC on every network (the owner's decision of 2026-12-09,
// raised the same day from 50 TSC). The v4.3 upgrade writes it into the distro
// params (DistroParams); once the chain runs, a change is a MsgUpdateParams
// from the distro authority, and a change here only alters what a new chain
// or a later upgrade writes.
const DistroChallengeBondTSC = 100

// DistroChallengeBond is DistroChallengeBondTSC in aTSC, the reward
// denomination.
func DistroChallengeBond() sdk.Coin {
	return sdk.NewCoin(DistroRewardDenom, math.NewIntWithDecimal(DistroChallengeBondTSC, 18))
}

// DistroConfig is TSC's coded distro config with the supply check off, every
// value written out here rather than taken from the module's DefaultConfig,
// so a change to the module's defaults cannot change TSC
// (TestDistroConfigPin pins it). The values are the TSC design's (its
// Technical reference, section 3): the module's defaults, except the reward
// denomination, the extension maximums of 7 days, 100 claims per MsgClaim
// (larger batches for the claim service) and 1 finalization per type per
// block (one date of each type per block, even in a backlog).
// max_prune_per_block is still to decide in the design (the module's Q-54)
// and keeps the module's default, 500.
//
// The supply check differs by network, so the app builds its keeper from
// DistroConfigFor, which sets it for the chain: on with base 0 on mainnet,
// off elsewhere unless a chain outside the network table turns it on by a
// build-time value (distroSupplyFor, distro_first_dates.go).
func DistroConfig() distrotypes.Config {
	return distrotypes.Config{
		RewardDenom: DistroRewardDenom,
		Approval: distrotypes.ApprovalConfig{
			VotingPeriodTolerance: 10 * time.Minute,
			// Lockstep is deferred in the module and must be false.
			Lockstep: false,
		},
		Extensions: distrotypes.ExtensionsConfig{
			// The minimums of 6 hours are TSC's decision (D-5); the
			// maximums, 7 days, are the TSC design's.
			Challenge: distrotypes.ExtensionRange{Min: 6 * time.Hour, Max: 7 * distrotypes.Day},
			Resume:    distrotypes.ExtensionRange{Min: 6 * time.Hour, Max: 7 * distrotypes.Day},
		},
		Limits: distrotypes.LimitsConfig{
			MaxEvidenceSummaryBytes:  1024,
			MaxEvidenceAdditions:     10,
			MaxReasonBytes:           512,
			MaxImplementationIdBytes: 32,
			MaxUriBytes:              256,
			// Up to 2^32 (about 4.3 billion) leaves per distribution.
			MaxProofDepth: 32,
			// Larger claim batches, for the claim service.
			MaxClaimsPerMsg:      100,
			MaxWalletsPerHoldMsg: 100,
			// Reward type ids longer than 32 bytes are refused (the
			// module's FB-4 and its default): every TSC id fits, and a
			// leaf carries each as its text in one 32-byte word.
			AllowLongRewardTypeIds: false,
		},
		Performance: distrotypes.PerformanceConfig{
			// One date of each type per block, even in a backlog.
			MaxFinalizationsPerBlock: 1,
			// To decide in the design (the module's Q-54); the module's
			// default.
			MaxPrunePerBlock: 500,
		},
		// Off here; DistroConfigFor sets it by network.
		Supply: distrotypes.SupplyConfig{Check: false, Base: math.ZeroInt()},
	}
}

// DistroConfigFor is DistroConfig with the supply check of chainID
// (distroSupplyFor): the config the app builds its distro keeper with. The
// check is that each paying claim leaves the aTSC supply within supply.base
// plus the schedule's total through the day before (the module's D-164).
// It is an error when the chain's build-time supply value cannot be read.
func DistroConfigFor(chainID string) (distrotypes.Config, error) {
	c := DistroConfig()
	supply, err := distroSupplyFor(chainID)
	if err != nil {
		return distrotypes.Config{}, err
	}
	c.Supply = supply
	if err := c.Validate(); err != nil {
		return distrotypes.Config{}, fmt.Errorf("TSC's distro config for chain %q: %w", chainID, err)
	}
	return c, nil
}

// DistroTypes is TSC's distribution types, both from firstDay with no last
// date: network, for node rewards, and staking, for validator and delegator
// rewards. Their reward types are defined per algorithm version
// (DistroAlgorithmVersions).
func DistroTypes(firstDay uint32) []distrotypes.DistributionType {
	return []distrotypes.DistributionType{
		{Id: DistroTypeNetwork, Description: "Node rewards", StartDay: firstDay},
		{Id: DistroTypeStaking, Description: "Staking rewards", StartDay: firstDay},
	}
}

// DistroAlgorithmVersions is the reward types of each algorithm version TSC
// defines (the module's FB-6): only DistroAlgorithmVersion (2), the one
// version the v4.3 upgrade registers. Version 1 is never registered, so it
// is not defined. Version 2 gives:
//   - network: network.node.trust, and network.node.nano, whose every reward
//     carries the date attribute available_date (its license's start_date
//     plus DistroNanoHoldDays) and is under the license-hold claim rule on
//     that date;
//   - staking: staking.validator, staking.delegator and
//     staking.extended.delegator.
//
// Every reward type but network.node.nano has no claim rule. A registered
// version's definitions must never change: a change takes a new version
// number, defined here beside the old one, which stays while any
// distribution under it is not closed. TestDistroAlgorithmVersionFingerprints
// pins each version's fingerprint.
func DistroAlgorithmVersions() []distrotypes.AlgorithmVersionDefinition {
	none := distrotypes.ClaimRule{Kind: distrotypes.ClaimRuleKind_CLAIM_RULE_KIND_NONE}
	rt := func(id, description string) distrotypes.RewardType {
		return distrotypes.RewardType{Id: id, Description: description, ClaimRule: none}
	}
	nano := distrotypes.RewardType{
		Id:          DistroRewardNodeNano,
		Description: "Rewards for nano nodes; each carries its license's available_date, the start date plus 90 days",
		AttributeFields: []distrotypes.AttributeField{
			{Name: DistroNanoAvailableDateField, Kind: distrotypes.AttributeKind_ATTRIBUTE_KIND_DATE},
		},
		ClaimRule: distrotypes.ClaimRule{
			Kind:        distrotypes.ClaimRuleKind_CLAIM_RULE_KIND_LICENSE_HOLD,
			LicenseType: DistroNanoLicenseType,
			DateField:   DistroNanoAvailableDateField,
		},
	}
	return []distrotypes.AlgorithmVersionDefinition{{
		Version: DistroAlgorithmVersion,
		DistributionTypes: []distrotypes.VersionRewardTypes{
			{DistributionType: DistroTypeNetwork, RewardTypes: []distrotypes.RewardType{
				rt(DistroRewardNodeTrust, "Rewards for trust nodes"),
				nano,
			}},
			{DistributionType: DistroTypeStaking, RewardTypes: []distrotypes.RewardType{
				rt(DistroRewardStakingValidator, "Rewards for validators"),
				rt(DistroRewardStakingDelegator, "Rewards for delegators"),
				rt(DistroRewardStakingExtendedDelegator, "Rewards for extended delegators"),
			}},
		},
	}}
}

// DistroTreeFormats is TSC's SDK Tree Format version for each date (the
// module's D-173): version 1 for every date, the only version the module
// supports today. Which version a date uses is in TSC's code and changes
// only with a software upgrade; an upgrade that schedules a new version
// should start it far enough ahead for operators to update their apps.
var DistroTreeFormats = distrotypes.OneTreeFormat(1)

// distroConsensusVersionOffset is added to the distro module's own
// consensus version (1) in the version it reports, so TSC's distro reports
// 3. The removed distro module is stored at version 2 on mainnet (its v4.2
// migration), and the stored number must not go down when the new module
// replaces it under the same name (the TSC design's Technical reference,
// section 7, step 4). The module registers its own later migrations with
// the same offset, so a migration of its versions 1 to 2 runs here as 3 to
// 4. It must stay 2 in every later release.
const distroConsensusVersionOffset distro.ConsensusVersionOffset = 2

// distroConfig, distroTypes and distroAlgorithmVersions are what the app
// builds the distro keeper from: DistroConfigFor, DistroTypes and
// DistroAlgorithmVersions, which a test may replace (the vote measurement,
// distro_vote_measure_test.go) for the apps it builds after.
var (
	distroConfig            = DistroConfigFor
	distroTypes             = DistroTypes
	distroAlgorithmVersions = DistroAlgorithmVersions
)

// distroGenesisParams is the params DistroGenesis writes: DistroParams,
// which a test may replace to check that the v4.3 upgrade refuses params
// other than DistroParams (checkDistroParamsStored).
var distroGenesisParams = DistroParams

// DistroParams is TSC's distro parameters, every value written out here
// rather than taken from the module's DefaultParams, so a change to the
// module's defaults cannot change what TSC starts with (TestDistroParamsPin
// pins it). The owner is left empty: it differs by network, and the v4.3
// upgrade sets it (distroOwner, upgrades_v4_3.go).
func DistroParams() distrotypes.Params {
	return distrotypes.Params{
		Owner: "",
		Approval: distrotypes.ApprovalParams{
			VotingPeriod:  24 * time.Hour,
			MinInterval:   12 * time.Hour,
			TallyInterval: 60 * time.Minute,
		},
		Finalization: distrotypes.FinalizationParams{
			ChallengePeriod: 48 * time.Hour,
			MinInterval:     12 * time.Hour,
		},
		Challenges: distrotypes.ChallengeParams{
			Bond: DistroChallengeBond(),
			// Slashed bonds go to the community pool (the owner's decision
			// of 2026-12-09), which takes no recipient.
			Slashing: distrotypes.Slashing{
				Destination: distrotypes.SlashDestination_SLASH_DESTINATION_COMMUNITY_POOL,
				Recipient:   "",
			},
		},
		Voting: distrotypes.VotingParams{
			Agents: distrotypes.VotingAgentParams{
				MaxPerOperator:   5,
				MaxChangesPerDay: 10,
				MaxVotesPerRound: 5,
			},
			// The voter groups at launch are the validators and the trusted
			// operators (TSC design decision D-10): a date is approved only
			// when both groups' thresholds are met. The thresholds are the
			// business's, TSC design decisions D-11 and D-12, confirmed by
			// the owner on 2026-12-11. The license and stakeholder groups
			// are disabled, so their thresholds are 0 (the module's D-156:
			// enabling one sets its threshold in the same change). The
			// license vote weights are still set by the v4.3 upgrade, so
			// governance can enable the license group later.
			//
			// The upgrade sets no trusted member on any chain. The members
			// are added by MsgAddTrustedMembers on upgrade day; their
			// addresses are deliberately kept out of this repository (the
			// owner's decision, 2026-12-09). Until they are added, the
			// trusted group, enabled with no members, approves no root.
			Groups: distrotypes.VoterGroups{
				// Disabled at launch (D-10).
				License: distrotypes.VoterGroup{Enabled: false, Threshold: math.LegacyZeroDec()},
				// 51% of bonded voting power (D-11). Every bonded validator
				// counts in the total, voting or not.
				Validator: distrotypes.VoterGroup{Enabled: true, Threshold: math.LegacyMustNewDecFromStr("0.51")},
				// Disabled at launch (D-10).
				Stakeholder: distrotypes.VoterGroup{Enabled: false, Threshold: math.LegacyZeroDec()},
				// 75% of the current trusted members (D-12): with four
				// members, three must vote for the root.
				Trusted: distrotypes.VoterGroup{Enabled: true, Threshold: math.LegacyMustNewDecFromStr("0.75")},
			},
		},
	}
}

// TSC's algorithm version, as the v4.3 upgrade registers it (the TSC
// design's Technical reference, section 5, and its Distributor App's
// Algorithm version 2): version 2, in effect from 2026-07-04, the day Nano
// nodes were introduced. Its reward types are DistroAlgorithmVersions'.
// Version 1, from 2025-03-29, was the same algorithm without Nano nodes; it
// is not registered, since the module only handles dates from the first
// date on. Genesis accepts a past effective day; the register message does
// not. The algorithm version records no precision: it is the limit rules'
// (DistroLimitRules). Nor does it name a tree format version: each date's
// is in TSC's code (DistroTreeFormats).
const (
	DistroAlgorithmVersion              uint32 = 2
	DistroAlgorithmVersionEffectiveDate        = "2026-07-04"
)

// DistroAlgorithmVersionEffectiveDay is DistroAlgorithmVersionEffectiveDate
// as a Unix day (20,638). No distribution type may start before it: the
// module refuses a genesis whose first algorithm version starts after a
// type's first date, and the v4.3 upgrade refuses such a first date before
// it changes anything (checkDistroFirstDayCovered).
var DistroAlgorithmVersionEffectiveDay = mustDistroDay(DistroAlgorithmVersionEffectiveDate)

// mustDistroDay is the Unix day of a fixed date in code; a bad date is a
// bug that stops the node before it starts.
func mustDistroDay(date string) uint32 {
	d, err := distrotypes.DayFromDate(date)
	if err != nil {
		panic(fmt.Sprintf("distro date %q: %s", date, err))
	}
	return d
}

// DistroGenesis is TSC's distro genesis: TSC's parameters, base_decimals
// 18 (the decimals DistroLimitRules is written in), supply_cap
// DistroSupplyCap with emittedBefore, and algorithm version 2 in effect
// from 2026-07-04
// (DistroAlgorithmVersionEffectiveDay), on every chain, and no version 1.
// The version covers every first date from 2026-07-04 on, so the genesis
// does not depend on the chain's first date; a chain whose types start
// before 2026-07-04 cannot take it (the module refuses it, and the v4.3
// upgrade refuses such a first date itself). It is the default genesis of a
// new chain (with nothing emitted before) and the genesis the v4.3 upgrade
// starts the module from.
func DistroGenesis(emittedBefore math.Int) *distrotypes.GenesisState {
	gs := distrotypes.DefaultGenesis()
	gs.Params = distroGenesisParams()
	supplyCap := DistroSupplyCap
	gs.EmissionSettings = distrotypes.EmissionSettings{
		BaseDecimals:  DistroLimitRules.BaseDecimals,
		SupplyCap:     &supplyCap,
		EmittedBefore: emittedBefore,
	}
	gs.AlgorithmVersions = []distrotypes.AlgorithmVersion{{
		Version:      DistroAlgorithmVersion,
		EffectiveDay: DistroAlgorithmVersionEffectiveDay,
	}}
	return gs
}

// distroModuleBasic is the distro module as the basic manager holds it, with
// DistroGenesis as its default genesis: the module's own default has no
// algorithm version and base_decimals 0, which TSC's types refuse, so `tscd
// init` and anything else that asks the basic manager for a default gets
// TSC's instead. It embeds the app's distro module, so it reports the same
// consensus version (distroConsensusVersionOffset).
//
// What `tscd init` writes. Algorithm version 2 is in effect from
// 2026-07-04, whatever the chain's first date, so the default genesis is
// the same on every day and for every chain; it has no type states. The
// real app takes the types' first date from distroFirstDay (for a chain not
// in distroNetworks, the day of its genesis time), which the version covers
// for every chain begun from 2026-07-04 on.
//
// checkTypes is whether ValidateGenesis checks a genesis against the app's
// coded types (ValidateWithTypes, which InitGenesis also runs). It is off for
// the throwaway app the CLI builds (ChainApp.distroChainKnown), whose types
// start on today's fallback date rather than the chain's: `tscd genesis
// validate-genesis` then checks the distro genesis on its own
// (GenesisState.Validate) and leaves the check against the types to
// InitChain, which the real app, built for the genesis's chain, always runs.
type distroModuleBasic struct {
	*distro.AppModule
	checkTypes bool
}

// DefaultGenesis returns DistroGenesis with nothing emitted before.
func (m distroModuleBasic) DefaultGenesis(cdc codec.JSONCodec) json.RawMessage {
	return cdc.MustMarshalJSON(DistroGenesis(math.ZeroInt()))
}

// ValidateGenesis checks the distro genesis against the app's coded types
// when the app knows its chain (checkTypes), and on its own otherwise.
func (m distroModuleBasic) ValidateGenesis(cdc codec.JSONCodec, txConfig client.TxEncodingConfig, bz json.RawMessage) error {
	if m.checkTypes {
		return m.AppModule.ValidateGenesis(cdc, txConfig, bz)
	}
	var gs distrotypes.GenesisState
	if err := cdc.UnmarshalJSON(bz, &gs); err != nil {
		return err
	}
	if err := gs.Validate(); err != nil {
		return fmt.Errorf("distro genesis validation: %w", err)
	}
	return nil
}
