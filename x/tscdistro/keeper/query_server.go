package keeper

import (
	"context"
	"errors"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"cosmossdk.io/collections"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/query"

	"github.com/TrustedSmartChain/tsc/v4/x/tscdistro/types"
)

var _ types.QueryServer = Querier{}

// Querier is the module's Query service.
type Querier struct {
	Keeper
}

// NewQuerier returns the module's Query service.
func NewQuerier(k Keeper) Querier {
	return Querier{Keeper: k}
}

// NanoRewardReleases returns every release, or the given operator's,
// ordered by operator (its address bytes) and then hold_start_date, a page
// at a time (Technical reference, section 8.3). It reads only the stored
// releases, never the block time, so at a past height it answers as the
// chain did then.
func (q Querier) NanoRewardReleases(ctx context.Context, req *types.QueryNanoRewardReleasesRequest) (*types.QueryNanoRewardReleasesResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "empty request")
	}
	var opts []func(*query.CollectionsPaginateOptions[collections.Pair[sdk.AccAddress, uint32]])
	if req.Operator != "" {
		addr, _, err := q.canonical("operator", req.Operator)
		if err != nil {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
		opts = append(opts, query.WithCollectionPaginationPairPrefix[sdk.AccAddress, uint32](addr))
	}
	releases, pageRes, err := query.CollectionPaginate(ctx, q.Releases, req.Pagination,
		func(_ collections.Pair[sdk.AccAddress, uint32], r types.NanoRewardRelease) (types.NanoRewardRelease, error) {
			return r, nil
		}, opts...)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &types.QueryNanoRewardReleasesResponse{Releases: releases, Pagination: pageRes}, nil
}

// WalletHold returns one wallet's hold, or the NotFound status when it is
// not on hold (Technical reference, section 10). An address that is not a
// wallet a reward can be paid to is InvalidArgument. It reads only the
// stored holds, so at a past height it answers as the chain did then.
func (q Querier) WalletHold(ctx context.Context, req *types.QueryWalletHoldRequest) (*types.QueryWalletHoldResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "empty request")
	}
	addr, err := types.ParseWallet("wallet", req.Wallet)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	h, err := q.Keeper.WalletHolds.Get(ctx, addr)
	if errors.Is(err, collections.ErrNotFound) {
		return nil, status.Errorf(codes.NotFound, "%s is not on hold", req.Wallet)
	}
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &types.QueryWalletHoldResponse{Hold: h}, nil
}

// WalletHolds returns every wallet hold, ordered by wallet (its address
// bytes), a page at a time (Technical reference, section 10). It reads only
// the stored holds.
func (q Querier) WalletHolds(ctx context.Context, req *types.QueryWalletHoldsRequest) (*types.QueryWalletHoldsResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "empty request")
	}
	holds, pageRes, err := query.CollectionPaginate(ctx, q.Keeper.WalletHolds, req.Pagination,
		func(_ sdk.AccAddress, h types.WalletHold) (types.WalletHold, error) {
			return h, nil
		})
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return &types.QueryWalletHoldsResponse{Holds: holds, Pagination: pageRes}, nil
}
