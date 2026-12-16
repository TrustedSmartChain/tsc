//go:build sizetest

package app

import (
	"crypto/sha256"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"

	abci "github.com/cometbft/cometbft/abci/types"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	dbm "github.com/cosmos/cosmos-db"

	"cosmossdk.io/collections"
	"cosmossdk.io/core/header"
	"cosmossdk.io/log"
	sdkmath "cosmossdk.io/math"
	upgradetypes "cosmossdk.io/x/upgrade/types"

	"github.com/cosmos/cosmos-sdk/client/flags"
	"github.com/cosmos/cosmos-sdk/crypto/keys/ed25519"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/query"
	stakingkeeper "github.com/cosmos/cosmos-sdk/x/staking/keeper"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	"github.com/TrustedSmartChain/tsc/v4/app/hooks"

	distrokeeper "github.com/nodelabs-sdk/nodelabs/x/distro/keeper"
	"github.com/nodelabs-sdk/nodelabs/x/distro/testutil/votetest"
	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"
	licensetest "github.com/nodelabs-sdk/nodelabs/x/license/testutil/keeper"
	licensetypes "github.com/nodelabs-sdk/nodelabs/x/license/types"
	networktypes "github.com/nodelabs-sdk/nodelabs/x/network/types"
)

// TestSizeRunInvariants opens the state of a stopped node of
// scripts/test_upgrade_v4_3_size.sh (SIZE_RUN_HOME, its home; SIZE_RUN_FIRST_DATE,
// the first date its binary was built with) and runs, on the last committed
// height: the license, network and distro modules' CheckInvariants, and the
// bank total supply and the staking bonded pool. It writes
// nothing. Built only with the sizetest tag, so not part of the test suite.
func TestSizeRunInvariants(t *testing.T) {
	home := os.Getenv("SIZE_RUN_HOME")
	if home == "" {
		t.Skip("SIZE_RUN_HOME is not set")
	}
	useDistroLocalFirstDate(t, os.Getenv("SIZE_RUN_FIRST_DATE"))

	db, err := dbm.NewDB("application", dbm.GoLevelDBBackend, filepath.Join(home, "data"))
	require.NoError(t, err)
	defer db.Close()
	opts := viper.New()
	opts.Set(flags.FlagHome, home)
	chainApp := NewChainApp(log.NewNopLogger(), db, nil, true, opts)
	chainID, err := ChainIDFromOpts(opts)
	require.NoError(t, err)

	height := chainApp.LastBlockHeight()
	ctx := chainApp.NewUncachedContext(false, cmtproto.Header{Height: height, ChainID: chainID, Time: time.Now().UTC()})
	t.Logf("size_run state at height %d, chain %s", height, chainID)

	run := func(name string, f func(sdk.Context) error) {
		start := time.Now()
		require.NoError(t, f(ctx), name)
		t.Logf("size_run invariant %-28s ok in %v", name, time.Since(start).Round(time.Millisecond))
	}
	run("license CheckInvariants", func(c sdk.Context) error { return chainApp.LicenseKeeper.CheckInvariants(c) })
	run("network CheckInvariants", func(c sdk.Context) error { return chainApp.NetworkKeeper.CheckInvariants(c) })
	run("distro CheckInvariants", func(c sdk.Context) error { return chainApp.DistroKeeper.CheckInvariants(c) })
	// The SDK at v0.53 no longer ships the bank and staking invariants (x/crisis
	// is deprecated), so the two that matter here are written out.
	run("bank total supply", func(c sdk.Context) error {
		sum := sdk.NewCoins()
		chainApp.BankKeeper.IterateAllBalances(c, func(_ sdk.AccAddress, coin sdk.Coin) bool {
			sum = sum.Add(coin)
			return false
		})
		supply, _, err := chainApp.BankKeeper.GetPaginatedTotalSupply(c, &query.PageRequest{Limit: 1_000_000})
		if err != nil {
			return err
		}
		if !sum.Equal(supply) {
			return fmt.Errorf("the balances add up to %s, the total supply is %s", sum, supply)
		}
		return nil
	})
	run("staking bonded pool", func(c sdk.Context) error {
		bonded := sdkmath.ZeroInt()
		vals, err := chainApp.StakingKeeper.GetAllValidators(c)
		if err != nil {
			return err
		}
		for _, v := range vals {
			if v.IsBonded() {
				bonded = bonded.Add(v.Tokens)
			}
		}
		bondDenom, err := chainApp.StakingKeeper.BondDenom(c)
		if err != nil {
			return err
		}
		pool := chainApp.BankKeeper.GetBalance(c, chainApp.AccountKeeper.GetModuleAddress(stakingtypes.BondedPoolName), bondDenom).Amount
		if !pool.Equal(bonded) {
			return fmt.Errorf("the bonded pool holds %s, the bonded validators' tokens add up to %s", pool, bonded)
		}
		t.Logf("size_run %d validators, %d bonded, bonded tokens %s", len(vals), countBonded(vals), bonded)
		return nil
	})

	run("staking delegation shares", func(c sdk.Context) error {
		vals, err := chainApp.StakingKeeper.GetAllValidators(c)
		if err != nil {
			return err
		}
		n := 0
		for _, v := range vals {
			va, err := sdk.ValAddressFromBech32(v.GetOperator())
			if err != nil {
				return err
			}
			dels, err := chainApp.StakingKeeper.GetValidatorDelegations(c, va)
			if err != nil {
				return err
			}
			sum := sdkmath.LegacyZeroDec()
			for _, d := range dels {
				sum = sum.Add(d.Shares)
			}
			if !sum.Equal(v.DelegatorShares) {
				return fmt.Errorf("validator %s: delegations hold %s shares, the validator records %s", v.GetOperator(), sum, v.DelegatorShares)
			}
			n += len(dels)
		}
		t.Logf("size_run %d delegations", n)
		return nil
	})
	if os.Getenv("SIZE_RUN_STAKE") == "true" {
		// x/lockup has no invariants of its own; these are its stores'
		// agreements: the expiration queue (by date) against each account's
		// locks (by address), and each account's locks covered by its
		// delegations.
		run("lockup stores and cover", func(c sdk.Context) error {
			lk := chainApp.LockupKeeper
			byAddr := map[string]sdkmath.Int{}
			queue := sdkmath.ZeroInt()
			if err := lk.IterateActiveLocks(c, c.BlockTime(), func(addr sdk.AccAddress, _ time.Time, amount sdkmath.Int) error {
				cur, ok := byAddr[addr.String()]
				if !ok {
					cur = sdkmath.ZeroInt()
				}
				byAddr[addr.String()] = cur.Add(amount)
				queue = queue.Add(amount)
				return nil
			}); err != nil {
				return err
			}
			// No stored total to compare: x/lockup's GetTotalLocked reads a
			// key (total_locked) nothing writes, and the total_locked_amount
			// query sums the expiration queue, as here.
			total := queue
			for a, q := range byAddr {
				addr := sdk.MustAccAddressFromBech32(a)
				locked, err := lk.GetLockedAmountByAddress(c, addr)
				if err != nil {
					return err
				}
				if !locked.Equal(q) {
					return fmt.Errorf("%s: its locks hold %s, the expiration queue %s", a, locked, q)
				}
				delegated, err := lk.GetTotalDelegatedAmount(c, addr)
				if err != nil {
					return err
				}
				if locked.GT(*delegated) {
					return fmt.Errorf("%s: %s locked, only %s delegated", a, locked, delegated)
				}
			}
			if len(byAddr) == 0 {
				return fmt.Errorf("SIZE_RUN_STAKE=true but no lock is active")
			}
			t.Logf("size_run %d lock accounts, total locked %s", len(byAddr), total)
			return nil
		})
	}

	run("nanorewards genesis", func(c sdk.Context) error {
		gs, err := chainApp.NanoRewardsKeeper.ExportGenesis(c)
		if err != nil {
			return err
		}
		if err := gs.Validate(); err != nil {
			return err
		}
		t.Logf("size_run %d nano reward releases", len(gs.Releases))
		return nil
	})
}

func countBonded(vals []stakingtypes.Validator) int {
	n := 0
	for _, v := range vals {
		if v.IsBonded() {
			n++
		}
	}
	return n
}

// sizeRealShape is mainnet's spread of active tsc.node.trust licenses per
// holder on 2026-12-09, as scripts/gen_size_genesis_v4_3.py holds it.
const sizeRealShape = "1x427 2x125 3x57 4x146 5x98 6x139 7x109 8x71 9x39 10x81 11x26 12x55 13x22 " +
	"14x26 15x43 16x13 17x12 18x9 19x17 20x34 21x11 22x8 23x4 24x4 25x24 26x10 " +
	"27x3 28x10 29x7 30x5 31x7 32x5 33x7 34x2 35x6 36x6 37x3 38x3 39 40x9 42x4 " +
	"44x2 45x3 48 49 50x8 51x2 53x3 55x4 56x3 58x2 59 60x7 61x2 65x2 66x3 67x2 " +
	"68 70 72 73 75x3 79 82 84 89 90 91 93 100x11 105x6 106x2 108 109 110x2 113 " +
	"116 121 127 133x2 143 150x2 151 153 155 166 167 168 200x6 209 218 225 226 " +
	"229 246 250x2 275 276 284 306 317 345 390 400x2 500x2 525 550x5 600x2 625 " +
	"666 735 800x2 811 815 895 900 954 999 1000x3 3824x2"

// sizeCounts is the licenses per holder of a shape at a scale, as the
// generator makes them.
func sizeCounts(t *testing.T, shape string, scale float64) []int {
	scaled := func(n int) int {
		v := int(float64(n)*scale + 0.5)
		if v < 1 {
			v = 1
		}
		return v
	}
	switch shape {
	case "real":
		var counts []int
		for _, tok := range strings.Fields(sizeRealShape) {
			c, k, _ := strings.Cut(tok, "x")
			n, _ := strconv.Atoi(c)
			times := 1
			if k != "" {
				times, _ = strconv.Atoi(k)
			}
			for i := 0; i < times; i++ {
				counts = append(counts, n)
			}
		}
		want := scaled(len(counts))
		out := make([]int, 0, want)
		for i := 0; i < want; i++ {
			out = append(out, counts[(i*len(counts)/want)%len(counts)])
		}
		return out
	case "one":
		n := scaled(52_487)
		if v := os.Getenv("SIZE_TRUST_TOTAL"); v != "" {
			n, _ = strconv.Atoi(v)
		}
		out := make([]int, n)
		for i := range out {
			out[i] = 1
		}
		return out
	case "few":
		var out []int
		for _, c := range []int{10000, 8000, 6000, 5000, 5000, 4000, 4000, 3000, 3000, 2000, 1487, 1000} {
			out = append(out, scaled(c))
		}
		return out
	}
	t.Fatalf("unknown shape %q", shape)
	return nil
}

// sizeDelegationShape is mainnet's spread of delegations per delegator on
// 2026-12-09 (1,272 delegators, 6,967 delegations: 5.5 on average, at most
// 15), as scripts/gen_size_genesis_v4_3.py holds it.
const sizeDelegationShape = "1x286 2x171 3x117 4x99 5x94 6x69 7x56 8x52 9x48 10x40 11x40 12x45 13x91 14x55 15x9"

// sizeDelegationCounts is want delegation counts evenly spaced over
// mainnet's spread, largest first, as the generator samples them.
func sizeDelegationCounts(want int) []int {
	var all []int
	for _, tok := range strings.Fields(sizeDelegationShape) {
		c, k, _ := strings.Cut(tok, "x")
		n, _ := strconv.Atoi(c)
		times, _ := strconv.Atoi(k)
		for i := 0; i < times; i++ {
			all = append(all, n)
		}
	}
	// Sorted largest first, as the shape is written smallest first.
	for i, j := 0, len(all)-1; i < j; i, j = i+1, j-1 {
		all[i], all[j] = all[j], all[i]
	}
	out := make([]int, want)
	for i := range out {
		out[i] = all[(i*len(all)/want)%len(all)]
	}
	return out
}

// ensureSizeValidators creates bonded validators until there are n (each
// with 1,000 of the bond denom self-bonded, above the chain's 500 minimum
// self-delegation) and runs a block to bond them.
func ensureSizeValidators(t *testing.T, env *gaslessEnv, n int) {
	t.Helper()
	chainApp := env.app
	vals, err := chainApp.StakingKeeper.GetBondedValidatorsByPower(env.ctx)
	require.NoError(t, err)
	if len(vals) >= n {
		return
	}
	bondDenom, err := chainApp.StakingKeeper.BondDenom(env.ctx)
	require.NoError(t, err)
	sms := stakingkeeper.NewMsgServerImpl(chainApp.StakingKeeper)
	self := sdkmath.NewIntWithDecimal(1000, 18)
	for i := len(vals); i < n; i++ {
		op := sizeAddr(fmt.Sprintf("validator/%d", i))
		coins := sdk.NewCoins(sdk.NewCoin(bondDenom, self))
		require.NoError(t, chainApp.BankKeeper.MintCoins(env.ctx, distrotypes.ModuleName, coins))
		require.NoError(t, chainApp.BankKeeper.SendCoinsFromModuleToAccount(env.ctx, distrotypes.ModuleName, op, coins))
		seed := sha256.Sum256([]byte(fmt.Sprintf("size-test/validator-key/%d", i)))
		msg, err := stakingtypes.NewMsgCreateValidator(sdk.ValAddress(op).String(), ed25519.GenPrivKeyFromSecret(seed[:]).PubKey(),
			sdk.NewCoin(bondDenom, self), stakingtypes.NewDescription(fmt.Sprintf("size %d", i), "", "", "", ""),
			stakingtypes.NewCommissionRates(sdkmath.LegacyNewDecWithPrec(1, 1), sdkmath.LegacyNewDecWithPrec(2, 1), sdkmath.LegacyNewDecWithPrec(1, 2)),
			hooks.MinSelfDelegation)
		require.NoError(t, err)
		_, err = sms.CreateValidator(env.ctx, msg)
		require.NoError(t, err, "validator %d", i)
	}
	env.nextBlock(time.Second)
	vals, err = chainApp.StakingKeeper.GetBondedValidatorsByPower(env.ctx)
	require.NoError(t, err)
	require.Len(t, vals, n, "bonded validators")
}

// seedSizeDelegators makes the delegators the stakeholder group reads:
//   - SIZE_VALIDATORS (default 1, the env's own validator): bonded
//     validators to delegate to; ensureSizeValidators adds the rest;
//   - SIZE_DELEGATORS: "mainnet" (default) is mainnet's 1,272 x scale, 98%
//     of them license holders (the first ones); "all" makes every license
//     holder a delegator;
//   - SIZE_DELEGATIONS: "mainnet" (default) gives the delegators mainnet's
//     spread of delegation counts (1 to 15, 5.5 on average); "max" gives
//     each the most there are validators for. Either is capped at
//     SIZE_VALIDATORS, so with the default one validator each delegator
//     has one delegation, as before.
//
// Each delegation is 1 of the bond denom, to validators in turn. The state
// is committed every 1,000 delegations.
func seedSizeDelegators(t *testing.T, env *gaslessEnv, holders []string, scale float64) {
	t.Helper()
	chainApp := env.app
	nVals := 1
	if v := os.Getenv("SIZE_VALIDATORS"); v != "" {
		var err error
		nVals, err = strconv.Atoi(v)
		require.NoError(t, err)
	}
	ensureSizeValidators(t, env, nVals)
	n := int(1272*scale + 0.5)
	inHolders := int(float64(n)*0.98 + 0.5)
	switch os.Getenv("SIZE_DELEGATORS") {
	case "", "mainnet":
	case "all":
		n, inHolders = len(holders), len(holders)
	default:
		t.Fatalf("SIZE_DELEGATORS %q", os.Getenv("SIZE_DELEGATORS"))
	}
	var counts []int
	switch os.Getenv("SIZE_DELEGATIONS") {
	case "", "mainnet":
		counts = sizeDelegationCounts(n)
	case "max":
		counts = make([]int, n)
		for i := range counts {
			counts[i] = nVals
		}
	default:
		t.Fatalf("SIZE_DELEGATIONS %q", os.Getenv("SIZE_DELEGATIONS"))
	}
	vals, err := chainApp.StakingKeeper.GetBondedValidatorsByPower(env.ctx)
	require.NoError(t, err)
	amt := sdkmath.NewIntWithDecimal(1, 18)
	// The test env's bond denom, which is not aTSC.
	bondDenom, err := chainApp.StakingKeeper.BondDenom(env.ctx)
	require.NoError(t, err)
	start := time.Now()
	delegations, maxCount := 0, 0
	for i := 0; i < n; i++ {
		var del sdk.AccAddress
		if i < inHolders && i < len(holders) {
			del = sdk.MustAccAddressFromBech32(holders[i])
		} else {
			del = sizeAddr(fmt.Sprintf("delegator/%d", i))
		}
		c := min(counts[i], len(vals))
		maxCount = max(maxCount, c)
		coins := sdk.NewCoins(sdk.NewCoin(bondDenom, amt.MulRaw(int64(c))))
		require.NoError(t, chainApp.BankKeeper.MintCoins(env.ctx, distrotypes.ModuleName, coins))
		require.NoError(t, chainApp.BankKeeper.SendCoinsFromModuleToAccount(env.ctx, distrotypes.ModuleName, del, coins))
		for j := 0; j < c; j++ {
			v, err := chainApp.StakingKeeper.GetValidator(env.ctx, mustValAddr(t, vals[(i+j)%len(vals)].GetOperator()))
			require.NoError(t, err)
			_, err = chainApp.StakingKeeper.Delegate(env.ctx, del, amt, stakingtypes.Unbonded, v, true)
			require.NoError(t, err)
			delegations++
			if delegations%1000 == 0 {
				env.nextBlock(time.Second)
			}
			if delegations%100_000 == 0 {
				t.Logf("size: %d delegations seeded (%d delegators) in %v, heap %d MiB",
					delegations, i+1, time.Since(start).Round(time.Second), heapMiB())
			}
		}
	}
	env.nextBlock(time.Second)
	t.Logf("size: %d delegators (%d of them license holders), %d delegations (%.2f a delegator, at most %d) over %d validator(s), seeded in %v, heap %d MiB",
		n, min(inHolders, len(holders)), delegations, float64(delegations)/float64(n), maxCount, len(vals), time.Since(start).Round(time.Second), heapMiB())
}

func mustValAddr(t *testing.T, s string) sdk.ValAddress {
	t.Helper()
	v, err := sdk.ValAddressFromBech32(s)
	require.NoError(t, err)
	return v
}

func sizeAddr(label string) sdk.AccAddress {
	h := sha256.Sum256([]byte("size-test/" + label))
	return sdk.AccAddress(h[:20])
}

func heapMiB() uint64 {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc >> 20
}

// TestSizeUpgradeAndFirstDays measures, in process on this app, for each
// SIZE_CASES entry (shape:scale, comma-separated; default
// "one:0.5,one:1,one:2,real:1,few:1"):
//
//   - the v4.3 handler's steps one by one on a branch of the seeded state
//     (discarded), then the upgrade block itself through FinalizeBlock (the
//     plan scheduled, as on a chain) and its Commit;
//   - the first block after midnight (snapshot, distributions created);
//   - SIZE_VOTERS (default: every holder, capped at the number of holders)
//     license holders voting through agents, plus the validator, and the
//     block that tallies the first date (both types) and its Commit.
//
// The first date is the upgrade day. Built only with the sizetest tag.
func TestSizeUpgradeAndFirstDays(t *testing.T) {
	cases := os.Getenv("SIZE_CASES")
	if cases == "" {
		cases = "one:0.5,one:1,one:2,real:1,few:1"
	}
	for _, c := range strings.Split(cases, ",") {
		shape, sc, _ := strings.Cut(c, ":")
		scale, err := strconv.ParseFloat(sc, 64)
		require.NoError(t, err)
		t.Run(c, func(t *testing.T) { sizeCase(t, shape, scale) })
		runtime.GC()
	}
}

// useSizeGroups applies the voter group what-if SIZE_GROUPS asks for to
// the config the app builds its distro keeper with (distroConfig), for
// this test only: the voter groups are coded config, not params, so the
// what-if must be in place before the app is built. "", "launch": TSC's
// groups; "license": the license group on too; "stakeholder": the
// stakeholder group on too; "all": both. TSC has no threshold for these
// two groups (both are disabled at launch), so the what-if gives each it
// enables 0.51, a measuring value only. distroConfig is restored when the
// test ends.
func useSizeGroups(t *testing.T) {
	t.Helper()
	groups := os.Getenv("SIZE_GROUPS")
	switch groups {
	case "", "launch", "license", "stakeholder", "all":
	default:
		t.Fatalf("SIZE_GROUPS %q", groups)
	}
	prev := distroConfig
	t.Cleanup(func() { distroConfig = prev })
	distroConfig = func(chainID string) (distrotypes.Config, error) {
		c, err := prev(chainID)
		if err != nil {
			return c, err
		}
		g := &c.Voting.Groups
		whatIf := sdkmath.LegacyMustNewDecFromStr("0.51")
		if groups == "license" || groups == "all" {
			g.License.Enabled, g.License.Threshold = true, whatIf
		}
		if groups == "stakeholder" || groups == "all" {
			g.Stakeholder.Enabled, g.Stakeholder.Threshold = true, whatIf
		}
		return c, c.Validate()
	}
}

func sizeCase(t *testing.T, shape string, scale float64) {
	useSizeGroups(t)
	upgradeDate := gaslessTestBlockTime.Format("2006-01-02")
	env, ctx, _ := setupV4_3At(t, upgradeDate, time.Time{})
	chainApp := env.app
	lk := chainApp.LicenseKeeper

	// The licenses, as the generator makes them (trust; nano for 8 holders,
	// on dates before, on and after the upgrade day; the upgrade leaves
	// them as they are).
	start := time.Now()
	counts := sizeCounts(t, shape, scale)
	holders := make([]string, len(counts))
	// held counts each holder's active licenses by type, for the license
	// group's eligible total (checked when SIZE_GROUPS enables the group).
	held := map[string]map[string]uint64{}
	addHeld := func(holder, licenseType string, n uint64) {
		if held[holder] == nil {
			held[holder] = map[string]uint64{}
		}
		held[holder][licenseType] += n
	}
	trust := 0
	for i, n := range counts {
		holders[i] = sizeAddr(fmt.Sprintf("%s/%d", shape, i)).String()
		licensetest.SeedActiveLicenses(t, lk, ctx, holders[i], DistroTrustLicenseType, uint64(n))
		addHeld(holders[i], DistroTrustLicenseType, uint64(n))
		trust += n
	}
	nanoHolders := holders[len(holders)-6:]
	if len(holders) < 8 {
		nanoHolders = holders[:6]
	}
	nanoHolders = append(append([]string{}, nanoHolders...), sizeAddr("nano/6").String(), sizeAddr("nano/7").String())
	upDay := int(dayOf(t, upgradeDate))
	for i, plan := range []struct {
		dates []string
		n     []int
	}{
		{[]string{distrotypes.DateFromDay(uint32(upDay - 2)), distrotypes.DateFromDay(uint32(upDay - 8))}, []int{18, 1}},
		{[]string{distrotypes.DateFromDay(uint32(upDay - 2))}, []int{19}},
		{[]string{distrotypes.DateFromDay(uint32(upDay - 146))}, []int{2}},
		{[]string{distrotypes.DateFromDay(uint32(upDay - 145))}, []int{2}},
		{[]string{distrotypes.DateFromDay(uint32(upDay - 71))}, []int{2}},
		{[]string{distrotypes.DateFromDay(uint32(upDay + 5))}, []int{1}},
		{[]string{"1970-01-01"}, []int{1}},
		{[]string{"0001-01-01"}, []int{1}},
	} {
		for j, d := range plan.dates {
			for k := 0; k < plan.n[j]; k++ {
				id, err := lk.NextLicenseID.Get(ctx)
				require.NoError(t, err)
				require.NoError(t, lk.NextLicenseID.Set(ctx, id+1))
				require.NoError(t, lk.Licenses.Set(ctx, id, licensetypes.License{Id: id, Type: DistroNanoLicenseType,
					Holder: nanoHolders[i], StartDate: d, Status: licensetypes.StatusActive}))
				require.NoError(t, lk.LicensesByType.Set(ctx, collections.Join(DistroNanoLicenseType, id)))
				require.NoError(t, lk.AddActiveLicense(ctx, nanoHolders[i], DistroNanoLicenseType, id))
				lt, err := lk.LicenseTypes.Get(ctx, DistroNanoLicenseType)
				require.NoError(t, err)
				lt.IssuedCount, lt.ActiveCount = lt.IssuedCount.AddRaw(1), lt.ActiveCount.AddRaw(1)
				require.NoError(t, lk.LicenseTypes.Set(ctx, DistroNanoLicenseType, lt))
				addHeld(nanoHolders[i], DistroNanoLicenseType, 1)
			}
		}
	}
	// SIZE_NANO_TOTAL: active nano up to that total (the 47 above count),
	// one per trust holder in turn, on dates before the upgrade day, as the
	// generator makes them.
	if v := os.Getenv("SIZE_NANO_TOTAL"); v != "" {
		total, err := strconv.Atoi(v)
		require.NoError(t, err)
		extra := total - 47
		id0, err := lk.NextLicenseID.Get(ctx)
		require.NoError(t, err)
		for i := 0; i < extra; i++ {
			id := id0 + uint64(i)
			h := holders[i%len(holders)]
			d := distrotypes.DateFromDay(uint32(upDay - 1 - (i*7919)%300))
			require.NoError(t, lk.Licenses.Set(ctx, id, licensetypes.License{Id: id, Type: DistroNanoLicenseType,
				Holder: h, StartDate: d, Status: licensetypes.StatusActive}))
			require.NoError(t, lk.LicensesByType.Set(ctx, collections.Join(DistroNanoLicenseType, id)))
			require.NoError(t, lk.AddActiveLicense(ctx, h, DistroNanoLicenseType, id))
			addHeld(h, DistroNanoLicenseType, 1)
		}
		require.NoError(t, lk.NextLicenseID.Set(ctx, id0+uint64(extra)))
		lt, err := lk.LicenseTypes.Get(ctx, DistroNanoLicenseType)
		require.NoError(t, err)
		lt.IssuedCount, lt.ActiveCount = lt.IssuedCount.AddRaw(int64(extra)), lt.ActiveCount.AddRaw(int64(extra))
		if lt.MaxSupply.LT(lt.ActiveCount) {
			lt.MaxSupply = lt.ActiveCount
		}
		require.NoError(t, lk.LicenseTypes.Set(ctx, DistroNanoLicenseType, lt))
		t.Logf("size: %d more nano over the trust holders", extra)
	}
	// setupV4_3 seeds the operator (1 trust, 2 nano) and a holder of 250.
	addHeld(env.operator.String(), DistroTrustLicenseType, 1)
	addHeld(env.operator.String(), DistroNanoLicenseType, 2)
	addHeld(distroBigHolder.String(), DistroTrustLicenseType, 250)
	// The license group's eligible total, worked out with the module's own
	// weights and cap from TSC's config, holder by holder.
	lw := distrotypes.NewLicenseWeights(DistroConfig().Voting.Groups.License)
	capped := new(big.Int)
	above := 0
	for _, byType := range held {
		acc, raw := new(big.Int), new(big.Int)
		for typ, n := range byType {
			lw.AddCount(acc, typ, n)
		}
		raw.Set(acc)
		if lw.Capped(acc).Cmp(raw) != 0 {
			above++
		}
		capped.Add(capped, acc)
	}
	wantLicenseTotal := distrotypes.DecFromRaw(capped)

	// Commit the seeded state on its own, then schedule the plan for the
	// next height, so the upgrade block holds the upgrade only.
	plan := upgradetypes.Plan{Name: UpgradeNameV4_3, Height: ctx.BlockHeight() + 1}
	require.NoError(t, chainApp.UpgradeKeeper.ScheduleUpgrade(ctx, plan))
	chainApp.CommitMultiStore().Commit()
	t.Logf("size %s x%g: %d trust licenses over %d holders (%d above the cap), 47 nano; seeded in %v, heap %d MiB",
		shape, scale, trust, len(held), above, time.Since(start).Round(time.Millisecond), heapMiB())

	// The handler's steps, one by one, on a branch that is thrown away.
	blockTime := gaslessTestBlockTime.Add(5 * time.Second)
	// bctx is a branch never written back: the steps' own cache is written
	// into it, as the handler's is into the block's state.
	bctx, _ := chainApp.NewUncachedContext(false, cmtproto.Header{Height: plan.Height, ChainID: gaslessTestChainID, Time: blockTime}).
		WithHeaderInfo(header.Info{Height: plan.Height, Time: blockTime}).CacheContext()
	cctx, write := bctx.CacheContext()
	steps := []string{}
	lap := time.Now()
	step := func(name string, err error) {
		require.NoError(t, err, name)
		steps = append(steps, fmt.Sprintf("%s %v", name, time.Since(lap).Round(100*time.Microsecond)))
		lap = time.Now()
	}
	old, err := chainApp.readRemovedDistroParams(cctx)
	step("read-old-params", err)
	owner, err := chainApp.distroOwner(cctx)
	step("owner", err)
	step("module-account", chainApp.ensureDistroModuleAccount(cctx))
	step("remainder-mint", chainApp.mintRemovedDistroRemainder(cctx, old, chainApp.distroFirstDay))
	gs, err := chainApp.distroUpgradeGenesis(cctx, chainApp.BankKeeper.GetSupply(cctx, DistroRewardDenom).Amount, owner, distroUpgradeLocal{})
	step("genesis", err)
	step("ReplaceEarlierModule", chainApp.DistroKeeper.ReplaceEarlierModule(cctx, gs))
	step("params-check", chainApp.checkDistroParamsStored(cctx, owner, nil))
	vm, err := chainApp.UpgradeKeeper.GetModuleVersionMap(cctx)
	require.NoError(t, err)
	// As the handler does: the new module's state is in place at the
	// version the app reports, so RunMigrations runs nothing for it; it
	// initialises nanorewards, new in v4.3, with its default genesis.
	vm[distrotypes.ModuleName] = chainApp.ModuleManager.GetVersionMap()[distrotypes.ModuleName]
	_, err = chainApp.ModuleManager.RunMigrations(cctx, chainApp.Configurator(), vm)
	step("RunMigrations", err)
	step("nano-releases-check", chainApp.checkNanoRewardReleasesStored(cctx))
	write()
	step("cache-write", nil)
	t.Logf("size %s x%g handler steps: %s", shape, scale, strings.Join(steps, ", "))

	// The upgrade block, as a chain runs it, from the committed state.
	runtime.GC()
	h0 := heapMiB()
	t0 := time.Now()
	_, err = chainApp.FinalizeBlock(&abci.RequestFinalizeBlock{Height: plan.Height, Time: blockTime})
	require.NoError(t, err)
	t1 := time.Now()
	_, err = chainApp.Commit()
	require.NoError(t, err)
	t.Logf("size %s x%g upgrade block: FinalizeBlock %v, Commit %v; heap %d -> %d MiB",
		shape, scale, t1.Sub(t0).Round(time.Millisecond), time.Since(t1).Round(time.Millisecond), h0, heapMiB())
	env.ctx = chainApp.NewUncachedContext(false, cmtproto.Header{Height: plan.Height + 1, ChainID: gaslessTestChainID, Time: blockTime.Add(5 * time.Second)})
	require.NoError(t, lk.CheckInvariants(env.ctx))

	// To the first block after midnight.
	midnight := time.Date(blockTime.Year(), blockTime.Month(), blockTime.Day()+1, 0, 0, 0, 0, time.UTC)
	env.nextBlock(midnight.Add(-5 * time.Second).Sub(env.ctx.BlockTime()))
	env.nextBlock(10 * time.Second)
	t0 = time.Now()
	res, err := chainApp.FinalizeBlock(&abci.RequestFinalizeBlock{Height: env.ctx.BlockHeight(), Time: env.ctx.BlockTime()})
	require.NoError(t, err)
	t1 = time.Now()
	_, err = chainApp.Commit()
	require.NoError(t, err)
	t.Logf("size %s x%g first block after midnight (%s): FinalizeBlock %v, Commit %v, %d events",
		shape, scale, env.ctx.BlockTime().Format(time.RFC3339), t1.Sub(t0).Round(time.Millisecond), time.Since(t1).Round(time.Millisecond), len(res.Events))
	h := env.ctx.BlockHeight()
	env.ctx = chainApp.NewUncachedContext(false, cmtproto.Header{Height: h + 1, ChainID: gaslessTestChainID, Time: env.ctx.BlockTime().Add(5 * time.Second)})
	firstDay := uint32(upDay)
	snap, err := chainApp.DistroKeeper.Snapshots.Get(env.ctx, firstDay)
	require.NoError(t, err)
	for _, typ := range []string{DistroTypeNetwork, DistroTypeStaking} {
		d, err := chainApp.DistroKeeper.Distributions.Get(env.ctx, collections.Join(typ, firstDay))
		require.NoError(t, err, typ)
		require.Equal(t, distrotypes.StatusVoting, d.Status, typ)
	}

	// The voter groups: TSC's config (the launch groups, validator and
	// trusted) unless SIZE_GROUPS asks for a what-if, which useSizeGroups
	// applied to the config before the app was built: "license" enables the license group too,
	// "stakeholder" the stakeholder group too, and "all" both (every group
	// on), the last two with the delegators of seedSizeDelegators.
	// SIZE_VALIDATORS adds bonded validators whatever the groups, so every
	// group setting can be compared at one size.
	if v := os.Getenv("SIZE_VALIDATORS"); v != "" {
		n, err := strconv.Atoi(v)
		require.NoError(t, err)
		ensureSizeValidators(t, env, n)
	}
	groups := os.Getenv("SIZE_GROUPS")
	switch groups {
	case "", "launch":
		groups = "launch"
	case "license":
	case "stakeholder", "all":
		seedSizeDelegators(t, env, holders, scale)
	default:
		t.Fatalf("SIZE_GROUPS %q", groups)
	}
	configGroups := chainApp.DistroKeeper.GetConfig().Voting.Groups

	// Voters: the validator and the trusted members, and every license
	// holder (or SIZE_VOTERS of them; "groups": none), each through one
	// agent, on both types.
	voters := append([]string{}, holders...)
	if v := os.Getenv("SIZE_VOTERS"); v == "groups" {
		voters = nil
	} else if v != "" {
		n, err := strconv.Atoi(v)
		require.NoError(t, err)
		if n < len(voters) {
			voters = voters[:n]
		}
	}
	// The trusted members, added after the upgrade as launch day does: the
	// owner grants trusted.operators.add and the grantee sends
	// MsgAddTrustedMembers.
	// The upgrade seeded none.
	require.Empty(t, storedTrustedMembers(t, chainApp, env.ctx))
	addTrustedMembersByGrant(t, chainApp, env.ctx, v4_3Addr("size launch operator"), v4_3TrustedMembers()...)
	voters = append(voters, v4_3TrustedMembers()...)
	vals, err := chainApp.StakingKeeper.GetBondedValidatorsByPower(env.ctx)
	require.NoError(t, err)
	for _, v := range vals {
		bz, err := sdk.ValAddressFromBech32(v.GetOperator())
		require.NoError(t, err)
		voters = append(voters, sdk.AccAddress(bz).String())
	}
	start = time.Now()
	nk := chainApp.NetworkKeeper
	ms := distrokeeper.NewMsgServerImpl(chainApp.DistroKeeper)
	agents := make([]sdk.AccAddress, len(voters))
	for i, op := range voters {
		agents[i] = sizeAddr("agent/" + op)
		now := env.ctx.BlockTime()
		require.NoError(t, nk.Nodes.Set(env.ctx, agents[i].String(), networktypes.Node{
			Address: agents[i].String(), Operator: op, ActivatedBy: sizeAddr("key/" + op).String(),
			Type: trustNodeType, Status: networktypes.NodeActive, LastActiveTime: now, LastStatusTime: now,
		}))
		require.NoError(t, nk.OperatorNodes.Set(env.ctx, collections.Join(op, agents[i].String())))
		require.NoError(t, nk.Operators.Set(env.ctx, op))
		_, err := ms.AuthorizeVotingAgent(env.ctx, &distrotypes.MsgAuthorizeVotingAgent{Operator: op, Agent: agents[i].String()})
		require.NoError(t, err)
		if (i+1)%1000 == 0 {
			env.nextBlock(time.Second) // commit in blocks, as votes are
		}
	}
	authorized := time.Since(start)
	env.nextBlock(time.Hour)
	start = time.Now()
	voteFor := map[string]*distrotypes.MsgVote{}
	for _, typ := range []string{DistroTypeNetwork, DistroTypeStaking} {
		var totals []distrotypes.RewardTypeAmount
		if typ == DistroTypeNetwork {
			totals = []distrotypes.RewardTypeAmount{votetest.Total(DistroRewardNodeTrust, 700), votetest.Total(DistroRewardNodeNano, 300)}
		} else {
			totals = []distrotypes.RewardTypeAmount{votetest.Total(DistroRewardStakingValidator, 300), votetest.Total(DistroRewardStakingDelegator, 700)}
		}
		voteFor[typ] = votetest.New("", typ, upgradeDate, 1, DistroAlgorithmVersion, snap.Height, "size", totals...)
	}
	// Votes are committed in blocks of 1,000, so the cost of a vote is
	// measured against the number already stored, not against one ever
	// larger uncommitted block.
	cast := 0
	batch := time.Now()
	var perVote []string
	for i := range voters {
		for _, typ := range []string{DistroTypeNetwork, DistroTypeStaking} {
			m := *voteFor[typ]
			m.Agent = agents[i].String()
			m.Summary.RewardDenom = DistroRewardDenom
			votetest.Seal(&m, gaslessTestChainID, 3)
			_, err := ms.Vote(env.ctx, &m)
			require.NoError(t, err, "vote %d on %s", i, typ)
			cast++
			if cast%1000 == 0 {
				env.nextBlock(time.Second)
				if cast == 1000 || cast%10000 == 0 {
					perVote = append(perVote, fmt.Sprintf("%d stored: %v", cast, (time.Since(batch)/1000).Round(time.Microsecond)))
				}
				batch = time.Now()
			}
		}
	}
	if len(perVote) > 0 {
		t.Logf("size %s x%g: a vote's cost (the batch of 1,000 ending at, committed): %s", shape, scale, strings.Join(perVote, "; "))
	}
	t.Logf("size %s x%g, groups %s: %d voters (%d holders, %d trusted, %d validator(s)) authorized agents in %v and cast %d votes in %v (%v a vote, in process, no ante)",
		shape, scale, groups, len(voters), len(voters)-len(vals)-len(v4_3TrustedMembers()), len(v4_3TrustedMembers()), len(vals), authorized.Round(time.Millisecond), cast,
		time.Since(start).Round(time.Millisecond), (time.Since(start) / time.Duration(cast)).Round(time.Microsecond))
	env.nextBlock(time.Minute)

	// To the tally: the voting period from the opening, then one block.
	d, err := chainApp.DistroKeeper.Distributions.Get(env.ctx, collections.Join(DistroTypeNetwork, firstDay))
	require.NoError(t, err)
	if env.ctx.BlockTime().Before(d.NextTallyTime) {
		env.nextBlock(d.NextTallyTime.Sub(env.ctx.BlockTime()) + time.Second)
	}
	runtime.GC()
	h0 = heapMiB()
	t0 = time.Now()
	res, err = chainApp.FinalizeBlock(&abci.RequestFinalizeBlock{Height: env.ctx.BlockHeight(), Time: env.ctx.BlockTime()})
	require.NoError(t, err)
	t1 = time.Now()
	_, err = chainApp.Commit()
	require.NoError(t, err)
	h = env.ctx.BlockHeight()
	env.ctx = chainApp.NewUncachedContext(false, cmtproto.Header{Height: h + 1, ChainID: gaslessTestChainID, Time: env.ctx.BlockTime().Add(5 * time.Second)})
	var outcome []string
	for _, typ := range []string{DistroTypeNetwork, DistroTypeStaking} {
		d, err := chainApp.DistroKeeper.Distributions.Get(env.ctx, collections.Join(typ, firstDay))
		require.NoError(t, err)
		rec, err := chainApp.DistroKeeper.TallyRecords.Get(env.ctx, collections.Join3(typ, firstDay, d.Round))
		if err != nil {
			outcome = append(outcome, fmt.Sprintf("%s %s (no tally record: %v)", typ, d.Status, err))
			continue
		}
		outcome = append(outcome, fmt.Sprintf("%s %s, %d votes counted, %d skipped", typ, d.Status, rec.VotesCounted, rec.VotesSkipped))
		// Each enabled group's threshold and eligible total, and the
		// root's share of it.
		g := rec.Groups
		var root distrotypes.RootTally
		require.NoError(t, chainApp.DistroKeeper.RootTallies.Walk(env.ctx,
			collections.NewSuperPrefixedQuadRange3[string, uint32, uint32, []byte](typ, firstDay, d.Round),
			func(_ collections.Quad[string, uint32, uint32, []byte], r distrotypes.RootTally) (bool, error) {
				root = r
				return true, nil
			}))
		t.Logf("size %s x%g, groups %s, %s: license %v@%s weight %s of %s; validator %v@%s power %s of %s; stakeholder %v@%s stake %s of %s; trusted %v@%s %d of %d",
			shape, scale, groups, typ,
			g.License.Enabled, g.License.Threshold, root.LicenseWeight, rec.EligibleLicenseWeight,
			g.Validator.Enabled, g.Validator.Threshold, root.ValidatorPower, rec.EligibleValidatorPower,
			g.Stakeholder.Enabled, g.Stakeholder.Threshold, root.Stake, rec.EligibleStake,
			g.Trusted.Enabled, g.Trusted.Threshold, root.TrustedVotes, rec.TrustedMemberCount)
		if configGroups.License.Enabled {
			require.True(t, wantLicenseTotal.Equal(rec.EligibleLicenseWeight),
				"%s: the license group's eligible total %s, the seeded licenses give %s", typ, rec.EligibleLicenseWeight, wantLicenseTotal)
		}
		if os.Getenv("SIZE_EXPECT_APPROVED") == "true" {
			require.Equal(t, distrotypes.StatusApproved, d.Status, typ)
		}
	}
	t.Logf("size %s x%g, groups %s, tally block: FinalizeBlock %v, Commit %v, %d events, heap %d -> %d MiB; %s",
		shape, scale, groups, t1.Sub(t0).Round(time.Millisecond), time.Since(t1).Round(time.Millisecond), len(res.Events), h0, heapMiB(), strings.Join(outcome, "; "))
	require.NoError(t, chainApp.DistroKeeper.CheckInvariants(env.ctx))
	require.NoError(t, lk.CheckInvariants(env.ctx))
}
