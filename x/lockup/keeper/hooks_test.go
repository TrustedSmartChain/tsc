package keeper_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/math"

	"github.com/TrustedSmartChain/tsc/v4/x/lockup/types"
)

// The lock check in the staking hooks refuses only inside a transaction (a
// context carrying tx bytes). Outside one (BeginBlock slashing, EndBlock,
// genesis, an upgrade handler) it never refuses, so a slash always goes
// through.
func TestHooksRefuseOnlyInsideATransaction(t *testing.T) {
	f := setupLockupTest(t)
	del := f.addrs[0]
	vals, total := f.addDelegations(t, del, 2, 2) // 6 tokens
	require.NoError(t, f.k.SetLockByAddress(f.ctx, del, &types.Lock{UnlockDate: "2027-06-01", Amount: total.Add(math.OneInt())}))
	h := f.k.Hooks()

	require.ErrorIs(t, h.AfterDelegationModified(f.inTx(), del, vals[0]), types.ErrInsufficientDelegations)
	require.ErrorIs(t, h.BeforeDelegationRemoved(f.inTx(), del, vals[0]), types.ErrInsufficientDelegations)

	require.NoError(t, h.AfterDelegationModified(f.ctx, del, vals[0]))
	require.NoError(t, h.BeforeDelegationRemoved(f.ctx, del, vals[0]))
	require.NoError(t, h.BeforeValidatorSlashed(f.ctx, vals[0], math.LegacyNewDecWithPrec(5, 2)))
}
