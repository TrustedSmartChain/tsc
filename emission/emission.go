// Package emission is TSC's emission schedule, its precision for each day,
// the allocations of the two distribution types and the limits within
// Staking (the TSC design's Technical reference, section 5). TSC's chain and
// TSC's Distributor App both use it, so the limits the chain enforces and the
// amounts the app works out are calculated the same way.
//
// Every amount is a whole number of aTSC (1 TSC = 10^18 aTSC). A day is a
// Unix day number: the number of days since 1970-01-01 UTC.
//
// The package uses the standard library only, reads no state and keeps no
// mutable state: every answer depends on its arguments alone, and every
// *big.Int it returns is new, so a caller can change it freely.
//
// Cycles are counted from 0 here: cycle 0 (2025-03-29 to 2029-03-28) is the
// design's cycle 1.
package emission

import (
	"errors"
	"fmt"
	"math/big"
	"sort"
	"time"
)

// StartDay is the first day of the schedule, 2025-03-29 (Unix day 20,176).
// Every day before it has no emission.
const StartDay uint32 = 20176

// The distribution types: each day's schedule amount is split between them.
const (
	DistributionTypeNetwork = "network"
	DistributionTypeStaking = "staking"
)

// The reward types of each distribution type.
const (
	RewardTypeNetworkNodeTrust         = "network.node.trust"
	RewardTypeNetworkNodeNano          = "network.node.nano"
	RewardTypeStakingValidator         = "staking.validator"
	RewardTypeStakingDelegator         = "staking.delegator"
	RewardTypeStakingExtendedDelegator = "staking.extended.delegator"
)

// The errors this package returns. Each is wrapped with the value at fault,
// so callers test for them with errors.Is.
var (
	// ErrUnknownDistributionType is a distribution type other than network
	// and staking.
	ErrUnknownDistributionType = errors.New("unknown distribution type")
	// ErrUnknownRewardType is a reward type that does not belong to the
	// distribution type it is given with.
	ErrUnknownRewardType = errors.New("unknown reward type")
	// ErrInvalidTotal is a reward type's total that is missing (nil) or
	// negative.
	ErrInvalidTotal = errors.New("invalid reward type total")
)

// The schedule's fixed values (TSC design D-3; TSC Node Apps D-25).
const (
	// startYear, startMonth and startDayOfMonth are StartDay as a date. Every
	// cycle starts on this month and day.
	startYear       = 2025
	startMonth      = time.March
	startDayOfMonth = 29

	// cycleYears is the length of a cycle in calendar years.
	cycleYears = 4

	// firstCycleTSC is cycle 0's total in whole TSC; each later cycle's
	// total is exactly half the one before.
	firstCycleTSC = 10_500_000

	// baseDecimals is the number of decimal places of aTSC in a TSC.
	baseDecimals = 18

	// The precision, in decimal places of TSC: firstPrecision in cycles 0
	// to precisionEvery-1, then one more at the start of every
	// precisionEvery-th cycle, up to maxPrecision (8 in cycles 0 to 2, 9 in
	// cycles 3 to 5, ..., 18 from cycle 30 on).
	firstPrecision = 8
	precisionEvery = 3
	maxPrecision   = 18

	// maxCycles bounds the search for the first cycle with no emission when
	// the package loads. The schedule reaches 0 near cycle 73; reaching this
	// bound is a bug and stops the program at start-up.
	maxCycles = 256
)

// cycle is one emitting cycle of the schedule.
type cycle struct {
	start     uint32   // the cycle's first day
	days      uint32   // its number of days: 1,461, or 1,460 with no leap day
	precision uint32   // the decimal places its amounts are truncated to
	amount    *big.Int // its amount for each day, in aTSC; never handed out
}

// end is the cycle's last day.
func (c cycle) end() uint32 { return c.start + c.days - 1 }

// The values built once when the package loads and never changed or handed
// out.
var (
	// units[p] is 10^(18-p) aTSC: the smallest amount at precision p.
	units = buildUnits()
	// cycles holds every cycle with emission, in order from cycle 0. Every
	// day after the last one's end has no emission.
	cycles = buildCycles()
	// lastDay is the last day with emission.
	lastDay = cycles[len(cycles)-1].end()
)

// buildUnits returns 10^(18-p) for each precision p from 0 to 18.
func buildUnits() [baseDecimals + 1]*big.Int {
	var u [baseDecimals + 1]*big.Int
	for p := range u {
		u[p] = new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(baseDecimals-p)), nil)
	}
	return u
}

// buildCycles works out every cycle up to the first whose daily amount,
// truncated, is 0. It panics if the schedule does not reach 0 within
// maxCycles cycles or if the precision has not reached maxPrecision by then,
// since PrecisionForDay relies on that for later days; both are bugs that
// stop every node and every test at start-up.
func buildCycles() []cycle {
	firstCycle := new(big.Int).Mul(big.NewInt(firstCycleTSC), new(big.Int).Exp(big.NewInt(10), big.NewInt(baseDecimals), nil))
	var out []cycle
	for n := uint32(0); n < maxCycles; n++ {
		start, next := cycleStartDay(n), cycleStartDay(n+1)
		days := next - start
		p := precisionForCycle(n)
		// The day's amount is cycle 0's total / 2^n / days, floored to a
		// whole multiple of units[p]: floor(total / (2^n x days x unit)) x
		// unit. The cycle's total is never rounded on its own.
		den := new(big.Int).Lsh(big.NewInt(int64(days)), uint(n))
		den.Mul(den, units[p])
		amount := new(big.Int).Quo(firstCycle, den)
		amount.Mul(amount, units[p])
		if amount.Sign() == 0 {
			if precisionForCycle(n) != maxPrecision {
				panic(fmt.Sprintf("emission: the schedule ends in cycle %d, before the precision reaches %d", n, maxPrecision))
			}
			return out
		}
		out = append(out, cycle{start: start, days: days, precision: p, amount: amount})
	}
	panic(fmt.Sprintf("emission: the schedule does not reach 0 within %d cycles", maxCycles))
}

// cycleStartDay is the first day of cycle n: 29 March of 2025 + 4n, as a
// Unix day, worked out in UTC so the machine's time zone never matters. It
// is called only when the package loads, for cycles whose start fits a
// uint32.
func cycleStartDay(n uint32) uint32 {
	t := time.Date(startYear+cycleYears*int(n), startMonth, startDayOfMonth, 0, 0, 0, 0, time.UTC)
	return uint32(t.Unix() / 86400)
}

// precisionForCycle is the precision of cycle n.
func precisionForCycle(n uint32) uint32 {
	p := firstPrecision + n/precisionEvery
	if p > maxPrecision {
		return maxPrecision
	}
	return p
}

// cycleOf returns the emitting cycle day falls in, and false for a day
// before StartDay or after lastDay.
func cycleOf(day uint32) (cycle, bool) {
	if day < StartDay || day > lastDay {
		return cycle{}, false
	}
	// The first cycle that ends on or after day; one always exists, since
	// day <= lastDay, and it starts on or before day, since the cycles
	// follow each other with no gap from StartDay.
	i := sort.Search(len(cycles), func(i int) bool { return cycles[i].end() >= day })
	return cycles[i], true
}

// PrecisionForDay is the number of decimal places of TSC that every amount
// for day is truncated to: 8 in cycles 0 to 2, one more every 3 cycles, up
// to 18. A day before StartDay takes cycle 0's precision, 8; a day after the
// schedule has ended takes 18. It never fails.
func PrecisionForDay(day uint32) uint32 {
	if c, ok := cycleOf(day); ok {
		return c.precision
	}
	if day < StartDay {
		return firstPrecision
	}
	return maxPrecision // checked when the package loads (buildCycles)
}

// AllocationForDay is the schedule's amount for day, every distribution type
// together, in aTSC: the cycle's total divided by its number of days,
// truncated to the day's precision. It is 0 before StartDay and after the
// last day with emission (2317-03-28).
func AllocationForDay(day uint32) *big.Int {
	c, ok := cycleOf(day)
	if !ok {
		return new(big.Int)
	}
	return new(big.Int).Set(c.amount)
}

// AllocationThroughDay is the sum of AllocationForDay over every day from
// StartDay through day, inclusive, in aTSC; 0 before StartDay. It adds each
// cycle in one step (days x amount) and never loops over days, so it takes
// at most one step per emitting cycle for any day.
func AllocationThroughDay(day uint32) *big.Int {
	total := new(big.Int)
	for _, c := range cycles {
		if day < c.start {
			break
		}
		last := c.end()
		if day < last {
			last = day
		}
		n := new(big.Int).SetUint64(uint64(last-c.start) + 1)
		total.Add(total, n.Mul(n, c.amount))
	}
	return total
}

// DistributionTypeAllocationForDay is the most one distribution type can pay
// for day, in aTSC: 80% of AllocationForDay for network and 20% for staking,
// each truncated to the day's precision. It is 0 when the day has no
// emission. Any other distribution type is ErrUnknownDistributionType.
func DistributionTypeAllocationForDay(distributionType string, day uint32) (*big.Int, error) {
	switch distributionType {
	case DistributionTypeNetwork:
		return shareOf(AllocationForDay(day), 80, 100, PrecisionForDay(day)), nil
	case DistributionTypeStaking:
		return shareOf(AllocationForDay(day), 20, 100, PrecisionForDay(day)), nil
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnknownDistributionType, distributionType)
	}
}

// StakingLimits are the limits within the staking allocation for one day, in
// aTSC (TSC design D-20, D-21).
type StakingLimits struct {
	// Standard is the most staking.validator and staking.delegator together
	// can pay: half of the staking allocation.
	Standard *big.Int
	// Extended is the most staking.extended.delegator can pay: half of the
	// staking allocation.
	Extended *big.Int
	// Validators is the most staking.validator can pay: 4% of Standard.
	Validators *big.Int
}

// StakingLimitsForDay is the limits within Staking for day, each truncated to
// the day's precision. All are 0 when the day has no emission.
func StakingLimitsForDay(day uint32) StakingLimits {
	p := PrecisionForDay(day)
	staking := shareOf(AllocationForDay(day), 20, 100, p)
	standard := shareOf(staking, 1, 2, p)
	return StakingLimits{
		Standard:   standard,
		Extended:   shareOf(staking, 1, 2, p),
		Validators: shareOf(standard, 4, 100, p),
	}
}

// shareOf is amount x num / den, floored to a whole multiple of the smallest
// amount at precision p, as a new value. amount is never negative here.
func shareOf(amount *big.Int, num, den int64, p uint32) *big.Int {
	v := new(big.Int).Mul(amount, big.NewInt(num))
	v.Quo(v, new(big.Int).Mul(big.NewInt(den), units[p]))
	return v.Mul(v, units[p])
}
