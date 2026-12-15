package app

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"

	distrokeeper "github.com/nodelabs-sdk/nodelabs/x/distro/keeper"
	"github.com/nodelabs-sdk/nodelabs/x/distro/merkle"
	"github.com/nodelabs-sdk/nodelabs/x/distro/testutil/votetest"
	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"
	licensekeeper "github.com/nodelabs-sdk/nodelabs/x/license/keeper"
	licensetypes "github.com/nodelabs-sdk/nodelabs/x/license/types"
)

// A Nano reward through the whole path on a mainnet-shaped chain: the v4.3
// upgrade on 2026-12-01 with the first date on the upgrade day and the
// supply check on with base 0 (mainnet's supply config), and a Nano license
// that started 2026-09-07, so the upgrade holds it under 2026-12-06 (start
// + 90). The validator and a trusted member approve a 2026-12-01 network
// distribution through agents whose tree pays the holder a Nano reward
// carrying available_date 2026-12-06, and it is finalized on 2026-12-04.
//
//   - Before 2026-12-06 the claim fails (ErrClaimRuleNotMet) and the release
//     is refused (ErrHoldNotReleasable).
//   - On 2026-12-06, before the release, the claim still fails.
//   - After the release, the supply check refuses the claim when the supply
//     after it would be one aTSC above the schedule's total through
//     2026-12-05 (ErrSupplyExceedsSchedule), and lets it through at exactly
//     that total.
//   - The claim pays the holder, and claiming the same leaf again skips it
//     and pays nothing.
func TestV4_3NanoRewardClaimAgainstItsHold(t *testing.T) {
	useDistroLocalSupply(t, "check=true,base=0")
	const (
		upgradeDate = "2026-12-01"
		startDate   = "2026-09-07"
		holdDate    = "2026-12-06"
	)
	require.Equal(t, upgradeDate, gaslessTestBlockTime.Format("2006-01-02"))
	env, ctx, _ := setupV4_3At(t, upgradeDate, time.Time{})
	chainApp := env.app
	holder := sdk.AccAddress([]byte("v4.3 nano claimant.."))
	seedNano(t, chainApp, ctx, holder, startDate, 1)

	applyV4_3(t, chainApp, ctx)
	sc := chainApp.DistroKeeper.GetConfig().Supply
	require.True(t, sc.Check, "the supply check is on")
	require.True(t, sc.Base.IsZero())
	firstDay, hold := dayOf(t, upgradeDate), dayOf(t, holdDate)
	through, err := DistroLimitRules.ScheduledEmissionThrough(ctx, firstDay-1)
	require.NoError(t, err)
	require.Equal(t, through.String(), chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount.String(),
		"the upgrade leaves the supply at the schedule's total through the day before the first date")
	held, err := chainApp.LicenseKeeper.LicenseHolds.Get(ctx, collections.Join3(holder.String(), DistroNanoLicenseType, hold))
	require.NoError(t, err, "the license is held under start + 90")
	require.False(t, held.Released)

	member := v4_3Addr("nano claim trusted member")
	addTrustedMembersByGrant(t, chainApp, ctx, v4_3Addr("nano claim operator"), member)
	env.nextBlock(5 * time.Second)

	// The tree: the Nano reward at index 0, and one more leaf.
	amount := math.NewIntWithDecimal(25, 18) // 25 TSC, a multiple of 10^10
	attr, err := distrotypes.EncodeAttribute(distrotypes.AttributeKind_ATTRIBUTE_KIND_DATE, holdDate)
	require.NoError(t, err)
	recipient, err := merkle.AddressWord(holder)
	require.NoError(t, err)
	leaf := merkle.RewardLeaf{
		ChainIDHash: distrotypes.ChainIDHash(gaslessTestChainID), DistributionTypeID: merkle.TypeIDWord(DistroTypeNetwork),
		Day: uint64(firstDay), Index: 0, Recipient: recipient, RewardTypeID: merkle.TypeIDWord(DistroRewardNodeNano),
		Amount: amount.BigInt(), AttributesHash: merkle.AttributesHash([]merkle.Word{attr}),
	}
	root, aunts := sparseRewardsTree(t, 2, map[uint64]merkle.RewardLeaf{0: leaf})
	item := distrotypes.ClaimItem{DistributionType: DistroTypeNetwork, Day: upgradeDate, Index: 0,
		Recipient: holder.String(), RewardType: DistroRewardNodeNano, Amount: amount,
		Attributes: []string{holdDate}}
	for _, w := range aunts[0] {
		item.Proof = append(item.Proof, w.Bytes())
	}
	require.NoError(t, merkle.VerifyRewardProof(root, 2, leaf, aunts[0]))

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
		distrotypes.RewardTypeAmount{RewardType: DistroRewardNodeNano, Amount: amount})
	vote.RewardsRoot = root.Bytes()
	vote.Summary.RewardCount = 2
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
	require.True(t, env.ctx.BlockTime().Before(mustTime(t, holdDate)), "finalized before the hold day, at %s", env.ctx.BlockTime())

	claimer := v4_3Addr("nano claim sender")
	claim := &distrotypes.MsgClaim{Claimer: claimer, Items: []distrotypes.ClaimItem{item}}
	tryClaim := func() (*distrotypes.MsgClaimResponse, error) {
		cctx, _ := env.ctx.CacheContext()
		return ms.Claim(cctx, claim)
	}
	releaser := v4_3Addr("nano hold releaser")
	require.NoError(t, chainApp.LicenseKeeper.Grants.Set(env.ctx, releaser, licensetypes.ActionReleaseHold, DistroNanoLicenseType))
	release := &licensetypes.MsgReleaseLicenseHold{Releaser: releaser, Holder: holder.String(),
		LicenseTypeId: DistroNanoLicenseType, HoldDate: holdDate, ExpectedCount: 1}
	lms := licensekeeper.NewMsgServerImpl(chainApp.LicenseKeeper)

	// Before the hold day: the claim fails, and the hold cannot be released.
	_, err = tryClaim()
	require.ErrorIs(t, err, distrotypes.ErrClaimRuleNotMet)
	cctx, _ := env.ctx.CacheContext()
	_, err = lms.ReleaseLicenseHold(cctx, release)
	require.ErrorIs(t, err, licensetypes.ErrHoldNotReleasable)

	// On the hold day, before the release, the claim still fails.
	env.nextBlock(mustTime(t, holdDate).Add(time.Hour).Sub(env.ctx.BlockTime()))
	env.nextBlock(5 * time.Second)
	require.Equal(t, holdDate, env.ctx.BlockTime().Format("2006-01-02"))
	_, err = tryClaim()
	require.ErrorIs(t, err, distrotypes.ErrClaimRuleNotMet)

	_, err = lms.ReleaseLicenseHold(env.ctx, release)
	require.NoError(t, err)
	held, err = chainApp.LicenseKeeper.LicenseHolds.Get(env.ctx, collections.Join3(holder.String(), DistroNanoLicenseType, hold))
	require.NoError(t, err)
	require.True(t, held.Released)

	// The supply check: base 0 plus the schedule's total through yesterday,
	// 2026-12-05, is the most the supply may be after the claim.
	limit, err := DistroLimitRules.ScheduledEmissionThrough(env.ctx, hold-1)
	require.NoError(t, err)
	require.Equal(t, aTSCOf("7186.85831622").MulRaw(int64(hold-1-DistroOriginDay+1)).String(), limit.String())
	supply := chainApp.BankKeeper.GetSupply(env.ctx, BaseDenom).Amount
	room := limit.Sub(supply).Sub(amount)
	require.True(t, room.IsPositive(), "room %s", room)
	for _, tc := range []struct {
		raise math.Int
		ok    bool
	}{{room.AddRaw(1), false}, {room, true}} {
		cctx, _ := env.ctx.CacheContext()
		raiseSupply(t, chainApp, cctx, tc.raise)
		_, err := ms.Claim(cctx, claim)
		if tc.ok {
			require.NoError(t, err, "a supply of exactly the limit after the claim")
			require.Equal(t, limit.String(), chainApp.BankKeeper.GetSupply(cctx, BaseDenom).Amount.String())
		} else {
			require.ErrorIs(t, err, distrotypes.ErrSupplyExceedsSchedule)
		}
	}

	// The claim pays, once.
	res, err := ms.Claim(env.ctx, claim)
	require.NoError(t, err)
	require.Len(t, res.Claimed, 1)
	require.Empty(t, res.Skipped)
	require.Equal(t, amount.String(), res.AmountClaimed.Amount.String())
	require.Equal(t, amount.String(), env.balance(holder).String())
	require.Equal(t, supply.Add(amount).String(), chainApp.BankKeeper.GetSupply(env.ctx, BaseDenom).Amount.String())

	res, err = ms.Claim(env.ctx, claim)
	require.NoError(t, err, "claiming a paid leaf again skips it")
	require.Empty(t, res.Claimed)
	require.Len(t, res.Skipped, 1)
	require.True(t, res.AmountClaimed.Amount.IsZero())
	require.Equal(t, amount.String(), env.balance(holder).String())
	require.NoError(t, chainApp.DistroKeeper.CheckInvariants(env.ctx))
	require.NoError(t, chainApp.LicenseKeeper.CheckInvariants(env.ctx))
}
