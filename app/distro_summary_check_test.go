package app

import (
	"encoding/hex"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	abci "github.com/cometbft/cometbft/abci/types"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"

	distrokeeper "github.com/nodelabs-sdk/nodelabs/x/distro/keeper"
	"github.com/nodelabs-sdk/nodelabs/x/distro/testutil/votetest"
	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"
	networktypes "github.com/nodelabs-sdk/nodelabs/x/network/types"

	"github.com/TrustedSmartChain/tsc/v4/emission"
)

// The limits within Staking on the summary check's date, v4_3FirstDate
// (2026-12-02, the design's cycle 1), written out in aTSC (the TSC design's
// Technical reference, section 5).
const (
	summaryStakingAllocation = "1437371663240000000000"
	summaryStandardLimit     = "718685831620000000000"
	summaryExtendedLimit     = "718685831620000000000"
	summaryValidatorsLimit   = "28747433260000000000"
)

// stakingVote is a vote of agent on the staking distribution of
// v4_3FirstDate, round 1, with the three staking reward types' totals.
func stakingVote(t *testing.T, agent string, snapshotHeight int64, label string, validator, delegator, extended math.Int) *distrotypes.MsgVote {
	t.Helper()
	m := votetest.New(agent, DistroTypeStaking, v4_3FirstDate, 1, DistroAlgorithm, snapshotHeight, label,
		distrotypes.RewardTypeTotal{RewardType: DistroRewardStakingValidator, Amount: validator},
		distrotypes.RewardTypeTotal{RewardType: DistroRewardStakingDelegator, Amount: delegator},
		distrotypes.RewardTypeTotal{RewardType: DistroRewardStakingExtendedDelegator, Amount: extended})
	m.Summary.RewardDenom = DistroRewardDenom
	return votetest.Seal(m, gaslessTestChainID, 3)
}

// A summary that lists one reward type twice is refused with an error, not
// with reasons: its totals cannot be given to emission.CheckSummary as one
// value each. The first validators' total is over its limit and the second
// is not, so a check that kept either one alone would answer differently.
func TestDistroSummaryCheckRefusesRewardTypeListedTwice(t *testing.T) {
	day := dayOf(t, v4_3FirstDate)
	validators := mustDistroAmount(summaryValidatorsLimit)
	summary := func(totals ...distrotypes.RewardTypeTotal) distrotypes.DistributionSummary {
		return distrotypes.DistributionSummary{RewardDenom: DistroRewardDenom, RewardTypeTotals: totals}
	}
	over := distrotypes.RewardTypeTotal{RewardType: DistroRewardStakingValidator, Amount: validators.Add(math.OneInt())}
	under := distrotypes.RewardTypeTotal{RewardType: DistroRewardStakingValidator, Amount: math.OneInt()}

	for _, totals := range [][]distrotypes.RewardTypeTotal{{over, under}, {under, over}} {
		reasons, err := DistroSummaryCheck.CheckSummary(DistroTypeStaking, day, summary(totals...))
		require.ErrorContains(t, err, "is listed twice")
		require.Nil(t, reasons)
	}

	// Each alone is checked as usual.
	reasons, err := DistroSummaryCheck.CheckSummary(DistroTypeStaking, day, summary(over))
	require.NoError(t, err)
	require.Equal(t, []string{"tsc.staking.validator_over_limit"}, reasons)
	reasons, err = DistroSummaryCheck.CheckSummary(DistroTypeStaking, day, summary(under))
	require.NoError(t, err)
	require.Empty(t, reasons)
}

// TSC's summary check at a vote, on TSC's app: a zero-fee vote, delivered in
// a real block, on a staking summary over one of the three limits within
// Staking fails with the module's ErrSummaryCheckFailed naming TSC's reason,
// and the same summary one aTSC lower is accepted. Every refused vote's total
// is exactly the staking allocation, so the allocation check passes and only
// the summary check can refuse it.
func TestDistroVoteSummaryCheck(t *testing.T) {
	useDistroLocalFirstDate(t, v4_3FirstDate)
	env := setupGaslessEnv(t)
	day := dayOf(t, v4_3FirstDate)

	allocation, err := DistroLimitRules.DistributionTypeAllocationForDay(DistroTypeStaking, day)
	require.NoError(t, err)
	require.Equal(t, summaryStakingAllocation, allocation.String())
	limits := emission.StakingLimitsForDay(day)
	standard, extended, validators := mustDistroAmount(summaryStandardLimit), mustDistroAmount(summaryExtendedLimit), mustDistroAmount(summaryValidatorsLimit)
	require.Equal(t, standard.String(), limits.Standard.String())
	require.Equal(t, extended.String(), limits.Extended.String())
	require.Equal(t, validators.String(), limits.Validators.String())
	require.True(t, standard.Add(extended).Equal(allocation), "the two halves add up to the allocation")
	one := math.OneInt()

	env.runToDayAfter(v4_3FirstDate, 5*time.Second)
	d, err := env.app.DistroKeeper.Distributions.Get(env.ctx, collections.Join(DistroTypeStaking, day))
	require.NoError(t, err)
	require.Equal(t, distrotypes.StatusVoting, d.Status)
	snap, err := env.app.DistroKeeper.Snapshots.Get(env.ctx, day)
	require.NoError(t, err)

	// Each case votes through its own agent, an active node of its own
	// operator: a refused vote still uses one of the agent's votes in the
	// round (params.voting.agents.max_votes_per_round, 5).
	ms := distrokeeper.NewMsgServerImpl(env.app.DistroKeeper)
	for _, c := range []struct {
		name                           string
		validator, delegator, extended math.Int
		lower                          func(validator, delegator, extended math.Int) (math.Int, math.Int, math.Int)
		reason                         string
	}{
		{
			// staking.validator + staking.delegator one over half.
			"standard over", validators, standard.Sub(validators).Add(one), extended.Sub(one),
			func(v, dl, e math.Int) (math.Int, math.Int, math.Int) { return v, dl.Sub(one), e },
			"tsc.staking.standard_over_limit",
		},
		{
			// staking.extended.delegator one over half.
			"extended over", validators, standard.Sub(validators).Sub(one), extended.Add(one),
			func(v, dl, e math.Int) (math.Int, math.Int, math.Int) { return v, dl, e.Sub(one) },
			"tsc.staking.extended_over_limit",
		},
		{
			// staking.validator one over 4% of the standard half, the
			// standard half itself within its limit.
			"validators over", validators.Add(one), standard.Sub(validators).Sub(one), extended,
			func(v, dl, e math.Int) (math.Int, math.Int, math.Int) { return v.Sub(one), dl, e },
			"tsc.staking.validator_over_limit",
		},
	} {
		operator := v4_3Addr("summary check operator " + c.name)
		agentPriv, agent := env.newSigner()
		seedActiveNodeOf(t, env, operator, agent.String())
		_, err := ms.AuthorizeVotingAgent(env.ctx, &distrotypes.MsgAuthorizeVotingAgent{Operator: operator, Agent: agent.String()})
		require.NoError(t, err)
		env.nextBlock(5 * time.Second)

		over := stakingVote(t, agent.String(), snap.Height, c.name, c.validator, c.delegator, c.extended)
		require.True(t, over.Summary.RewardTotal.Equal(allocation), c.name)
		res := env.nextBlock(5*time.Second, env.encode(env.signTx(agentPriv, nil, env.gasLimit(over), nil, over)))
		require.Equal(t, distrotypes.ErrSummaryCheckFailed.Codespace(), res[0].Codespace, "%s: %s", c.name, res[0].Log)
		require.Equal(t, distrotypes.ErrSummaryCheckFailed.ABCICode(), res[0].Code, "%s: %s", c.name, res[0].Log)
		require.Contains(t, res[0].Log, c.reason, c.name)
		for _, other := range emission.Reasons() {
			if other != c.reason {
				require.NotContains(t, res[0].Log, other, c.name)
			}
		}

		v, dl, e := c.lower(c.validator, c.delegator, c.extended)
		lower := stakingVote(t, agent.String(), snap.Height, c.name+", one aTSC lower", v, dl, e)
		require.True(t, lower.Summary.RewardTotal.Equal(allocation.Sub(one)), c.name)
		res = env.nextBlock(5*time.Second, env.encode(env.signTx(agentPriv, nil, env.gasLimit(lower), nil, lower)))
		require.Zero(t, res[0].Code, "%s, one aTSC lower: %s", c.name, res[0].Log)
		require.True(t, env.balance(agent).IsZero(), "%s: the zero-fee votes paid nothing", c.name)
		stored, err := env.app.DistroKeeper.Votes.Get(env.ctx, collections.Join4(DistroTypeStaking, day, uint32(1), operator))
		require.NoError(t, err, c.name)
		require.Equal(t, env.ctx.BlockHeight()-1, stored.Height, "%s: the vote one aTSC lower is the operator's vote", c.name)
	}
	require.NoError(t, env.app.DistroKeeper.CheckInvariants(env.ctx))
}

// seedActiveNodeOf writes node, an active trust node operated by op, into
// network state, as seedActiveAgentNode does for an address with no key.
func seedActiveNodeOf(t *testing.T, env *gaslessEnv, op, node string) {
	t.Helper()
	nk := env.app.NetworkKeeper
	now := env.ctx.BlockTime()
	require.NoError(t, nk.Nodes.Set(env.ctx, node, networktypes.Node{
		Address: node, Operator: op, ActivatedBy: v4_3Addr("key of " + op),
		Type: trustNodeType, Status: networktypes.NodeActive, LastActiveTime: now, LastStatusTime: now,
	}))
	require.NoError(t, nk.OperatorNodes.Set(env.ctx, collections.Join(op, node)))
	require.NoError(t, nk.Operators.Set(env.ctx, op))
}

// summaryCheckAfter is TSC's summary check that gives no reason while *on is
// false: it lets a test cast votes on a summary TSC's check refuses, as votes
// cast before a software upgrade that changed the check would be, and then
// turn TSC's check on for the tally.
type summaryCheckAfter struct {
	distrotypes.SummaryCheck
	on *bool
}

// CheckSummary implements distrotypes.SummaryCheck.
func (c summaryCheckAfter) CheckSummary(distributionType string, day uint32, s distrotypes.DistributionSummary) ([]string, error) {
	if !*c.on {
		return nil, nil
	}
	return c.SummaryCheck.CheckSummary(distributionType, day, s)
}

// A root that meets every enabled group but whose summary TSC's check
// refuses is not approved: the tally runs, records the round as not
// approved with TSC's own reason, and its distribution_tallied event gives
// that root as blocked_root and TSC's reason, as itself, in blocked_reasons.
// The votes are cast while the check gives no reason (summaryCheckAfter),
// and TSC's check is on for the tally.
func TestDistroTallySummaryCheckRefusesRoot(t *testing.T) {
	prev := distroSummary
	t.Cleanup(func() { distroSummary = prev })
	on := new(bool)
	distroSummary = func() distrotypes.SummaryCheck { return summaryCheckAfter{SummaryCheck: DistroSummaryCheck, on: on} }

	useDistroLocalFirstDate(t, v4_3FirstDate)
	env := setupGaslessEnv(t)
	chainApp := env.app
	day := dayOf(t, v4_3FirstDate)
	env.runToDayAfter(v4_3FirstDate, 5*time.Second)
	key := collections.Join(DistroTypeStaking, day)
	d, err := chainApp.DistroKeeper.Distributions.Get(env.ctx, key)
	require.NoError(t, err)
	require.Equal(t, distrotypes.StatusVoting, d.Status)
	snap, err := chainApp.DistroKeeper.Snapshots.Get(env.ctx, day)
	require.NoError(t, err)

	// Every validator and the one trusted operator vote for one root, whose
	// staking.validator is one aTSC over its limit.
	member := v4_3Addr("summary check trusted operator")
	require.NoError(t, chainApp.DistroKeeper.TrustedOperators.Set(env.ctx, member))
	vals, err := chainApp.StakingKeeper.GetBondedValidatorsByPower(env.ctx)
	require.NoError(t, err)
	voters := []string{member}
	for _, v := range vals {
		bz, err := sdk.ValAddressFromBech32(v.GetOperator())
		require.NoError(t, err)
		voters = append(voters, sdk.AccAddress(bz).String())
	}
	one := math.OneInt()
	validators := mustDistroAmount(summaryValidatorsLimit)
	vote := stakingVote(t, "", snap.Height, "validators over",
		validators.Add(one), mustDistroAmount(summaryStandardLimit).Sub(validators).Sub(one), mustDistroAmount(summaryExtendedLimit))
	reasons, err := DistroSummaryCheck.CheckSummary(DistroTypeStaking, day, vote.Summary)
	require.NoError(t, err)
	require.Equal(t, []string{"tsc.staking.validator_over_limit"}, reasons, "TSC's check refuses the summary")

	ms := distrokeeper.NewMsgServerImpl(chainApp.DistroKeeper)
	for _, op := range voters {
		agent := seedActiveAgentNode(t, env, op)
		_, err := ms.AuthorizeVotingAgent(env.ctx, &distrotypes.MsgAuthorizeVotingAgent{Operator: op, Agent: agent})
		require.NoError(t, err)
		m := *vote
		m.Agent = agent
		votetest.Seal(&m, gaslessTestChainID, 3)
		_, err = ms.Vote(env.ctx, &m)
		require.NoError(t, err, "vote of %s, cast while the check gives no reason", op)
	}
	env.nextBlock(time.Minute)

	// TSC's check is on for the tally.
	*on = true
	var events []abci.Event
	require.NotNil(t, d.NextTallyTime)
	if env.ctx.BlockTime().Before(*d.NextTallyTime) {
		events = append(events, nextBlockEvents(env, d.NextTallyTime.Sub(env.ctx.BlockTime())+time.Second)...)
	}
	events = append(events, nextBlockEvents(env, 5*time.Second)...)
	events = append(events, nextBlockEvents(env, 5*time.Second)...)
	rec, err := chainApp.DistroKeeper.Tallies.Get(env.ctx, collections.Join3(DistroTypeStaking, day, uint32(1)))
	require.NoError(t, err, "the tally ran")
	require.False(t, rec.Approved, "a root TSC's summary check refuses is not approved")
	require.Equal(t, []string{"tsc.staking.validator_over_limit"}, rec.BlockedReasons, "the tally records TSC's own reason, as itself")
	require.Equal(t, vote.Root, rec.BlockedRoot, "the root every group met is the one blocked")
	require.Empty(t, rec.ApprovedRoot)
	d, err = chainApp.DistroKeeper.Distributions.Get(env.ctx, key)
	require.NoError(t, err)
	require.Equal(t, distrotypes.StatusVoting, d.Status)
	require.NotNil(t, d.NextTallyTime, "the date is tallied again later")

	// The tally's one distribution_tallied event, with the Event
	// reference's fields in its order, under the words an indexer reads.
	var tallied [][][2]string
	for _, e := range events {
		require.NotEqual(t, "tally_run", e.Type, "the tally event's earlier name")
		if e.Type != "distribution_tallied" {
			continue
		}
		var attrs [][2]string
		for _, a := range e.Attributes {
			attrs = append(attrs, [2]string{a.Key, a.Value})
		}
		if len(attrs) >= 2 && attrs[0] == [2]string{"distribution_type", DistroTypeStaking} && attrs[1] == [2]string{"date", v4_3FirstDate} {
			tallied = append(tallied, attrs)
		}
	}
	require.Equal(t, distrotypes.EventTypeDistributionTallied, "distribution_tallied")
	require.Equal(t, [][][2]string{{
		{"distribution_type", DistroTypeStaking},
		{"date", v4_3FirstDate},
		{"round", "1"},
		{"approved", "false"},
		{"approved_root", ""},
		{"blocked_root", hex.EncodeToString(vote.Root)},
		{"blocked_reasons", "tsc.staking.validator_over_limit"},
		{"next_tally_time", d.NextTallyTime.UTC().Format(time.RFC3339Nano)},
		// Added by the SDK to every event of the block step.
		{"mode", "BeginBlock"},
	}}, tallied, "the distribution_tallied event gives the blocked root and TSC's reason")
	require.NoError(t, chainApp.DistroKeeper.CheckInvariants(env.ctx))
}

// nextBlockEvents is gaslessEnv.nextBlock for a block with no transaction,
// returning the block's events.
func nextBlockEvents(env *gaslessEnv, step time.Duration) []abci.Event {
	env.t.Helper()
	h, tm := env.ctx.BlockHeight(), env.ctx.BlockTime()
	res, err := env.app.FinalizeBlock(&abci.RequestFinalizeBlock{Height: h, Time: tm})
	require.NoError(env.t, err)
	_, err = env.app.Commit()
	require.NoError(env.t, err)
	env.ctx = env.app.NewUncachedContext(false, cmtproto.Header{Height: h + 1, ChainID: gaslessTestChainID, Time: tm.Add(step)})
	return res.Events
}
