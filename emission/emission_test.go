package emission

import (
	"errors"
	"math"
	"math/big"
	"testing"
	"time"
)

// Every expected amount in these tests is written out as a decimal literal
// in aTSC, never worked out from the package's own constants, so one mistake
// cannot change both sides.

// dayOf is the Unix day of a YYYY-MM-DD date, in UTC.
func dayOf(t *testing.T, date string) uint32 {
	t.Helper()
	tm, err := time.Parse(time.DateOnly, date)
	if err != nil {
		t.Fatalf("date %q: %v", date, err)
	}
	return uint32(tm.Unix() / 86400)
}

// amountOf parses a plain decimal literal in aTSC.
func amountOf(t *testing.T, s string) *big.Int {
	t.Helper()
	v, ok := new(big.Int).SetString(s, 10)
	if !ok || v.String() != s {
		t.Fatalf("amount %q is not a plain whole number", s)
	}
	return v
}

func requireAmount(t *testing.T, what string, want string, got *big.Int) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s: got nil, want %s", what, want)
	}
	if got.String() != want {
		t.Fatalf("%s: got %s, want %s", what, got, want)
	}
}

func TestStartDay(t *testing.T) {
	if StartDay != 20176 || dayOf(t, "2025-03-29") != 20176 {
		t.Fatalf("StartDay is %d; 2025-03-29 is day %d; want 20176", StartDay, dayOf(t, "2025-03-29"))
	}
}

// The seven dates of the TSC design's start-up check (Technical reference,
// section 5).
func TestSevenDates(t *testing.T) {
	for _, tc := range []struct{ date, amount, through string }{
		{"2027-01-01", "7186858316220000000000", "4628336755645680000000000"},
		{"2029-03-28", "7186858316220000000000", "10499999999997420000000000"},
		{"2029-03-29", "3593429158110000000000", "10503593429155530000000000"},
		{"2097-03-28", "54831377534600000", "20999919891341634781500000"},
		{"2097-03-29", "27434466636340000", "20999919918776101417840000"},
		{"2317-03-28", "1", "20999999999984212890573117"},
		{"2317-03-29", "0", "20999999999984212890573117"},
	} {
		day := dayOf(t, tc.date)
		requireAmount(t, "AllocationForDay "+tc.date, tc.amount, AllocationForDay(day))
		requireAmount(t, "AllocationThroughDay "+tc.date, tc.through, AllocationThroughDay(day))
	}
}

// The design's cycle 1 (cycle 0 here) per day, on its first, a middle and
// its last day.
func TestFirstCycleFigures(t *testing.T) {
	for _, date := range []string{"2025-03-29", "2027-01-01", "2029-03-28"} {
		day := dayOf(t, date)
		requireAmount(t, "schedule "+date, "7186858316220000000000", AllocationForDay(day))
		network, err := DistributionTypeAllocationForDay(DistributionTypeNetwork, day)
		if err != nil {
			t.Fatal(err)
		}
		requireAmount(t, "network "+date, "5749486652970000000000", network)
		staking, err := DistributionTypeAllocationForDay(DistributionTypeStaking, day)
		if err != nil {
			t.Fatal(err)
		}
		requireAmount(t, "staking "+date, "1437371663240000000000", staking)
		l := StakingLimitsForDay(day)
		requireAmount(t, "standard "+date, "718685831620000000000", l.Standard)
		requireAmount(t, "extended "+date, "718685831620000000000", l.Extended)
		requireAmount(t, "validators "+date, "28747433260000000000", l.Validators)
		if p := PrecisionForDay(day); p != 8 {
			t.Fatalf("precision on %s: %d, want 8", date, p)
		}
	}
}

// The design's table of the first six cycles (the Distributor App's
// Algorithm 2, section 3), on the first and last day of each, with the 80%
// and 20% allocations.
func TestCycleTable(t *testing.T) {
	rows := []struct {
		first, last             string
		precision               uint32
		daily, network, staking string
	}{
		{"2025-03-29", "2029-03-28", 8, "7186858316220000000000", "5749486652970000000000", "1437371663240000000000"},
		{"2029-03-29", "2033-03-28", 8, "3593429158110000000000", "2874743326480000000000", "718685831620000000000"},
		{"2033-03-29", "2037-03-28", 8, "1796714579050000000000", "1437371663240000000000", "359342915810000000000"},
		{"2037-03-29", "2041-03-28", 9, "898357289527000000000", "718685831621000000000", "179671457905000000000"},
		{"2041-03-29", "2045-03-28", 9, "449178644763000000000", "359342915810000000000", "89835728952000000000"},
		{"2045-03-29", "2049-03-28", 9, "224589322381000000000", "179671457904000000000", "44917864476000000000"},
	}
	for _, r := range rows {
		if n := dayOf(t, r.last) - dayOf(t, r.first) + 1; n != 1461 {
			t.Fatalf("cycle from %s has %d days, want 1461", r.first, n)
		}
		for _, date := range []string{r.first, r.last} {
			day := dayOf(t, date)
			if p := PrecisionForDay(day); p != r.precision {
				t.Fatalf("precision on %s: %d, want %d", date, p, r.precision)
			}
			requireAmount(t, "schedule "+date, r.daily, AllocationForDay(day))
			network, _ := DistributionTypeAllocationForDay(DistributionTypeNetwork, day)
			requireAmount(t, "network "+date, r.network, network)
			staking, _ := DistributionTypeAllocationForDay(DistributionTypeStaking, day)
			requireAmount(t, "staking "+date, r.staking, staking)
		}
	}
}

// A cycle with no leap day has 1,460 days: 2097-03-29 to 2101-03-28, since
// 2100 is not a leap year.
func TestCycleWithNoLeapDay(t *testing.T) {
	requireAmount(t, "2101-03-28", "27434466636340000", AllocationForDay(dayOf(t, "2101-03-28")))
	if n := dayOf(t, "2101-03-29") - dayOf(t, "2097-03-29"); n != 1460 {
		t.Fatalf("got %d days", n)
	}
	if got := AllocationForDay(dayOf(t, "2101-03-29")); got.String() == "27434466636340000" {
		t.Fatalf("2101-03-29 should start a new cycle, got the same amount %s", got)
	}
}

func TestEdges(t *testing.T) {
	start := dayOf(t, "2025-03-29")
	for _, day := range []uint32{0, start - 1} {
		requireAmount(t, "AllocationForDay before start", "0", AllocationForDay(day))
		requireAmount(t, "AllocationThroughDay before start", "0", AllocationThroughDay(day))
		for _, typ := range []string{DistributionTypeNetwork, DistributionTypeStaking} {
			v, err := DistributionTypeAllocationForDay(typ, day)
			if err != nil {
				t.Fatal(err)
			}
			requireAmount(t, typ+" before start", "0", v)
		}
		l := StakingLimitsForDay(day)
		for _, v := range []*big.Int{l.Standard, l.Extended, l.Validators} {
			requireAmount(t, "limit before start", "0", v)
		}
		if p := PrecisionForDay(day); p != 8 {
			t.Fatalf("precision on day %d: %d, want 8", day, p)
		}
	}
	requireAmount(t, "first day", "7186858316220000000000", AllocationForDay(start))
	requireAmount(t, "first day's total", "7186858316220000000000", AllocationThroughDay(start))

	max := uint32(math.MaxUint32)
	requireAmount(t, "AllocationForDay max", "0", AllocationForDay(max))
	requireAmount(t, "AllocationThroughDay max", "20999999999984212890573117", AllocationThroughDay(max))
	if p := PrecisionForDay(max); p != 18 {
		t.Fatalf("precision on the largest day: %d, want 18", p)
	}
	for _, typ := range []string{DistributionTypeNetwork, DistributionTypeStaking} {
		v, err := DistributionTypeAllocationForDay(typ, max)
		if err != nil {
			t.Fatal(err)
		}
		requireAmount(t, typ+" on the largest day", "0", v)
	}
}

func TestPrecisionSteps(t *testing.T) {
	for _, tc := range []struct {
		date string
		want uint32
	}{
		{"2025-03-29", 8},
		{"2037-03-28", 8}, // last day of cycle 2
		{"2037-03-29", 9}, // first day of cycle 3
		{"2043-01-01", 9},
		{"2049-03-28", 9},
		{"2049-03-29", 10}, // cycle 6
		{"2145-03-28", 17}, // last day of cycle 29
		{"2145-03-29", 18}, // first day of cycle 30
		{"2317-03-28", 18},
		{"2317-03-29", 18},
		{"9999-12-31", 18},
	} {
		if p := PrecisionForDay(dayOf(t, tc.date)); p != tc.want {
			t.Fatalf("precision on %s: %d, want %d", tc.date, p, tc.want)
		}
	}
}

func TestUnknownDistributionType(t *testing.T) {
	for _, typ := range []string{"", "Network", "staking.validator", "other"} {
		if _, err := DistributionTypeAllocationForDay(typ, dayOf(t, "2027-01-01")); err == nil || !errors.Is(err, ErrUnknownDistributionType) {
			t.Fatalf("type %q: got %v, want ErrUnknownDistributionType", typ, err)
		}
	}
}

// Over every day from before the start until after the last day with
// emission, against a slow reference that adds up the days one at a time:
// the total through each day is the total through the day before plus the
// day's amount; it never falls and never passes 21,000,000 TSC; network and
// staking together never pass the day's amount; the limits within Staking
// never pass the staking allocation; and every amount is a whole multiple of
// the day's precision.
func TestEveryDay(t *testing.T) {
	maxSupply := amountOf(t, "21000000000000000000000000")
	from, to := dayOf(t, "2025-03-19"), dayOf(t, "2317-04-08")
	if testing.Short() {
		t.Skip("walks every day of the schedule")
	}
	reference := new(big.Int)
	prevThrough := AllocationThroughDay(from - 1)
	prevAmount := AllocationForDay(from - 1)
	ten := big.NewInt(10)
	for day := from; day <= to; day++ {
		amount := AllocationForDay(day)
		through := AllocationThroughDay(day)
		reference.Add(reference, amount)
		if through.Cmp(reference) != 0 {
			t.Fatalf("day %d: AllocationThroughDay %s, the days added one at a time %s", day, through, reference)
		}
		if new(big.Int).Add(prevThrough, amount).Cmp(through) != 0 {
			t.Fatalf("day %d: through the day before %s + amount %s != %s", day, prevThrough, amount, through)
		}
		if through.Cmp(prevThrough) < 0 || through.Cmp(maxSupply) > 0 {
			t.Fatalf("day %d: total %s falls or passes 21,000,000 TSC", day, through)
		}
		if day > dayOf(t, "2025-03-29") && amount.Cmp(prevAmount) > 0 {
			t.Fatalf("day %d: amount %s rises from %s", day, amount, prevAmount)
		}
		unit := new(big.Int).Exp(ten, big.NewInt(int64(18-PrecisionForDay(day))), nil)
		network, _ := DistributionTypeAllocationForDay(DistributionTypeNetwork, day)
		staking, _ := DistributionTypeAllocationForDay(DistributionTypeStaking, day)
		if new(big.Int).Add(network, staking).Cmp(amount) > 0 {
			t.Fatalf("day %d: network %s + staking %s > %s", day, network, staking, amount)
		}
		l := StakingLimitsForDay(day)
		if new(big.Int).Add(l.Standard, l.Extended).Cmp(staking) > 0 || l.Validators.Cmp(l.Standard) > 0 {
			t.Fatalf("day %d: limits %v over staking %s", day, l, staking)
		}
		for _, v := range []*big.Int{amount, network, staking, l.Standard, l.Extended, l.Validators} {
			if v.Sign() < 0 || new(big.Int).Rem(v, unit).Sign() != 0 {
				t.Fatalf("day %d: %s is not a whole multiple of %s", day, v, unit)
			}
		}
		prevThrough, prevAmount = through, amount
	}
	requireAmount(t, "the whole schedule", "20999999999984212890573117", reference)
}

// Changing a returned value never changes a later answer.
func TestResultsAreFresh(t *testing.T) {
	day := dayOf(t, "2027-01-01")
	AllocationForDay(day).SetInt64(-1)
	AllocationThroughDay(day).SetInt64(-1)
	v, _ := DistributionTypeAllocationForDay(DistributionTypeStaking, day)
	v.SetInt64(-1)
	l := StakingLimitsForDay(day)
	l.Standard.SetInt64(-1)
	l.Extended.SetInt64(-1)
	l.Validators.SetInt64(-1)
	r := Reasons()
	r[0] = "changed"

	requireAmount(t, "AllocationForDay", "7186858316220000000000", AllocationForDay(day))
	requireAmount(t, "AllocationThroughDay", "4628336755645680000000000", AllocationThroughDay(day))
	v, _ = DistributionTypeAllocationForDay(DistributionTypeStaking, day)
	requireAmount(t, "staking", "1437371663240000000000", v)
	l = StakingLimitsForDay(day)
	requireAmount(t, "standard", "718685831620000000000", l.Standard)
	requireAmount(t, "extended", "718685831620000000000", l.Extended)
	requireAmount(t, "validators", "28747433260000000000", l.Validators)
	if Reasons()[0] != "tsc.staking.standard_over_limit" {
		t.Fatal("Reasons changed")
	}
}
