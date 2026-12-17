package keeper

import (
	"context"

	sdk "github.com/cosmos/cosmos-sdk/types"

	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"

	"github.com/TrustedSmartChain/tsc/v4/x/nanorewards/types"
)

var _ distrotypes.ClaimCheck = Keeper{}

// Reasons is every reason CheckClaim can give (Technical reference, section
// 8.4): ReasonTooEarly and ReasonNotReleased. The distro keeper reads it
// once, when it is built, so a claim can name either or both in its skip
// list (the module's D-180); a reward with both is skipped only when both
// are named. A reason CheckClaim gives that is not listed here fails the
// claim, so a new reason must be added here too.
func (k Keeper) Reasons() []string {
	return []string{types.ReasonTooEarly, types.ReasonNotReleased}
}

// CheckClaim is TSC's claim check, which the distro keeper runs for each
// reward a claim would pay (Technical reference, section 8.4; D-17). It
// looks only at network.node.nano rewards that carry a hold_start_date, and
// refuses nothing else. For those it gives:
//
//   - ReasonTooEarly when hold_start_date plus HoldPeriodDays is after the
//     block's UTC date;
//   - ReasonNotReleased when no release is stored for the reward's
//     recipient and hold_start_date.
//
// Both are checked, so a reward can get both. A hold_start_date that is not
// a YYYY-MM-DD date is an error, which fails the claim, never a pass. It
// reads only this keeper's store and the block time, and writes nothing.
func (k Keeper) CheckClaim(ctx context.Context, reward distrotypes.ClaimReward) ([]string, error) {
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
