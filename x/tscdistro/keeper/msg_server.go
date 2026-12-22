package keeper

import (
	"context"
	"fmt"

	"cosmossdk.io/collections"

	"github.com/cosmos/cosmos-sdk/telemetry"
	sdk "github.com/cosmos/cosmos-sdk/types"

	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"

	"github.com/TrustedSmartChain/tsc/v4/x/tscdistro/types"
)

type msgServer struct {
	Keeper
}

var _ types.MsgServer = msgServer{}

// NewMsgServerImpl returns the module's Msg service.
func NewMsgServerImpl(k Keeper) types.MsgServer {
	return msgServer{Keeper: k}
}

// ReleaseNanoRewards releases pairs of operator and hold start date
// (Technical reference, section 8.2; D-18):
//
//   - 1 to MaxReleasesPerMsg pairs, else ErrTooManyNanoReleases; each
//     operator a valid address (ErrInvalidAddress) and each date a
//     YYYY-MM-DD date (ErrInvalidDate);
//   - the signer holds tsc.rewards.nano.release, unscoped, in the distro
//     module's access control (the distro module's ErrUnauthorized);
//   - a pair already released, or listed earlier in the same message,
//     changes nothing, gets no further check and emits nothing;
//   - any other pair needs its date plus HoldPeriodDays on or before the
//     block's UTC date (ErrNanoHoldPeriodNotOver), and an active
//     tsc.node.nano license of the operator whose start_date is the date
//     (ErrNoActiveNanoLicense).
//
// Every pair is checked before anything is written, so a failure releases
// nothing. Then each new pair is stored, with the block's height and time
// and the signer, and one EventNanoRewardsReleased is emitted for it.
func (m msgServer) ReleaseNanoRewards(ctx context.Context, msg *types.MsgReleaseNanoRewards) (res *types.MsgReleaseNanoRewardsResponse, err error) {
	defer recordMsg(ctx, MsgNameReleaseNanoRewards, telemetry.Now(), &res, &err)
	if n := len(msg.Releases); n == 0 || n > types.MaxReleasesPerMsg {
		return nil, types.ErrTooManyNanoReleases.Wrapf("%d pairs; a message releases 1 to %d", n, types.MaxReleasesPerMsg)
	}
	_, signer, err := m.canonical("signer", msg.Signer)
	if err != nil {
		return nil, err
	}
	type pair struct {
		operator     sdk.AccAddress
		operatorText string
		day          uint32
		date         string
	}
	pairs := make([]pair, len(msg.Releases))
	for i, item := range msg.Releases {
		addr, text, err := m.canonical(fmt.Sprintf("releases[%d]: operator", i), item.Operator)
		if err != nil {
			return nil, err
		}
		day, err := distrotypes.DayFromDate(item.HoldStartDate)
		if err != nil {
			return nil, types.ErrInvalidDate.Wrapf("releases[%d]: hold_start_date %q is not a YYYY-MM-DD date", i, item.HoldStartDate)
		}
		pairs[i] = pair{operator: addr, operatorText: text, day: day, date: distrotypes.DateFromDay(day)}
	}
	if err := m.requireAction(ctx, signer, types.ActionRelease); err != nil {
		return nil, err
	}

	sdkCtx := sdk.UnwrapSDKContext(ctx)
	today := distrotypes.DayOf(sdkCtx.BlockTime())
	type key struct {
		operator string
		day      uint32
	}
	seen := make(map[key]struct{}, len(pairs))
	var fresh []pair
	for i, p := range pairs {
		k := key{p.operatorText, p.day}
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		released, err := m.IsReleased(ctx, p.operator, p.day)
		if err != nil {
			return nil, err
		}
		if released {
			continue
		}
		if !types.HoldOver(p.day, today) {
			return nil, types.ErrNanoHoldPeriodNotOver.Wrapf("releases[%d]: %s plus %d days is after %s", i, p.date, types.HoldPeriodDays, sdkCtx.BlockTime().UTC().Format("2006-01-02"))
		}
		ok, err := m.hasActiveNanoLicense(ctx, p.operatorText, p.date)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, types.ErrNoActiveNanoLicense.Wrapf("releases[%d]: %s has no active %s license with start_date %s", i, p.operatorText, types.NanoLicenseType, p.date)
		}
		fresh = append(fresh, p)
	}

	out := &types.MsgReleaseNanoRewardsResponse{Released: []types.NanoRewardReleaseItem{}}
	for _, p := range fresh {
		if err := m.Releases.Set(ctx, collections.Join(p.operator, p.day), types.NanoRewardRelease{
			Operator:       p.operatorText,
			HoldStartDate:  p.day,
			ReleasedHeight: sdkCtx.BlockHeight(),
			ReleasedTime:   sdkCtx.BlockTime().UTC(),
			ReleasedBy:     signer,
		}); err != nil {
			return nil, err
		}
		if err := sdkCtx.EventManager().EmitTypedEvent(&types.EventNanoRewardsReleased{
			Operator: p.operatorText, HoldStartDate: p.date, Signer: signer,
		}); err != nil {
			return nil, err
		}
		out.Released = append(out.Released, types.NanoRewardReleaseItem{Operator: p.operatorText, HoldStartDate: p.date})
	}
	incr(ctx, MetricNanoReleased, len(fresh))
	return out, nil
}
