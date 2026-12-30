package app

import (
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
	"github.com/nodelabs-sdk/nodelabs/x/distro/networktest"
	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"

	tscdistrokeeper "github.com/TrustedSmartChain/tsc/v4/x/tscdistro/keeper"
	tscdistrotypes "github.com/TrustedSmartChain/tsc/v4/x/tscdistro/types"

	"github.com/TrustedSmartChain/tsc/v4/app/legacydistro"
	"github.com/TrustedSmartChain/tsc/v4/emission"
)

// writtenDistroAlgorithms is TSC's algorithms written out by hand, apart
// from DistroAlgorithms (the TSC design's Technical reference, section 4;
// the module's D-192): algorithm 2, effective from firstDay, listing network
// (network.node.trust; network.node.nano with one optional date field,
// hold_start_date) and staking (staking.validator, staking.delegator,
// staking.extended.delegator). networktest.CheckNetwork compares the code with it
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
		ClaimCheck:     tscdistrokeeper.Keeper{},
		NetworkActions: DistroNetworkActions(),
	}
}

// distroRewardDecimals is the decimals of TSC's reward coin's base unit, aTSC
// (1 TSC = 10^18 aTSC), in which every amount of the schedule and the summary
// check is written. The chain records no decimals; TestDistroNetworkCheck
// compares this with the bank denomination metadata, which the EVM coin info
// is read from.
const distroRewardDecimals uint32 = 18

// writtenDistroSchedule is amounts of TSC's schedule written out by hand, in
// aTSC (D-199): the schedule's first day, the day before mainnet's first
// date (the v4.3 pre-mint's total), and the seven dates of the start-up
// check (distroD19Table, the TSC design's Technical reference, section 5).
// networktest.CheckNetwork compares DistroLimitRules with them.
func writtenDistroSchedule(t *testing.T) []networktest.ScheduleAmount {
	t.Helper()
	rows := append([]struct{ date, forDay, through string }{
		{"2025-03-29", "7186858316220000000000", "7186858316220000000000"},
		{"2027-01-14", "7186858316220000000000", "4721765913756540000000000"},
	}, distroD19Table...)
	out := make([]networktest.ScheduleAmount, len(rows))
	for i, r := range rows {
		out[i] = networktest.ScheduleAmount{Day: dayOf(t, r.date), ForDay: mustDistroAmount(r.forDay), ThroughDay: mustDistroAmount(r.through)}
	}
	return out
}

// The module's test helper (networktest.CheckNetwork) on TSC's config,
// algorithms, limit rules, summary check and written schedule amounts, with
// the algorithms compared with the written-out copy (D-192), and on the
// genesis the v4.3 upgrade builds for mainnet and the default genesis. On mainnet the copy's effective date is written as a number,
// 20833, 2027-01-15 (D-9), so the code's date for mainnet is checked too. The
// other first dates (each set in distroNetworks, a local chain's, dates
// across precision steps) check the rest of the network for an algorithm
// effective that day.
func TestDistroNetworkCheck(t *testing.T) {
	schedule := writtenDistroSchedule(t)
	check := func(firstDay uint32, written []distrotypes.Algorithm, gs *distrotypes.GenesisState) error {
		return networktest.CheckNetwork(distroDefinitions(firstDay), written, DistroLimitRules, DistroSummaryCheck, DistroTreeFormats(firstDay), schedule, gs)
	}
	mainnetDay, err := distroFirstDay("tsc_87878-1", func() (time.Time, bool) { return time.Time{}, false }, time.Now())
	require.NoError(t, err)
	require.NoError(t, check(mainnetDay, writtenDistroAlgorithms(20833), DistroGenesis()))
	// The genesis the v4.3 upgrade gives the module on mainnet, the one
	// network in the table: TSC's params with the network's owner, no
	// snapshot.
	for _, chainID := range []string{"tsc_87878-1"} {
		n := distroNetworkOf(chainID)
		require.NotNil(t, n, chainID)
		require.NotEmpty(t, n.owner, chainID)
		local, err := distroUpgradeLocalValues(chainID, mainnetDay, time.Date(2027, 1, 13, 12, 0, 0, 0, time.UTC), 1_000_000)
		require.NoError(t, err, chainID)
		require.NoError(t, check(mainnetDay, writtenDistroAlgorithms(20833), distroUpgradeGenesis(n.owner, local)), chainID)
	}

	days := []uint32{dayOf(t, "2025-03-29"), dayOf(t, "2026-07-04"), dayOf(t, "2026-12-09"), dayOf(t, "2029-03-29"), dayOf(t, "2037-03-28"),
		dayOf(t, "2037-03-29"), dayOf(t, "2040-01-01"), dayOf(t, "2101-03-29")}
	for _, n := range distroNetworks {
		if n.firstDate != "" {
			days = append(days, dayOf(t, n.firstDate))
		}
	}
	for _, day := range days {
		require.NoError(t, check(day, writtenDistroAlgorithms(day), DistroGenesis()), distrotypes.DateFromDay(day))
	}
	// The schedule is written in aTSC, the reward coin's base unit: the
	// display unit's exponent in the bank denomination metadata TSC's
	// genesis writes (the EVM coin info is read from it) is 18.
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

	require.NoError(t, DistroConfig().Validate())
	require.NoError(t, DistroParams().Validate())

	// The helper fails on a written amount one aTSC off, on either value of
	// any written day.
	for i := range schedule {
		for _, through := range []bool{false, true} {
			off := append([]networktest.ScheduleAmount(nil), schedule...)
			if through {
				off[i].ThroughDay = off[i].ThroughDay.AddRaw(1)
			} else {
				off[i].ForDay = off[i].ForDay.AddRaw(1)
			}
			err := networktest.CheckNetwork(distroDefinitions(mainnetDay), writtenDistroAlgorithms(20833), DistroLimitRules, DistroSummaryCheck, DistroTreeFormats(mainnetDay), off, nil)
			require.ErrorContains(t, err, "is written out", "%s through=%v", distrotypes.DateFromDay(schedule[i].Day), through)
		}
	}
	// And on no summary check, or no limit rules.
	require.ErrorContains(t, networktest.CheckNetwork(distroDefinitions(mainnetDay), writtenDistroAlgorithms(20833), DistroLimitRules, nil, DistroTreeFormats(mainnetDay), schedule, nil), "summary check")
	require.ErrorContains(t, networktest.CheckNetwork(distroDefinitions(mainnetDay), writtenDistroAlgorithms(20833), nil, DistroSummaryCheck, DistroTreeFormats(mainnetDay), schedule, nil), "limit rules")
	// And on tree formats that start after the types' first date.
	require.Error(t, networktest.CheckNetwork(distroDefinitions(mainnetDay), writtenDistroAlgorithms(20833), DistroLimitRules, DistroSummaryCheck, DistroTreeFormats(mainnetDay+1), schedule, nil), "tree formats")

	// The comparison fails on any change to the algorithm in code: its
	// number, its effective date, a type, a reward type, an attribute field.
	changed := func(edit func(a *distrotypes.Algorithm)) []distrotypes.Algorithm {
		as := writtenDistroAlgorithms(20833)
		edit(&as[0])
		return as
	}
	for name, written := range map[string][]distrotypes.Algorithm{
		"another effective date": changed(func(a *distrotypes.Algorithm) { a.EffectiveDay = 20834 }),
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
		require.Error(t, check(mainnetDay, written, DistroGenesis()), name)
	}
}

// The chain's distribution type and reward type ids are emission's, the ids
// its summary check knows, and the ones the algorithms list: a change to
// either side fails here. network.node.nano is also x/tscdistro's id, which
// its claim check matches.
func TestDistroTypeIDsAreEmissions(t *testing.T) {
	require.Equal(t, "network", emission.DistributionTypeNetwork)
	require.Equal(t, "staking", emission.DistributionTypeStaking)
	require.Equal(t, emission.DistributionTypeNetwork, DistroTypeNetwork)
	require.Equal(t, emission.DistributionTypeStaking, DistroTypeStaking)
	for _, pair := range [][3]string{
		{"network.node.trust", emission.RewardTypeNetworkNodeTrust, DistroRewardNodeTrust},
		{"network.node.nano", emission.RewardTypeNetworkNodeNano, DistroRewardNodeNano},
		{"staking.validator", emission.RewardTypeStakingValidator, DistroRewardStakingValidator},
		{"staking.delegator", emission.RewardTypeStakingDelegator, DistroRewardStakingDelegator},
		{"staking.extended.delegator", emission.RewardTypeStakingExtendedDelegator, DistroRewardStakingExtendedDelegator},
	} {
		require.Equal(t, pair[0], pair[1], "emission's id")
		require.Equal(t, pair[1], pair[2], "the app's id is emission's")
	}
	require.Equal(t, tscdistrotypes.NanoRewardType, emission.RewardTypeNetworkNodeNano)

	// Every reward type the algorithm lists for a type is one emission's
	// summary check accepts for it, and every one it accepts is listed: a
	// summary of every listed reward type is checked, not refused as an
	// error.
	defs, err := distrotypes.NewTypeDefinitions(DistroAlgorithms(dayOf(t, "2027-01-01")), false)
	require.NoError(t, err)
	for _, dt := range defs.List() {
		var summary distrotypes.DistributionSummary
		for _, rt := range DistroAlgorithms(dt.FirstDay)[0].DistributionTypes {
			if rt.Id != dt.Id {
				continue
			}
			for _, r := range rt.RewardTypes {
				summary.RewardTypeTotals = append(summary.RewardTypeTotals, distrotypes.RewardTypeTotal{RewardType: r.Id, Amount: math.ZeroInt()})
			}
		}
		require.NotEmpty(t, summary.RewardTypeTotals, dt.Id)
		reasons, err := DistroSummaryCheck.CheckSummary(dt.Id, dt.FirstDay, summary)
		require.NoError(t, err, dt.Id)
		require.Empty(t, reasons, dt.Id)
	}
	// A reward type of the other type is an error.
	_, err = DistroSummaryCheck.CheckSummary(DistroTypeStaking, dayOf(t, "2027-01-01"), distrotypes.DistributionSummary{
		RewardTypeTotals: []distrotypes.RewardTypeTotal{{RewardType: DistroRewardNodeTrust, Amount: math.ZeroInt()}}})
	require.ErrorIs(t, err, emission.ErrUnknownRewardType)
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
		require.Equal(t, day, dt.FirstDay, dt.Id)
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

	// TSC's own actions (sections 6 and 10), which, like every action of
	// the module, take no scope, and which the distro
	// module accepts as network actions: its naming rule takes them, and
	// "wallet" is no longer a category the module keeps for itself (its
	// D-204), though these start with "tsc".
	require.Equal(t, []distrotypes.NetworkAction{
		{Name: "tsc.rewards.nano.release"},
		{Name: "tsc.rewards.wallet.hold"},
		{Name: "tsc.rewards.wallet.release"},
	}, DistroNetworkActions())
	require.NoError(t, distrotypes.ValidateNetworkActions(DistroNetworkActions()))
	for _, a := range DistroNetworkActions() {
		require.NoError(t, distrotypes.ValidateActionName(a.Name), a.Name)
	}
	require.NotContains(t, distrotypes.ModuleActionCategories, "wallet")

	p := DistroParams()
	require.Equal(t, 4*time.Hour, p.Approval.VotingPeriod)
	require.Equal(t, 48*time.Hour, p.Finalization.ChallengePeriod)
	require.Equal(t, 72*time.Hour, p.Finalization.MinChallengeWindow)
	require.Equal(t, uint32(5), p.Voting.Agents.MaxVotesPerRound)
	require.Equal(t, uint32(5), p.Voting.Agents.MaxChangesPerDay, "TSC's launch value (task T-109)")

	// The genesis is the module's default with TSC's parameters and nothing
	// else: no algorithm (they are in code), no supply cap (the maximum
	// supply is coded config) and no decimals (the chain records none; the
	// network test states them).
	want := distrotypes.DefaultGenesis()
	want.Params = DistroParams()
	require.Equal(t, want, DistroGenesis())
	// Tree format version 1 from the first date, in code (the module's
	// D-173): one entry, which the keeper accepts.
	formats := DistroTreeFormats(day)
	require.Equal(t, distrotypes.TreeFormats{{Number: 1, EffectiveDay: day}}, formats)
	require.NoError(t, formats.Validate())
	for _, date := range []string{"2027-01-01", "2027-01-02", "2101-03-29"} {
		require.Equal(t, uint32(1), formats.VersionForDay(dayOf(t, date)), date)
	}
	require.Zero(t, formats.VersionForDay(day-1), "no version before the first date")

	// The module's two accounts (section 6): distro with Minter only, and
	// distro_bonds, which holds the challenge bonds, with Burner. Both are
	// blocked from receiving through the bank module.
	require.Equal(t, []string{authtypes.Minter}, GetMaccPerms()[distrotypes.ModuleName])
	require.Equal(t, []string{authtypes.Burner}, GetMaccPerms()[distrotypes.BondAccountName])
	require.Equal(t, "distro_bonds", distrotypes.BondAccountName)
	require.True(t, BlockedAddresses()[authtypes.NewModuleAddress(distrotypes.ModuleName).String()])
	require.True(t, BlockedAddresses()[authtypes.NewModuleAddress(distrotypes.BondAccountName).String()])
}

// TSC's limit rules (the TSC design's Technical reference, section 5) give
// the two types' allocations; any other distribution type is an error
// (emission.ErrUnknownDistributionType), on any day. The summary check's
// reasons are emission's.
func TestDistroLimitRulesUnknownType(t *testing.T) {
	day := dayOf(t, "2027-01-01")
	got, err := DistroLimitRules.DistributionTypeAllocationForDay(DistroTypeNetwork, day)
	require.NoError(t, err)
	require.Equal(t, "5749486652970000000000", got.String())
	got, err = DistroLimitRules.DistributionTypeAllocationForDay(DistroTypeStaking, day)
	require.NoError(t, err)
	require.Equal(t, "1437371663240000000000", got.String())
	for _, typ := range []string{"", "Network", "nano", "all", "staking.validator"} {
		for _, d := range []uint32{DistroOriginDay - 1, day, dayOf(t, "2400-01-01")} {
			_, err := DistroLimitRules.DistributionTypeAllocationForDay(typ, d)
			require.ErrorIs(t, err, emission.ErrUnknownDistributionType, "%q on %s", typ, distrotypes.DateFromDay(d))
		}
	}
	s, err := DistroLimitRules.AllocationForDay(day)
	require.NoError(t, err)
	require.Equal(t, "7186858316220000000000", s.String())

	require.Equal(t, []string{"tsc.staking.standard_over_limit", "tsc.staking.extended_over_limit", "tsc.staking.validator_over_limit"},
		DistroSummaryCheck.Reasons())
	_, err = distrotypes.NewSummaryCheckReasons(DistroSummaryCheck)
	require.NoError(t, err)
}

// The daily limits for TSC, against the design's figures: the types'
// allocations through the module's Allocations query, and the limits within
// Staking that the summary check applies (emission.StakingLimitsForDay). Every
// amount is truncated to the date's precision (8), so in aTSC every figure
// ends in ten zeros:
//
//	cycle 1 (2025-03-29 to 2029-03-28): 10,500,000 / 1,461 = 7,186.85831622
//	  network 0.80: 5,749.48665297; staking 0.20: 1,437.37166324,
//	  standard and extended 0.50 of staking: 718.68583162 each,
//	  validators 4% of standard: 28.74743326;
//	cycle 2 (2029-03-29 to 2033-03-28, 1,461 days): half the per-cycle
//	  amount, 5,250,000 / 1,461 = 3,593.42915811; network 2,874.74332648;
//	  staking 718.68583162; each half 359.34291581; validators 14.37371663;
//	cycle 19 (2097-03-29 to 2101-03-28, 1,460 days, as 2100 is not a leap
//	  year): 10,500,000 / 2^18 / 1,460, more a day than over 1,461 days.
func TestDistroDailyLimits(t *testing.T) {
	useDistroLocalFirstDate(t, "2029-03-28")
	env := setupGaslessEnv(t)
	ctx := env.ctx
	q := distrokeeper.NewQuerier(env.app.DistroKeeper)

	for _, tc := range []struct {
		date                                 string
		network, staking, halves, validators string
	}{
		{"2029-03-28", "5749.48665297", "1437.37166324", "718.68583162", "28.74743326"},
		{"2029-03-29", "2874.74332648", "718.68583162", "359.34291581", "14.37371663"},
	} {
		al, err := q.Allocations(ctx, &distrotypes.QueryAllocationsRequest{Date: tc.date})
		require.NoError(t, err, tc.date)
		require.Equal(t, tc.date, al.Date)
		require.Equal(t, DistroAlgorithm, al.Algorithm, tc.date)
		require.Equal(t, []distrotypes.DistributionTypeAllocation{
			{DistributionType: DistroTypeNetwork, Limit: aTSCOf(tc.network)},
			{DistributionType: DistroTypeStaking, Limit: aTSCOf(tc.staking)},
		}, al.Allocations, tc.date)
		all, err := DistroLimitRules.AllocationForDay(dayOf(t, tc.date))
		require.NoError(t, err)
		require.Equal(t, all.String(), al.Limit.String(), tc.date)

		within := emission.StakingLimitsForDay(dayOf(t, tc.date))
		require.Equal(t, aTSCOf(tc.halves).String(), within.Standard.String(), "%s standard", tc.date)
		require.Equal(t, aTSCOf(tc.halves).String(), within.Extended.String(), "%s extended", tc.date)
		require.Equal(t, aTSCOf(tc.validators).String(), within.Validators.String(), "%s validators", tc.date)
	}
	// The design's cycle-1 table (Technical reference, section 5), in aTSC
	// as written there.
	cycle1 := emission.StakingLimitsForDay(dayOf(t, "2027-01-01"))
	require.Equal(t, "718685831620000000000", cycle1.Standard.String())
	require.Equal(t, "718685831620000000000", cycle1.Extended.String())
	require.Equal(t, "28747433260000000000", cycle1.Validators.String())

	// The base amounts behind them: cycle 1's daily 7,186.85831622, and
	// cycle 2's exactly half the per-cycle amount over the same days.
	c1, err := DistroLimitRules.AllocationForDay(DistroOriginDay)
	require.NoError(t, err)
	require.Equal(t, aTSCOf("7186.85831622").String(), c1.String())
	c2, err := DistroLimitRules.AllocationForDay(dayOf(t, "2029-03-29"))
	require.NoError(t, err)
	half := math.NewIntWithDecimal(5_250_000, 18).QuoRaw(1461)
	require.Equal(t, half.QuoRaw(1e10).MulRaw(1e10).String(), c2.String())
	require.Equal(t, aTSCOf("3593.42915811").String(), c2.String())

	// The four-calendar-year cycles (D-3): the amount changes on every
	// March 29 boundary and on no day before it in the cycle.
	for _, b := range []string{"2029-03-29", "2033-03-29", "2097-03-29", "2101-03-29", "2125-03-29"} {
		at, err := DistroLimitRules.AllocationForDay(dayOf(t, b))
		require.NoError(t, err)
		before, err := DistroLimitRules.AllocationForDay(dayOf(t, b) - 1)
		require.NoError(t, err)
		require.True(t, at.LT(before), "%s starts a cycle", b)
	}
	// 2097-03-29 to 2101-03-28 is one cycle of 1,460 days.
	first, err := DistroLimitRules.AllocationForDay(dayOf(t, "2097-03-29"))
	require.NoError(t, err)
	last, err := DistroLimitRules.AllocationForDay(dayOf(t, "2101-03-28"))
	require.NoError(t, err)
	require.Equal(t, first, last)
	require.Equal(t, dayOf(t, "2101-03-29")-dayOf(t, "2097-03-29"), uint32(1460))
	c19, err := DistroLimitRules.AllocationForDay(dayOf(t, "2100-03-01"))
	require.NoError(t, err)
	// Cycle 19 is at precision 8 + 6 = 14 decimal places (one more from
	// cycles 4, 7, 10, 13, 16 and 19).
	require.Equal(t, uint32(14), emission.PrecisionForDay(dayOf(t, "2100-03-01")))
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
		firstDate:    "2027-01-15", // TSC design decision D-9
		oldStartDate: "2025-03-29",
		owner:        "tsc1xkymmauvpa7y7zjlxj2j448xx7whmjrxpfzjpl",
	},
	// The public testnet is not in the table (the TSC design's task T-21):
	// it is relaunched from genesis and takes its values from its build.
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

	// Mainnet's first date is 2027-01-15, for both types (D-9). The upgrade
	// is planned for 2027-01-13 (D-24) and may slip to 2027-01-15 (UTC) at
	// the latest; from 2027-01-16 the upgrade refuses until the date is
	// moved (D-9).
	mainnetDay, err := distroFirstDay("tsc_87878-1", func() (time.Time, bool) { return time.Time{}, false }, time.Date(2027, 1, 13, 0, 0, 0, 0, time.UTC))
	require.NoError(t, err)
	require.Equal(t, "2027-01-15", distrotypes.DateFromDay(mainnetDay))
	require.NoError(t, checkDistroFirstDay("tsc_87878-1", mainnetDay, time.Date(2027, 1, 13, 15, 0, 0, 0, time.UTC)), "the planned upgrade day")
	require.NoError(t, checkDistroFirstDay("tsc_87878-1", mainnetDay, time.Date(2027, 1, 15, 23, 59, 59, 999_999_999, time.UTC)), "the last moment of the first date")
	require.ErrorContains(t, checkDistroFirstDay("tsc_87878-1", mainnetDay, time.Date(2027, 1, 16, 0, 0, 0, 0, time.UTC)),
		"the distro first date is 2027-01-15, but the upgrade runs on 2027-01-16, so it must be that day or later")

	// The old start date each chain's upgrade expects: the network's, or
	// the coded origin for a chain not in the table.
	for chainID, want := range map[string]string{"tsc_87878-1": "2025-03-29", "tsc_8878788-4": "2025-03-29", "tsc_8878788-5": "2025-03-29", "tsc_8878788-1": "2025-03-29", "chain-test": "2025-03-29"} {
		d, err := distroOldStartDay(chainID)
		require.NoError(t, err, chainID)
		require.Equal(t, want, distrotypes.DateFromDay(d), chainID)
	}
	// Mainnet's old start date is the origin of TSC's emission schedule.
	mainnetOld, err := distroOldStartDay("tsc_87878-1")
	require.NoError(t, err)
	require.Equal(t, DistroOriginDay, mainnetOld, "mainnet's oldStartDate and DistroOriginDay must be the same day")

	// An unset entry makes the upgrade refuse on that chain (none is unset
	// today; a network added to the table before its date is chosen).
	for _, n := range distroNetworks {
		require.NotEmpty(t, n.firstDate, n.name)
	}
	addDistroNetwork(t, distroNetwork{name: "unset", chainID: "tsc_7777-1", oldStartDate: "2025-03-29", owner: distroNetworksPin["tsc_87878-1"].owner})
	require.ErrorContains(t, checkDistroFirstDay("tsc_7777-1", dayOf(t, "2027-01-10"), time.Date(2027, 1, 9, 12, 0, 0, 0, time.UTC)),
		"is not set in this build")

	// Only the full chain ID finds an entry: another revision of the same
	// chain (devnet and the local scripts' tsc_8878788-1, a testnet
	// relaunched from genesis) is another chain. The public testnet's,
	// tsc_8878788-4, is in no entry: it is a chain outside the table.
	for chainID, want := range map[string]string{
		"tsc_87878-1": "mainnet", "tsc_8878788-4": "",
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
	require.Equal(t, "2027-02-03", day("tsc_7777-1", noGenesis))
	// The public testnet takes the local rule like any chain outside the
	// table.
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
	require.Equal(t, dayOf(t, "2027-01-15"), build().distroFirstDay, "mainnet's entry")
	setDistroNetworkFirstDate(t, "mainnet", "")
	require.Equal(t, dayOf(t, "2026-11-30"), build().distroFirstDay, "unset mainnet entry: the genesis day")
	setDistroNetworkFirstDate(t, "mainnet", "2027-01-10")
	a := build()
	require.Equal(t, dayOf(t, "2027-01-10"), a.distroFirstDay)
	for _, dt := range a.DistroKeeper.TypeDefinitions().List() {
		require.Equal(t, dayOf(t, "2027-01-10"), dt.FirstDay, dt.Id)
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
	require.Empty(t, gs.DistributionTypes)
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
// carries type records and distributions on that date.
func distroExport(t *testing.T) json.RawMessage {
	t.Helper()
	useDistroLocalFirstDate(t, v4_3FirstDate)
	env := setupGaslessEnv(t)
	env.runToDayAfter(v4_3FirstDate, time.Second)
	gs, err := env.app.DistroKeeper.ExportGenesis(env.ctx)
	require.NoError(t, err)
	require.NotEmpty(t, gs.DistributionTypes)
	require.NotEmpty(t, gs.Distributions)
	for _, s := range gs.DistributionTypes {
		require.Equal(t, dayOf(t, v4_3FirstDate)-1, s.LastFinalizedDay, s.Id)
	}
	for _, d := range gs.Distributions {
		require.Equal(t, dayOf(t, v4_3FirstDate), d.Day, d.DistributionType)
	}
	return env.app.AppCodec().MustMarshalJSON(gs)
}

// `tscd genesis validate-genesis` checks a genesis with the throwaway app
// the CLI builds (cmd/tscd/root.go), which has no genesis file and no chain
// ID, so its types start on today's fallback date. It validates the distro
// genesis on its own and leaves the check against the types to InitChain:
// an export whose distributions are on another date passes.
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
	// of a chain that released Nano rewards carries: accepted with no scope;
	// refused with one, as the module's own actions are, and so is an
	// action no one defines.
	validateGrants := func(grants ...accesstypes.Grant) error {
		var gs distrotypes.GenesisState
		throwaway.AppCodec().MustUnmarshalJSON(export, &gs)
		gs.Grants = grants
		return throwaway.BasicModuleManager[distrotypes.ModuleName].(distroModuleBasic).ValidateGenesis(
			throwaway.AppCodec(), throwaway.TxConfig(), throwaway.AppCodec().MustMarshalJSON(&gs))
	}
	grantee := sdk.AccAddress(make([]byte, 20)).String()
	require.NoError(t, validateGrants(accesstypes.Grant{Grantee: grantee, Action: tscdistrotypes.ActionRelease}))
	require.NoError(t, validateGrants(
		accesstypes.Grant{Grantee: grantee, Action: tscdistrotypes.ActionRelease},
		accesstypes.Grant{Grantee: grantee, Action: distrotypes.ActionTrustedAdd}))
	require.ErrorContains(t, validateGrants(accesstypes.Grant{Grantee: grantee, Action: tscdistrotypes.ActionRelease, Scope: DistroTypeNetwork}), "take no scope")
	require.ErrorContains(t, validateGrants(accesstypes.Grant{Grantee: grantee, Action: distrotypes.ActionTrustedAdd, Scope: DistroTypeNetwork}), "take no scope")
	require.ErrorContains(t, validateGrants(accesstypes.Grant{Grantee: grantee, Action: "tsc.rewards.unknown"}), "vocabulary")
	require.Error(t, validateGrants(
		accesstypes.Grant{Grantee: grantee, Action: tscdistrotypes.ActionRelease},
		accesstypes.Grant{Grantee: grantee, Action: tscdistrotypes.ActionRelease}), "a duplicate")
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
		`distribution type record for "network" has last_finalized_day 2026-12-01, before the day before its first date 2026-12-20`)
}

// The node reads the distro module's [distro.queries] options from app.toml
// when it starts, and refuses to start on a value the module refuses (a
// max-page-size below its minimum, or one that is not a number), and on the
// retired distro.queries.audit set to true, naming the option that replaced
// it; set to false, as an app.toml written before the rename has it, it is
// ignored.
func TestDistroQueryOptionsAtStartUp(t *testing.T) {
	newApp := func(opts simtestutil.AppOptionsMap) *ChainApp {
		opts[flags.FlagHome] = t.TempDir()
		opts[flags.FlagChainID] = "chain-test"
		return NewChainApp(log.NewNopLogger(), dbm.NewMemDB(), nil, false, opts)
	}
	require.NotNil(t, newApp(simtestutil.AppOptionsMap{}))
	require.NotNil(t, newApp(simtestutil.AppOptionsMap{distrotypes.QueryOptionMaxPageSize: distrotypes.MinMaxPageSize,
		distrotypes.QueryOptionModuleAudit: true, distrotypes.QueryOptionDistributionAudit: true}))
	require.NotNil(t, newApp(simtestutil.AppOptionsMap{"distro.queries.audit": false}))
	for _, bad := range []any{distrotypes.MinMaxPageSize - 1, "many"} {
		func() {
			defer func() {
				r := recover()
				require.NotNil(t, r, "max-page-size %v: the node started", bad)
				require.Contains(t, fmt.Sprint(r), "distro: the node cannot start")
				require.Contains(t, fmt.Sprint(r), distrotypes.QueryOptionMaxPageSize)
			}()
			newApp(simtestutil.AppOptionsMap{distrotypes.QueryOptionMaxPageSize: bad})
		}()
	}
	func() {
		defer func() {
			r := recover()
			require.NotNil(t, r, "module-audit \"maybe\": the node started")
			require.Contains(t, fmt.Sprint(r), distrotypes.QueryOptionModuleAudit)
		}()
		newApp(simtestutil.AppOptionsMap{distrotypes.QueryOptionModuleAudit: "maybe"})
	}()
	func() {
		defer func() {
			r := recover()
			require.NotNil(t, r, "the retired distro.queries.audit = true: the node started")
			require.Contains(t, fmt.Sprint(r), "distro: the node cannot start")
			require.Contains(t, fmt.Sprint(r), "distro.queries.audit = true")
			require.Contains(t, fmt.Sprint(r), "set "+distrotypes.QueryOptionModuleAudit+" = true")
		}()
		newApp(simtestutil.AppOptionsMap{"distro.queries.audit": true})
	}()
}
