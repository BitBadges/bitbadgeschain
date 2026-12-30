package keeper

import (
	"context"
	"fmt"

	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

func (k msgServer) TransferTokens(goCtx context.Context, msg *types.MsgTransferTokens) (*types.MsgTransferTokensResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)

	err := msg.CheckAndCleanMsg(ctx, true)
	if err != nil {
		return nil, err
	}

	collection, collectionId, err := k.resolveCollectionWithAutoPrev(ctx, msg.CollectionId)
	if err != nil {
		return nil, err
	}

	return k.executeCleanedTransferTokensWithCollection(ctx, collection, collectionId, msg, nil)
}

// executeTransferTokensForCollection validates/cleans msg and executes a token transfer
// using an already-loaded collection, avoiding redundant Collection Has/Get KVStore ops.
func (k Keeper) executeTransferTokensForCollection(
	ctx sdk.Context,
	collection *types.TokenCollection,
	msg *types.MsgTransferTokens,
	opts *transferExecutionOptions,
) (*types.MsgTransferTokensResponse, error) {
	if err := msg.CheckAndCleanMsg(ctx, true); err != nil {
		return nil, err
	}
	return k.executeCleanedTransferTokensWithCollection(ctx, collection, collection.CollectionId, msg, opts)
}

func (k Keeper) executeCleanedTransferTokensWithCollection(
	ctx sdk.Context,
	collection *types.TokenCollection,
	collectionId sdkmath.Uint,
	msg *types.MsgTransferTokens,
	opts *transferExecutionOptions,
) (*types.MsgTransferTokensResponse, error) {
	trackingResult := &TransferTrackingResult{}
	if err := k.handleTransfersInternalWithOpts(ctx, collection, msg.Transfers, msg.Creator, trackingResult, opts); err != nil {
		return nil, err
	}

	msgStr, err := MarshalMessageForEvent(msg)
	if err != nil {
		return nil, err
	}

	EmitMessageAndIndexerEvents(ctx,
		sdk.NewAttribute(sdk.AttributeKeyModule, "tokenization"),
		sdk.NewAttribute(sdk.AttributeKeySender, msg.Creator),
		sdk.NewAttribute("msg_type", "transfer_tokens"),
		sdk.NewAttribute("msg", msgStr),
		sdk.NewAttribute("collectionId", fmt.Sprint(collectionId)),
	)

	reviewItems := TransferReviewItems(trackingResult.AllApprovalsUsed)

	return &types.MsgTransferTokensResponse{
		ApprovalsUsed:       ConvertApprovalsUsedToProto(trackingResult.AllApprovalsUsed),
		CoinTransfers:       ConvertCoinTransfersToProto(trackingResult.AllCoinTransfers),
		BalancesTransferred: trackingResult.AllBalances,
		ReviewItems:         reviewItems,
	}, nil
}
