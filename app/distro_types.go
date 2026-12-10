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

// TSC's distro network, in code (the distro module's coded config, types and
// limit rules; see the module's README, "Installation and wiring"). Changing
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
	// network.node.nano claim rule reads: a held Nano reward carries its
	// license's issue date in the "issued" attribute and is claimable once
	// x/license reports that hold (recipient, this license type, that date)
	// released. It is the Nano license type's id on mainnet.
	DistroNanoLicenseType = "tsc.node.nano"
	// DistroNanoIssuedField is the date attribute of a network.node.nano
	// leaf that carries the held license's issue date.
	DistroNanoIssuedField = "issued"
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

// DistroConfig is TSC's coded distro config, every value written out here
// rather than taken from the module's DefaultConfig, so a change to the
// module's defaults cannot change TSC (TestDistroConfigPin pins it). Every
// value but the reward denomination is the module's default as of
// nodelabs feature/distro-v2 71ec1a1.
func DistroConfig() distrotypes.Config {
	return distrotypes.Config{
		RewardDenom: DistroRewardDenom,
		Approval: distrotypes.ApprovalConfig{
			VotingPeriodTolerance: 10 * time.Minute,
			// Lockstep is deferred in the module and must be false.
			Lockstep: false,
		},
		Extensions: distrotypes.ExtensionsConfig{
			Challenge: distrotypes.ExtensionRange{Min: 6 * time.Hour, Max: 30 * distrotypes.Day},
			// The minimum resume window of 6 hours is TSC's decision.
			Resume: distrotypes.ExtensionRange{Min: 6 * time.Hour, Max: 30 * distrotypes.Day},
		},
		Limits: distrotypes.LimitsConfig{
			MaxEvidenceSummaryBytes:  1024,
			MaxEvidenceAdditions:     10,
			MaxReasonBytes:           512,
			MaxImplementationIdBytes: 32,
			MaxUriBytes:              256,
			MaxProofDepth:            40,
			MaxClaimsPerMsg:          50,
			MaxWalletsPerHoldMsg:     100,
		},
		Performance: distrotypes.PerformanceConfig{
			MaxFinalizationsPerBlock: 100,
			MaxPrunePerBlock:         500,
		},
	}
}

// DistroTypes is TSC's distribution types, both from firstDay with no last
// date:
//   - network, node rewards: network.node.trust, and network.node.nano under
//     the license-hold claim rule;
//   - staking: staking.validator, staking.delegator and
//     staking.extended.delegator.
//
// Every reward type but network.node.nano has no claim rule.
func DistroTypes(firstDay uint32) []distrotypes.DistributionType {
	none := distrotypes.ClaimRule{Kind: distrotypes.ClaimRuleKind_CLAIM_RULE_KIND_NONE}
	rt := func(id, description string) distrotypes.RewardType {
		return distrotypes.RewardType{Id: id, Description: description, ClaimRule: none}
	}
	nano := distrotypes.RewardType{
		Id:          DistroRewardNodeNano,
		Description: "Rewards for nano nodes; a reward held with its license carries the license's issue date",
		AttributeFields: []distrotypes.AttributeField{
			{Name: DistroNanoIssuedField, Kind: distrotypes.AttributeKind_ATTRIBUTE_KIND_DATE},
		},
		ClaimRule: distrotypes.ClaimRule{
			Kind:        distrotypes.ClaimRuleKind_CLAIM_RULE_KIND_LICENSE_HOLD,
			LicenseType: DistroNanoLicenseType,
			DateField:   DistroNanoIssuedField,
		},
	}
	return []distrotypes.DistributionType{
		{
			Id: DistroTypeNetwork, Description: "Node rewards", StartDay: firstDay,
			RewardTypes: []distrotypes.RewardType{
				rt(DistroRewardNodeTrust, "Rewards for trust nodes"),
				nano,
			},
		},
		{
			Id: DistroTypeStaking, Description: "Staking rewards", StartDay: firstDay,
			RewardTypes: []distrotypes.RewardType{
				rt(DistroRewardStakingValidator, "Rewards for validators"),
				rt(DistroRewardStakingDelegator, "Rewards for delegators"),
				rt(DistroRewardStakingExtendedDelegator, "Rewards for extended delegators"),
			},
		},
	}
}

// distroConfig and distroTypes are what the app builds the distro keeper
// from: DistroConfig and DistroTypes, which a test may replace (the vote
// measurement, distro_vote_measure_test.go) for the apps it builds after.
var (
	distroConfig = DistroConfig
	distroTypes  = DistroTypes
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
			// operators (the owner's decision of 2026-12-09): a date is
			// approved only when both groups' thresholds are met. The
			// license and stakeholder groups are disabled; the license vote
			// weights are still set by the v4.3 upgrade, so the license group
			// can be enabled later by a params change.
			//
			// The upgrade sets no trusted member on any chain. The members
			// are added by MsgAddTrustedMembers on upgrade day; their
			// addresses are deliberately kept out of this repository (the
			// owner's decision, 2026-12-09). Until they are added, the
			// trusted group, enabled at 100% with no members, approves no
			// root.
			Groups: distrotypes.VoterGroups{
				// Disabled at launch; 0.667 kept for a later enable.
				License: distrotypes.VoterGroup{Enabled: false, Threshold: math.LegacyMustNewDecFromStr("0.667")},
				// AWAITING THE OWNER'S NUMBER: the validator threshold.
				Validator: distrotypes.VoterGroup{Enabled: true, Threshold: math.LegacyMustNewDecFromStr("0.667")},
				// Disabled at launch.
				Stakeholder: distrotypes.VoterGroup{Enabled: false, Threshold: math.LegacyMustNewDecFromStr("0.667")},
				// Decided (the owner, 2026-12-09: "100% of the trusted
				// operator is the requirement"): 1.0, every trusted member
				// must vote for the root, whatever the validators do.
				Trusted: distrotypes.VoterGroup{Enabled: true, Threshold: math.LegacyMustNewDecFromStr("1.0")},
			},
		},
	}
}

// DistroGenesis is the distro genesis of a chain whose types start on
// firstDay: TSC's parameters, base_decimals 18 (the decimals
// DistroLimitRules is written in), supply_cap DistroSupplyCap with
// emittedBefore, and algorithm version 1, at precision 8 and tree format
// version 1, in effect from firstDay. It is the default genesis of a new
// chain (with nothing emitted before) and the genesis the v4.3 upgrade
// starts the module from.
func DistroGenesis(firstDay uint32, emittedBefore math.Int) *distrotypes.GenesisState {
	gs := distrotypes.DefaultGenesis()
	gs.Params = distroGenesisParams()
	supplyCap := DistroSupplyCap
	gs.EmissionSettings = distrotypes.EmissionSettings{
		BaseDecimals:  DistroLimitRules.BaseDecimals,
		SupplyCap:     &supplyCap,
		EmittedBefore: emittedBefore,
	}
	gs.AlgorithmVersions = []distrotypes.AlgorithmVersion{{
		Version: 1, EffectiveDay: firstDay, Precision: 8, FormatVersion: 1,
	}}
	return gs
}

// distroModuleBasic is the distro module as the basic manager holds it, with
// DistroGenesis from the app's first date as its default genesis: the
// module's own default has no algorithm version and base_decimals 0, which
// TSC's types refuse, so `tscd init` and anything else that asks the basic
// manager for a default gets TSC's instead.
//
// What `tscd init` writes. The CLI takes the default from the throwaway app
// it builds before any command runs, which has no genesis file and no chain
// ID, so the first date is today (UTC, when the command runs): an algorithm
// version effective today, and no type states. init writes genesis_time
// at the same moment, so for a chain not in distroNetworks (any local or
// devnet chain) the real app, which takes the genesis day as its first
// date, agrees with it. Starting on a later UTC day than init is fine: the
// first block's time does not enter the first date, and InitChain runs at
// the genesis time. Two cases do not agree, and InitChain refuses them (the
// types' first date is not covered by the algorithm version):
//   - genesis_time edited after init to another UTC day (a launch time set
//     by hand): edit algorithm_versions[0].effective_day to that day too, or
//     build with DistroLocalFirstDate;
//   - a chain ID in distroNetworks with its date set (a genesis for mainnet's
//     or testnet's chain ID): its first date is the table's, not today.
//
// checkTypes is whether ValidateGenesis checks a genesis against the app's
// coded types (ValidateWithTypes, which InitGenesis also runs). It is off for
// the throwaway app (ChainApp.distroChainKnown), whose types start on
// today's fallback date rather than the chain's: `tscd genesis
// validate-genesis` then checks the distro genesis on its own
// (GenesisState.Validate) and leaves the check against the types to
// InitChain, which the real app, built for the genesis's chain, always runs.
type distroModuleBasic struct {
	*distro.AppModule
	firstDay   uint32
	checkTypes bool
}

// DefaultGenesis returns DistroGenesis for the app's first date, with
// nothing emitted before.
func (m distroModuleBasic) DefaultGenesis(cdc codec.JSONCodec) json.RawMessage {
	return cdc.MustMarshalJSON(DistroGenesis(m.firstDay, math.ZeroInt()))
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
