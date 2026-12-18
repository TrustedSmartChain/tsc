package keeper

import (
	"context"
	"encoding/binary"
	"fmt"
	"time"

	"cosmossdk.io/math"
	storeprefix "cosmossdk.io/store/types"

	"github.com/cosmos/cosmos-sdk/codec"
	sdk "github.com/cosmos/cosmos-sdk/types"

	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"

	corestore "cosmossdk.io/core/store"
	"cosmossdk.io/log"

	"github.com/TrustedSmartChain/tsc/v4/x/lockup/types"
)

type Keeper struct {
	cdc          codec.BinaryCodec
	storeService corestore.KVStoreService
	logger       log.Logger

	authority string

	accountKeeper types.AccountKeeper
	bankKeeper    types.BankKeeper
	stakingKeeper types.StakingKeeper
}

// NewKeeper creates a new Keeper instance
func NewKeeper(
	cdc codec.BinaryCodec,
	storeService corestore.KVStoreService,
	logger log.Logger,
	authority string,
	accountKeeper types.AccountKeeper,
	bankKeeper types.BankKeeper,
	stakingKeeper types.StakingKeeper,
) Keeper {
	logger = logger.With(log.ModuleKey, "x/"+types.ModuleName)

	if authority == "" {
		authority = authtypes.NewModuleAddress(govtypes.ModuleName).String()
	}

	k := Keeper{
		cdc:          cdc,
		storeService: storeService,
		logger:       logger,

		authority: authority,

		accountKeeper: accountKeeper,
		bankKeeper:    bankKeeper,
		stakingKeeper: stakingKeeper,
	}

	return k
}

func (k Keeper) Logger() log.Logger {
	return k.logger
}

// InitGenesis writes the module's two stores from a genesis state, each
// record as written: every account's locks (locks by address) and every
// expiration queue entry (locks by date). The state is validated first
// (GenesisState.Validate); the two lists are not required to agree.
func (k *Keeper) InitGenesis(ctx context.Context, data *types.GenesisState) error {
	if err := data.Validate(); err != nil {
		return err
	}
	store := k.storeService.OpenKVStore(ctx)

	for _, al := range data.Locks {
		addr, err := sdk.AccAddressFromBech32(al.Address)
		if err != nil {
			return err
		}
		if len(al.Locks) == 0 {
			continue
		}
		bz, err := (&types.Locks{Locks: al.Locks}).Marshal()
		if err != nil {
			return err
		}
		if err := store.Set(k.GetLocksByAddressKey(addr), bz); err != nil {
			return err
		}
	}

	for _, e := range data.ExpirationQueue {
		addr, err := sdk.AccAddressFromBech32(e.Address)
		if err != nil {
			return err
		}
		bz, err := e.Amount.Marshal()
		if err != nil {
			return err
		}
		if err := store.Set(k.GetLockExpirationKey(e.UnlockTime, addr), bz); err != nil {
			return err
		}
	}

	return nil
}

// ExportGenesis reads the module's two stores in store order: every account's
// locks as stored, and every expiration queue entry, expired or not.
func (k *Keeper) ExportGenesis(ctx context.Context) (*types.GenesisState, error) {
	gs := types.DefaultGenesis()
	store := k.storeService.OpenKVStore(ctx)

	if err := k.exportLocks(store, gs); err != nil {
		return nil, err
	}
	if err := k.exportExpirationQueue(store, gs); err != nil {
		return nil, err
	}

	return gs, nil
}

func (k *Keeper) exportLocks(store corestore.KVStore, gs *types.GenesisState) error {
	iter, err := store.Iterator(types.LocksByAddressKey, storeprefix.PrefixEndBytes(types.LocksByAddressKey))
	if err != nil {
		return err
	}
	defer iter.Close()
	for ; iter.Valid(); iter.Next() {
		addr := sdk.AccAddress(iter.Key()[len(types.LocksByAddressKey):])
		var locks types.Locks
		if err := locks.Unmarshal(iter.Value()); err != nil {
			return fmt.Errorf("locks of %s: %w", addr, err)
		}
		gs.Locks = append(gs.Locks, types.AddressLocks{Address: addr.String(), Locks: locks.Locks})
	}
	return nil
}

func (k *Keeper) exportExpirationQueue(store corestore.KVStore, gs *types.GenesisState) error {
	iter, err := store.Iterator(types.LocksByDateKey, storeprefix.PrefixEndBytes(types.LocksByDateKey))
	if err != nil {
		return err
	}
	defer iter.Close()
	for ; iter.Valid(); iter.Next() {
		key := iter.Key()[len(types.LocksByDateKey):]
		if len(key) < 8 {
			return fmt.Errorf("expiration queue key %x is too short", iter.Key())
		}
		unlockTime := time.Unix(int64(binary.BigEndian.Uint64(key[:8])), 0).UTC()
		addr := sdk.AccAddress(key[8:])
		var amount math.Int
		if err := amount.Unmarshal(iter.Value()); err != nil {
			return fmt.Errorf("expiration queue entry of %s at %s: %w", addr, unlockTime, err)
		}
		gs.ExpirationQueue = append(gs.ExpirationQueue, types.ExpirationQueueEntry{UnlockTime: unlockTime, Address: addr.String(), Amount: amount})
	}
	return nil
}
