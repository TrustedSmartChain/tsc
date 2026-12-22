package keeper

import (
	"context"
	"encoding/binary"
	"fmt"
	"time"

	"github.com/cosmos/cosmos-sdk/telemetry"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/TrustedSmartChain/tsc/v4/x/lockup/types"
)

// MaxPrunedPerBlock is the most expiration queue entries the EndBlocker
// prunes in one block. It bounds the work of every block; a backlog (the
// expired locks a chain holds when pruning starts) clears over several
// blocks.
const MaxPrunedPerBlock = 100

// EndBlocker prunes expired locks; see PruneExpiredLocks.
func (k Keeper) EndBlocker(ctx context.Context) error {
	defer telemetry.ModuleMeasureSince(types.ModuleName, telemetry.Now(), telemetry.MetricKeyEndBlocker)
	n, err := k.PruneExpiredLocks(ctx, MaxPrunedPerBlock)
	incr(ctx, MetricPruned, n)
	return err
}

// PruneExpiredLocks deletes up to limit expiration queue entries that are no
// longer locked on the block's UTC day, in queue (unlock time) order, and
// removes each entry's lock from its account's list, deleting the list when
// it becomes empty, so the two stores stay in step. It returns how many queue
// entries it deleted.
//
// An entry is pruned only when its unlock time is at or before the start of
// the block's UTC day: exactly the entries types.IsLocked no longer counts on
// that day. The lock removed from the account's list is the one dated on the
// entry's day, and it is removed only if types.IsLocked also says it is no
// longer locked. So pruning never changes an account's locked amount, the
// total_locked_amount query or the active_locks query.
//
// What a stored record holds never makes it fail or panic; only a failure of
// the store itself is returned:
//   - a queue key too short to hold an unlock time, or with no address, is
//     deleted and logged: no write path makes one, nothing can read it, and
//     left in place it would be collected again every block;
//   - the entry's amount is not read: the entry is expired whatever it holds,
//     and the lock removed is found by date, so an amount that differs from
//     the lock's, or does not decode, changes nothing;
//   - an account with no lock on the entry's date (another entry of the same
//     day removed it, or an earlier bug lost it) has only the entry deleted;
//   - an account whose list does not decode keeps its list untouched and has
//     the entry deleted, logged.
//
// Entries are collected first and the iterator closed before any delete.
func (k Keeper) PruneExpiredLocks(ctx context.Context, limit int) (int, error) {
	sdkCtx := sdk.UnwrapSDKContext(ctx)
	blockTime := sdkCtx.BlockTime().UTC()
	blockDay := time.Date(blockTime.Year(), blockTime.Month(), blockTime.Day(), 0, 0, 0, 0, time.UTC)
	if blockDay.Unix() < 0 || limit <= 0 {
		return 0, nil
	}

	store := k.storeService.OpenKVStore(ctx)
	end := make([]byte, 0, len(types.LocksByDateKey)+8)
	end = append(end, types.LocksByDateKey...)
	end = binary.BigEndian.AppendUint64(end, uint64(blockDay.Unix())+1)

	iter, err := store.Iterator(types.LocksByDateKey, end)
	if err != nil {
		return 0, err
	}
	var keys [][]byte
	for ; iter.Valid() && len(keys) < limit; iter.Next() {
		keys = append(keys, append([]byte(nil), iter.Key()...))
	}
	if err := iter.Close(); err != nil {
		return 0, err
	}

	prefixLen := len(types.LocksByDateKey)
	for _, key := range keys {
		if err := store.Delete(key); err != nil {
			return 0, err
		}
		if len(key) <= prefixLen+8 {
			k.logger.Error("pruned a malformed expiration queue key", "key", fmt.Sprintf("%X", key))
			continue
		}
		unlock := time.Unix(int64(binary.BigEndian.Uint64(key[prefixLen:prefixLen+8])), 0).UTC()
		addr := sdk.AccAddress(key[prefixLen+8:])
		if err := k.removeExpiredLock(ctx, blockDay, addr, unlock.Format(time.DateOnly)); err != nil {
			return 0, err
		}
	}
	return len(keys), nil
}

// removeExpiredLock removes from addr's list every lock dated date that
// types.IsLocked says is no longer locked on blockDay (a list holds one lock
// per date; a second one could only come from an earlier bug).
func (k Keeper) removeExpiredLock(ctx context.Context, blockDay time.Time, addr sdk.AccAddress, date string) error {
	store := k.storeService.OpenKVStore(ctx)
	key := k.GetLocksByAddressKey(addr)
	bz, err := store.Get(key)
	if err != nil {
		return err
	}
	if bz == nil {
		return nil
	}
	locks, err := decodeLocks(bz)
	if err != nil {
		k.logger.Error("pruning an expired lock: the account's locks do not decode; left as they are", "address", addr.String(), "date", date, "error", err.Error())
		return nil
	}
	kept := make([]*types.Lock, 0, len(locks.Locks))
	removed := false
	for _, lock := range locks.Locks {
		if lock != nil && lock.UnlockDate == date && !types.IsLocked(blockDay, lock.UnlockDate) {
			removed = true
			continue
		}
		kept = append(kept, lock)
	}
	if !removed {
		return nil
	}
	if len(kept) == 0 {
		return store.Delete(key)
	}
	bz, err = (&types.Locks{Locks: kept}).Marshal()
	if err != nil {
		return err
	}
	return store.Set(key, bz)
}

// decodeLocks decodes a stored lock list, returning an error, never
// panicking, whatever the bytes are.
func decodeLocks(bz []byte) (locks types.Locks, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("decoding locks: %v", r)
		}
	}()
	err = locks.Unmarshal(bz)
	return locks, err
}
