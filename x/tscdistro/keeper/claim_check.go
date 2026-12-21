package keeper

import (
	"context"

	sdk "github.com/cosmos/cosmos-sdk/types"

	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"

	"github.com/TrustedSmartChain/tsc/v4/x/tscdistro/types"
)

var _ distrotypes.ClaimCheck = Keeper{}

// Reasons is every reason CheckClaim can give (Technical reference,
// sections 8.4 and 10): ReasonTooEarly, ReasonNotReleased and
// ReasonWalletHold. The distro keeper reads it once, when it is built, so a
// claim can name any of them in its skip list (the module's D-180); a
// reward with several is skipped only when all of them are named. A reason
// CheckClaim gives that is not listed here fails the claim, so a new reason
// must be added here too.
func (k Keeper) Reasons() []string {
	return []string{types.ReasonTooEarly, types.ReasonNotReleased, types.ReasonWalletHold}
}

// CheckClaim is TSC's claim check, which the distro keeper runs for each
// reward a claim would pay (Technical reference, sections 8.4 and 10; D-17,
// D-26). It gives, in this order:
//
//   - for a network.node.nano reward that carries a hold_start_date only:
//     ReasonTooEarly when hold_start_date plus HoldPeriodDays is after the
//     block's UTC date, and ReasonNotReleased when no release is stored for
//     the reward's recipient and hold_start_date;
//   - for every reward, of any date, distribution type and reward type:
//     ReasonWalletHold when the reward's recipient is on hold.
//
// Every reason that applies is given, so a held wallet's held Nano reward
// can get all three. A hold_start_date that is not a YYYY-MM-DD date is an
// error, which fails the claim, never a pass. It reads only this keeper's
// store and the block time, and writes nothing.
func (k Keeper) CheckClaim(ctx context.Context, reward distrotypes.ClaimReward) ([]string, error) {
	reasons, err := k.nanoHoldReasons(ctx, reward)
	if err != nil {
		return nil, err
	}
	held, err := k.IsWalletHeld(ctx, reward.Recipient)
	if err != nil {
		return nil, err
	}
	if held {
		reasons = append(reasons, types.ReasonWalletHold)
	}
	return reasons, nil
}

// nanoHoldReasons is the claim check of a held Nano reward (Technical
// reference, section 8.4): none unless the reward is network.node.nano with
// a hold_start_date; then ReasonTooEarly and ReasonNotReleased, each when it
// applies.
func (k Keeper) nanoHoldReasons(ctx context.Context, reward distrotypes.ClaimReward) ([]string, error) {
	if reward.RewardType != types.NanoRewardType {
		return nil, nil
	}
	text, ok := reward.Attributes[types.HoldStartDateField]
	if !ok {
		return nil, nil
	}
	day, err := distrotypes.DayFromDate(text)
	if err != nil {
		return nil, types.ErrInvalidDate.Wrapf("the %s of a %s reward to %s: %q is not a YYYY-MM-DD date", types.HoldStartDateField, types.NanoRewardType, reward.Recipient, text)
	}
	var reasons []string
	if !types.HoldOver(day, distrotypes.DayOf(sdk.UnwrapSDKContext(ctx).BlockTime())) {
		reasons = append(reasons, types.ReasonTooEarly)
	}
	released, err := k.IsReleased(ctx, reward.Recipient, day)
	if err != nil {
		return nil, err
	}
	if !released {
		reasons = append(reasons, types.ReasonNotReleased)
	}
	return reasons, nil
}
