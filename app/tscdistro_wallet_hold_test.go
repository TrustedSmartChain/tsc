package app

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"

	abci "github.com/cometbft/cometbft/abci/types"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"

	distrokeeper "github.com/nodelabs-sdk/nodelabs/x/distro/keeper"
	"github.com/nodelabs-sdk/nodelabs/x/distro/merkle"
	"github.com/nodelabs-sdk/nodelabs/x/distro/testutil/votetest"
	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"

	tscdistrokeeper "github.com/TrustedSmartChain/tsc/v4/x/tscdistro/keeper"
	tscdistrotypes "github.com/TrustedSmartChain/tsc/v4/x/tscdistro/types"
)

// Wallet holds on the upgraded chain, as signed transactions in real
// blocks (TSC D-26): the upgrade starts with none; a hold and a release
// each pay the normal fee (a zero-fee one is refused) and need their own
// action; the hold is stored in the tscdistro store at prefix 101 and
// nothing in the distro store changes; each emits its event; and the
// queries answer at a past height as the chain was then.
func TestV4_3WalletHoldsInRealBlocks(t *testing.T) {
	env, ctx, _ := setupV4_3(t)
	chainApp := env.app
	applyV4_3(t, chainApp, ctx)
	gs, err := chainApp.TSCDistroKeeper.ExportGenesis(ctx)
	require.NoError(t, err)
	require.Empty(t, gs.WalletHolds, "the upgrade starts with no hold")
	env.nextBlock(5 * time.Second)

	require.False(t, chainApp.FeeExemptGate.IsFeeExempt(sdk.MsgTypeURL(&tscdistrotypes.MsgHoldWallets{})))
	require.False(t, chainApp.FeeExemptGate.IsFeeExempt(sdk.MsgTypeURL(&tscdistrotypes.MsgReleaseWallets{})))

	a, b := sdk.AccAddress([]byte("tscdistro held a....")), sdk.AccAddress([]byte("tscdistro held b...."))
	hold := &tscdistrotypes.MsgHoldWallets{Signer: env.operator.String(), Wallets: []string{a.String(), b.String()}}
	release := &tscdistrotypes.MsgReleaseWallets{Signer: env.operator.String(), Wallets: []string{a.String()}}
	const gas = 300_000
	fee := sdk.NewCoins(sdk.NewCoin(BaseDenom, env.baseFee.MulInt64(gas).TruncateInt()))
	send := func(msg sdk.Msg, fee sdk.Coins) *abci.ExecTxResult {
		t.Helper()
		res := env.nextBlock(5*time.Second, env.encode(env.signTx(env.operatorPriv, fee, gas, nil, msg)))
		require.Len(t, res, 1)
		return res[0]
	}

	// Without the action: refused.
	res := send(hold, fee)
	require.Equal(t, distrotypes.ErrUnauthorized.ABCICode(), res.Code, res.Log)
	grantDistroAction(t, chainApp, env.ctx, env.operator.String(), tscdistrotypes.ActionWalletHold)
	env.nextBlock(5 * time.Second)
	// A zero fee: refused.
	res = send(hold, nil)
	require.Equal(t, sdkerrors.ErrInsufficientFee.ABCICode(), res.Code, res.Log)

	distroBefore := distroStoreKeys(t, chainApp, env.ctx)
	heldAt := env.ctx.BlockHeight()
	res = send(hold, fee)
	require.Zero(t, res.Code, res.Log)
	require.Equal(t, [][]abci.EventAttribute{
		walletEventAttrs(env.operator.String(), a.String()), walletEventAttrs(env.operator.String(), b.String()),
	}, eventAttrs(res.Events, "tscdistro.v1.EventWalletHeld"), "one event per wallet, with only the wallet and the signer")
	require.Equal(t, distroBefore, distroStoreKeys(t, chainApp, env.ctx), "nothing in the distro store changes")
	own := storeKeys(t, chainApp, env.ctx, tscdistrotypes.StoreKey)
	require.Len(t, own, 2)
	for k := range own {
		require.Equal(t, byte(101), k[0], "a hold not at prefix 101: %x", k)
	}

	// The release needs its own action.
	res = send(release, fee)
	require.Equal(t, distrotypes.ErrUnauthorized.ABCICode(), res.Code, res.Log)
	grantDistroAction(t, chainApp, env.ctx, env.operator.String(), tscdistrotypes.ActionWalletRelease)
	env.nextBlock(5 * time.Second)
	distroBefore = distroStoreKeys(t, chainApp, env.ctx) // with the new grant
	res = send(release, nil)
	require.Equal(t, sdkerrors.ErrInsufficientFee.ABCICode(), res.Code, res.Log)
	releasedAt := env.ctx.BlockHeight()
	res = send(release, fee)
	require.Zero(t, res.Code, res.Log)
	require.Equal(t, [][]abci.EventAttribute{walletEventAttrs(env.operator.String(), a.String())},
		eventAttrs(res.Events, "tscdistro.v1.EventWalletReleased"), "with only the wallet and the signer")
	require.Equal(t, distroBefore, distroStoreKeys(t, chainApp, env.ctx))

	queryOne := func(height int64, w sdk.AccAddress) (uint32, *tscdistrotypes.WalletHold) {
		t.Helper()
		bz, err := (&tscdistrotypes.QueryWalletHoldRequest{Wallet: w.String()}).Marshal()
		require.NoError(t, err)
		res, err := chainApp.Query(context.Background(), &abci.RequestQuery{Path: "/tscdistro.v1.Query/WalletHold", Data: bz, Height: height})
		require.NoError(t, err)
		if res.Code != 0 {
			return res.Code, nil
		}
		var out tscdistrotypes.QueryWalletHoldResponse
		require.NoError(t, out.Unmarshal(res.Value))
		return 0, &out.Hold
	}
	queryAll := func(height int64) []string {
		t.Helper()
		bz, err := (&tscdistrotypes.QueryWalletHoldsRequest{}).Marshal()
		require.NoError(t, err)
		res, err := chainApp.Query(context.Background(), &abci.RequestQuery{Path: "/tscdistro.v1.Query/WalletHolds", Data: bz, Height: height})
		require.NoError(t, err)
		require.Zero(t, res.Code, res.Log)
		var out tscdistrotypes.QueryWalletHoldsResponse
		require.NoError(t, out.Unmarshal(res.Value))
		var ws []string
		for _, h := range out.Holds {
			ws = append(ws, h.Wallet)
		}
		return ws
	}
	require.Empty(t, queryAll(heldAt-1), "before the hold")
	code, _ := queryOne(heldAt-1, a)
	require.NotZero(t, code, "not on hold before the hold")
	require.ElementsMatch(t, []string{a.String(), b.String()}, queryAll(heldAt))
	code, h := queryOne(heldAt, a)
	require.Zero(t, code)
	stored := tscdistrotypes.WalletHold{Wallet: a.String(), HeldBy: env.operator.String(), HeldHeight: heldAt, HeldTime: h.HeldTime}
	require.Equal(t, stored, *h, "the hold exactly: the wallet, who held it and the block, no reason")
	require.False(t, h.HeldTime.IsZero())
	require.ElementsMatch(t, []string{a.String(), b.String()}, queryAll(releasedAt-1), "before the release's block")
	require.Equal(t, []string{b.String()}, queryAll(releasedAt), "at the release's block")
	code, h = queryOne(releasedAt-1, a)
	require.Zero(t, code)
	require.Equal(t, stored, *h, "a past height shows the hold")
	require.Equal(t, []string{b.String()}, queryAll(0), "the latest height")
	code, _ = queryOne(0, a)
	require.NotZero(t, code, "released")
}

// eventAttrs is the attributes of each event of the type given, in order.
func eventAttrs(events []abci.Event, typ string) [][]abci.EventAttribute {
	var out [][]abci.EventAttribute
	for _, e := range events {
		if e.Type == typ {
			out = append(out, e.Attributes)
		}
	}
	return out
}

// walletEventAttrs is the exact attributes of an EventWalletHeld or
// EventWalletReleased of the first message of a transaction: the signer
// and the wallet, and the msg_index the SDK adds.
func walletEventAttrs(signer, wallet string) []abci.EventAttribute {
	return []abci.EventAttribute{
		{Key: "signer", Value: `"` + signer + `"`, Index: true},
		{Key: "wallet", Value: `"` + wallet + `"`, Index: true},
		{Key: "msg_index", Value: "0", Index: true},
	}
}

// A held wallet's rewards on the upgraded chain (TSC D-26): the network
// and staking distributions of two dates each pay a held wallet and a
// free one. While the wallet is on hold, a claim of any of its four
// rewards fails with tsc.claim.wallet_hold; naming that reason skips them
// and pays the free wallet's four; once released, the held wallet's
// rewards are paid. A reward paid before a hold shows as already paid, not
// as held.
func TestV4_3WalletHoldClaims(t *testing.T) {
	upgradeDate := gaslessTestBlockTime.Format("2006-01-02")
	env, ctx, _ := setupV4_3At(t, upgradeDate, time.Time{})
	chainApp := env.app
	applyV4_3(t, chainApp, ctx)
	member := v4_3Addr("wallet hold trusted operator")
	addTrustedOperatorsByGrant(t, chainApp, ctx, v4_3Addr("wallet hold operator"), member)
	env.nextBlock(5 * time.Second)

	held, free := sdk.AccAddress([]byte("wallet hold claimant")), sdk.AccAddress([]byte("wallet free claimant"))
	vals, err := chainApp.StakingKeeper.GetBondedValidatorsByPower(env.ctx)
	require.NoError(t, err)
	voters := []string{member}
	for _, v := range vals {
		bz, err := sdk.ValAddressFromBech32(v.GetOperator())
		require.NoError(t, err)
		voters = append(voters, sdk.AccAddress(bz).String())
	}
	ms := distrokeeper.NewMsgServerImpl(chainApp.DistroKeeper)
	agents := map[string]string{}
	for _, op := range voters {
		agents[op] = seedActiveAgentNode(t, env, op)
		_, err := ms.AuthorizeVotingAgent(env.ctx, &distrotypes.MsgAuthorizeVotingAgent{Operator: op, Agent: agents[op]})
		require.NoError(t, err)
	}

	// Each distribution's tree: leaf 0 pays the held wallet, leaf 1 the
	// free one.
	type dist struct {
		typ, date string
		types     [2]string
		amounts   [2]math.Int
		items     [2]distrotypes.ClaimItem
	}
	tsc := func(n int64) math.Int { return math.NewIntWithDecimal(n, 18) }
	day2 := mustTime(t, upgradeDate).Add(24 * time.Hour).Format("2006-01-02")
	var dists []*dist
	for _, date := range []string{upgradeDate, day2} {
		dists = append(dists,
			&dist{typ: DistroTypeNetwork, date: date, types: [2]string{DistroRewardNodeTrust, DistroRewardNodeTrust}, amounts: [2]math.Int{tsc(2), tsc(3)}},
			&dist{typ: DistroTypeStaking, date: date, types: [2]string{DistroRewardStakingValidator, DistroRewardStakingDelegator}, amounts: [2]math.Int{tsc(4), tsc(5)}})
	}
	vote := func(ds *dist) {
		t.Helper()
		day := dayOf(t, ds.date)
		recipients := [2]sdk.AccAddress{held, free}
		leaves := map[uint64]merkle.RewardLeaf{}
		for i := range 2 {
			w, err := merkle.AddressWord(recipients[i])
			require.NoError(t, err)
			leaves[uint64(i)] = merkle.RewardLeaf{
				ChainIDHash: distrotypes.ChainIDHash(gaslessTestChainID), DistributionTypeID: merkle.TypeIDWord(ds.typ),
				Day: uint64(day), Index: uint64(i), Recipient: w, RewardTypeID: merkle.TypeIDWord(ds.types[i]),
				Amount: ds.amounts[i].BigInt(), AttributesHash: merkle.AttributesHash(nil),
			}
		}
		root, aunts := sparseRewardsTree(t, 2, leaves)
		for i := range 2 {
			it := distrotypes.ClaimItem{DistributionType: ds.typ, Date: ds.date, Index: uint64(i),
				Recipient: recipients[i].String(), RewardType: ds.types[i], Amount: ds.amounts[i]}
			for _, w := range aunts[uint64(i)] {
				it.Proof = append(it.Proof, w.Bytes())
			}
			ds.items[i] = it
		}
		d, err := chainApp.DistroKeeper.Distributions.Get(env.ctx, collections.Join(ds.typ, day))
		require.NoError(t, err)
		require.Equal(t, distrotypes.StatusVoting, d.Status)
		snap, err := chainApp.DistroKeeper.Snapshots.Get(env.ctx, day)
		require.NoError(t, err)
		var totals []distrotypes.RewardTypeAmount
		if ds.typ == DistroTypeNetwork {
			totals = append(totals, distrotypes.RewardTypeAmount{RewardType: DistroRewardNodeTrust, Amount: ds.amounts[0].Add(ds.amounts[1])})
		} else {
			totals = append(totals,
				distrotypes.RewardTypeAmount{RewardType: DistroRewardStakingValidator, Amount: ds.amounts[0]},
				distrotypes.RewardTypeAmount{RewardType: DistroRewardStakingDelegator, Amount: ds.amounts[1]},
				distrotypes.RewardTypeAmount{RewardType: DistroRewardStakingExtendedDelegator, Amount: math.ZeroInt()})
		}
		for _, op := range voters {
			m := votetest.New(agents[op], ds.typ, ds.date, d.Round, DistroAlgorithm, snap.Height, "wallet hold", totals...)
			m.RewardsRoot = root.Bytes()
			m.Summary.RewardCount = 2
			m.Summary.RewardDenom = DistroRewardDenom
			votetest.Seal(m, gaslessTestChainID, 3)
			_, err := ms.Vote(env.ctx, m)
			require.NoError(t, err, "vote of %s on %s %s", op, ds.typ, ds.date)
		}
	}
	get := func(ds *dist) distrotypes.Distribution {
		t.Helper()
		d, err := chainApp.DistroKeeper.Distributions.Get(env.ctx, collections.Join(ds.typ, dayOf(t, ds.date)))
		require.NoError(t, err)
		return d
	}
	runTo := func(at time.Time) {
		t.Helper()
		if env.ctx.BlockTime().Before(at) {
			env.nextBlock(at.Sub(env.ctx.BlockTime()))
		}
		env.nextBlock(5 * time.Second)
		env.nextBlock(5 * time.Second)
	}
	// Each date: open, vote both types, tally.
	for _, date := range []string{upgradeDate, day2} {
		env.runToDayAfter(date, 5*time.Second)
		var last time.Time
		for _, ds := range dists {
			if ds.date == date {
				vote(ds)
				nt := get(ds).NextTallyTime
				require.NotNil(t, nt, "%s %s", ds.typ, ds.date)
				if nt.After(last) {
					last = *nt
				}
			}
		}
		runTo(last.Add(time.Second))
		for _, ds := range dists {
			if ds.date == date {
				require.Equal(t, distrotypes.StatusApproved, get(ds).Status, "%s %s", ds.typ, ds.date)
			}
		}
	}
	var last time.Time
	for _, ds := range dists {
		e := get(ds).ChallengePeriodEndTime
		require.NotNil(t, e, "%s %s", ds.typ, ds.date)
		if e.After(last) {
			last = *e
		}
	}
	runTo(last.Add(time.Minute))
	// One date of a type finalizes at least finalization.min_interval after
	// the one before it.
	for i := 0; i < 100 && get(dists[len(dists)-1]).Status != distrotypes.StatusFinalized; i++ {
		env.nextBlock(10 * time.Minute)
	}
	for _, ds := range dists {
		d := get(ds)
		require.Equal(t, distrotypes.StatusFinalized, d.Status, "%s %s: end %s, now %s, %+v", ds.typ, ds.date, d.ChallengePeriodEndTime, env.ctx.BlockTime(), d)
	}

	// Pay the free wallet's network reward of the first date before any
	// hold.
	claimer := v4_3Addr("wallet hold claim sender")
	claim := func(c sdk.Context, skip []string, items ...distrotypes.ClaimItem) (*distrotypes.MsgClaimResponse, error) {
		return ms.Claim(c, &distrotypes.MsgClaim{Claimer: claimer, Skip: skip, Items: items})
	}
	paidEarly := dists[0].items[1]
	_, err = claim(env.ctx, nil, paidEarly)
	require.NoError(t, err)

	// Hold both wallets for a moment: the paid reward shows as paid, not
	// as held.
	tms := tscdistrokeeper.NewMsgServerImpl(chainApp.TSCDistroKeeper)
	holder := v4_3Addr("wallet hold signer")
	grantDistroAction(t, chainApp, env.ctx, holder, tscdistrotypes.ActionWalletHold)
	grantDistroAction(t, chainApp, env.ctx, holder, tscdistrotypes.ActionWalletRelease)
	{
		cctx, _ := env.ctx.CacheContext()
		_, err := tms.HoldWallets(cctx, &tscdistrotypes.MsgHoldWallets{Signer: holder, Wallets: []string{free.String()}})
		require.NoError(t, err)
		_, err = claim(cctx, nil, paidEarly)
		require.ErrorIs(t, err, distrotypes.ErrClaimAlreadyPaid)
		res, err := claim(cctx, []string{distrotypes.ReasonAlreadyPaid}, paidEarly)
		require.NoError(t, err)
		require.Equal(t, distrotypes.ClaimResult_CLAIM_RESULT_ALREADY_PAID, res.Results[0].Result)
		require.Equal(t, []string{distrotypes.ReasonAlreadyPaid}, res.Results[0].Reasons)
	}

	// The held wallet on hold.
	_, err = tms.HoldWallets(env.ctx, &tscdistrotypes.MsgHoldWallets{Signer: holder, Wallets: []string{held.String()}})
	require.NoError(t, err)
	var heldItems, freeItems []distrotypes.ClaimItem
	for _, ds := range dists {
		heldItems = append(heldItems, ds.items[0])
		if ds.items[1].DistributionType != paidEarly.DistributionType || ds.items[1].Date != paidEarly.Date {
			freeItems = append(freeItems, ds.items[1])
		}
	}
	walletHold := tscdistrotypes.ReasonWalletHold
	for _, it := range heldItems {
		cctx, _ := env.ctx.CacheContext()
		_, err := claim(cctx, nil, it)
		require.ErrorIs(t, err, distrotypes.ErrClaimIneligible, "%s %s", it.DistributionType, it.Date)
		require.ErrorContains(t, err, walletHold)
		// The Nano reasons do not skip it.
		_, err = claim(cctx, []string{tscdistrotypes.ReasonTooEarly, tscdistrotypes.ReasonNotReleased}, it)
		require.ErrorIs(t, err, distrotypes.ErrClaimIneligible)
	}
	// Every reward of both wallets in one claim: without the reason the
	// whole claim fails and nothing is paid.
	all := append(append([]distrotypes.ClaimItem{}, heldItems...), freeItems...)
	freeBefore, heldBefore := env.balance(free), env.balance(held)
	_, err = claim(env.ctx, nil, all...)
	require.ErrorIs(t, err, distrotypes.ErrClaimIneligible)
	require.Equal(t, freeBefore, env.balance(free))
	// With it: the free wallet's three are paid and the held wallet's four
	// skipped with their reason.
	res, err := claim(env.ctx, []string{walletHold}, all...)
	require.NoError(t, err)
	require.Len(t, res.Results, 7)
	freeWant := math.ZeroInt()
	for i, r := range res.Results {
		if i < len(heldItems) {
			require.Equal(t, distrotypes.ClaimResult_CLAIM_RESULT_INELIGIBLE, r.Result)
			require.Equal(t, []string{walletHold}, r.Reasons)
		} else {
			require.Equal(t, distrotypes.ClaimResult_CLAIM_RESULT_PAID, r.Result)
			freeWant = freeWant.Add(all[i].Amount)
		}
	}
	require.Equal(t, freeWant.String(), res.PaidTotal.Amount.String())
	require.Equal(t, freeBefore.Add(freeWant).String(), env.balance(free).String())
	require.Equal(t, heldBefore.String(), env.balance(held).String(), "nothing paid to the held wallet")
	// The module closes a distribution at the end of the block in which its
	// last reward is paid (its EndBlock), never in the claim itself.
	require.NoError(t, chainApp.DistroKeeper.EndBlock(env.ctx))
	for _, ds := range dists {
		require.Equal(t, distrotypes.StatusFinalized, get(ds).Status, "a date with a held reward does not close")
	}

	// Released: the held wallet's four rewards are paid, and every date
	// closes.
	_, err = tms.ReleaseWallets(env.ctx, &tscdistrotypes.MsgReleaseWallets{Signer: holder, Wallets: []string{held.String()}})
	require.NoError(t, err)
	res, err = claim(env.ctx, nil, heldItems...)
	require.NoError(t, err)
	heldWant := math.ZeroInt()
	for i, r := range res.Results {
		require.Equal(t, distrotypes.ClaimResult_CLAIM_RESULT_PAID, r.Result)
		heldWant = heldWant.Add(heldItems[i].Amount)
	}
	require.Equal(t, heldBefore.Add(heldWant).String(), env.balance(held).String())
	for _, ds := range dists {
		require.Equal(t, distrotypes.StatusFinalized, get(ds).Status, "closed at the end of the block, not by the claim: %s %s", ds.typ, ds.date)
	}
	require.NoError(t, chainApp.DistroKeeper.EndBlock(env.ctx))
	for _, ds := range dists {
		require.Equal(t, distrotypes.StatusClosed, get(ds).Status, "%s %s", ds.typ, ds.date)
	}
	require.NoError(t, chainApp.DistroKeeper.CheckInvariants(env.ctx))
}

// The test fixtures' genesis supplies are within the schedule (D): every
// paying claim checks the supply against the schedule's total through the
// day before the claim's block, so a fixture above that total could not
// pay. The v4.3 fixture, before the upgrade, holds at most the total through
// the day before either first date the tests use (the upgrade's last mint
// then tops it up to exactly that total), and the plain app's genesis at
// most the total through the day before its first date.
func TestDistroFixtureSupplyWithinSchedule(t *testing.T) {
	for _, firstDate := range []string{v4_3FirstDate, gaslessTestBlockTime.Format("2006-01-02")} {
		env, ctx, _ := setupV4_3At(t, firstDate, time.Time{})
		limit, err := DistroLimitRules.AllocationThroughDay(dayOf(t, firstDate) - 1)
		require.NoError(t, err)
		supply := env.app.BankKeeper.GetSupply(ctx, BaseDenom).Amount
		require.True(t, supply.LTE(limit), "first date %s: supply %s above the schedule's %s", firstDate, supply, limit)
		t.Logf("v4.3 fixture, first date %s: genesis supply %s aTSC, schedule total through the day before %s aTSC", firstDate, supply, limit)
	}
	chainApp := Setup(t, "chain-test", 9001)
	ctx := chainApp.NewUncachedContext(false, cmtproto.Header{})
	limit, err := DistroLimitRules.AllocationThroughDay(chainApp.distroFirstDay - 1)
	require.NoError(t, err)
	supply := chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount
	require.True(t, supply.LTE(limit), "Setup: supply %s above the schedule's %s", supply, limit)
	t.Logf("Setup: genesis supply %s aTSC, schedule total through the day before %s aTSC", supply, limit)
}
