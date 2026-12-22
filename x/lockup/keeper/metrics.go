package keeper

import (
	"context"
	"strconv"
	"time"

	errorsmod "cosmossdk.io/errors"
	"github.com/hashicorp/go-metrics"

	"github.com/cosmos/cosmos-sdk/telemetry"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/TrustedSmartChain/tsc/v4/x/lockup/types"
)

// Metrics of the module, recorded through the Cosmos SDK's telemetry
// package. A node serves them when telemetry is on in app.toml; with it off
// every call here returns at once. Prometheus shows each key joined with
// underscores, so the first key, the module's name, is the prefix:
// lockup_msg, lockup_msg_duration, lockup_locked, lockup_extended,
// lockup_pruned, lockup_delegation_refused. The end-block duration is the
// SDK's shared end_blocker summary with the label module="lockup".
//
// A metric never changes the outcome: it is recorded only after the result
// is known, from values the code already holds (no store read, so no gas),
// it returns no error and writes nothing. Counters are recorded only in real
// block execution (ExecModeFinalize), never in CheckTx, gas simulation or an
// EVM eth_call or gas estimate. Labels take values from a fixed set only:
// never an address, a date or an amount.
const (
	MetricMsg               = "msg"
	MetricMsgDuration       = "msg_duration"
	MetricLocked            = "locked"
	MetricExtended          = "extended"
	MetricPruned            = "pruned"
	MetricDelegationRefused = "delegation_refused"

	LabelMsg       = "msg"
	LabelResult    = "result"
	LabelCodespace = "codespace"
	LabelCode      = "code"

	ResultOK    = "ok"
	ResultError = "error"
	ResultPanic = "panic"

	MsgNameLock                     = "Lock"
	MsgNameExtend                   = "Extend"
	MsgNameSendDelegateAndLock      = "SendDelegateAndLock"
	MsgNameMultiSendDelegateAndLock = "MultiSendDelegateAndLock"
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

// recordMsg records one handled message: the counter lockup_msg with its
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

// incr adds n to the module's counter name, in real block execution only.
func incr(ctx context.Context, name string, n int) {
	if n <= 0 || !inFinalize(ctx) {
		return
	}
	telemetry.IncrCounter(float32(n), types.ModuleName, name)
}
