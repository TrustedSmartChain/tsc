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

// The v4.3 upgrade seeds no trusted operator, on any chain: the real members
// are added by MsgAddTrustedOperators on upgrade day, and their addresses are
// kept out of this repository (the owner's decision, 2026-12-09). The
// handler says so in its log. Governance (the module authority) can still
// add members after it.
func TestV4_3SeedsNoTrustedOperators(t *testing.T) {
	env, ctx, _ := setupV4_3(t)
	chainApp := env.app
	applyV4_3(t, chainApp, ctx)
	require.Empty(t, storedTrustedOperators(t, chainApp, ctx), "the upgrade seeds no trusted operator")

	members := v4_3TrustedOperators()
	addTrustedOperatorsByAuthority(t, chainApp, ctx, members...)
	require.ElementsMatch(t, members, storedTrustedOperators(t, chainApp, ctx))
}

// The launch-day procedure on the upgraded chain, as it will run on mainnet:
// the owner, without a grant of its own, cannot add; the owner grants
// trusted.operators.add and the grantee adds the members by
// MsgAddTrustedOperators; trusted.operators.add does not allow a removal; the
// owner grants trusted.operators.remove and the grantee removes one; a
// revoked trusted.operators.add is refused at once. Neither
// message is fee-exempt.
func TestV4_3LaunchDayTrustedOperators(t *testing.T) {
	env, ctx, _ := setupV4_3(t)
	chainApp := env.app
	applyV4_3(t, chainApp, ctx)
	require.Empty(t, storedTrustedOperators(t, chainApp, ctx))

	members := []string{v4_3Addr("launch day trusted 1"), v4_3Addr("launch day trusted 2")}
	owner := distroOwnerOf(t, chainApp, ctx)
	ms := distrokeeper.NewMsgServerImpl(chainApp.DistroKeeper)
	_, err := ms.AddTrustedOperators(ctx, &distrotypes.MsgAddTrustedOperators{Signer: owner, Operators: members})
	require.ErrorIs(t, err, distrotypes.ErrUnauthorized, "the owner without the grant")

	operator := v4_3Addr("launch day operator")
	addTrustedOperatorsByGrant(t, chainApp, ctx, operator, members...)
	require.ElementsMatch(t, members, storedTrustedOperators(t, chainApp, ctx))

	_, err = ms.RemoveTrustedOperators(ctx, &distrotypes.MsgRemoveTrustedOperators{Signer: operator, Operators: members[:1]})
	require.ErrorIs(t, err, distrotypes.ErrUnauthorized, "trusted.operators.add does not allow a removal")
	grantDistroAction(t, chainApp, ctx, operator, distrotypes.ActionTrustedRemove)
	_, err = ms.RemoveTrustedOperators(ctx, &distrotypes.MsgRemoveTrustedOperators{Signer: operator, Operators: members[:1]})
	require.NoError(t, err)
	require.Equal(t, members[1:], storedTrustedOperators(t, chainApp, ctx))

	_, err = ms.RevokeAccess(ctx, &distrotypes.MsgRevokeAccess{Owner: owner, Grantee: operator,
		Actions: []accesstypes.ActionScope{{Action: distrotypes.ActionTrustedAdd}}})
	require.NoError(t, err)
	_, err = ms.AddTrustedOperators(ctx, &distrotypes.MsgAddTrustedOperators{Signer: operator, Operators: members[:1]})
	require.ErrorIs(t, err, distrotypes.ErrUnauthorized, "a revoked trusted.operators.add")
	require.Equal(t, members[1:], storedTrustedOperators(t, chainApp, ctx))

	require.False(t, chainApp.FeeExemptGate.IsFeeExempt(sdk.MsgTypeURL(&distrotypes.MsgAddTrustedOperators{})))
	require.False(t, chainApp.FeeExemptGate.IsFeeExempt(sdk.MsgTypeURL(&distrotypes.MsgRemoveTrustedOperators{})))
}

// The handler's read-back refuses a stored trusted operator: the upgrade must
// leave the set empty.
func TestCheckDistroTrustedOperatorsStored(t *testing.T) {
	env, ctx, _ := setupV4_3(t)
	chainApp := env.app
	applyV4_3(t, chainApp, ctx)
	require.NoError(t, chainApp.checkDistroTrustedOperatorsStored(ctx))
	require.NoError(t, chainApp.DistroKeeper.TrustedOperators.Set(ctx, v4_3Addr("stray member")))
	require.ErrorContains(t, chainApp.checkDistroTrustedOperatorsStored(ctx), "want none")
}

// storedTrustedOperators is the distro trusted voter group's members, in key
// order.
func storedTrustedOperators(t *testing.T, chainApp *ChainApp, ctx sdk.Context) []string {
	t.Helper()
	var out []string
	require.NoError(t, chainApp.DistroKeeper.TrustedOperators.Walk(ctx, nil, func(m string) (bool, error) {
		out = append(out, m)
		return false, nil
	}))
	return out
}

// addTrustedOperatorsByAuthority adds members to the trusted voter group by
// MsgAddTrustedOperators signed by the module authority (governance).
func addTrustedOperatorsByAuthority(t *testing.T, chainApp *ChainApp, ctx sdk.Context, members ...string) {
	t.Helper()
	ms := distrokeeper.NewMsgServerImpl(chainApp.DistroKeeper)
	_, err := ms.AddTrustedOperators(ctx, &distrotypes.MsgAddTrustedOperators{Signer: chainApp.DistroKeeper.GetAuthority(), Operators: members})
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

// grantDistroAction has the distro owner grant grantee an action (no scope) by
// MsgGrantAccess.
func grantDistroAction(t *testing.T, chainApp *ChainApp, ctx sdk.Context, grantee, action string) {
	t.Helper()
	ms := distrokeeper.NewMsgServerImpl(chainApp.DistroKeeper)
	_, err := ms.GrantAccess(ctx, &distrotypes.MsgGrantAccess{Owner: distroOwnerOf(t, chainApp, ctx), Grantee: grantee,
		Grants: []accesstypes.ActionScopes{{Action: action}}})
	require.NoError(t, err)
}

// addTrustedOperatorsByGrant adds members to the trusted voter group the way
// launch day does: the owner grants operator trusted.operators.add, and
// operator sends
// MsgAddTrustedOperators.
func addTrustedOperatorsByGrant(t *testing.T, chainApp *ChainApp, ctx sdk.Context, operator string, members ...string) {
	t.Helper()
	grantDistroAction(t, chainApp, ctx, operator, distrotypes.ActionTrustedAdd)
	ms := distrokeeper.NewMsgServerImpl(chainApp.DistroKeeper)
	_, err := ms.AddTrustedOperators(ctx, &distrotypes.MsgAddTrustedOperators{Signer: operator, Operators: members})
	require.NoError(t, err)
}

// The launch voter groups (DistroVoterGroups: validator and trusted enabled,
// license and stakeholder disabled), with two trusted operators added after
// the upgrade as launch day does (addTrustedOperatorsByGrant): the first
// date's network distribution is approved only when the validators (51% of
// the power) and at least 51% of the trusted operators vote for its root: with
// two members, both. Validators alone, trusted operators alone, license
// holders alone (however many: the license group is off, so their votes are
// counted and carry no weight in the outcome), license holders with the
// trusted operators, and the validators with one of the two
// trusted operators are each not enough. With no member
// added, nothing is approved, whoever votes.
func TestV4_3LaunchVoterGroupsApproval(t *testing.T) {
	g := DistroConfig().Voting.Groups
	require.True(t, g.Validator.Enabled && g.TrustedOperator.Enabled && !g.License.Enabled && !g.Stakeholder.Enabled,
		"the cases are written for the launch groups: %+v", g)
	for _, tc := range []struct {
		name                          string
		validators, trusted, licenses int // how many of each vote (licenses: holders)
		approved                      bool
	}{
		{"validators and every trusted operator", 1, 2, 0, true},
		{"validators, every trusted operator and the license holders", 1, 2, 60, true},
		{"validators and one of two trusted operators", 1, 1, 60, false},
		{"validators alone", 1, 0, 0, false},
		{"trusted operators alone", 0, 2, 0, false},
		{"license holders alone", 0, 0, 60, false},
		{"license holders and every trusted operator", 0, 2, 60, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.approved, launchGroupsApprove(t, 2, tc.validators, tc.trusted, tc.licenses))
		})
	}
	t.Run("no member added: validators and every license holder", func(t *testing.T) {
		require.False(t, launchGroupsApprove(t, 0, 1, 0, 60))
	})
}

// The trusted threshold is 0.51 (TSC design decision D-25 of 2026-12-21):
// with five trusted operators, three voting for the root is enough and two is
// not, however much validator power agrees (here all of it, and every
// license holder too).
func TestV4_3TrustedThresholdIs51Percent(t *testing.T) {
	require.True(t, DistroConfig().Voting.Groups.TrustedOperator.Threshold.Equal(math.LegacyMustNewDecFromStr("0.51")), "the trusted threshold is 0.51")
	for _, tc := range []struct {
		trusted  int
		approved bool
	}{
		{5, true},
		{3, true},
		{2, false},
	} {
		t.Run(fmt.Sprintf("5 members, %d vote", tc.trusted), func(t *testing.T) {
			require.Equal(t, tc.approved, launchGroupsApprove(t, 5, 1, tc.trusted, 60))
		})
	}
}

// The launch groups' thresholds as the tally applies them (TSC D-10 to
// D-12, D-25): validator power at 51% of the eligible power is enough and
// just under it is not; three of five trusted operators is enough and two is
// not, and of 100 members 51 is enough and 50 is not.
// The chain tests above run one validator, so the validator split is
// checked here against the module's own rule.
func TestDistroLaunchThresholds(t *testing.T) {
	g := DistroConfig().Voting.Groups
	require.True(t, g.Validator.Threshold.Equal(math.LegacyMustNewDecFromStr("0.51")), "the validator threshold is 0.51")
	require.True(t, g.TrustedOperator.Threshold.Equal(math.LegacyMustNewDecFromStr("0.51")), "the trusted threshold is 0.51")
	require.NoError(t, distrotypes.ValidateVoterGroupSettings(g))
	for _, tc := range []struct {
		name    string
		power   int64
		members uint64
		trusted uint64
		met     bool
	}{
		{"51% of the power, every trusted operator", 5_100, 5, 5, true},
		{"50.99% of the power, every trusted operator", 5_099, 5, 5, false},
		{"all the power, 3 of 5 trusted operators", 10_000, 5, 3, true},
		{"all the power, 2 of 5 trusted operators", 10_000, 5, 2, false},
		{"51% of the power, 3 of 5 trusted operators", 5_100, 5, 3, true},
		{"all the power, 1 of 2 trusted operators", 10_000, 2, 1, false},
		{"all the power, 51 of 100 trusted operators", 10_000, 100, 51, true},
		{"all the power, 50 of 100 trusted operators", 10_000, 100, 50, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eligible := distrotypes.EligibleTotals{LicenseWeight: math.LegacyNewDec(20_000), ValidatorPower: math.NewInt(10_000),
				Stake: math.NewInt(1_000_000), TrustedOperatorCount: tc.members}
			rt := distrotypes.RootTally{LicenseWeight: math.LegacyZeroDec(), ValidatorWeight: math.NewInt(tc.power),
				StakeholderWeight: math.ZeroInt(), TrustedOperatorWeight: math.NewIntFromUint64(tc.trusted)}
			require.Equal(t, tc.met, distrotypes.NewTallyVoterGroups(g, eligible).RootMeets(rt))
		})
	}
}

// launchGroupsApprove upgrades a fresh chain to v4.3 with the first date on
// the upgrade day, adds nMembers trusted operators after it as launch day
// does (addTrustedOperatorsByGrant; none when nMembers is 0), runs blocks
// past midnight, has
// the given numbers of validators, trusted operators and license holders (60
// extra holders of one trust license each are seeded) vote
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
		licensetest.SeedActiveLicenses(t, chainApp.LicenseKeeper, ctx, h, DistroTrustLicenseType, 1)
		licenseHolders = append(licenseHolders, h)
	}
	applyV4_3(t, chainApp, ctx)
	require.Empty(t, storedTrustedOperators(t, chainApp, ctx))
	if nMembers > 0 {
		addTrustedOperatorsByGrant(t, chainApp, ctx, v4_3Addr("launch operator"), members...)
	}
	env.nextBlock(5 * time.Second)

	firstDay := dayOf(t, upgradeDate)
	env.runToDayAfter(upgradeDate, 5*time.Second)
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

	vote := votetest.New("", DistroTypeNetwork, upgradeDate, 1, DistroAlgorithm, snap.Height, "tsc",
		votetest.Total(DistroRewardNodeTrust, 700), votetest.Total(DistroRewardNodeNano, 300))
	vote.Summary.RewardDenom = DistroRewardDenom
	voteThroughAgentsAndTally(t, env, voters, vote, d)
	d, err = chainApp.DistroKeeper.Distributions.Get(env.ctx, collections.Join(DistroTypeNetwork, firstDay))
	require.NoError(t, err)
	rec, err := chainApp.DistroKeeper.Tallies.Get(env.ctx, collections.Join3(DistroTypeNetwork, firstDay, d.Round))
	require.NoError(t, err, "the tally ran")
	votes := 0
	require.NoError(t, chainApp.DistroKeeper.Votes.Walk(env.ctx, nil, func(k collections.Quad[string, uint32, uint32, string], _ distrotypes.Vote) (bool, error) {
		if k.K1() == DistroTypeNetwork && k.K2() == firstDay && k.K3() == d.Round {
			votes++
		}
		return false, nil
	}))
	require.Equal(t, len(voters), votes, "every vote is stored, with or without weight")
	require.NotNil(t, rec.VoterGroups.TrustedOperator, "the trusted operator group is enabled")
	require.Equal(t, int64(len(members)), rec.VoterGroups.TrustedOperator.TotalEligibleWeight.Int64(), "the tally counted the trusted operators")
	require.Nil(t, rec.VoterGroups.License, "the license group is disabled")
	require.Nil(t, rec.VoterGroups.Stakeholder, "the stakeholder group is disabled")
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
