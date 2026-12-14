package app

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/math"

	"github.com/nodelabs-sdk/nodelabs/x/distro/limits"
	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"

	"github.com/TrustedSmartChain/tsc/v4/app/legacydistro"
)

// TSC's daily schedule for cycles 1 to 6 as the algorithm document's table
// gives it (the Distributor App's Algorithm version 2), in TSC, with the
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
	ctx := context.Background()
	v := distrotypes.AlgorithmVersion{Version: DistroAlgorithmVersion, FormatVersion: DistroAlgorithmFormatVersion}
	for i, row := range distroScheduleTable {
		first := dayOf(t, row.firstDate)
		last := first
		if i+1 < len(distroScheduleTable) {
			last = dayOf(t, distroScheduleTable[i+1].firstDate) - 1
		}
		n, start, _, err := limits.Cycle(distroSchedule, first)
		require.NoError(t, err)
		require.Equal(t, row.cycle, n+1, "%s: Cycle counts from 0", row.firstDate)
		require.Equal(t, first, start, row.firstDate)

		for _, day := range []uint32{first, last} {
			date := distrotypes.DateFromDay(day)
			p, ok := limits.PrecisionOn(distroPrecision, day)
			require.True(t, ok, date)
			require.Equal(t, row.precision, p, date)

			daily, err := DistroLimitRules.ScheduledEmission(ctx, day)
			require.NoError(t, err, date)
			require.Equal(t, aTSCOf(row.daily).String(), daily.String(), "cycle %d on %s", row.cycle, date)

			network, err := DistroLimitRules.Allocation(ctx, DistroTypeNetwork, day, v)
			require.NoError(t, err, date)
			staking, err := DistroLimitRules.Allocation(ctx, DistroTypeStaking, day, v)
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

// ScheduledEmissionThrough, which sums whole runs, equals a day-by-day sum
// of ScheduledEmission from the origin through a range that crosses the
// cycle change of 2029-03-29 and the precision change of 2037-03-29, on
// every day of the range.
func TestDistroScheduledEmissionThroughIsTheDailySum(t *testing.T) {
	ctx := context.Background()
	from, to := dayOf(t, "2029-03-20"), dayOf(t, "2037-04-05")
	sum := math.ZeroInt()
	for day := DistroOriginDay; day <= to; day++ {
		d, err := DistroLimitRules.ScheduledEmission(ctx, day)
		require.NoError(t, err)
		sum = sum.Add(d)
		if day < from {
			continue
		}
		through, err := DistroLimitRules.ScheduledEmissionThrough(ctx, day)
		require.NoError(t, err)
		require.Equal(t, sum.String(), through.String(), "through %s", distrotypes.DateFromDay(day))
	}

	// The two edges by hand: through the last day of cycle 1 it is 1,461
	// days of cycle 1's amount; through 2037-03-29 it adds 1,461 days of
	// cycle 2, 1,461 of cycle 3 and one day of cycle 4.
	through, err := DistroLimitRules.ScheduledEmissionThrough(ctx, dayOf(t, "2029-03-28"))
	require.NoError(t, err)
	require.Equal(t, aTSCOf("7186.85831622").MulRaw(1461).String(), through.String())
	through, err = DistroLimitRules.ScheduledEmissionThrough(ctx, dayOf(t, "2037-03-29"))
	require.NoError(t, err)
	want := aTSCOf("7186.85831622").MulRaw(1461).
		Add(aTSCOf("3593.42915811").MulRaw(1461)).
		Add(aTSCOf("1796.71457905").MulRaw(1461)).
		Add(aTSCOf("898.357289527"))
	require.Equal(t, want.String(), through.String())

	// Nothing before the origin.
	before, err := DistroLimitRules.ScheduledEmissionThrough(ctx, DistroOriginDay-1)
	require.NoError(t, err)
	require.True(t, before.IsZero())
}

// The v4.3 pre-mint for mainnet's first date, 2027-01-01, is TSC's schedule
// total through 2026-12-31, 643 days of cycle 1's amount, and the removed
// module's own pro-rata limit through that day is larger by
// 1,135,482,546,201 aTSC, so the upgrade mints the smaller, new figure.
func TestDistroPreMintForMainnetsFirstDate(t *testing.T) {
	ctx := context.Background()
	through := dayOf(t, "2026-12-31")
	require.Equal(t, uint32(643), through-DistroOriginDay+1)

	limit, err := DistroLimitRules.ScheduledEmissionThrough(ctx, through)
	require.NoError(t, err)
	require.Equal(t, "4621149897329460000000000", limit.String())
	require.Equal(t, aTSCOf("7186.85831622").MulRaw(643).String(), limit.String())

	old, err := legacydistro.TotalDistributableThrough(removedDistroParams(), through)
	require.NoError(t, err)
	require.Equal(t, "4621149897330595482546201", old.String())
	require.Equal(t, "1135482546201", old.Sub(limit).String(), "the removed module's limit is the larger")
}

// aTSCOf is a TSC amount with up to 18 decimal places in aTSC, exactly.
func aTSCOf(s string) math.Int {
	return math.LegacyMustNewDecFromStr(s).MulInt(math.NewIntWithDecimal(1, 18)).TruncateInt()
}
