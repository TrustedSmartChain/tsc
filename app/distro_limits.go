package app

import (
	"errors"
	"fmt"
	"math/big"

	"cosmossdk.io/math"

	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"

	"github.com/TrustedSmartChain/tsc/v4/emission"
)

// TSC's emission schedule, limit rules and summary check (the TSC design's
// Technical reference, section 5; the module's D-197 to D-199). The schedule,
// its precision for each date and the limits within Staking are TSC's shared
// package emission, which TSC's Distributor App uses too, so the limits the
// chain enforces and the amounts the app works out are calculated the same
// way. This file only adapts emission to the distro module's interfaces: it
// holds no arithmetic of its own. Nothing about the limits is stored, and
// they read no state: the module reads a date's limits from them each time it
// checks a vote, an approving tally, a finalization or a paying claim, so a
// software upgrade that changes emission changes the limits of every date not
// yet finalized.

// DistroOriginDay is the day TSC's emission schedule starts from,
// 2025-03-29 (Unix day 20,176): emission.StartDay. The removed distro
// module's distribution_start_date held the same date on mainnet; testnet's
// held 2025-07-22. The v4.3 upgrade refuses a chain whose stored start date
// is not its network's (distroOldStartDay).
const DistroOriginDay uint32 = emission.StartDay

// distroLimitRules is TSC's distrotypes.LimitRules over emission. Every
// amount is in aTSC and already truncated to the date's precision.
type distroLimitRules struct{}

var _ distrotypes.LimitRules = distroLimitRules{}

// AllocationForDay implements distrotypes.LimitRules: the day's schedule
// amount, both types together (emission.AllocationForDay).
func (distroLimitRules) AllocationForDay(day uint32) (math.Int, error) {
	return math.NewIntFromBigInt(emission.AllocationForDay(day)), nil
}

// AllocationThroughDay implements distrotypes.LimitRules: the schedule's
// total from 2025-03-29 through day, 0 before it
// (emission.AllocationThroughDay, one step per cycle).
func (distroLimitRules) AllocationThroughDay(day uint32) (math.Int, error) {
	return math.NewIntFromBigInt(emission.AllocationThroughDay(day)), nil
}

// DistributionTypeAllocationForDay implements distrotypes.LimitRules:
// network 80% and staking 20% of the day's amount
// (emission.DistributionTypeAllocationForDay). Any other type is an error
// (emission.ErrUnknownDistributionType), which the module treats as limits
// it cannot read.
func (distroLimitRules) DistributionTypeAllocationForDay(distributionType string, day uint32) (math.Int, error) {
	v, err := emission.DistributionTypeAllocationForDay(distributionType, day)
	if err != nil {
		return math.Int{}, err
	}
	return math.NewIntFromBigInt(v), nil
}

// DistroLimitRules is TSC's limit rules, the ones the app gives the distro
// keeper (through distroLimits).
var DistroLimitRules distrotypes.LimitRules = distroLimitRules{}

// distroSummaryCheck is TSC's distrotypes.SummaryCheck over emission: the
// limits within Staking (TSC design decisions D-20 and D-21).
type distroSummaryCheck struct{}

var _ distrotypes.SummaryCheck = distroSummaryCheck{}

// Reasons implements distrotypes.SummaryCheck: emission.Reasons,
// tsc.staking.standard_over_limit, tsc.staking.extended_over_limit and
// tsc.staking.validator_over_limit.
func (distroSummaryCheck) Reasons() []string { return emission.Reasons() }

// CheckSummary implements distrotypes.SummaryCheck: emission.CheckSummary on
// the summary's reward-type totals as plain numbers. A reward type listed
// twice is an error, since the totals could not be given as one value each;
// the module validates every summary before the check, so it never sees one.
func (distroSummaryCheck) CheckSummary(distributionType string, day uint32, summary distrotypes.DistributionSummary) ([]string, error) {
	totals := make(map[string]*big.Int, len(summary.RewardTypeTotals))
	for _, t := range summary.RewardTypeTotals {
		if _, dup := totals[t.RewardType]; dup {
			return nil, fmt.Errorf("reward type %q is listed twice in the summary", t.RewardType)
		}
		totals[t.RewardType] = t.Amount.BigInt()
	}
	return emission.CheckSummary(distributionType, day, totals)
}

// DistroSummaryCheck is TSC's summary check, the one the app gives the
// distro keeper (through distroSummary).
var DistroSummaryCheck distrotypes.SummaryCheck = distroSummaryCheck{}

// The start-up check of TSC's schedule and maximum supply (TSC design
// decision D-19; the TSC design's Technical reference, section 5). The
// expected amounts are written out as decimal numbers, in aTSC, never worked
// out from the schedule's constants, so one mistake cannot change both
// sides. They come from the formula of the Distributor App's Algorithm 2,
// section 3. A release that changes the schedule has to change them in the
// same release.
//
//   - 2027-01-01: the distro module's first date on mainnet;
//   - 2029-03-28: the last day of the first cycle, its whole total less
//     truncation;
//   - 2029-03-29: the first halving;
//   - 2097-03-28: the last day of a cycle with a leap day, at 13 decimal
//     places;
//   - 2097-03-29: a cycle with no leap day, at 14 decimal places;
//   - 2317-03-28: the last date with emission, 1 aTSC;
//   - 2317-03-29: the first date with no emission, and the total of the
//     whole schedule.
var distroScheduleExpected = mustDistroScheduleExpected([]struct{ date, forDay, through string }{
	{"2027-01-01", "7186858316220000000000", "4628336755645680000000000"},
	{"2029-03-28", "7186858316220000000000", "10499999999997420000000000"},
	{"2029-03-29", "3593429158110000000000", "10503593429155530000000000"},
	{"2097-03-28", "54831377534600000", "20999919891341634781500000"},
	{"2097-03-29", "27434466636340000", "20999919918776101417840000"},
	{"2317-03-28", "1", "20999999999984212890573117"},
	{"2317-03-29", "0", "20999999999984212890573117"},
})

// distroMaxSupplyExpected is the maximum supply the node requires in its
// distro config: 21,000,000 TSC in aTSC, written out.
var distroMaxSupplyExpected = mustDistroAmount("21000000000000000000000000")

// distroScheduleDate is one date of the start-up check with its expected
// AllocationForDay and AllocationThroughDay.
type distroScheduleDate struct {
	day             uint32
	forDay, through math.Int
}

// mustDistroScheduleExpected parses the expected values once, when the
// package loads; a value that cannot be read is a bug that stops every node
// and every test.
func mustDistroScheduleExpected(rows []struct{ date, forDay, through string }) []distroScheduleDate {
	out := make([]distroScheduleDate, len(rows))
	for i, r := range rows {
		day, err := distrotypes.DayFromDate(r.date)
		if err != nil {
			panic(fmt.Sprintf("TSC's expected distro schedule: date %q: %s", r.date, err))
		}
		out[i] = distroScheduleDate{day: day, forDay: mustDistroAmount(r.forDay), through: mustDistroAmount(r.through)}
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
// rules' AllocationForDay and AllocationThroughDay, the calls the distro
// module makes at finalization and at a claim, must give exactly the expected
// amounts on each date of distroScheduleExpected, and cfg's
// supply.max_supply must be exactly 21,000,000 TSC. The app runs it when it
// is built and refuses to start on any difference; the error names every
// date and value that differs, with the expected amount and the actual one.
// It depends only on code, never on state or the chain ID, so every node gets
// the same answer.
func checkDistroSchedule(rules distrotypes.LimitRules, cfg distrotypes.Config) error {
	if rules == nil {
		return errors.New("TSC's distro schedule check: no limit rules")
	}
	var errs []error
	for _, e := range distroScheduleExpected {
		date := distrotypes.DateFromDay(e.day)
		got, err := rules.AllocationForDay(e.day)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("AllocationForDay on %s: expected %saTSC, got an error: %w", date, e.forDay, err))
		case got.IsNil() || !got.Equal(e.forDay):
			errs = append(errs, fmt.Errorf("AllocationForDay on %s: expected %saTSC, got %s", date, e.forDay, distroAmountText(got)))
		}
		got, err = rules.AllocationThroughDay(e.day)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("AllocationThroughDay on %s: expected %saTSC, got an error: %w", date, e.through, err))
		case got.IsNil() || !got.Equal(e.through):
			errs = append(errs, fmt.Errorf("AllocationThroughDay on %s: expected %saTSC, got %s", date, e.through, distroAmountText(got)))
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
