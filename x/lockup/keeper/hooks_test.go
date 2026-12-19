package keeper_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/TrustedSmartChain/tsc/v4/x/lockup/keeper"
	"github.com/TrustedSmartChain/tsc/v4/x/lockup/types"
)

// The lock check in the staking hooks applies inside a transaction (a
// context carrying tx bytes), in a context that never commits (IsCheckTx:
// CheckTx and every query context) and in a governance proposal's message
// (the governance mark). In a block-level context (BeginBlock slashing,
// EndBlock, genesis, an upgrade handler) it never refuses, so a slash always
// goes through, and the hooks write nothing.
func TestHooksRefuseWhereTheCheckApplies(t *testing.T) {
	f := setupLockupTest(t)
	del := f.addrs[0]
	vals, total := f.addDelegations(t, del, 2, 2) // 6 tokens
	require.NoError(t, f.k.SetLockByAddress(f.ctx, del, &types.Lock{UnlockDate: "2027-06-01", Amount: total.Add(math.OneInt())}))
	h := f.k.Hooks()

	for name, ctx := range map[string]sdk.Context{
		"tx":         f.inTx(),
		"check":      f.ctx.WithIsCheckTx(true),
		"governance": keeper.WithGovernanceMark(f.ctx),
	} {
		require.ErrorIs(t, h.AfterDelegationModified(ctx, del, vals[0]), types.ErrInsufficientDelegations, name)
		require.ErrorIs(t, h.BeforeDelegationRemoved(ctx, del, vals[0]), types.ErrInsufficientDelegations, name)
	}

	before := f.storeRecords(t)
	require.NoError(t, h.BeforeDelegationSharesModified(f.ctx, del, vals[0]))
	require.NoError(t, h.BeforeDelegationCreated(f.ctx, del, vals[1]))
	require.NoError(t, h.AfterDelegationModified(f.ctx, del, vals[0]))
	require.NoError(t, h.BeforeDelegationRemoved(f.ctx, del, vals[0]))
	require.NoError(t, h.BeforeValidatorSlashed(f.ctx, vals[0], math.LegacyNewDecWithPrec(5, 2)))
	require.Equal(t, before, f.storeRecords(t), "nothing written in a block-level context")
}

// An increase of a delegation's shares is never refused, also for an account
// already below its locks; a reduction is refused; the note is deleted
// either way.
func TestHooksIncreaseNeverRefused(t *testing.T) {
	f := setupLockupTest(t)
	del := f.addrs[0]
	vals, total := f.addDelegations(t, del, 1, 2)
	require.NoError(t, f.k.SetLockByAddress(f.ctx, del, &types.Lock{UnlockDate: "2027-06-01", Amount: total.Add(math.OneInt())}))
	h := f.k.Hooks()
	ctx := f.inTx()
	records := f.storeRecords(t)
	setShares := func(shares int64) {
		d, err := f.stakingKeeper.GetDelegation(f.ctx, del, vals[0])
		require.NoError(t, err)
		d.Shares = math.LegacyNewDec(shares)
		require.NoError(t, f.stakingKeeper.SetDelegation(f.ctx, d))
	}

	require.NoError(t, h.BeforeDelegationSharesModified(ctx, del, vals[0]))
	setShares(4)
	require.NoError(t, h.AfterDelegationModified(ctx, del, vals[0]), "an increase")

	require.NoError(t, h.BeforeDelegationSharesModified(ctx, del, vals[0]))
	setShares(2)
	require.ErrorIs(t, h.AfterDelegationModified(ctx, del, vals[0]), types.ErrInsufficientDelegations, "a reduction")

	// Below its locks (3 tokens delegated, 4 locked), a change that leaves
	// the shares as they were is not a reduction.
	require.NoError(t, h.BeforeDelegationSharesModified(ctx, del, vals[0]))
	require.NoError(t, h.AfterDelegationModified(ctx, del, vals[0]), "no change")

	// With no note (it should not happen) a change is checked.
	require.ErrorIs(t, h.AfterDelegationModified(ctx, del, vals[0]), types.ErrInsufficientDelegations)

	require.Equal(t, records, f.storeRecords(t), "every note was deleted")
}
