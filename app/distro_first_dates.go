package app

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"time"

	servertypes "github.com/cosmos/cosmos-sdk/server/types"

	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"
)

// One binary runs every TSC network, and each network's distro types start
// on or after the day its v4.3 upgrade lands. The networks upgrade on
// different days, and differ in a few launch values, so these are looked up
// by chain ID.
//
// The upgrade day or later, not before it. The v4.3 handler mints the rest
// of the removed module's schedule through the day before the first date
// (mintRemovedDistroRemainder), so the old schedule pays every date before
// the first date, at the upgrade, and the new module pays every date from
// the first date. A first date before the upgrade day would have the new
// module pay dates the old schedule already paid (and needs snapshots the
// chain does not have).
//
// A first date equal to the upgrade day has one exposure. The removed
// module minted by signature (MsgMint) for dates up to the day of the block
// it ran in, so a MsgMint on the upgrade day before the upgrade block can
// already have minted part or all of that day. The handler then finds the
// supply above the old limit through the day before, mints nothing (it logs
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
}

// distroNetworks is the table of the networks' v4.3 values.
//
// TO SET AT RELEASE: each firstDate is left empty until the upgrade day is
// chosen. It must be the UTC day of the block the network's v4.3 upgrade
// runs in, or a later day. A network whose entry is empty cannot take the upgrade
// (checkDistroFirstDay). Mainnet's owner is not chosen either (no mainnet
// admin key exists yet), so mainnet cannot take the upgrade until it is set.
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
		firstDate:    "", // TO SET AT RELEASE
		oldStartDate: "2025-03-29",
		owner:        "", // TO SET AT RELEASE: no mainnet key exists yet
	},
	{
		name: "testnet", chainID: "tsc_8878788-4",
		firstDate:    "", // TO SET AT RELEASE
		oldStartDate: "2025-07-22",
		owner:        "tsc1a467v4dw9xrtn6ktur2parfxqnd03999u9h9hn",
	},
}

// DistroLocalFirstDate, when set (YYYY-MM-DD), is the first date of every
// chain not in distroNetworks. Empty, such a chain's types start on the UTC
// day of its genesis time, or, when no genesis file can be read (the
// throwaway app the CLI builds, which `tscd init` takes its default genesis
// from, and tests), on today's UTC day. It never applies to a network in
// distroNetworks.
//
// To rehearse the v4.3 upgrade on a chain not in the table (a local chain
// begun on v4.2), build with it set to the planned upgrade day or a later
// day: `make install DISTRO_LOCAL_FIRST_DATE=YYYY-MM-DD`, which passes
// -X github.com/TrustedSmartChain/tsc/v4/app.DistroLocalFirstDate=... to the
// linker. Without it such a chain's first date is its genesis day, which is
// before the upgrade day unless the chain began that day, and the handler
// refuses. Tests set it
// before building an app.
var DistroLocalFirstDate = ""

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
	if day < 1 || day > math.MaxUint32 {
		return 0, fmt.Errorf("distro first date: %s is outside the days the module can hold", t.UTC())
	}
	return uint32(day), nil
}

// checkDistroFirstDay is what the v4.3 upgrade checks before it starts the
// distro module on a chain: the chain's first date must be known for
// certain, and must be the upgrade day or later (see above).
//
//   - A network in distroNetworks must have its entry set, and the app must
//     have been built with it (it is, unless the chain ID the app resolved
//     at start-up differs from the block's).
//   - The first date must not be before the UTC day of the upgrade block. A
//     block at exactly midnight belongs to the day that midnight starts.
func checkDistroFirstDay(chainID string, appFirstDay uint32, blockTime time.Time) error {
	if n := distroNetworkOf(chainID); n != nil {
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
	}
	upgradeDay := distrotypes.DayOf(blockTime)
	if int64(appFirstDay) < upgradeDay {
		return fmt.Errorf("the distro first date is %s, but the upgrade runs on %s, so it must be that day or later",
			distrotypes.DateFromDay(appFirstDay), blockTime.UTC().Format("2006-01-02"))
	}
	return nil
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
// (genesisFileFromOpts). ok is false when there is no readable genesis file.
func genesisTimeFromOpts(appOpts servertypes.AppOptions) (time.Time, bool) {
	f, err := os.Open(genesisFileFromOpts(appOpts))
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
