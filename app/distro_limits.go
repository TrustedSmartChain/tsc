package app

import (
	"fmt"

	"cosmossdk.io/math"

	"github.com/nodelabs-sdk/nodelabs/x/distro/limits"
	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"
)

// DistroOriginDay is the day TSC's emission schedule starts from,
// 2025-03-29 (Unix day 20,176). The removed distro module's
// distribution_start_date held the same date on mainnet; testnet's held
// 2025-07-22. The v4.3 upgrade refuses a chain whose stored start date is
// not its network's (distroOldStartDay).
const DistroOriginDay uint32 = 20176

// DistroCycleYears is the length of one emission cycle in calendar years:
// four, from March 29 (TSC design decision D-3). A cycle has 1,461 days
// with a leap day and 1,460 without; the first of 1,460 days is 2097-03-29
// to 2101-03-28, since 2100 is not a leap year. The removed module's
// months_in_halving_period held 48.
const DistroCycleYears uint32 = 4

// distroSchedule is TSC's emission schedule: 10,500,000 TSC over the first
// four-calendar-year cycle from DistroOriginDay, halving each cycle, each
// cycle's amount divided by its own number of days (D-3), in aTSC (18
// decimals). It is the one schedule of the TSC design (the Distributor App's
// Algorithm version 2, section 3): cycle c emits trunc(21,000,000 TSC / 2^c),
// the cycle's amount here halved c - 1 times. Through 2029-03-28 (cycle 1,
// 1,461 days) the daily amount is 7,186.85831622 TSC at precision 8.
var distroSchedule = limits.Schedule{
	OriginDay:        DistroOriginDay,
	CycleAmount:      math.NewIntWithDecimal(10_500_000, 18),
	CycleYears:       DistroCycleYears,
	DecayNumerator:   1,
	DecayDenominator: 2,
}

// The precision of TSC's amounts by cycle (TSC Node Apps D-25, the Distro
// Module's D-170): DistroPrecisionFirst decimal places in cycles 1 to
// DistroPrecisionEvery, then one more at the start of every
// DistroPrecisionEvery-th cycle after, up to DistroPrecisionMax: 8 in
// cycles 1 to 3 (to 2037-03-28), 9 in cycles 4 to 6, and so on, 18 from
// cycle 31 on. At 8 every amount is a whole multiple of 10^10 aTSC.
const (
	DistroPrecisionFirst uint32 = 8
	DistroPrecisionEvery uint32 = 3
	DistroPrecisionMax   uint32 = 18
)

// distroPrecision is TSC's precision steps (limits.PrecisionByCycles on
// distroSchedule). The chain records no precision: it is the network's
// code, read with the limit rules for each date.
var distroPrecision = mustDistroPrecision(limits.PrecisionByCycles(distroSchedule, DistroPrecisionFirst, DistroPrecisionEvery, DistroPrecisionMax))

// mustDistroPrecision panics on an error building the precision steps: they
// are fixed code, so an error is a bug the first test run finds, and no node
// can start with it.
func mustDistroPrecision(steps []limits.PrecisionStep, err error) []limits.PrecisionStep {
	if err != nil {
		panic(fmt.Sprintf("TSC's distro precision steps: %s", err))
	}
	return steps
}

// DistroLimitRules is TSC's emission limits, which the distro module reads
// from code each time it checks a vote, an approving tally, a finalization
// or a claim; nothing about them is stored.
//
//   - Emission is distroSchedule, the network's whole schedule, every type
//     together: the module checks each date's allocations together against
//     ScheduledEmission at finalization (D-165), and a paying claim against
//     ScheduledEmissionThrough, and the supply against it where the supply
//     check is on (D-164, D-166). The v4.3 upgrade's last mint of the
//     removed module's schedule is ScheduledEmissionThrough the day before
//     the first date, so the two start from one total
//     (mintRemovedDistroRemainder).
//   - Precision is distroPrecision: every amount, the day's schedule amount
//     and each share after it, is truncated to the precision of its date.
//   - Both types share distroSchedule: network takes 0.80 of each day's
//     amount and staking 0.20. Staking's reward types are limited in two
//     halves of its allocation: "standard" over staking.validator and
//     staking.delegator, and "extended" over staking.extended.delegator.
//
// The rules are written in 18 decimals, which must equal the genesis
// emission setting base_decimals (DistroGenesis sets it).
//
// Plain limits.Rules gives the same limits under every algorithm version. A
// change of limits with a later algorithm version takes limits.Versioned.
var DistroLimitRules = limits.Rules{
	BaseDecimals: 18,
	Precision:    distroPrecision,
	Emission:     distroSchedule,
	Types: map[string][]limits.Rule{
		DistroTypeNetwork: {{
			FromDay: DistroOriginDay, Base: distroSchedule,
			Shares: []math.LegacyDec{math.LegacyMustNewDecFromStr("0.80")},
		}},
		DistroTypeStaking: {{
			FromDay: DistroOriginDay, Base: distroSchedule,
			Shares: []math.LegacyDec{math.LegacyMustNewDecFromStr("0.20")},
			RewardTypeLimits: []distrotypes.RewardTypeLimit{
				{ID: "standard", Share: math.LegacyMustNewDecFromStr("0.50"),
					RewardTypes: []string{DistroRewardStakingValidator, DistroRewardStakingDelegator}},
				{ID: "extended", Share: math.LegacyMustNewDecFromStr("0.50"),
					RewardTypes: []string{DistroRewardStakingExtendedDelegator}},
			},
		}},
	},
}
