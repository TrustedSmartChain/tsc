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
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"

	networktypes "github.com/nodelabs-sdk/nodelabs/x/network/types"

	"github.com/TrustedSmartChain/tsc/v4/x/attestation/types"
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

// Every metric of the module, by the name and type Prometheus shows, once
// each has been recorded.
func TestMetricsPrometheusNames(t *testing.T) {
	scrape(t)
	f := SetupTest(t)
	f.ctx = f.ctx.WithExecMode(sdk.ExecModeFinalize)
	trust := f.addNode(nodeTypeTrust, networktypes.NodeActive)
	_, err := f.msgServer.AttestRwa(f.ctx, &types.MsgAttestRwa{NodeAddress: trust.Address, Attestations: attestations(1)})
	require.NoError(t, err)

	values, kinds := scrape(t)
	want := map[string]string{
		"attestation_msg":          "counter",
		"attestation_msg_duration": "summary",
		"attestation_attested":     "counter",
	}
	for name, kind := range want {
		require.Equal(t, kind, kinds[name], name)
	}
	for name := range kinds {
		if strings.HasPrefix(name, "attestation_") {
			require.Contains(t, want, name)
		}
	}
	require.Contains(t, values, `attestation_attested{kind="rwa"}`)
}

// An attestation in real block execution is counted once, with ok or with
// the error's codespace and code; attestation_attested counts the
// attestations of an accepted message, by kind.
func TestMetricsAttest(t *testing.T) {
	scrape(t)
	f := SetupTest(t)
	f.ctx = f.ctx.WithExecMode(sdk.ExecModeFinalize)
	trust := f.addNode(nodeTypeTrust, networktypes.NodeActive)
	nano := f.addNode(nodeTypeNano, networktypes.NodeActive)
	require.Equal(t, "attestation", types.ErrNodeTypeNotAllowed.Codespace())
	notAllowed := msgSeries("AttestRwa", "error", "attestation", types.ErrNodeTypeNotAllowed.ABCICode())

	rwaOK, rwuOK, refused := value(t, okSeries("AttestRwa")), value(t, okSeries("AttestRwu")), value(t, notAllowed)
	rwa, rwu := value(t, `attestation_attested{kind="rwa"}`), value(t, `attestation_attested{kind="rwu"}`)
	timed := value(t, durationCount("AttestRwa"))

	_, err := f.msgServer.AttestRwa(f.ctx, &types.MsgAttestRwa{NodeAddress: trust.Address, Attestations: attestations(3)})
	require.NoError(t, err)
	_, err = f.msgServer.AttestRwu(f.ctx, &types.MsgAttestRwu{NodeAddress: nano.Address, Attestations: attestations(2)})
	require.NoError(t, err)
	_, err = f.msgServer.AttestRwa(f.ctx, &types.MsgAttestRwa{NodeAddress: nano.Address, Attestations: attestations(4)})
	require.ErrorIs(t, err, types.ErrNodeTypeNotAllowed)

	require.Equal(t, rwaOK+1, value(t, okSeries("AttestRwa")))
	require.Equal(t, rwuOK+1, value(t, okSeries("AttestRwu")))
	require.Equal(t, refused+1, value(t, notAllowed))
	require.Equal(t, rwa+3, value(t, `attestation_attested{kind="rwa"}`), "a refused message attests nothing")
	require.Equal(t, rwu+2, value(t, `attestation_attested{kind="rwu"}`))
	require.Equal(t, timed+2, value(t, durationCount("AttestRwa")))
}

// MsgUpdateParams is counted, with the gov module's error for a wrong
// authority.
func TestMetricsUpdateParams(t *testing.T) {
	scrape(t)
	f := SetupTest(t)
	f.ctx = f.ctx.WithExecMode(sdk.ExecModeFinalize)
	require.Equal(t, "gov", govtypes.ErrInvalidSigner.Codespace())
	wrongSigner := msgSeries("UpdateParams", "error", "gov", govtypes.ErrInvalidSigner.ABCICode())
	ok, bad := value(t, okSeries("UpdateParams")), value(t, wrongSigner)

	_, err := f.msgServer.UpdateParams(f.ctx, &types.MsgUpdateParams{Authority: f.govModAddr, Params: types.DefaultParams()})
	require.NoError(t, err)
	_, err = f.msgServer.UpdateParams(f.ctx, &types.MsgUpdateParams{Authority: "someone else", Params: types.DefaultParams()})
	require.ErrorIs(t, err, govtypes.ErrInvalidSigner)

	require.Equal(t, ok+1, value(t, okSeries("UpdateParams")))
	require.Equal(t, bad+1, value(t, wrongSigner))
}

// Outside real block execution (CheckTx, gas simulation) nothing is
// recorded.
func TestMetricsNotRecordedOutsideFinalize(t *testing.T) {
	scrape(t)
	for name, mode := range map[string]sdk.ExecMode{
		"check":    sdk.ExecModeCheck,
		"simulate": sdk.ExecModeSimulate,
	} {
		f := SetupTest(t)
		f.ctx = f.ctx.WithExecMode(mode)
		trust := f.addNode(nodeTypeTrust, networktypes.NodeActive)
		nano := f.addNode(nodeTypeNano, networktypes.NodeActive)
		before, _ := scrape(t)
		_, err := f.msgServer.AttestRwa(f.ctx, &types.MsgAttestRwa{NodeAddress: trust.Address, Attestations: attestations(3)})
		require.NoError(t, err, name)
		_, err = f.msgServer.AttestRwu(f.ctx, &types.MsgAttestRwu{NodeAddress: nano.Address, Attestations: attestations(1)})
		require.NoError(t, err, name)
		_, err = f.msgServer.AttestRwa(f.ctx, &types.MsgAttestRwa{NodeAddress: nano.Address, Attestations: attestations(1)})
		require.Error(t, err, name)
		_, err = f.msgServer.UpdateParams(f.ctx, &types.MsgUpdateParams{Authority: f.govModAddr, Params: types.DefaultParams()})
		require.NoError(t, err, name)
		after, _ := scrape(t)
		require.Equal(t, before, after, name)
	}
}

// With telemetry on, a handler in real block execution uses exactly the gas
// it does in any other mode.
func TestMetricsChangeNoGas(t *testing.T) {
	scrape(t)
	run := func(mode sdk.ExecMode) uint64 {
		f := SetupTest(t)
		trust := f.addNode(nodeTypeTrust, networktypes.NodeActive)
		f.ctx = f.ctx.WithExecMode(mode).WithGasMeter(storetypes.NewGasMeter(100_000_000))
		_, err := f.msgServer.AttestRwa(f.ctx, &types.MsgAttestRwa{NodeAddress: trust.Address, Attestations: attestations(3)})
		require.NoError(t, err)
		return f.ctx.GasMeter().GasConsumed()
	}
	require.Equal(t, run(sdk.ExecModeCheck), run(sdk.ExecModeFinalize))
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
// MsgAttestRwa needs, then runs it again on an identical fixture with one
// gas less, so the gas runs out at its last write.
func TestMetricsPanicCountedAsPanic(t *testing.T) {
	scrape(t)
	setup := func(gas uint64) (*testFixture, func()) {
		f := SetupTest(t)
		trust := f.addNode(nodeTypeTrust, networktypes.NodeActive)
		f.ctx = f.ctx.WithExecMode(sdk.ExecModeFinalize).WithGasMeter(storetypes.NewGasMeter(gas))
		return f, func() {
			_, _ = f.msgServer.AttestRwa(f.ctx, &types.MsgAttestRwa{NodeAddress: trust.Address, Attestations: attestations(3)})
		}
	}
	f, run := setup(100_000_000)
	run()
	need := f.ctx.GasMeter().GasConsumed()
	require.NotZero(t, need)

	_, run = setup(need - 1)
	before, _ := scrape(t)
	outOfGas(t, run)
	after, _ := scrape(t)
	requireOnlyPanicRecorded(t, before, after, "AttestRwa")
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
