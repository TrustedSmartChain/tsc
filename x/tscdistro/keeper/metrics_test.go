package keeper_test

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	storetypes "cosmossdk.io/store/types"

	"github.com/cosmos/cosmos-sdk/telemetry"
	sdk "github.com/cosmos/cosmos-sdk/types"

	licensetypes "github.com/nodelabs-sdk/nodelabs/x/license/types"

	"github.com/TrustedSmartChain/tsc/v4/x/tscdistro/types"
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

func finalize(ctx sdk.Context) sdk.Context { return ctx.WithExecMode(sdk.ExecModeFinalize) }

// Every metric of the module, by the name and type Prometheus shows, once
// each has been recorded.
func TestMetricsPrometheusNames(t *testing.T) {
	scrape(t)
	f, holder, releaser := holdFixture(t)
	f.ctx = finalize(f.ctx)
	f.licenses.add(addr("operator a"), types.NanoLicenseType, "2026-09-07", licensetypes.StatusActive)
	ws := wallets(1)
	require.NoError(t, f.hold(holder, ws...))
	require.NoError(t, f.releaseHolds(releaser, ws...))
	_, err := f.release(f.signer, item(addr("operator a"), "2026-09-07"))
	require.NoError(t, err)

	_, kinds := scrape(t)
	for name, kind := range map[string]string{
		"tscdistro_msg":              "counter",
		"tscdistro_msg_duration":     "summary",
		"tscdistro_nano_released":    "counter",
		"tscdistro_wallets_held":     "counter",
		"tscdistro_wallets_released": "counter",
	} {
		require.Equal(t, kind, kinds[name], name)
	}
	for name := range kinds {
		if strings.HasPrefix(name, "tscdistro_") {
			require.Contains(t, []string{"tscdistro_msg", "tscdistro_msg_duration", "tscdistro_nano_released", "tscdistro_wallets_held", "tscdistro_wallets_released"}, name)
		}
	}
}

// A handler in real block execution is counted once, with ok or with the
// error's codespace and code, and timed; the counts of wallets equal the
// wallets of the message.
func TestMetricsWalletMessages(t *testing.T) {
	f, holder, releaser := holdFixture(t)
	f.ctx = finalize(f.ctx)
	ws := wallets(3)
	require.Equal(t, "tscdistro", types.ErrWalletAlreadyOnHold.Codespace())
	refused := msgSeries("HoldWallets", "error", "tscdistro", types.ErrWalletAlreadyOnHold.ABCICode())

	ok, bad := value(t, okSeries("HoldWallets")), value(t, refused)
	held, timed := value(t, "tscdistro_wallets_held"), value(t, durationCount("HoldWallets"))

	require.NoError(t, f.hold(holder, ws...))
	require.Equal(t, ok+1, value(t, okSeries("HoldWallets")))
	require.Equal(t, held+3, value(t, "tscdistro_wallets_held"))
	require.Equal(t, timed+1, value(t, durationCount("HoldWallets")))

	require.ErrorIs(t, f.hold(holder, ws[0]), types.ErrWalletAlreadyOnHold)
	require.Equal(t, bad+1, value(t, refused))
	require.Equal(t, ok+1, value(t, okSeries("HoldWallets")))
	require.Equal(t, held+3, value(t, "tscdistro_wallets_held"), "a refused hold holds no wallet")
	require.Equal(t, timed+2, value(t, durationCount("HoldWallets")))

	relOK, released := value(t, okSeries("ReleaseWallets")), value(t, "tscdistro_wallets_released")
	require.NoError(t, f.releaseHolds(releaser, ws[0], ws[2]))
	require.Equal(t, relOK+1, value(t, okSeries("ReleaseWallets")))
	require.Equal(t, released+2, value(t, "tscdistro_wallets_released"))
}

// The same handlers in CheckTx, ReCheckTx or gas simulation record nothing.
func TestMetricsNotRecordedOutsideFinalize(t *testing.T) {
	for name, mode := range map[string]sdk.ExecMode{
		"check":    sdk.ExecModeCheck,
		"recheck":  sdk.ExecModeReCheck,
		"simulate": sdk.ExecModeSimulate,
	} {
		f, holder, releaser := holdFixture(t)
		f.ctx = f.ctx.WithExecMode(mode)
		f.licenses.add(addr("operator a"), types.NanoLicenseType, "2026-09-07", licensetypes.StatusActive)
		before, _ := scrape(t)
		ws := wallets(2)
		require.NoError(t, f.hold(holder, ws...), name)
		require.Error(t, f.hold(holder, ws...), name)
		require.NoError(t, f.releaseHolds(releaser, ws...), name)
		_, err := f.release(f.signer, item(addr("operator a"), "2026-09-07"))
		require.NoError(t, err, name)
		after, _ := scrape(t)
		require.Equal(t, before, after, name)
	}
}

// tscdistro_nano_released counts the pairs newly released: not a pair
// listed twice, not a pair released already, and nothing for a refused
// message.
func TestMetricsNanoReleased(t *testing.T) {
	f := newFixture(t)
	f.ctx = finalize(f.ctx)
	a, b := addr("operator a"), addr("operator b")
	f.licenses.add(a, types.NanoLicenseType, "2026-09-07", licensetypes.StatusActive)
	f.licenses.add(b, types.NanoLicenseType, "2026-08-02", licensetypes.StatusActive)
	noLicense := msgSeries("ReleaseNanoRewards", "error", "tscdistro", types.ErrNoActiveNanoLicense.ABCICode())

	released, ok, refused := value(t, "tscdistro_nano_released"), value(t, okSeries("ReleaseNanoRewards")), value(t, noLicense)

	_, err := f.release(f.signer, item(a, "2026-09-07"), item(b, "2026-09-07"))
	require.ErrorIs(t, err, types.ErrNoActiveNanoLicense)
	require.Equal(t, released, value(t, "tscdistro_nano_released"))
	require.Equal(t, refused+1, value(t, noLicense))

	res, err := f.release(f.signer, item(a, "2026-09-07"), item(b, "2026-08-02"), item(a, "2026-09-07"))
	require.NoError(t, err)
	require.Len(t, res.Released, 2)
	require.Equal(t, released+2, value(t, "tscdistro_nano_released"))

	res, err = f.release(f.signer, item(a, "2026-09-07"))
	require.NoError(t, err)
	require.Empty(t, res.Released)
	require.Equal(t, released+2, value(t, "tscdistro_nano_released"), "a pair released already is not counted again")
	require.Equal(t, ok+2, value(t, okSeries("ReleaseNanoRewards")))
}

// With telemetry on, a handler in real block execution uses exactly the gas
// and writes exactly the state it does in any other mode.
func TestMetricsChangeNoGasOrState(t *testing.T) {
	scrape(t)
	run := func(mode sdk.ExecMode) (uint64, map[string]string, error) {
		f, holder, _ := holdFixture(t)
		f.ctx = f.ctx.WithExecMode(mode).WithGasMeter(storetypes.NewGasMeter(10_000_000))
		ws := wallets(4)
		require.NoError(t, f.hold(holder, ws[:2]...))
		err := f.hold(holder, ws[1:]...)
		return f.ctx.GasMeter().GasConsumed(), f.storeDump(), err
	}
	gasF, stateF, errF := run(sdk.ExecModeFinalize)
	gasC, stateC, errC := run(sdk.ExecModeCheck)
	require.Equal(t, gasC, gasF)
	require.Equal(t, stateC, stateF)
	require.Equal(t, errC.Error(), errF.Error())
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
// of the module moves. Each case first measures the gas
// the handler needs, then runs it again on an identical fixture with one
// gas less, so the gas runs out at its last write.
func TestMetricsPanicCountedAsPanic(t *testing.T) {
	scrape(t)
	a, b := addr("operator a"), addr("operator b")
	cases := map[string]func(f *fixture){
		// The last gas ReleaseNanoRewards uses is the write of its last pair,
		// after its response has been started.
		"ReleaseNanoRewards": func(f *fixture) {
			f.licenses.add(a, types.NanoLicenseType, "2026-09-07", licensetypes.StatusActive)
			f.licenses.add(b, types.NanoLicenseType, "2026-08-02", licensetypes.StatusActive)
			_, _ = f.release(f.signer, item(a, "2026-09-07"), item(b, "2026-08-02"))
		},
		"HoldWallets": func(f *fixture) {
			holder := addr("wallet holder")
			f.actions.grant(holder, types.ActionWalletHold)
			_ = f.hold(holder, wallets(3)...)
		},
	}
	for name, run := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.ctx = finalize(f.ctx).WithGasMeter(storetypes.NewGasMeter(100_000_000))
			run(f)
			need := f.ctx.GasMeter().GasConsumed()
			require.NotZero(t, need)

			f = newFixture(t)
			f.ctx = finalize(f.ctx).WithGasMeter(storetypes.NewGasMeter(need - 1))
			before, _ := scrape(t)
			outOfGas(t, func() { run(f) })
			after, _ := scrape(t)
			requireOnlyPanicRecorded(t, before, after, name)
		})
	}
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
