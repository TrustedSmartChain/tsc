package app

import (
	storetypes "cosmossdk.io/store/types"
	upgradetypes "cosmossdk.io/x/upgrade/types"
	sdk "github.com/cosmos/cosmos-sdk/types"

	tscdistrotypes "github.com/TrustedSmartChain/tsc/v4/x/tscdistro/types"
)

// RegisterUpgradeHandlers registers the handlers of the upgrades this binary
// can run.
//
// Only v4.3 is here. The earlier handlers (v2, v3, v4, v4.1 and v4.2) were
// removed: each ran RunMigrations over a version map holding the removed
// distro module at its own version (1, or 2 after v4.2), and the nodelabs
// distro module that replaced it under the same name registers no migrations
// from those versions, so each failed on the state it was written for.
// Mainnet passed all of them under earlier binaries.
//
// v4.3 adds one store, tscdistro (v4_3StoreUpgrades), so the store loader
// is set here for the upgrade's height, by the plan route or the fork route
// (pendingStoreUpgrades). Without it a node on this binary does not start
// at the upgrade height: the multistore refuses a mounted store that is not
// in the last commit unless it is named as added. An upgrade that adds,
// renames or deletes a store must be handled here the same way.
func (app *ChainApp) RegisterUpgradeHandlers() {
	app.registerV4_3UpgradeHandler()

	upgradeInfo, err := app.UpgradeKeeper.ReadUpgradeInfoFromDisk()
	if err != nil {
		panic(err)
	}
	height, storeUpgrades := pendingStoreUpgrades(upgradeInfo, ForkHeightV4_3)
	if storeUpgrades != nil && !app.UpgradeKeeper.IsSkipHeight(height) {
		app.SetStoreLoader(upgradetypes.UpgradeStoreLoader(height, storeUpgrades))
	}
}

// v4_3StoreUpgrades are v4.3's store changes: it adds the store of TSC's own
// module, tscdistro (the TSC design's Technical reference, section 7). The
// distro module keeps its store.
func v4_3StoreUpgrades() storetypes.StoreUpgrades {
	return storetypes.StoreUpgrades{Added: []string{tscdistrotypes.StoreKey}}
}

// pendingStoreUpgrades picks the store changes to stage at startup and the
// height they belong to. UpgradeStoreLoader applies them only when the last
// committed height is exactly one below that height, so every other start is
// a plain load.
//
// v4.3 comes through an on-chain plan, whose name and height x/upgrade
// writes to upgrade-info.json when the old binary stops at the plan height,
// or through a fork height (ForkHeightV4_3), which no file names: the file
// still holds the last plan-based upgrade (v4.2 on mainnet). So a v4.3 fork
// height wins over the file unless the file names v4.3 itself, in which
// case v4.3 arrived through a plan and the plan height applies.
func pendingStoreUpgrades(upgradeInfo upgradetypes.Plan, forkHeightV4_3 int64) (int64, *storetypes.StoreUpgrades) {
	if upgradeInfo.Name == UpgradeNameV4_3 {
		s := v4_3StoreUpgrades()
		return upgradeInfo.Height, &s
	}
	if forkHeightV4_3 != 0 {
		s := v4_3StoreUpgrades()
		return forkHeightV4_3, &s
	}
	return 0, nil
}

// forkUpgrade is an upgrade scheduled by code rather than by an on-chain
// plan: validators coordinate a halt, swap binaries, and the new binary
// applies the upgrade at a hardcoded height.
type forkUpgrade struct {
	Name   string
	Height int64
}

// forkUpgrades lists every fork-style upgrade this binary knows about. A zero
// height disables fork activation for that entry, leaving the plan-in-state
// path (local nets, tests, the upgrade harness) as the only way to apply it.
func forkUpgrades() []forkUpgrade {
	return []forkUpgrade{
		{Name: UpgradeNameV4_3, Height: ForkHeightV4_3},
	}
}

// applyForkUpgrades hard-applies scheduled-by-code upgrades at their fork
// height. Called from PreBlocker before the upgrade module's own PreBlock, so
// a fork upgrade behaves exactly like a plan-in-state upgrade from the
// handler's point of view: ApplyUpgrade runs the handler, records the applied
// plan (AppliedPlan answers with the fork height), and bumps the module
// version map. Deterministic across validators because height and code are
// identical everywhere.
func (app *ChainApp) applyForkUpgrades(ctx sdk.Context) {
	for _, fu := range forkUpgrades() {
		app.applyForkUpgrade(ctx, fu)
	}
}

// applyForkUpgrade applies a single fork upgrade if ctx is at its height and
// it has not already been applied.
func (app *ChainApp) applyForkUpgrade(ctx sdk.Context, fu forkUpgrade) {
	if fu.Height == 0 || ctx.BlockHeight() != fu.Height {
		return
	}
	if done, _ := app.UpgradeKeeper.GetDoneHeight(ctx, fu.Name); done != 0 {
		return
	}
	if err := app.UpgradeKeeper.ApplyUpgrade(ctx, upgradetypes.Plan{
		Name:   fu.Name,
		Height: fu.Height,
	}); err != nil {
		panic(err)
	}
}
