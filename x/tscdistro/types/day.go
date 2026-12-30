package types

import (
	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"
)

// A hold start date is YYYY-MM-DD text wherever this module holds it: in a
// stored release and its key, in the message, the event and the reward's
// attribute, as in the license's start_date it comes from. Only the 90-day
// check works with whole UTC days, counted as Unix day numbers (days since
// 1970-01-01), the form the distro module's DayFromDate and DayOf give. Hold
// arithmetic is done in int64, so a start day near the top of uint32 cannot
// overflow.

// ParseDate returns the Unix day of date, or ErrInvalidDate unless date is
// a valid date in exactly the form YYYY-MM-DD (the distro module's
// DayFromDate, which refuses every other form time.Parse would accept, such
// as 2027-1-1), from 1970-01-01 to 9999-12-31. Only a date it accepts is
// stored, so one date can't be stored, or looked up, in two forms.
func ParseDate(date string) (uint32, error) {
	day, err := distrotypes.DayFromDate(date)
	if err != nil {
		return 0, ErrInvalidDate.Wrapf("%q is not a YYYY-MM-DD date", date)
	}
	return day, nil
}

// HoldOver reports whether the hold period of a reward held under start is
// over on today: start plus HoldPeriodDays is on or before today.
func HoldOver(start uint32, today int64) bool {
	return int64(start)+HoldPeriodDays <= today
}
