package app

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	dbm "github.com/cosmos/cosmos-db"

	"cosmossdk.io/log"
	"cosmossdk.io/math"

	"github.com/cosmos/cosmos-sdk/client/flags"
	simtestutil "github.com/cosmos/cosmos-sdk/testutil/sims"

	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"

	"github.com/TrustedSmartChain/tsc/v4/app/legacydistro"
	"github.com/TrustedSmartChain/tsc/v4/emission"
)

// TSC's daily schedule for cycles 1 to 6 as the algorithm document's table
// gives it (the Distributor App's Algorithm 2), in TSC, with the
// precision of each cycle: 8 decimal places in cycles 1 to 3, 9 in 4 to 6.
var distroScheduleTable = []struct {
	cycle     uint32
	firstDate string
	daily     string
	precision uint32
	network   string // 80% of daily, truncated to the precision
	staking   string // 20% of daily, truncated to the precision
}{
	{1, "2025-03-29", "7186.85831622", 8, "5749.48665297", "1437.37166324"},
	{2, "2029-03-29", "3593.42915811", 8, "2874.74332648", "718.68583162"},
	{3, "2033-03-29", "1796.71457905", 8, "1437.37166324", "359.34291581"},
	{4, "2037-03-29", "898.357289527", 9, "718.685831621", "179.671457905"},
	{5, "2041-03-29", "449.178644763", 9, "359.342915810", "89.835728952"},
	{6, "2045-03-29", "224.589322381", 9, "179.671457904", "44.917864476"},
}

// The limit rules give exactly the algorithm document's table for cycles 1
// to 6, on the first and the last day of each cycle; the network and staking
// allocations are 80% and 20% of it, each truncated to the date's precision.
func TestDistroScheduleMatchesTheAlgorithmTable(t *testing.T) {
	for i, row := range distroScheduleTable {
		first := dayOf(t, row.firstDate)
		last := first
		if i+1 < len(distroScheduleTable) {
			last = dayOf(t, distroScheduleTable[i+1].firstDate) - 1
		}
		// The cycle starts on its first date: the day before is in the cycle
		// before, with another amount (or none before 2025-03-29).
		before, err := DistroLimitRules.AllocationForDay(first - 1)
		require.NoError(t, err)
		atFirst, err := DistroLimitRules.AllocationForDay(first)
		require.NoError(t, err)
		require.False(t, before.Equal(atFirst), "cycle %d starts on %s", row.cycle, row.firstDate)

		for _, day := range []uint32{first, last} {
			date := distrotypes.DateFromDay(day)
			require.Equal(t, row.precision, emission.PrecisionForDay(day), date)

			daily, err := DistroLimitRules.AllocationForDay(day)
			require.NoError(t, err, date)
			require.Equal(t, aTSCOf(row.daily).String(), daily.String(), "cycle %d on %s", row.cycle, date)

			network, err := DistroLimitRules.DistributionTypeAllocationForDay(DistroTypeNetwork, day)
			require.NoError(t, err, date)
			staking, err := DistroLimitRules.DistributionTypeAllocationForDay(DistroTypeStaking, day)
			require.NoError(t, err, date)
			require.Equal(t, aTSCOf(row.network).String(), network.String(), "network, cycle %d on %s", row.cycle, date)
			require.Equal(t, aTSCOf(row.staking).String(), staking.String(), "staking, cycle %d on %s", row.cycle, date)

			// The same figures by plain integer arithmetic: 80 / 100 and
			// 20 / 100 of the daily amount, cut to whole 10^(18 - p) aTSC.
			unit := math.NewIntWithDecimal(1, int(18-row.precision))
			require.Equal(t, daily.MulRaw(80).QuoRaw(100).Quo(unit).Mul(unit).String(), network.String(), date)
			require.Equal(t, daily.MulRaw(20).QuoRaw(100).Quo(unit).Mul(unit).String(), staking.String(), date)
			require.True(t, network.Add(staking).LTE(daily), date)
		}
	}
}

// AllocationThroughDay, which sums whole cycles, equals a day-by-day sum of
// AllocationForDay from the origin through a range that crosses the cycle
// change of 2029-03-29 and the precision change of 2037-03-29, on every day
// of the range.
func TestDistroAllocationThroughDayIsTheDailySum(t *testing.T) {
	from, to := dayOf(t, "2029-03-20"), dayOf(t, "2037-04-05")
	sum := math.ZeroInt()
	for day := DistroOriginDay; day <= to; day++ {
		d, err := DistroLimitRules.AllocationForDay(day)
		require.NoError(t, err)
		sum = sum.Add(d)
		if day < from {
			continue
		}
		through, err := DistroLimitRules.AllocationThroughDay(day)
		require.NoError(t, err)
		require.Equal(t, sum.String(), through.String(), "through %s", distrotypes.DateFromDay(day))
	}

	// The two edges by hand: through the last day of cycle 1 it is 1,461
	// days of cycle 1's amount; through 2037-03-29 it adds 1,461 days of
	// cycle 2, 1,461 of cycle 3 and one day of cycle 4.
	through, err := DistroLimitRules.AllocationThroughDay(dayOf(t, "2029-03-28"))
	require.NoError(t, err)
	require.Equal(t, aTSCOf("7186.85831622").MulRaw(1461).String(), through.String())
	through, err = DistroLimitRules.AllocationThroughDay(dayOf(t, "2037-03-29"))
	require.NoError(t, err)
	want := aTSCOf("7186.85831622").MulRaw(1461).
		Add(aTSCOf("3593.42915811").MulRaw(1461)).
		Add(aTSCOf("1796.71457905").MulRaw(1461)).
		Add(aTSCOf("898.357289527"))
	require.Equal(t, want.String(), through.String())

	// Nothing before the origin.
	before, err := DistroLimitRules.AllocationThroughDay(DistroOriginDay - 1)
	require.NoError(t, err)
	require.True(t, before.IsZero())
}

// The v4.3 pre-mint for mainnet's first date, 2027-01-01, is TSC's schedule
// total through 2026-12-31, 643 days of cycle 1's amount, and the removed
// module's own pro-rata limit through that day is larger by
// 1,135,482,546,201 aTSC, so the upgrade mints the smaller, new figure. The
// figure is the one the removed x/distro/limits rules gave before v4.3's
// move to emission, 4621149897329460000000000 aTSC, to the aTSC.
func TestDistroPreMintForMainnetsFirstDate(t *testing.T) {
	through := dayOf(t, "2026-12-31")
	require.Equal(t, uint32(643), through-DistroOriginDay+1)

	limit, err := DistroLimitRules.AllocationThroughDay(through)
	require.NoError(t, err)
	require.Equal(t, "4621149897329460000000000", limit.String())
	require.Equal(t, aTSCOf("7186.85831622").MulRaw(643).String(), limit.String())

	old, err := legacydistro.TotalDistributableThrough(removedDistroParams(), through)
	require.NoError(t, err)
	require.Equal(t, "4621149897330595482546201", old.String())
	require.Equal(t, "1135482546201", old.Sub(limit).String(), "the removed module's limit is the larger")
}

// The start-up check of TSC design decision D-19, with the values the TSC
// design's Technical reference gives in section 5, written out here once
// more: the code's schedule gives exactly these, and the maximum supply is
// 21,000,000 TSC.
var distroD19Table = []struct{ date, forDay, through string }{
	{"2027-01-01", "7186858316220000000000", "4628336755645680000000000"},
	{"2029-03-28", "7186858316220000000000", "10499999999997420000000000"},
	{"2029-03-29", "3593429158110000000000", "10503593429155530000000000"},
	{"2097-03-28", "54831377534600000", "20999919891341634781500000"},
	{"2097-03-29", "27434466636340000", "20999919918776101417840000"},
	{"2317-03-28", "1", "20999999999984212890573117"},
	{"2317-03-29", "0", "20999999999984212890573117"},
}

// The real schedule and config pass, on every chain's config, and the code's
// values are the design's.
func TestDistroScheduleCheckPasses(t *testing.T) {
	for _, row := range distroD19Table {
		day := dayOf(t, row.date)
		e, err := DistroLimitRules.AllocationForDay(day)
		require.NoError(t, err)
		require.Equal(t, row.forDay, e.String(), "AllocationForDay on %s", row.date)
		th, err := DistroLimitRules.AllocationThroughDay(day)
		require.NoError(t, err)
		require.Equal(t, row.through, th.String(), "AllocationThroughDay on %s", row.date)
	}
	require.Len(t, distroScheduleExpected, len(distroD19Table))
	for i, row := range distroD19Table {
		require.Equal(t, row.date, distrotypes.DateFromDay(distroScheduleExpected[i].day))
		require.Equal(t, row.forDay, distroScheduleExpected[i].forDay.String(), row.date)
		require.Equal(t, row.through, distroScheduleExpected[i].through.String(), row.date)
	}
	require.Equal(t, "21000000000000000000000000", distroMaxSupplyExpected.String())
	require.Equal(t, "21000000000000000000000000", DistroConfig().Supply.MaxSupply.String())

	require.NoError(t, checkDistroSchedule(DistroLimitRules, DistroConfig()))
	require.NoError(t, checkDistroSchedule(distroLimits(), DistroConfig()))
	for _, chainID := range []string{"tsc_87878-1", "tsc_8878788-4", "tsc_8878788-1", "chain-test", ""} {
		cfg, err := DistroConfigFor(chainID)
		require.NoError(t, err, chainID)
		require.NoError(t, checkDistroSchedule(DistroLimitRules, cfg), chainID)
	}
}

// distroScheduleOff is TSC's limit rules with one answer changed on day:
// AllocationForDay (through false) or AllocationThroughDay (through true)
// moved by delta, or, with err set, an error instead, or, with unset, an
// amount that is not set.
type distroScheduleOff struct {
	distrotypes.LimitRules
	day     uint32
	through bool
	delta   int64
	err     error
	unset   bool
}

func (r distroScheduleOff) change(v math.Int, err error) (math.Int, error) {
	switch {
	case err != nil:
		return v, err
	case r.err != nil:
		return math.Int{}, r.err
	case r.unset:
		return math.Int{}, nil
	}
	return v.AddRaw(r.delta), nil
}

func (r distroScheduleOff) AllocationForDay(day uint32) (math.Int, error) {
	v, err := r.LimitRules.AllocationForDay(day)
	if !r.through && day == r.day {
		return r.change(v, err)
	}
	return v, err
}

func (r distroScheduleOff) AllocationThroughDay(day uint32) (math.Int, error) {
	v, err := r.LimitRules.AllocationThroughDay(day)
	if r.through && day == r.day {
		return r.change(v, err)
	}
	return v, err
}

// Each of the fifteen values on its own: a schedule whose answer differs on
// one date, by one aTSC either way, or a different maximum supply, is
// refused, and the error names the date or the value, the expected amount
// and the actual one.
func TestDistroScheduleCheckRefuses(t *testing.T) {
	for _, row := range distroD19Table {
		day := dayOf(t, row.date)
		for _, through := range []bool{false, true} {
			name, want := "AllocationForDay", row.forDay
			if through {
				name, want = "AllocationThroughDay", row.through
			}
			wantInt, ok := math.NewIntFromString(want)
			require.True(t, ok)
			for _, delta := range []int64{1, -1} {
				off := distroScheduleOff{LimitRules: DistroLimitRules, day: day, through: through, delta: delta}
				got := wantInt.AddRaw(delta)
				err := checkDistroSchedule(off, DistroConfig())
				require.Error(t, err, "%s on %s off by %d", name, row.date, delta)
				require.ErrorContains(t, err, name+" on "+row.date+": expected "+want+"aTSC, got "+got.String()+"aTSC")
				// Only the one value is reported.
				require.Equal(t, 1, strings.Count(err.Error(), "expected"), err.Error())
				require.NotContains(t, err.Error(), "supply.max_supply")
			}
			// An error, or no amount, in place of the value.
			err := checkDistroSchedule(distroScheduleOff{LimitRules: DistroLimitRules, day: day, through: through, err: errors.New("broken")}, DistroConfig())
			require.ErrorContains(t, err, name+" on "+row.date+": expected "+want+"aTSC, got an error: broken")
			err = checkDistroSchedule(distroScheduleOff{LimitRules: DistroLimitRules, day: day, through: through, unset: true}, DistroConfig())
			require.ErrorContains(t, err, name+" on "+row.date+": expected "+want+"aTSC, got no amount")
		}
	}

	// A different maximum supply: one aTSC either way, none, or unset.
	for _, max := range []math.Int{
		math.NewIntWithDecimal(21_000_000, 18).SubRaw(1),
		math.NewIntWithDecimal(21_000_000, 18).AddRaw(1),
		math.ZeroInt(),
		math.NewIntWithDecimal(42_000_000, 18),
	} {
		cfg := DistroConfig()
		cfg.Supply.MaxSupply = max
		require.ErrorContains(t, checkDistroSchedule(DistroLimitRules, cfg),
			"supply.max_supply: expected 21000000000000000000000000aTSC, got "+max.String()+"aTSC")
	}
	cfg := DistroConfig()
	cfg.Supply.MaxSupply = math.Int{}
	require.ErrorContains(t, checkDistroSchedule(DistroLimitRules, cfg), "supply.max_supply: expected 21000000000000000000000000aTSC, got no amount")
	require.ErrorContains(t, checkDistroSchedule(nil, DistroConfig()), "no limit rules")
}

// The node refuses to start: NewChainApp panics, before any block, when the
// config's maximum supply or the schedule differs from the fixed values,
// on any chain.
func TestDistroScheduleCheckAtStartUp(t *testing.T) {
	build := func() {
		NewChainApp(log.NewNopLogger(), dbm.NewMemDB(), nil, false,
			simtestutil.AppOptionsMap{flags.FlagHome: t.TempDir(), flags.FlagChainID: "chain-test"})
	}
	require.NotPanics(t, build)

	prevConfig := distroConfig
	t.Cleanup(func() { distroConfig = prevConfig })
	distroConfig = func(chainID string) (distrotypes.Config, error) {
		c, err := DistroConfigFor(chainID)
		c.Supply.MaxSupply = math.NewIntWithDecimal(22_000_000, 18)
		return c, err
	}
	require.PanicsWithError(t, "TSC's distro schedule or maximum supply differs from the values fixed in code (D-19): "+
		"supply.max_supply: expected 21000000000000000000000000aTSC, got 22000000000000000000000000aTSC", build)
	distroConfig = prevConfig

	prevLimits := distroLimits
	t.Cleanup(func() { distroLimits = prevLimits })
	distroLimits = func() distrotypes.LimitRules {
		return distroScheduleOff{LimitRules: DistroLimitRules, day: dayOf(t, "2097-03-28"), through: true, delta: -1}
	}
	require.PanicsWithError(t, "TSC's distro schedule or maximum supply differs from the values fixed in code (D-19): "+
		"AllocationThroughDay on 2097-03-28: expected 20999919891341634781500000aTSC, got 20999919891341634781499999aTSC", build)
}

// aTSCOf is a TSC amount with up to 18 decimal places in aTSC, exactly.
func aTSCOf(s string) math.Int {
	return math.LegacyMustNewDecFromStr(s).MulInt(math.NewIntWithDecimal(1, 18)).TruncateInt()
}
