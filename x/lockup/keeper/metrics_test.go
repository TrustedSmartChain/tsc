package keeper_test

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/math"
	storetypes "cosmossdk.io/store/types"

	"github.com/cosmos/cosmos-sdk/telemetry"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	minttypes "github.com/cosmos/cosmos-sdk/x/mint/types"

	"github.com/TrustedSmartChain/tsc/v4/x/lockup/keeper"
	"github.com/TrustedSmartChain/tsc/v4/x/lockup/types"
)

var (
	telemetryOnce sync.Once
	telemetryM    *telemetry.Metrics
)

// scrape turns telemetry on for this test binary, once, the way a node does
// with [telemetry] enabled = true and a positive prometheus-retention-time,
// and returns what /metrics?format=prometheus serves: each series of this
// module (and the SDK's end_blocker) with its value, and each metric's type.
// Telemetry cannot be turned off again, so every test reads a series before
// and after what it does and checks the difference.
func scrape(t *testing.T) (values map[string]float64, kinds map[string]string) {
	t.Helper()
	telemetryOnce.Do(func() {
		m, err := telemetry.New(telemetry.Config{Enabled: true, PrometheusRetentionTime: 24 * 3600})
		if err != nil {
			panic(err)
		}
		telemetryM = m
	})
	res, err := telemetryM.Gather(telemetry.FormatPrometheus)
	require.NoError(t, err)
	values, kinds = map[string]float64{}, map[string]string{}
	for _, line := range strings.Split(string(res.Metrics), "\n") {
		if f := strings.Fields(line); len(f) == 4 && f[0] == "#" && f[1] == "TYPE" {
			kinds[f[2]] = f[3]
			continue
		}
		if line == "" || line[0] == '#' || !(strings.HasPrefix(line, types.ModuleName+"_") || strings.HasPrefix(line, "end_blocker")) {
			continue
		}
		i := strings.LastIndexByte(line, ' ')
		v, err := strconv.ParseFloat(line[i+1:], 64)
		require.NoError(t, err, line)
		values[line[:i]] = v
	}
	return values, kinds
}

// value is a series' value as Prometheus shows it, 0 if it is not there.
func value(t *testing.T, series string) float64 {
	t.Helper()
	values, _ := scrape(t)
	return values[series]
}

// msgSeries is the series of <module>_msg for a message and result.
func msgSeries(msg, result, codespace string, code uint32) string {
	return fmt.Sprintf(`%s_msg{code="%d",codespace="%s",msg="%s",result="%s"}`, types.ModuleName, code, codespace, msg, result)
}

func okSeries(msg string) string { return msgSeries(msg, "ok", "", 0) }

// durationCount is the number of timings of a message.
func durationCount(msg string) string {
	return fmt.Sprintf(`%s_msg_duration_count{msg="%s"}`, types.ModuleName, msg)
}

// fund gives addr amt of the bond denom.
func (f *testFixture) fund(t *testing.T, addr sdk.AccAddress, amt int64) {
	t.Helper()
	coins := sdk.NewCoins(sdk.NewInt64Coin(f.bondDenom(t), amt))
	require.NoError(t, f.bankkeeper.MintCoins(f.ctx, minttypes.ModuleName, coins))
	require.NoError(t, f.bankkeeper.SendCoinsFromModuleToAccount(f.ctx, minttypes.ModuleName, addr, coins))
}

// Every metric of the module, by the name and type Prometheus shows, once
// each has been recorded.
func TestMetricsPrometheusNames(t *testing.T) {
	scrape(t)
	f, del := extendFixture(t)
	f.ctx = f.ctx.WithExecMode(sdk.ExecModeFinalize)
	_, err := f.msgServer.Lock(f.ctx, &types.MsgLock{Address: del.String(), UnlockDate: "2027-06-01", Amount: sdk.NewInt64Coin(f.bondDenom(t), 1)})
	require.NoError(t, err)
	require.NoError(t, f.extend(t, del, "2027-01-15", "2027-03-01", 1_000))
	f.lockOn(t, f.addrs[1], "2026-01-01", 1)
	require.NoError(t, f.k.EndBlocker(f.ctx))
	vals, total := f.addDelegations(t, f.addrs[2], 1, 2)
	require.NoError(t, f.k.SetLockByAddress(f.ctx, f.addrs[2], &types.Lock{UnlockDate: "2027-06-01", Amount: total.Add(math.OneInt())}))
	require.Error(t, f.k.Hooks().AfterDelegationModified(f.inTx(), f.addrs[2], vals[0]))

	_, kinds := scrape(t)
	want := map[string]string{
		"lockup_msg":                "counter",
		"lockup_msg_duration":       "summary",
		"lockup_locked":             "counter",
		"lockup_extended":           "counter",
		"lockup_pruned":             "counter",
		"lockup_delegation_refused": "counter",
		"end_blocker":               "summary",
	}
	for name, kind := range want {
		require.Equal(t, kind, kinds[name], name)
	}
	for name := range kinds {
		if strings.HasPrefix(name, "lockup_") {
			require.Contains(t, want, name)
		}
	}
	values, _ := scrape(t)
	require.Contains(t, values, `end_blocker_count{module="lockup"}`)
}

// MsgLock in real block execution is counted once, with ok or with the
// error's codespace and code, and timed; lockup_locked counts the locks.
func TestMetricsLock(t *testing.T) {
	scrape(t)
	f := setupLockupTest(t)
	f.ctx = f.ctx.WithExecMode(sdk.ExecModeFinalize)
	del := f.addrs[0]
	f.addDelegations(t, del, 1, 2_000) // 3,000 delegated
	denom := f.bondDenom(t)
	lock := func(amt int64, denom string) error {
		_, err := f.msgServer.Lock(f.ctx, &types.MsgLock{Address: del.String(), UnlockDate: "2027-06-01", Amount: sdk.NewInt64Coin(denom, amt)})
		return err
	}
	require.Equal(t, "sdk", sdkerrors.ErrInvalidRequest.Codespace())
	badDenom := msgSeries("Lock", "error", "sdk", sdkerrors.ErrInvalidRequest.ABCICode())
	short := msgSeries("Lock", "error", "lockup", types.ErrInsufficientDelegations.ABCICode())

	ok, locked, timed := value(t, okSeries("Lock")), value(t, "lockup_locked"), value(t, durationCount("Lock"))
	bad, shortBefore := value(t, badDenom), value(t, short)

	require.NoError(t, lock(1_000, denom))
	require.Equal(t, ok+1, value(t, okSeries("Lock")))
	require.Equal(t, locked+1, value(t, "lockup_locked"))
	require.Equal(t, timed+1, value(t, durationCount("Lock")))

	require.ErrorIs(t, lock(1, "other"), sdkerrors.ErrInvalidRequest)
	require.Equal(t, bad+1, value(t, badDenom))

	require.ErrorIs(t, lock(2_001, denom), types.ErrInsufficientDelegations)
	require.Equal(t, shortBefore+1, value(t, short))
	require.Equal(t, ok+1, value(t, okSeries("Lock")))
	require.Equal(t, locked+1, value(t, "lockup_locked"), "a refused lock is not counted")
	require.Equal(t, timed+3, value(t, durationCount("Lock")))
}

// MsgSendDelegateAndLock and MsgMultiSendDelegateAndLock are counted as the
// message the transaction sent, never as the inner messages they run.
func TestMetricsSendDelegateAndLockCountedOnce(t *testing.T) {
	scrape(t)
	f := setupLockupTest(t)
	f.ctx = f.ctx.WithExecMode(sdk.ExecModeFinalize)
	from, to := f.addrs[1], f.addrs[2]
	vals, _ := f.addDelegations(t, f.addrs[0], 1, 2)
	f.fund(t, from, 10_000)
	coin := func(amt int64) sdk.Coin { return sdk.NewInt64Coin(f.bondDenom(t), amt) }

	lockOK, sendOK, multiOK := value(t, okSeries("Lock")), value(t, okSeries("SendDelegateAndLock")), value(t, okSeries("MultiSendDelegateAndLock"))
	locked := value(t, "lockup_locked")

	_, err := f.msgServer.SendDelegateAndLock(f.ctx, &types.MsgSendDelegateAndLock{
		FromAddress: from.String(), ToAddress: to.String(), ValidatorAddress: vals[0].String(), UnlockDate: "2027-06-01", Amount: coin(1_000),
	})
	require.NoError(t, err)
	require.Equal(t, sendOK+1, value(t, okSeries("SendDelegateAndLock")))
	require.Equal(t, lockOK, value(t, okSeries("Lock")))
	require.Equal(t, locked+1, value(t, "lockup_locked"))

	out := func(amt int64) *types.MultiSendDelegateAndLockOutput {
		return &types.MultiSendDelegateAndLockOutput{ToAddress: to.String(), ValidatorAddress: vals[0].String(), UnlockDate: "2027-07-01", Amount: coin(amt)}
	}
	_, err = f.msgServer.MultiSendDelegateAndLock(f.ctx, &types.MsgMultiSendDelegateAndLock{
		FromAddress: from.String(), TotalAmount: coin(300), Outputs: []*types.MultiSendDelegateAndLockOutput{out(100), out(200)},
	})
	require.NoError(t, err)
	require.Equal(t, multiOK+1, value(t, okSeries("MultiSendDelegateAndLock")))
	require.Equal(t, sendOK+1, value(t, okSeries("SendDelegateAndLock")))
	require.Equal(t, lockOK, value(t, okSeries("Lock")))
	require.Equal(t, locked+3, value(t, "lockup_locked"))

	mismatch := msgSeries("MultiSendDelegateAndLock", "error", "sdk", sdkerrors.ErrInvalidRequest.ABCICode())
	before := value(t, mismatch)
	_, err = f.msgServer.MultiSendDelegateAndLock(f.ctx, &types.MsgMultiSendDelegateAndLock{
		FromAddress: from.String(), TotalAmount: coin(301), Outputs: []*types.MultiSendDelegateAndLockOutput{out(100), out(200)},
	})
	require.ErrorIs(t, err, sdkerrors.ErrInvalidRequest)
	require.Equal(t, before+1, value(t, mismatch))
	require.Equal(t, locked+3, value(t, "lockup_locked"))
}

// lockup_extended counts the extensions of an accepted MsgExtend.
func TestMetricsExtend(t *testing.T) {
	scrape(t)
	f, del := extendFixture(t)
	f.ctx = f.ctx.WithExecMode(sdk.ExecModeFinalize)
	ok, extended := value(t, okSeries("Extend")), value(t, "lockup_extended")
	_, err := f.msgServer.Extend(f.ctx, &types.MsgExtend{Address: del.String(), Extensions: []*types.Extension{
		{FromDate: "2027-01-15", ToDate: "2027-03-01", Amount: sdk.NewInt64Coin(f.bondDenom(t), 1_000)},
		{FromDate: "2027-06-01", ToDate: "2027-09-01", Amount: sdk.NewInt64Coin(f.bondDenom(t), 500)},
	}})
	require.NoError(t, err)
	require.Equal(t, ok+1, value(t, okSeries("Extend")))
	require.Equal(t, extended+2, value(t, "lockup_extended"))
}

// Outside real block execution (CheckTx, gas simulation, an EVM eth_call or
// gas estimate, which run as queries) no counter moves, also when a handler
// or the lock check refuses.
func TestMetricsNotRecordedOutsideFinalize(t *testing.T) {
	scrape(t)
	for name, mode := range map[string]sdk.ExecMode{
		"check":    sdk.ExecModeCheck,
		"simulate": sdk.ExecModeSimulate,
	} {
		f, del := extendFixture(t)
		f.ctx = f.ctx.WithExecMode(mode)
		vals, total := f.addDelegations(t, f.addrs[1], 1, 2)
		require.NoError(t, f.k.SetLockByAddress(f.ctx, f.addrs[1], &types.Lock{UnlockDate: "2027-06-01", Amount: total.Add(math.OneInt())}))
		f.lockOn(t, f.addrs[2], "2026-01-01", 1)
		before, _ := scrape(t)

		_, err := f.msgServer.Lock(f.ctx, &types.MsgLock{Address: del.String(), UnlockDate: "2027-06-01", Amount: sdk.NewInt64Coin(f.bondDenom(t), 1)})
		require.NoError(t, err, name)
		_, err = f.msgServer.Lock(f.ctx, &types.MsgLock{Address: del.String(), UnlockDate: "2027-06-01", Amount: sdk.NewInt64Coin("other", 1)})
		require.Error(t, err, name)
		require.NoError(t, f.extend(t, del, "2027-01-15", "2027-03-01", 1_000), name)
		require.ErrorIs(t, f.k.Hooks().AfterDelegationModified(f.inTx(), f.addrs[1], vals[0]), types.ErrInsufficientDelegations, name)
		n, err := f.k.PruneExpiredLocks(f.ctx, keeper.MaxPrunedPerBlock)
		require.NoError(t, err, name)
		require.Equal(t, 1, n, name)

		after, _ := scrape(t)
		require.Equal(t, before, after, name)
	}
}

// lockup_pruned counts the expired locks the end block removes, and the
// end block is timed in the SDK's end_blocker summary.
func TestMetricsPruned(t *testing.T) {
	scrape(t)
	f := setupLockupTest(t)
	f.ctx = f.ctx.WithExecMode(sdk.ExecModeFinalize)
	for i := 0; i < 3; i++ {
		f.lockOn(t, f.addrs[i], "2026-11-01", 1)
	}
	f.lockOn(t, f.addrs[0], "2027-06-01", 1)
	pruned, endBlocks := value(t, "lockup_pruned"), value(t, `end_blocker_count{module="lockup"}`)

	require.NoError(t, f.k.EndBlocker(f.ctx))
	require.Equal(t, pruned+3, value(t, "lockup_pruned"))
	require.Equal(t, endBlocks+1, value(t, `end_blocker_count{module="lockup"}`))

	require.NoError(t, f.k.EndBlocker(f.ctx))
	require.Equal(t, pruned+3, value(t, "lockup_pruned"), "nothing left to prune")
	require.Equal(t, endBlocks+2, value(t, `end_blocker_count{module="lockup"}`))
}

// lockup_delegation_refused counts the lock check's refusals in real block
// execution.
func TestMetricsDelegationRefused(t *testing.T) {
	scrape(t)
	f := setupLockupTest(t)
	del := f.addrs[0]
	vals, total := f.addDelegations(t, del, 2, 2)
	require.NoError(t, f.k.SetLockByAddress(f.ctx, del, &types.Lock{UnlockDate: "2027-06-01", Amount: total.Add(math.OneInt())}))
	h := f.k.Hooks()
	ctx := f.inTx().WithExecMode(sdk.ExecModeFinalize)
	refused := value(t, "lockup_delegation_refused")

	require.ErrorIs(t, h.AfterDelegationModified(ctx, del, vals[0]), types.ErrInsufficientDelegations)
	require.ErrorIs(t, h.BeforeDelegationRemoved(ctx, del, vals[1]), types.ErrInsufficientDelegations)
	require.Equal(t, refused+2, value(t, "lockup_delegation_refused"))

	// A block-level context (no tx bytes) never refuses, so counts nothing.
	require.NoError(t, h.AfterDelegationModified(f.ctx.WithExecMode(sdk.ExecModeFinalize), del, vals[0]))
	require.Equal(t, refused+2, value(t, "lockup_delegation_refused"))
}

// With telemetry on, a handler in real block execution uses exactly the gas
// and writes exactly the state it does in any other mode.
func TestMetricsChangeNoGasOrState(t *testing.T) {
	scrape(t)
	run := func(mode sdk.ExecMode) (uint64, [][2][]byte) {
		f, del := extendFixture(t)
		f.ctx = f.ctx.WithExecMode(mode).WithGasMeter(storetypes.NewGasMeter(100_000_000))
		_, err := f.msgServer.Lock(f.ctx, &types.MsgLock{Address: del.String(), UnlockDate: "2027-06-01", Amount: sdk.NewInt64Coin(f.bondDenom(t), 100)})
		require.NoError(t, err)
		_, err = f.msgServer.Extend(f.ctx, &types.MsgExtend{Address: del.String(), Extensions: []*types.Extension{
			{FromDate: "2027-01-15", ToDate: "2027-03-01", Amount: sdk.NewInt64Coin(f.bondDenom(t), 1_000)},
		}})
		require.NoError(t, err)
		return f.ctx.GasMeter().GasConsumed(), f.storeRecords(t)
	}
	gasF, stateF := run(sdk.ExecModeFinalize)
	gasC, stateC := run(sdk.ExecModeCheck)
	require.Equal(t, gasC, gasF)
	require.Equal(t, stateC, stateF)
}

// outOfGas runs fn, which must panic with storetypes.ErrorOutOfGas.
func outOfGas(t *testing.T, fn func()) {
	t.Helper()
	defer func() {
		r := recover()
		_, ok := r.(storetypes.ErrorOutOfGas)
		require.True(t, ok, "want an out-of-gas panic, got %v", r)
	}()
	fn()
}

// A handler that panics part-way (out of gas) in real block execution has
// neither a response nor an error: it is counted once in <module>_msg with
// result="panic" and timed once, never counted as ok, and no other series
// of the module moves. The test first measures the gas
// MsgLock needs, then runs it again on an identical fixture with one gas
// less, so the gas runs out at its last write.
func TestMetricsPanicCountedAsPanic(t *testing.T) {
	scrape(t)
	run := func(f *testFixture, del sdk.AccAddress) {
		_, _ = f.msgServer.Lock(f.ctx, &types.MsgLock{Address: del.String(), UnlockDate: "2027-09-01", Amount: sdk.NewInt64Coin(f.bondDenom(t), 100)})
	}
	f, del := extendFixture(t)
	f.ctx = f.ctx.WithExecMode(sdk.ExecModeFinalize).WithGasMeter(storetypes.NewGasMeter(100_000_000))
	run(f, del)
	need := f.ctx.GasMeter().GasConsumed()
	require.NotZero(t, need)

	f, del = extendFixture(t)
	f.ctx = f.ctx.WithExecMode(sdk.ExecModeFinalize).WithGasMeter(storetypes.NewGasMeter(need - 1))
	before, _ := scrape(t)
	outOfGas(t, func() { run(f, del) })
	after, _ := scrape(t)
	requireOnlyPanicRecorded(t, before, after, "Lock")
}

// requireOnlyPanicRecorded requires that, from before to after, the only
// series of the module that moved are one count of <module>_msg with
// result="panic" for msg and one timing of msg: no ok or error count, and
// no domain counter.
func requireOnlyPanicRecorded(t *testing.T, before, after map[string]float64, msg string) {
	t.Helper()
	panicked := msgSeries(msg, "panic", "", 0)
	require.Equal(t, before[panicked]+1, after[panicked], panicked)
	require.Equal(t, before[durationCount(msg)]+1, after[durationCount(msg)], durationCount(msg))
	require.Equal(t, before[okSeries(msg)], after[okSeries(msg)], "a panic is not counted as ok")
	timing := fmt.Sprintf(`%s_msg_duration`, types.ModuleName)
	for _, values := range []map[string]float64{before, after} {
		for series := range values {
			if series == panicked || (strings.HasPrefix(series, timing) && strings.Contains(series, fmt.Sprintf(`msg="%s"`, msg))) {
				continue
			}
			require.Equal(t, before[series], after[series], series)
		}
	}
}
