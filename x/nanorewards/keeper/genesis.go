package keeper

import (
	"bytes"
	"context"
	"fmt"

	"cosmossdk.io/collections"

	sdk "github.com/cosmos/cosmos-sdk/types"

	distrotypes "github.com/nodelabs-sdk/nodelabs/x/distro/types"

	"github.com/TrustedSmartChain/tsc/v4/x/nanorewards/types"
)

// InitGenesis stores every release of gs, after GenesisState.Validate. The
// releases are kept in the distro store but are not part of the distro
// module's genesis, so they come back only through this module's. The
// distro module's InitGenesis does not clear its store; only
// ReplaceEarlierModule, which the v4.3 upgrade runs, deletes every key in
// it. The app initialises this module after the distro module by
// convention; the code does not depend on the order. A release that is
// already stored is refused, so a genesis cannot overwrite one.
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
	return nil
}

// ExportGenesis returns every release, in key order. It fails if a stored
// record does not match its key.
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
	return gs, nil
}
