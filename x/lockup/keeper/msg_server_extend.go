package keeper

import (
	"context"
	"time"

	errorsmod "cosmossdk.io/errors"

	"github.com/TrustedSmartChain/tsc/v4/x/lockup/types"
	"github.com/cosmos/cosmos-sdk/telemetry"
	sdk "github.com/cosmos/cosmos-sdk/types"

	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
)

// Extend moves all or part of an account's active lock from one unlock date
// (from_date) to a later one (to_date), merging into a lock already on that
// date. It refuses a from_date lock that is no longer active on the block's
// day, and refuses the whole message if, afterwards, the account's delegations
// do not cover its active locks.
func (k msgServer) Extend(goCtx context.Context, msg *types.MsgExtend) (res *types.MsgExtendResponse, err error) {
	defer recordMsg(goCtx, MsgNameExtend, telemetry.Now(), &res, &err)
	ctx := sdk.UnwrapSDKContext(goCtx)

	addr, err := sdk.AccAddressFromBech32(msg.Address)
	if err != nil {
		return nil, sdkerrors.ErrInvalidAddress.Wrapf("invalid lockup address: %s", err)
	}

	acc := k.accountKeeper.GetAccount(ctx, addr)
	if acc == nil {
		return nil, sdkerrors.ErrNotFound.Wrapf("no account found for address: %s", msg.Address)
	}

	events := sdk.Events{}
	for _, extension := range msg.Extensions {

		bondDenom, err := k.stakingKeeper.BondDenom(ctx)
		if err != nil {
			return nil, err
		}

		if extension.Amount.Denom != bondDenom {
			return nil, sdkerrors.ErrInvalidRequest.Wrapf("invalid denom: %s, expected: %s", extension.Amount.Denom, bondDenom)
		}

		fromDate, err := time.Parse(time.DateOnly, extension.FromDate)
		if err != nil {
			return nil, sdkerrors.ErrInvalidRequest.Wrapf("invalid from date format: %s", extension.FromDate)
		}

		toDate, err := time.Parse(time.DateOnly, extension.ToDate)
		if err != nil {
			return nil, sdkerrors.ErrInvalidRequest.Wrapf("invalid to date format (%s)", extension.ToDate)
		}

		if !toDate.After(fromDate) {
			return nil, sdkerrors.ErrInvalidRequest.Wrapf("to date must be after from date")
		}

		blockTime := ctx.BlockTime()
		blockDay := time.Date(blockTime.Year(), blockTime.Month(), blockTime.Day(), 0, 0, 0, 0, time.UTC)

		if blockDay.After(toDate) || blockDay.Equal(toDate) {
			return nil, sdkerrors.ErrInvalidRequest.Wrapf("to date must be in the future")
		}

		if blockDay.AddDate(2, 0, 0).Before(toDate) {
			return nil, sdkerrors.ErrInvalidRequest.Wrapf("to date cannot be more than 2 years from now")
		}

		// Only an active lock can be extended: one that GetLockedAmountByAddress
		// still counts on the block's day. An expired lock no longer binds
		// anything, and moving it to a later date would lock again tokens the
		// account is free to use, without the delegation check MsgLock makes.
		if !types.IsLocked(blockDay, extension.FromDate) {
			return nil, sdkerrors.ErrInvalidRequest.Wrapf("lock with unlock date %s is no longer active and cannot be extended", extension.FromDate)
		}

		existingFromLock, idx, found := k.GetLockByAddressAndDate(ctx, addr, extension.FromDate)
		if !found {
			return nil, types.ErrLockupNotFound.Wrapf("no lockup found for from date (%s)", extension.FromDate)
		}

		amountToMove := extension.Amount.Amount
		if existingFromLock.Amount.LT(amountToMove) {
			return nil, sdkerrors.ErrInvalidRequest.Wrapf("extension amount exceeds existing lock amount date (%s)", extension.FromDate)
		} else if existingFromLock.Amount.Equal(amountToMove) {
			if err := k.DeleteLockByAddressAndIndex(ctx, addr, idx); err != nil {
				return nil, err
			}
		} else {
			updatedLock := &types.Lock{
				UnlockDate: existingFromLock.UnlockDate,
				Amount:     existingFromLock.Amount.Sub(amountToMove),
			}
			err = k.UpdateLockByAddressAndIndex(ctx, addr, idx, updatedLock)
			if err != nil {
				return nil, err
			}
		}

		existingToLock, idx, found := k.GetLockByAddressAndDate(ctx, addr, extension.ToDate)
		if found {
			updatedLock := &types.Lock{
				UnlockDate: existingToLock.UnlockDate,
				Amount:     existingToLock.Amount.Add(amountToMove),
			}
			err = k.UpdateLockByAddressAndIndex(ctx, addr, idx, updatedLock)
		} else {
			newLock := &types.Lock{
				UnlockDate: extension.ToDate,
				Amount:     amountToMove,
			}
			err = k.SetLockByAddress(ctx, addr, newLock)
		}
		if err != nil {
			return nil, err
		}

		if err := k.RemoveFromExpirationQueue(ctx, fromDate, addr, amountToMove); err != nil {
			return nil, err
		}

		if err := k.AddToExpirationQueue(ctx, toDate, addr, amountToMove); err != nil {
			return nil, err
		}

		events = events.AppendEvent(sdk.NewEvent(
			types.EventTypeLockExtended,
			sdk.NewAttribute(types.AttributeKeyLockAddress, msg.Address),
			sdk.NewAttribute(types.AttributeKeyOldUnlockDate, extension.FromDate),
			sdk.NewAttribute(types.AttributeKeyUnlockDate, extension.ToDate),
			sdk.NewAttribute(sdk.AttributeKeyAmount, amountToMove.String()),
		))
	}

	// After the extensions, the account's delegations must still cover its
	// active locks: the check MsgLock makes, with the same error. Moving an
	// active lock to a later date does not change the active total, so this
	// refuses only an account already below its locks (after a slash).
	lockedAmount, err := k.GetLockedAmountByAddress(ctx, addr)
	if err != nil {
		return nil, err
	}
	totalDelegatedAmount, err := k.GetTotalDelegatedAmount(ctx, addr)
	if err != nil {
		return nil, err
	}
	if totalDelegatedAmount.LT(*lockedAmount) {
		return nil, errorsmod.Wrapf(
			types.ErrInsufficientDelegations,
			"insufficient delegated tokens to cover the extended locks: %s < %s",
			totalDelegatedAmount.String(),
			lockedAmount.String(),
		)
	}

	ctx.EventManager().EmitEvents(events)

	incr(goCtx, MetricExtended, len(msg.Extensions))
	return &types.MsgExtendResponse{}, nil
}
