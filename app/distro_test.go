package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	dbm "github.com/cosmos/cosmos-db"

	"cosmossdk.io/log"
	"cosmossdk.io/math"

	"github.com/cosmos/cosmos-sdk/client/flags"
	simtestutil "github.com/cosmos/cosmos-sdk/testutil/sims"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/bech32"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"

	accesstypes "github.com/nodelabs-sdk/nodelabs/access/types"
	distrokeeper "github.com/nodelabs-sdk/nodelabs/x/distro/keeper"
	"github.com/nodelabs-sdk/nodelabs/x/distro/limits"
	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"

	nanorewardskeeper "github.com/TrustedSmartChain/tsc/v4/x/nanorewards/keeper"
	nanorewardstypes "github.com/TrustedSmartChain/tsc/v4/x/nanorewards/types"

	"github.com/TrustedSmartChain/tsc/v4/app/legacydistro"
)

// writtenDistroAlgorithms is TSC's algorithms written out by hand, apart
// from DistroAlgorithms (the TSC design's Technical reference, section 4;
// the module's D-192): algorithm 2, effective from firstDay, listing network
// (network.node.trust; network.node.nano with one optional date field,
// hold_start_date) and staking (staking.validator, staking.delegator,
// staking.extended.delegator). limits.CheckNetwork compares the code with it
// field by field, so a change to an algorithm's number, effective date,
// types, reward types or attribute fields fails here before it ships.
//
// If the comparison fails, do not edit this copy to make it pass. Once a date
// has been voted under an algorithm, the algorithm must not change: put the
// change in a new algorithm, with a later number and effective date, beside
// the old one in DistroAlgorithms and here.
func writtenDistroAlgorithms(firstDay uint32) []distrotypes.Algorithm {
	return []distrotypes.Algorithm{{
		Number:       2,
		EffectiveDay: firstDay,
		DistributionTypes: []distrotypes.AlgorithmDistributionType{
			{Id: "network", RewardTypes: []distrotypes.AlgorithmRewardType{
				{Id: "network.node.trust"},
				{Id: "network.node.nano", AttributeFields: []distrotypes.AttributeField{
					{Name: "hold_start_date", Kind: distrotypes.AttributeKind_ATTRIBUTE_KIND_DATE, Optional: true},
				}},
			}},
			{Id: "staking", RewardTypes: []distrotypes.AlgorithmRewardType{
				{Id: "staking.validator"},
				{Id: "staking.delegator"},
				{Id: "staking.extended.delegator"},
			}},
		},
	}}
}

// distroDefinitions is TSC's network as the app gives it to the distro
// keeper, for a chain whose first date is firstDay.
func distroDefinitions(firstDay uint32) distrotypes.Definitions {
	return distrotypes.Definitions{
		Config:         DistroConfig(),
		Algorithms:     DistroAlgorithms(firstDay),
		ClaimCheck:     nanorewardskeeper.Keeper{},
		NetworkActions: DistroNetworkActions(),
	}
}

// distroRewardDecimals is the decimals of TSC's reward coin's base unit, aTSC
// (1 TSC = 10^18 aTSC), as the network states them to the module's network
// check. It is written out here, not read from DistroLimitRules, or the
// check would compare the rules with themselves. TestDistroNetworkCheck
// compares it with the bank denomination metadata, which the EVM coin info
// is read from.
const distroRewardDecimals uint32 = 18

// The module's own network check (limits.CheckNetwork) on TSC's config,
// algorithms, limit rules, the reward coin's decimals and default genesis,
// with the algorithms compared
// with the written-out copy (D-192). On mainnet the copy's effective date is
// written as a number, 20819, 2027-01-01 (D-9), so the code's date for
// mainnet is checked too. The other first dates (each set in distroNetworks,
// a local chain's, dates across precision steps) check the rest of the
// network for an algorithm effective that day.
func TestDistroNetworkCheck(t *testing.T) {
	mainnetDay, err := distroFirstDay("tsc_87878-1", func() (time.Time, bool) { return time.Time{}, false }, time.Now())
	require.NoError(t, err)
	require.NoError(t, limits.CheckNetwork(distroDefinitions(mainnetDay), writtenDistroAlgorithms(20819), DistroLimitRules, distroRewardDecimals, DistroGenesis()))

	days := []uint32{dayOf(t, "2025-03-29"), dayOf(t, "2026-07-04"), dayOf(t, "2026-12-09"), dayOf(t, "2029-03-29"), dayOf(t, "2037-03-28"),
		dayOf(t, "2037-03-29"), dayOf(t, "2040-01-01"), dayOf(t, "2101-03-29")}
	for _, n := range distroNetworks {
		if n.firstDate != "" {
			days = append(days, dayOf(t, n.firstDate))
		}
	}
	for _, day := range days {
		require.NoError(t, limits.CheckNetwork(distroDefinitions(day), writtenDistroAlgorithms(day), DistroLimitRules, distroRewardDecimals, DistroGenesis()), distrotypes.DateFromDay(day))
	}
	// The decimals stated here are the reward coin's: the display unit's
	// exponent in the bank denomination metadata TSC's genesis writes (the
	// EVM coin info is read from it).
	require.Equal(t, int64(distroRewardDecimals), BaseDenomUnit)
	var displayExponent []uint32
	for _, md := range NewBankGenesisState().DenomMetadata {
		if md.Base != DistroRewardDenom {
			continue
		}
		for _, u := range md.DenomUnits {
			if u.Denom == md.Display {
				displayExponent = append(displayExponent, u.Exponent)
			}
		}
	}
	require.Equal(t, []uint32{distroRewardDecimals}, displayExponent)

	// Rules written for other decimals than the reward coin's are refused,
	// whatever else holds: an amount in them is another number of tokens.
	for _, d := range []uint32{0, 6, 17, 19} {
		other := DistroLimitRules
		other.BaseDecimals = d
		err := limits.CheckNetwork(distroDefinitions(mainnetDay), writtenDistroAlgorithms(20819), other, distroRewardDecimals, DistroGenesis())
		require.ErrorContains(t, err, fmt.Sprintf("the limit rules are written for %d decimals, the reward coin has 18", d), "rules in %d decimals", d)
		err = limits.CheckNetwork(distroDefinitions(mainnetDay), writtenDistroAlgorithms(20819), DistroLimitRules, d, nil)
		require.ErrorContains(t, err, fmt.Sprintf("the limit rules are written for 18 decimals, the reward coin has %d", d), "reward coin in %d decimals", d)
	}

	require.NoError(t, DistroLimitRules.Validate())
	require.NoError(t, DistroLimits().Validate())
	require.NoError(t, DistroConfig().Validate())
	require.NoError(t, DistroParams().Validate())

	// The comparison fails on any change to the algorithm in code: its
	// number, its effective date, a type, a reward type, an attribute field.
	changed := func(edit func(a *distrotypes.Algorithm)) []distrotypes.Algorithm {
		as := writtenDistroAlgorithms(20819)
		edit(&as[0])
		return as
	}
	for name, written := range map[string][]distrotypes.Algorithm{
		"another effective date": changed(func(a *distrotypes.Algorithm) { a.EffectiveDay = 20820 }),
		"another number":         changed(func(a *distrotypes.Algorithm) { a.Number = 3 }),
		"a reward type more": changed(func(a *distrotypes.Algorithm) {
			a.DistributionTypes[1].RewardTypes = append(a.DistributionTypes[1].RewardTypes, distrotypes.AlgorithmRewardType{Id: "staking.other"})
		}),
		"a reward type less": changed(func(a *distrotypes.Algorithm) {
			a.DistributionTypes[0].RewardTypes = a.DistributionTypes[0].RewardTypes[:1]
		}),
		"a required attribute field": changed(func(a *distrotypes.Algorithm) {
			a.DistributionTypes[0].RewardTypes[1].AttributeFields[0].Optional = false
		}),
		"another attribute name": changed(func(a *distrotypes.Algorithm) {
			a.DistributionTypes[0].RewardTypes[1].AttributeFields[0].Name = "start_date"
		}),
		"an attribute field on trust": changed(func(a *distrotypes.Algorithm) {
			a.DistributionTypes[0].RewardTypes[0].AttributeFields = a.DistributionTypes[0].RewardTypes[1].AttributeFields
		}),
		"a type less": changed(func(a *distrotypes.Algorithm) { a.DistributionTypes = a.DistributionTypes[:1] }),
	} {
		require.Error(t, limits.CheckNetwork(distroDefinitions(mainnetDay), written, DistroLimitRules, distroRewardDecimals, DistroGenesis()), name)
	}
}

// TSC's network as the design gives it: one algorithm, 2, effective from the
// chain's first date, its types and reward types with their attribute
// fields, TSC's own claim check and action, the denomination, the
// parameters and the genesis.
func TestDistroNetworkDefinition(t *testing.T) {
	require.Equal(t, BaseDenom, DistroRewardDenom)
	require.Equal(t, "aTSC", DistroConfig().RewardDenom)
	require.Equal(t, 6*time.Hour, DistroConfig().Extensions.Resume.Min)

	// Both types start on the algorithm's effective date, with no last date
	// (no later algorithm leaves either out).
	day := dayOf(t, "2027-01-01")
	defs, err := distrotypes.NewTypeDefinitions(DistroAlgorithms(day), false)
	require.NoError(t, err)
	var ids []string
	for _, dt := range defs.List() {
		require.Equal(t, day, dt.StartDay, dt.Id)
		require.Zero(t, dt.EndDay, dt.Id)
		ids = append(ids, dt.Id)
	}
	require.Equal(t, []string{"network", "staking"}, ids)
	require.Equal(t, []uint32{2}, defs.Numbers(), "algorithm 2 alone; no algorithm 1")
	n, ok := defs.AlgorithmFor(day - 1)
	require.False(t, ok, "no algorithm before the first date, got %d", n)
	n, ok = defs.AlgorithmFor(dayOf(t, "2101-03-29"))
	require.True(t, ok)
	require.Equal(t, DistroAlgorithm, n)

	// TSC's own action, unscoped (section 6), which the distro module
	// accepts as a network action.
	require.Equal(t, []distrotypes.NetworkAction{{Name: "tsc.rewards.nano.release", Scoped: false}}, DistroNetworkActions())
	require.NoError(t, distrotypes.ValidateNetworkActions(DistroNetworkActions()))

	p := DistroParams()
	require.Equal(t, 24*time.Hour, p.Approval.VotingPeriod)
	require.Equal(t, 48*time.Hour, p.Finalization.ChallengePeriod)
	require.Equal(t, uint32(5), p.Voting.Agents.MaxVotesPerRound)
	require.Equal(t, uint32(10), p.Voting.Agents.MaxChangesPerDay)

	// The genesis is the module's default with TSC's parameters and nothing
	// else: no algorithm (they are in code), no supply cap (the maximum
	// supply is coded config) and no decimals (the chain records none; the
	// network test states them).
	want := distrotypes.DefaultGenesis()
	want.Params = DistroParams()
	require.Equal(t, want, DistroGenesis())
	// Tree format version 1 for every date, in code (the module's D-173).
	for _, date := range []string{"1970-01-01", "2026-07-04", "2027-01-01", "2101-03-29"} {
		require.Equal(t, uint32(1), DistroTreeFormats.TreeFormatVersionForDate(dayOf(t, date)), date)
	}
	require.NoError(t, DistroTreeFormats.Validate())

	// The module account: Minter and Burner, and blocked from receiving.
	require.ElementsMatch(t, []string{authtypes.Minter, authtypes.Burner}, GetMaccPerms()[distrotypes.ModuleName])
	require.True(t, BlockedAddresses()[authtypes.NewModuleAddress(distrotypes.ModuleName).String()])
}

// TSC's LimitRules implementation (the TSC design's Technical reference,
// section 5) gives limits under algorithm 2 and answers any other algorithm
// with ErrUnsupportedAlgorithm; the schedule is the network's, whatever the
// algorithm.
func TestDistroLimitsUnsupportedAlgorithm(t *testing.T) {
	ctx := context.Background()
	rules := DistroLimits()
	day := dayOf(t, "2027-01-01")
	got, err := rules.Allocation(ctx, DistroTypeNetwork, day, DistroAlgorithm)
	require.NoError(t, err)
	require.Equal(t, "5749486652970000000000", got.String())
	_, err = rules.RewardTypeLimits(ctx, DistroTypeStaking, day, DistroAlgorithm)
	require.NoError(t, err)
	for _, n := range []uint32{0, 1, 3, 100} {
		_, err := rules.Allocation(ctx, DistroTypeNetwork, day, n)
		require.ErrorIs(t, err, distrotypes.ErrUnsupportedAlgorithm, "algorithm %d", n)
		_, err = rules.RewardTypeLimits(ctx, DistroTypeStaking, day, n)
		require.ErrorIs(t, err, distrotypes.ErrUnsupportedAlgorithm, "algorithm %d", n)
	}
	s, err := rules.ScheduledEmission(ctx, day)
	require.NoError(t, err)
	require.Equal(t, "7186858316220000000000", s.String())
}

// The daily limits the module computes for TSC, through its Limits query,
// against the design's figures. The rules are written in 18 decimals; the
// module truncates the base amount to the date's precision (8)
// and each share after it, so in aTSC every figure ends in ten zeros:
//
//	cycle 1 (2025-03-29 to 2029-03-28): 10,500,000 / 1,461 = 7,186.85831622
//	  network 0.80: 5,749.48665297; staking 0.20: 1,437.37166324,
//	  standard and extended 0.50 of staking: 718.68583162 each;
//	cycle 2 (2029-03-29 to 2033-03-28, 1,461 days): half the per-cycle
//	  amount, 5,250,000 / 1,461 = 3,593.42915811; network 2,874.74332648;
//	  staking 718.68583162; each half 359.34291581;
//	cycle 19 (2097-03-29 to 2101-03-28, 1,460 days, as 2100 is not a leap
//	  year): 10,500,000 / 2^18 / 1,460, more a day than over 1,461 days.
func TestDistroDailyLimits(t *testing.T) {
	useDistroLocalFirstDate(t, "2029-03-28")
	env := setupGaslessEnv(t)
	ctx := env.ctx
	q := distrokeeper.NewQuerier(env.app.DistroKeeper)

	for _, tc := range []struct {
		date                     string
		network, staking, halves string
	}{
		{"2029-03-28", "5749.48665297", "1437.37166324", "718.68583162"},
		{"2029-03-29", "2874.74332648", "718.68583162", "359.34291581"},
	} {
		net, err := q.Limits(ctx, &distrotypes.QueryLimitsRequest{DistributionType: DistroTypeNetwork, Day: tc.date})
		require.NoError(t, err, tc.date)
		require.Equal(t, aTSCOf(tc.network).String(), net.Allocation.String(), tc.date)
		require.Empty(t, net.RewardTypeLimits)
		require.Equal(t, uint32(2), net.Algorithm)

		st, err := q.Limits(ctx, &distrotypes.QueryLimitsRequest{DistributionType: DistroTypeStaking, Day: tc.date})
		require.NoError(t, err, tc.date)
		require.Equal(t, aTSCOf(tc.staking).String(), st.Allocation.String(), tc.date)
		require.Len(t, st.RewardTypeLimits, 2)
		for _, l := range st.RewardTypeLimits {
			require.Equal(t, aTSCOf(tc.halves).String(), l.Amount.String(), "%s %s", tc.date, l.Id)
		}
	}

	// The base amounts behind them: cycle 1's daily 7,186.85831622, and
	// cycle 2's exactly half the per-cycle amount over the same days.
	v1 := DistroAlgorithm
	whole := limits.Rules{BaseDecimals: 18, Precision: distroPrecision, Emission: distroSchedule,
		Types: map[string][]limits.Rule{"all": {{FromDay: DistroOriginDay, Base: distroSchedule, Shares: []math.LegacyDec{math.LegacyOneDec()}}}}}
	c1, err := whole.Allocation(ctx, "all", DistroOriginDay, v1)
	require.NoError(t, err)
	require.Equal(t, aTSCOf("7186.85831622").String(), c1.String())
	c2, err := whole.Allocation(ctx, "all", dayOf(t, "2029-03-29"), v1)
	require.NoError(t, err)
	half := math.NewIntWithDecimal(5_250_000, 18).QuoRaw(1461)
	require.Equal(t, half.QuoRaw(1e10).MulRaw(1e10).String(), c2.String())
	require.Equal(t, aTSCOf("3593.42915811").String(), c2.String())

	// The four-calendar-year cycles (D-3): every boundary on March 29, and
	// the first 1,460-day cycle 2097-03-29 to 2101-03-28.
	for _, b := range []string{"2029-03-29", "2033-03-29", "2097-03-29", "2101-03-29", "2125-03-29"} {
		_, start, _, err := limits.Cycle(distroSchedule, dayOf(t, b))
		require.NoError(t, err)
		require.Equal(t, b, distrotypes.DateFromDay(start))
		_, prev, _, err := limits.Cycle(distroSchedule, dayOf(t, b)-1)
		require.NoError(t, err)
		require.NotEqual(t, b, distrotypes.DateFromDay(prev), "the day before %s is in the cycle before", b)
	}
	n, start, days, err := limits.Cycle(distroSchedule, dayOf(t, "2101-03-28"))
	require.NoError(t, err)
	require.Equal(t, uint32(18), n)
	require.Equal(t, "2097-03-29", distrotypes.DateFromDay(start))
	require.Equal(t, uint32(1460), days)
	c19, err := whole.Allocation(ctx, "all", dayOf(t, "2100-03-01"), v1)
	require.NoError(t, err)
	// Cycle 19 is at precision 8 + 6 = 14 decimal places (one more from
	// cycles 4, 7, 10, 13, 16 and 19).
	short := math.NewIntWithDecimal(10_500_000, 18).QuoRaw(1 << 18).QuoRaw(1460)
	require.Equal(t, short.QuoRaw(1e4).MulRaw(1e4).String(), c19.String())
}

// distroNetworksPin is the network table as this test expects it, one entry
// per chain ID, every field. It is held here on purpose, apart from
// distroNetworks: setting or changing a network's value means editing both,
// so neither happens by accident. Once a network has run v4.3 its first
// date must never change: until its first distribution exists, the module
// treats a changed coded start day as a new type and rewrites the type's
// record at the next block, so an edited date silently moves the start of
// emission on the nodes that run the edit, and splits them from the nodes
// that do not.
var distroNetworksPin = map[string]distroNetwork{
	"tsc_87878-1": {
		name: "mainnet", chainID: "tsc_87878-1",
		firstDate:    "2027-01-01", // TSC design decision D-9
		oldStartDate: "2025-03-29",
		owner:        "tsc1xkymmauvpa7y7zjlxj2j448xx7whmjrxpfzjpl",
		// The supply check on, base 0 (the TSC design's Technical
		// reference, section 3).
		supplyCheck: true,
		supplyBase:  "0",
	},
	"tsc_8878788-4": {
		name: "testnet", chainID: "tsc_8878788-4",
		firstDate:    "", // TO SET AT RELEASE
		oldStartDate: "2025-07-22",
		owner:        "tsc1a467v4dw9xrtn6ktur2parfxqnd03999u9h9hn",
		supplyCheck:  false,
		supplyBase:   "0",
	},
}

// TestDistroFirstDates pins the network table, and checks how a chain ID
// finds its entry, the local rule, and the upgrade's first-date check.
func TestDistroFirstDates(t *testing.T) {
	// The table is the pin: the same chain IDs and every field, every set
	// date a valid date, every set owner a canonical tsc address.
	got := map[string]distroNetwork{}
	for _, n := range distroNetworks {
		_, dup := got[n.chainID]
		require.False(t, dup, n.chainID)
		got[n.chainID] = n
		if n.firstDate != "" {
			_, err := distrotypes.DayFromDate(n.firstDate)
			require.NoError(t, err, "%s: first date %q", n.name, n.firstDate)
		}
		_, err := distrotypes.DayFromDate(n.oldStartDate)
		require.NoError(t, err, "%s: old start date %q", n.name, n.oldStartDate)
		if n.owner != "" {
			hrp, bz, err := bech32.DecodeAndConvert(n.owner)
			require.NoError(t, err, "%s: owner %q", n.name, n.owner)
			require.Equal(t, "tsc", hrp, "%s: owner %q", n.name, n.owner)
			require.Len(t, bz, 20, "%s: owner %q", n.name, n.owner)
			require.Equal(t, n.owner, sdk.AccAddress(bz).String(), "%s: owner %q is not canonical", n.name, n.owner)
		}
	}
	require.Equal(t, distroNetworksPin, got, "distroNetworks and distroNetworksPin must be changed together")

	// Mainnet's first date is 2027-01-01, for both types (D-9).
	mainnetDay, err := distroFirstDay("tsc_87878-1", func() (time.Time, bool) { return time.Time{}, false }, time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC))
	require.NoError(t, err)
	require.Equal(t, "2027-01-01", distrotypes.DateFromDay(mainnetDay))
	require.NoError(t, checkDistroFirstDay("tsc_87878-1", mainnetDay, time.Date(2026, 12, 18, 15, 0, 0, 0, time.UTC)), "an upgrade in December 2026")
	require.ErrorContains(t, checkDistroFirstDay("tsc_87878-1", mainnetDay, time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)), "so it must be that day or later")

	// The old start date each chain's upgrade expects: the network's, or
	// the coded origin for a chain not in the table.
	for chainID, want := range map[string]string{"tsc_87878-1": "2025-03-29", "tsc_8878788-4": "2025-07-22", "tsc_8878788-1": "2025-03-29", "chain-test": "2025-03-29"} {
		d, err := distroOldStartDay(chainID)
		require.NoError(t, err, chainID)
		require.Equal(t, want, distrotypes.DateFromDay(d), chainID)
	}
	// Mainnet's old start date is the origin of TSC's emission schedule.
	mainnetOld, err := distroOldStartDay("tsc_87878-1")
	require.NoError(t, err)
	require.Equal(t, DistroOriginDay, mainnetOld, "mainnet's oldStartDate and DistroOriginDay must be the same day")

	// An unset entry makes the upgrade refuse on that chain.
	for _, n := range distroNetworks {
		if n.firstDate == "" {
			require.ErrorContains(t, checkDistroFirstDay(n.chainID, dayOf(t, "2027-01-10"), time.Date(2027, 1, 9, 12, 0, 0, 0, time.UTC)),
				"is not set in this build", n.name)
		}
	}

	// Only the full chain ID finds an entry: another revision of the same
	// chain (devnet and the local scripts' tsc_8878788-1, a testnet
	// relaunched from genesis) is another chain.
	for chainID, want := range map[string]string{
		"tsc_87878-1": "mainnet", "tsc_8878788-4": "testnet",
		"tsc_87878-2": "", "tsc_8878788-1": "", "tsc_8878788-5": "",
		"tsc_878780-1": "", "tsc_9000-1": "", "localchain_9000-2": "", "chain-test": "", "": "",
	} {
		n := distroNetworkOf(chainID)
		if want == "" {
			require.Nil(t, n, chainID)
		} else {
			require.NotNil(t, n, chainID)
			require.Equal(t, want, n.name, chainID)
		}
	}

	noGenesis := func() (time.Time, bool) { return time.Time{}, false }
	genesisAt := func(tm time.Time) func() (time.Time, bool) { return func() (time.Time, bool) { return tm, true } }
	now := time.Date(2026, 12, 8, 23, 59, 0, 0, time.UTC)
	genesis := time.Date(2026, 11, 30, 1, 0, 0, 0, time.UTC)

	day := func(chainID string, gt func() (time.Time, bool)) string {
		d, err := distroFirstDay(chainID, gt, now)
		require.NoError(t, err, chainID)
		return distrotypes.DateFromDay(d)
	}
	// The local rule, for a chain not in the table: the day of its genesis,
	// else today.
	require.Equal(t, "2026-11-30", day("tsc_9000-1", genesisAt(genesis)))
	require.Equal(t, "2026-12-08", day("tsc_9000-1", noGenesis))
	// DistroLocalFirstDate comes first.
	useDistroLocalFirstDate(t, "2027-02-03")
	require.Equal(t, "2027-02-03", day("tsc_9000-1", genesisAt(genesis)))
	require.Equal(t, "2027-02-03", day("tsc_8878788-1", noGenesis))
	// An unset entry falls back to the same rule, so a chain begun from
	// genesis with that ID still starts.
	setDistroNetworkFirstDate(t, "testnet", "")
	require.Equal(t, "2027-02-03", day("tsc_8878788-4", noGenesis))

	// A set entry is its chain's date, never the local rule's, and only for
	// that chain ID.
	setDistroNetworkFirstDate(t, "mainnet", "2027-01-10")
	require.Equal(t, "2027-01-10", day("tsc_87878-1", genesisAt(genesis)))
	require.Equal(t, "2027-02-03", day("tsc_87878-2", noGenesis), "another revision is another chain")

	// The upgrade's check: the first date must be the upgrade day or later.
	jan8, jan9, jan10, jan11, jan14 := dayOf(t, "2027-01-08"), dayOf(t, "2027-01-09"), dayOf(t, "2027-01-10"), dayOf(t, "2027-01-11"), dayOf(t, "2027-01-14")
	upgrade := time.Date(2027, 1, 9, 17, 0, 0, 0, time.UTC)
	require.NoError(t, checkDistroFirstDay("tsc_87878-1", jan10, upgrade))
	require.NoError(t, checkDistroFirstDay("tsc_87878-1", jan10, upgrade.Add(24*time.Hour)), "the upgrade day itself")
	require.NoError(t, checkDistroFirstDay("tsc_87878-1", jan10, upgrade.Add(-24*time.Hour)), "two days after the upgrade day")
	require.ErrorContains(t, checkDistroFirstDay("tsc_87878-1", jan9, upgrade), "the app was built with distro first date 2027-01-09")
	require.ErrorContains(t, checkDistroFirstDay("tsc_87878-1", jan10, upgrade.Add(48*time.Hour)),
		"the distro first date is 2027-01-10, but the upgrade runs on 2027-01-11, so it must be that day or later")
	// A table network: a block at exactly midnight is on the day that
	// midnight starts.
	require.ErrorContains(t, checkDistroFirstDay("tsc_87878-1", jan10, time.Date(2027, 1, 11, 0, 0, 0, 0, time.UTC)), "so it must be that day or later")
	require.NoError(t, checkDistroFirstDay("tsc_87878-1", jan10, time.Date(2027, 1, 10, 23, 59, 59, 999_999_999, time.UTC)))
	// A chain not in the table passes whatever its date: a date before the
	// upgrade day is checked against its snapshot heights instead
	// (distroBackfillSnapshots, TestDistroBackfillSnapshots).
	for _, first := range []uint32{jan8, jan9, jan10, jan11, jan14} {
		require.NoError(t, checkDistroFirstDay("tsc_9000-1", first, upgrade), distrotypes.DateFromDay(first))
	}
}

// setDistroNetworkFirstDate sets a network's entry for the test.
func setDistroNetworkFirstDate(t *testing.T, name, date string) {
	t.Helper()
	for i := range distroNetworks {
		if distroNetworks[i].name == name {
			prev := distroNetworks[i].firstDate
			t.Cleanup(func() { distroNetworks[i].firstDate = prev })
			distroNetworks[i].firstDate = date
			return
		}
	}
	t.Fatalf("no network %s", name)
}

// addDistroNetwork adds n to distroNetworks for the test.
func addDistroNetwork(t *testing.T, n distroNetwork) {
	t.Helper()
	require.Nil(t, distroNetworkOf(n.chainID), n.chainID)
	prev := distroNetworks
	t.Cleanup(func() { distroNetworks = prev })
	distroNetworks = append(append([]distroNetwork{}, prev...), n)
}

// The app reads the chain ID and genesis time from the genesis file under
// --home, as at start-up, and builds its types from them: an unset entry
// still starts (the local rule), a set entry gives its date.
func TestDistroFirstDayAtStartUp(t *testing.T) {
	home := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(home, "config"), 0o755))
	genesis := map[string]any{"chain_id": "tsc_87878-1", "genesis_time": "2026-11-30T01:02:03Z", "app_state": map[string]any{}}
	bz, err := json.Marshal(genesis)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(home, "config", "genesis.json"), bz, 0o600))
	opts := simtestutil.AppOptionsMap{flags.FlagHome: home}

	gt, ok := genesisTimeFromOpts(opts)
	require.True(t, ok)
	require.Equal(t, time.Date(2026, 11, 30, 1, 2, 3, 0, time.UTC), gt.UTC())
	_, ok = genesisTimeFromOpts(simtestutil.AppOptionsMap{flags.FlagHome: t.TempDir()})
	require.False(t, ok)

	build := func() *ChainApp {
		return NewChainApp(log.NewNopLogger(), dbm.NewMemDB(), nil, false, opts)
	}
	require.Equal(t, dayOf(t, "2027-01-01"), build().distroFirstDay, "mainnet's entry")
	setDistroNetworkFirstDate(t, "mainnet", "")
	require.Equal(t, dayOf(t, "2026-11-30"), build().distroFirstDay, "unset mainnet entry: the genesis day")
	setDistroNetworkFirstDate(t, "mainnet", "2027-01-10")
	a := build()
	require.Equal(t, dayOf(t, "2027-01-10"), a.distroFirstDay)
	for _, dt := range a.DistroKeeper.TypeDefinitions().List() {
		require.Equal(t, dayOf(t, "2027-01-10"), dt.StartDay, dt.Id)
	}
}

// genesisTimeFromOpts reads genesis_time as a full decode of the file into
// a struct with that one field would, for a missing file, a file with no
// genesis_time, and files malformed before or at the field: the reference
// below is that decode. It stops at the field, so it does not read what
// comes after it (a file malformed only after the field still gives its
// time).
func TestGenesisTimeFromOpts(t *testing.T) {
	when := time.Date(2026, 11, 30, 1, 2, 3, 0, time.UTC)
	reference := func(path string) (time.Time, bool) {
		f, err := os.Open(path)
		if err != nil {
			return time.Time{}, false
		}
		defer f.Close()
		var g struct {
			GenesisTime time.Time `json:"genesis_time"`
		}
		if err := json.NewDecoder(f).Decode(&g); err != nil || g.GenesisTime.IsZero() {
			return time.Time{}, false
		}
		return g.GenesisTime, true
	}
	for _, c := range []struct {
		name string
		file string // "" is no file
		ok   bool
	}{
		{"missing file", "", false},
		{"first key", `{"genesis_time":"2026-11-30T01:02:03Z","chain_id":"c","app_state":{"x":[1,2,{"y":null}]}}`, true},
		{"after the app state", `{"chain_id":"c","app_state":{"genesis_time":"1999-01-01T00:00:00Z"},"genesis_time":"2026-11-30T01:02:03Z"}`, true},
		{"another case", `{"Genesis_Time":"2026-11-30T01:02:03Z"}`, true},
		{"no genesis_time", `{"chain_id":"c","app_state":{}}`, false},
		{"only in the app state", `{"chain_id":"c","app_state":{"genesis_time":"2026-11-30T01:02:03Z"}}`, false},
		{"null", `{"genesis_time":null}`, false},
		{"zero time", `{"genesis_time":"0001-01-01T00:00:00Z"}`, false},
		{"a number", `{"genesis_time":5}`, false},
		{"not a time", `{"genesis_time":"2026-11-30"}`, false},
		{"empty file", ``, false},
		{"not JSON", `genesis_time: 2026-11-30T01:02:03Z`, false},
		{"an array", `[{"genesis_time":"2026-11-30T01:02:03Z"}]`, false},
		{"top-level null", `null`, false},
		{"malformed before the field", `{"chain_id":"c","app_state":{"x":},"genesis_time":"2026-11-30T01:02:03Z"}`, false},
		{"truncated at the field", `{"chain_id":"c","genesis_time":"2026-11-30T01:02`, false},
		{"truncated before the field", `{"chain_id":"c","app_state":{`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			path := filepath.Join(home, "config", "genesis.json")
			if c.file != "" || c.name == "empty file" {
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
				require.NoError(t, os.WriteFile(path, []byte(c.file), 0o600))
			}
			got, ok := genesisTimeFromOpts(simtestutil.AppOptionsMap{flags.FlagHome: home})
			require.Equal(t, c.ok, ok)
			want, wantOK := reference(path)
			require.Equal(t, wantOK, ok, "the reference decode")
			require.Equal(t, want, got, "the reference decode")
			if ok {
				require.True(t, when.Equal(got), got)
			}
		})
	}
	t.Run("malformed only after the field", func(t *testing.T) {
		home := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(home, "config"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(home, "config", "genesis.json"),
			[]byte(`{"genesis_time":"2026-11-30T01:02:03Z","app_state":{"x":}`), 0o600))
		got, ok := genesisTimeFromOpts(simtestutil.AppOptionsMap{flags.FlagHome: home})
		require.True(t, ok)
		require.True(t, when.Equal(got), got)
	})
}

// `tscd init` takes its genesis from the basic manager: the distro genesis
// it writes is TSC's, and the app accepts it.
func TestDistroDefaultGenesisValidates(t *testing.T) {
	chainApp := Setup(t, gaslessTestChainID, 9001)
	gen := chainApp.BasicModuleManager.DefaultGenesis(chainApp.AppCodec())
	var gs distrotypes.GenesisState
	require.NoError(t, chainApp.AppCodec().UnmarshalJSON(gen[distrotypes.ModuleName], &gs))
	// The written genesis has no emission_settings key: the chain records
	// no decimals, and the module no longer parses one.
	var keys map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(gen[distrotypes.ModuleName], &keys))
	require.NotContains(t, keys, "emission_settings")
	require.Equal(t, DistroParams(), gs.Params)
	require.Empty(t, gs.TypeStates)
	require.NoError(t, chainApp.BasicModuleManager.ValidateGenesis(chainApp.AppCodec(), chainApp.TxConfig(), gen))
}

// The removed module's messages still decode under their old type URLs and
// amino names, beside the new module's, which use other names.
func TestLegacyDistroMessagesDecode(t *testing.T) {
	env := setupGaslessEnv(t)
	mint := &legacydistro.MsgMint{Amount: "5", Minter: env.operator.String()}
	update := &legacydistro.MsgUpdateParams{Authority: env.operator.String(), Params: removedDistroParams()}
	require.Equal(t, "/distro.v1.MsgMint", sdk.MsgTypeURL(mint))
	require.Equal(t, "/distro.v1.MsgUpdateParams", sdk.MsgTypeURL(update))
	require.Equal(t, "/distro.v2.MsgUpdateParams", sdk.MsgTypeURL(&distrotypes.MsgUpdateParams{}))

	bz := env.encode(env.signTx(env.operatorPriv, nil, 200_000, nil, mint, update))
	tx, err := env.app.TxConfig().TxDecoder()(bz)
	require.NoError(t, err)
	msgs := tx.GetMsgs()
	require.Len(t, msgs, 2)
	require.Equal(t, mint, msgs[0])
	require.Equal(t, update, msgs[1])

	signers, _, err := env.app.AppCodec().GetMsgV1Signers(mint)
	require.NoError(t, err)
	require.Equal(t, [][]byte{env.operator}, signers)

	reg := env.app.InterfaceRegistry()
	for _, url := range []string{"/distro.v1.MsgMint", "/distro.v1.MsgUpdateParams", "/distro.v2.MsgVote", "/distro.v2.MsgUpdateParams"} {
		_, err := reg.Resolve(url)
		require.NoError(t, err, url)
	}

	amino := env.app.LegacyAmino()
	j, err := amino.MarshalJSON(mint)
	require.NoError(t, err)
	require.Contains(t, string(j), `"distro/MsgMint"`)
	j, err = amino.MarshalJSON(&distrotypes.MsgUpdateParams{Authority: env.operator.String(), Params: DistroParams()})
	require.NoError(t, err)
	require.Contains(t, string(j), `"nodelabs/x/distro/MsgUpdateParams"`)

	// Nothing handles the old messages.
	require.Nil(t, env.app.MsgServiceRouter().Handler(mint))
	require.Nil(t, env.app.MsgServiceRouter().Handler(update))
}

// distroExport is the distro genesis exported from a chain whose types
// started on 2026-12-02, run until that date's distributions are VOTING: it
// carries type states and distributions on that date.
func distroExport(t *testing.T) json.RawMessage {
	t.Helper()
	useDistroLocalFirstDate(t, v4_3FirstDate)
	env := setupGaslessEnv(t)
	env.runToDayAfter(v4_3FirstDate, time.Second)
	gs, err := env.app.DistroKeeper.ExportGenesis(env.ctx)
	require.NoError(t, err)
	require.NotEmpty(t, gs.TypeStates)
	require.NotEmpty(t, gs.Distributions)
	for _, s := range gs.TypeStates {
		require.Equal(t, dayOf(t, v4_3FirstDate), s.StartDay, s.DistributionType)
	}
	return env.app.AppCodec().MustMarshalJSON(gs)
}

// `tscd genesis validate-genesis` checks a genesis with the throwaway app
// the CLI builds (cmd/tscd/root.go), which has no genesis file and no chain
// ID, so its types start on today's fallback date. It validates the distro
// genesis on its own and leaves the check against the types to InitChain:
// an export whose type states are on another date passes.
func TestDistroValidateGenesisWithoutChain(t *testing.T) {
	export := distroExport(t)
	useDistroLocalFirstDate(t, "")
	throwaway := NewChainApp(log.NewNopLogger(), dbm.NewMemDB(), nil, false, simtestutil.NewAppOptionsWithFlagHome(t.TempDir()))
	require.False(t, throwaway.distroChainKnown)
	require.Equal(t, uint32(distrotypes.DayOf(time.Now())), throwaway.distroFirstDay, "the fallback: today")
	require.NoError(t, throwaway.BasicModuleManager[distrotypes.ModuleName].(distroModuleBasic).ValidateGenesis(
		throwaway.AppCodec(), throwaway.TxConfig(), export))

	// It still refuses a genesis that is invalid on its own.
	var gs distrotypes.GenesisState
	throwaway.AppCodec().MustUnmarshalJSON(export, &gs)
	gs.Params.Approval.VotingPeriod = 0
	require.Error(t, throwaway.BasicModuleManager[distrotypes.ModuleName].(distroModuleBasic).ValidateGenesis(
		throwaway.AppCodec(), throwaway.TxConfig(), throwaway.AppCodec().MustMarshalJSON(&gs)))

	// A grant of TSC's own action, tsc.rewards.nano.release, as an export
	// of a chain that released Nano rewards carries: accepted module-wide;
	// refused with a scope, and so is an action no one defines.
	validateGrants := func(grants ...accesstypes.Grant) error {
		var gs distrotypes.GenesisState
		throwaway.AppCodec().MustUnmarshalJSON(export, &gs)
		gs.Grants = grants
		return throwaway.BasicModuleManager[distrotypes.ModuleName].(distroModuleBasic).ValidateGenesis(
			throwaway.AppCodec(), throwaway.TxConfig(), throwaway.AppCodec().MustMarshalJSON(&gs))
	}
	grantee := sdk.AccAddress(make([]byte, 20)).String()
	require.NoError(t, validateGrants(accesstypes.Grant{Grantee: grantee, Action: nanorewardstypes.ActionRelease}))
	require.NoError(t, validateGrants(
		accesstypes.Grant{Grantee: grantee, Action: nanorewardstypes.ActionRelease},
		accesstypes.Grant{Grantee: grantee, Action: distrotypes.ActionTrustedAdd}))
	require.ErrorContains(t, validateGrants(accesstypes.Grant{Grantee: grantee, Action: nanorewardstypes.ActionRelease, Scope: DistroTypeNetwork}), "module-wide")
	require.ErrorContains(t, validateGrants(accesstypes.Grant{Grantee: grantee, Action: "tsc.rewards.unknown"}), "vocabulary")
	require.Error(t, validateGrants(
		accesstypes.Grant{Grantee: grantee, Action: nanorewardstypes.ActionRelease},
		accesstypes.Grant{Grantee: grantee, Action: nanorewardstypes.ActionRelease}), "a duplicate")
}

// An app that knows its chain validates a distro genesis against its types:
// it accepts the export on the types it was taken with, and refuses it on
// types that start on another date.
func TestDistroValidateGenesisWithChain(t *testing.T) {
	export := distroExport(t)
	opts := simtestutil.AppOptionsMap{flags.FlagHome: t.TempDir(), flags.FlagChainID: "chain-test"}
	build := func(first string) *ChainApp {
		useDistroLocalFirstDate(t, first)
		a := NewChainApp(log.NewNopLogger(), dbm.NewMemDB(), nil, false, opts)
		require.True(t, a.distroChainKnown)
		require.Equal(t, dayOf(t, first), a.distroFirstDay)
		return a
	}
	validate := func(a *ChainApp) error {
		return a.BasicModuleManager[distrotypes.ModuleName].(distroModuleBasic).ValidateGenesis(a.AppCodec(), a.TxConfig(), export)
	}
	require.NoError(t, validate(build(v4_3FirstDate)))
	require.ErrorContains(t, validate(build("2026-12-20")),
		`type state for "network" has start_day 2026-12-02; the type starts on 2026-12-20 in code`)
}

// TSC's limit rules, pinned rule by rule: one rule per type from the origin
// day on the shared schedule; network 0.80 with no reward-type limits;
// staking 0.20 split into "standard" (exactly staking.validator and
// staking.delegator) and "extended" (exactly staking.extended.delegator),
// 0.50 each.
func TestDistroLimitRulesPinned(t *testing.T) {
	dec := math.LegacyMustNewDecFromStr
	require.Equal(t, uint32(18), DistroLimitRules.BaseDecimals)
	require.Equal(t, limits.Schedule{OriginDay: dayOf(t, "2025-03-29"), CycleAmount: math.NewIntWithDecimal(10_500_000, 18),
		CycleYears: 4, DecayNumerator: 1, DecayDenominator: 2}, distroSchedule)
	// The emission schedule is the same schedule; the precision is the
	// nodelabs helper's steps by cycle: 8 from day 0, one more on the first
	// day of every third cycle from cycle 4, to 18 from cycle 31.
	require.Equal(t, distroSchedule, DistroLimitRules.Emission)
	steps, err := limits.PrecisionByCycles(distroSchedule, 8, 3, 18)
	require.NoError(t, err)
	require.Equal(t, steps, DistroLimitRules.Precision)
	require.Equal(t, limits.PrecisionStep{FromDay: 0, Decimals: 8}, DistroLimitRules.Precision[0])
	require.Len(t, DistroLimitRules.Precision, 11)
	for i, s := range DistroLimitRules.Precision[1:] {
		year := 2025 + 4*3*(i+1)
		require.Equal(t, fmt.Sprintf("%d-03-29", year), distrotypes.DateFromDay(s.FromDay), "step %d", i+1)
		require.Equal(t, uint32(9+i), s.Decimals)
	}
	require.Len(t, DistroLimitRules.Types, 2)

	network := DistroLimitRules.Types["network"]
	require.Len(t, network, 1)
	require.Equal(t, DistroOriginDay, network[0].FromDay)
	require.Equal(t, distroSchedule, network[0].Base)
	require.Equal(t, []math.LegacyDec{dec("0.8")}, network[0].Shares)
	require.Empty(t, network[0].RewardTypeLimits, "network has no reward-type limits")

	staking := DistroLimitRules.Types["staking"]
	require.Len(t, staking, 1)
	require.Equal(t, DistroOriginDay, staking[0].FromDay)
	require.Equal(t, distroSchedule, staking[0].Base)
	require.Equal(t, []math.LegacyDec{dec("0.2")}, staking[0].Shares)
	require.Equal(t, []distrotypes.RewardTypeLimit{
		{ID: "standard", Share: dec("0.5"), RewardTypes: []string{"staking.validator", "staking.delegator"}},
		{ID: "extended", Share: dec("0.5"), RewardTypes: []string{"staking.extended.delegator"}},
	}, staking[0].RewardTypeLimits)
}
