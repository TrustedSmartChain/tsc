package types

import (
	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"
)

// Dates are whole UTC days, counted as Unix day numbers (days since
// 1970-01-01), the form the distro module uses: its DayFromDate,
// DateFromDay and DayOf convert them. Hold arithmetic is done in int64, so a
// start day near the top of uint32 cannot overflow.

// ValidDay reports whether day is the Unix day of a date DayFromDate
// accepts (1970-01-01 to 9999-12-31), so that DateFromDay and DayFromDate
// turn it into text and back unchanged.
func ValidDay(day uint32) bool {
	d, err := distrotypes.DayFromDate(distrotypes.DateFromDay(day))
	return err == nil && d == day
}

// HoldOver reports whether the hold period of a reward held under start is
// over on today: start plus HoldPeriodDays is on or before today.
func HoldOver(start uint32, today int64) bool {
	return int64(start)+HoldPeriodDays <= today
}
