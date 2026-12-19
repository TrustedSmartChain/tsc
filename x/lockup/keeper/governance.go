package keeper

import (
	"context"

	"github.com/cosmos/cosmos-sdk/baseapp"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

// governanceKey is the context key of the governance mark.
type governanceKey struct{}

// WithGovernanceMark returns ctx marked as running a governance proposal's
// message, so that the staking hooks' lock check applies to it (see
// enforcing). Proposal messages run in the governance module's EndBlocker,
// outside any transaction.
func WithGovernanceMark(ctx sdk.Context) sdk.Context {
	return ctx.WithValue(governanceKey{}, true)
}

func hasGovernanceMark(ctx context.Context) bool {
	marked, _ := ctx.Value(governanceKey{}).(bool)
	return marked
}

// GovernanceRouter is the message router the app gives the governance
// keeper: it finds handlers in the app's message router and runs each with
// its context marked (WithGovernanceMark). A message the lock check refuses
// returns an error like any failed proposal message: the governance module
// marks the proposal failed, drops the proposal's state changes and the
// block goes on. A router with no handler for a message still answers nil,
// so proposal submission refuses an unroutable message as before.
type GovernanceRouter struct {
	router baseapp.MessageRouter
}

var _ baseapp.MessageRouter = GovernanceRouter{}

// NewGovernanceRouter wraps router.
func NewGovernanceRouter(router baseapp.MessageRouter) GovernanceRouter {
	return GovernanceRouter{router: router}
}

// Handler returns router's handler for msg, run with a marked context, or nil.
func (r GovernanceRouter) Handler(msg sdk.Msg) baseapp.MsgServiceHandler {
	return marked(r.router.Handler(msg))
}

// HandlerByTypeURL returns router's handler for typeURL, run with a marked
// context, or nil.
func (r GovernanceRouter) HandlerByTypeURL(typeURL string) baseapp.MsgServiceHandler {
	return marked(r.router.HandlerByTypeURL(typeURL))
}

func marked(handler baseapp.MsgServiceHandler) baseapp.MsgServiceHandler {
	if handler == nil {
		return nil
	}
	return func(ctx sdk.Context, msg sdk.Msg) (*sdk.Result, error) {
		return handler(WithGovernanceMark(ctx), msg)
	}
}
