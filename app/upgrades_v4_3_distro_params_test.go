package app

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"

	accesstypes "github.com/nodelabs-sdk/nodelabs/access/types"
	distrokeeper "github.com/nodelabs-sdk/nodelabs/x/distro/keeper"
	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"
)

// After ReplaceEarlierModule the handler reads the params back and refuses
// the upgrade, changing nothing, unless they are exactly DistroParams with
// the network's owner and a challenge bond: here the genesis it writes is
// made to carry other params (distroGenesisParams), each one the module
// itself accepts.
func TestV4_3RefusesParamsOtherThanTSCs(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(p *distrotypes.Params)
		want   string
	}{
		{"bond unset", func(p *distrotypes.Params) { p.Challenges.Bond = sdk.Coin{} }, "the stored distro params are not TSC's"},
		{"another bond", func(p *distrotypes.Params) { p.Challenges.Bond = sdk.NewCoin(DistroRewardDenom, math.NewInt(1)) }, "the stored distro params are not TSC's"},
		{"another destination", func(p *distrotypes.Params) {
			p.Challenges.Slashing.Destination = distrotypes.SlashDestination_SLASH_DESTINATION_BURN
		}, "the stored distro params are not TSC's"},
		{"another voting period", func(p *distrotypes.Params) { p.Approval.VotingPeriod = 5 * time.Hour }, "the stored distro params are not TSC's"},
		{"another challenge window", func(p *distrotypes.Params) { p.Finalization.MinChallengeWindow = 96 * time.Hour }, "the stored distro params are not TSC's"},
		{"no challenge window", func(p *distrotypes.Params) { p.Finalization.MinChallengeWindow = 0 }, "the stored distro params are not TSC's"},
		{"another agent limit", func(p *distrotypes.Params) { p.Voting.Agents.MaxVotesPerRound = 4 }, "the stored distro params are not TSC's"},
	} {
		t.Run(c.name, func(t *testing.T) {
			env, ctx, _ := setupV4_3(t)
			prev := distroGenesisParams
			t.Cleanup(func() { distroGenesisParams = prev })
			distroGenesisParams = func() distrotypes.Params {
				p := DistroParams()
				c.change(&p)
				return p
			}
			requireV4_3Refused(t, env.app, ctx, c.want)
		})
	}

	// The check itself, on the upgraded state: another owner is refused too.
	env, ctx, _ := setupV4_3(t)
	applyV4_3(t, env.app, ctx)
	stored, err := env.app.DistroKeeper.GetParams(ctx)
	require.NoError(t, err)
	require.NoError(t, env.app.checkDistroParamsStored(ctx, stored.Owner, nil))
	require.ErrorContains(t, env.app.checkDistroParamsStored(ctx, env.operator.String(), nil), "the stored distro params are not TSC's")
}

// The community-pool route as wired on TSC, on the upgraded app: the owner
// grants the challenge actions by MsgGrantAccess after the upgrade (the
// upgrade grants none), a challenge is filed on the first network date once
// it opens, paying the 100 TSC bond, and a rejection that slashes all of it
// raises the community pool by exactly 100 TSC, leaves nothing of it in the
// bond account (distro_bonds, which holds it until the ruling) and changes
// no supply. An uphold returns exactly 100 TSC to the challenger. No bond
// moves through the distro module account.
//
// The messages go through the distro module's message server on the app's
// own keepers rather than in signed transactions: a transaction's fee, and
// the inflation each block mints, also reach the community pool and the
// supply, so exact figures need the messages alone. The dates open in real
// blocks.
func TestV4_3ChallengeBondToCommunityPool(t *testing.T) {
	env, ctx, _ := setupV4_3(t)
	chainApp := env.app

	// On a chain not in distroNetworks the distro owner is x/license's
	// owner: make it a key this test holds, so the owner's grant is a
	// message it can send.
	owner, challenger, reviewer := randomAddress(t, 20), randomAddress(t, 20), randomAddress(t, 20)
	lp, err := chainApp.LicenseKeeper.GetParams(ctx)
	require.NoError(t, err)
	lp.Owner = owner.String()
	require.NoError(t, chainApp.LicenseKeeper.Params.Set(ctx, lp))
	for _, a := range []sdk.AccAddress{owner, challenger, reviewer} {
		chainApp.AccountKeeper.SetAccount(ctx, chainApp.AccountKeeper.NewAccountWithAddress(ctx, a))
	}
	// 220 TSC from the funded operator: two bonds and some over.
	require.NoError(t, chainApp.BankKeeper.SendCoins(ctx, env.operator, challenger,
		sdk.NewCoins(sdk.NewCoin(BaseDenom, math.NewIntWithDecimal(220, 18)))))

	applyV4_3(t, chainApp, ctx)
	env.ctx = ctx

	params, err := chainApp.DistroKeeper.GetParams(ctx)
	require.NoError(t, err)
	require.Equal(t, owner.String(), params.Owner)
	bond := DistroChallengeBond()
	require.Equal(t, bond, params.Challenges.Bond)
	require.Equal(t, "100000000000000000000", bond.Amount.String(), "the bond is 100 TSC")
	grants, err := chainApp.DistroKeeper.Grants.Export(ctx)
	require.NoError(t, err)
	require.Empty(t, grants, "the upgrade grants nothing")

	ms := distrokeeper.NewMsgServerImpl(chainApp.DistroKeeper)
	var scopes []accesstypes.ActionScopes
	for _, a := range []string{distrotypes.ActionChallengeReview, distrotypes.ActionChallengeReject, distrotypes.ActionChallengeUphold} {
		scopes = append(scopes, accesstypes.ActionScopes{Action: a})
	}
	_, err = ms.GrantAccess(env.ctx, &distrotypes.MsgGrantAccess{Owner: owner.String(), Grantee: reviewer.String(), Grants: scopes})
	require.NoError(t, err)

	// Blocks run to the day after the first date: its distributions open.
	env.runToDayAfter(v4_3FirstDate, time.Second)
	firstDay := dayOf(t, v4_3FirstDate)

	maddr := authtypes.NewModuleAddress(distrotypes.BondAccountName)
	distroAddr := authtypes.NewModuleAddress(distrotypes.ModuleName)
	balance := func(a sdk.AccAddress) math.Int { return chainApp.BankKeeper.GetBalance(env.ctx, a, BaseDenom).Amount }
	pool := func() math.LegacyDec {
		fp, err := chainApp.DistrKeeper.FeePool.Get(env.ctx)
		require.NoError(t, err)
		return fp.CommunityPool.AmountOf(BaseDenom)
	}
	supply := func() math.Int { return chainApp.BankKeeper.GetSupply(env.ctx, BaseDenom).Amount }
	date := distrotypes.DateFromDay(firstDay)
	distroBefore := balance(distroAddr)
	file := func() uint64 {
		t.Helper()
		before, held := balance(challenger), balance(maddr)
		// A filing must state the bond it pays, the current one exactly.
		_, err := ms.FileChallenge(env.ctx, &distrotypes.MsgFileChallenge{
			Challenger: challenger.String(), DistributionType: DistroTypeNetwork, Date: date,
			Bond: sdk.NewCoin(BaseDenom, bond.Amount.SubRaw(1)), Summary: "node X is paid twice",
		})
		require.ErrorIs(t, err, distrotypes.ErrChallengeBondMismatch, "a bond other than the current one")
		require.Equal(t, before, balance(challenger), "a refused filing takes nothing")
		res, err := ms.FileChallenge(env.ctx, &distrotypes.MsgFileChallenge{
			Challenger: challenger.String(), DistributionType: DistroTypeNetwork, Date: date,
			Bond: bond, Summary: "node X is paid twice",
			Evidence: &distrotypes.EvidenceInput{Summary: "the tree pays node X at two indexes"},
		})
		require.NoError(t, err, "the bond is set, so a challenge can be filed")
		require.Equal(t, before.Sub(bond.Amount), balance(challenger), "filing takes the bond")
		require.Equal(t, held.Add(bond.Amount), balance(maddr), "the bond account holds the bond")
		require.Equal(t, distroBefore, balance(distroAddr), "no bond moves through the distro module account")
		_, err = ms.ReviewChallenge(env.ctx, &distrotypes.MsgReviewChallenge{Signer: reviewer.String(), ChallengeId: res.ChallengeId,
			DistributionType: DistroTypeNetwork, Date: date})
		require.NoError(t, err)
		return res.ChallengeId
	}

	// A rejection that slashes the whole bond: all of it to the community
	// pool.
	heldBefore, supplyBefore, poolBefore, challengerBefore := balance(maddr), supply(), pool(), balance(challenger)
	id := file()
	_, err = ms.RejectChallenge(env.ctx, &distrotypes.MsgRejectChallenge{Signer: reviewer.String(), ChallengeId: id,
		DistributionType: DistroTypeNetwork, Date: date, SlashFraction: math.LegacyOneDec(), ResolutionSummary: "the tree is correct"})
	require.NoError(t, err)
	require.Equal(t, math.LegacyNewDecFromInt(bond.Amount), pool().Sub(poolBefore), "the community pool rises by exactly 100 TSC")
	require.Equal(t, heldBefore, balance(maddr), "the bond account keeps nothing of the bond")
	require.Equal(t, distroBefore, balance(distroAddr), "no bond moves through the distro module account")
	require.Equal(t, supplyBefore, supply(), "no supply is minted or burned")
	require.Equal(t, challengerBefore.Sub(bond.Amount), balance(challenger))
	ch, err := chainApp.DistroKeeper.Challenges.Get(env.ctx, id)
	require.NoError(t, err)
	require.Equal(t, distrotypes.ChallengeRejected, ch.Status)

	// An uphold: the whole bond back to the challenger.
	poolBefore, challengerBefore = pool(), balance(challenger)
	id = file()
	_, err = ms.UpholdChallenge(env.ctx, &distrotypes.MsgUpholdChallenge{Signer: reviewer.String(), ChallengeId: id,
		DistributionType: DistroTypeNetwork, Date: date, ResolutionSummary: "double counted"})
	require.NoError(t, err)
	require.Equal(t, challengerBefore, balance(challenger), "the challenger has exactly the 100 TSC back")
	require.Equal(t, heldBefore, balance(maddr))
	require.Equal(t, poolBefore, pool())
	require.Equal(t, supplyBefore, supply())
	require.NoError(t, chainApp.DistroKeeper.CheckInvariants(env.ctx))
}
