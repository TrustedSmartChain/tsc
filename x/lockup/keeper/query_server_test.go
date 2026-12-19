package keeper_test

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/cosmos/cosmos-sdk/types/query"

	"github.com/TrustedSmartChain/tsc/v4/x/lockup/types"
)

// callQuery runs q and turns a panic into a test failure that says so, so a
// query that panics on its input fails the test instead of crashing it.
func callQuery[T any](t *testing.T, q func() (T, error)) (res T, err error) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("the query panicked: %v", r)
		}
	}()
	return q()
}

// AccountLocks pages over the addresses it is given. An offset at or past the
// end gives an empty page (it used to slice past the end and panic), and an
// offset plus limit past the largest uint64 does not wrap around.
func TestAccountLocksPaging(t *testing.T) {
	f := setupLockupTest(t)
	f.seedLocks(t)
	addrs := f.addrs[0].String() + "," + f.addrs[1].String()
	page := func(offset, limit uint64) (*types.QueryAccountLocksResponse, error) {
		return callQuery(t, func() (*types.QueryAccountLocksResponse, error) {
			return f.queryServer.AccountLocks(f.ctx, &types.QueryAccountLocksRequest{
				Addresses: addrs, Pagination: &query.PageRequest{Offset: offset, Limit: limit},
			})
		})
	}

	res, err := page(0, 0)
	require.NoError(t, err)
	require.Len(t, res.Accounts, 2)
	require.Nil(t, res.Pagination.NextKey)

	res, err = page(1, 1)
	require.NoError(t, err)
	require.Len(t, res.Accounts, 1)
	require.Equal(t, f.addrs[1].String(), res.Accounts[0].Address)

	res, err = page(0, 1)
	require.NoError(t, err)
	require.Len(t, res.Accounts, 1)
	require.Equal(t, []byte{1}, res.Pagination.NextKey, "the next_key placeholder is kept")

	for _, offset := range []uint64{2, 3, 1000, math.MaxUint64} {
		res, err = page(offset, 0)
		require.NoError(t, err, "offset %d", offset)
		require.Empty(t, res.Accounts, "offset %d", offset)
		require.Nil(t, res.Pagination.NextKey)
		require.Equal(t, uint64(2), res.Pagination.Total)
	}

	res, err = page(1, math.MaxUint64)
	require.NoError(t, err)
	require.Len(t, res.Accounts, 1)
	require.Equal(t, f.addrs[1].String(), res.Accounts[0].Address)
	require.Nil(t, res.Pagination.NextKey)
}

// Locks pages over an account's active locks the same way.
func TestLocksPaging(t *testing.T) {
	f := setupLockupTest(t)
	f.seedLocks(t)
	page := func(offset, limit uint64) (*types.QueryLocksResponse, error) {
		return callQuery(t, func() (*types.QueryLocksResponse, error) {
			return f.queryServer.Locks(f.ctx, &types.QueryLocksRequest{
				Address: f.addrs[0].String(), Pagination: &query.PageRequest{Offset: offset, Limit: limit},
			})
		})
	}

	all, err := page(0, 0)
	require.NoError(t, err)
	require.Len(t, all.Locks, 3)

	res, err := page(1, 1)
	require.NoError(t, err)
	require.Equal(t, all.Locks[1:2], res.Locks)
	require.Equal(t, []byte{1}, res.Pagination.NextKey)

	for _, offset := range []uint64{3, 4, math.MaxUint64} {
		res, err = page(offset, 0)
		require.NoError(t, err, "offset %d", offset)
		require.Empty(t, res.Locks, "offset %d", offset)
		require.Nil(t, res.Pagination.NextKey)
		require.Equal(t, uint64(3), res.Pagination.Total)
	}

	res, err = page(2, math.MaxUint64)
	require.NoError(t, err)
	require.Equal(t, all.Locks[2:], res.Locks)
	require.Nil(t, res.Pagination.NextKey)
}

// ActiveLocks starts its iterator at pagination.key. A key outside the
// expiration queue's prefix is refused: it would start in the accounts' lock
// lists and read them as queue entries. A key inside the prefix, such as the
// next_key of a previous page, still pages.
func TestActiveLocksPaginationKey(t *testing.T) {
	f := setupLockupTest(t)
	f.seedLocks(t)
	page := func(key []byte, limit uint64) (*types.QueryActiveLocksResponse, error) {
		return callQuery(t, func() (*types.QueryActiveLocksResponse, error) {
			return f.queryServer.ActiveLocks(f.ctx, &types.QueryActiveLocksRequest{Pagination: &query.PageRequest{Key: key, Limit: limit}})
		})
	}

	all, err := page(nil, 0)
	require.NoError(t, err)
	require.Len(t, all.Locks, 5)

	first, err := page(nil, 2)
	require.NoError(t, err)
	require.Equal(t, all.Locks[:2], first.Locks)
	require.NotNil(t, first.Pagination.NextKey)
	rest, err := page(first.Pagination.NextKey, 0)
	require.NoError(t, err)
	require.Equal(t, all.Locks[2:], rest.Locks)

	for _, key := range [][]byte{
		f.k.GetLocksByAddressKey(f.addrs[0]),
		types.LocksByAddressKey,
		{0x00},
		[]byte("locks_by_dat"),
		[]byte("zzz"),
	} {
		_, err := page(key, 0)
		require.Error(t, err, "key %q", key)
		require.Equal(t, codes.InvalidArgument, status.Code(err), "key %q: %v", key, err)
	}
}
