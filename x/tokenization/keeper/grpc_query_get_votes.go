package keeper

import (
	"context"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// GetVotes queries all votes for a proposal using prefix-scoped store iteration.
func (k Keeper) GetVotes(goCtx context.Context, req *types.QueryGetVotesRequest) (*types.QueryGetVotesResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "invalid request")
	}

	ctx := sdk.UnwrapSDKContext(goCtx)
	collectionId, err := parseQueryUint(req.CollectionId, "CollectionId")
	if err != nil {
		return nil, err
	}

	if req.TransferDigest != "" {
		if err := types.ValidateTransferDigest(req.TransferDigest); err != nil {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
	}

	matchingVotes := k.GetVotesForProposalPrefix(
		ctx,
		collectionId,
		req.ApproverAddress,
		req.ApprovalLevel,
		req.ApprovalId,
		req.ProposalId,
		req.TransferDigest,
	)

	return &types.QueryGetVotesResponse{
		Votes: matchingVotes,
	}, nil
}
