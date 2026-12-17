package app

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protowire"

	"cosmossdk.io/core/header"
	upgradetypes "cosmossdk.io/x/upgrade/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"

	license "github.com/nodelabs-sdk/nodelabs/x/license"
	licensetypes "github.com/nodelabs-sdk/nodelabs/x/license/types"
	network "github.com/nodelabs-sdk/nodelabs/x/network"
	networktypes "github.com/nodelabs-sdk/nodelabs/x/network/types"

	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"

	attestationtypes "github.com/TrustedSmartChain/tsc/v4/x/attestation/types"
	nanorewardstypes "github.com/TrustedSmartChain/tsc/v4/x/nanorewards/types"
)

// networkParamsWithGaslessCaps encodes kept as x/network version 1 and 2
// (nodelabs v0.3.1, which TSC ran through v4.2) stored its settings: fields
// 1 to 7, then the three caps on a zero-fee tx in fields 8 to 10
// (max_gasless_gas, max_gasless_msgs, max_gasless_tx_bytes), then field 11
// (the owner). Version 3 has no fields 8 to 10.
func networkParamsWithGaslessCaps(t *testing.T, kept networktypes.Params, gas, msgs, size uint64) []byte {
	t.Helper()
	head := kept
	head.Owner = ""
	bz, err := head.Marshal()
	require.NoError(t, err)
	for _, f := range []struct {
		num protowire.Number
		v   uint64
	}{{8, gas}, {9, msgs}, {10, size}} {
		bz = protowire.AppendTag(bz, f.num, protowire.VarintType)
		bz = protowire.AppendVarint(bz, f.v)
	}
	if kept.Owner != "" {
		bz = protowire.AppendTag(bz, 11, protowire.BytesType)
		bz = protowire.AppendString(bz, kept.Owner)
	}
	return bz
}

// setupV4_3 returns the gasless env reshaped into the state v4.3 starts from
// (what the v4.2 binary left on mainnet):
//   - x/network at version 2 with its settings carrying the three gasless
//     caps at values away from mainnet's (1,234,567 gas, 1 msg, 31,337
//     bytes) and a status limit away from its default;
//   - x/license at version 2, with TSC's two license types (tsc.node.trust
//     and tsc.node.nano) and holders of them;
//   - no nanorewards entry in the version map: the module is new in v4.3;
//   - the removed distro module at version 2: its store holds only its
//     params (removedDistroParams), at prefix 0;
//   - a non-zero supply of aTSC.
//
// The app is built with its distro types starting on v4_3FirstDate, the day
// after the upgrade block. It returns the network settings v4.3 must keep,
// and a context carrying HeaderInfo (the upgrade keeper records the done
// height from it, as BaseApp sets it in PreBlocker).
func setupV4_3(t *testing.T) (*gaslessEnv, sdk.Context, networktypes.Params) {
	t.Helper()
	return setupV4_3At(t, v4_3FirstDate, time.Time{})
}

// setupV4_3At is setupV4_3 with the app built for firstDate, and, unless
// upgradeTime is zero, the upgrade context's block time moved to
// upgradeTime.
func setupV4_3At(t *testing.T, firstDate string, upgradeTime time.Time) (*gaslessEnv, sdk.Context, networktypes.Params) {
	t.Helper()
	useDistroLocalFirstDate(t, firstDate)
	env := setupGaslessEnv(t)
	if !upgradeTime.IsZero() {
		env.ctx = env.ctx.WithBlockTime(upgradeTime)
	}
	ctx := env.ctx.WithHeaderInfo(header.Info{Height: env.ctx.BlockHeight(), Time: env.ctx.BlockTime()})
	chainApp := env.app

	kept, err := chainApp.NetworkKeeper.GetParams(ctx)
	require.NoError(t, err)
	kept.StatusDailyLimit = 23
	ctx.KVStore(chainApp.GetKey(networktypes.StoreKey)).Set(networktypes.ParamsPrefix, networkParamsWithGaslessCaps(t, kept, 1_234_567, 1, 31_337))

	seedV4_3Licenses(t, env, ctx)
	setRemovedDistroState(t, chainApp, ctx, removedDistroParams())
	require.True(t, chainApp.BankKeeper.GetSupply(ctx, BaseDenom).Amount.IsPositive())

	vm, err := chainApp.UpgradeKeeper.GetModuleVersionMap(ctx)
	require.NoError(t, err)
	vm[networktypes.ModuleName] = 2
	vm[licensetypes.ModuleName] = 2
	vm[distrotypes.ModuleName] = 2
	delete(vm, nanorewardstypes.ModuleName)
	require.NoError(t, chainApp.UpgradeKeeper.SetModuleVersionMap(ctx, vm))
	// SetModuleVersionMap only writes the entries it is given, so the
	// nanorewards entry InitChain stored is removed from the store itself.
	upgradeStore := ctx.KVStore(chainApp.GetKey(upgradetypes.StoreKey))
	upgradeStore.Delete(append([]byte{upgradetypes.VersionMapByte}, []byte(nanorewardstypes.ModuleName)...))

	return env, ctx, kept
}

func applyV4_3(t *testing.T, chainApp *ChainApp, ctx sdk.Context) {
	t.Helper()
	require.NoError(t, chainApp.UpgradeKeeper.ApplyUpgrade(ctx, upgradetypes.Plan{
		Name:   UpgradeNameV4_3,
		Height: ctx.BlockHeight(),
	}))
}

// v4.3 runs the module migrations (network 2 -> 3; license stays at 2): the
// network settings are rewritten without the three caps and otherwise kept,
// and the license params and counts are as they were. After it,
// zero-fee txs still work in real blocks (a status update and the node's
// largest attestation tx; both are admitted before the upgrade too, so they
// show the chain still works, not that the upgrade changed anything), and
// the gate's gas ceiling is enforced at exactly 700,000, the max_gasless_gas
// mainnet ran with.
func TestV4_3UpgradeMigratesNodelabsState(t *testing.T) {
	env, ctx, kept := setupV4_3(t)
	chainApp := env.app
	store := ctx.KVStore(chainApp.GetKey(networktypes.StoreKey))
	for _, field := range []protowire.Number{8, 9, 10} {
		require.True(t, hasProtoField(t, store.Get(networktypes.ParamsPrefix), field), "setup: field %d missing", field)
	}
	licenseParams, err := chainApp.LicenseKeeper.GetParams(ctx)
	require.NoError(t, err)
	trustCount, err := chainApp.LicenseKeeper.CountActiveLicenses(ctx, env.operator.String(), []string{trustLicenseType}, 0)
	require.NoError(t, err)
	require.Equal(t, uint64(1), trustCount)

	applyV4_3(t, chainApp, ctx)

	vm, err := chainApp.UpgradeKeeper.GetModuleVersionMap(ctx)
	require.NoError(t, err)
	require.Equal(t, uint64(3), vm[networktypes.ModuleName])
	require.Equal(t, uint64(network.ConsensusVersion), vm[networktypes.ModuleName])
	require.Equal(t, uint64(2), vm[licensetypes.ModuleName])
	require.Equal(t, uint64(license.ConsensusVersion), vm[licensetypes.ModuleName])

	// x/network: rewritten without fields 8 to 10, every other field kept.
	keptBytes, err := kept.Marshal()
	require.NoError(t, err)
	require.Equal(t, keptBytes, store.Get(networktypes.ParamsPrefix), "the settings are re-encoded without fields 8 to 10")
	got, err := chainApp.NetworkKeeper.GetParams(ctx)
	require.NoError(t, err)
	require.Equal(t, kept, got)

	// x/license: its params and counts are as they were.
	afterLicenseParams, err := chainApp.LicenseKeeper.GetParams(ctx)
	require.NoError(t, err)
	require.Equal(t, licenseParams, afterLicenseParams)
	afterCount, err := chainApp.LicenseKeeper.CountActiveLicenses(ctx, env.operator.String(), []string{trustLicenseType}, 0)
	require.NoError(t, err)
	require.Equal(t, trustCount, afterCount)

	require.NoError(t, chainApp.LicenseKeeper.CheckInvariants(ctx))
	require.NoError(t, chainApp.NetworkKeeper.CheckInvariants(ctx))

	done, err := chainApp.UpgradeKeeper.GetDoneHeight(ctx, UpgradeNameV4_3)
	require.NoError(t, err)
	require.Equal(t, ctx.BlockHeight(), done)

	// Commit the upgrade, then send zero-fee txs in real blocks.
	env.nextBlock(5 * time.Second)

	status := env.statusMsg(env.node)
	res := env.nextBlock(5*time.Second, env.encode(env.signTx(env.nodePriv, nil, env.gasLimit(status), nil, status)))
	require.Zero(t, res[0].Code, res[0].Log)
	require.Equal(t, uint64(1), env.statusCounter(env.node))
	require.True(t, env.balance(env.node).IsZero(), "the zero-fee tx paid nothing")

	rwa := &attestationtypes.MsgAttestRwa{NodeAddress: env.node.String(), Attestations: largestNodeAttestations()}
	rwu := &attestationtypes.MsgAttestRwu{NodeAddress: env.node.String(), Attestations: largestNodeAttestations()}
	res = env.nextBlock(5*time.Second, env.encode(env.signTx(env.nodePriv, nil, env.gasLimit(rwa, rwu), nil, rwa, rwu)))
	require.Zero(t, res[0].Code, res[0].Log)
	require.Equal(t, uint64(1), env.rwaCounter(env.node))
	require.Equal(t, uint64(1), env.rwuCounter(env.node))

	// The gate's gas ceiling is in force at the 700,000 mainnet ran with
	// (written out, so raising FeeExemptMaxGas fails here): ten activations'
	// figures add up past it, so their tx's limit is the ceiling itself.
	// Declared at the ceiling, the caps admit it and x/network's admission,
	// which runs after them, is what refuses it (the activation key's daily
	// quota is smaller than ten); one gas above it, the caps refuse it.
	const mainnetMaxGaslessGas uint64 = 700_000
	ten := make([]sdk.Msg, 10)
	for i := range ten {
		_, node := env.newSigner()
		ten[i] = &networktypes.MsgActivateNode{
			ActivationAddress: env.key.String(), Operator: env.operator.String(),
			NodeAddress: node.String(), NodeType: trustNodeType,
		}
	}
	require.Equal(t, mainnetMaxGaslessGas, env.gasLimit(ten...))
	res = env.nextBlock(5*time.Second, env.encode(env.signTx(env.keyPriv, nil, mainnetMaxGaslessGas, nil, ten...)))
	require.Equal(t, networktypes.ModuleName, res[0].Codespace, "declared at the ceiling, the tx gets past the caps to admission: %s", res[0].Log)
	require.NotContains(t, res[0].Log, "ceiling")
	res = env.nextBlock(5*time.Second, env.encode(env.signTx(env.keyPriv, nil, mainnetMaxGaslessGas+1, nil, ten...)))
	require.Equal(t, sdkerrors.ErrInvalidGasLimit.Codespace(), res[0].Codespace, res[0].Log)
	require.Equal(t, sdkerrors.ErrInvalidGasLimit.ABCICode(), res[0].Code, res[0].Log)
	require.Contains(t, res[0].Log, "ceiling")
}

// TestV4_3ForkUpgrade drives v4.3 through the fork path: no plan in state,
// applied by height from PreBlocker.
func TestV4_3ForkUpgrade(t *testing.T) {
	env, ctx, kept := setupV4_3(t)
	chainApp := env.app

	var found bool
	for _, fu := range forkUpgrades() {
		if fu.Name == UpgradeNameV4_3 {
			found = true
			require.Equal(t, ForkHeightV4_3, fu.Height)
		}
	}
	require.True(t, found, "v4.3 missing from forkUpgrades()")
	require.Zero(t, ForkHeightV4_3, "v4.3 is not scheduled yet")

	fu := forkUpgrade{Name: UpgradeNameV4_3, Height: ctx.BlockHeight()}

	// Before the fork height: nothing happens.
	chainApp.applyForkUpgrade(ctx.WithBlockHeight(fu.Height-1), fu)
	done, err := chainApp.UpgradeKeeper.GetDoneHeight(ctx, UpgradeNameV4_3)
	require.NoError(t, err)
	require.Zero(t, done)

	// Fork height: the migrations run and the plan is recorded as applied.
	chainApp.applyForkUpgrade(ctx, fu)
	keptBytes, err := kept.Marshal()
	require.NoError(t, err)
	require.Equal(t, keptBytes, ctx.KVStore(chainApp.GetKey(networktypes.StoreKey)).Get(networktypes.ParamsPrefix))
	done, err = chainApp.UpgradeKeeper.GetDoneHeight(ctx, UpgradeNameV4_3)
	require.NoError(t, err)
	require.Equal(t, fu.Height, done)

	// Idempotent: a second pass at the same height is a no-op, not a panic.
	require.NotPanics(t, func() { chainApp.applyForkUpgrade(ctx, fu) })
}

func hasProtoField(t *testing.T, bz []byte, field protowire.Number) bool {
	t.Helper()
	for len(bz) > 0 {
		num, typ, n := protowire.ConsumeTag(bz)
		require.GreaterOrEqual(t, n, 0)
		bz = bz[n:]
		if num == field {
			return true
		}
		m := protowire.ConsumeFieldValue(num, typ, bz)
		require.GreaterOrEqual(t, m, 0)
		bz = bz[m:]
	}
	return false
}
