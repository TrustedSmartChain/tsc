package keeper

import (
	"bytes"
	"context"
	"fmt"

	"cosmossdk.io/collections"

	sdk "github.com/cosmos/cosmos-sdk/types"

	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"

	"github.com/TrustedSmartChain/tsc/v4/x/tscdistro/types"
)

// InitGenesis stores every release and every wallet hold of gs, after
// GenesisState.Validate, in the module's own store. It reads and writes
// nothing of the distro module's, so it does not depend on the order the
// app initialises the two in. A release or a hold that is already stored is
// refused, so a genesis cannot overwrite one.
func (k Keeper) InitGenesis(ctx context.Context, gs *types.GenesisState) error {
	if err := gs.Validate(); err != nil {
		return err
	}
	for i, r := range gs.Releases {
		addr, _, err := k.canonical("operator", r.Operator)
		if err != nil {
			return types.ErrInvalidGenesis.Wrapf("releases[%d]: %s", i, err)
		}
		key := collections.Join(addr, r.HoldStartDate)
		has, err := k.Releases.Has(ctx, key)
		if err != nil {
			return err
		}
		if has {
			return types.ErrInvalidGenesis.Wrapf("releases[%d]: %s is already released for %s", i, distrotypes.DateFromDay(r.HoldStartDate), r.Operator)
		}
		if err := k.Releases.Set(ctx, key, r); err != nil {
			return err
		}
	}
	for i, h := range gs.WalletHolds {
		addr, err := types.ParseWallet("wallet", h.Wallet)
		if err != nil {
			return types.ErrInvalidGenesis.Wrapf("wallet_holds[%d]: %s", i, err)
		}
		has, err := k.WalletHolds.Has(ctx, addr)
		if err != nil {
			return err
		}
		if has {
			return types.ErrInvalidGenesis.Wrapf("wallet_holds[%d]: %s is already on hold", i, h.Wallet)
		}
		if err := k.WalletHolds.Set(ctx, addr, h); err != nil {
			return err
		}
	}
	return nil
}

// ExportGenesis returns every release and every wallet hold, each in key
// order. It fails if a stored record does not match its key.
func (k Keeper) ExportGenesis(ctx context.Context) (*types.GenesisState, error) {
	gs := types.DefaultGenesis()
	err := k.Releases.Walk(ctx, nil, func(key collections.Pair[sdk.AccAddress, uint32], r types.NanoRewardRelease) (bool, error) {
		addr, _, err := k.canonical("operator", r.Operator)
		if err != nil {
			return true, err
		}
		if !bytes.Equal(addr, key.K1()) || r.HoldStartDate != key.K2() {
			return true, fmt.Errorf("the Nano reward release stored under (%s, %d) is for (%s, %d)", key.K1(), key.K2(), r.Operator, r.HoldStartDate)
		}
		gs.Releases = append(gs.Releases, r)
		return false, nil
	})
	if err != nil {
		return nil, err
	}
	err = k.WalletHolds.Walk(ctx, nil, func(key sdk.AccAddress, h types.WalletHold) (bool, error) {
		addr, err := types.ParseWallet("wallet", h.Wallet)
		if err != nil {
			return true, err
		}
		if !bytes.Equal(addr, key) {
			return true, fmt.Errorf("the wallet hold stored under %s is for %s", key, h.Wallet)
		}
		gs.WalletHolds = append(gs.WalletHolds, h)
		return false, nil
	})
	if err != nil {
		return nil, err
	}
	return gs, nil
}
