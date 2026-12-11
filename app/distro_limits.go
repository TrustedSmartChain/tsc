package app

import (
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
// decimals). Through 2029-03-28 (cycle 1, 1,461 days) the daily amount is
// the same as a fixed 1,461-day cycle's: 7,186.85831622 TSC at precision 8.
var distroSchedule = limits.Schedule{
	OriginDay:        DistroOriginDay,
	CycleAmount:      math.NewIntWithDecimal(10_500_000, 18),
	CycleYears:       DistroCycleYears,
	DecayNumerator:   1,
	DecayDenominator: 2,
}

// DistroLimitRules is TSC's emission limits, which the distro module reads
// from code each time it checks a vote, an approving tally or a
// finalization; nothing about them is stored. Both types share
// distroSchedule: network takes 0.80 of each day's amount and staking 0.20.
// Staking's reward types are limited in two halves of its allocation:
// "standard" over staking.validator and staking.delegator, and "extended"
// over staking.extended.delegator.
//
// The rules are written in 18 decimals, which must equal the genesis
// emission setting base_decimals (DistroGenesis sets it). The 8-decimal
// truncation of the daily figures is not here: it is the precision of the
// algorithm version in effect for the date (version 1, precision 8), which
// the module applies to each amount the rules give.
//
// Plain limits.Rules gives the same limits under every algorithm version. A
// change of limits with a later algorithm version takes limits.Versioned.
var DistroLimitRules = limits.Rules{
	BaseDecimals: 18,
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
