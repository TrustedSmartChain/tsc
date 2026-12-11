package app

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"

	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"
	licensekeeper "github.com/nodelabs-sdk/nodelabs/x/license/keeper"
	licensetest "github.com/nodelabs-sdk/nodelabs/x/license/testutil/keeper"
	licensetypes "github.com/nodelabs-sdk/nodelabs/x/license/types"

	"github.com/TrustedSmartChain/tsc/v4/app/legacydistro"
)

// The old schedule's limit through 2025-06-01, the day before
// v4_3FirstDate, from mainnet's start 2025-03-29 (v4.2.0's own figure).
const v4_3OldLimitJune1 = "467145790554414784394250"

func mustInt(t *testing.T, s string) math.Int {
	t.Helper()
	i, ok := math.NewIntFromString(s)
	require.True(t, ok, s)
	return i
}

func receivingAddress(t *testing.T) sdk.AccAddress {
	t.Helper()
	return sdk.MustAccAddressFromBech32(removedDistroParams().ReceivingAddress)
}

// raiseSupply mints amount aTSC to a fresh account, so the supply before the
// upgrade is higher by that much.
func raiseSupply(t *testing.T, chainApp *ChainApp, ctx sdk.Context, amount math.Int) {
	t.Helper()
	coins := sdk.NewCoins(sdk.NewCoin(BaseDenom, amount))
	require.NoError(t, chainApp.BankKeeper.MintCoins(ctx, distrotypes.ModuleName, coins))
	require.NoError(t, chainApp.BankKeeper.SendCoinsFromModuleToAccount(ctx, distrotypes.ModuleName, sdk.AccAddress([]byte("v4.3 supply raiser")), coins))
}

func remainderMintEvents(ctx sdk.Context) []sdk.Event {
	var out []sdk.Event
	for _, e := range ctx.EventManager().Events() {
		if e.Type == EventTypeV4_3RemainderMint {
			out = append(out, e)
		}
	}
	return out
}

func eventAttr(e sdk.Event, key string) string {
	for _, a := range e.Attributes {
		if a.Key == key {
			return a.Value
		}
	}
	return ""
}

// The upgrade mints the old schedule's remainder through the day before the
// first date to the old receiving address, as MsgMint did (through the
// distro module account, which keeps nothing), and emitted_before is the
// supply after it.
func TestV4_3MintsTheRemainder(t *testing.T) {
	env, ctx, _ := setupV4_3(t)
	chainApp := env.app
	ctx = ctx.WithEventManager(sdk.NewEventManager())
	recv := receivingAddress(t)
	maddr := authtypes.NewModuleAddress(distrotypes.ModuleName)
	supply := chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount
	recvBefore := chainApp.BankKeeper.GetBalance(ctx, recv, BaseDenom).Amount
	moduleBefore := chainApp.BankKeeper.GetAllBalances(ctx, maddr)
	limit := mustInt(t, v4_3OldLimitJune1)
	remainder := limit.Sub(supply)
	require.True(t, remainder.IsPositive())

	applyV4_3(t, chainApp, ctx)

	require.Equal(t, limit.String(), chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount.String())
	require.Equal(t, recvBefore.Add(remainder).String(), chainApp.BankKeeper.GetBalance(ctx, recv, BaseDenom).Amount.String())
	require.Equal(t, moduleBefore, chainApp.BankKeeper.GetAllBalances(ctx, maddr))
	es, err := chainApp.DistroKeeper.GetEmissionSettings(ctx)
	require.NoError(t, err)
	require.Equal(t, limit.String(), es.EmittedBefore.String())

	evs := remainderMintEvents(ctx)
	require.Len(t, evs, 1)
	require.Equal(t, remainder.String()+"aTSC", eventAttr(evs[0], sdk.AttributeKeyAmount))
	require.Equal(t, recv.String(), eventAttr(evs[0], "receiving_address"))
	require.Equal(t, v4_3UpgradeDate, eventAttr(evs[0], "through_date"))
}

// A first date several days after the upgrade day is accepted, and the
// remainder runs through the day before it: 68 days of the first cycle
// (2025-03-29 to 2025-06-04), 10,500,000 TSC x 68 / 1,461, truncated.
func TestV4_3FirstDateSeveralDaysLater(t *testing.T) {
	env, ctx, _ := setupV4_3At(t, "2025-06-05", time.Time{})
	chainApp := env.app
	require.Equal(t, v4_3UpgradeDate, ctx.BlockTime().UTC().Format("2006-01-02"))
	ctx = ctx.WithEventManager(sdk.NewEventManager())

	applyV4_3(t, chainApp, ctx)

	want := "488706365503080082135523"
	require.Equal(t, want, chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount.String())
	es, err := chainApp.DistroKeeper.GetEmissionSettings(ctx)
	require.NoError(t, err)
	require.Equal(t, want, es.EmittedBefore.String())
	evs := remainderMintEvents(ctx)
	require.Len(t, evs, 1)
	require.Equal(t, "2025-06-04", eventAttr(evs[0], "through_date"))
	for _, dt := range chainApp.DistroKeeper.TypeDefinitions().List() {
		require.Equal(t, dayOf(t, "2025-06-05"), dt.StartDay, dt.Id)
	}
	require.NoError(t, chainApp.DistroKeeper.CheckInvariants(ctx))
}

// With the supply at or above the old limit, nothing is minted (testnet's
// case), and emitted_before is the supply as it was.
func TestV4_3MintsNothingAtOrAboveTheLimit(t *testing.T) {
	for _, over := range []int64{0, 1, 1_000_000} {
		env, ctx, _ := setupV4_3(t)
		chainApp := env.app
		ctx = ctx.WithEventManager(sdk.NewEventManager())
		limit := mustInt(t, v4_3OldLimitJune1)
		raiseSupply(t, chainApp, ctx, limit.Sub(chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount).AddRaw(over))
		supply := chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount
		require.Equal(t, limit.AddRaw(over).String(), supply.String())
		recvBefore := chainApp.BankKeeper.GetBalance(ctx, receivingAddress(t), BaseDenom)
		ctx = ctx.WithEventManager(sdk.NewEventManager())

		applyV4_3(t, chainApp, ctx)

		require.Equal(t, supply.String(), chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount.String(), "over %d", over)
		require.Equal(t, recvBefore, chainApp.BankKeeper.GetBalance(ctx, receivingAddress(t), BaseDenom), "over %d", over)
		es, err := chainApp.DistroKeeper.GetEmissionSettings(ctx)
		require.NoError(t, err)
		require.Equal(t, supply.String(), es.EmittedBefore.String(), "over %d", over)
		require.Empty(t, remainderMintEvents(ctx), "over %d", over)
	}
}

// A positive remainder with a receiving address that is missing, invalid or
// blocked fails the upgrade and leaves the state, the supply included, as
// it was. With nothing to mint, the address is not looked at.
func TestV4_3RefusesBadReceivingAddress(t *testing.T) {
	blocked := authtypes.NewModuleAddress("mint")
	for _, tc := range []struct {
		name, addr, want string
	}{
		{"missing", "", "its receiving_address is not set"},
		{"invalid", "tsc1notanaddress", `its receiving_address "tsc1notanaddress" is not a valid address`},
		{"wrong prefix", sdk.MustBech32ifyAddressBytes("cosmos", []byte("v4.3 receiving addr.")), "is not a valid address"},
		{"blocked", blocked.String(), "is not allowed to receive funds"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, ctx, _ := setupV4_3(t)
			chainApp := env.app
			require.True(t, chainApp.BankKeeper.BlockedAddr(blocked))
			p := removedDistroParams()
			p.ReceivingAddress = tc.addr
			setRemovedDistroState(t, chainApp, ctx, p)
			supply := chainApp.BankKeeper.GetSupply(ctx, BaseDenom)
			err := requireV4_3Refused(t, chainApp, ctx, tc.want)
			require.ErrorContains(t, err, "cannot mint the removed distro module's remainder of ")
			require.ErrorContains(t, err, "through "+v4_3UpgradeDate)
			require.Equal(t, supply, chainApp.BankKeeper.GetSupply(ctx, BaseDenom))
		})
	}
	t.Run("nothing to mint", func(t *testing.T) {
		env, ctx, _ := setupV4_3(t)
		chainApp := env.app
		p := removedDistroParams()
		p.ReceivingAddress = ""
		setRemovedDistroState(t, chainApp, ctx, p)
		raiseSupply(t, chainApp, ctx, mustInt(t, v4_3OldLimitJune1))
		applyV4_3(t, chainApp, ctx)
	})
}

// The networks' values: mainnet refuses while its first date is unset, and
// with one set its owner is its table entry and it has no trusted member; a
// network with no owner in the table refuses; testnet's removed module
// started on 2025-07-22, its owner is its table entry, and its supply is
// above its old limit, so nothing is minted.
func TestV4_3NetworkValues(t *testing.T) {
	t.Run("mainnet first date not set", func(t *testing.T) {
		env, ctx, _ := setupV4_3(t)
		// This build sets mainnet's first date (2027-01-01); clear it to
		// check the refusal of a build without one.
		setDistroNetworkFirstDate(t, "mainnet", "")
		requireV4_3Refused(t, env.app, ctx.WithChainID("tsc_87878-1"), "the distro first date of mainnet (chain tsc_87878-1) is not set in this build")
	})
	t.Run("mainnet", func(t *testing.T) {
		env, ctx, _ := setupV4_3(t)
		setDistroNetworkFirstDate(t, "mainnet", v4_3FirstDate)
		ctx = ctx.WithChainID("tsc_87878-1")
		applyV4_3(t, env.app, ctx)
		params, err := env.app.DistroKeeper.GetParams(ctx)
		require.NoError(t, err)
		require.Equal(t, "tsc1xkymmauvpa7y7zjlxj2j448xx7whmjrxpfzjpl", params.Owner)
		gs, err := env.app.DistroKeeper.ExportGenesis(ctx)
		require.NoError(t, err)
		require.Empty(t, gs.TrustedMembers, "no trusted member on mainnet either: they are added by message on upgrade day")
	})
	t.Run("owner not set", func(t *testing.T) {
		env, ctx, _ := setupV4_3(t)
		addDistroNetwork(t, distroNetwork{
			name: "ownerless", chainID: "tsc_99999-1",
			firstDate: v4_3FirstDate, oldStartDate: "2025-03-29",
		})
		requireV4_3Refused(t, env.app, ctx.WithChainID("tsc_99999-1"), "the distro module owner of ownerless (chain tsc_99999-1) is not set in this build")
	})
	t.Run("mainnet start date", func(t *testing.T) {
		env, ctx, _ := setupV4_3(t)
		setDistroNetworkFirstDate(t, "mainnet", v4_3FirstDate)
		p := removedDistroParams()
		p.DistributionStartDate = "2025-07-22"
		setRemovedDistroState(t, env.app, ctx, p)
		requireV4_3Refused(t, env.app, ctx.WithChainID("tsc_87878-1"), "distribution_start_date is 2025-07-22; on this chain it must be 2025-03-29")
	})
	t.Run("testnet start date", func(t *testing.T) {
		env, ctx, _ := setupV4_3(t)
		setDistroNetworkFirstDate(t, "testnet", v4_3FirstDate)
		requireV4_3Refused(t, env.app, ctx.WithChainID("tsc_8878788-4"), "distribution_start_date is 2025-03-29; on this chain it must be 2025-07-22")
	})
	t.Run("testnet", func(t *testing.T) {
		env, ctx, _ := setupV4_3At(t, "2026-12-11", time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC))
		chainApp := env.app
		setDistroNetworkFirstDate(t, "testnet", "2026-12-11")
		ctx = ctx.WithChainID("tsc_8878788-4").WithEventManager(sdk.NewEventManager())
		p := removedDistroParams()
		p.DistributionStartDate = "2025-07-22"
		setRemovedDistroState(t, chainApp, ctx, p)
		limit, err := legacydistro.TotalDistributableThrough(p, dayOf(t, "2026-12-10"))
		require.NoError(t, err)
		raiseSupply(t, chainApp, ctx, limit)
		supply := chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount
		ctx = ctx.WithEventManager(sdk.NewEventManager())

		applyV4_3(t, chainApp, ctx)

		params, err := chainApp.DistroKeeper.GetParams(ctx)
		require.NoError(t, err)
		require.Equal(t, "tsc1a467v4dw9xrtn6ktur2parfxqnd03999u9h9hn", params.Owner)
		require.Equal(t, supply, chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount)
		require.Empty(t, remainderMintEvents(ctx))
		gs, err := chainApp.DistroKeeper.ExportGenesis(ctx)
		require.NoError(t, err)
		require.Empty(t, gs.Grants)
		require.Empty(t, gs.TrustedMembers)
		require.Equal(t, DistroParams().Voting, params.Voting, "the voter groups are DistroParams'")
	})
}

// seedNano writes n active tsc.node.nano licenses for holder starting on
// start and returns their ids.
func seedNano(t *testing.T, chainApp *ChainApp, ctx sdk.Context, holder sdk.AccAddress, start string, n uint64) []uint64 {
	t.Helper()
	lk := chainApp.LicenseKeeper
	first, err := lk.NextLicenseID.Get(ctx)
	require.NoError(t, err)
	licensetest.SeedActiveLicenses(t, lk, ctx, holder.String(), DistroNanoLicenseType, n)
	var ids []uint64
	for id := first; id < first+n; id++ {
		l, found, err := lk.GetLicense(ctx, id)
		require.NoError(t, err)
		require.True(t, found)
		l.StartDate = start
		require.NoError(t, lk.Licenses.Set(ctx, id, l))
		ids = append(ids, id)
	}
	return ids
}

// The upgrade holds every active tsc.node.nano license, one hold per
// (holder, start date), each license carrying its hold day; revoked and
// already held licenses are skipped, trust licenses are not touched, a
// start date after the upgrade day (or not a date) is held on the upgrade
// day, and license counts and vote weights are what they would be without
// holds.
func TestV4_3HoldsNanoLicenses(t *testing.T) {
	env, ctx, _ := setupV4_3(t)
	chainApp := env.app
	lk := chainApp.LicenseKeeper
	a := sdk.AccAddress([]byte("v4.3 nano holder a.."))
	b := sdk.AccAddress([]byte("v4.3 nano holder b.."))
	c := sdk.AccAddress([]byte("v4.3 nano holder c.."))

	// setupV4_3 gave the operator two nanos starting 2025-01-01.
	aApr := seedNano(t, chainApp, ctx, a, "2025-04-10", 4)
	aMay := seedNano(t, chainApp, ctx, a, "2025-05-01", 1)
	bApr := seedNano(t, chainApp, ctx, b, "2025-04-10", 2)
	cFuture := seedNano(t, chainApp, ctx, c, "2025-07-01", 1)
	cEmpty := seedNano(t, chainApp, ctx, c, "", 1)
	cToday := seedNano(t, chainApp, ctx, c, v4_3UpgradeDate, 1)
	licensetest.SeedActiveLicenses(t, lk, ctx, a.String(), DistroTrustLicenseType, 1)

	// Revoke one of a's April licenses, as an issuer would.
	revoker := sdk.AccAddress([]byte("v4.3 license revoker")).String()
	require.NoError(t, lk.Grants.Set(ctx, revoker, licensetypes.ActionRevoke, DistroNanoLicenseType))
	_, err := licensekeeper.NewMsgServerImpl(lk).RevokeLicenses(ctx, &licensetypes.MsgRevokeLicenses{Revoker: revoker, LicenseTypeId: DistroNanoLicenseType, LicenseIds: []uint64{aApr[3]}})
	require.NoError(t, err)
	// And hold one of b's already, on 2025-05-20.
	require.NoError(t, lk.HoldExistingLicense(ctx, bApr[1], dayOf(t, "2025-05-20")))

	type count struct{ nano, trust uint64 }
	counts := func() map[string]count {
		out := map[string]count{}
		for _, h := range []sdk.AccAddress{a, b, c, env.operator, distroBigHolder} {
			n, err := lk.CountActiveLicenses(ctx, h.String(), []string{DistroNanoLicenseType}, 0)
			require.NoError(t, err)
			tr, err := lk.CountActiveLicenses(ctx, h.String(), []string{DistroTrustLicenseType}, 0)
			require.NoError(t, err)
			out[h.String()] = count{n, tr}
		}
		return out
	}
	countsBefore := counts()
	ctx = ctx.WithEventManager(sdk.NewEventManager())

	applyV4_3(t, chainApp, ctx)

	require.Equal(t, countsBefore, counts(), "holds change no license count")
	upgradeDay := dayOf(t, v4_3UpgradeDate)
	for _, tc := range []struct {
		holder sdk.AccAddress
		date   string
		count  uint64
	}{
		{env.operator, "2025-01-01", 2},
		{a, "2025-04-10", 3},
		{a, "2025-05-01", 1},
		{b, "2025-04-10", 1},
		{b, "2025-05-20", 1},    // held before the upgrade, left as it was
		{c, v4_3UpgradeDate, 3}, // the future date, the empty one and the upgrade day's own
	} {
		h, found, err := lk.GetLicenseHold(ctx, tc.holder.String(), DistroNanoLicenseType, dayOf(t, tc.date))
		require.NoError(t, err)
		require.True(t, found, "%s %s", tc.holder, tc.date)
		require.Equal(t, tc.count, h.Count, "%s %s", tc.holder, tc.date)
		require.False(t, h.Released)
	}
	holdDayOf := func(id uint64) uint32 {
		l, _, err := lk.GetLicense(ctx, id)
		require.NoError(t, err)
		return l.HoldDay
	}
	for _, id := range aApr[:3] {
		require.Equal(t, dayOf(t, "2025-04-10"), holdDayOf(id))
	}
	require.Zero(t, holdDayOf(aApr[3]), "the revoked license is not held")
	require.Equal(t, dayOf(t, "2025-05-01"), holdDayOf(aMay[0]))
	require.Equal(t, dayOf(t, "2025-04-10"), holdDayOf(bApr[0]))
	require.Equal(t, dayOf(t, "2025-05-20"), holdDayOf(bApr[1]))
	for _, id := range []uint64{cFuture[0], cEmpty[0], cToday[0]} {
		require.Equal(t, upgradeDay, holdDayOf(id), "license %d", id)
	}
	// No other hold exists, and no trust license is held.
	var holds int
	require.NoError(t, lk.LicenseHolds.Walk(ctx, nil, func(_ collections.Triple[string, string, uint32], h licensetypes.LicenseHold) (bool, error) {
		holds++
		require.Equal(t, DistroNanoLicenseType, h.LicenseTypeId)
		return false, nil
	}))
	require.Equal(t, 6, holds)
	trust, err := lk.LicensesOfType(ctx, DistroTrustLicenseType)
	require.NoError(t, err)
	for _, l := range trust {
		require.Zero(t, l.HoldDay, "trust license %d", l.Id)
	}
	// One place_license_hold event per license the upgrade held: 2 + 3 + 1 + 1 + 3.
	var placed int
	for _, e := range ctx.EventManager().Events() {
		if e.Type == licensetypes.EventTypePlaceLicenseHold {
			placed++
		}
	}
	require.Equal(t, 10, placed)

	// The vote weights are the counts' (nano 5, trust 100): a has 4 active
	// nanos and a trust license, b 2 nanos, c 3, the operator 110 and the
	// big holder its cap.
	for _, tc := range []struct {
		holder sdk.AccAddress
		weight uint64
	}{{a, 120}, {b, 10}, {c, 15}, {env.operator, 110}, {distroBigHolder, 20_000}} {
		w, err := lk.GetHolderCappedVoteWeight(ctx, tc.holder.String())
		require.NoError(t, err)
		require.Equal(t, tc.weight, w, tc.holder.String())
	}
	total, err := lk.GetTotalCappedVoteWeight(ctx)
	require.NoError(t, err)
	require.Equal(t, uint64(120+10+15+110+20_000), total)
	require.NoError(t, lk.CheckInvariants(ctx))
}

// A first date on the upgrade day is accepted: the remainder runs through
// the day before, 2025-05-31 (64 days of the first cycle, 10,500,000 TSC x
// 64 / 1,461, truncated), emitted_before is the supply after it, and the
// module takes the upgrade day as its first date with no snapshot seeded.
// After the next midnight the first block records that date's snapshot and
// creates and opens its distributions.
func TestV4_3FirstDateOnUpgradeDay(t *testing.T) {
	env, ctx, _ := setupV4_3At(t, v4_3UpgradeDate, time.Time{})
	chainApp := env.app
	upgradeDay := dayOf(t, v4_3UpgradeDate)
	require.Equal(t, upgradeDay, chainApp.distroFirstDay)
	ctx = ctx.WithEventManager(sdk.NewEventManager())

	applyV4_3(t, chainApp, ctx)

	const want = "459958932238193018480492"
	limit, err := legacydistro.TotalDistributableThrough(removedDistroParams(), upgradeDay-1)
	require.NoError(t, err)
	require.Equal(t, want, limit.String())
	require.Equal(t, want, chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount.String())
	es, err := chainApp.DistroKeeper.GetEmissionSettings(ctx)
	require.NoError(t, err)
	require.Equal(t, want, es.EmittedBefore.String())
	evs := remainderMintEvents(ctx)
	require.Len(t, evs, 1)
	require.Equal(t, "2025-05-31", eventAttr(evs[0], "through_date"))
	for _, dt := range chainApp.DistroKeeper.TypeDefinitions().List() {
		require.Equal(t, upgradeDay, dt.StartDay, dt.Id)
		s, err := chainApp.DistroKeeper.DistributionTypeStates.Get(ctx, dt.Id)
		require.NoError(t, err)
		require.Equal(t, upgradeDay, s.StartDay, dt.Id)
		require.Equal(t, upgradeDay-1, s.LastFinalizedDay, dt.Id)
	}
	hasSnapshot := func(c sdk.Context) bool {
		has, err := chainApp.DistroKeeper.Snapshots.Has(c, upgradeDay)
		require.NoError(t, err)
		return has
	}
	require.False(t, hasSnapshot(ctx), "no snapshot seeded")
	require.NoError(t, chainApp.DistroKeeper.CheckInvariants(ctx))

	// Commit the upgrade block, then run blocks on the upgrade day: nothing
	// is recorded or created while the date has not ended.
	env.nextBlock(5 * time.Second)
	env.nextBlock(6 * time.Hour)
	require.False(t, hasSnapshot(env.ctx))
	for _, typ := range []string{DistroTypeNetwork, DistroTypeStaking} {
		has, err := chainApp.DistroKeeper.Distributions.Has(env.ctx, collections.Join(typ, upgradeDay))
		require.NoError(t, err)
		require.False(t, has, typ)
	}

	// The first block after midnight records the snapshot at the height of
	// the last block of the upgrade day, and opens the date for voting.
	// (env.ctx is the next block, not yet run.)
	midnight := mustTime(t, v4_3UpgradeDate).Add(24 * time.Hour)
	var lastOfDay int64
	for env.ctx.BlockTime().Before(midnight) {
		lastOfDay = env.ctx.BlockHeight()
		env.nextBlock(6 * time.Hour)
	}
	require.False(t, hasSnapshot(env.ctx), "before the first block after midnight")
	env.nextBlock(5 * time.Second)
	snap, err := chainApp.DistroKeeper.Snapshots.Get(env.ctx, upgradeDay)
	require.NoError(t, err)
	require.Equal(t, lastOfDay, snap.Height)
	for _, typ := range []string{DistroTypeNetwork, DistroTypeStaking} {
		d, err := chainApp.DistroKeeper.Distributions.Get(env.ctx, collections.Join(typ, upgradeDay))
		require.NoError(t, err, typ)
		require.Equal(t, distrotypes.StatusVoting, d.Status, typ)
		require.Equal(t, uint32(1), d.Round, typ)
	}
	require.NoError(t, chainApp.DistroKeeper.CheckInvariants(env.ctx))
}

// With the first date on the upgrade day and the old MsgMint used that
// morning, the supply is already at the old limit through the upgrade day:
// the upgrade mints nothing, succeeds, and emitted_before is that supply.
// The upgrade day is then paid by both the old mint and the new module, the
// accepted exposure (distro_first_dates.go).
func TestV4_3FirstDateOnUpgradeDayAfterAnOldMint(t *testing.T) {
	env, ctx, _ := setupV4_3At(t, v4_3UpgradeDate, time.Time{})
	chainApp := env.app
	limitThroughUpgradeDay := mustInt(t, v4_3OldLimitJune1)
	raiseSupply(t, chainApp, ctx, limitThroughUpgradeDay.Sub(chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount))
	require.Equal(t, limitThroughUpgradeDay, chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount)
	recvBefore := chainApp.BankKeeper.GetBalance(ctx, receivingAddress(t), BaseDenom)
	ctx = ctx.WithEventManager(sdk.NewEventManager())

	applyV4_3(t, chainApp, ctx)

	require.Equal(t, limitThroughUpgradeDay, chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount)
	require.Equal(t, recvBefore, chainApp.BankKeeper.GetBalance(ctx, receivingAddress(t), BaseDenom))
	require.Empty(t, remainderMintEvents(ctx))
	es, err := chainApp.DistroKeeper.GetEmissionSettings(ctx)
	require.NoError(t, err)
	require.Equal(t, limitThroughUpgradeDay.String(), es.EmittedBefore.String())
	for _, dt := range chainApp.DistroKeeper.TypeDefinitions().List() {
		require.Equal(t, dayOf(t, v4_3UpgradeDate), dt.StartDay, dt.Id)
	}
}
