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
	licensekeeper "github.com/nodelabs-sdk/nodelabs/x/license/keeper"
	licensetest "github.com/nodelabs-sdk/nodelabs/x/license/testutil/keeper"
	licensetypes "github.com/nodelabs-sdk/nodelabs/x/license/types"

	"github.com/TrustedSmartChain/tsc/v4/app/legacydistro"
)

// TSC's schedule total through 2026-12-01, the upgrade day and the day
// before v4_3FirstDate: the 613 days from 2025-03-29 at cycle 1's
// 7,186.85831622 TSC, 613 x 7,186,858,316,220,000,000,000 aTSC
// (ScheduledEmissionThrough of DistroLimitRules). The removed module's own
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
// first date, the schedule's own total (ScheduledEmissionThrough) less the
// supply, to the old receiving address, as MsgMint did (through the distro
// module account, which keeps nothing), and emitted_before is the supply
// after it. The removed module's own limit through the same day is a little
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
	through, err := DistroLimitRules.ScheduledEmissionThrough(ctx, dayOf(t, v4_3UpgradeDate))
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
	es, err := chainApp.DistroKeeper.GetEmissionSettings(ctx)
	require.NoError(t, err)
	require.Equal(t, want, es.EmittedBefore.String())
	evs := remainderMintEvents(ctx)
	require.Len(t, evs, 1)
	require.Equal(t, "2026-12-04", eventAttr(evs[0], "through_date"))
	for _, dt := range chainApp.DistroKeeper.TypeDefinitions().List() {
		require.Equal(t, dayOf(t, "2026-12-05"), dt.StartDay, dt.Id)
	}
	require.NoError(t, chainApp.DistroKeeper.CheckInvariants(ctx))
}

// With the supply at or above the schedule's total, nothing is minted
// (testnet's case), and emitted_before is the supply as it was.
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
		raiseSupply(t, chainApp, ctx, mustInt(t, v4_3ScheduleThroughUpgradeDay))
		applyV4_3(t, chainApp, ctx)
	})
}

// useDistroChainConfig builds the apps the test makes after it with the
// distro config of chainID (DistroConfigFor), as a node of that chain is
// built, whatever chain the test app itself runs.
func useDistroChainConfig(t *testing.T, chainID string) {
	t.Helper()
	prev := distroConfig
	t.Cleanup(func() { distroConfig = prev })
	distroConfig = func(string) (distrotypes.Config, error) { return prev(chainID) }
}

// The networks' values: mainnet refuses while its first date is unset, and
// with one set its owner is its table entry, its supply check is on with
// base 0 and it has no trusted member; an app built with another chain's
// supply check refuses; a network with no owner in the table refuses;
// testnet's removed module started on 2025-07-22, its owner is its table
// entry, its supply check is off, and with its supply above TSC's schedule
// total nothing is minted, while with its supply between its old limit and
// that total the upgrade refuses to mint more than its old schedule allowed.
func TestV4_3NetworkValues(t *testing.T) {
	t.Run("mainnet first date not set", func(t *testing.T) {
		useDistroChainConfig(t, "tsc_87878-1")
		env, ctx, _ := setupV4_3(t)
		// This build sets mainnet's first date (2027-01-01); clear it to
		// check the refusal of a build without one.
		setDistroNetworkFirstDate(t, "mainnet", "")
		requireV4_3Refused(t, env.app, ctx.WithChainID("tsc_87878-1"), "the distro first date of mainnet (chain tsc_87878-1) is not set in this build")
	})
	t.Run("mainnet", func(t *testing.T) {
		useDistroChainConfig(t, "tsc_87878-1")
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
		supply := env.app.DistroKeeper.GetConfig().Supply
		require.True(t, supply.Check, "mainnet's supply check is on")
		require.True(t, supply.Base.IsZero(), "mainnet's supply base is 0")
	})
	t.Run("mainnet on an app built without its supply check", func(t *testing.T) {
		env, ctx, _ := setupV4_3(t)
		setDistroNetworkFirstDate(t, "mainnet", v4_3FirstDate)
		requireV4_3Refused(t, env.app, ctx.WithChainID("tsc_87878-1"),
			"the app was built with the distro supply check false and base 0, but chain tsc_87878-1 has check true and base 0")
	})
	t.Run("owner not set", func(t *testing.T) {
		env, ctx, _ := setupV4_3(t)
		addDistroNetwork(t, distroNetwork{
			name: "ownerless", chainID: "tsc_99999-1",
			firstDate: v4_3FirstDate, oldStartDate: "2025-03-29", supplyBase: "0",
		})
		requireV4_3Refused(t, env.app, ctx.WithChainID("tsc_99999-1"), "the distro module owner of ownerless (chain tsc_99999-1) is not set in this build")
	})
	t.Run("mainnet start date", func(t *testing.T) {
		useDistroChainConfig(t, "tsc_87878-1")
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
	// testnetState is a testnet-shaped chain upgrading on 2026-12-09 with
	// first date 2026-12-11, its supply raised to supply.
	testnetState := func(t *testing.T, supply func(old, schedule math.Int) math.Int) (*gaslessEnv, sdk.Context, math.Int, math.Int) {
		env, ctx, _ := setupV4_3At(t, "2026-12-11", time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC))
		chainApp := env.app
		setDistroNetworkFirstDate(t, "testnet", "2026-12-11")
		ctx = ctx.WithChainID("tsc_8878788-4").WithEventManager(sdk.NewEventManager())
		p := removedDistroParams()
		p.DistributionStartDate = "2025-07-22"
		setRemovedDistroState(t, chainApp, ctx, p)
		old, err := legacydistro.TotalDistributableThrough(p, dayOf(t, "2026-12-10"))
		require.NoError(t, err)
		schedule, err := DistroLimitRules.ScheduledEmissionThrough(ctx, dayOf(t, "2026-12-10"))
		require.NoError(t, err)
		require.True(t, schedule.GT(old), "testnet's old schedule started later")
		raiseSupply(t, chainApp, ctx, supply(old, schedule).Sub(chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount))
		return env, ctx.WithEventManager(sdk.NewEventManager()), old, schedule
	}
	t.Run("testnet", func(t *testing.T) {
		env, ctx, _, schedule := testnetState(t, func(_, schedule math.Int) math.Int { return schedule.AddRaw(1) })
		chainApp := env.app
		supply := chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount

		applyV4_3(t, chainApp, ctx)

		params, err := chainApp.DistroKeeper.GetParams(ctx)
		require.NoError(t, err)
		require.Equal(t, "tsc1a467v4dw9xrtn6ktur2parfxqnd03999u9h9hn", params.Owner)
		require.Equal(t, supply, chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount)
		require.Equal(t, schedule.AddRaw(1), supply)
		require.Empty(t, remainderMintEvents(ctx))
		gs, err := chainApp.DistroKeeper.ExportGenesis(ctx)
		require.NoError(t, err)
		require.Empty(t, gs.Grants)
		require.Empty(t, gs.TrustedMembers)
		require.Equal(t, DistroParams().Voting, params.Voting, "the voter groups are DistroParams'")
		require.False(t, chainApp.DistroKeeper.GetConfig().Supply.Check, "testnet's supply check is off")
	})
	// Testnet's old schedule started on 2025-07-22, so TSC's schedule total
	// through the day before its first date is above what its old module
	// allowed. With the supply between the two, the upgrade would mint past
	// the old schedule's limit: it refuses, leaving the state as it was.
	t.Run("testnet supply below the schedule's total", func(t *testing.T) {
		env, ctx, old, schedule := testnetState(t, func(old, _ math.Int) math.Int { return old })
		err := requireV4_3Refused(t, env.app, ctx, "is above the removed distro module's own limit")
		require.ErrorContains(t, err, fmt.Sprintf("TSC's schedule total through that day, %s, is above the removed distro module's own limit, %s, by %s; minting more than the old schedule allowed needs a decision",
			schedule, old, schedule.Sub(old)))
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

// The upgrade sets the tsc.node.nano hold period to 90 days, after
// x/license's own migrations, and leaves tsc.node.trust without one; a Nano
// license issued after it is held under its start date plus 90 days without
// the hold flag.
func TestV4_3SetsTheNanoHoldPeriod(t *testing.T) {
	env, ctx, _ := setupV4_3(t)
	chainApp := env.app
	lk := chainApp.LicenseKeeper
	lt, found, err := lk.GetLicenseType(ctx, DistroNanoLicenseType)
	require.NoError(t, err)
	require.True(t, found)
	require.Zero(t, lt.HoldDays, "setup: no hold period before the upgrade")
	require.Equal(t, uint32(90), DistroNanoHoldDays)

	applyV4_3(t, chainApp, ctx)

	lt, found, err = lk.GetLicenseType(ctx, DistroNanoLicenseType)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, uint32(90), lt.HoldDays)
	trust, found, err := lk.GetLicenseType(ctx, DistroTrustLicenseType)
	require.NoError(t, err)
	require.True(t, found)
	require.Zero(t, trust.HoldDays, "tsc.node.trust has no hold period")

	// A new Nano license, issued by message without the hold flag, is held
	// under its start date plus 90 days, in the future.
	issuer := sdk.AccAddress([]byte("v4.3 nano issuer....")).String()
	holder := sdk.AccAddress([]byte("v4.3 new nano holder"))
	require.NoError(t, lk.Grants.Set(ctx, issuer, licensetypes.ActionIssue, DistroNanoLicenseType))
	_, err = licensekeeper.NewMsgServerImpl(lk).IssueLicenses(ctx, &licensetypes.MsgIssueLicenses{Issuer: issuer, Entries: []licensetypes.IssueLicenseEntry{
		{LicenseTypeId: DistroNanoLicenseType, Holder: holder.String(), StartDate: v4_3UpgradeDate, Count: 1},
	}})
	require.NoError(t, err)
	h, found, err := lk.GetLicenseHold(ctx, holder.String(), DistroNanoLicenseType, dayOf(t, "2027-03-01"))
	require.NoError(t, err)
	require.True(t, found, "held under 2026-12-01 + 90 days")
	require.Equal(t, uint64(1), h.Count)
	require.NoError(t, lk.CheckInvariants(ctx))
}

// The upgrade holds every active tsc.node.nano license under its start date
// plus 90 days (HoldDayForStart), one hold per (holder, day), each license
// carrying its hold day, the day in the past, on the upgrade day or in the
// future; revoked and already held licenses are skipped, trust licenses are
// not touched, and license counts and vote weights are what they would be
// without holds. A start date that gives no hold day is still held: on the
// upgrade day when it is not a usable date (empty, not canonical, before
// 1970-01-01), and on 9999-12-31 when start + 90 is after it. Each case is a
// shape a stored license can have: x/license's issue and genesis checks
// accept any date time.Parse reads, so a start in year 1 or 9999 can be on
// the chain, and a start after the upgrade day always could.
func TestV4_3HoldsNanoLicenses(t *testing.T) {
	env, ctx, _ := setupV4_3(t)
	chainApp := env.app
	lk := chainApp.LicenseKeeper
	a := sdk.AccAddress([]byte("v4.3 nano holder a.."))
	b := sdk.AccAddress([]byte("v4.3 nano holder b.."))
	c := sdk.AccAddress([]byte("v4.3 nano holder c.."))
	d := sdk.AccAddress([]byte("v4.3 nano holder d.."))

	// setupV4_3 gave the operator two nanos starting 2025-01-01.
	aApr := seedNano(t, chainApp, ctx, a, "2026-04-10", 4)      // held 2026-07-09
	aSep := seedNano(t, chainApp, ctx, a, "2026-09-15", 1)      // held 2026-12-14, after the upgrade day
	bApr := seedNano(t, chainApp, ctx, b, "2026-04-10", 2)      // held 2026-07-09, one held before
	cFuture := seedNano(t, chainApp, ctx, c, "2027-01-10", 1)   // a start after the upgrade day: held 2027-04-10
	cToday := seedNano(t, chainApp, ctx, c, v4_3UpgradeDate, 1) // held 2027-03-01
	cExact := seedNano(t, chainApp, ctx, c, "2026-09-02", 1)    // start + 90 is the upgrade day
	cEmpty := seedNano(t, chainApp, ctx, c, "", 1)              // no date: the upgrade day
	cForm := seedNano(t, chainApp, ctx, c, "2026-2-01", 1)      // not canonical: the upgrade day
	cPre := seedNano(t, chainApp, ctx, c, "1969-12-31", 1)      // before 1970: the upgrade day
	cYear1 := seedNano(t, chainApp, ctx, c, "0001-01-01", 1)    // before 1970: the upgrade day
	dEpoch := seedNano(t, chainApp, ctx, d, "1970-01-01", 1)    // held 1970-04-01
	dLeap := seedNano(t, chainApp, ctx, d, "2028-02-29", 1)     // held 2028-05-29
	dEdge := seedNano(t, chainApp, ctx, d, "9999-10-02", 1)     // start + 90 is 9999-12-31, the last hold day
	dLate := seedNano(t, chainApp, ctx, d, "9999-10-03", 1)     // start + 90 is after it: held 9999-12-31
	dLast := seedNano(t, chainApp, ctx, d, "9999-12-31", 1)     // held 9999-12-31
	licensetest.SeedActiveLicenses(t, lk, ctx, a.String(), DistroTrustLicenseType, 1)

	// Revoke one of a's April licenses, as an issuer would.
	revoker := sdk.AccAddress([]byte("v4.3 license revoker")).String()
	require.NoError(t, lk.Grants.Set(ctx, revoker, licensetypes.ActionRevoke, DistroNanoLicenseType))
	_, err := licensekeeper.NewMsgServerImpl(lk).RevokeLicenses(ctx, &licensetypes.MsgRevokeLicenses{Revoker: revoker, LicenseTypeId: DistroNanoLicenseType, LicenseIds: []uint64{aApr[3]}})
	require.NoError(t, err)
	// And hold one of b's already, on 2026-05-20.
	require.NoError(t, lk.HoldExistingLicense(ctx, bApr[1], dayOf(t, "2026-05-20")))

	type count struct{ nano, trust uint64 }
	counts := func() map[string]count {
		out := map[string]count{}
		for _, h := range []sdk.AccAddress{a, b, c, d, env.operator, distroBigHolder} {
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
	holds := []struct {
		holder sdk.AccAddress
		date   string
		count  uint64
	}{
		{env.operator, "2025-04-01", 2},
		{a, "2026-07-09", 3},
		{a, "2026-12-14", 1},
		{b, "2026-07-09", 1},
		{b, "2026-05-20", 1}, // held before the upgrade, left as it was
		{c, "2027-04-10", 1},
		{c, "2027-03-01", 1},
		{c, v4_3UpgradeDate, 5}, // start + 90 that day, and the four unusable dates
		{d, "1970-04-01", 1},
		{d, "2028-05-29", 1},
		{d, "9999-12-31", 3}, // 9999-10-02 + 90, and the two past the last day
	}
	for _, tc := range holds {
		h, found, err := lk.GetLicenseHold(ctx, tc.holder.String(), DistroNanoLicenseType, dayOf(t, tc.date))
		require.NoError(t, err)
		require.True(t, found, "%s %s", tc.holder, tc.date)
		require.Equal(t, tc.count, h.Count, "%s %s", tc.holder, tc.date)
		require.False(t, h.Released)
	}
	holdDayOf := func(id uint64) string {
		l, _, err := lk.GetLicense(ctx, id)
		require.NoError(t, err)
		if l.HoldDay == 0 {
			return ""
		}
		return licensetypes.HoldDate(l.HoldDay)
	}
	for ids, want := range map[*[]uint64]string{
		&aSep: "2026-12-14", &cFuture: "2027-04-10", &cToday: "2027-03-01", &cExact: v4_3UpgradeDate,
		&cEmpty: v4_3UpgradeDate, &cForm: v4_3UpgradeDate, &cPre: v4_3UpgradeDate, &cYear1: v4_3UpgradeDate,
		&dEpoch: "1970-04-01", &dLeap: "2028-05-29", &dEdge: "9999-12-31", &dLate: "9999-12-31", &dLast: "9999-12-31",
	} {
		require.Equal(t, want, holdDayOf((*ids)[0]), "license %d", (*ids)[0])
	}
	for _, id := range aApr[:3] {
		require.Equal(t, "2026-07-09", holdDayOf(id))
	}
	require.Empty(t, holdDayOf(aApr[3]), "the revoked license is not held")
	require.Equal(t, "2026-07-09", holdDayOf(bApr[0]))
	require.Equal(t, "2026-05-20", holdDayOf(bApr[1]))
	// Every active Nano license is held; every held one but b's earlier hold
	// is on its start date plus 90 days where that is a hold day.
	nanos, err := lk.LicensesOfType(ctx, DistroNanoLicenseType)
	require.NoError(t, err)
	for _, l := range nanos {
		if l.Status != licensetypes.StatusActive {
			require.Zero(t, l.HoldDay, "revoked license %d", l.Id)
			continue
		}
		require.NotZero(t, l.HoldDay, "active license %d (start %q) is not held", l.Id, l.StartDate)
		if want, err := lk.HoldDayForStart(ctx, DistroNanoLicenseType, l.StartDate); err == nil && l.Id != bApr[1] {
			require.Equal(t, want, l.HoldDay, "license %d", l.Id)
		}
	}
	// No other hold exists, and no trust license is held.
	var n int
	require.NoError(t, lk.LicenseHolds.Walk(ctx, nil, func(_ collections.Triple[string, string, uint32], h licensetypes.LicenseHold) (bool, error) {
		n++
		require.Equal(t, DistroNanoLicenseType, h.LicenseTypeId)
		return false, nil
	}))
	require.Equal(t, len(holds), n)
	trust, err := lk.LicensesOfType(ctx, DistroTrustLicenseType)
	require.NoError(t, err)
	for _, l := range trust {
		require.Zero(t, l.HoldDay, "trust license %d", l.Id)
	}
	// One place_license_hold event per license the upgrade held:
	// 2 + 3 + 1 + 1 + 1 + 1 + 5 + 1 + 1 + 3.
	var placed int
	for _, e := range ctx.EventManager().Events() {
		if e.Type == licensetypes.EventTypePlaceLicenseHold {
			placed++
		}
	}
	require.Equal(t, 19, placed)

	// The vote weights are the counts' (nano 5, trust 100): a has 4 active
	// nanos and a trust license, b 2 nanos, c 7, d 5, the operator 110 and
	// the big holder its cap.
	for _, tc := range []struct {
		holder sdk.AccAddress
		weight uint64
	}{{a, 120}, {b, 10}, {c, 35}, {d, 25}, {env.operator, 110}, {distroBigHolder, 20_000}} {
		w, err := lk.GetHolderCappedVoteWeight(ctx, tc.holder.String())
		require.NoError(t, err)
		require.Equal(t, tc.weight, w, tc.holder.String())
	}
	total, err := lk.GetTotalCappedVoteWeight(ctx)
	require.NoError(t, err)
	require.Equal(t, uint64(120+10+35+25+110+20_000), total)
	require.NoError(t, lk.CheckInvariants(ctx))
}

// A license whose hold (its holder, tsc.node.nano, start date + 90) exists
// and is already released cannot be held: HoldExistingLicense refuses it
// (ErrHoldAlreadyReleased), and the upgrade fails, leaving the state as it
// was, rather than leave the license unheld or hold it on another day.
func TestV4_3RefusesAReleasedNanoHold(t *testing.T) {
	env, ctx, _ := setupV4_3(t)
	lk := env.app.LicenseKeeper
	a := sdk.AccAddress([]byte("v4.3 nano holder a.."))
	ids := seedNano(t, env.app, ctx, a, "2026-04-10", 2)
	held := dayOf(t, "2026-07-09")
	require.NoError(t, lk.HoldExistingLicense(ctx, ids[0], held))
	releaser := sdk.AccAddress([]byte("v4.3 hold releaser..")).String()
	require.NoError(t, lk.Grants.Set(ctx, releaser, licensetypes.ActionReleaseHold, DistroNanoLicenseType))
	_, err := licensekeeper.NewMsgServerImpl(lk).ReleaseLicenseHold(ctx, &licensetypes.MsgReleaseLicenseHold{
		Releaser: releaser, Holder: a.String(), LicenseTypeId: DistroNanoLicenseType, HoldDate: "2026-07-09", ExpectedCount: 1})
	require.NoError(t, err)

	err = requireV4_3Refused(t, env.app, ctx, fmt.Sprintf("hold tsc.node.nano license %d (start_date \"2026-04-10\") on 2026-07-09", ids[1]))
	require.ErrorIs(t, err, licensetypes.ErrHoldAlreadyReleased)
}

// A first date on the upgrade day is accepted: the remainder runs through
// the day before, 2026-11-30 (612 days of the first cycle at
// 7,186.85831622 TSC), emitted_before is the supply after it, and the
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

	const want = "4398357289526640000000000"
	limit, err := DistroLimitRules.ScheduledEmissionThrough(ctx, upgradeDay-1)
	require.NoError(t, err)
	require.Equal(t, want, limit.String())
	require.Equal(t, want, chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount.String())
	es, err := chainApp.DistroKeeper.GetEmissionSettings(ctx)
	require.NoError(t, err)
	require.Equal(t, want, es.EmittedBefore.String())
	evs := remainderMintEvents(ctx)
	require.Len(t, evs, 1)
	require.Equal(t, "2026-11-30", eventAttr(evs[0], "through_date"))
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
// morning, the supply is already at the old limit through the upgrade day,
// above the schedule's total through the day before:
// the upgrade mints nothing, succeeds, and emitted_before is that supply.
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
	es, err := chainApp.DistroKeeper.GetEmissionSettings(ctx)
	require.NoError(t, err)
	require.Equal(t, limitThroughUpgradeDay.String(), es.EmittedBefore.String())
	for _, dt := range chainApp.DistroKeeper.TypeDefinitions().List() {
		require.Equal(t, dayOf(t, v4_3UpgradeDate), dt.StartDay, dt.Id)
	}
}
