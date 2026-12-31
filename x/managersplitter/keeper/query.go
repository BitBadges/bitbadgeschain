package keeper

import (
	"context"

	"github.com/bitbadges/bitbadgeschain/x/managersplitter/types"

	"github.com/cosmos/cosmos-sdk/runtime"
	"github.com/cosmos/cosmos-sdk/store/v2/prefix"
	"github.com/cosmos/cosmos-sdk/types/query"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

func (k Keeper) Params(c context.Context, req *types.QueryParamsRequest) (*types.QueryParamsResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "invalid request")
	}
	ctx := sdk.UnwrapSDKContext(c)

	return &types.QueryParamsResponse{Params: k.GetParams(ctx)}, nil
}

func (k Keeper) GetParams(ctx sdk.Context) types.Params {
	// For now, return default params
	// In the future, if params are stored, retrieve them here
	return types.DefaultParams()
}

func (k Keeper) ManagerSplitter(c context.Context, req *types.QueryGetManagerSplitterRequest) (*types.QueryGetManagerSplitterResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "invalid request")
	}
	ctx := sdk.UnwrapSDKContext(c)

	managerSplitter, found := k.GetManagerSplitterFromStore(ctx, req.Address)
	if !found {
		return nil, status.Error(codes.NotFound, "manager splitter not found")
	}

	return &types.QueryGetManagerSplitterResponse{ManagerSplitter: managerSplitter}, nil
}

const (
	maxQueryPageLimit  uint64 = 100
	maxQueryPageOffset uint64 = 1000
)

func sanitizePageRequest(pageReq *query.PageRequest) (*query.PageRequest, error) {
	if pageReq == nil {
		return &query.PageRequest{
			Limit: maxQueryPageLimit,
		}, nil
	}
	if pageReq.Offset > maxQueryPageOffset {
		return nil, status.Error(codes.InvalidArgument, "pagination offset exceeds maximum; use key-based pagination")
	}
	sanitized := *pageReq
	if sanitized.Limit == 0 || sanitized.Limit > maxQueryPageLimit {
		sanitized.Limit = maxQueryPageLimit
	}
	return &sanitized, nil
}

func (k Keeper) AllManagerSplitters(c context.Context, req *types.QueryAllManagerSplittersRequest) (*types.QueryAllManagerSplittersResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "invalid request")
	}
	pageReq, err := sanitizePageRequest(req.Pagination)
	if err != nil {
		return nil, err
	}

	ctx := sdk.UnwrapSDKContext(c)

	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	msStore := prefix.NewStore(storeAdapter, ManagerSplitterKey)

	var managerSplitters []*types.ManagerSplitter
	pageRes, err := query.Paginate(msStore, pageReq, func(_ []byte, value []byte) error {
		var ms types.ManagerSplitter
		if err := k.cdc.Unmarshal(value, &ms); err != nil {
			return err
		}
		managerSplitters = append(managerSplitters, &ms)
		return nil
	})
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}

	return &types.QueryAllManagerSplittersResponse{
		ManagerSplitters: managerSplitters,
		Pagination:       pageRes,
	}, nil
}

