package keeper_test

import (
	"encoding/binary"
	"fmt"
	"math/rand"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/query"

	"github.com/TrustedSmartChain/tsc/v4/x/lockup/keeper"
	"github.com/TrustedSmartChain/tsc/v4/x/lockup/types"
)

// lockupView is everything a caller can observe of the active locks: each
// account's locked amount, the total_locked_amount query and the
// active_locks query.
type lockupView struct {
	locked      map[string]string
	totalLocked string
	activeLocks []types.ActiveLockResource
}

func (f *testFixture) view(t *testing.T, ctx sdk.Context, addrs []sdk.AccAddress) lockupView {
	t.Helper()
	v := lockupView{locked: map[string]string{}}
	for _, a := range addrs {
		l, err := f.k.GetLockedAmountByAddress(ctx, a)
		require.NoError(t, err)
		v.locked[a.String()] = l.String()
	}
	total, err := f.queryServer.TotalLockedAmount(ctx, &types.QueryTotalLockedAmountRequest{})
	require.NoError(t, err)
	v.totalLocked = total.TotalLocked.String()
	active, err := f.queryServer.ActiveLocks(ctx, &types.QueryActiveLocksRequest{Pagination: &query.PageRequest{Limit: 1 << 20}})
	require.NoError(t, err)
	v.activeLocks = active.Locks
	return v
}

func (f *testFixture) queueLen(t *testing.T) int {
	t.Helper()
	gs, err := f.k.ExportGenesis(f.ctx)
	require.NoError(t, err)
	return len(gs.ExpirationQueue)
}

// lockOn writes a lock the way MsgLock does (the account's list and the
// queue), whatever the block's day, so tests can make locks that are already
// expired.
func (f *testFixture) lockOn(t *testing.T, addr sdk.AccAddress, date string, amt int64) {
	t.Helper()
	d, err := time.Parse(time.DateOnly, date)
	require.NoError(t, err)
	l, idx, found := f.k.GetLockByAddressAndDate(f.ctx, addr, date)
	if found {
		require.NoError(t, f.k.UpdateLockByAddressAndIndex(f.ctx, addr, idx, &types.Lock{UnlockDate: date, Amount: l.Amount.AddRaw(amt)}))
	} else {
		require.NoError(t, f.k.SetLockByAddress(f.ctx, addr, &types.Lock{UnlockDate: date, Amount: math.NewInt(amt)}))
	}
	require.NoError(t, f.k.AddToExpirationQueue(f.ctx, d, addr, math.NewInt(amt)))
}

// An entry is pruned exactly when types.IsLocked stops counting its lock:
// from the first second of its unlock date (UTC), not a second earlier.
func TestPruneDayBoundary(t *testing.T) {
	f := setupLockupTest(t)
	a := f.addrs[0]
	f.lockOn(t, a, "2027-01-15", 10)
	f.lockOn(t, a, "2027-01-16", 20)

	at := func(ts time.Time) sdk.Context { return f.ctx.WithBlockTime(ts) }

	n, err := f.k.PruneExpiredLocks(at(time.Date(2027, 1, 14, 23, 59, 59, 0, time.UTC)), keeper.MaxPrunedPerBlock)
	require.NoError(t, err)
	require.Zero(t, n)
	locks, err := f.k.GetLocksByAddress(f.ctx, a)
	require.NoError(t, err)
	require.Len(t, locks, 2)

	// In a time zone ahead of UTC the block time is already the 15th
	// locally; the day is the UTC day.
	n, err = f.k.PruneExpiredLocks(at(time.Date(2027, 1, 15, 1, 0, 0, 0, time.FixedZone("ahead", 3*3600))), keeper.MaxPrunedPerBlock)
	require.NoError(t, err)
	require.Zero(t, n)

	n, err = f.k.PruneExpiredLocks(at(time.Date(2027, 1, 15, 0, 0, 0, 0, time.UTC)), keeper.MaxPrunedPerBlock)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	locks, err = f.k.GetLocksByAddress(f.ctx, a)
	require.NoError(t, err)
	require.Equal(t, []*types.Lock{{UnlockDate: "2027-01-16", Amount: math.NewInt(20)}}, locks)
	require.Equal(t, 1, f.queueLen(t))

	n, err = f.k.PruneExpiredLocks(at(time.Date(2027, 1, 16, 0, 0, 0, 0, time.UTC)), keeper.MaxPrunedPerBlock)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Empty(t, f.storeRecords(t), "the emptied list's key is deleted")

	// A queue entry at a time of day (genesis can hold one) is counted by
	// total_locked_amount until that second has passed the start of the
	// block's day, so it stays until the next day.
	f.lockOn(t, a, "2027-02-01", 7)
	require.NoError(t, f.k.AddToExpirationQueue(f.ctx, time.Date(2027, 2, 1, 0, 0, 1, 0, time.UTC), a, math.NewInt(3)))
	day := at(time.Date(2027, 2, 1, 12, 0, 0, 0, time.UTC))
	before := f.view(t, day, []sdk.AccAddress{a})
	require.Equal(t, "3stake", before.totalLocked)
	n, err = f.k.PruneExpiredLocks(day, keeper.MaxPrunedPerBlock)
	require.NoError(t, err)
	require.Equal(t, 1, n, "only the midnight entry")
	require.Equal(t, before, f.view(t, day, []sdk.AccAddress{a}))
	n, err = f.k.PruneExpiredLocks(at(time.Date(2027, 2, 2, 0, 0, 0, 0, time.UTC)), keeper.MaxPrunedPerBlock)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Empty(t, f.storeRecords(t))
}

// At most limit entries go in one call, oldest first; the rest wait for the
// next calls.
func TestPruneLimit(t *testing.T) {
	f := setupLockupTest(t)
	for i := 0; i < 250; i++ {
		f.lockOn(t, f.addrs[i%3], time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, i).Format(time.DateOnly), 1)
	}
	f.lockOn(t, f.addrs[0], "2027-06-01", 5)
	ctx := f.ctx.WithBlockTime(testBlockTime)
	for _, want := range []int{100, 100, 50, 0} {
		n, err := f.k.PruneExpiredLocks(ctx, keeper.MaxPrunedPerBlock)
		require.NoError(t, err)
		require.Equal(t, want, n)
	}
	require.Equal(t, 1, f.queueLen(t))
	gs, err := f.k.ExportGenesis(f.ctx)
	require.NoError(t, err)
	require.Equal(t, []types.AddressLocks{{Address: f.addrs[0].String(), Locks: []*types.Lock{{UnlockDate: "2027-06-01", Amount: math.NewInt(5)}}}}, gs.Locks)
}

// Pruning never changes what a caller sees of the active locks, whatever the
// locks and the block times, and leaves the two stores in step: every
// remaining queue entry and every remaining lock is one that is still
// active, or one pruning has not reached yet.
func TestPruneNeverChangesActiveLocks(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	for round := 0; round < 20; round++ {
		f := setupLockupTest(t)
		start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
		for i := 0; i < 60; i++ {
			day := start.AddDate(0, 0, r.Intn(90))
			addr := f.addrs[r.Intn(3)]
			f.lockOn(t, addr, day.Format(time.DateOnly), int64(1+r.Intn(1000)))
			if r.Intn(4) == 0 {
				// An entry at a time of day, as genesis can hold.
				require.NoError(t, f.k.AddToExpirationQueue(f.ctx, day.Add(time.Duration(1+r.Intn(86399))*time.Second), addr, math.NewInt(int64(1+r.Intn(9)))))
			}
		}
		now := start
		for step := 0; step < 30; step++ {
			now = now.Add(time.Duration(r.Intn(4*24*3600)) * time.Second)
			ctx := f.ctx.WithBlockTime(now)
			before := f.view(t, ctx, f.addrs)
			_, err := f.k.PruneExpiredLocks(ctx, 1+r.Intn(10))
			require.NoError(t, err)
			require.Equal(t, before, f.view(t, ctx, f.addrs), "round %d step %d at %s", round, step, now)
		}
		// Run to the end: everything expired is gone from both stores.
		ctx := f.ctx.WithBlockTime(start.AddDate(1, 0, 0))
		for {
			n, err := f.k.PruneExpiredLocks(ctx, keeper.MaxPrunedPerBlock)
			require.NoError(t, err)
			if n == 0 {
				break
			}
		}
		require.Empty(t, f.storeRecords(t), "round %d", round)
	}
}

// Odd records (the ones the genesis test seeds, and worse) never make
// pruning fail or panic, and never cost an active lock.
func TestPruneOddRecords(t *testing.T) {
	f := setupLockupTest(t)
	f.seedLocks(t)
	store := f.ctx.KVStore(f.storeKey)
	queueKey := func(unix uint64, rest []byte) []byte {
		k := append([]byte(nil), types.LocksByDateKey...)
		k = binary.BigEndian.AppendUint64(k, unix)
		return append(k, rest...)
	}
	old := uint64(time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC).Unix())
	odd := f.addrs[2]
	// A short key, a key with no address, an amount that does not decode,
	// an entry whose account has a lock of another amount, one whose
	// account's list does not decode, and an entry at a time of day.
	store.Set(append(append([]byte(nil), types.LocksByDateKey...), 0x00), []byte("x"))
	store.Set(queueKey(old, nil), []byte("x"))
	store.Set(queueKey(old+1, odd), []byte("not a number"))
	require.NoError(t, f.k.SetLockByAddress(f.ctx, odd, &types.Lock{UnlockDate: "2025-06-02", Amount: math.NewInt(77)}))
	store.Set(queueKey(old+86400, odd), []byte("1"))
	broken := sdk.AccAddress([]byte("broken-account-addr0"))
	store.Set(f.k.GetLocksByAddressKey(broken), []byte{0xff, 0xff, 0xff})
	store.Set(queueKey(old+2*86400, broken), []byte("5"))
	store.Set(queueKey(old+3*86400+3600, odd), []byte("5"))

	views := func() lockupView {
		v := lockupView{locked: map[string]string{}}
		for _, a := range f.addrs {
			l, err := f.k.GetLockedAmountByAddress(f.ctx, a)
			require.NoError(t, err)
			v.locked[a.String()] = l.String()
		}
		total, err := f.queryServer.TotalLockedAmount(f.ctx, &types.QueryTotalLockedAmountRequest{})
		require.NoError(t, err)
		v.totalLocked = total.TotalLocked.String()
		return v
	}
	before := views()

	require.NotPanics(t, func() {
		n, err := f.k.PruneExpiredLocks(f.ctx, keeper.MaxPrunedPerBlock)
		require.NoError(t, err)
		require.Equal(t, 7, n, "the six odd entries and the seed's expired one")
	})
	require.Equal(t, before, views())

	// The queue now holds only active entries; the broken list is left as
	// it was; the odd account keeps its never-queued expired lock and its
	// zero lock (no queue entry reaches them) and lost the pruned ones.
	_, err := f.k.ExportGenesis(f.ctx)
	require.Error(t, err, "the broken list still does not decode")
	store.Delete(f.k.GetLocksByAddressKey(broken))
	gs, err := f.k.ExportGenesis(f.ctx)
	require.NoError(t, err)
	for _, e := range gs.ExpirationQueue {
		require.True(t, e.UnlockTime.After(testBlockTime), "%s %s", e.Address, e.UnlockTime)
	}
	locks, err := f.k.GetLocksByAddress(f.ctx, odd)
	require.NoError(t, err)
	var dates []string
	for _, l := range locks {
		dates = append(dates, fmt.Sprintf("%s=%s", l.UnlockDate, l.Amount))
	}
	require.Equal(t, []string{"2026-01-01=5", "2027-02-02=0"}, dates)
}
