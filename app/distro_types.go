package app

import (
	"encoding/json"
	"fmt"
	"time"

	"cosmossdk.io/math"

	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/codec"
	sdk "github.com/cosmos/cosmos-sdk/types"

	accesstypes "github.com/nodelabs-sdk/nodelabs/access/types"
	"github.com/nodelabs-sdk/nodelabs/x/distro"
	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"

	"github.com/TrustedSmartChain/tsc/v4/emission"
	tscdistrotypes "github.com/TrustedSmartChain/tsc/v4/x/tscdistro/types"
)

// TSC's distro network, in code (the distro module's coded config, its
// algorithms with their distribution types and reward types, tree format
// versions, limit rules and summary check; see the module's README,
// "Installation and wiring"). Changing any of it takes a software upgrade. The effective date
// of the algorithm, the types' first date, comes from distro_first_dates.go.

// DistroRewardDenom is the denomination the distro module pays rewards in:
// BaseDenom (a test keeps the two equal).
const DistroRewardDenom = "aTSC"

// The distribution types and reward types: emission's, so the algorithms the
// distro module checks a summary against and the summary check (emission's
// CheckSummary) name the same ids. network.node.nano is x/tscdistro's id,
// which its claim check matches; TestDistroTypeIDsAreEmissions pins it, and
// the others, to emission's.
const (
	DistroTypeNetwork = emission.DistributionTypeNetwork
	DistroTypeStaking = emission.DistributionTypeStaking

	DistroRewardNodeTrust                = emission.RewardTypeNetworkNodeTrust
	DistroRewardNodeNano                 = tscdistrotypes.NanoRewardType
	DistroRewardStakingValidator         = emission.RewardTypeStakingValidator
	DistroRewardStakingDelegator         = emission.RewardTypeStakingDelegator
	DistroRewardStakingExtendedDelegator = emission.RewardTypeStakingExtendedDelegator

	// DistroNanoHoldStartDateField is network.node.nano's one attribute
	// field, an optional date: the start date of the licenses that earned
	// the reward, or no value once that date is released for the operator
	// (the TSC design's Technical reference, section 4). A reward with a
	// date is held by TSC's claim check (x/tscdistro) until that date is
	// 90 days past and released; a reward with none is not checked.
	DistroNanoHoldStartDateField = tscdistrotypes.HoldStartDateField

	// DistroTrustLicenseType and DistroNanoLicenseType are TSC's two node
	// license types, the ones the license voter group would weigh once an
	// upgrade enables it (D-6, D-7; the group is disabled and has no weights
	// in DistroVoterGroups). A Nano release needs an active
	// DistroNanoLicenseType license with the released start date
	// (x/tscdistro).
	DistroTrustLicenseType = "tsc.node.trust"
	DistroNanoLicenseType  = tscdistrotypes.NanoLicenseType
)

// DistroMaxSupply is TSC's maximum supply, 21,000,000 TSC in aTSC: the
// distro config's supply.max_supply on every chain (the TSC design's
// Technical reference, section 3; the module's D-189). A claim fails if the
// aTSC supply plus what it pays would pass it, whoever minted the supply.
// It is the maximum the removed module compiled in (its MaxSupply) since
// v4.2. Nothing about it is stored. The node refuses to start unless the
// config holds exactly 21,000,000 TSC (checkDistroSchedule, D-19).
var DistroMaxSupply = math.NewIntWithDecimal(21_000_000, 18)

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

// DistroConfig is TSC's coded distro config, the same on every chain, every
// value written out here rather than taken from the module's DefaultConfig,
// so a change to the module's defaults cannot change TSC
// (TestDistroConfigPin pins it). The values are the TSC design's (its
// Technical reference, section 3): the module's defaults, except the reward
// denomination, the extension maximums of 7 days, 100 claims per MsgClaim
// (larger batches for the claim service), 1 finalization per type per
// block (one date of each type per block, even in a backlog) and the voter
// groups (DistroVoterGroups), and the maximum supply, 21,000,000 TSC
// (DistroMaxSupply). Nothing is pruned: votes, vote counters and claim
// chunks are all kept (the module's defaults). pruning.max_records_per_block
// is still to decide in the design (the module's Q-54) and keeps the
// module's default, 500.
//
// There is no supply setting besides the maximum: the module checks every
// paying claim's aTSC supply against the schedule's total through the day
// before, with nothing added (the module's D-164), on every chain. A chain
// whose supply is above that total has its paying claims refused
// (ErrSupplyExceedsSchedule) until the schedule catches up.
//
// Both fee exemptions are off (the TSC design's Technical reference,
// section 3): claims, and authorizing and revoking voting agents, pay the
// normal fee. The fee-exemption gate is built from these values
// (feeExemptRegistrations), and the module refuses to start when the two
// differ.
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
			MaxChallengeSummaryBytes: 512,
			MaxEvidenceSummaryBytes:  1024,
			// Every evidence entry of a challenge, the one given at filing
			// included.
			MaxEvidenceEntries: 10,
			// A ruling's resolution summary.
			MaxResolutionSummaryBytes: 512,
			MaxImplementationIdBytes:  32,
			MaxUriBytes:               256,
			// Up to 2^32 (about 4.3 billion) leaves per distribution.
			MaxProofDepth: 32,
			// Larger claim batches, for the claim service.
			MaxClaimsPerMsg: 100,
			// Reward type ids longer than 32 bytes are refused (the
			// module's FB-4 and its default): every TSC id fits, and a
			// leaf carries each as its text in one 32-byte word.
			AllowLongRewardTypeIds: false,
		},
		Performance: distrotypes.PerformanceConfig{
			// One date of each type per block, even in a backlog.
			MaxFinalizationsPerBlock: 1,
		},
		// Nothing is pruned (the module's defaults): votes, vote counters
		// and claim chunks are kept after a date is finalized or closed.
		// The interval and the most records a block prunes are the module's
		// defaults; max_records_per_block is to decide in the design (the
		// module's Q-54).
		Pruning: distrotypes.PruningConfig{
			Votes:              false,
			VoteCounters:       false,
			ClaimChunks:        false,
			Interval:           10,
			MaxRecordsPerBlock: 500,
		},
		// The maximum supply, the same on every chain.
		Supply: distrotypes.SupplyConfig{MaxSupply: DistroMaxSupply},
		Voting: distrotypes.VotingConfig{Groups: DistroVoterGroups()},
		// Claims and voting-agent messages pay the normal fee.
		FeeExemptions: distrotypes.FeeExemptionsConfig{SelfClaims: false, VotingAgentMessages: false},
	}
}

// DistroVoterGroups is TSC's voter groups, part of its coded config: a
// change to a group, a threshold, a license weight or the cap takes a
// software upgrade (the module's D-176 and D-178). The module has no
// default groups, so all four are defined here, enabled or not (the
// module's D-202). At launch the validators and the trusted operators vote
// (TSC design decision D-10): a date is approved only when both groups'
// thresholds are met. The thresholds are TSC design decisions D-11 (51% of
// validator power) and D-25 (51% of the trusted operators). The license and
// stakeholder groups are disabled, so their thresholds are 0 (the module's
// D-156), and a disabled license group has nothing else set: no weights and
// a cap of 0 (D-202). D-6 and D-7 hold the weights (a Trust license 1, a
// Nano license 0.05) and the cap (200 per holder) for when an upgrade
// enables the license group.
//
// No trusted operator is set in code or by the upgrade, on any chain. The
// operators are added by MsgAddTrustedOperators after the upgrade; their
// addresses are deliberately kept out of this repository (the owner's
// decision, 2026-12-09). Until they are added, the trusted operator group,
// enabled with no operators, approves no root.
func DistroVoterGroups() distrotypes.VoterGroups {
	return distrotypes.VoterGroups{
		// Disabled at launch (D-10), with no weights and no cap (D-202).
		License: &distrotypes.LicenseVoterGroup{
			Enabled:            false,
			Threshold:          math.LegacyZeroDec(),
			Weights:            nil,
			MaxWeightPerHolder: math.LegacyZeroDec(),
		},
		// 51% of bonded voting power (D-11). Every bonded validator counts
		// in the total, voting or not.
		Validator: &distrotypes.VoterGroup{Enabled: true, Threshold: math.LegacyMustNewDecFromStr("0.51")},
		// Disabled at launch (D-10).
		Stakeholder: &distrotypes.VoterGroup{Enabled: false, Threshold: math.LegacyZeroDec()},
		// 51% of the current trusted operators (D-25): with five operators,
		// three must vote for the root.
		TrustedOperator: &distrotypes.VoterGroup{Enabled: true, Threshold: math.LegacyMustNewDecFromStr("0.51")},
	}
}

// DistroAlgorithm is the number of TSC's one algorithm, algorithm 2 (the TSC
// design's Technical reference, sections 4 and 5, and its Distributor App's
// Algorithm 2). There is no algorithm 1 in TSC's code: it was the same
// without Nano nodes, and the module only handles dates from the first date.
const DistroAlgorithm uint32 = 2

// DistroAlgorithms is TSC's algorithms in code, which the app passes the
// distro keeper (the module's D-190, D-191, D-192): algorithm 2 alone,
// effective from firstDay, the chain's first date (distroFirstDay:
// 2027-01-01 on mainnet). It lists both distribution types, so both start on
// firstDay and neither has a last date:
//   - network, for node rewards: network.node.trust, with no attribute, and
//     network.node.nano, with one optional date attribute, hold_start_date
//     (DistroNanoHoldStartDateField): the licenses' start date while the
//     reward is held, no value once that date is released for the operator;
//   - staking, for validator and delegator rewards: staking.validator,
//     staking.delegator and staking.extended.delegator, with no attribute.
//
// Types and reward types are only an ID (D-195). The only claim check is
// TSC's own for Nano holds and wallet holds (x/tscdistro), which the app
// passes the distro keeper. Its precision is emission's, which the limit rules
// (DistroLimitRules) and the summary check (DistroSummaryCheck) apply, and
// each date's tree format version is in code (DistroTreeFormats). Once a date has been voted under an algorithm, the
// algorithm must not change: a change takes a new algorithm, with a later
// number and effective date, added here beside this one, which stays while
// any distribution under it is not closed; a type a later algorithm leaves
// out can never return (D-193). TestDistroNetworkCheck compares the
// algorithms with a copy written out in the test.
func DistroAlgorithms(firstDay uint32) []distrotypes.Algorithm {
	rt := func(id string) distrotypes.AlgorithmRewardType {
		return distrotypes.AlgorithmRewardType{Id: id}
	}
	nano := distrotypes.AlgorithmRewardType{
		Id: DistroRewardNodeNano,
		AttributeFields: []distrotypes.AttributeField{
			{Name: DistroNanoHoldStartDateField, Kind: distrotypes.AttributeKind_ATTRIBUTE_KIND_DATE, Optional: true},
		},
	}
	return []distrotypes.Algorithm{{
		Number:       DistroAlgorithm,
		EffectiveDay: firstDay,
		DistributionTypes: []distrotypes.AlgorithmDistributionType{
			{Id: DistroTypeNetwork, RewardTypes: []distrotypes.AlgorithmRewardType{
				rt(DistroRewardNodeTrust),
				nano,
			}},
			{Id: DistroTypeStaking, RewardTypes: []distrotypes.AlgorithmRewardType{
				rt(DistroRewardStakingValidator),
				rt(DistroRewardStakingDelegator),
				rt(DistroRewardStakingExtendedDelegator),
			}},
		},
	}}
}

// DistroTreeFormats is TSC's list of SDK Tree Format versions (the module's
// D-173): version 1 from firstDay, the chain's first date (distroFirstDay),
// and the only version the module supports today. The list starts on the
// first date the module handles, as the keeper requires. Which version a
// date uses is in TSC's code and changes only with a software upgrade, which
// adds an entry with a later effective date and never removes one; an
// upgrade that schedules a new version should start it far enough ahead for
// operators to update their apps.
func DistroTreeFormats(firstDay uint32) distrotypes.TreeFormats {
	return distrotypes.TreeFormats{{Number: 1, EffectiveDay: firstDay}}
}

// distroConsensusVersionOffset is added to the distro module's own
// consensus version (1) in the version it reports, so TSC's distro reports
// 3. The removed distro module is stored at version 2 on mainnet (its v4.2
// migration), and the stored number must not go down when the new module
// replaces it under the same name (the TSC design's Technical reference,
// section 7, step 4). The module registers its own later migrations with
// the same offset, so a migration of its versions 1 to 2 runs here as 3 to
// 4. It must stay 2 in every later release.
const distroConsensusVersionOffset distro.ConsensusVersionOffset = 2

// distroConfig, distroAlgorithms, distroLimits and distroSummary are what
// the app builds the distro keeper from: DistroConfig, DistroAlgorithms,
// DistroLimitRules and DistroSummaryCheck, which a test may replace (the vote
// measurement, distro_vote_measure_test.go; the start-up check,
// distro_schedule_test.go) for the apps it builds after.
var (
	distroConfig     = DistroConfig
	distroAlgorithms = DistroAlgorithms
	distroLimits     = func() distrotypes.LimitRules { return DistroLimitRules }
	distroSummary    = func() distrotypes.SummaryCheck { return DistroSummaryCheck }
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
			// The minimum voting time after a date ends (D-22).
			VotingPeriod:  4 * time.Hour,
			MinInterval:   12 * time.Hour,
			TallyInterval: 60 * time.Minute,
		},
		Finalization: distrotypes.FinalizationParams{
			// The challenge period after approval (D-5).
			ChallengePeriod: 48 * time.Hour,
			MinInterval:     12 * time.Hour,
			// A date finalizes no earlier than 72 hours after it ends
			// (D-23): one approved within 24 hours of ending finalizes 72
			// hours after it ends, one approved later 48 hours after its
			// approval.
			MinChallengeWindow: 72 * time.Hour,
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
				MaxPerOperator: 5,
				// Counts only zero-fee changes; TSC charges the normal fee
				// for voting agent messages, so it has no effect while it
				// does (the TSC design's Technical reference, section 2).
				MaxChangesPerDay: 5,
				MaxVotesPerRound: 5,
			},
			// The voter groups are coded config, not params
			// (DistroVoterGroups).
		},
	}
}

// DistroGenesis is TSC's distro genesis: the module's default genesis with
// TSC's parameters, on every chain. It holds no algorithm: TSC's algorithms
// are in code (DistroAlgorithms), and nothing about them is stored. Nor does
// it hold a supply cap or the reward coin's decimals: the maximum supply is
// coded config (DistroMaxSupply), and the schedule's amounts, in aTSC, are
// checked against amounts written out in the network test
// (TestDistroNetworkCheck). It is the
// default genesis of a new chain and the genesis the v4.3 upgrade starts the
// module from.
func DistroGenesis() *distrotypes.GenesisState {
	gs := distrotypes.DefaultGenesis()
	gs.Params = distroGenesisParams()
	return gs
}

// distroModuleBasic is the distro module as the basic manager holds it, with
// DistroGenesis as its default genesis: the module's own default carries the
// module's default parameters, so `tscd init` and anything else that asks
// the basic manager for a default gets TSC's parameters (DistroParams)
// instead. It embeds the app's distro module, so it reports the same
// consensus version (distroConsensusVersionOffset).
//
// What `tscd init` writes is the same on every day and for every chain: it
// holds no algorithm and no type state. The real app takes its algorithm's
// effective date, the types' first date, from distroFirstDay (for a chain
// not in distroNetworks, the day of its genesis time).
//
// checkTypes is whether ValidateGenesis checks a genesis against the app's
// coded types (ValidateWithTypes, which InitGenesis also runs). It is off for
// the throwaway app the CLI builds (ChainApp.distroChainKnown), whose types
// start on today's fallback date rather than the chain's: `tscd genesis
// validate-genesis` then checks the distro genesis on its own
// (GenesisState.Validate) and leaves the check against the types to
// InitChain, which the real app, built for the genesis's chain, always runs.
// The module's GenesisState.Validate knows only the module's own actions,
// so a grant of one of TSC's network actions (DistroNetworkActions) is
// checked here, against TSC's list, and the rest of the genesis on its own.
type distroModuleBasic struct {
	*distro.AppModule
	checkTypes bool
}

// DefaultGenesis returns DistroGenesis.
func (m distroModuleBasic) DefaultGenesis(cdc codec.JSONCodec) json.RawMessage {
	return cdc.MustMarshalJSON(DistroGenesis())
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
	// Every grant's form (canonical grantee, no duplicate), then TSC's own
	// actions, which take no scope, as no action of the module does; the
	// module checks the other grants.
	if err := accesstypes.ValidateGrants(gs.Grants); err != nil {
		return fmt.Errorf("distro genesis validation: %w", err)
	}
	network := make(map[string]bool)
	for _, a := range DistroNetworkActions() {
		network[a.Name] = true
	}
	own := make([]accesstypes.Grant, 0, len(gs.Grants))
	for _, g := range gs.Grants {
		if !network[g.Action] {
			own = append(own, g)
			continue
		}
		if g.Scope != "" {
			return fmt.Errorf("distro genesis validation: grant of %q to %s has the scope %q: the module's actions take no scope", g.Action, g.Grantee, g.Scope)
		}
	}
	gs.Grants = own
	if err := gs.Validate(); err != nil {
		return fmt.Errorf("distro genesis validation: %w", err)
	}
	return nil
}

// DistroNetworkActions is TSC's own distro actions, which the app passes the
// distro keeper (the module's D-182). Like every action of the module they
// take no scope:
// tsc.rewards.nano.release, which a MsgReleaseNanoRewards signer must hold
// (D-18), and tsc.rewards.wallet.hold and tsc.rewards.wallet.release, which
// a MsgHoldWallets or a MsgReleaseWallets signer must hold (D-26). The
// distro owner grants them like the module's own actions.
func DistroNetworkActions() []distrotypes.NetworkAction {
	return []distrotypes.NetworkAction{
		{Name: tscdistrotypes.ActionRelease},
		{Name: tscdistrotypes.ActionWalletHold},
		{Name: tscdistrotypes.ActionWalletRelease},
	}
}
