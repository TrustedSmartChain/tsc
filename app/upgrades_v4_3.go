package app

import (
	"bytes"
	"context"
	"fmt"
	"slices"

	"cosmossdk.io/collections"
	upgradetypes "cosmossdk.io/x/upgrade/types"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"

	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"

	"github.com/TrustedSmartChain/tsc/v4/app/legacydistro"
	tscdistrotypes "github.com/TrustedSmartChain/tsc/v4/x/tscdistro/types"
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
	// Node software in the field reads max_gasless_gas and max_gasless_msgs
	// from x/network's settings, which this upgrade removes, and declares
	// max_gasless_gas as the gas of every zero-fee tx. This binary keeps it
	// working: the Params query still returns 700,000 and 10 from code, and
	// the fee-exemption gate lets a zero-fee tx of only the messages that
	// software sends declare up to 700,000 (FeeExemptLegacyGas,
	// feeexempt.go). A later release removes that exception, once node
	// software that declares gas at or under each tx's own limit is rolled
	// out.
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
//     2025-03-29 on mainnet and on every chain outside the table), a
//     months_in_halving_period other than 48 (emission's cycles of four
//     calendar years) or a denom
//     other than DistroRewardDenom;
//  2. checks the chain's distro first date (checkDistroFirstDay): for a
//     network in distroNetworks, set and the upgrade day or later. It is
//     the day TSC's algorithm 2 takes effect in code (DistroAlgorithms), so
//     both types start on it. A chain not in the table may have a
//     first date before the upgrade day; it
//     then needs one snapshot height for each date from the first date
//     through the day before the upgrade day, from the build-time
//     DistroLocalSnapshotHeights, which are checked here
//     (distroUpgradeLocalValues), along with the build-time timing
//     overrides DistroLocalParams. Build-time values never apply to a
//     network in the table;
//  3. resolves the distro module owner (distroOwner): the network's entry,
//     which must be set (a network with no owner refuses), or
//     x/license's owner on a chain not in the table;
//  4. makes the stored distro module account a module account named distro
//     with only the Minter permission, keeping its account number, sequence
//     and balance, where it is not exactly that already: mainnet's has
//     Minter and Burner from the removed module, and the Burner permission
//     is taken away, as the new module burns nothing from it (challenge
//     bonds are held in distro_bonds) (ensureDistroModuleAccount); where no
//     account is stored, step 5's mint or step 6's genesis creates the
//     module account with Minter;
//  5. mints the rest of TSC's schedule through the day before the first
//     date (mintRemovedDistroRemainder): the schedule's total through that
//     day, AllocationThroughDay of DistroLimitRules, the total the
//     module's supply check and its other claim checks use, less the supply,
//     if positive, to the removed module's receiving address. It refuses to
//     mint where that total is above what the removed module's own schedule
//     allowed through the same day;
//  6. replaces the removed module with the new one (ReplaceEarlierModule):
//     every key of the distro store is deleted and the module's genesis runs
//     with distroUpgradeGenesis, which TSC's types and limit rules must
//     accept, or the upgrade fails. The genesis carries the snapshots of
//     step 2, if any: the module then has those dates ended, and this
//     block's BeginBlock creates every one of them and opens it for voting,
//     its first tally time set from the voting period in force. Every
//     distro param is set: DistroParams (a challenge bond of 100 TSC,
//     DistroChallengeBondTSC; slashed bonds to the community pool; the
//     voting agent limits, a voting period of 4 hours, a challenge period of
//     48 hours and a minimum challenge window of 72 hours), with step 2's
//     timing overrides on a chain not in the table, and the network's
//     owner. The
//     genesis holds no algorithm and no supply cap: algorithm 2, effective
//     from the first date, with its distribution and reward types, is in
//     TSC's code (DistroAlgorithms), and so is the maximum supply,
//     21,000,000 TSC (DistroMaxSupply). Each date's tree format version, 1,
//     is in code (DistroTreeFormats). The voter groups, their thresholds,
//     the license weights and the per-holder cap are not params but TSC's
//     coded config (DistroVoterGroups).
//     No access grant and no trusted operator is set, on any chain: grants
//     are given by message after the upgrade, TSC's own actions
//     tsc.rewards.nano.release, tsc.rewards.wallet.hold and
//     tsc.rewards.wallet.release among them, and the trusted operators are
//     added by MsgAddTrustedOperators on upgrade day. Their addresses are
//     kept out of this repository on purpose (the owner's decision,
//     2026-12-09). Until they are added, the trusted operator group, enabled
//     with no operators, approves no root; the handler logs so. The
//     module's genesis also sets up the challenge bond account, distro_bonds,
//     with the Burner permission: it stores the account where none is
//     stored, and turns an ordinary account someone created by sending coins
//     to its address into it, keeping the coins. ReplaceEarlierModule ends
//     with the module's audit (UpgradeAudit), and keeps nothing if it finds
//     a problem. The handler then reads the params back and refuses the
//     upgrade unless they are exactly those, overrides and the bond included
//     (checkDistroParamsStored), and refuses unless the stored trusted
//     operators are none (checkDistroTrustedOperatorsStored). Nothing after
//     ReplaceEarlierModule changes the distro module's state, so the audit
//     need not run again;
//  7. sets the distro entry of the version map to the version the app's
//     distro module reports, 3 (distroConsensusVersionOffset; the removed
//     module was at 2, so the stored version goes up), so RunMigrations
//     runs nothing for the module;
//  8. runs the module migrations: x/network 2 -> 3 rewrites its settings
//     without max_gasless_gas, max_gasless_msgs and max_gasless_tx_bytes
//     (fields 8 to 10), the limits on a zero-fee tx now being the
//     fee-exemption gate's code (feeexempt.go: mainnet's 700,000 gas and
//     50,000 bytes carry over as FeeExemptMaxGas and FeeExemptMaxTxBytes,
//     and the old cap of 10 msgs per tx is replaced by per-type
//     quantities). The Params query still returns 700,000 and 10 in the
//     deprecated fields 8 and 9, from code and never stored, for node
//     software that reads them (FeeExemptLegacyGas, FeeExemptLegacyMsgs).
//     x/license stays at version 2, the version mainnet runs,
//     so nothing of it is migrated and no license is changed. The new
//     tscdistro module, which is not in the version map, is initialised
//     with its default genesis, no Nano reward release and no wallet hold,
//     in its own store; the handler then refuses the upgrade unless that
//     store holds nothing (checkTSCDistroStoreEmpty).
//
// The distro module keeps its store key. v4.3 adds one store, tscdistro,
// the store of TSC's own module (v4_3StoreUpgrades, upgrades.go). The
// store loader adds it when the node loads the last commit before the
// upgrade block, so it exists, empty, before this handler runs, and so
// before the module's genesis and the check in step 8. The distro module's
// transient store, transient_distro, is not a committed store, so it needs
// no store change: it is mounted with the app's transient stores.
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
	local, err := distroUpgradeLocalValues(ctx.ChainID(), app.distroFirstDay, ctx.BlockTime(), ctx.BlockHeight())
	if err != nil {
		return nil, err
	}
	if distroNetworkOf(ctx.ChainID()) != nil && (DistroLocalSnapshotHeights != "" || DistroLocalParams != "") {
		ctx.Logger().Info("Ignoring DistroLocalSnapshotHeights and DistroLocalParams: they apply only to a chain not in distroNetworks",
			"chain_id", ctx.ChainID())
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

	if err := app.DistroKeeper.ReplaceEarlierModule(ctx, distroUpgradeGenesis(owner, local)); err != nil {
		return nil, fmt.Errorf("replace the distro module: %w", err)
	}
	if err := app.checkDistroParamsStored(ctx, owner, local.params); err != nil {
		return nil, err
	}
	if err := app.checkDistroTrustedOperatorsStored(ctx); err != nil {
		return nil, err
	}
	distroVersion := app.ModuleManager.GetVersionMap()[distrotypes.ModuleName]
	supplyCfg := app.DistroKeeper.GetConfig().Supply
	ctx.Logger().Info("Replaced the distro module",
		"first_date", distrotypes.DateFromDay(app.distroFirstDay), "owner", owner,
		"previous_version", fromVM[distrotypes.ModuleName], "version", distroVersion,
		"algorithm", DistroAlgorithm, "max_supply", supplyCfg.MaxSupply.String())
	if len(local.snapshots) > 0 {
		ctx.Logger().Info("Recorded the snapshots of the distro dates before the upgrade day; this block opens them for voting",
			"from", distrotypes.DateFromDay(local.snapshots[0].Day), "through", distrotypes.DateFromDay(local.snapshots[len(local.snapshots)-1].Day),
			"dates", len(local.snapshots), "first_height", local.snapshots[0].Height, "last_height", local.snapshots[len(local.snapshots)-1].Height)
	}
	if len(local.params) > 0 {
		ctx.Logger().Info("Set the distro params with this build's timing overrides", "overrides", local.params.String())
	}
	groups := app.DistroKeeper.GetConfig().Voting.Groups
	ctx.Logger().Info("The distro trusted operator voter group is enabled with no operators: no root can be approved "+
		"until the trusted operators are added by MsgAddTrustedOperators",
		"trusted_operator_threshold", groups.TrustedOperator.Threshold.String(),
		"validator_threshold", groups.Validator.Threshold.String())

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
	if err := app.checkTSCDistroStoreEmpty(ctx); err != nil {
		return nil, err
	}
	return vm, nil
}

// checkTSCDistroStoreEmpty refuses the upgrade unless the tscdistro store
// holds no key at all after the module's genesis: the v4.3 upgrade starts
// x/tscdistro with no Nano reward release and no wallet hold, in its new
// store (the TSC design's Technical reference, sections 7 and 10). It
// counts the releases and the wallet holds for the error, and refuses any
// other key too.
func (app *ChainApp) checkTSCDistroStoreEmpty(ctx sdk.Context) error {
	releases, holds := 0, 0
	if err := app.TSCDistroKeeper.Releases.Walk(ctx, nil, func(_ collections.Pair[sdk.AccAddress, string], _ tscdistrotypes.NanoRewardRelease) (bool, error) {
		releases++
		return false, nil
	}); err != nil {
		return fmt.Errorf("read the stored Nano reward releases: %w", err)
	}
	if err := app.TSCDistroKeeper.WalletHolds.Walk(ctx, nil, func(_ sdk.AccAddress, _ tscdistrotypes.WalletHold) (bool, error) {
		holds++
		return false, nil
	}); err != nil {
		return fmt.Errorf("read the stored wallet holds: %w", err)
	}
	if releases != 0 || holds != 0 {
		return fmt.Errorf("%d Nano reward releases and %d wallet holds are stored after the upgrade, want none", releases, holds)
	}
	it := ctx.KVStore(app.GetKey(tscdistrotypes.StoreKey)).Iterator(nil, nil)
	defer it.Close()
	if it.Valid() {
		return fmt.Errorf("the tscdistro store holds key %x after the upgrade, want none", it.Key())
	}
	return nil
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
// the schedule DistroLimitRules continues: 48 months, which emission writes
// as cycles of four calendar years from 2025-03-29.
const removedDistroMonthsInHalvingPeriod uint64 = 48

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
			p.MonthsInHalvingPeriod, removedDistroMonthsInHalvingPeriod, removedDistroMonthsInHalvingPeriod/12)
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
// the schedule's total through firstDay-1, AllocationThroughDay of
// DistroLimitRules (every day's amount from 2025-03-29, each truncated to
// its date's precision), less the supply of the denom now, the basis
// v4.2.0's MsgMint checked its limit against. It is the same total the
// distro module checks claims against (its schedule check and its supply
// check), so the supply after the mint and the module's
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
// maximum supply needs no check of its own: neither total exceeds it.
//
// A remainder of zero or less mints nothing and logs the excess (a chain
// already minted to, or past, the total: the testnet running today,
// tsc_8878788-4, is past it, and so is a chain whose MsgMint ran on the
// upgrade day when the first date is that day). A positive remainder with a
// receiving address that is missing, not a valid address or blocked from
// receiving funds fails the upgrade.
//
// After the upgrade the module's supply check refuses every paying claim
// that would leave the aTSC supply above the schedule's total through the
// day before the claim's block (ErrSupplyExceedsSchedule). On a chain whose
// supply is above the total through the day before the first date, claims
// therefore fail until the schedule's total, growing each day by the day's
// amount, has passed the supply plus what they pay; a claim paying nothing
// (every reward skipped or already paid) is not refused for it.
func (app *ChainApp) mintRemovedDistroRemainder(ctx sdk.Context, old legacydistro.Params, firstDay uint32) error {
	throughDay := firstDay - 1
	through := distrotypes.DateFromDay(throughDay)
	limit, err := DistroLimitRules.AllocationThroughDay(throughDay)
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

// ensureDistroModuleAccount makes the account stored at the distro module
// address a module account named distro with exactly the permissions the
// new module gives it (distrotypes.ModuleAccountPermissions: Minter, which
// claims need, and nothing else). The removed module's account has Minter
// and Burner; the new module burns nothing from distro, as challenge bonds
// are held, returned and slashed in their own account, distro_bonds (the
// TSC design's Technical reference, section 6), so Burner is taken away. An
// account that already is exactly that module account is left as it is.
// Otherwise the stored account is rewritten as that module account with the
// same address, account number and sequence; the balance is the bank
// module's and does not move. With no account stored, nothing is done here:
// the remainder mint and the module's genesis (ReplaceEarlierModule) each
// create the module account with these permissions (GetMaccPerms), so it is
// stored before the upgrade ends either way.
func (app *ChainApp) ensureDistroModuleAccount(ctx sdk.Context) error {
	addr := authtypes.NewModuleAddress(distrotypes.ModuleName)
	perms := distrotypes.ModuleAccountPermissions(true)[distrotypes.ModuleName]
	acc := app.AccountKeeper.GetAccount(ctx, addr)
	if acc == nil {
		return nil
	}
	if macc, ok := acc.(sdk.ModuleAccountI); ok && macc.GetName() == distrotypes.ModuleName &&
		slices.Equal(macc.GetPermissions(), perms) {
		return nil
	}
	var had []string
	if macc, ok := acc.(sdk.ModuleAccountI); ok {
		had = macc.GetPermissions()
	}
	base := authtypes.NewBaseAccount(addr, nil, acc.GetAccountNumber(), acc.GetSequence())
	app.AccountKeeper.SetAccount(ctx, authtypes.NewModuleAccount(base, distrotypes.ModuleName, perms...))
	ctx.Logger().Info("Rewrote the distro module account with the distro module's permissions",
		"address", addr.String(), "account_number", acc.GetAccountNumber(), "permissions", perms, "previous_permissions", had)
	return nil
}

// distroUpgradeGenesis is the genesis the v4.3 upgrade starts the distro
// module from: DistroGenesis, with no algorithm and no supply setting, with
// owner (distroOwner) as the module owner, local's timing overrides and
// snapshots (none on a network in distroNetworks), and, as DistroGenesis
// has them, no trusted operator and no access grant. The upgrade grants no distro action: the owner gives grants by
// MsgGrantAccess after it (the owner's decision of 2026-12-09). The trusted
// operators are added by MsgAddTrustedOperators on upgrade day; their
// addresses are deliberately kept out of this repository (the owner's
// decision, 2026-12-09). The params, the voter groups and the challenge
// bond among them, are DistroParams.
func distroUpgradeGenesis(owner string, local distroUpgradeLocal) *distrotypes.GenesisState {
	gs := DistroGenesis()
	gs.Params.Owner = owner
	local.params.apply(&gs.Params)
	gs.Snapshots = local.snapshots
	return gs
}

// checkDistroTrustedOperatorsStored reads the trusted operators the v4.3
// upgrade stored and refuses the upgrade unless there are none: no trusted
// operator address is compiled in, and the operators are added by message
// after the upgrade.
func (app *ChainApp) checkDistroTrustedOperatorsStored(ctx sdk.Context) error {
	var got []string
	if err := app.DistroKeeper.TrustedOperators.Walk(ctx, nil, func(m string) (bool, error) {
		got = append(got, m)
		return false, nil
	}); err != nil {
		return fmt.Errorf("read the stored distro trusted operators: %w", err)
	}
	if len(got) != 0 {
		return fmt.Errorf("the stored distro trusted operators are %v, want none: they are added by message after the upgrade", got)
	}
	return nil
}

// checkDistroParamsStored reads the distro params the v4.3 upgrade stored and
// refuses them unless they are exactly DistroParams with owner as the owner
// and overrides applied (none on a network in distroNetworks), the 100 TSC
// challenge bond included: a later change that left a param unset or
// other than TSC's (a module default moving, a genesis value overwritten)
// fails the upgrade rather than start the module with it.
func (app *ChainApp) checkDistroParamsStored(ctx sdk.Context, owner string, overrides distroParamOverrides) error {
	got, err := app.DistroKeeper.GetParams(ctx)
	if err != nil {
		return fmt.Errorf("read the stored distro params: %w", err)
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
