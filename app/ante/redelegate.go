package ante

import (
	sdk "github.com/cosmos/cosmos-sdk/types"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"

	lockupkeeper "github.com/TrustedSmartChain/tsc/v4/x/lockup/keeper"
)

// RedelegationMarkerDecorator gives the transaction one lockup redelegation
// exemption for each top-level MsgBeginRedelegate it carries, keyed by
// (delegator, source validator). Each exemption lets exactly one source-side
// reduction of that delegation skip the lockup hooks' lock check, so a
// redelegation can move locked stake (its destination side is still checked);
// a second reduction of the same delegation in the same transaction, such as
// an undelegation beside the redelegation, is checked. See
// lockupkeeper.WithRedelegating.
//
// Only top-level messages are seen here: a MsgBeginRedelegate inside authz
// MsgExec, or a redelegation through the EVM staking precompile, gets no
// exemption, so redelegating locked stake that way is refused.
type RedelegationMarkerDecorator struct{}

func NewRedelegationMarkerDecorator() RedelegationMarkerDecorator {
	return RedelegationMarkerDecorator{}
}

func (d RedelegationMarkerDecorator) AnteHandle(ctx sdk.Context, tx sdk.Tx, simulate bool, next sdk.AnteHandler) (sdk.Context, error) {
	for _, msg := range tx.GetMsgs() {
		redelegate, ok := msg.(*stakingtypes.MsgBeginRedelegate)
		if !ok {
			continue
		}
		delAddr, err := sdk.AccAddressFromBech32(redelegate.DelegatorAddress)
		if err != nil {
			return ctx, err
		}
		valSrcAddr, err := sdk.ValAddressFromBech32(redelegate.ValidatorSrcAddress)
		if err != nil {
			return ctx, err
		}
		ctx = ctx.WithContext(lockupkeeper.WithRedelegating(ctx, delAddr, valSrcAddr))
	}
	return next(ctx, tx, simulate)
}
