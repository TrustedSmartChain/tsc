package app

import (
	"context"
	"errors"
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
// Algorithm 2, section 3): cycle c emits trunc(21,000,000 TSC / 2^c),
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
// The rules are written in 18 decimals, the reward coin's (1 TSC = 10^18
// aTSC). The chain records no decimals and nothing on chain checks them: the
// network test (TestDistroNetworkCheck) states the reward coin's decimals and
// the module's network check refuses rules written for others.
//
// Plain limits.Rules gives the same limits under every algorithm, so the app
// gives the keeper these rules under TSC's algorithm only (DistroLimits).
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

// DistroLimits is TSC's LimitRules implementation, the one the app passes
// the distro keeper (the TSC design's Technical reference, section 5):
// DistroLimitRules under algorithm 2 (DistroAlgorithm) alone. It reads no
// state, and answers any algorithm it does not know with
// ErrUnsupportedAlgorithm (limits.Versioned). The schedule belongs to the
// network, not to an algorithm: ScheduledEmission and
// ScheduledEmissionThrough are DistroLimitRules' whatever the algorithm.
// A later algorithm whose limits change adds its own entry here.
func DistroLimits() limits.Versioned {
	return limits.Versioned{DistroAlgorithm: DistroLimitRules}
}

// The start-up check of TSC's schedule and maximum supply (TSC design
// decision D-19; the TSC design's Technical reference, section 5). The
// expected amounts are written out as decimal numbers, in aTSC, never
// worked out from the schedule's constants, so one mistake cannot change
// both sides. They come from the formula of the Distributor App's
// Algorithm 2, section 3. A release that changes the schedule has to change
// them in the same release.
//
//   - 2027-01-01: the distro module's first date on mainnet;
//   - 2029-03-29: the first halving;
//   - 2097-03-29: a cycle with no leap day, at 14 decimal places;
//   - 2317-03-29: the first date with no emission, and the total of the
//     whole schedule.
var distroScheduleExpected = mustDistroScheduleExpected([]struct{ date, emission, through string }{
	{"2027-01-01", "7186858316220000000000", "4628336755645680000000000"},
	{"2029-03-29", "3593429158110000000000", "10503593429155530000000000"},
	{"2097-03-29", "27434466636340000", "20999919918776101417840000"},
	{"2317-03-29", "0", "20999999999984212890573117"},
})

// distroMaxSupplyExpected is the maximum supply the node requires in its
// distro config: 21,000,000 TSC in aTSC, written out.
var distroMaxSupplyExpected = mustDistroAmount("21000000000000000000000000")

// distroScheduleDate is one date of the start-up check with its expected
// ScheduledEmission and ScheduledEmissionThrough.
type distroScheduleDate struct {
	day               uint32
	emission, through math.Int
}

// mustDistroScheduleExpected parses the expected values once, when the
// package loads; a value that cannot be read is a bug that stops every node
// and every test.
func mustDistroScheduleExpected(rows []struct{ date, emission, through string }) []distroScheduleDate {
	out := make([]distroScheduleDate, len(rows))
	for i, r := range rows {
		day, err := distrotypes.DayFromDate(r.date)
		if err != nil {
			panic(fmt.Sprintf("TSC's expected distro schedule: date %q: %s", r.date, err))
		}
		out[i] = distroScheduleDate{day: day, emission: mustDistroAmount(r.emission), through: mustDistroAmount(r.through)}
	}
	return out
}

// mustDistroAmount parses a plain non-negative whole number of aTSC.
func mustDistroAmount(s string) math.Int {
	v, ok := math.NewIntFromString(s)
	if !ok || v.IsNegative() || v.String() != s {
		panic(fmt.Sprintf("TSC's expected distro amounts: %q is not a plain non-negative whole number", s))
	}
	return v
}

// checkDistroSchedule is the start-up check of TSC design decision D-19:
// rules' ScheduledEmission and ScheduledEmissionThrough, the calls the
// distro module makes at finalization and at a claim, must give exactly
// the expected amounts on each date of distroScheduleExpected, and cfg's
// supply.max_supply must be exactly 21,000,000 TSC. The app runs it when it
// is built, beside its check of the limit rules, and refuses to start on
// any difference; the error names every date and value that differs, with
// the expected amount and the actual one. It depends only on code, never on
// state or the chain ID, so every node gets the same answer.
func checkDistroSchedule(rules distrotypes.LimitRules, cfg distrotypes.Config) error {
	if rules == nil {
		return errors.New("TSC's distro schedule check: no limit rules")
	}
	ctx := context.Background()
	var errs []error
	for _, e := range distroScheduleExpected {
		date := distrotypes.DateFromDay(e.day)
		got, err := rules.ScheduledEmission(ctx, e.day)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("ScheduledEmission on %s: expected %saTSC, got an error: %w", date, e.emission, err))
		case got.IsNil() || !got.Equal(e.emission):
			errs = append(errs, fmt.Errorf("ScheduledEmission on %s: expected %saTSC, got %s", date, e.emission, distroAmountText(got)))
		}
		got, err = rules.ScheduledEmissionThrough(ctx, e.day)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("ScheduledEmissionThrough on %s: expected %saTSC, got an error: %w", date, e.through, err))
		case got.IsNil() || !got.Equal(e.through):
			errs = append(errs, fmt.Errorf("ScheduledEmissionThrough on %s: expected %saTSC, got %s", date, e.through, distroAmountText(got)))
		}
	}
	if max := cfg.Supply.MaxSupply; max.IsNil() || !max.Equal(distroMaxSupplyExpected) {
		errs = append(errs, fmt.Errorf("supply.max_supply: expected %saTSC, got %s", distroMaxSupplyExpected, distroAmountText(max)))
	}
	if len(errs) > 0 {
		return fmt.Errorf("TSC's distro schedule or maximum supply differs from the values fixed in code (D-19): %w", errors.Join(errs...))
	}
	return nil
}

// distroAmountText is v in aTSC for an error message, or "no amount" when it
// is not set.
func distroAmountText(v math.Int) string {
	if v.IsNil() {
		return "no amount"
	}
	return v.String() + "aTSC"
}
