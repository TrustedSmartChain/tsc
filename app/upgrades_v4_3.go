package app

import (
	"context"
	"fmt"

	"cosmossdk.io/math"
	upgradetypes "cosmossdk.io/x/upgrade/types"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"

	distro "github.com/nodelabs-sdk/nodelabs/x/distro"
	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"
	licensetypes "github.com/nodelabs-sdk/nodelabs/x/license/types"

	"github.com/TrustedSmartChain/tsc/v4/app/legacydistro"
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
	//
	// A second precondition: the binary must carry the network's distro
	// first date (distroNetworks, distro_first_dates.go), the UTC day after
	// the upgrade day, and the removed module's last mint must land in a
	// block on the upgrade day before the upgrade height (this handler mints
	// nothing). The handler refuses to run without the right date, which
	// halts the chain at the upgrade height.
	ForkHeightV4_3 int64 = 0
)

// registerV4_3UpgradeHandler registers the v4.3 handler.
//
// v4.3 moves TSC from the single-module nodelabs SDK v0.3.1 onto its split
// modules and the shared fee-exemption package (feeexempt), and replaces
// TSC's own distro module (distro.v1: MsgMint by a minting address under a
// compiled schedule) with the nodelabs distro module (distro.v2: dates voted,
// approved, finalized and claimed under TSC's coded types and limit rules),
// under the same module name and store key.
//
// The handler, on a cached copy of the state written only if every step
// succeeds, so a failed upgrade leaves the state as it was:
//
//  1. reads the removed module's params (prefix 0 of the distro store, the
//     only key it wrote) and refuses a chain they were not written for: a
//     distribution_start_date other than DistroOriginDay (2025-03-29), a
//     months_in_halving_period other than 48 (DistroCycleDays) or a denom
//     other than DistroRewardDenom;
//  2. checks the chain's distro first date (checkDistroFirstDay): set for a
//     network in distroNetworks, and exactly the day after the upgrade day;
//  3. reads the total supply of aTSC in this block, which becomes the
//     module's emitted_before;
//  4. makes the stored distro module account a module account with the
//     Minter and Burner permissions, keeping its account number, sequence
//     and balance, where it is not one already (mainnet's is);
//  5. replaces the removed module with the new one (ReplaceEarlierModule):
//     every key of the distro store is deleted and the module's genesis runs
//     with distroUpgradeGenesis, which TSC's types and limit rules must
//     accept, or the upgrade fails;
//  6. sets the distro entry of the version map to the new module's
//     consensus version, 1 (the removed module was at 2: the stored version
//     goes down, and RunMigrations runs nothing for the module);
//  7. runs the module migrations: x/network 2 -> 3 rewrites its settings
//     without max_gasless_gas, max_gasless_msgs and max_gasless_tx_bytes
//     (fields 8 to 10), the limits on a zero-fee tx now being the
//     fee-exemption gate's code (feeexempt.go: mainnet's 700,000 gas and
//     50,000 bytes carry over as FeeExemptMaxGas and FeeExemptMaxTxBytes,
//     and the old cap of 10 msgs per tx is replaced by per-type
//     quantities); x/license 2 -> 3 adds license vote settings and holder
//     vote weights (none on a version 2 store) and 3 -> 4 adds license
//     holds chosen at issue (none on a version 3 store);
//  8. sets the license vote weights (setDistroLicenseVoteWeights), which the
//     distro module's license voter group reads.
//
// It mints nothing: the removed module's last mint, for the dates up to
// the upgrade day, must land before the upgrade height. It puts no hold on
// an existing license, an open question. The store keys are unchanged
// (distro keeps its key), so there are no store upgrades.
func (app *ChainApp) registerV4_3UpgradeHandler() {
	app.UpgradeKeeper.SetUpgradeHandler(
		UpgradeNameV4_3,
		func(ctx context.Context, _ upgradetypes.Plan, fromVM module.VersionMap) (module.VersionMap, error) {
			sdkCtx := sdk.UnwrapSDKContext(ctx)
			sdkCtx.Logger().Info("Running v4.3 upgrade")
			cacheCtx, write := sdkCtx.CacheContext()
			vm, err := app.upgradeV4_3(cacheCtx, fromVM)
			if err != nil {
				return nil, fmt.Errorf("v4.3 upgrade: %w", err)
			}
			write()
			return vm, nil
		},
	)
}

// upgradeV4_3 is the v4.3 handler's work (see registerV4_3UpgradeHandler).
func (app *ChainApp) upgradeV4_3(ctx sdk.Context, fromVM module.VersionMap) (module.VersionMap, error) {
	old, err := app.readRemovedDistroParams(ctx)
	if err != nil {
		return nil, err
	}
	if err := checkRemovedDistroParams(old); err != nil {
		return nil, err
	}
	if err := checkDistroFirstDay(ctx.ChainID(), app.distroFirstDay, ctx.BlockTime()); err != nil {
		return nil, err
	}
	emittedBefore := app.BankKeeper.GetSupply(ctx, DistroRewardDenom).Amount

	if err := app.ensureDistroModuleAccount(ctx); err != nil {
		return nil, err
	}

	gs, err := app.distroUpgradeGenesis(ctx, emittedBefore)
	if err != nil {
		return nil, err
	}
	if err := app.DistroKeeper.ReplaceEarlierModule(ctx, gs); err != nil {
		return nil, fmt.Errorf("replace the distro module: %w", err)
	}
	ctx.Logger().Info("Replaced the distro module",
		"first_date", distrotypes.DateFromDay(app.distroFirstDay), "emitted_before", emittedBefore.String(),
		"previous_version", fromVM[distrotypes.ModuleName], "version", distro.ConsensusVersion)

	// The new module's state is in place at its own version, so RunMigrations
	// must run nothing for it. At version 1 the SDK would run nothing anyway
	// (it skips a module whose target version is 1 or less, and writes the
	// target version itself); the line makes the handler right if the module
	// is at a version above 1 when this binary is built, where RunMigrations
	// would otherwise look for migrations from the removed module's version 2.
	fromVM[distrotypes.ModuleName] = distro.ConsensusVersion

	vm, err := app.ModuleManager.RunMigrations(ctx, app.Configurator(), fromVM)
	if err != nil {
		return nil, err
	}

	if err := app.setDistroLicenseVoteWeights(ctx); err != nil {
		return nil, err
	}
	return vm, nil
}

// removedDistroParamsKey is where the removed distro module stored its
// params: collections prefix 0. The new module's prefixes start at 1, and
// ReplaceEarlierModule deletes every key of the store.
var removedDistroParamsKey = []byte{0}

// readRemovedDistroParams reads the removed module's params from its store.
// The removed module's keeper is gone, so this reads the raw bytes and
// decodes them with the frozen distro.v1 types (app/legacydistro). A version
// 1 store's max_supply (field 4, dropped by the v4.2 migration of the
// removed module) is an unknown field and is skipped.
func (app *ChainApp) readRemovedDistroParams(ctx sdk.Context) (legacydistro.Params, error) {
	bz := ctx.KVStore(app.GetKey(distrotypes.StoreKey)).Get(removedDistroParamsKey)
	if bz == nil {
		return legacydistro.Params{}, fmt.Errorf("the removed distro module's params are not in the distro store")
	}
	var p legacydistro.Params
	if err := p.Unmarshal(bz); err != nil {
		return legacydistro.Params{}, fmt.Errorf("decode the removed distro module's params: %w", err)
	}
	return p, nil
}

// removedDistroMonthsInHalvingPeriod is the halving period, in months, of
// the schedule DistroLimitRules continues: 48 months, which the new rules
// write as cycles of DistroCycleDays (1,461) days.
const removedDistroMonthsInHalvingPeriod = 48

// checkRemovedDistroParams refuses a chain whose removed distro module ran
// another schedule than the one TSC's limit rules continue: its start date
// must be DistroOriginDay, its halving period 48 months and its denom
// DistroRewardDenom. Anything else means this binary is on a chain its rules
// were not written for.
func checkRemovedDistroParams(p legacydistro.Params) error {
	day, err := distrotypes.DayFromDate(p.DistributionStartDate)
	if err != nil {
		return fmt.Errorf("the removed distro module's distribution_start_date %q: %w", p.DistributionStartDate, err)
	}
	if day != DistroOriginDay {
		return fmt.Errorf("the removed distro module's distribution_start_date is %s; TSC's limit rules start on %s",
			p.DistributionStartDate, distrotypes.DateFromDay(DistroOriginDay))
	}
	if p.MonthsInHalvingPeriod != removedDistroMonthsInHalvingPeriod {
		return fmt.Errorf("the removed distro module's months_in_halving_period is %d; TSC's limit rules halve every %d months (%d days)",
			p.MonthsInHalvingPeriod, removedDistroMonthsInHalvingPeriod, DistroCycleDays)
	}
	if p.Denom != DistroRewardDenom {
		return fmt.Errorf("the removed distro module's denom is %q; TSC's distro module pays %q", p.Denom, DistroRewardDenom)
	}
	return nil
}

// ensureDistroModuleAccount makes the account stored at the distro module
// address a module account named distro with the permissions the new module
// needs (distrotypes.ModuleAccountPermissions(true): Minter, which claims
// need, and Burner, for a BURN slash destination). An account that already
// is one is left as it is. Otherwise the stored account is rewritten as that
// module account with the same account number and sequence; the balance is
// the bank module's and does not move. With no account stored, nothing is
// written: the module account is created with these permissions when first
// needed.
func (app *ChainApp) ensureDistroModuleAccount(ctx sdk.Context) error {
	addr := authtypes.NewModuleAddress(distrotypes.ModuleName)
	acc := app.AccountKeeper.GetAccount(ctx, addr)
	if acc == nil {
		return nil
	}
	perms := distrotypes.ModuleAccountPermissions(true)
	if macc, ok := acc.(sdk.ModuleAccountI); ok && macc.GetName() == distrotypes.ModuleName {
		has := true
		for _, p := range perms {
			has = has && macc.HasPermission(p)
		}
		if has {
			return nil
		}
	}
	base := authtypes.NewBaseAccount(addr, nil, acc.GetAccountNumber(), acc.GetSequence())
	app.AccountKeeper.SetAccount(ctx, authtypes.NewModuleAccount(base, distrotypes.ModuleName, perms...))
	ctx.Logger().Info("Rewrote the distro module account with the distro module's permissions",
		"address", addr.String(), "account_number", acc.GetAccountNumber(), "permissions", perms)
	return nil
}

// distroUpgradeGenesis is the genesis the v4.3 upgrade starts the distro
// module from: DistroGenesis for the chain's first date with emittedBefore,
// and the provisional values of distroProvisional.
func (app *ChainApp) distroUpgradeGenesis(ctx sdk.Context, emittedBefore math.Int) (*distrotypes.GenesisState, error) {
	gs := DistroGenesis(app.distroFirstDay, emittedBefore)
	if err := app.distroProvisional(ctx, gs); err != nil {
		return nil, err
	}
	return gs, nil
}

// distroProvisional sets the values of the v4.3 distro genesis that are NOT
// YET DECIDED. They are kept here, apart from TSC's decided values
// (DistroParams), so they are easy to change:
//
//   - the module owner: the x/license module's owner as stored on the chain
//     at the upgrade (empty if it has none), so no address is compiled in;
//   - the voter groups: the module's defaults (license and validator groups
//     enabled, stakeholder and trusted disabled, the default thresholds), as
//     DistroParams leaves them;
//   - no trusted members;
//   - no access grants;
//   - the challenge bond and the slash destination: the module's defaults
//     (no bond set; slashed bonds to the community pool), as DistroParams
//     leaves them.
//
// Nothing is minted at the upgrade and no existing license is put on hold.
func (app *ChainApp) distroProvisional(ctx sdk.Context, gs *distrotypes.GenesisState) error {
	lp, err := app.LicenseKeeper.GetParams(ctx)
	if err != nil {
		return fmt.Errorf("read the license module's owner: %w", err)
	}
	gs.Params.Owner = lp.Owner
	gs.TrustedMembers = []string{}
	gs.Grants = nil
	return nil
}

// TSC's license vote weights, which the distro module's license voter group
// reads through x/license: each active tsc.node.trust license weighs 100 and
// each tsc.node.nano license 5, and a holder's weight is capped at 20,000.
const (
	DistroTrustLicenseType              = "tsc.node.trust"
	DistroTrustLicenseVoteWeight        = 100
	DistroNanoLicenseVoteWeight         = 5
	DistroLicenseMaxVoteWeightPerHolder = 20_000
)

// setDistroLicenseVoteWeights sets TSC's license vote weights through the
// license keeper, which checks that each weighted license type exists and
// recomputes every holder's weight and the capped total from the license
// counts. A chain missing one of the types is not the network the weights
// were written for, and skipping it would leave that type's holders without
// a vote, so the upgrade fails instead.
func (app *ChainApp) setDistroLicenseVoteWeights(ctx sdk.Context) error {
	if err := app.LicenseKeeper.SetVoteSettings(ctx, licensetypes.VoteSettings{
		Weights: []licensetypes.LicenseTypeVoteWeight{
			{LicenseTypeId: DistroNanoLicenseType, Weight: DistroNanoLicenseVoteWeight},
			{LicenseTypeId: DistroTrustLicenseType, Weight: DistroTrustLicenseVoteWeight},
		},
		MaxWeightPerHolder: DistroLicenseMaxVoteWeightPerHolder,
	}); err != nil {
		return fmt.Errorf("set TSC's license vote weights: %w", err)
	}
	return nil
}
