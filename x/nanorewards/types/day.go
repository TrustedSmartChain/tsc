package types

import (
	"time"

	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"
)

// Dates are whole UTC days, counted as Unix day numbers (days since
// 1970-01-01), the form the distro module uses. Hold arithmetic is done in
// int64, so a start day near the top of uint32 cannot overflow.

// ParseDate returns the Unix day of a canonical YYYY-MM-DD date, from
// 1970-01-01 to 9999-12-31 (the distro module's DayFromDate), or
// ErrInvalidDate.
func ParseDate(date string) (uint32, error) {
	d, err := distrotypes.DayFromDate(date)
	if err != nil {
		return 0, ErrInvalidDate.Wrapf("%q is not a YYYY-MM-DD date", date)
	}
	return d, nil
}

// FormatDay is the YYYY-MM-DD date of a Unix day.
func FormatDay(day uint32) string {
	return distrotypes.DateFromDay(day)
}

// ValidDay reports whether day is the Unix day of a date ParseDate accepts,
// so that FormatDay and ParseDate turn it into text and back unchanged.
func ValidDay(day uint32) bool {
	d, err := ParseDate(FormatDay(day))
	return err == nil && d == day
}

// Today is the Unix day of t's UTC date.
func Today(t time.Time) int64 {
	return distrotypes.DayOf(t)
}

// HoldOver reports whether the hold period of a reward held under start is
// over on today: start plus HoldPeriodDays is on or before today.
func HoldOver(start uint32, today int64) bool {
	return int64(start)+HoldPeriodDays <= today
}
