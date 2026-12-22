package keeper

import (
	"context"
	"strconv"
	"time"

	errorsmod "cosmossdk.io/errors"
	"github.com/hashicorp/go-metrics"

	"github.com/cosmos/cosmos-sdk/telemetry"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/TrustedSmartChain/tsc/v4/x/attestation/types"
)

// Metrics of the module, recorded through the Cosmos SDK's telemetry
// package. A node serves them when telemetry is on in app.toml; with it off
// every call here returns at once. Prometheus shows each key joined with
// underscores, so the first key, the module's name, is the prefix:
// attestation_msg, attestation_msg_duration, attestation_attested.
//
// A metric never changes the outcome: it is recorded only after the result
// is known, from values the code already holds (no store read, so no gas),
// it returns no error and writes nothing. It is recorded only in real block
// execution (ExecModeFinalize), never in CheckTx or gas simulation. Labels
// take values from a fixed set only: never an address, a date or an amount.
const (
	MetricMsg         = "msg"
	MetricMsgDuration = "msg_duration"
	MetricAttested    = "attested"

	LabelMsg       = "msg"
	LabelResult    = "result"
	LabelCodespace = "codespace"
	LabelCode      = "code"
	LabelKind      = "kind"

	KindRwa = "rwa"
	KindRwu = "rwu"

	ResultOK    = "ok"
	ResultError = "error"
	ResultPanic = "panic"

	MsgNameAttestRwa    = "AttestRwa"
	MsgNameAttestRwu    = "AttestRwu"
	MsgNameUpdateParams = "UpdateParams"
)

// inFinalize reports whether telemetry is on and ctx is real block
// execution. It never panics, whatever ctx is.
func inFinalize(ctx context.Context) bool {
	if !telemetry.IsTelemetryEnabled() || ctx == nil {
		return false
	}
	sdkCtx, ok := ctx.(sdk.Context)
	if !ok {
		if sdkCtx, ok = ctx.Value(sdk.SdkContextKey).(sdk.Context); !ok {
			return false
		}
	}
	return sdkCtx.ExecMode() == sdk.ExecModeFinalize
}

// recordMsg records one handled message: the counter attestation_msg with its
// result, and its duration. Called by defer with the handler's named
// results, it sees the final response and error. A handler that panics (out
// of gas, for one) has neither a response nor an error: it is recorded with
// the result panic. The panic itself is not recovered and goes on as before.
func recordMsg[R any](ctx context.Context, msg string, start time.Time, res **R, err *error) {
	if !inFinalize(ctx) {
		return
	}
	result, codespace, code := ResultOK, "", uint32(0)
	switch {
	case *err != nil:
		result = ResultError
		codespace, code, _ = errorsmod.ABCIInfo(*err, false)
	case *res == nil:
		result = ResultPanic
	}
	telemetry.IncrCounterWithLabels([]string{types.ModuleName, MetricMsg}, 1, []metrics.Label{
		telemetry.NewLabel(LabelMsg, msg),
		telemetry.NewLabel(LabelResult, result),
		telemetry.NewLabel(LabelCodespace, codespace),
		telemetry.NewLabel(LabelCode, strconv.FormatUint(uint64(code), 10)),
	})
	metrics.MeasureSinceWithLabels([]string{types.ModuleName, MetricMsgDuration}, start.UTC(), []metrics.Label{
		telemetry.NewLabel(LabelMsg, msg),
	})
}

// recordAttested adds n, the number of contract attestations a message
// recorded, to attestation_attested for kind, in real block execution only.
func recordAttested(ctx context.Context, kind string, n int) {
	if n <= 0 || !inFinalize(ctx) {
		return
	}
	telemetry.IncrCounterWithLabels([]string{types.ModuleName, MetricAttested}, float32(n), []metrics.Label{
		telemetry.NewLabel(LabelKind, kind),
	})
}
