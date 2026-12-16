package app

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"

	distrokeeper "github.com/nodelabs-sdk/nodelabs/x/distro/keeper"
	"github.com/nodelabs-sdk/nodelabs/x/distro/merkle"
	"github.com/nodelabs-sdk/nodelabs/x/distro/testutil/votetest"
	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"

	nanorewardskeeper "github.com/TrustedSmartChain/tsc/v4/x/nanorewards/keeper"
	nanorewardstypes "github.com/TrustedSmartChain/tsc/v4/x/nanorewards/types"
)

// Held Nano rewards through the whole path on a mainnet-shaped chain: the
// v4.3 upgrade on 2026-12-01 with the first date on the upgrade day and the
// supply check on with base 0 (mainnet's supply config), and a Nano license
// of the holder that started 2026-09-07, whose hold period is over on
// 2026-12-06 (start + 90). The validator and a trusted member approve a
// 2026-12-01 network distribution through agents whose tree pays:
//
//	leaf 0: the holder a Nano reward held under hold_start_date 2026-09-07;
//	leaf 1: the holder a Nano reward with no hold_start_date (released);
//	leaf 2: someone else a Trust reward.
//
// It is finalized on 2026-12-04. Then:
//   - leaf 0 is refused with both of TSC's reasons, too_early and
//     not_released (ErrRewardsIneligible); with skip_ineligible, leaves 1
//     and 2, which TSC's check never refuses, are paid and leaf 0 is skipped
//     with its reasons;
//   - a release by an account without tsc.rewards.nano.release is refused,
//     and so, once the owner grants the action, is a release before
//     2026-12-06 (ErrNanoHoldPeriodNotOver);
//   - on 2026-12-06 leaf 0 is refused for not_released alone; the release,
//     a signed tx in a real block, pays the normal fee (a zero-fee one is
//     refused) and stores the release;
//   - the supply check refuses the claim one aTSC over the schedule's total
//     through 2026-12-05 and lets it through at exactly that total;
//   - leaf 0 pays, and the date closes; claiming it again is
//     ErrRewardsAlreadyPaid, or skipped with skip_already_paid.
func TestV4_3NanoRewardClaimAgainstItsRelease(t *testing.T) {
	useDistroLocalSupply(t, "check=true,base=0")
	const (
		upgradeDate = "2026-12-01"
		startDate   = "2026-09-07"
		holdOver    = "2026-12-06"
	)
	require.Equal(t, upgradeDate, gaslessTestBlockTime.Format("2006-01-02"))
	env, ctx, _ := setupV4_3At(t, upgradeDate, time.Time{})
	chainApp := env.app
	holder := sdk.AccAddress([]byte("v4.3 nano claimant.."))
	other := sdk.AccAddress([]byte("v4.3 trust claimant."))
	seedNano(t, chainApp, ctx, holder, startDate, 1)

	applyV4_3(t, chainApp, ctx)
	sc := chainApp.DistroKeeper.GetConfig().Supply
	require.True(t, sc.Check, "the supply check is on")
	require.True(t, sc.Base.IsZero())
	firstDay, start, over := dayOf(t, upgradeDate), dayOf(t, startDate), dayOf(t, holdOver)
	require.Equal(t, start+90, over)
	through, err := DistroLimitRules.ScheduledEmissionThrough(ctx, firstDay-1)
	require.NoError(t, err)
	require.Equal(t, through.String(), chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount.String(),
		"the upgrade leaves the supply at the schedule's total through the day before the first date")

	member := v4_3Addr("nano claim trusted member")
	addTrustedMembersByGrant(t, chainApp, ctx, v4_3Addr("nano claim operator"), member)
	env.nextBlock(5 * time.Second)

	// The tree.
	held := math.NewIntWithDecimal(25, 18) // 25 TSC, a multiple of 10^10
	free := math.NewIntWithDecimal(3, 18)
	trust := math.NewIntWithDecimal(2, 18)
	attr, err := distrotypes.EncodeAttribute(distrotypes.AttributeKind_ATTRIBUTE_KIND_DATE, startDate)
	require.NoError(t, err)
	amounts := []math.Int{held, free, trust}
	recipients := []sdk.AccAddress{holder, holder, other}
	rtypes := []string{DistroRewardNodeNano, DistroRewardNodeNano, DistroRewardNodeTrust}
	attrs := [][]string{{startDate}, {""}, nil}
	attrWords := [][]*merkle.Word{{&attr}, {nil}, nil}
	leaves := map[uint64]merkle.RewardLeaf{}
	for i := range amounts {
		w, err := merkle.AddressWord(recipients[i])
		require.NoError(t, err)
		leaves[uint64(i)] = merkle.RewardLeaf{
			ChainIDHash: distrotypes.ChainIDHash(gaslessTestChainID), DistributionTypeID: merkle.TypeIDWord(DistroTypeNetwork),
			Day: uint64(firstDay), Index: uint64(i), Recipient: w, RewardTypeID: merkle.TypeIDWord(rtypes[i]),
			Amount: amounts[i].BigInt(), AttributesHash: merkle.AttributesHash(attrWords[i]),
		}
	}
	require.Equal(t, merkle.ZeroWord, leaves[1].AttributesHash, "no value: the attributes hash is zero")
	root, aunts := sparseRewardsTree(t, 3, leaves)
	item := func(i int) distrotypes.ClaimItem {
		it := distrotypes.ClaimItem{DistributionType: DistroTypeNetwork, Day: upgradeDate, Index: uint64(i),
			Recipient: recipients[i].String(), RewardType: rtypes[i], Amount: amounts[i], Attributes: attrs[i]}
		for _, w := range aunts[uint64(i)] {
			it.Proof = append(it.Proof, w.Bytes())
		}
		require.NoError(t, merkle.VerifyRewardProof(root, 3, leaves[uint64(i)], aunts[uint64(i)]))
		return it
	}

	// The distribution opens after midnight; the validator and the trusted
	// member vote for the tree through agents.
	end := mustTime(t, upgradeDate).Add(24*time.Hour + time.Minute)
	for env.ctx.BlockTime().Before(end) {
		env.nextBlock(6 * time.Hour)
	}
	env.nextBlock(5 * time.Second)
	key := collections.Join(DistroTypeNetwork, firstDay)
	d, err := chainApp.DistroKeeper.Distributions.Get(env.ctx, key)
	require.NoError(t, err)
	require.Equal(t, distrotypes.StatusVoting, d.Status)
	snap, err := chainApp.DistroKeeper.Snapshots.Get(env.ctx, firstDay)
	require.NoError(t, err)
	vals, err := chainApp.StakingKeeper.GetBondedValidatorsByPower(env.ctx)
	require.NoError(t, err)
	voters := []string{member}
	for _, v := range vals {
		bz, err := sdk.ValAddressFromBech32(v.GetOperator())
		require.NoError(t, err)
		voters = append(voters, sdk.AccAddress(bz).String())
	}
	vote := votetest.New("", DistroTypeNetwork, upgradeDate, d.Round, DistroAlgorithmVersion, snap.Height, "nano claim",
		distrotypes.RewardTypeAmount{RewardType: DistroRewardNodeNano, Amount: held.Add(free)},
		distrotypes.RewardTypeAmount{RewardType: DistroRewardNodeTrust, Amount: trust})
	vote.RewardsRoot = root.Bytes()
	vote.Summary.RewardCount = 3
	vote.Summary.RewardDenom = DistroRewardDenom
	ms := distrokeeper.NewMsgServerImpl(chainApp.DistroKeeper)
	for _, op := range voters {
		agent := seedActiveAgentNode(t, env, op)
		_, err := ms.AuthorizeVotingAgent(env.ctx, &distrotypes.MsgAuthorizeVotingAgent{Operator: op, Agent: agent})
		require.NoError(t, err)
		m := *vote
		m.Agent = agent
		votetest.Seal(&m, gaslessTestChainID, 3)
		_, err = ms.Vote(env.ctx, &m)
		require.NoError(t, err, "vote of %s", op)
	}
	env.nextBlock(time.Minute)
	if env.ctx.BlockTime().Before(d.NextTallyTime) {
		env.nextBlock(d.NextTallyTime.Sub(env.ctx.BlockTime()) + time.Second)
	}
	env.nextBlock(5 * time.Second)
	d, err = chainApp.DistroKeeper.Distributions.Get(env.ctx, key)
	require.NoError(t, err)
	require.Equal(t, distrotypes.StatusApproved, d.Status)
	params, err := chainApp.DistroKeeper.GetParams(env.ctx)
	require.NoError(t, err)
	env.nextBlock(params.Finalization.ChallengePeriod + time.Minute)
	for i := 0; i < 3; i++ {
		env.nextBlock(5 * time.Second)
	}
	d, err = chainApp.DistroKeeper.Distributions.Get(env.ctx, key)
	require.NoError(t, err)
	require.Equal(t, distrotypes.StatusFinalized, d.Status)
	require.True(t, env.ctx.BlockTime().Before(mustTime(t, holdOver)), "finalized before the hold period is over, at %s", env.ctx.BlockTime())

	claimer := v4_3Addr("nano claim sender")
	claim := func(skipIneligible, skipPaid bool, idx ...int) *distrotypes.MsgClaim {
		m := &distrotypes.MsgClaim{Claimer: claimer, SkipIneligible: skipIneligible, SkipAlreadyPaid: skipPaid}
		for _, i := range idx {
			m.Items = append(m.Items, item(i))
		}
		return m
	}
	tryClaim := func(m *distrotypes.MsgClaim) (*distrotypes.MsgClaimResponse, error) {
		cctx, _ := env.ctx.CacheContext()
		return ms.Claim(cctx, m)
	}
	reasonsOf := func(m *distrotypes.MsgClaim) []string {
		m.SkipIneligible = true
		res, err := tryClaim(m)
		require.NoError(t, err)
		require.Len(t, res.Results, 1)
		require.Equal(t, distrotypes.ClaimResult_CLAIM_RESULT_INELIGIBLE, res.Results[0].Result)
		return res.Results[0].Reasons
	}

	// Before the hold period is over: both reasons.
	_, err = tryClaim(claim(false, false, 0))
	require.ErrorIs(t, err, distrotypes.ErrRewardsIneligible)
	require.ErrorContains(t, err, nanorewardstypes.ReasonTooEarly)
	require.ErrorContains(t, err, nanorewardstypes.ReasonNotReleased)
	require.Equal(t, []string{nanorewardstypes.ReasonTooEarly, nanorewardstypes.ReasonNotReleased}, reasonsOf(claim(false, false, 0)))

	// With skip_ineligible the reward with no date and the Trust reward pay.
	res, err := ms.Claim(env.ctx, claim(true, false, 0, 1, 2))
	require.NoError(t, err)
	require.Len(t, res.Results, 3)
	require.Equal(t, distrotypes.ClaimResult_CLAIM_RESULT_INELIGIBLE, res.Results[0].Result)
	require.Equal(t, []string{nanorewardstypes.ReasonTooEarly, nanorewardstypes.ReasonNotReleased}, res.Results[0].Reasons)
	require.Equal(t, distrotypes.ClaimResult_CLAIM_RESULT_PAID, res.Results[1].Result)
	require.Equal(t, distrotypes.ClaimResult_CLAIM_RESULT_PAID, res.Results[2].Result)
	require.Equal(t, free.Add(trust).String(), res.AmountPaid.Amount.String())
	require.Equal(t, free.String(), env.balance(holder).String())
	require.Equal(t, trust.String(), env.balance(other).String())

	// Releases: refused without the action, then, with it, before the hold
	// period is over.
	releaser, releaserPriv := env.operator, env.operatorPriv
	release := &nanorewardstypes.MsgReleaseNanoRewards{Signer: releaser.String(),
		Releases: []nanorewardstypes.NanoRewardReleaseItem{{Operator: holder.String(), HoldStartDate: startDate}}}
	nms := nanorewardskeeper.NewMsgServerImpl(chainApp.NanoRewardsKeeper)
	cctx, _ := env.ctx.CacheContext()
	_, err = nms.ReleaseNanoRewards(cctx, release)
	require.ErrorIs(t, err, distrotypes.ErrUnauthorized, "no tsc.rewards.nano.release")
	grantDistroAction(t, chainApp, env.ctx, releaser.String(), nanorewardstypes.ActionRelease)
	cctx, _ = env.ctx.CacheContext()
	_, err = nms.ReleaseNanoRewards(cctx, release)
	require.ErrorIs(t, err, nanorewardstypes.ErrNanoHoldPeriodNotOver)

	// On the day the hold period is over, before the release: not_released
	// alone.
	env.nextBlock(mustTime(t, holdOver).Add(time.Hour).Sub(env.ctx.BlockTime()))
	env.nextBlock(5 * time.Second)
	require.Equal(t, holdOver, env.ctx.BlockTime().Format("2006-01-02"))
	require.Equal(t, []string{nanorewardstypes.ReasonNotReleased}, reasonsOf(claim(false, false, 0)))

	// The release, as a signed tx: a zero fee is refused; the normal fee
	// goes through.
	const releaseGas = 300_000
	fee := sdk.NewCoins(sdk.NewCoin(BaseDenom, env.baseFee.MulInt64(releaseGas).TruncateInt()))
	txRes := env.nextBlock(5*time.Second, env.encode(env.signTx(releaserPriv, nil, releaseGas, nil, release)))
	require.Equal(t, sdkerrors.ErrInsufficientFee.ABCICode(), txRes[0].Code, txRes[0].Log)
	txRes = env.nextBlock(5*time.Second, env.encode(env.signTx(releaserPriv, fee, releaseGas, nil, release)))
	require.Zero(t, txRes[0].Code, txRes[0].Log)
	var released int
	for _, e := range txRes[0].Events {
		if e.Type == "nanorewards.v1.EventNanoRewardsReleased" {
			released++
		}
	}
	require.Equal(t, 1, released, "one event for the one pair released")
	ok, err := chainApp.NanoRewardsKeeper.IsReleased(env.ctx, holder, start)
	require.NoError(t, err)
	require.True(t, ok)
	q, err := nanorewardskeeper.NewQuerier(chainApp.NanoRewardsKeeper).NanoRewardReleases(env.ctx, &nanorewardstypes.QueryNanoRewardReleasesRequest{Operator: holder.String()})
	require.NoError(t, err)
	require.Len(t, q.Releases, 1)
	require.Equal(t, holder.String(), q.Releases[0].Operator)
	require.Equal(t, start, q.Releases[0].HoldStartDate)
	require.Equal(t, releaser.String(), q.Releases[0].ReleasedBy)

	// The supply check: base 0 plus the schedule's total through yesterday,
	// 2026-12-05, is the most the supply may be after the claim.
	limit, err := DistroLimitRules.ScheduledEmissionThrough(env.ctx, over-1)
	require.NoError(t, err)
	require.Equal(t, aTSCOf("7186.85831622").MulRaw(int64(over-1-DistroOriginDay+1)).String(), limit.String())
	supply := chainApp.BankKeeper.GetSupply(env.ctx, BaseDenom).Amount
	room := limit.Sub(supply).Sub(held)
	require.True(t, room.IsPositive(), "room %s", room)
	for _, tc := range []struct {
		raise math.Int
		ok    bool
	}{{room.AddRaw(1), false}, {room, true}} {
		cctx, _ := env.ctx.CacheContext()
		raiseSupply(t, chainApp, cctx, tc.raise)
		_, err := ms.Claim(cctx, claim(false, false, 0))
		if tc.ok {
			require.NoError(t, err, "a supply of exactly the limit after the claim")
			require.Equal(t, limit.String(), chainApp.BankKeeper.GetSupply(cctx, BaseDenom).Amount.String())
		} else {
			require.ErrorIs(t, err, distrotypes.ErrSupplyExceedsSchedule)
		}
	}

	// Released: leaf 0 pays, and the date closes.
	res, err = ms.Claim(env.ctx, claim(false, false, 0))
	require.NoError(t, err)
	require.Len(t, res.Results, 1)
	require.Equal(t, distrotypes.ClaimResult_CLAIM_RESULT_PAID, res.Results[0].Result)
	require.Equal(t, held.String(), res.AmountPaid.Amount.String())
	require.Equal(t, held.Add(free).String(), env.balance(holder).String())
	require.Equal(t, supply.Add(held).String(), chainApp.BankKeeper.GetSupply(env.ctx, BaseDenom).Amount.String())
	d, err = chainApp.DistroKeeper.Distributions.Get(env.ctx, key)
	require.NoError(t, err)
	require.Equal(t, distrotypes.StatusClosed, d.Status)

	_, err = tryClaim(claim(false, false, 0))
	require.ErrorIs(t, err, distrotypes.ErrRewardsAlreadyPaid)
	res, err = ms.Claim(env.ctx, claim(false, true, 0))
	require.NoError(t, err, "skip_already_paid skips it")
	require.Equal(t, distrotypes.ClaimResult_CLAIM_RESULT_ALREADY_PAID, res.Results[0].Result)
	require.True(t, res.AmountPaid.Amount.IsZero())
	require.Equal(t, held.Add(free).String(), env.balance(holder).String())
	require.NoError(t, chainApp.DistroKeeper.CheckInvariants(env.ctx))
	require.NoError(t, chainApp.LicenseKeeper.CheckInvariants(env.ctx))
}
