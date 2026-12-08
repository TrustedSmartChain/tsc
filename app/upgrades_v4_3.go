package app

import (
	"context"

	upgradetypes "cosmossdk.io/x/upgrade/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
)

const (
	UpgradeNameV4_3 = "v4.3"

	// ForkHeightV4_3 is the height at which v4.3 applies WITHOUT a plan in
	// state (as v4 and v4.1 did). While it is 0, fork activation is disabled
	// and v4.3 applies only through an on-chain plan named UpgradeNameV4_3,
	// as v4.2 did on mainnet (governance proposal 3, plan height 913300).
	//
	// Either way, no node may run this binary before the upgrade height. Its
	// zero-fee limits are the fee-exemption gate's figures in code, not
	// x/network's max_gasless_* settings, so it admits and rejects zero-fee
	// txs differently from the v4.2 binary, and those results are consensus.
	//   - Through a plan: x/upgrade itself stops the old binary at the plan
	//     height, and once the plan is in state it refuses to run this binary
	//     if it is started before that height.
	//   - Through a fork height: nothing stops either binary, so every node
	//     has to switch at the same block by hand. Set halt-height to
	//     ForkHeightV4_3 in app.toml (BaseApp refuses to execute that block,
	//     so the last committed height is ForkHeightV4_3-1), then restart on
	//     this binary, which applies the upgrade in PreBlocker at
	//     ForkHeightV4_3.
	//
	// Precondition for scheduling v4.3: node software in the field reads
	// max_gasless_gas and max_gasless_msgs from x/network's settings, which
	// this upgrade removes. Node software that declares gas at or under each
	// tx's own limit and no longer reads those settings must be released and
	// rolled out first; that way of declaring gas is also accepted before
	// the upgrade, under the 700,000 cap.
	ForkHeightV4_3 int64 = 0
)

// registerV4_3UpgradeHandler registers the v4.3 handler.
//
// v4.3 moves TSC from the single-module nodelabs SDK v0.3.1 onto its split
// modules and the shared fee-exemption package (feeexempt). The handler runs
// the module migrations only; there are no store additions or deletions and
// no other state changes:
//
//   - x/network 2 -> 3 rewrites its settings without max_gasless_gas,
//     max_gasless_msgs and max_gasless_tx_bytes (fields 8 to 10). The limits
//     on a zero-fee tx are now code: the fee-exemption gate built in app.go
//     from x/network's and x/attestation's lists and this chain's ceilings
//     (feeexempt.go). Mainnet ran with 700,000 gas and 50,000 bytes, which
//     carry over as FeeExemptMaxGas and FeeExemptMaxTxBytes; the old cap of
//     10 msgs per tx is replaced by per-type quantities.
//   - x/license 2 -> 3 adds license vote settings and holder vote weights
//     (none on a version 2 store, so nothing is computed), and 3 -> 4 adds
//     license holds chosen at issue (none on a version 3 store).
//
// The x/network and x/license store keys are unchanged, and nothing about
// fee exemption is stored, so there are no store upgrades.
func (app *ChainApp) registerV4_3UpgradeHandler() {
	app.UpgradeKeeper.SetUpgradeHandler(
		UpgradeNameV4_3,
		func(ctx context.Context, _ upgradetypes.Plan, fromVM module.VersionMap) (module.VersionMap, error) {
			sdk.UnwrapSDKContext(ctx).Logger().Info("Running v4.3 upgrade")
			return app.ModuleManager.RunMigrations(ctx, app.Configurator(), fromVM)
		},
	)
}
