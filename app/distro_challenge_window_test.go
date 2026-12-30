package app

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/collections"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/nodelabs-sdk/nodelabs/x/distro/testutil/votetest"
	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"
)

// TSC's finalization timing on the upgraded app (TSC D-23, D-24; the
// module's D-201): a date's challenge period ends at the later of its
// approval + 48 hours and the end of the date (midnight after it) + 72
// hours. A date approved at its first tally, 4 hours after its end, cannot
// finalize until 72 hours after its end, and then does; a date approved 30
// hours after its end finalizes 48 hours after its approval.
func TestV4_3ChallengeWindow(t *testing.T) {
	t.Run("approved 4 hours after the end: final 72 hours after the end", func(t *testing.T) {
		env, d, end := challengeWindowDate(t, 0)
		approvedAt := approveChallengeWindowDate(t, env, d)
		require.True(t, approvedAt.Sub(end) >= 4*time.Hour && approvedAt.Sub(end) < 4*time.Hour+2*time.Minute,
			"approved at %s, end %s", approvedAt, end)
		d = challengeWindowGet(t, env, d)
		require.NotNil(t, d.ChallengePeriodEndTime)
		require.Equal(t, end.Add(72*time.Hour), *d.ChallengePeriodEndTime, "the window from the end decides")
		require.True(t, approvedAt.Add(48*time.Hour).Before(*d.ChallengePeriodEndTime))

		// A minute before: still approved, however many blocks run.
		env.nextBlock(end.Add(72*time.Hour - time.Minute).Sub(env.ctx.BlockTime()))
		env.nextBlock(5 * time.Second)
		env.nextBlock(5 * time.Second)
		require.Equal(t, distrotypes.StatusApproved, challengeWindowGet(t, env, d).Status, "at %s", env.ctx.BlockTime())
		// At the window's end: finalized.
		env.nextBlock(end.Add(72 * time.Hour).Sub(env.ctx.BlockTime()))
		env.nextBlock(5 * time.Second)
		got := challengeWindowGet(t, env, d)
		require.Equal(t, distrotypes.StatusFinalized, got.Status, "at %s", env.ctx.BlockTime())
		require.False(t, got.FinalizedTime.Before(end.Add(72*time.Hour)))
	})
	t.Run("approved 30 hours after the end: final 48 hours after the approval", func(t *testing.T) {
		env, d, end := challengeWindowDate(t, 29*time.Hour)
		approvedAt := approveChallengeWindowDate(t, env, d)
		require.True(t, approvedAt.Sub(end) >= 29*time.Hour && approvedAt.Sub(end) <= 31*time.Hour, "approved at %s, end %s", approvedAt, end)
		d = challengeWindowGet(t, env, d)
		require.NotNil(t, d.ChallengePeriodEndTime)
		require.Equal(t, approvedAt.Add(48*time.Hour), *d.ChallengePeriodEndTime, "48 hours from the approval decides")
		require.True(t, d.ChallengePeriodEndTime.After(end.Add(72*time.Hour)))

		env.nextBlock(approvedAt.Add(48*time.Hour - time.Minute).Sub(env.ctx.BlockTime()))
		env.nextBlock(5 * time.Second)
		require.Equal(t, distrotypes.StatusApproved, challengeWindowGet(t, env, d).Status, "at %s", env.ctx.BlockTime())
		env.nextBlock(approvedAt.Add(48 * time.Hour).Sub(env.ctx.BlockTime()))
		env.nextBlock(5 * time.Second)
		require.Equal(t, distrotypes.StatusFinalized, challengeWindowGet(t, env, d).Status, "at %s", env.ctx.BlockTime())
	})
}

// challengeWindowDate upgrades a fresh chain with the first date on the
// upgrade day, adds one trusted operator, runs blocks to the day after the
// first date (its distributions open) and then wait past the date's end, and returns the
// first date's network distribution and the end of that date.
func challengeWindowDate(t *testing.T, wait time.Duration) (*gaslessEnv, distrotypes.Distribution, time.Time) {
	t.Helper()
	upgradeDate := gaslessTestBlockTime.Format("2006-01-02")
	env, ctx, _ := setupV4_3At(t, upgradeDate, time.Time{})
	applyV4_3(t, env.app, ctx)
	addTrustedOperatorsByGrant(t, env.app, ctx, v4_3Addr("window operator"), v4_3Addr("window trusted operator"))
	env.nextBlock(5 * time.Second)
	firstDay := dayOf(t, upgradeDate)
	end := time.Unix(int64(firstDay+1)*distrotypes.SecondsPerDay, 0).UTC()
	// Blocks at most an hour apart, so the date opens 30 seconds after its
	// end and its first tally is 4 hours after the end.
	for env.ctx.BlockTime().Before(end.Add(-time.Hour)) {
		env.nextBlock(time.Hour)
	}
	env.nextBlock(end.Add(30 * time.Second).Sub(env.ctx.BlockTime()))
	env.nextBlock(5 * time.Second)
	if wait > 0 {
		env.nextBlock(end.Add(wait).Sub(env.ctx.BlockTime()))
		env.nextBlock(5 * time.Second)
	}
	d, err := env.app.DistroKeeper.Distributions.Get(env.ctx, collections.Join(DistroTypeNetwork, firstDay))
	require.NoError(t, err)
	require.Equal(t, distrotypes.StatusVoting, d.Status, "not approved before anyone votes")
	return env, d, end
}

// approveChallengeWindowDate has the validator and the trusted operator vote
// for one root of d through agents, runs blocks to its next tally and
// returns the time of the block that approved it.
func approveChallengeWindowDate(t *testing.T, env *gaslessEnv, d distrotypes.Distribution) time.Time {
	t.Helper()
	snap, err := env.app.DistroKeeper.Snapshots.Get(env.ctx, d.Day)
	require.NoError(t, err)
	vals, err := env.app.StakingKeeper.GetBondedValidatorsByPower(env.ctx)
	require.NoError(t, err)
	require.Len(t, vals, 1)
	bz, err := sdk.ValAddressFromBech32(vals[0].GetOperator())
	require.NoError(t, err)
	voters := []string{sdk.AccAddress(bz).String(), v4_3Addr("window trusted operator")}
	vote := votetest.New("", DistroTypeNetwork, distrotypes.DateFromDay(d.Day), d.Round, DistroAlgorithm, snap.Height, "window",
		votetest.Total(DistroRewardNodeTrust, 700), votetest.Total(DistroRewardNodeNano, 300))
	vote.Summary.RewardDenom = DistroRewardDenom
	voteThroughAgentsAndTally(t, env, voters, vote, d)
	got := challengeWindowGet(t, env, d)
	require.Equal(t, distrotypes.StatusApproved, got.Status)
	// The approving tally's record holds its block's time.
	rec, err := env.app.DistroKeeper.Tallies.Get(env.ctx, collections.Join3(DistroTypeNetwork, d.Day, got.Round))
	require.NoError(t, err)
	require.True(t, rec.Approved)
	return rec.Time
}

func challengeWindowGet(t *testing.T, env *gaslessEnv, d distrotypes.Distribution) distrotypes.Distribution {
	t.Helper()
	got, err := env.app.DistroKeeper.Distributions.Get(env.ctx, collections.Join(d.DistributionType, d.Day))
	require.NoError(t, err)
	return got
}
