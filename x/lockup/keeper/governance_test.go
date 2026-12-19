package keeper_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/cosmos/cosmos-sdk/baseapp"
	sdk "github.com/cosmos/cosmos-sdk/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"

	"github.com/TrustedSmartChain/tsc/v4/x/lockup/keeper"
	"github.com/TrustedSmartChain/tsc/v4/x/lockup/types"
)

// stubRouter has a handler for MsgSend only; the handler reports whether its
// context carries the governance mark, by running the lockup hooks' check on
// an account below its locks.
type stubRouter struct{ handler baseapp.MsgServiceHandler }

func (r stubRouter) Handler(msg sdk.Msg) baseapp.MsgServiceHandler {
	return r.HandlerByTypeURL(sdk.MsgTypeURL(msg))
}

func (r stubRouter) HandlerByTypeURL(typeURL string) baseapp.MsgServiceHandler {
	if typeURL == sdk.MsgTypeURL(&banktypes.MsgSend{}) {
		return r.handler
	}
	return nil
}

// The governance router answers nil where the app's router has no handler
// (so proposal submission refuses an unroutable message as before), and runs
// every handler it finds with the governance mark, under which the lock check
// applies.
func TestGovernanceRouter(t *testing.T) {
	f := setupLockupTest(t)
	del := f.addrs[0]
	vals, total := f.addDelegations(t, del, 1, 2)
	require.NoError(t, f.k.SetLockByAddress(f.ctx, del, &types.Lock{UnlockDate: "2027-06-01", Amount: total.AddRaw(1)}))
	r := keeper.NewGovernanceRouter(stubRouter{handler: func(ctx sdk.Context, _ sdk.Msg) (*sdk.Result, error) {
		return &sdk.Result{}, f.k.Hooks().AfterDelegationModified(ctx, del, vals[0])
	}})

	require.Nil(t, r.Handler(&banktypes.MsgMultiSend{}))
	require.Nil(t, r.HandlerByTypeURL("/no.such.Msg"))

	_, err := r.Handler(&banktypes.MsgSend{})(f.ctx, &banktypes.MsgSend{})
	require.ErrorIs(t, err, types.ErrInsufficientDelegations)
	_, err = r.HandlerByTypeURL(sdk.MsgTypeURL(&banktypes.MsgSend{}))(f.ctx, &banktypes.MsgSend{})
	require.ErrorIs(t, err, types.ErrInsufficientDelegations)
	// The same check without the mark, in a block-level context, passes.
	require.NoError(t, f.k.Hooks().AfterDelegationModified(f.ctx, del, vals[0]))
}
