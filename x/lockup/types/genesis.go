package types

import (
	"fmt"
	"time"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

// DefaultIndex is the default global index
const DefaultIndex uint64 = 1

// DefaultGenesis returns the default genesis state: no locks.
func DefaultGenesis() *GenesisState {
	return &GenesisState{
		Locks:           []AddressLocks{},
		ExpirationQueue: []ExpirationQueueEntry{},
	}
}

// Validate checks the genesis state's structure only: valid addresses, no
// address twice, unlock dates that parse, each address's locks sorted by
// unlock date with one lock per date (as the store keeps them), no
// expiration queue entry twice, unlock times the queue's key can hold, and
// amounts that are set and not negative.
//
// It does not require the locks and the expiration queue to agree with each
// other, nor locks to be covered by delegations: an export of a live chain
// must import, whatever earlier bugs left in its stores.
func (gs GenesisState) Validate() error {
	seenAddr := make(map[string]struct{}, len(gs.Locks))
	for i, al := range gs.Locks {
		addr, err := sdk.AccAddressFromBech32(al.Address)
		if err != nil {
			return fmt.Errorf("locks[%d]: invalid address %q: %w", i, al.Address, err)
		}
		if _, dup := seenAddr[string(addr)]; dup {
			return fmt.Errorf("locks[%d]: address %s appears twice", i, al.Address)
		}
		seenAddr[string(addr)] = struct{}{}

		var prev time.Time
		for j, lock := range al.Locks {
			if lock == nil {
				return fmt.Errorf("locks[%d] (%s): lock %d is empty", i, al.Address, j)
			}
			date, err := time.Parse(time.DateOnly, lock.UnlockDate)
			if err != nil {
				return fmt.Errorf("locks[%d] (%s): lock %d: invalid unlock date %q: %w", i, al.Address, j, lock.UnlockDate, err)
			}
			if j > 0 && !date.After(prev) {
				return fmt.Errorf("locks[%d] (%s): lock %d: unlock date %s is not after the previous lock's %s", i, al.Address, j, lock.UnlockDate, al.Locks[j-1].UnlockDate)
			}
			prev = date
			if lock.Amount.IsNil() {
				return fmt.Errorf("locks[%d] (%s): lock %d (%s): amount is not set", i, al.Address, j, lock.UnlockDate)
			}
			if lock.Amount.IsNegative() {
				return fmt.Errorf("locks[%d] (%s): lock %d (%s): negative amount %s", i, al.Address, j, lock.UnlockDate, lock.Amount)
			}
		}
	}

	type queueKey struct {
		unix int64
		addr string
	}
	seenQueue := make(map[queueKey]struct{}, len(gs.ExpirationQueue))
	for i, e := range gs.ExpirationQueue {
		addr, err := sdk.AccAddressFromBech32(e.Address)
		if err != nil {
			return fmt.Errorf("expiration_queue[%d]: invalid address %q: %w", i, e.Address, err)
		}
		// The queue key holds whole Unix seconds, unsigned.
		if e.UnlockTime.Unix() < 0 || e.UnlockTime.Nanosecond() != 0 {
			return fmt.Errorf("expiration_queue[%d] (%s): unlock time %s is not a whole second at or after 1970-01-01", i, e.Address, e.UnlockTime)
		}
		k := queueKey{e.UnlockTime.Unix(), string(addr)}
		if _, dup := seenQueue[k]; dup {
			return fmt.Errorf("expiration_queue[%d]: entry for %s at %s appears twice", i, e.Address, e.UnlockTime.UTC())
		}
		seenQueue[k] = struct{}{}
		if e.Amount.IsNil() {
			return fmt.Errorf("expiration_queue[%d] (%s, %s): amount is not set", i, e.Address, e.UnlockTime.UTC())
		}
		if e.Amount.IsNegative() {
			return fmt.Errorf("expiration_queue[%d] (%s, %s): negative amount %s", i, e.Address, e.UnlockTime.UTC(), e.Amount)
		}
	}

	return nil
}
