package legacydistro

import (
	"errors"
	"fmt"
	"time"

	"cosmossdk.io/math"
)

// The removed module's minting limit, ported from v4.2.0
// (x/distro/keeper/msg_server_mint.go and x/distro/types/params.go) so the
// v4.3 upgrade can mint what that module would still have allowed. The
// arithmetic is the v4.2.0 code's, line for line: the period bounds by
// calendar months (time.AddDate), the inclusive day counts, the pro-rata
// share truncated by integer division, and periods halving from MaxSupply/2.
// Only the errors differ: they are plain errors, not the SDK's
// ErrInvalidRequest wrapping. TestLegacyDistroLimitVectors pins it against
// figures produced by the v4.2.0 code itself.

// MaxSupply is the removed module's fixed supply cap: 21,000,000 TSC in aTSC
// (v4.2.0 types.MaxSupply).
func MaxSupply() math.Int { return math.NewIntWithDecimal(21_000_000, 18) }

// TotalDistributableThrough is the most the removed module let the supply of
// p.Denom reach by a block on day (a Unix day, UTC): v4.2.0's
// validateMintingLimits evaluated TotalDistributableAt at the block time
// truncated to the day, and refused a mint leaving the supply above it. The
// day itself counts. A day before p's distribution_start_date fails, as the
// old mint did.
func TotalDistributableThrough(p Params, day uint32) (math.Int, error) {
	h, err := newHalvingSchedule(p)
	if err != nil {
		return math.Int{}, err
	}
	return h.totalDistributableAt(time.Unix(int64(day)*86400, 0).UTC())
}

// halvingSchedule is v4.2.0's HalvingSchedule.
type halvingSchedule struct {
	startDate       time.Time
	monthsPerPeriod uint64
	maxSupply       math.Int
}

func newHalvingSchedule(p Params) (*halvingSchedule, error) {
	startDate, err := time.Parse("2006-01-02", p.DistributionStartDate)
	if err != nil {
		return nil, fmt.Errorf("invalid distribution start date: %v", err)
	}
	if p.MonthsInHalvingPeriod == 0 {
		return nil, errors.New("param MonthsInHalvingPeriod must be greater than zero")
	}
	return &halvingSchedule{startDate: startDate, monthsPerPeriod: p.MonthsInHalvingPeriod, maxSupply: MaxSupply()}, nil
}

// periodAllocation: period n gets MaxSupply / 2^n.
func (h *halvingSchedule) periodAllocation(period uint64) math.Int {
	if period == 0 {
		return math.ZeroInt()
	}
	divisor := math.NewIntFromUint64(1 << period)
	return h.maxSupply.Quo(divisor)
}

// periodBounds: the first and last day of period, both inclusive.
func (h *halvingSchedule) periodBounds(period uint64) (start, end time.Time) {
	monthsOffset := int((period - 1) * h.monthsPerPeriod)
	start = h.startDate.AddDate(0, monthsOffset, 0)
	end = h.startDate.AddDate(0, monthsOffset+int(h.monthsPerPeriod), -1)
	return start, end
}

func (h *halvingSchedule) currentPeriod(targetDate time.Time) (uint64, error) {
	if targetDate.Before(h.startDate) {
		return 0, errors.New("target date is before distribution start date")
	}
	period := uint64(1)
	for {
		periodStart, periodEnd := h.periodBounds(period)
		if !targetDate.Before(periodStart) && !targetDate.After(periodEnd) {
			return period, nil
		}
		period++
		if period > 1000 {
			return period, nil
		}
	}
}

func daysInRange(start, end time.Time) int {
	return int(end.Sub(start).Hours()/24) + 1
}

func daysSinceStart(start, target time.Time) int {
	days := int(target.Sub(start).Hours() / 24)
	if days < 0 {
		return 0
	}
	return days
}

func (h *halvingSchedule) totalDistributableAt(targetDate time.Time) (math.Int, error) {
	currentPeriod, err := h.currentPeriod(targetDate)
	if err != nil {
		return math.ZeroInt(), err
	}
	total := math.ZeroInt()
	for period := uint64(1); period < currentPeriod; period++ {
		total = total.Add(h.periodAllocation(period))
	}
	periodStart, periodEnd := h.periodBounds(currentPeriod)
	daysInPeriod := daysInRange(periodStart, periodEnd)
	daysElapsed := daysSinceStart(periodStart, targetDate) + 1
	if daysInPeriod > 0 {
		periodAllocation := h.periodAllocation(currentPeriod)
		currentPeriodAmount := periodAllocation.Mul(math.NewInt(int64(daysElapsed))).Quo(math.NewInt(int64(daysInPeriod)))
		total = total.Add(currentPeriodAmount)
	}
	return total, nil
}
