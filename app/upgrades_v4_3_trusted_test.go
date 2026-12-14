package app

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"

	accesstypes "github.com/nodelabs-sdk/nodelabs/access/types"
	distrokeeper "github.com/nodelabs-sdk/nodelabs/x/distro/keeper"
	"github.com/nodelabs-sdk/nodelabs/x/distro/testutil/votetest"
	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"
	licensetest "github.com/nodelabs-sdk/nodelabs/x/license/testutil/keeper"
	networktypes "github.com/nodelabs-sdk/nodelabs/x/network/types"
)

// The v4.3 upgrade seeds no trusted member, on any chain: the real members
// are added by MsgAddTrustedMembers on upgrade day, and their addresses are
// kept out of this repository (the owner's decision, 2026-12-09). The
// handler says so in its log. Governance (the module authority) can still
// add members after it.
func TestV4_3SeedsNoTrustedMembers(t *testing.T) {
	env, ctx, _ := setupV4_3(t)
	chainApp := env.app
	applyV4_3(t, chainApp, ctx)
	require.Empty(t, storedTrustedMembers(t, chainApp, ctx), "the upgrade seeds no trusted member")

	members := v4_3TrustedMembers()
	addTrustedMembersByAuthority(t, chainApp, ctx, members...)
	require.ElementsMatch(t, members, storedTrustedMembers(t, chainApp, ctx))
}

// The launch-day procedure on the upgraded chain, as it will run on mainnet:
// the owner, without a grant of its own, cannot add; the owner grants
// trusted.add and the grantee adds the members by MsgAddTrustedMembers;
// trusted.add does not allow a removal; the owner grants trusted.remove and
// the grantee removes one; a revoked trusted.add is refused at once. Neither
// message is fee-exempt.
func TestV4_3LaunchDayTrustedMembers(t *testing.T) {
	env, ctx, _ := setupV4_3(t)
	chainApp := env.app
	applyV4_3(t, chainApp, ctx)
	require.Empty(t, storedTrustedMembers(t, chainApp, ctx))

	members := []string{v4_3Addr("launch day trusted 1"), v4_3Addr("launch day trusted 2")}
	owner := distroOwnerOf(t, chainApp, ctx)
	ms := distrokeeper.NewMsgServerImpl(chainApp.DistroKeeper)
	_, err := ms.AddTrustedMembers(ctx, &distrotypes.MsgAddTrustedMembers{Signer: owner, Members: members})
	require.ErrorIs(t, err, distrotypes.ErrUnauthorized, "the owner without the grant")

	operator := v4_3Addr("launch day operator")
	addTrustedMembersByGrant(t, chainApp, ctx, operator, members...)
	require.ElementsMatch(t, members, storedTrustedMembers(t, chainApp, ctx))

	_, err = ms.RemoveTrustedMembers(ctx, &distrotypes.MsgRemoveTrustedMembers{Signer: operator, Members: members[:1]})
	require.ErrorIs(t, err, distrotypes.ErrUnauthorized, "trusted.add does not allow a removal")
	grantDistroAction(t, chainApp, ctx, operator, distrotypes.ActionTrustedRemove)
	_, err = ms.RemoveTrustedMembers(ctx, &distrotypes.MsgRemoveTrustedMembers{Signer: operator, Members: members[:1]})
	require.NoError(t, err)
	require.Equal(t, members[1:], storedTrustedMembers(t, chainApp, ctx))

	_, err = ms.RevokeAccess(ctx, &distrotypes.MsgRevokeAccess{Owner: owner, Grantee: operator,
		Actions: []accesstypes.ActionScope{{Action: distrotypes.ActionTrustedAdd}}})
	require.NoError(t, err)
	_, err = ms.AddTrustedMembers(ctx, &distrotypes.MsgAddTrustedMembers{Signer: operator, Members: members[:1]})
	require.ErrorIs(t, err, distrotypes.ErrUnauthorized, "a revoked trusted.add")
	require.Equal(t, members[1:], storedTrustedMembers(t, chainApp, ctx))

	require.False(t, chainApp.FeeExemptGate.IsFeeExempt(sdk.MsgTypeURL(&distrotypes.MsgAddTrustedMembers{})))
	require.False(t, chainApp.FeeExemptGate.IsFeeExempt(sdk.MsgTypeURL(&distrotypes.MsgRemoveTrustedMembers{})))
}

// The handler's read-back refuses a stored trusted member: the upgrade must
// leave the set empty.
func TestCheckDistroTrustedMembersStored(t *testing.T) {
	env, ctx, _ := setupV4_3(t)
	chainApp := env.app
	applyV4_3(t, chainApp, ctx)
	require.NoError(t, chainApp.checkDistroTrustedMembersStored(ctx))
	require.NoError(t, chainApp.DistroKeeper.TrustedMembers.Set(ctx, v4_3Addr("stray member")))
	require.ErrorContains(t, chainApp.checkDistroTrustedMembersStored(ctx), "want none")
}

// storedTrustedMembers is the distro trusted voter group's members, in key
// order.
func storedTrustedMembers(t *testing.T, chainApp *ChainApp, ctx sdk.Context) []string {
	t.Helper()
	var out []string
	require.NoError(t, chainApp.DistroKeeper.TrustedMembers.Walk(ctx, nil, func(m string) (bool, error) {
		out = append(out, m)
		return false, nil
	}))
	return out
}

// addTrustedMembersByAuthority adds members to the trusted voter group by
// MsgAddTrustedMembers signed by the module authority (governance).
func addTrustedMembersByAuthority(t *testing.T, chainApp *ChainApp, ctx sdk.Context, members ...string) {
	t.Helper()
	ms := distrokeeper.NewMsgServerImpl(chainApp.DistroKeeper)
	_, err := ms.AddTrustedMembers(ctx, &distrotypes.MsgAddTrustedMembers{Signer: chainApp.DistroKeeper.GetAuthority(), Members: members})
	require.NoError(t, err)
}

// distroOwnerOf is the distro module's owner, which the v4.3 upgrade set.
func distroOwnerOf(t *testing.T, chainApp *ChainApp, ctx sdk.Context) string {
	t.Helper()
	p, err := chainApp.DistroKeeper.Params.Get(ctx)
	require.NoError(t, err)
	require.NotEmpty(t, p.Owner)
	return p.Owner
}

// grantDistroAction has the distro owner grant grantee an unscoped action by
// MsgGrantAccess.
func grantDistroAction(t *testing.T, chainApp *ChainApp, ctx sdk.Context, grantee, action string) {
	t.Helper()
	ms := distrokeeper.NewMsgServerImpl(chainApp.DistroKeeper)
	_, err := ms.GrantAccess(ctx, &distrotypes.MsgGrantAccess{Owner: distroOwnerOf(t, chainApp, ctx), Grantee: grantee,
		Grants: []accesstypes.ActionScopes{{Action: action}}})
	require.NoError(t, err)
}

// addTrustedMembersByGrant adds members to the trusted voter group the way
// launch day does: the owner grants operator trusted.add, and operator sends
// MsgAddTrustedMembers.
func addTrustedMembersByGrant(t *testing.T, chainApp *ChainApp, ctx sdk.Context, operator string, members ...string) {
	t.Helper()
	grantDistroAction(t, chainApp, ctx, operator, distrotypes.ActionTrustedAdd)
	ms := distrokeeper.NewMsgServerImpl(chainApp.DistroKeeper)
	_, err := ms.AddTrustedMembers(ctx, &distrotypes.MsgAddTrustedMembers{Signer: operator, Members: members})
	require.NoError(t, err)
}

// The launch voter groups (DistroParams: validator and trusted enabled,
// license and stakeholder disabled), with two trusted members added after
// the upgrade as launch day does (addTrustedMembersByGrant): the first
// date's network distribution is approved only when the validators (51% of
// the power) and at least 75% of the trusted members vote for its root: with
// two members, both. Validators alone, trusted members alone, license
// holders alone (however many, and however much license weight), license
// holders with the trusted members, and the validators with one of the two
// trusted members are each not enough. With no member
// added, nothing is approved, whoever votes.
func TestV4_3LaunchVoterGroupsApproval(t *testing.T) {
	g := DistroParams().Voting.Groups
	require.True(t, g.Validator.Enabled && g.Trusted.Enabled && !g.License.Enabled && !g.Stakeholder.Enabled,
		"the cases are written for the launch groups: %+v", g)
	for _, tc := range []struct {
		name                          string
		validators, trusted, licenses int // how many of each vote (licenses: holders)
		approved                      bool
	}{
		{"validators and every trusted member", 1, 2, 0, true},
		{"validators, every trusted member and the license holders", 1, 2, 60, true},
		{"validators and one of two trusted members", 1, 1, 60, false},
		{"validators alone", 1, 0, 0, false},
		{"trusted members alone", 0, 2, 0, false},
		{"license holders alone", 0, 0, 60, false},
		{"license holders and every trusted member", 0, 2, 60, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.approved, launchGroupsApprove(t, 2, tc.validators, tc.trusted, tc.licenses))
		})
	}
	t.Run("no member added: validators and every license holder", func(t *testing.T) {
		require.False(t, launchGroupsApprove(t, 0, 1, 0, 60))
	})
}

// The trusted threshold is 0.75 (TSC design decisions D-11 and D-12, the
// owner's confirmation of 2026-12-11): with four trusted members, three
// voting for the root is enough and two is not, however much validator
// power agrees (here all of it, and every license holder too).
func TestV4_3TrustedThresholdIs75Percent(t *testing.T) {
	require.True(t, DistroParams().Voting.Groups.Trusted.Threshold.Equal(math.LegacyMustNewDecFromStr("0.75")), "the trusted threshold is 0.75")
	for _, tc := range []struct {
		trusted  int
		approved bool
	}{
		{4, true},
		{3, true},
		{2, false},
	} {
		t.Run(fmt.Sprintf("4 members, %d vote", tc.trusted), func(t *testing.T) {
			require.Equal(t, tc.approved, launchGroupsApprove(t, 4, 1, tc.trusted, 60))
		})
	}
}

// The launch groups' thresholds as the tally applies them (TSC D-10 to
// D-12): validator power at 51% of the eligible power is enough and just
// under it is not; three of four trusted members is enough and two is not.
// The chain tests above run one validator, so the validator split is
// checked here against the module's own rule.
func TestDistroLaunchThresholds(t *testing.T) {
	g := DistroParams().Voting.Groups
	require.True(t, g.Validator.Threshold.Equal(math.LegacyMustNewDecFromStr("0.51")), "the validator threshold is 0.51")
	inForce := distrotypes.VoterGroupsInForce{LicenseGroup: g.License, ValidatorGroup: g.Validator,
		TrustedGroup: g.Trusted, StakeholderGroup: g.Stakeholder}
	require.NoError(t, distrotypes.ValidateGroupsInForce(inForce))
	eligible := distrotypes.EligibleTotals{LicenseWeight: math.NewInt(20_000), ValidatorPower: math.NewInt(10_000),
		Stake: math.NewInt(1_000_000), TrustedMemberCount: 4}
	for _, tc := range []struct {
		name    string
		power   int64
		trusted uint64
		met     bool
	}{
		{"51% of the power, every trusted member", 5_100, 4, true},
		{"50.99% of the power, every trusted member", 5_099, 4, false},
		{"all the power, 3 of 4 trusted members", 10_000, 3, true},
		{"all the power, 2 of 4 trusted members", 10_000, 2, false},
		{"51% of the power, 3 of 4 trusted members", 5_100, 3, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := distrotypes.RootTally{LicenseWeight: math.ZeroInt(), ValidatorPower: math.NewInt(tc.power),
				Stake: math.ZeroInt(), TrustedVotes: tc.trusted}
			require.Equal(t, tc.met, distrotypes.RootMeetsGroups(rt, eligible, inForce))
		})
	}
}

// launchGroupsApprove upgrades a fresh chain to v4.3 with the first date on
// the upgrade day, adds nMembers trusted members after it as launch day
// does (addTrustedMembersByGrant; none when nMembers is 0), runs blocks
// past midnight, has
// the given numbers of validators, trusted members and license holders (60
// extra holders of 400 trust licenses each, above the cap, are seeded) vote
// for one root of the first date's network distribution through agents,
// runs to its tally, and reports whether it was approved.
func launchGroupsApprove(t *testing.T, nMembers, validators, trusted, holders int) bool {
	t.Helper()
	upgradeDate := gaslessTestBlockTime.Format("2006-01-02")
	env, ctx, _ := setupV4_3At(t, upgradeDate, time.Time{})
	var members []string
	for i := 1; i <= nMembers; i++ {
		members = append(members, v4_3Addr(fmt.Sprintf("launch trusted %d", i)))
	}
	chainApp := env.app
	var licenseHolders []string
	for i := 0; i < 60; i++ {
		h := v4_3Addr("launch holder " + string(rune('A'+i)))
		licensetest.SeedActiveLicenses(t, chainApp.LicenseKeeper, ctx, h, DistroTrustLicenseType, 400)
		licenseHolders = append(licenseHolders, h)
	}
	applyV4_3(t, chainApp, ctx)
	require.Empty(t, storedTrustedMembers(t, chainApp, ctx))
	if nMembers > 0 {
		addTrustedMembersByGrant(t, chainApp, ctx, v4_3Addr("launch operator"), members...)
	}
	env.nextBlock(5 * time.Second)

	firstDay := dayOf(t, upgradeDate)
	end := mustTime(t, upgradeDate).Add(24*time.Hour + time.Minute)
	for env.ctx.BlockTime().Before(end) {
		env.nextBlock(6 * time.Hour)
	}
	env.nextBlock(5 * time.Second)
	snap, err := chainApp.DistroKeeper.Snapshots.Get(env.ctx, firstDay)
	require.NoError(t, err)
	d, err := chainApp.DistroKeeper.Distributions.Get(env.ctx, collections.Join(DistroTypeNetwork, firstDay))
	require.NoError(t, err)
	require.Equal(t, distrotypes.StatusVoting, d.Status)

	vals, err := chainApp.StakingKeeper.GetBondedValidatorsByPower(env.ctx)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(vals), validators)
	if validators > 0 {
		// One validator here: when it votes, all the validator power agrees.
		require.Len(t, vals, validators)
	}
	var voters []string
	for _, v := range vals[:validators] {
		bz, err := sdk.ValAddressFromBech32(v.GetOperator())
		require.NoError(t, err)
		voters = append(voters, sdk.AccAddress(bz).String())
	}
	voters = append(voters, members[:trusted]...)
	voters = append(voters, licenseHolders[:holders]...)

	ms := distrokeeper.NewMsgServerImpl(chainApp.DistroKeeper)
	vote := votetest.New("", DistroTypeNetwork, upgradeDate, 1, DistroAlgorithmVersion, snap.Height, "tsc",
		votetest.Total(DistroRewardNodeTrust, 700), votetest.Total(DistroRewardNodeNano, 300))
	for _, op := range voters {
		agent := seedActiveAgentNode(t, env, op)
		_, err := ms.AuthorizeVotingAgent(env.ctx, &distrotypes.MsgAuthorizeVotingAgent{Operator: op, Agent: agent})
		require.NoError(t, err)
		m := *vote
		m.Agent = agent
		m.Summary.RewardDenom = DistroRewardDenom
		votetest.Seal(&m, gaslessTestChainID, 3)
		_, err = ms.Vote(env.ctx, &m)
		require.NoError(t, err, "vote of %s", op)
	}
	env.nextBlock(time.Minute)
	if env.ctx.BlockTime().Before(d.NextTallyTime) {
		env.nextBlock(d.NextTallyTime.Sub(env.ctx.BlockTime()) + time.Second)
	}
	env.nextBlock(5 * time.Second)
	d, err = chainApp.DistroKeeper.Distributions.Get(env.ctx, collections.Join(DistroTypeNetwork, firstDay))
	require.NoError(t, err)
	rec, err := chainApp.DistroKeeper.TallyRecords.Get(env.ctx, collections.Join3(DistroTypeNetwork, firstDay, d.Round))
	require.NoError(t, err, "the tally ran")
	require.Equal(t, uint64(len(voters)), rec.VotesCounted, "every vote is counted, with or without weight")
	require.Equal(t, uint64(len(members)), rec.TrustedMemberCount)
	require.NoError(t, chainApp.DistroKeeper.CheckInvariants(env.ctx))
	return d.Status == distrotypes.StatusApproved
}

// seedActiveAgentNode writes an active trust node operated by op, its
// would-be voting agent, into network state and returns its address.
func seedActiveAgentNode(t *testing.T, env *gaslessEnv, op string) string {
	t.Helper()
	nk := env.app.NetworkKeeper
	agent := v4_3Addr("agent of " + op)
	now := env.ctx.BlockTime()
	require.NoError(t, nk.Nodes.Set(env.ctx, agent, networktypes.Node{
		Address: agent, Operator: op, ActivatedBy: v4_3Addr("key of " + op),
		Type: trustNodeType, Status: networktypes.NodeActive, LastActiveTime: now, LastStatusTime: now,
	}))
	require.NoError(t, nk.OperatorNodes.Set(env.ctx, collections.Join(op, agent)))
	require.NoError(t, nk.Operators.Set(env.ctx, op))
	return agent
}
