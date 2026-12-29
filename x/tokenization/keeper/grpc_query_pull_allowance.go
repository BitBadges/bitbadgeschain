package keeper

import (
	"context"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	"github.com/cosmos/cosmos-sdk/runtime"
	"github.com/cosmos/cosmos-sdk/store/v2/prefix"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/query"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// GetCoinPullAllowance queries a single CoinPullAllowance by (subscriber, collectionId, allowanceId).
func (k Keeper) GetCoinPullAllowance(goCtx context.Context, req *types.QueryGetCoinPullAllowanceRequest) (*types.QueryGetCoinPullAllowanceResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "invalid request")
	}
	if req.Subscriber == "" || req.AllowanceId == "" {
		return nil, status.Error(codes.InvalidArgument, "subscriber and allowanceId are required")
	}
	collectionId, err := parseQueryUint(req.CollectionId, "CollectionId")
	if err != nil {
		return nil, err
	}

	ctx := sdk.UnwrapSDKContext(goCtx)
	allowance, found := k.GetCoinPullAllowanceFromStore(ctx, req.Subscriber, collectionId, req.AllowanceId)
	if !found {
		return nil, status.Error(codes.NotFound, "coin pull allowance not found")
	}
	return &types.QueryGetCoinPullAllowanceResponse{Allowance: allowance}, nil
}

// CoinPullAllowances queries CoinPullAllowances with optional filters (subscriber, beneficiary, collectionId, includeRevoked).
func (k Keeper) CoinPullAllowances(goCtx context.Context, req *types.QueryCoinPullAllowancesRequest) (*types.QueryCoinPullAllowancesResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "invalid request")
	}

	var filterCollectionId *types.Uint
	if req.CollectionId != "" {
		colId, err := parseQueryUint(req.CollectionId, "CollectionId")
		if err != nil {
			return nil, err
		}
		filterCollectionId = &colId
	}

	ctx := sdk.UnwrapSDKContext(goCtx)
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	allowanceStore := prefix.NewStore(storeAdapter, CoinPullAllowanceKey)

	var allowances []*types.CoinPullAllowance
	pageRes, err := query.FilteredPaginate(allowanceStore, req.Pagination, func(key []byte, value []byte, accumulate bool) (bool, error) {
		var a types.CoinPullAllowance
		if err := k.cdc.Unmarshal(value, &a); err != nil {
			return false, err
		}
		if !req.IncludeRevoked && a.Revoked {
			return false, nil
		}
		if req.Subscriber != "" && a.Subscriber != req.Subscriber {
			return false, nil
		}
		if req.Beneficiary != "" && a.Beneficiary != req.Beneficiary {
			return false, nil
		}
		if filterCollectionId != nil && !a.CollectionId.Equal(*filterCollectionId) {
			return false, nil
		}
		if accumulate {
			allowances = append(allowances, &a)
		}
		return true, nil
	})
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}

	return &types.QueryCoinPullAllowancesResponse{
		Allowances: allowances,
		Pagination: pageRes,
	}, nil
}
