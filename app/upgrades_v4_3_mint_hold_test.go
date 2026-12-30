package app

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/collections"
	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"

	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"
	licensetest "github.com/nodelabs-sdk/nodelabs/x/license/testutil/keeper"

	"github.com/TrustedSmartChain/tsc/v4/app/legacydistro"
)

// TSC's schedule total through 2026-12-01, the upgrade day and the day
// before v4_3FirstDate: the 613 days from 2025-03-29 at cycle 1's
// 7,186.85831622 TSC, 613 x 7,186,858,316,220,000,000,000 aTSC
// (AllocationThroughDay of DistroLimitRules). The removed module's own
// limit through that day, v4.2.0's pro-rata figure, is
// v4_3OldLimitThroughUpgradeDay, 1,082,505,133,470 aTSC more.
const (
	v4_3ScheduleThroughUpgradeDay = "4405544147842860000000000"
	v4_3OldLimitThroughUpgradeDay = "4405544147843942505133470"
)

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

// The upgrade mints the rest of TSC's schedule through the day before the
// first date, the schedule's own total (AllocationThroughDay) less the
// supply, to the old receiving address, as MsgMint did (through the distro
// module account, which keeps nothing); the new module stores nothing of
// the supply. The removed module's own limit through the same day is a little
// higher, and is not what is minted.
func TestV4_3MintsTheRemainder(t *testing.T) {
	env, ctx, _ := setupV4_3(t)
	chainApp := env.app
	ctx = ctx.WithEventManager(sdk.NewEventManager())
	recv := receivingAddress(t)
	maddr := authtypes.NewModuleAddress(distrotypes.ModuleName)
	supply := chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount
	recvBefore := chainApp.BankKeeper.GetBalance(ctx, recv, BaseDenom).Amount
	moduleBefore := chainApp.BankKeeper.GetAllBalances(ctx, maddr)
	limit := mustInt(t, v4_3ScheduleThroughUpgradeDay)
	remainder := limit.Sub(supply)
	require.True(t, remainder.IsPositive())
	// The figure is the limit rules' own, day by day.
	through, err := DistroLimitRules.AllocationThroughDay(dayOf(t, v4_3UpgradeDate))
	require.NoError(t, err)
	require.Equal(t, limit, through)
	require.Equal(t, mustInt(t, "7186858316220000000000").MulRaw(613), limit)
	oldLimit, err := legacydistro.TotalDistributableThrough(removedDistroParams(), dayOf(t, v4_3UpgradeDate))
	require.NoError(t, err)
	require.Equal(t, v4_3OldLimitThroughUpgradeDay, oldLimit.String())
	require.True(t, oldLimit.GT(limit))

	applyV4_3(t, chainApp, ctx)

	require.Equal(t, limit.String(), chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount.String())
	require.Equal(t, recvBefore.Add(remainder).String(), chainApp.BankKeeper.GetBalance(ctx, recv, BaseDenom).Amount.String())
	require.Equal(t, moduleBefore, chainApp.BankKeeper.GetAllBalances(ctx, maddr))
	requireDistroStoresNoEmission(t, chainApp, ctx)

	evs := remainderMintEvents(ctx)
	require.Len(t, evs, 1)
	require.Equal(t, remainder.String()+"aTSC", eventAttr(evs[0], sdk.AttributeKeyAmount))
	require.Equal(t, recv.String(), eventAttr(evs[0], "receiving_address"))
	require.Equal(t, v4_3UpgradeDate, eventAttr(evs[0], "through_date"))
}

// A first date several days after the upgrade day is accepted, and the
// remainder runs through the day before it: 616 days of the first cycle
// (2025-03-29 to 2026-12-04) at 7,186.85831622 TSC.
func TestV4_3FirstDateSeveralDaysLater(t *testing.T) {
	env, ctx, _ := setupV4_3At(t, "2026-12-05", time.Time{})
	chainApp := env.app
	require.Equal(t, v4_3UpgradeDate, ctx.BlockTime().UTC().Format("2006-01-02"))
	ctx = ctx.WithEventManager(sdk.NewEventManager())

	applyV4_3(t, chainApp, ctx)

	want := "4427104722791520000000000"
	require.Equal(t, want, chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount.String())
	requireDistroStoresNoEmission(t, chainApp, ctx)
	evs := remainderMintEvents(ctx)
	require.Len(t, evs, 1)
	require.Equal(t, "2026-12-04", eventAttr(evs[0], "through_date"))
	for _, dt := range chainApp.DistroKeeper.TypeDefinitions().List() {
		require.Equal(t, dayOf(t, "2026-12-05"), dt.FirstDay, dt.Id)
	}
	require.NoError(t, chainApp.DistroKeeper.CheckInvariants(ctx))
}

// With the supply at or above the schedule's total, nothing is minted
// (the running testnet's case), and the supply is as it was.
func TestV4_3MintsNothingAtOrAboveTheLimit(t *testing.T) {
	for _, over := range []int64{0, 1, 1_000_000} {
		env, ctx, _ := setupV4_3(t)
		chainApp := env.app
		ctx = ctx.WithEventManager(sdk.NewEventManager())
		limit := mustInt(t, v4_3ScheduleThroughUpgradeDay)
		raiseSupply(t, chainApp, ctx, limit.Sub(chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount).AddRaw(over))
		supply := chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount
		require.Equal(t, limit.AddRaw(over).String(), supply.String())
		recvBefore := chainApp.BankKeeper.GetBalance(ctx, receivingAddress(t), BaseDenom)
		ctx = ctx.WithEventManager(sdk.NewEventManager())

		applyV4_3(t, chainApp, ctx)

		require.Equal(t, supply.String(), chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount.String(), "over %d", over)
		require.Equal(t, recvBefore, chainApp.BankKeeper.GetBalance(ctx, receivingAddress(t), BaseDenom), "over %d", over)
		requireDistroStoresNoEmission(t, chainApp, ctx)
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
		raiseSupply(t, chainApp, ctx, mustInt(t, v4_3ScheduleThroughUpgradeDay))
		applyV4_3(t, chainApp, ctx)
	})
}

// The networks' values: mainnet refuses while its first date is unset, and
// with one set its owner is its table entry and it has no trusted operator; a
// network with no owner in the table refuses; mainnet's removed module must
// have started on 2025-03-29. A table network whose removed module started
// later (testnet's did, 2025-07-22; this one is the test's own) has a lower
// old limit than TSC's schedule total: with its supply above that total
// nothing is minted, while with its supply between the two the upgrade
// refuses to mint more than its old schedule allowed.
func TestV4_3NetworkValues(t *testing.T) {
	t.Run("mainnet first date not set", func(t *testing.T) {
		env, ctx, _ := setupV4_3(t)
		// This build sets mainnet's first date (2027-01-15); clear it to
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
		require.Empty(t, gs.TrustedOperators, "no trusted operator on mainnet either: they are added by message on upgrade day")
	})
	// Mainnet with its own first date from the table, 2027-01-15 (D-9): the
	// upgrade planned for 2027-01-13 (D-24) and one that slips to the first
	// date itself both mint the schedule's total through 2027-01-14 (D-14)
	// and start both types on 2027-01-15, with no snapshot; from 2027-01-16
	// the upgrade refuses, changing nothing, until the date is moved.
	mainnetFirst := distroNetworksPin["tsc_87878-1"].firstDate
	for _, tc := range []struct {
		name string
		at   time.Time
	}{
		{"mainnet on its planned upgrade day", time.Date(2027, 1, 13, 15, 0, 0, 0, time.UTC)},
		{"mainnet on its first date", time.Date(2027, 1, 15, 23, 59, 59, 0, time.UTC)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, ctx, _ := setupV4_3At(t, mainnetFirst, tc.at)
			chainApp := env.app
			ctx = ctx.WithChainID("tsc_87878-1").WithEventManager(sdk.NewEventManager())
			recv := receivingAddress(t)
			supply := chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount
			recvBefore := chainApp.BankKeeper.GetBalance(ctx, recv, BaseDenom).Amount
			total := mustInt(t, "4721765913756540000000000")
			require.True(t, total.GT(supply))

			applyV4_3(t, chainApp, ctx)

			require.Equal(t, total.String(), chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount.String())
			require.Equal(t, recvBefore.Add(total.Sub(supply)).String(), chainApp.BankKeeper.GetBalance(ctx, recv, BaseDenom).Amount.String())
			evs := remainderMintEvents(ctx)
			require.Len(t, evs, 1)
			require.Equal(t, "2027-01-14", eventAttr(evs[0], "through_date"))
			defs := chainApp.DistroKeeper.TypeDefinitions().List()
			require.Len(t, defs, 2)
			for _, dt := range defs {
				require.Equal(t, "2027-01-15", distrotypes.DateFromDay(dt.FirstDay), dt.Id)
			}
			gs, err := chainApp.DistroKeeper.ExportGenesis(ctx)
			require.NoError(t, err)
			require.Empty(t, gs.Snapshots)
			require.NoError(t, chainApp.DistroKeeper.CheckInvariants(ctx))
		})
	}
	t.Run("mainnet after its first date", func(t *testing.T) {
		env, ctx, _ := setupV4_3At(t, mainnetFirst, time.Date(2027, 1, 16, 0, 0, 0, 0, time.UTC))
		requireV4_3Refused(t, env.app, ctx.WithChainID("tsc_87878-1"),
			"the distro first date is 2027-01-15, but the upgrade runs on 2027-01-16, so it must be that day or later")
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
	// lateOwner is the test network's owner, a key made up for the test.
	lateOwner := sdk.AccAddress([]byte("v4.3 late net owner.")).String()
	addLate := func(t *testing.T, firstDate string) {
		addDistroNetwork(t, distroNetwork{name: "late", chainID: "tsc_7777-1", firstDate: firstDate, oldStartDate: "2025-07-22", owner: lateOwner})
	}
	t.Run("a later old start date", func(t *testing.T) {
		env, ctx, _ := setupV4_3(t)
		addLate(t, v4_3FirstDate)
		requireV4_3Refused(t, env.app, ctx.WithChainID("tsc_7777-1"), "distribution_start_date is 2025-03-29; on this chain it must be 2025-07-22")
	})
	// lateState is such a chain upgrading on 2026-12-09 with first date
	// 2026-12-11, its supply raised to supply.
	lateState := func(t *testing.T, supply func(old, schedule math.Int) math.Int) (*gaslessEnv, sdk.Context, math.Int, math.Int) {
		env, ctx, _ := setupV4_3At(t, "2026-12-11", time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC))
		chainApp := env.app
		addLate(t, "2026-12-11")
		ctx = ctx.WithChainID("tsc_7777-1").WithEventManager(sdk.NewEventManager())
		p := removedDistroParams()
		p.DistributionStartDate = "2025-07-22"
		setRemovedDistroState(t, chainApp, ctx, p)
		old, err := legacydistro.TotalDistributableThrough(p, dayOf(t, "2026-12-10"))
		require.NoError(t, err)
		schedule, err := DistroLimitRules.AllocationThroughDay(dayOf(t, "2026-12-10"))
		require.NoError(t, err)
		require.True(t, schedule.GT(old), "the old schedule started later")
		raiseSupply(t, chainApp, ctx, supply(old, schedule).Sub(chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount))
		return env, ctx.WithEventManager(sdk.NewEventManager()), old, schedule
	}
	t.Run("supply above the schedule's total", func(t *testing.T) {
		env, ctx, _, schedule := lateState(t, func(_, schedule math.Int) math.Int { return schedule.AddRaw(1) })
		chainApp := env.app
		supply := chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount

		applyV4_3(t, chainApp, ctx)

		params, err := chainApp.DistroKeeper.GetParams(ctx)
		require.NoError(t, err)
		require.Equal(t, lateOwner, params.Owner)
		require.Equal(t, supply, chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount)
		require.Equal(t, schedule.AddRaw(1), supply)
		require.Empty(t, remainderMintEvents(ctx))
		gs, err := chainApp.DistroKeeper.ExportGenesis(ctx)
		require.NoError(t, err)
		require.Empty(t, gs.Grants)
		require.Empty(t, gs.TrustedOperators)
		require.Equal(t, DistroParams().Voting, params.Voting, "the voter groups are DistroParams'")
	})
	// With the supply between the two, the upgrade would mint past the old
	// schedule's limit: it refuses, leaving the state as it was.
	t.Run("supply below the schedule's total", func(t *testing.T) {
		env, ctx, old, schedule := lateState(t, func(old, _ math.Int) math.Int { return old })
		err := requireV4_3Refused(t, env.app, ctx, "is above the removed distro module's own limit")
		require.ErrorContains(t, err, fmt.Sprintf("TSC's schedule total through that day, %s, is above the removed distro module's own limit, %s, by %s; minting more than the old schedule allowed needs a decision",
			schedule, old, schedule.Sub(old)))
	})
}

// The public testnet, tsc_8878788-4, is not in the network table (the TSC
// design's task T-21): it behaves as any chain outside it. Its removed
// module must have started on 2025-03-29, mainnet's date (the one running
// today, started on 2025-07-22, is refused), its owner is x/license's, its
// first date and timing params come from the build, and algorithm 2 takes
// effect on that first date.
func TestV4_3PublicTestnetIsOutsideTheTable(t *testing.T) {
	const testnet = "tsc_8878788-4"
	require.Nil(t, distroNetworkOf(testnet))
	t.Run("the running testnet's old start date", func(t *testing.T) {
		env, ctx, _ := setupV4_3(t)
		p := removedDistroParams()
		p.DistributionStartDate = "2025-07-22"
		setRemovedDistroState(t, env.app, ctx, p)
		requireV4_3Refused(t, env.app, ctx.WithChainID(testnet), "distribution_start_date is 2025-07-22; on this chain it must be 2025-03-29")
	})
	t.Run("relaunched", func(t *testing.T) {
		env, ctx, _ := setupV4_3(t)
		useDistroLocalUpgradeValues(t, "", "approval.voting_period=1h")
		ctx = ctx.WithChainID(testnet)
		applyV4_3(t, env.app, ctx)
		params, err := env.app.DistroKeeper.GetParams(ctx)
		require.NoError(t, err)
		lp, err := env.app.LicenseKeeper.GetParams(ctx)
		require.NoError(t, err)
		require.Equal(t, lp.Owner, params.Owner, "x/license's owner, as on any chain outside the table")
		require.Equal(t, time.Hour, params.Approval.VotingPeriod, "the build's timing params apply")
		first := dayOf(t, v4_3FirstDate)
		require.Equal(t, first, env.app.distroFirstDay, "the build's first date")
		for _, dt := range env.app.DistroKeeper.TypeDefinitions().List() {
			require.Equal(t, first, dt.FirstDay, dt.Id)
		}
		n, ok := env.app.DistroKeeper.TypeDefinitions().AlgorithmFor(first)
		require.True(t, ok)
		require.Equal(t, DistroAlgorithm, n, "algorithm 2 from the first date")
		_, ok = env.app.DistroKeeper.TypeDefinitions().AlgorithmFor(first - 1)
		require.False(t, ok, "no algorithm before it")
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

// A first date on the upgrade day is accepted: the remainder runs through
// the day before, 2026-11-30 (612 days of the first cycle at
// 7,186.85831622 TSC), and the module takes the upgrade day as its first date with no snapshot seeded.
// After the next midnight the first block records that date's snapshot and
// creates and opens its distributions.
func TestV4_3FirstDateOnUpgradeDay(t *testing.T) {
	env, ctx, _ := setupV4_3At(t, v4_3UpgradeDate, time.Time{})
	chainApp := env.app
	upgradeDay := dayOf(t, v4_3UpgradeDate)
	require.Equal(t, upgradeDay, chainApp.distroFirstDay)
	ctx = ctx.WithEventManager(sdk.NewEventManager())

	applyV4_3(t, chainApp, ctx)

	const want = "4398357289526640000000000"
	limit, err := DistroLimitRules.AllocationThroughDay(upgradeDay - 1)
	require.NoError(t, err)
	require.Equal(t, want, limit.String())
	require.Equal(t, want, chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount.String())
	requireDistroStoresNoEmission(t, chainApp, ctx)
	evs := remainderMintEvents(ctx)
	require.Len(t, evs, 1)
	require.Equal(t, "2026-11-30", eventAttr(evs[0], "through_date"))
	for _, dt := range chainApp.DistroKeeper.TypeDefinitions().List() {
		require.Equal(t, upgradeDay, dt.FirstDay, dt.Id)
		s, err := chainApp.DistroKeeper.DistributionTypes.Get(ctx, dt.Id)
		require.NoError(t, err)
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
// morning, the supply is already at the old limit through the upgrade day,
// above the schedule's total through the day before:
// the upgrade mints nothing and succeeds.
// The upgrade day is then paid by both the old mint and the new module, the
// accepted exposure (distro_first_dates.go).
func TestV4_3FirstDateOnUpgradeDayAfterAnOldMint(t *testing.T) {
	env, ctx, _ := setupV4_3At(t, v4_3UpgradeDate, time.Time{})
	chainApp := env.app
	limitThroughUpgradeDay := mustInt(t, v4_3OldLimitThroughUpgradeDay)
	raiseSupply(t, chainApp, ctx, limitThroughUpgradeDay.Sub(chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount))
	require.Equal(t, limitThroughUpgradeDay, chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount)
	recvBefore := chainApp.BankKeeper.GetBalance(ctx, receivingAddress(t), BaseDenom)
	ctx = ctx.WithEventManager(sdk.NewEventManager())

	applyV4_3(t, chainApp, ctx)

	require.Equal(t, limitThroughUpgradeDay, chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount)
	require.Equal(t, recvBefore, chainApp.BankKeeper.GetBalance(ctx, receivingAddress(t), BaseDenom))
	require.Empty(t, remainderMintEvents(ctx))
	requireDistroStoresNoEmission(t, chainApp, ctx)
	for _, dt := range chainApp.DistroKeeper.TypeDefinitions().List() {
		require.Equal(t, dayOf(t, v4_3UpgradeDate), dt.FirstDay, dt.Id)
	}
}
