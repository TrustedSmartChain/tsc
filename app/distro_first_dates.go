package app

import (
	"encoding/json"
	"fmt"
	stdmath "math"
	"os"
	"strconv"
	"strings"
	"time"

	"cosmossdk.io/math"

	servertypes "github.com/cosmos/cosmos-sdk/server/types"

	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"
)

// One binary runs every TSC network. The networks upgrade to v4.3 on
// different days, and differ in a few launch values (the first date, the old
// module's start date, the distro owner and the distro supply check), so
// these are looked up by chain ID.
//
// On a network in distroNetworks the distro types start on the day the
// v4.3 upgrade lands or later, never before it. The v4.3 handler mints the
// rest of TSC's schedule through the day before the first date
// (mintRemovedDistroRemainder: the schedule's total through that day less
// the supply, never above what the removed module's own schedule allowed),
// so every date before the first date is paid at the upgrade, and the new
// module pays every date from the first date. A first date before the upgrade day would have the
// new module pay dates the old schedule already paid, and would need
// snapshot heights for those dates. No build-time value changes a table
// network's first date, snapshots or params.
//
// A chain not in the table (a local chain, or a throwaway test network such
// as a copy of mainnet's state under a new chain ID) takes everything from
// build-time values instead: its first date (DistroLocalFirstDate), and,
// when that date is before the upgrade day, one snapshot height for each
// date from the first date through the day before the upgrade day
// (DistroLocalSnapshotHeights). The upgrade then starts the module with
// those dates already ended, and the upgrade block opens every one of them
// for voting. Such a chain can also shorten or lengthen the timing params
// the upgrade writes (DistroLocalParams), and turn on the distro supply
// check with a base of its own (DistroLocalSupply). The same rule about the remainder
// mint applies: the new module pays every date from the first date, whether
// or not the removed module had paid it.
//
// A first date equal to the upgrade day has one exposure. The removed
// module minted by signature (MsgMint) for dates up to the day of the block
// it ran in, so a MsgMint on the upgrade day before the upgrade block can
// already have minted part or all of that day. The handler then finds the
// supply above the schedule's total through the day before, mints nothing (it logs
// "Minted nothing"), and whatever that MsgMint took for the upgrade day is
// paid again by the new module, which pays the whole day. That is accepted:
// the handler does not refuse it. With a later first date, a MsgMint on the
// upgrade day only takes from the remainder the handler mints.

// distroNetwork is a TSC network that reaches the distro module through the
// v4.3 upgrade.
type distroNetwork struct {
	// name is for messages only.
	name string
	// chainID is the network's full chain ID, revision included. A chain
	// with another revision of the same name (devnet and the local scripts
	// use tsc_8878788-1, and a testnet relaunched from genesis gets a new
	// revision) is a different chain, begun from genesis, and takes the
	// local rule (distroFirstDay).
	chainID string
	// firstDate is the first date, YYYY-MM-DD UTC, of both distribution
	// types: the UTC day the network's v4.3 upgrade lands, or a later
	// one. Empty means not chosen yet: the v4.3 upgrade then refuses to run
	// on the network.
	firstDate string
	// oldStartDate is the distribution_start_date, YYYY-MM-DD, the removed
	// distro module holds on the network. The v4.3 upgrade refuses a chain
	// whose stored date is another.
	oldStartDate string
	// owner is the distro module's owner on the network, a tsc1 address:
	// the network's own admin key. Empty means not chosen: the v4.3
	// upgrade then refuses to run on the network.
	owner string
	// supplyCheck is the distro config's supply.check on the network: when
	// on, each paying claim must leave the aTSC supply within supplyBase
	// plus the schedule's total through the day before (the module's D-164).
	// Turn it on only where nothing but the distro module mints aTSC.
	supplyCheck bool
	// supplyBase is the distro config's supply.base on the network, in aTSC,
	// written as a plain non-negative integer: the supply the schedule's
	// totals do not include. "0" when they include all of it.
	supplyBase string
}

// distroNetworks is the table of the networks' v4.3 values.
//
// A firstDate is also the day TSC's algorithm 2 takes effect on the network
// (DistroAlgorithms), so both types start on it. Each firstDate must be the
// UTC day of the block the network's v4.3 upgrade runs in, or a later day. A network whose entry is empty cannot
// take the upgrade (checkDistroFirstDay). Mainnet's is 2027-01-01, the TSC
// design's start date for both types (TSC design decision D-9); its v4.3
// upgrade lands in December 2026, before that date, so it seeds no
// snapshots, and the handler mints TSC's schedule through 2026-12-31
// (D-14). Testnet's is still to set (TO SET AT RELEASE): until
// it is, testnet refuses the upgrade.
// The supply check is on for mainnet, with base 0 (the TSC design's
// Technical reference, section 3: x/distro v2 is the only minter of aTSC,
// and the v4.3 upgrade's last mint brings the supply to the schedule's total
// through the day before the first date, so the schedule's totals count all
// of it; the design marks base 0 "to confirm" by the burn check). It is off
// on testnet, whose old module started on another date, so its supply does
// not follow the schedule.
// TestDistroFirstDates pins the table, so changing a value means editing it
// there too.
//
// A date must never change once its network has run the upgrade. Until the
// network's first distribution exists, the module treats a changed coded
// start day as a new type and rewrites its record at the next block, so a
// binary with an edited date would silently move the start of emission, and
// nodes with the edit would split from nodes without it.
var distroNetworks = []distroNetwork{
	{
		name: "mainnet", chainID: "tsc_87878-1",
		firstDate:    "2027-01-01", // TSC design decision D-9
		oldStartDate: "2025-03-29",
		owner:        "tsc1xkymmauvpa7y7zjlxj2j448xx7whmjrxpfzjpl", // the owner of x/license and x/network on mainnet
		supplyCheck:  true,
		supplyBase:   "0",
	},
	{
		name: "testnet", chainID: "tsc_8878788-4",
		firstDate:    "", // TO SET AT RELEASE
		oldStartDate: "2025-07-22",
		owner:        "tsc1a467v4dw9xrtn6ktur2parfxqnd03999u9h9hn",
		supplyCheck:  false,
		supplyBase:   "0",
	},
}

// The build-time values below apply only to a chain not in distroNetworks.
// Each is a string the linker sets (-X), from the Makefile variable named
// with it: `make build DISTRO_LOCAL_FIRST_DATE=... DISTRO_LOCAL_SNAPSHOT_HEIGHTS=...
// DISTRO_LOCAL_PARAMS=... DISTRO_LOCAL_SUPPLY=...` passes
// -X github.com/TrustedSmartChain/tsc/v4/app.<name>=... for each one set.
// Tests set them directly.

// DistroLocalFirstDate, when set (YYYY-MM-DD), is the first date of every
// chain not in distroNetworks. Empty, such a chain's types start on the UTC
// day of its genesis time, or, when no genesis file can be read (the
// throwaway app the CLI builds, which `tscd init` takes its default genesis
// from, and tests), on today's UTC day. It never applies to a network in
// distroNetworks.
//
// To take the v4.3 upgrade on a chain not in the table (a chain begun on
// v4.2), set it to the upgrade day or a later day, or to an earlier day
// together with DistroLocalSnapshotHeights. Without it such a chain's first
// date is its genesis day, which is before the upgrade day unless the chain
// began that day, and the handler refuses unless the heights are given.
var DistroLocalFirstDate = ""

// DistroLocalSnapshotHeights, Makefile DISTRO_LOCAL_SNAPSHOT_HEIGHTS, is the
// snapshot heights the v4.3 upgrade records on a chain not in
// distroNetworks whose first date is before the upgrade day: a
// comma-separated list of block heights, one for each date from the first
// date through the day before the upgrade block's UTC day, in date order
// ("1200,1500,1500"). Each should be the last block before that date's
// midnight (UTC); dates after the chain's own history may repeat its last
// height. The upgrade refuses, before it changes anything, a list that is
// not exactly one positive whole number per such date, that decreases, or
// that holds a height at or above the upgrade height
// (distroBackfillSnapshots), and a list given when the first date is not
// before the upgrade day. Empty means none.
var DistroLocalSnapshotHeights = ""

// DistroLocalParams, Makefile DISTRO_LOCAL_PARAMS, overrides timing params
// the v4.3 upgrade writes on a chain not in distroNetworks: a comma-separated
// list of key=duration, each key at most once, from approval.voting_period,
// approval.min_interval, approval.tally_interval,
// finalization.challenge_period and finalization.min_interval (the module's
// own names), each duration in Go's form ("1h", "30m", "0s"). A key not
// given keeps DistroParams' value. The params with the overrides must pass
// the module's own validation (parseDistroLocalParams). The first tally time
// of every date the upgrade block opens is fixed from the voting period in
// force then, so an override applies to those dates too. Empty means none.
var DistroLocalParams = ""

// DistroLocalSupply, Makefile DISTRO_LOCAL_SUPPLY, is the distro supply
// check of a chain not in distroNetworks: a comma-separated list of
// key=value from check (true or false) and base (the supply the schedule
// does not count, in aTSC, a plain non-negative whole number: "0", not "00"
// or "+0"), each key at most once. "check=true,base=N" turns the check on
// with base N; "check=false" (with no base) is the same as empty. Empty
// means off, with base 0: such a chain's supply need not follow TSC's
// schedule. The config is built when the app starts, so a value that cannot
// be read stops the node at start-up (parseDistroLocalSupply).
var DistroLocalSupply = ""

// distroNetworkOf returns the network of chainID, or nil for a chain not in
// distroNetworks.
func distroNetworkOf(chainID string) *distroNetwork {
	for i := range distroNetworks {
		if distroNetworks[i].chainID == chainID {
			return &distroNetworks[i]
		}
	}
	return nil
}

// distroFirstDay is the first date the app's distro types are built with.
// For a network in distroNetworks it is the network's entry; when that is
// empty, the types are built from the local rule below so the binary still
// starts, and checkDistroFirstDay makes the v4.3 upgrade refuse. For any
// other chain: DistroLocalFirstDate, else the day of genesisTime, else the
// day of now.
func distroFirstDay(chainID string, genesisTime func() (time.Time, bool), now time.Time) (uint32, error) {
	if n := distroNetworkOf(chainID); n != nil && n.firstDate != "" {
		day, err := distrotypes.DayFromDate(n.firstDate)
		if err != nil {
			return 0, fmt.Errorf("distro first date of %s (%s): %w", n.name, chainID, err)
		}
		return day, nil
	}
	if DistroLocalFirstDate != "" {
		day, err := distrotypes.DayFromDate(DistroLocalFirstDate)
		if err != nil {
			return 0, fmt.Errorf("DistroLocalFirstDate: %w", err)
		}
		return day, nil
	}
	t := now
	if gt, ok := genesisTime(); ok {
		t = gt
	}
	day := distrotypes.DayOf(t)
	if day < 1 || day > stdmath.MaxUint32 {
		return 0, fmt.Errorf("distro first date: %s is outside the days the module can hold", t.UTC())
	}
	return uint32(day), nil
}

// checkDistroFirstDay is what the v4.3 upgrade checks of a network in
// distroNetworks before it starts the distro module: the network's first
// date must be set, the app must have been built with it (it is, unless the
// chain ID the app resolved at start-up differs from the block's), and it
// must not be before the UTC day of the upgrade block. A block at exactly
// midnight belongs to the day that midnight starts.
//
// A chain not in the table passes: its first date may be before the upgrade
// day, and distroBackfillSnapshots then requires its snapshot heights.
func checkDistroFirstDay(chainID string, appFirstDay uint32, blockTime time.Time) error {
	n := distroNetworkOf(chainID)
	if n == nil {
		return nil
	}
	if n.firstDate == "" {
		return fmt.Errorf("the distro first date of %s (chain %s) is not set in this build: set it in distroNetworks (app/distro_first_dates.go) to this upgrade's day or a later one", n.name, chainID)
	}
	day, err := distrotypes.DayFromDate(n.firstDate)
	if err != nil {
		return fmt.Errorf("distro first date of %s (%s): %w", n.name, chainID, err)
	}
	if day != appFirstDay {
		return fmt.Errorf("the app was built with distro first date %s, but %s (chain %s) has %s", distrotypes.DateFromDay(appFirstDay), n.name, chainID, n.firstDate)
	}
	if int64(appFirstDay) < distrotypes.DayOf(blockTime) {
		return fmt.Errorf("the distro first date is %s, but the upgrade runs on %s, so it must be that day or later",
			distrotypes.DateFromDay(appFirstDay), blockTime.UTC().Format("2006-01-02"))
	}
	return nil
}

// distroUpgradeLocal is what a chain's build-time values add to the distro
// genesis the v4.3 upgrade writes: timing overrides of DistroParams and the
// snapshots of dates that ended before the upgrade day. Both are empty on a
// network in distroNetworks.
type distroUpgradeLocal struct {
	params    distroParamOverrides
	snapshots []distrotypes.Snapshot
}

// distroUpgradeLocalValues reads and checks the build-time values for the
// v4.3 upgrade on chainID, at the upgrade block's time and height. A
// network in distroNetworks gets none: the values are not read at all. Any
// other chain gets DistroLocalParams (parseDistroLocalParams) and the
// snapshots from DistroLocalSnapshotHeights (distroBackfillSnapshots).
func distroUpgradeLocalValues(chainID string, firstDay uint32, blockTime time.Time, blockHeight int64) (distroUpgradeLocal, error) {
	if distroNetworkOf(chainID) != nil {
		return distroUpgradeLocal{}, nil
	}
	params, err := parseDistroLocalParams(DistroLocalParams)
	if err != nil {
		return distroUpgradeLocal{}, err
	}
	snapshots, err := distroBackfillSnapshots(DistroLocalSnapshotHeights, firstDay, blockTime, blockHeight)
	if err != nil {
		return distroUpgradeLocal{}, err
	}
	return distroUpgradeLocal{params: params, snapshots: snapshots}, nil
}

// distroBackfillSnapshots turns heights (DistroLocalSnapshotHeights' form)
// into one snapshot for each date from firstDay through the day before the
// UTC day of blockTime. It refuses, naming what is wrong:
//   - a height that is not a positive whole number written plainly
//     ("1200", not "+1200", "01200" or " 1200");
//   - a count other than the number of such dates, including any heights
//     when firstDay is not before the upgrade day, and none when it is;
//   - a height below the previous date's;
//   - a height at or above blockHeight, the upgrade block's.
//
// The module checks the run again when the upgrade writes it
// (ReplaceEarlierModule, ErrInvalidSeededSnapshot); these checks run first,
// before the handler changes any state, and say which build-time value is
// wrong.
func distroBackfillSnapshots(heights string, firstDay uint32, blockTime time.Time, blockHeight int64) ([]distrotypes.Snapshot, error) {
	upgradeDay := distrotypes.DayOf(blockTime)
	upgradeDate := blockTime.UTC().Format("2006-01-02")
	firstDate := distrotypes.DateFromDay(firstDay)
	var fields []string
	if heights != "" {
		fields = strings.Split(heights, ",")
	}
	if int64(firstDay) >= upgradeDay {
		if len(fields) != 0 {
			return nil, fmt.Errorf("DistroLocalSnapshotHeights is set, but the distro first date %s is not before the upgrade day %s, so no date needs a snapshot height: build without it",
				firstDate, upgradeDate)
		}
		return nil, nil
	}
	need := upgradeDay - int64(firstDay)
	lastDate := distrotypes.DateFromDay(uint32(upgradeDay - 1))
	if len(fields) == 0 {
		return nil, fmt.Errorf("the distro first date is %s, but the upgrade runs on %s: a first date before the upgrade day needs a snapshot height for each date from %s through %s (%d in all) in DistroLocalSnapshotHeights (DISTRO_LOCAL_SNAPSHOT_HEIGHTS), and this build has none",
			firstDate, upgradeDate, firstDate, lastDate, need)
	}
	values := make([]int64, len(fields))
	for i, f := range fields {
		v, err := strconv.ParseInt(f, 10, 64)
		if err != nil || v <= 0 || strconv.FormatInt(v, 10) != f {
			return nil, fmt.Errorf("DistroLocalSnapshotHeights: entry %d, %q, is not a positive whole number", i+1, f)
		}
		values[i] = v
	}
	if int64(len(values)) != need {
		return nil, fmt.Errorf("DistroLocalSnapshotHeights has %d heights, but the %d dates from the distro first date %s through %s, the day before the upgrade day %s, need exactly one each",
			len(values), need, firstDate, lastDate, upgradeDate)
	}
	for i := 1; i < len(values); i++ {
		if day := firstDay + uint32(i); values[i] < values[i-1] {
			return nil, fmt.Errorf("DistroLocalSnapshotHeights: %s has height %d, below %s's %d: heights must not decrease",
				distrotypes.DateFromDay(day), values[i], distrotypes.DateFromDay(day-1), values[i-1])
		}
	}
	snapshots := make([]distrotypes.Snapshot, len(values))
	for i, v := range values {
		day := firstDay + uint32(i)
		if v >= blockHeight {
			return nil, fmt.Errorf("DistroLocalSnapshotHeights: %s has height %d, not below the upgrade height %d",
				distrotypes.DateFromDay(day), v, blockHeight)
		}
		snapshots[i] = distrotypes.Snapshot{Day: day, Height: v}
	}
	return snapshots, nil
}

// distroLocalParamKeys is the params DistroLocalParams may set, by the
// module's own names.
var distroLocalParamKeys = []struct {
	key string
	set func(*distrotypes.Params, time.Duration)
}{
	{"approval.voting_period", func(p *distrotypes.Params, d time.Duration) { p.Approval.VotingPeriod = d }},
	{"approval.min_interval", func(p *distrotypes.Params, d time.Duration) { p.Approval.MinInterval = d }},
	{"approval.tally_interval", func(p *distrotypes.Params, d time.Duration) { p.Approval.TallyInterval = d }},
	{"finalization.challenge_period", func(p *distrotypes.Params, d time.Duration) { p.Finalization.ChallengePeriod = d }},
	{"finalization.min_interval", func(p *distrotypes.Params, d time.Duration) { p.Finalization.MinInterval = d }},
}

// distroParamOverride is one key=duration of DistroLocalParams.
type distroParamOverride struct {
	key   string
	value time.Duration
	set   func(*distrotypes.Params, time.Duration)
}

// distroParamOverrides is DistroLocalParams, parsed, in the order given.
type distroParamOverrides []distroParamOverride

// apply sets each override in p.
func (o distroParamOverrides) apply(p *distrotypes.Params) {
	for _, x := range o {
		x.set(p, x.value)
	}
}

// String is the overrides as key=duration pairs, for the log.
func (o distroParamOverrides) String() string {
	parts := make([]string, len(o))
	for i, x := range o {
		parts[i] = x.key + "=" + x.value.String()
	}
	return strings.Join(parts, ",")
}

// parseDistroLocalParams parses s, DistroLocalParams' form, and checks the
// result: every entry key=duration with a key of distroLocalParamKeys, given
// once, and a duration time.ParseDuration reads; then DistroParams with the
// overrides must pass the module's validation (Params.Validate, which holds
// each duration to its range: approval.voting_period 1h to 30 days, for
// instance). Empty s is no override.
func parseDistroLocalParams(s string) (distroParamOverrides, error) {
	if s == "" {
		return nil, nil
	}
	var out distroParamOverrides
	seen := map[string]bool{}
	for i, entry := range strings.Split(s, ",") {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			return nil, fmt.Errorf("DistroLocalParams: entry %d, %q, is not key=duration", i+1, entry)
		}
		var set func(*distrotypes.Params, time.Duration)
		names := make([]string, len(distroLocalParamKeys))
		for j, k := range distroLocalParamKeys {
			names[j] = k.key
			if k.key == key {
				set = k.set
			}
		}
		if set == nil {
			return nil, fmt.Errorf("DistroLocalParams: entry %d, %q, has key %q; the keys are %s", i+1, entry, key, strings.Join(names, ", "))
		}
		if seen[key] {
			return nil, fmt.Errorf("DistroLocalParams: %s is given more than once", key)
		}
		seen[key] = true
		d, err := time.ParseDuration(value)
		if err != nil {
			return nil, fmt.Errorf("DistroLocalParams: %s: %q is not a duration: %w", key, value, err)
		}
		out = append(out, distroParamOverride{key: key, value: d, set: set})
	}
	p := DistroParams()
	out.apply(&p)
	if err := p.Validate(); err != nil {
		return nil, fmt.Errorf("DistroLocalParams %q: %w", s, err)
	}
	return out, nil
}

// distroSupplyFor is the distro supply check of chainID: the network's
// entry (supplyCheck, supplyBase), or, for a chain not in distroNetworks,
// DistroLocalSupply, off with base 0 when it is empty. A chain with no
// chain ID (the throwaway app the CLI builds) is not in the table.
func distroSupplyFor(chainID string) (distrotypes.SupplyConfig, error) {
	if n := distroNetworkOf(chainID); n != nil {
		base, err := parseDistroSupplyBase(n.supplyBase)
		if err != nil {
			return distrotypes.SupplyConfig{}, fmt.Errorf("the distro supply base of %s (chain %s): %w", n.name, chainID, err)
		}
		return distrotypes.SupplyConfig{Check: n.supplyCheck, Base: base}, nil
	}
	return parseDistroLocalSupply(DistroLocalSupply)
}

// parseDistroLocalSupply parses s, DistroLocalSupply's form: empty or
// "check=false" is off with base 0; "check=true,base=N" (keys in either
// order) is on with base N. It refuses anything else, naming what is wrong:
// an entry that is not key=value, a key other than check and base, a key
// given twice, a check other than true or false, check=true without a base,
// a base without check=true, and a base that is not a plain non-negative
// whole number.
func parseDistroLocalSupply(s string) (distrotypes.SupplyConfig, error) {
	off := distrotypes.SupplyConfig{Check: false, Base: math.ZeroInt()}
	if s == "" {
		return off, nil
	}
	var check, base string
	var haveCheck, haveBase bool
	for i, entry := range strings.Split(s, ",") {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			return off, fmt.Errorf("DistroLocalSupply: entry %d, %q, is not key=value", i+1, entry)
		}
		switch key {
		case "check":
			if haveCheck {
				return off, fmt.Errorf("DistroLocalSupply: check is given more than once")
			}
			check, haveCheck = value, true
		case "base":
			if haveBase {
				return off, fmt.Errorf("DistroLocalSupply: base is given more than once")
			}
			base, haveBase = value, true
		default:
			return off, fmt.Errorf("DistroLocalSupply: entry %d, %q, has key %q; the keys are check and base", i+1, entry, key)
		}
	}
	switch {
	case !haveCheck:
		return off, fmt.Errorf("DistroLocalSupply %q: check is required (check=true,base=N turns the supply check on)", s)
	case check == "false":
		if haveBase {
			return off, fmt.Errorf("DistroLocalSupply %q: a base is given with check=false; give a base only with check=true", s)
		}
		return off, nil
	case check != "true":
		return off, fmt.Errorf("DistroLocalSupply: check is %q; it must be true or false", check)
	case !haveBase:
		return off, fmt.Errorf("DistroLocalSupply %q: check=true needs a base, the supply in aTSC the schedule does not count (base=0 if none)", s)
	}
	b, err := parseDistroSupplyBase(base)
	if err != nil {
		return off, fmt.Errorf("DistroLocalSupply: base: %w", err)
	}
	return distrotypes.SupplyConfig{Check: true, Base: b}, nil
}

// parseDistroSupplyBase reads a supply base in aTSC: a plain non-negative
// whole number ("0", "1200"; not "", "-1", "+5", "01" or "1e18"), at most
// 2^256 - 1.
func parseDistroSupplyBase(s string) (math.Int, error) {
	v, ok := math.NewIntFromString(s)
	if !ok || v.IsNegative() || v.String() != s {
		return math.Int{}, fmt.Errorf("%q is not a plain non-negative whole number of aTSC", s)
	}
	return v, nil
}

// distroOldStartDay is the removed distro module's distribution start day
// the v4.3 upgrade expects on chainID: the network's oldStartDate, or
// DistroOriginDay (2025-03-29) for a chain not in distroNetworks.
func distroOldStartDay(chainID string) (uint32, error) {
	n := distroNetworkOf(chainID)
	if n == nil {
		return DistroOriginDay, nil
	}
	day, err := distrotypes.DayFromDate(n.oldStartDate)
	if err != nil {
		return 0, fmt.Errorf("old distribution start date of %s (%s): %w", n.name, chainID, err)
	}
	return day, nil
}

// genesisTimeFromOpts reads genesis_time from the genesis file under --home
// (genesisFileFromOpts). ok is false when there is no readable genesis file,
// the file is not a JSON object, or its genesis_time is missing, zero or not
// a time. Like the chain-ID read (chainIDFromGenesis), it reads the
// top-level keys as a token stream, skipping each value, and stops at
// genesis_time, so the app state after it is never read. The key is matched
// as encoding/json matches a struct field's name, regardless of case.
func genesisTimeFromOpts(appOpts servertypes.AppOptions) (time.Time, bool) {
	f, err := os.Open(genesisFileFromOpts(appOpts))
	if err != nil {
		return time.Time{}, false
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return time.Time{}, false
	}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return time.Time{}, false
		}
		key, ok := t.(string)
		if !ok {
			return time.Time{}, false
		}
		if strings.EqualFold(key, "genesis_time") {
			var gt time.Time
			if err := dec.Decode(&gt); err != nil || gt.IsZero() {
				return time.Time{}, false
			}
			return gt, true
		}
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return time.Time{}, false
		}
	}
	return time.Time{}, false
}
