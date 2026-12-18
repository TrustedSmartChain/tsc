package keeper

import (
	"cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	stakingtypes "github.com/cosmos/cosmos-sdk/x/staking/types"
)

// GetTotalDelegatedAmount returns the tokens addr has delegated: the sum over
// its delegations to validators of every status (bonded, unbonding and
// unbonded, jailed or not), each delegation's tokens rounded up to a whole
// aTSC. It reads every delegation of addr exactly once, however many there
// are. MsgLock, MsgExtend, the staking hooks and the bank send restriction
// all compare an account's active locks against this amount.
func (k Keeper) GetTotalDelegatedAmount(ctx sdk.Context, addr sdk.AccAddress) (*math.Int, error) {
	totalDelegatedAmount := math.ZeroInt()

	var iterErr error
	err := k.stakingKeeper.IterateDelegatorDelegations(ctx, addr, func(delegation stakingtypes.Delegation) (stop bool) {
		valAddr, err := sdk.ValAddressFromBech32(delegation.GetValidatorAddr())
		if err != nil {
			iterErr = sdkerrors.ErrInvalidAddress.Wrapf("invalid validator address: %s", err)
			return true
		}
		validator, err := k.stakingKeeper.GetValidator(ctx, valAddr)
		if err != nil {
			iterErr = err
			return true
		}
		tokens := validator.TokensFromShares(delegation.GetShares())
		totalDelegatedAmount = totalDelegatedAmount.Add(tokens.Ceil().TruncateInt())
		return false
	})
	if err != nil {
		return nil, err
	}
	if iterErr != nil {
		return nil, iterErr
	}

	return &totalDelegatedAmount, nil
}

// GetDelegationAmount returns the token amount of a single delegation.
// Used by BeforeDelegationRemoved to subtract the delegation being removed
// (which is still in the KV store with original shares at that point).
func (k Keeper) GetDelegationAmount(ctx sdk.Context, delAddr sdk.AccAddress, valAddr sdk.ValAddress) (math.Int, error) {
	delegation, err := k.stakingKeeper.GetDelegation(ctx, delAddr, valAddr)
	if err != nil {
		// Delegation not found — nothing to subtract.
		return math.ZeroInt(), nil
	}

	validator, err := k.stakingKeeper.GetValidator(ctx, valAddr)
	if err != nil {
		return math.ZeroInt(), err
	}

	tokens := validator.TokensFromShares(delegation.GetShares())
	return tokens.Ceil().TruncateInt(), nil
}
