package app

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/collections"
	"cosmossdk.io/log"

	dbm "github.com/cosmos/cosmos-db"
	"github.com/cosmos/cosmos-sdk/client/flags"
	simtestutil "github.com/cosmos/cosmos-sdk/testutil/sims"
	sdk "github.com/cosmos/cosmos-sdk/types"

	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"

	"github.com/TrustedSmartChain/tsc/v4/app/legacydistro"
)

// useDistroLocalUpgradeValues sets DistroLocalSnapshotHeights and
// DistroLocalParams for the test.
func useDistroLocalUpgradeValues(t *testing.T, heights, params string) {
	t.Helper()
	prevH, prevP := DistroLocalSnapshotHeights, DistroLocalParams
	t.Cleanup(func() { DistroLocalSnapshotHeights, DistroLocalParams = prevH, prevP })
	DistroLocalSnapshotHeights, DistroLocalParams = heights, params
}

// v4_3BackfillFirstDate is three days before the upgrade day (2026-12-01):
// 2026-11-28, 11-29 and 11-30 have ended at the upgrade block.
const v4_3BackfillFirstDate = "2026-11-28"

// joinHeights writes heights in DistroLocalSnapshotHeights' form.
func joinHeights(heights ...int64) string {
	parts := make([]string, len(heights))
	for i, h := range heights {
		parts[i] = fmt.Sprint(h)
	}
	return strings.Join(parts, ",")
}

// The heights' form and the dates they must cover.
func TestDistroBackfillSnapshots(t *testing.T) {
	first := dayOf(t, "2027-01-06")
	block := time.Date(2027, 1, 9, 17, 0, 0, 0, time.UTC) // Jan 6, 7 and 8 have ended
	const height = 1000

	got, err := distroBackfillSnapshots("100,200,200", first, block, height)
	require.NoError(t, err)
	require.Equal(t, []distrotypes.Snapshot{
		{Day: first, Height: 100}, {Day: first + 1, Height: 200}, {Day: first + 2, Height: 200},
	}, got)
	got, err = distroBackfillSnapshots("999,999,999", first, block, height)
	require.NoError(t, err, "the last height below the upgrade height")
	require.Len(t, got, 3)
	// A block at exactly midnight is on the day that midnight starts: Jan 9
	// has ended too.
	got, err = distroBackfillSnapshots("1,2,3,4", first, time.Date(2027, 1, 10, 0, 0, 0, 0, time.UTC), height)
	require.NoError(t, err)
	require.Len(t, got, 4)
	// A first date on or after the upgrade day needs none.
	for _, f := range []uint32{first + 3, first + 4} {
		got, err = distroBackfillSnapshots("", f, block, height)
		require.NoError(t, err)
		require.Nil(t, got)
	}

	for _, tc := range []struct {
		name, heights string
		first         uint32
		want          string
	}{
		{"none", "", first, "the distro first date is 2027-01-06, but the upgrade runs on 2027-01-09: a first date before the upgrade day needs a snapshot height for each date from 2027-01-06 through 2027-01-08 (3 in all) in DistroLocalSnapshotHeights (DISTRO_LOCAL_SNAPSHOT_HEIGHTS), and this build has none"},
		{"too few", "100,200", first, "DistroLocalSnapshotHeights has 2 heights, but the 3 dates from the distro first date 2027-01-06 through 2027-01-08, the day before the upgrade day 2027-01-09, need exactly one each"},
		{"too many", "100,200,300,400", first, "DistroLocalSnapshotHeights has 4 heights, but the 3 dates"},
		{"given with a first date on the upgrade day", "100", first + 3, "DistroLocalSnapshotHeights is set, but the distro first date 2027-01-09 is not before the upgrade day 2027-01-09"},
		{"given with a later first date", "100", first + 5, "DistroLocalSnapshotHeights is set, but the distro first date 2027-01-11 is not before the upgrade day 2027-01-09"},
		{"decreasing", "100,300,200", first, "DistroLocalSnapshotHeights: 2027-01-08 has height 200, below 2027-01-07's 300: heights must not decrease"},
		{"at the upgrade height", "100,200,1000", first, "DistroLocalSnapshotHeights: 2027-01-08 has height 1000, not below the upgrade height 1000"},
		{"above the upgrade height", "1001,1001,1001", first, "DistroLocalSnapshotHeights: 2027-01-06 has height 1001, not below the upgrade height 1000"},
		{"zero", "0,200,300", first, `DistroLocalSnapshotHeights: entry 1, "0", is not a positive whole number`},
		{"negative", "100,-200,300", first, `entry 2, "-200", is not a positive whole number`},
		{"plus sign", "100,+200,300", first, `entry 2, "+200", is not a positive whole number`},
		{"leading zero", "100,0200,300", first, `entry 2, "0200", is not a positive whole number`},
		{"space", "100, 200,300", first, `entry 2, " 200", is not a positive whole number`},
		{"empty entry", "100,,300", first, `entry 2, "", is not a positive whole number`},
		{"trailing comma", "100,200,300,", first, `entry 4, "", is not a positive whole number`},
		{"not a number", "100,2e2,300", first, `entry 2, "2e2", is not a positive whole number`},
		{"too large", "100,200,9223372036854775808", first, `entry 3, "9223372036854775808", is not a positive whole number`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := distroBackfillSnapshots(tc.heights, tc.first, block, height)
			require.ErrorContains(t, err, tc.want)
		})
	}
}

// DistroLocalParams' form, and the module's own validation of the result.
func TestParseDistroLocalParams(t *testing.T) {
	o, err := parseDistroLocalParams("")
	require.NoError(t, err)
	require.Empty(t, o)

	o, err = parseDistroLocalParams("approval.voting_period=1h,approval.min_interval=0s,approval.tally_interval=1m,finalization.challenge_period=30m,finalization.min_interval=2m")
	require.NoError(t, err)
	p := DistroParams()
	o.apply(&p)
	want := DistroParams()
	want.Approval.VotingPeriod = time.Hour
	want.Approval.MinInterval = 0
	want.Approval.TallyInterval = time.Minute
	want.Finalization.ChallengePeriod = 30 * time.Minute
	want.Finalization.MinInterval = 2 * time.Minute
	require.Equal(t, want, p)
	require.Equal(t, "approval.voting_period=1h0m0s,approval.min_interval=0s,approval.tally_interval=1m0s,finalization.challenge_period=30m0s,finalization.min_interval=2m0s", o.String())

	// The minimum challenge window (D-23): set like the other durations, 0
	// turning it off, so a rehearsal need not wait 72 hours.
	for in, w := range map[string]time.Duration{
		"finalization.min_challenge_window=0s": 0,
		"approval.voting_period=1h,finalization.challenge_period=10m,finalization.min_challenge_window=70m": 70 * time.Minute,
		"approval.voting_period=1h,finalization.challenge_period=10m,finalization.min_challenge_window=2h":  2 * time.Hour,
		"finalization.min_challenge_window=52h":   52 * time.Hour,
		"finalization.min_challenge_window=1440h": 60 * 24 * time.Hour,
	} {
		o, err := parseDistroLocalParams(in)
		require.NoError(t, err, in)
		p := DistroParams()
		o.apply(&p)
		require.Equal(t, w, p.Finalization.MinChallengeWindow, in)
		require.NoError(t, p.Validate(), in)
	}
	// Shortening a period keeps the launch window, 72 hours, which is still
	// at least their sum.
	o, err = parseDistroLocalParams("approval.voting_period=1h,finalization.challenge_period=10m")
	require.NoError(t, err)
	p = DistroParams()
	o.apply(&p)
	require.Equal(t, 72*time.Hour, p.Finalization.MinChallengeWindow)

	// One key leaves the others at DistroParams'.
	o, err = parseDistroLocalParams("approval.voting_period=1h")
	require.NoError(t, err)
	p = DistroParams()
	o.apply(&p)
	want = DistroParams()
	want.Approval.VotingPeriod = time.Hour
	require.Equal(t, want, p)

	for _, tc := range []struct{ in, want string }{
		{"approval.voting_period=59m", "approval.voting_period"},                // below the module's 1h
		{"approval.voting_period=31d", `"31d" is not a duration`},               // Go durations have no days
		{"approval.voting_period=721h", "approval.voting_period"},               // above 30 days
		{"approval.tally_interval=30s", "approval.tally_interval"},              // below 1 minute
		{"approval.min_interval=-1s", "approval.min_interval"},                  // negative
		{"finalization.challenge_period=721h", "finalization.challenge_period"}, // above 30 days
		{"finalization.min_interval=169h", "finalization.min_interval"},         // above 7 days
		// The window is 0 or at least the voting period plus the challenge
		// period (4h + 48h with TSC's launch values), and at most 60 days.
		{"finalization.min_challenge_window=51h", "finalization.min_challenge_window 51h0m0s is less than approval.voting_period 4h0m0s plus finalization.challenge_period 48h0m0s"},
		{"approval.voting_period=1h,finalization.challenge_period=10m,finalization.min_challenge_window=69m", "finalization.min_challenge_window 1h9m0s is less than"},
		{"approval.voting_period=72h", "finalization.min_challenge_window 72h0m0s is less than approval.voting_period 72h0m0s"},
		{"finalization.min_challenge_window=1441h", "finalization.min_challenge_window"}, // above 60 days
		{"finalization.min_challenge_window=-1m", "finalization.min_challenge_window"},
		{"finalization.min_challenge_window=90s", "finalization.min_challenge_window"}, // not whole minutes
		{"approval.voting_period=1h,approval.voting_period=2h", "approval.voting_period is given more than once"},
		{"approval.votingperiod=1h", `has key "approval.votingperiod"; the keys are approval.voting_period, approval.min_interval, approval.tally_interval, finalization.challenge_period, finalization.min_interval, finalization.min_challenge_window`},
		{"voting.agents.max_per_operator=1h", `has key "voting.agents.max_per_operator"`},
		{"approval.voting_period", `entry 1, "approval.voting_period", is not key=duration`},
		{"approval.voting_period=1h,", `entry 2, "", is not key=duration`},
		{"approval.voting_period=", `"" is not a duration`},
		{" approval.voting_period=1h", `has key " approval.voting_period"`},
		{"approval.voting_period=1h ", `"1h " is not a duration`},
	} {
		t.Run(tc.in, func(t *testing.T) {
			_, err := parseDistroLocalParams(tc.in)
			require.ErrorContains(t, err, tc.want)
			require.ErrorContains(t, err, "DistroLocalParams")
		})
	}
	// The range errors are the module's own.
	_, err = parseDistroLocalParams("approval.voting_period=59m")
	require.ErrorIs(t, err, distrotypes.ErrInvalidParams)
	_, err = parseDistroLocalParams("finalization.min_challenge_window=51h")
	require.ErrorIs(t, err, distrotypes.ErrInvalidParams)
}

// A build-time DistroLocalParams the upgrade could not use stops the node
// when it starts, on a chain outside the table, naming the value; a table
// network never reads it, and a usable value starts.
func TestDistroLocalParamsCheckedAtStart(t *testing.T) {
	build := func(chainID string) func() {
		return func() {
			NewChainApp(log.NewNopLogger(), dbm.NewMemDB(), nil, false,
				simtestutil.AppOptionsMap{flags.FlagHome: t.TempDir(), flags.FlagChainID: chainID})
		}
	}
	useDistroLocalUpgradeValues(t, "", "approval.voting_period=1h,finalization.challenge_period=10m,finalization.min_challenge_window=0s")
	require.NotPanics(t, build("chain-test"))
	useDistroLocalUpgradeValues(t, "", "finalization.min_challenge_window=51h")
	require.Contains(t, panicText(t, build("chain-test")),
		`DistroLocalParams "finalization.min_challenge_window=51h": finalization.min_challenge_window 51h0m0s is less than approval.voting_period 4h0m0s plus finalization.challenge_period 48h0m0s: it is 0 or at least 52h0m0s: invalid params`)
	require.Panics(t, build("tsc_8878788-4"), "the public testnet is outside the table")
	require.NotPanics(t, build("tsc_87878-1"), "mainnet never reads it")
	require.NoError(t, checkDistroLocalParamsAtStart("tsc_87878-1"))
	require.Error(t, checkDistroLocalParamsAtStart(""))
}

// A chain not in distroNetworks, first date three days before the upgrade
// day, built with a snapshot height for each of the three dates and a 1-hour
// voting period: the upgrade records the heights, the upgrade block opens
// all three dates of each type for voting with their first tally an hour
// (less the tolerance) after it, the params are DistroParams but for the
// voting period, and the remainder is minted through the day before the
// first date: TSC's schedule total through that day.
func TestV4_3BackfillsDatesBeforeTheUpgradeDay(t *testing.T) {
	env, ctx, _ := setupV4_3At(t, v4_3BackfillFirstDate, time.Time{})
	chainApp := env.app
	require.Nil(t, distroNetworkOf(ctx.ChainID()))
	firstDay := dayOf(t, v4_3BackfillFirstDate)
	require.Equal(t, firstDay, chainApp.distroFirstDay)
	upgradeHeight := ctx.BlockHeight()
	require.GreaterOrEqual(t, upgradeHeight, int64(2), "setup: room for heights below the upgrade height")
	heights := []int64{1, 1, upgradeHeight - 1}
	useDistroLocalUpgradeValues(t, joinHeights(heights...), "approval.voting_period=1h")

	limit, err := DistroLimitRules.AllocationThroughDay(firstDay - 1)
	require.NoError(t, err)
	// 609 days, 2025-03-29 to 2026-11-27, at 7,186.85831622 TSC.
	require.Equal(t, mustInt(t, "7186858316220000000000").MulRaw(609), limit)
	old, err := legacydistro.TotalDistributableThrough(removedDistroParams(), firstDay-1)
	require.NoError(t, err)
	require.True(t, old.GT(limit))
	supplyBefore := chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount
	require.True(t, limit.GT(supplyBefore), "setup: a remainder to mint")
	ctx = ctx.WithEventManager(sdk.NewEventManager())

	applyV4_3(t, chainApp, ctx)

	// The remainder: the schedule's total through 2026-11-27.
	require.Equal(t, limit, chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount)
	events := remainderMintEvents(ctx)
	require.Len(t, events, 1)
	requireDistroStoresNoEmission(t, chainApp, ctx)

	// The params: DistroParams with the 1-hour voting period.
	params, err := chainApp.DistroKeeper.GetParams(ctx)
	require.NoError(t, err)
	want := DistroParams()
	want.Owner = params.Owner
	want.Approval.VotingPeriod = time.Hour
	require.Equal(t, want, params)
	require.NotEmpty(t, params.Owner)

	// The snapshots, as given.
	for i, h := range heights {
		s, err := chainApp.DistroKeeper.Snapshots.Get(ctx, firstDay+uint32(i))
		require.NoError(t, err)
		require.Equal(t, h, s.Height, distrotypes.DateFromDay(firstDay+uint32(i)))
	}
	_, err = chainApp.DistroKeeper.Snapshots.Get(ctx, firstDay+3)
	require.Error(t, err, "no snapshot of the upgrade day")

	// The upgrade block: its BeginBlock creates and opens every date.
	upgradeTime := ctx.BlockTime()
	env.nextBlock(5 * time.Second)
	firstTally := upgradeTime.Add(time.Hour - DistroConfig().Approval.VotingPeriodTolerance)
	for _, typ := range []string{DistroTypeNetwork, DistroTypeStaking} {
		for i := range heights {
			day := firstDay + uint32(i)
			d, err := chainApp.DistroKeeper.Distributions.Get(env.ctx, collections.Join(typ, day))
			require.NoError(t, err, "%s %s", typ, distrotypes.DateFromDay(day))
			require.Equal(t, distrotypes.StatusVoting, d.Status, "%s %s", typ, distrotypes.DateFromDay(day))
			require.Equal(t, uint32(1), d.Round)
			require.NotNil(t, d.NextTallyTime, "%s %s", typ, distrotypes.DateFromDay(day))
			require.True(t, firstTally.Equal(*d.NextTallyTime), "%s %s: first tally %s, want %s", typ, distrotypes.DateFromDay(day), d.NextTallyTime, firstTally)
		}
		_, err := chainApp.DistroKeeper.Distributions.Get(env.ctx, collections.Join(typ, firstDay+3))
		require.Error(t, err, "no distribution of the upgrade day yet")
		_, err = chainApp.DistroKeeper.Distributions.Get(env.ctx, collections.Join(typ, firstDay-1))
		require.Error(t, err, "no distribution before the first date")
	}
	require.NoError(t, chainApp.DistroKeeper.CheckInvariants(env.ctx))
}

// Without the launch voting period's override, the same backfill's first
// tally is TSC's 4-hour voting period (less the tolerance) after the upgrade
// block: the override is what moves it.
func TestV4_3BackfillWithLaunchVotingPeriod(t *testing.T) {
	env, ctx, _ := setupV4_3At(t, v4_3BackfillFirstDate, time.Time{})
	h := ctx.BlockHeight() - 1
	useDistroLocalUpgradeValues(t, joinHeights(h, h, h), "")
	applyV4_3(t, env.app, ctx)
	upgradeTime := ctx.BlockTime()
	env.nextBlock(5 * time.Second)
	d, err := env.app.DistroKeeper.Distributions.Get(env.ctx, collections.Join(DistroTypeNetwork, dayOf(t, v4_3BackfillFirstDate)))
	require.NoError(t, err)
	require.Equal(t, distrotypes.StatusVoting, d.Status)
	require.NotNil(t, d.NextTallyTime)
	require.True(t, upgradeTime.Add(4*time.Hour-DistroConfig().Approval.VotingPeriodTolerance).Equal(*d.NextTallyTime), d.NextTallyTime)
	params, err := env.app.DistroKeeper.GetParams(env.ctx)
	require.NoError(t, err)
	require.Equal(t, 4*time.Hour, params.Approval.VotingPeriod)
	require.Equal(t, 72*time.Hour, params.Finalization.MinChallengeWindow)
}

// On a chain not in distroNetworks the upgrade refuses wrong build-time
// values before it changes anything.
func TestV4_3RefusesWrongLocalValues(t *testing.T) {
	for _, tc := range []struct {
		name      string
		firstDate string
		heights   func(h int64) string
		params    string
		want      string
	}{
		{"no heights", v4_3BackfillFirstDate, func(int64) string { return "" }, "",
			"the distro first date is 2026-11-28, but the upgrade runs on 2026-12-01: a first date before the upgrade day needs a snapshot height for each date from 2026-11-28 through 2026-11-30 (3 in all)"},
		{"too few heights", v4_3BackfillFirstDate, func(int64) string { return "1,1" }, "",
			"DistroLocalSnapshotHeights has 2 heights, but the 3 dates from the distro first date 2026-11-28 through 2026-11-30"},
		{"too many heights", v4_3BackfillFirstDate, func(int64) string { return "1,1,1,1" }, "",
			"DistroLocalSnapshotHeights has 4 heights"},
		{"decreasing heights", v4_3BackfillFirstDate, func(h int64) string { return joinHeights(h+5, h+4, h+4) }, "",
			"heights must not decrease"},
		{"a height at the upgrade height", v4_3BackfillFirstDate, func(h int64) string { return joinHeights(1, 1, h) }, "",
			"2026-11-30 has height"},
		{"a height of zero", v4_3BackfillFirstDate, func(int64) string { return "0,1,1" }, "",
			`entry 1, "0", is not a positive whole number`},
		{"heights with a first date after the upgrade day", v4_3FirstDate, func(int64) string { return "1" }, "",
			"DistroLocalSnapshotHeights is set, but the distro first date 2026-12-02 is not before the upgrade day 2026-12-01"},
		{"a voting period below the module's minimum", v4_3BackfillFirstDate, func(int64) string { return "1,1,1" }, "approval.voting_period=30m",
			"approval.voting_period"},
		{"a window below the voting and challenge periods", v4_3FirstDate, func(int64) string { return "" }, "finalization.min_challenge_window=51h",
			"finalization.min_challenge_window 51h0m0s is less than"},
		{"an unknown param", v4_3FirstDate, func(int64) string { return "" }, "approval.quorum=1h",
			`has key "approval.quorum"`},
		{"a param that is not a duration", v4_3FirstDate, func(int64) string { return "" }, "approval.voting_period=one hour",
			`"one hour" is not a duration`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, ctx, _ := setupV4_3At(t, tc.firstDate, time.Time{})
			useDistroLocalUpgradeValues(t, tc.heights(ctx.BlockHeight()), tc.params)
			requireV4_3Refused(t, env.app, ctx, tc.want)
		})
	}
	// The height check names the upgrade height.
	env, ctx, _ := setupV4_3At(t, v4_3BackfillFirstDate, time.Time{})
	h := ctx.BlockHeight()
	useDistroLocalUpgradeValues(t, joinHeights(1, 1, h), "")
	requireV4_3Refused(t, env.app, ctx, fmt.Sprintf("DistroLocalSnapshotHeights: 2026-11-30 has height %d, not below the upgrade height %d", h, h))
}

// The networks in distroNetworks take nothing from the build-time values: a
// first date before the upgrade day is refused even with heights given, and
// with a valid first date the upgrade writes DistroParams and no snapshot
// whatever DistroLocalSnapshotHeights and DistroLocalParams hold.
func TestV4_3TableNetworksIgnoreLocalValues(t *testing.T) {
	for _, n := range distroNetworks {
		t.Run(n.name+" values not read", func(t *testing.T) {
			useDistroLocalUpgradeValues(t, "not heights", "not params")
			got, err := distroUpgradeLocalValues(n.chainID, dayOf(t, "2027-01-01"), time.Date(2027, 1, 9, 12, 0, 0, 0, time.UTC), 100)
			require.NoError(t, err)
			require.Equal(t, distroUpgradeLocal{}, got)
			// The same values on a chain not in the table are refused.
			_, err = distroUpgradeLocalValues("tsc_9000-1", dayOf(t, "2027-01-01"), time.Date(2027, 1, 9, 12, 0, 0, 0, time.UTC), 100)
			require.Error(t, err)
		})
		upgradeTime := time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC)
		t.Run(n.name+" first date before the upgrade day", func(t *testing.T) {
			env, ctx, _ := setupV4_3At(t, "2026-12-08", upgradeTime)
			setDistroNetworkFirstDate(t, n.name, "2026-12-08")
			p := removedDistroParams()
			p.DistributionStartDate = n.oldStartDate
			setRemovedDistroState(t, env.app, ctx, p)
			useDistroLocalUpgradeValues(t, "1", "approval.voting_period=1h")
			requireV4_3Refused(t, env.app, ctx.WithChainID(n.chainID),
				"the distro first date is 2026-12-08, but the upgrade runs on 2026-12-09, so it must be that day or later")
		})
		t.Run(n.name+" params and snapshots unchanged", func(t *testing.T) {
			env, ctx, _ := setupV4_3At(t, "2026-12-10", upgradeTime)
			setDistroNetworkFirstDate(t, n.name, "2026-12-10")
			p := removedDistroParams()
			p.DistributionStartDate = n.oldStartDate
			setRemovedDistroState(t, env.app, ctx, p)
			// Values that would change the params, and heights that would
			// be refused, on a chain not in the table.
			useDistroLocalUpgradeValues(t, "1,2,3", "approval.voting_period=1h,finalization.challenge_period=0s,finalization.min_challenge_window=0s")
			// The supply at TSC's schedule total through the day before the
			// first date: nothing to mint.
			total, err := DistroLimitRules.AllocationThroughDay(dayOf(t, "2026-12-09"))
			require.NoError(t, err)
			raiseSupply(t, env.app, ctx, total.Sub(env.app.BankKeeper.GetSupply(ctx, BaseDenom).Amount))
			ctx = ctx.WithChainID(n.chainID)
			applyV4_3(t, env.app, ctx)
			params, err := env.app.DistroKeeper.GetParams(ctx)
			require.NoError(t, err)
			want := DistroParams()
			want.Owner = n.owner
			require.Equal(t, want, params)
			gs, err := env.app.DistroKeeper.ExportGenesis(ctx)
			require.NoError(t, err)
			require.Empty(t, gs.Snapshots)
		})
	}
}

// A build-time DistroLocalParams with a minimum challenge window is what
// the upgrade stores on a chain outside the table, with TSC's other values.
func TestV4_3LocalChallengeWindowApplied(t *testing.T) {
	useDistroLocalUpgradeValues(t, "", "approval.voting_period=1h,finalization.challenge_period=10m,finalization.min_challenge_window=2h")
	env, ctx, _ := setupV4_3(t)
	applyV4_3(t, env.app, ctx)
	p, err := env.app.DistroKeeper.GetParams(ctx)
	require.NoError(t, err)
	require.Equal(t, time.Hour, p.Approval.VotingPeriod)
	require.Equal(t, 10*time.Minute, p.Finalization.ChallengePeriod)
	require.Equal(t, 2*time.Hour, p.Finalization.MinChallengeWindow)
	want := DistroParams()
	require.Equal(t, want.Approval.TallyInterval, p.Approval.TallyInterval)
	require.Equal(t, want.Finalization.MinInterval, p.Finalization.MinInterval)
}
