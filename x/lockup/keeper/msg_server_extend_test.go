package keeper_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/TrustedSmartChain/tsc/v4/x/lockup/types"
)

// extendFixture: addrs[0] has 9,000 delegated and locks of 3,000 until
// 2027-01-15 and 2,000 until 2027-06-01.
func extendFixture(t *testing.T) (*testFixture, sdk.AccAddress) {
	t.Helper()
	f := setupLockupTest(t)
	del := f.addrs[0]
	f.addDelegations(t, del, 3, 2_000)
	for date, amt := range map[string]int64{"2027-01-15": 3_000, "2027-06-01": 2_000} {
		_, err := f.msgServer.Lock(f.ctx, &types.MsgLock{Address: del.String(), UnlockDate: date, Amount: sdk.NewInt64Coin(f.bondDenom(t), amt)})
		require.NoError(t, err)
	}
	return f, del
}

func (f *testFixture) extend(t *testing.T, del sdk.AccAddress, from, to string, amt int64) error {
	t.Helper()
	// A cache context, as a tx's: a refused message writes nothing.
	ctx, write := f.ctx.CacheContext()
	_, err := f.msgServer.Extend(ctx, &types.MsgExtend{Address: del.String(), Extensions: []*types.Extension{
		{FromDate: from, ToDate: to, Amount: sdk.NewInt64Coin(f.bondDenom(t), amt)},
	}})
	if err == nil {
		write()
	}
	return err
}

func (f *testFixture) locksOf(t *testing.T, del sdk.AccAddress) map[string]int64 {
	t.Helper()
	locks, err := f.k.GetLocksByAddress(f.ctx, del)
	require.NoError(t, err)
	out := map[string]int64{}
	for _, l := range locks {
		out[l.UnlockDate] = l.Amount.Int64()
	}
	return out
}

func (f *testFixture) queueOf(t *testing.T, del sdk.AccAddress) map[string]int64 {
	t.Helper()
	gs, err := f.k.ExportGenesis(f.ctx)
	require.NoError(t, err)
	out := map[string]int64{}
	for _, e := range gs.ExpirationQueue {
		if e.Address == del.String() {
			out[e.UnlockTime.Format(time.DateOnly)] = e.Amount.Int64()
		}
	}
	return out
}

func TestExtendActiveLock(t *testing.T) {
	t.Run("whole lock to a new date", func(t *testing.T) {
		f, del := extendFixture(t)
		require.NoError(t, f.extend(t, del, "2027-01-15", "2027-03-01", 3_000))
		want := map[string]int64{"2027-03-01": 3_000, "2027-06-01": 2_000}
		require.Equal(t, want, f.locksOf(t, del))
		require.Equal(t, want, f.queueOf(t, del))
	})
	t.Run("partial amount", func(t *testing.T) {
		f, del := extendFixture(t)
		require.NoError(t, f.extend(t, del, "2027-01-15", "2027-03-01", 1_000))
		want := map[string]int64{"2027-01-15": 2_000, "2027-03-01": 1_000, "2027-06-01": 2_000}
		require.Equal(t, want, f.locksOf(t, del))
		require.Equal(t, want, f.queueOf(t, del))
	})
	t.Run("merge into the lock on the target date", func(t *testing.T) {
		f, del := extendFixture(t)
		require.NoError(t, f.extend(t, del, "2027-01-15", "2027-06-01", 1_000))
		want := map[string]int64{"2027-01-15": 2_000, "2027-06-01": 3_000}
		require.Equal(t, want, f.locksOf(t, del))
		require.Equal(t, want, f.queueOf(t, del))
	})
	t.Run("fully delegated account", func(t *testing.T) {
		f, del := extendFixture(t)
		_, err := f.msgServer.Lock(f.ctx, &types.MsgLock{Address: del.String(), UnlockDate: "2027-06-01", Amount: sdk.NewInt64Coin(f.bondDenom(t), 4_000)})
		require.NoError(t, err)
		locked, err := f.k.GetLockedAmountByAddress(f.ctx, del)
		require.NoError(t, err)
		require.Equal(t, math.NewInt(9_000), *locked, "locks equal delegations")
		require.NoError(t, f.extend(t, del, "2027-06-01", "2027-12-01", 6_000))
		require.Equal(t, map[string]int64{"2027-01-15": 3_000, "2027-12-01": 6_000}, f.locksOf(t, del))
	})
}

// An expired lock (not counted by GetLockedAmountByAddress on the block's
// day) cannot be extended.
func TestExtendRefusesExpiredLock(t *testing.T) {
	f, del := extendFixture(t)
	before := f.locksOf(t, del)
	for _, day := range []time.Time{
		time.Date(2027, 1, 15, 0, 0, 0, 0, time.UTC),  // the unlock date itself
		time.Date(2027, 1, 15, 23, 0, 0, 0, time.UTC), // later that day
		time.Date(2027, 2, 1, 9, 0, 0, 0, time.UTC),
	} {
		f.ctx = f.ctx.WithBlockTime(day)
		err := f.extend(t, del, "2027-01-15", "2027-09-01", 1_000)
		require.ErrorContains(t, err, "is no longer active", day)
		require.Equal(t, before, f.locksOf(t, del))
		require.Equal(t, before, f.queueOf(t, del))
	}
	// The day before, it is still active.
	f.ctx = f.ctx.WithBlockTime(time.Date(2027, 1, 14, 23, 59, 59, 0, time.UTC))
	require.NoError(t, f.extend(t, del, "2027-01-15", "2027-09-01", 1_000))
}

// After the extensions the account's delegations must cover its active
// locks, as MsgLock requires, with the same error.
func TestExtendRequiresDelegationsToCoverLocks(t *testing.T) {
	f, del := extendFixture(t)
	// A slash or an earlier bug left the account with more locked than delegated.
	require.NoError(t, f.k.SetLockByAddress(f.ctx, del, &types.Lock{UnlockDate: "2027-08-01", Amount: math.NewInt(4_001)}))
	before := f.locksOf(t, del)
	err := f.extend(t, del, "2027-01-15", "2027-03-01", 1_000)
	require.ErrorIs(t, err, types.ErrInsufficientDelegations)
	require.Equal(t, before, f.locksOf(t, del))
	// Covered exactly, it passes.
	require.NoError(t, f.k.SetLocksByAddress(f.ctx, del, []*types.Lock{
		{UnlockDate: "2027-01-15", Amount: math.NewInt(3_000)},
		{UnlockDate: "2027-06-01", Amount: math.NewInt(2_000)},
		{UnlockDate: "2027-08-01", Amount: math.NewInt(4_000)},
	}))
	require.NoError(t, f.extend(t, del, "2027-01-15", "2027-03-01", 1_000))
}
