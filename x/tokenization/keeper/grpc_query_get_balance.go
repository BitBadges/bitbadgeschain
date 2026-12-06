package keeper

import (
	"context"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"

	sdkerrors "cosmossdk.io/errors"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Queries a balance for the given address and tokenId and returns its contents.
func (k Keeper) GetBalance(goCtx context.Context, req *types.QueryGetBalanceRequest) (*types.QueryGetBalanceResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "invalid request")
	}
	ctx := sdk.UnwrapSDKContext(goCtx)

	collectionId, err := parseQueryUint(req.CollectionId, "CollectionId")
	if err != nil {
		return nil, err
	}
	collection, found := k.GetCollectionFromStore(ctx, collectionId)
	if !found {
		return nil, sdkerrors.Wrapf(ErrCollectionNotExists, "collection %s not found", req.CollectionId)
	}
	// All collections now use Standard balances
	// We technically want to apply versions here, but it doesn't actually set them in store (due to queries)
	address, err := normalizeQueryAddress(req.Address)
	if err != nil {
		return nil, err
	}
	balances, _, err := k.GetBalanceOrApplyDefaultReadOnly(ctx, collection, address)
	if err != nil {
		return nil, err
	}

	return &types.QueryGetBalanceResponse{
		Balance: balances,
	}, nil
}
