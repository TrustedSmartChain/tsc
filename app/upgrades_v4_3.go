package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"cosmossdk.io/math"
	upgradetypes "cosmossdk.io/x/upgrade/types"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"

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
	// first date, the UTC upgrade day or a later day, and its distro owner
	// (distroNetworks, distro_first_dates.go). The handler refuses to run
	// without them, which halts the chain at the upgrade height. (A chain
	// not in distroNetworks takes these from build-time values instead,
	// distro_first_dates.go.) The
	// handler mints the rest of TSC's schedule through the day before the
	// first date itself, so no last MsgMint is needed. With
	// the first date on the upgrade day, a MsgMint that day before the
	// upgrade block is paid again by the new module (distro_first_dates.go);
	// the handler then mints nothing.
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
//     distribution_start_date other than the network's (distroOldStartDay:
//     2025-03-29 on mainnet and local chains, 2025-07-22 on testnet), a
//     months_in_halving_period other than 48 (DistroCycleYears) or a denom
//     other than DistroRewardDenom;
//  2. checks the chain's distro first date (checkDistroFirstDay): for a
//     network in distroNetworks, set and the upgrade day or later. On every
//     chain it must be on or after 2026-07-04, the day algorithm version 2
//     takes effect, the only version the genesis registers
//     (checkDistroFirstDayCovered). A chain not in the table may have a
//     first date before the upgrade day; it
//     then needs one snapshot height for each date from the first date
//     through the day before the upgrade day, from the build-time
//     DistroLocalSnapshotHeights, which are checked here
//     (distroUpgradeLocalValues), along with the build-time timing
//     overrides DistroLocalParams. Build-time values never apply to a
//     network in the table;
//  3. checks the app was built with the supply check of the block's chain
//     (checkDistroSupplyConfig: on with base 0 on mainnet, off on testnet,
//     DistroLocalSupply elsewhere);
//  4. resolves the distro module owner (distroOwner): the network's entry,
//     which must be set (a network with no owner refuses), or
//     x/license's owner on a chain not in the table;
//  5. makes the stored distro module account a module account with the
//     Minter and Burner permissions, keeping its account number, sequence
//     and balance, where it is not one already (mainnet's is), and stores
//     that module account where no account is stored
//     (ensureDistroModuleAccount);
//  6. mints the rest of TSC's schedule through the day before the first
//     date (mintRemovedDistroRemainder): the schedule's total through that
//     day, ScheduledEmissionThrough of DistroLimitRules, the total the
//     supply check and the module's own claim checks use, less the supply,
//     if positive, to the removed module's receiving address. It refuses to
//     mint where that total is above what the removed module's own schedule
//     allowed through the same day;
//  7. reads the total supply of aTSC, after that mint, which becomes the
//     module's emitted_before;
//  8. replaces the removed module with the new one (ReplaceEarlierModule):
//     every key of the distro store is deleted and the module's genesis runs
//     with distroUpgradeGenesis, which TSC's types and limit rules must
//     accept, or the upgrade fails. The genesis carries the snapshots of
//     step 2, if any: the module then has those dates ended, and this
//     block's BeginBlock creates every one of them and opens it for voting,
//     its first tally time set from the voting period in force. Every
//     distro param is set: DistroParams (a challenge bond of 100 TSC,
//     DistroChallengeBondTSC; slashed bonds to the community pool; the
//     validator group enabled at 51% and the trusted group at 75%, the
//     license and stakeholder groups disabled at 0), with step 2's timing
//     overrides on a chain not in the table, and the network's owner. The
//     only algorithm version is version 2, in effect from 2026-07-04
//     (DistroGenesis), whose reward types TSC's code defines
//     (DistroAlgorithmVersions); version 1 is not registered. Each date's
//     tree format version, 1, is in code (DistroTreeFormats).
//     No access grant and no trusted member is set, on any chain: grants are
//     given by message after the upgrade, and the trusted members are added
//     by MsgAddTrustedMembers on upgrade day. Their addresses are kept out
//     of this repository on purpose (the owner's decision, 2026-12-09).
//     Until they are added, the trusted group, enabled with no members,
//     approves no root; the handler logs so. The handler then reads
//     the params back and refuses the upgrade unless they are exactly those,
//     overrides included, with the bond set (checkDistroParamsStored), and
//     refuses unless the
//     stored trusted members are none (checkDistroTrustedMembersStored);
//  9. sets the distro entry of the version map to the version the app's
//     distro module reports, 3 (distroConsensusVersionOffset; the removed
//     module was at 2, so the stored version goes up), so RunMigrations
//     runs nothing for the module;
//  10. runs the module migrations: x/network 2 -> 3 rewrites its settings
//     without max_gasless_gas, max_gasless_msgs and max_gasless_tx_bytes
//     (fields 8 to 10), the limits on a zero-fee tx now being the
//     fee-exemption gate's code (feeexempt.go: mainnet's 700,000 gas and
//     50,000 bytes carry over as FeeExemptMaxGas and FeeExemptMaxTxBytes,
//     and the old cap of 10 msgs per tx is replaced by per-type
//     quantities); x/license 2 -> 3 adds license vote settings and holder
//     vote weights (none on a version 2 store) and 3 -> 4 adds license
//     holds (none on a version 3 store);
//  11. sets the tsc.node.nano license type's hold period to 90 days
//     (setNanoHoldPeriod, DistroNanoHoldDays), so every Nano license issued
//     after the upgrade is issued on hold under its start_date plus 90 days;
//  12. puts every active tsc.node.nano license not yet held on hold, under
//     its start_date plus 90 days, the day a license issued now would be
//     held under, which may be in the future (holdNanoLicenses);
//  13. sets the license vote weights (setDistroLicenseVoteWeights), which the
//     distro module's license voter group reads; the group is disabled at
//     launch, and the weights are set so it can be enabled later by a params
//     change, without another upgrade.
//
// The store keys are unchanged (distro keeps its key), so there are no
// store upgrades.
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
	oldStartDay, err := distroOldStartDay(ctx.ChainID())
	if err != nil {
		return nil, err
	}
	if err := checkRemovedDistroParams(old, oldStartDay); err != nil {
		return nil, err
	}
	if err := checkDistroFirstDay(ctx.ChainID(), app.distroFirstDay, ctx.BlockTime()); err != nil {
		return nil, err
	}
	if err := checkDistroFirstDayCovered(app.distroFirstDay); err != nil {
		return nil, err
	}
	local, err := distroUpgradeLocalValues(ctx.ChainID(), app.distroFirstDay, ctx.BlockTime(), ctx.BlockHeight())
	if err != nil {
		return nil, err
	}
	if distroNetworkOf(ctx.ChainID()) != nil && (DistroLocalSnapshotHeights != "" || DistroLocalParams != "" || DistroLocalSupply != "") {
		ctx.Logger().Info("Ignoring DistroLocalSnapshotHeights, DistroLocalParams and DistroLocalSupply: they apply only to a chain not in distroNetworks",
			"chain_id", ctx.ChainID())
	}
	if err := app.checkDistroSupplyConfig(ctx.ChainID()); err != nil {
		return nil, err
	}
	owner, err := app.distroOwner(ctx)
	if err != nil {
		return nil, err
	}

	if err := app.ensureDistroModuleAccount(ctx); err != nil {
		return nil, err
	}
	if err := app.mintRemovedDistroRemainder(ctx, old, app.distroFirstDay); err != nil {
		return nil, err
	}
	emittedBefore := app.BankKeeper.GetSupply(ctx, DistroRewardDenom).Amount

	gs, err := app.distroUpgradeGenesis(ctx, emittedBefore, owner, local)
	if err != nil {
		return nil, err
	}
	if err := app.DistroKeeper.ReplaceEarlierModule(ctx, gs); err != nil {
		return nil, fmt.Errorf("replace the distro module: %w", err)
	}
	if err := app.checkDistroParamsStored(ctx, owner, local.params); err != nil {
		return nil, err
	}
	if err := app.checkDistroTrustedMembersStored(ctx); err != nil {
		return nil, err
	}
	distroVersion := app.ModuleManager.GetVersionMap()[distrotypes.ModuleName]
	supplyCfg := app.DistroKeeper.GetConfig().Supply
	ctx.Logger().Info("Replaced the distro module",
		"first_date", distrotypes.DateFromDay(app.distroFirstDay), "emitted_before", emittedBefore.String(), "owner", owner,
		"previous_version", fromVM[distrotypes.ModuleName], "version", distroVersion,
		"algorithm_version", DistroAlgorithmVersion, "algorithm_effective_date", DistroAlgorithmVersionEffectiveDate,
		"supply_check", supplyCfg.Check, "supply_base", supplyCfg.Base.String())
	if len(local.snapshots) > 0 {
		ctx.Logger().Info("Recorded the snapshots of the distro dates before the upgrade day; this block opens them for voting",
			"from", distrotypes.DateFromDay(local.snapshots[0].Day), "through", distrotypes.DateFromDay(local.snapshots[len(local.snapshots)-1].Day),
			"dates", len(local.snapshots), "first_height", local.snapshots[0].Height, "last_height", local.snapshots[len(local.snapshots)-1].Height)
	}
	if len(local.params) > 0 {
		ctx.Logger().Info("Set the distro params with this build's timing overrides", "overrides", local.params.String())
	}
	ctx.Logger().Info("The distro trusted voter group is enabled with no members: no root can be approved "+
		"until the trusted members are added by MsgAddTrustedMembers",
		"trusted_threshold", gs.Params.Voting.Groups.Trusted.Threshold.String(),
		"validator_threshold", gs.Params.Voting.Groups.Validator.Threshold.String())

	// The new module's state is in place at the version the app's module
	// reports, 3 (distroConsensusVersionOffset), so RunMigrations must run
	// nothing for it. This line is load-bearing: with a target above 1 and
	// another stored version (the removed module's 2), the SDK's
	// runModuleMigrations looks for registered migrations from 2 and fails
	// the upgrade with "no migrations found" when there are none. With from
	// equal to the target it runs nothing and stores the target.
	fromVM[distrotypes.ModuleName] = distroVersion

	vm, err := app.ModuleManager.RunMigrations(ctx, app.Configurator(), fromVM)
	if err != nil {
		return nil, err
	}

	// x/license is at version 4 now, with holds and hold periods.
	if err := app.setNanoHoldPeriod(ctx); err != nil {
		return nil, err
	}
	if err := app.holdNanoLicenses(ctx); err != nil {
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
// write as cycles of DistroCycleYears (4) calendar years.
const removedDistroMonthsInHalvingPeriod = 48

// checkRemovedDistroParams refuses a chain whose removed distro module ran
// another schedule than the one expected: its start date must be
// expectedStartDay (the network's, distroOldStartDay), its halving period 48
// months and its denom DistroRewardDenom. Anything else means this binary is
// on a chain it was not written for. The remainder the handler mints is
// TSC's schedule total less the supply, and it is refused where that total
// is above the limit these params give (mintRemovedDistroRemainder).
func checkRemovedDistroParams(p legacydistro.Params, expectedStartDay uint32) error {
	day, err := distrotypes.DayFromDate(p.DistributionStartDate)
	if err != nil {
		return fmt.Errorf("the removed distro module's distribution_start_date %q: %w", p.DistributionStartDate, err)
	}
	if day != expectedStartDay {
		return fmt.Errorf("the removed distro module's distribution_start_date is %s; on this chain it must be %s",
			p.DistributionStartDate, distrotypes.DateFromDay(expectedStartDay))
	}
	if p.MonthsInHalvingPeriod != removedDistroMonthsInHalvingPeriod {
		return fmt.Errorf("the removed distro module's months_in_halving_period is %d; TSC's limit rules halve every %d months (%d calendar years)",
			p.MonthsInHalvingPeriod, removedDistroMonthsInHalvingPeriod, DistroCycleYears)
	}
	if p.Denom != DistroRewardDenom {
		return fmt.Errorf("the removed distro module's denom is %q; TSC's distro module pays %q", p.Denom, DistroRewardDenom)
	}
	return nil
}

// EventTypeV4_3RemainderMint is the event the v4.3 upgrade emits when it
// mints the rest of TSC's schedule before the first date.
const EventTypeV4_3RemainderMint = "v4_3_distro_remainder_mint"

// mintRemovedDistroRemainder mints what TSC's schedule still allows through
// the day before firstDay, so every date before the new module's first is
// paid at the upgrade, and the new module pays every date from the first:
// the schedule's total through firstDay-1, ScheduledEmissionThrough of
// DistroLimitRules (every day's amount from 2025-03-29, each truncated to
// its date's precision), less the supply of the denom now, the basis
// v4.2.0's MsgMint checked its limit against. It is the same total the
// distro module checks claims against (its schedule check, and the supply
// check where it is on), so the supply after the mint and the module's
// schedule start from one figure (the TSC design's Technical reference,
// section 5). The coins move as MsgMint moved them: minted to the distro
// module account, then sent to the params' receiving_address.
//
// It mints no more than the removed module's own schedule allowed: its
// limit through the same day (legacydistro.TotalDistributableThrough,
// v4.2.0's figure from the stored params, which checkRemovedDistroParams
// has already checked are the schedule's) is worked out too, and a positive
// remainder is refused while the schedule's total is above it. On mainnet's
// params it is never above: each day's amount is truncated to 8 decimal
// places, so the total runs a little below the old pro-rata figure. The old
// supply cap needs no check of its own: neither total exceeds it.
//
// A remainder of zero or less mints nothing and logs the excess (a chain
// already minted to, or past, the total: testnet is past it, and so is a
// chain whose MsgMint ran on the upgrade day when the first date is that
// day). A positive remainder with a receiving address that is missing, not
// a valid address or blocked from receiving funds fails the upgrade.
func (app *ChainApp) mintRemovedDistroRemainder(ctx sdk.Context, old legacydistro.Params, firstDay uint32) error {
	throughDay := firstDay - 1
	through := distrotypes.DateFromDay(throughDay)
	limit, err := DistroLimitRules.ScheduledEmissionThrough(ctx, throughDay)
	if err != nil {
		return fmt.Errorf("TSC's schedule total through %s: %w", through, err)
	}
	oldLimit, err := legacydistro.TotalDistributableThrough(old, throughDay)
	if err != nil {
		return fmt.Errorf("the removed distro module's limit through %s: %w", through, err)
	}
	supply := app.BankKeeper.GetSupply(ctx, old.Denom).Amount
	remainder := limit.Sub(supply)
	if !remainder.IsPositive() {
		ctx.Logger().Info("Minted nothing for the schedule before the first date: the supply is at or above the schedule's total",
			"through_date", through, "schedule_total", limit.String(), "supply", supply.String(),
			"excess", remainder.Neg().String(), "removed_module_limit", oldLimit.String())
		return nil
	}
	if limit.GT(oldLimit) {
		return fmt.Errorf("cannot mint the remainder of %s%s through %s: TSC's schedule total through that day, %s, is above the removed distro module's own limit, %s, by %s; minting more than the old schedule allowed needs a decision",
			remainder, old.Denom, through, limit, oldLimit, limit.Sub(oldLimit))
	}
	if old.ReceivingAddress == "" {
		return fmt.Errorf("cannot mint the removed distro module's remainder of %s%s through %s: its receiving_address is not set", remainder, old.Denom, through)
	}
	recv, err := sdk.AccAddressFromBech32(old.ReceivingAddress)
	if err != nil {
		return fmt.Errorf("cannot mint the removed distro module's remainder of %s%s through %s: its receiving_address %q is not a valid address: %w", remainder, old.Denom, through, old.ReceivingAddress, err)
	}
	if app.BankKeeper.BlockedAddr(recv) {
		return fmt.Errorf("cannot mint the removed distro module's remainder of %s%s through %s: its receiving_address %s is not allowed to receive funds", remainder, old.Denom, through, old.ReceivingAddress)
	}
	coins := sdk.NewCoins(sdk.NewCoin(old.Denom, remainder))
	if err := app.BankKeeper.MintCoins(ctx, distrotypes.ModuleName, coins); err != nil {
		return fmt.Errorf("mint the removed distro module's remainder: %w", err)
	}
	if err := app.BankKeeper.SendCoinsFromModuleToAccount(ctx, distrotypes.ModuleName, recv, coins); err != nil {
		return fmt.Errorf("send the removed distro module's remainder to %s: %w", old.ReceivingAddress, err)
	}
	ctx.EventManager().EmitEvent(sdk.NewEvent(EventTypeV4_3RemainderMint,
		sdk.NewAttribute(sdk.AttributeKeyAmount, coins.String()),
		sdk.NewAttribute("receiving_address", old.ReceivingAddress),
		sdk.NewAttribute("through_date", through),
	))
	ctx.Logger().Info("Minted the rest of the removed distro module's schedule",
		"amount", coins.String(), "receiving_address", old.ReceivingAddress, "through_date", through,
		"schedule_total", limit.String(), "supply_before", supply.String(),
		"removed_module_limit", oldLimit.String(), "below_removed_module_limit_by", oldLimit.Sub(limit).String())
	return nil
}

// checkDistroFirstDayCovered refuses a first date before 2026-07-04
// (DistroAlgorithmVersionEffectiveDay): the genesis registers algorithm
// version 2 alone, in effect from that day, so a type starting earlier would
// have dates no version covers, which the module refuses at genesis. The
// check runs before the handler changes any state, and says which value to
// change. Mainnet's first date (2027-01-01) passes; a chain outside the
// network table whose first date (DistroLocalFirstDate, else its genesis
// day) is earlier, for example a chain begun on v4.2 before 2026-07-04
// without DistroLocalFirstDate, is refused.
func checkDistroFirstDayCovered(firstDay uint32) error {
	if firstDay < DistroAlgorithmVersionEffectiveDay {
		return fmt.Errorf("the distro first date is %s, before %s, the day algorithm version %d takes effect, the only version the v4.3 genesis registers: a first date must be on or after %s (for a chain not in distroNetworks, set DistroLocalFirstDate, DISTRO_LOCAL_FIRST_DATE)",
			distrotypes.DateFromDay(firstDay), DistroAlgorithmVersionEffectiveDate, DistroAlgorithmVersion, DistroAlgorithmVersionEffectiveDate)
	}
	return nil
}

// checkDistroSupplyConfig refuses the upgrade unless the distro keeper was
// built with the supply check of chainID (distroSupplyFor): the app builds
// its config from the chain ID it resolved at start-up, and the upgrade
// block's chain must be that one. The check runs before any state changes.
func (app *ChainApp) checkDistroSupplyConfig(chainID string) error {
	want, err := distroSupplyFor(chainID)
	if err != nil {
		return err
	}
	got := app.DistroKeeper.GetConfig().Supply
	if got.Check != want.Check || got.Base.IsNil() || !got.Base.Equal(want.Base) {
		return fmt.Errorf("the app was built with the distro supply check %v and base %s, but chain %s has check %v and base %s",
			got.Check, got.Base, chainID, want.Check, want.Base)
	}
	return nil
}

// distroOwner is the distro module's owner on this chain: the network's
// entry in distroNetworks, which must be set, or, for a chain not in the
// table, the x/license module's owner as stored (empty if it has none).
func (app *ChainApp) distroOwner(ctx sdk.Context) (string, error) {
	if n := distroNetworkOf(ctx.ChainID()); n != nil {
		if n.owner == "" {
			return "", fmt.Errorf("the distro module owner of %s (chain %s) is not set in this build: set it in distroNetworks (app/distro_first_dates.go)", n.name, ctx.ChainID())
		}
		return n.owner, nil
	}
	lp, err := app.LicenseKeeper.GetParams(ctx)
	if err != nil {
		return "", fmt.Errorf("read the license module's owner: %w", err)
	}
	return lp.Owner, nil
}

// setNanoHoldPeriod sets the tsc.node.nano license type's hold period to
// DistroNanoHoldDays (90) through x/license's SetLicenseTypeHoldDays, so
// every Nano license issued after the upgrade is issued on hold under its
// start_date plus 90 days, the available_date its rewards carry. It reads
// the type back and refuses the upgrade unless the period is stored. It runs
// after x/license's own migrations and before holdNanoLicenses, which dates
// the existing licenses by it. A chain without the type fails the upgrade.
func (app *ChainApp) setNanoHoldPeriod(ctx sdk.Context) error {
	if err := app.LicenseKeeper.SetLicenseTypeHoldDays(ctx, DistroNanoLicenseType, DistroNanoHoldDays); err != nil {
		return fmt.Errorf("set the %s hold period to %d days: %w", DistroNanoLicenseType, DistroNanoHoldDays, err)
	}
	lt, found, err := app.LicenseKeeper.GetLicenseType(ctx, DistroNanoLicenseType)
	if err != nil {
		return fmt.Errorf("read the %s license type back: %w", DistroNanoLicenseType, err)
	}
	if !found || lt.HoldDays != DistroNanoHoldDays {
		return fmt.Errorf("the %s license type's hold period reads %d days after it was set to %d", DistroNanoLicenseType, lt.HoldDays, DistroNanoHoldDays)
	}
	ctx.Logger().Info("Set the "+DistroNanoLicenseType+" hold period", "hold_days", DistroNanoHoldDays)
	return nil
}

// holdNanoLicenses puts every active tsc.node.nano license not yet held on
// hold, through x/license's HoldExistingLicense, under the day
// HoldDayForStart gives: its start_date plus the type's hold period (90
// days, setNanoHoldPeriod), as if it were issued now, and the available_date
// every reward of the license carries. The day may be in the future; the
// hold then cannot be released before it. Licenses of one holder with one
// start date share one hold. Revoked licenses and licenses already held are
// skipped. A hold is released only by MsgReleaseLicenseHold, on or after its
// day; the chain never ends one.
//
// A license whose start_date gives no hold day is still held, so that no
// Nano license is left unheld, and the upgrade does not stop on a date
// problem in stored data; each such license is logged, and the totals are
// in the summary line:
//   - a start_date that is not a usable date (empty, not a canonical
//     YYYY-MM-DD, or before 1970-01-01, which x/license's issue checks have
//     not always refused) is held on the upgrade day: no start + 90 exists,
//     and a pre-1970 one would be long past;
//   - a start_date whose day plus 90 is after 9999-12-31 (a start_date from
//     9999-10-03 on) is held on 9999-12-31, the last day a hold can have,
//     the nearest day not before start + 90.
//
// Either way no reward can be claimed against such a hold before someone
// granted hold.release releases it, and a reward is claimable only when its
// available_date is the hold's day.
//
// Any other refusal fails the upgrade: an unknown license type or one with
// no hold period, a stored holder that is not canonical, and a hold for the
// license's (holder, day) that is already released (ErrHoldAlreadyReleased).
// Holding changes no license count and no vote weight.
func (app *ChainApp) holdNanoLicenses(ctx sdk.Context) error {
	licenses, err := app.LicenseKeeper.LicensesOfType(ctx, DistroNanoLicenseType)
	if err != nil {
		return fmt.Errorf("hold the %s licenses: %w", DistroNanoLicenseType, err)
	}
	today, err := licensetypes.HoldDayOf(ctx.BlockTime())
	if err != nil {
		return fmt.Errorf("hold the %s licenses: %w", DistroNanoLicenseType, err)
	}
	type holdKey struct {
		holder string
		day    uint32
	}
	holds := map[holdKey]struct{}{}
	held, revoked, alreadyHeld, future, onUpgradeDay, onLastDay := 0, 0, 0, 0, 0, 0
	for _, l := range licenses {
		switch {
		case l.Status != licensetypes.StatusActive:
			revoked++
			continue
		case l.HoldDay != 0:
			alreadyHeld++
			continue
		}
		day, err := app.LicenseKeeper.HoldDayForStart(ctx, DistroNanoLicenseType, l.StartDate)
		if err != nil {
			if !errors.Is(err, licensetypes.ErrInvalidHoldDate) {
				return fmt.Errorf("hold %s license %d (start_date %q): %w", DistroNanoLicenseType, l.Id, l.StartDate, err)
			}
			if _, startErr := licensetypes.HoldDayFromDate(l.StartDate); startErr == nil {
				// A usable start_date whose day plus the period is after
				// MaxHoldDay.
				day = licensetypes.MaxHoldDay
				onLastDay++
				ctx.Logger().Info("Holding a license on the last day a hold can have: its start_date plus the hold period is after it",
					"license_id", l.Id, "start_date", l.StartDate, "hold_date", licensetypes.HoldDate(day), "reason", err.Error())
			} else {
				day = today
				onUpgradeDay++
				ctx.Logger().Info("Holding a license on the upgrade day: its start_date is not a usable date",
					"license_id", l.Id, "start_date", l.StartDate, "hold_date", licensetypes.HoldDate(day), "reason", err.Error())
			}
		}
		if day > today {
			future++
		}
		if err := app.LicenseKeeper.HoldExistingLicense(ctx, l.Id, day); err != nil {
			return fmt.Errorf("hold %s license %d (start_date %q) on %s: %w", DistroNanoLicenseType, l.Id, l.StartDate, licensetypes.HoldDate(day), err)
		}
		held++
		holds[holdKey{l.Holder, day}] = struct{}{}
	}
	ctx.Logger().Info("Held the existing "+DistroNanoLicenseType+" licenses",
		"licenses_held", held, "holds", len(holds), "held_after_the_upgrade_day", future,
		"held_on_the_upgrade_day_for_an_unusable_start_date", onUpgradeDay, "held_on_9999_12_31", onLastDay,
		"revoked_skipped", revoked, "already_held_skipped", alreadyHeld)
	return nil
}

// ensureDistroModuleAccount makes the account stored at the distro module
// address a module account named distro with the permissions the new module
// needs (distrotypes.ModuleAccountPermissions(true): Minter, which claims
// need, and Burner, for a BURN slash destination). An account that already
// is one is left as it is. Otherwise the stored account is rewritten as that
// module account with the same account number and sequence; the balance is
// the bank module's and does not move. With no account stored, the module
// account is created with these permissions (and the next account number),
// so no ordinary account can be planted at the address afterwards: one there
// would make claims and challenges fail.
func (app *ChainApp) ensureDistroModuleAccount(ctx sdk.Context) error {
	addr := authtypes.NewModuleAddress(distrotypes.ModuleName)
	perms := distrotypes.ModuleAccountPermissions(true)
	acc := app.AccountKeeper.GetAccount(ctx, addr)
	if acc == nil {
		macc := authtypes.NewEmptyModuleAccount(distrotypes.ModuleName, perms...)
		app.AccountKeeper.SetAccount(ctx, app.AccountKeeper.NewAccount(ctx, macc))
		ctx.Logger().Info("Created the distro module account with the distro module's permissions",
			"address", addr.String(), "permissions", perms)
		return nil
	}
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
// owner (distroOwner) as the module owner, local's timing overrides and
// snapshots (none on a network in distroNetworks), no trusted member and no
// access grant. The upgrade grants no distro action: the owner gives grants by
// MsgGrantAccess after it (the owner's decision of 2026-12-09). The trusted
// members are added by MsgAddTrustedMembers on upgrade day; their
// addresses are deliberately kept out of this repository (the owner's
// decision, 2026-12-09). The params, the voter groups and the challenge
// bond among them, are DistroParams.
func (app *ChainApp) distroUpgradeGenesis(_ sdk.Context, emittedBefore math.Int, owner string, local distroUpgradeLocal) (*distrotypes.GenesisState, error) {
	gs := DistroGenesis(emittedBefore)
	gs.Params.Owner = owner
	local.params.apply(&gs.Params)
	gs.Snapshots = local.snapshots
	gs.TrustedMembers = []string{}
	gs.Grants = nil
	return gs, nil
}

// checkDistroTrustedMembersStored reads the trusted voter group's members
// the v4.3 upgrade stored and refuses the upgrade unless there are none: no
// trusted address is compiled in, and the members are added by message
// after the upgrade.
func (app *ChainApp) checkDistroTrustedMembersStored(ctx sdk.Context) error {
	var got []string
	if err := app.DistroKeeper.TrustedMembers.Walk(ctx, nil, func(m string) (bool, error) {
		got = append(got, m)
		return false, nil
	}); err != nil {
		return fmt.Errorf("read the stored distro trusted members: %w", err)
	}
	if len(got) != 0 {
		return fmt.Errorf("the stored distro trusted members are %v, want none: they are added by message after the upgrade", got)
	}
	return nil
}

// checkDistroParamsStored reads the distro params the v4.3 upgrade stored and
// refuses them unless they are exactly DistroParams with owner as the owner,
// overrides applied (none on a network in distroNetworks) and the challenge
// bond set: a later change that left a param unset or
// other than TSC's (a module default moving, a genesis value overwritten)
// fails the upgrade rather than start the module with it.
func (app *ChainApp) checkDistroParamsStored(ctx sdk.Context, owner string, overrides distroParamOverrides) error {
	got, err := app.DistroKeeper.GetParams(ctx)
	if err != nil {
		return fmt.Errorf("read the stored distro params: %w", err)
	}
	if got.ChallengeBondUnset() {
		return fmt.Errorf("the stored distro params have no challenge bond; it must be %s", DistroChallengeBond())
	}
	want := DistroParams()
	want.Owner = owner
	overrides.apply(&want)
	gotBz, err := got.Marshal()
	if err != nil {
		return fmt.Errorf("encode the stored distro params: %w", err)
	}
	wantBz, err := want.Marshal()
	if err != nil {
		return fmt.Errorf("encode TSC's distro params: %w", err)
	}
	if !bytes.Equal(gotBz, wantBz) {
		return fmt.Errorf("the stored distro params are not TSC's: stored %s, want %s", got.String(), want.String())
	}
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
// license keeper. The license voter group is disabled at launch
// (DistroParams), so no tally reads them yet; they are set anyway so the
// owner can enable the group later by a params change, without another
// upgrade to build the weights. The keeper checks that each weighted
// license type exists and recomputes every holder's weight and the capped
// total from the license counts. A chain missing one of the types is not the network the weights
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
