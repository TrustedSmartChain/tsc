package app

import (
	upgradetypes "cosmossdk.io/x/upgrade/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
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
// v4.3 has no store changes, so no store loader is set. An upgrade that adds,
// renames or deletes a store must set one here (upgradetypes.UpgradeStoreLoader),
// for the plan route and the fork route alike.
func (app *ChainApp) RegisterUpgradeHandlers() {
	app.registerV4_3UpgradeHandler()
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
