package keeper

import (
	"context"
	"strings"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

func (k msgServer) DeleteCollection(goCtx context.Context, msg *types.MsgDeleteCollection) (*types.MsgDeleteCollectionResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)

	if err := msg.ValidateBasic(); err != nil {
		return nil, err
	}

	collection, found := k.GetCollectionFromStore(ctx, msg.CollectionId)
	if !found {
		return nil, ErrCollectionNotExists
	}

	err := k.UniversalValidate(ctx, collection, UniversalValidationParams{
		Creator:       msg.Creator,
		MustBeManager: true,
	})
	if err != nil {
		return nil, err
	}

	// Check deleted permission is valid for current time
	err = k.CheckIfActionPermissionPermits(ctx, collection.CollectionPermissions.CanDeleteCollection, "can delete collection")
	if err != nil {
		return nil, err
	}

	// Escrowed supply stays redeemable only through this collection, so it must be
	// fully unwound before the collection can go away.
	colIDIsUint64 := collection.CollectionId.BigInt().IsUint64()
	for _, path := range collection.CosmosCoinWrapperPaths {
		escrow, _, err := k.GetBalanceOrApplyDefaultReadOnly(ctx, collection, path.Address)
		if err != nil {
			return nil, err
		}
		if hasNonZeroBalance(escrow) {
			return nil, sdkerrors.Wrapf(types.ErrInvalidRequest, "wrapper path %s still escrows tokens for outstanding %s coins", path.Denom, WrappedDenomPrefix+collection.CollectionId.String()+":"+path.Denom)
		}
		if k.gammKeeper != nil && !colIDIsUint64 {
			for _, prefix := range []string{WrappedDenomPrefix, AliasDenomPrefix} {
				denom := prefix + collection.CollectionId.String() + ":" + path.Denom
				var used bool
				var err error
				if strings.Contains(path.Denom, "{id}") {
					denomPrefix := prefix + collection.CollectionId.String() + ":" + strings.SplitN(path.Denom, "{id}", 2)[0]
					used, err = k.gammKeeper.HasPoolForDenomPrefix(ctx, denomPrefix)
				} else {
					used, err = k.gammKeeper.HasPoolForDenom(ctx, denom)
				}
				if err != nil {
					return nil, err
				}
				if used {
					return nil, sdkerrors.Wrapf(types.ErrInvalidRequest, "wrapper denom %s is still a pool asset", denom)
				}
			}
		}
	}
	if collection.Invariants != nil && collection.Invariants.CosmosCoinBackedPath != nil {
		stats, _ := k.GetCollectionStatsFromStore(ctx, collection.CollectionId)
		for _, bal := range stats.Balances {
			if bal.Amount.GT(sdkmath.ZeroUint()) {
				return nil, sdkerrors.Wrapf(types.ErrInvalidRequest, "backed tokens are still in circulation; they must be backed before the collection can be deleted")
			}
		}
	}

	for _, path := range collection.AliasPaths {
		denom := AliasDenomPrefix + collection.CollectionId.String() + ":" + path.Denom
		if k.bankKeeper.GetSupply(ctx, denom).IsPositive() {
			return nil, sdkerrors.Wrapf(types.ErrInvalidRequest, "alias %s still has bank coins in circulation", denom)
		}
		if k.gammKeeper != nil && !colIDIsUint64 {
			for _, prefix := range []string{AliasDenomPrefix, WrappedDenomPrefix} {
				checkDenom := prefix + collection.CollectionId.String() + ":" + path.Denom
				used, err := k.gammKeeper.HasPoolForDenom(ctx, checkDenom)
				if err != nil {
					return nil, err
				}
				if used {
					return nil, sdkerrors.Wrapf(types.ErrInvalidRequest, "alias %s is still a pool asset", checkDenom)
				}
			}
		}
	}
	if collection.MintEscrowAddress != "" {
		escrow, err := sdk.AccAddressFromBech32(collection.MintEscrowAddress)
		if err != nil {
			return nil, err
		}
		if !k.bankKeeper.GetAllBalances(ctx, escrow).IsZero() {
			return nil, sdkerrors.Wrap(types.ErrInvalidRequest, "mint escrow still holds bank coins")
		}
	}
	if k.gammKeeper != nil && colIDIsUint64 {
		used, err := k.gammKeeper.HasPoolForCollectionDenom(ctx, collection.CollectionId.Uint64())
		if err != nil {
			return nil, err
		}
		if used {
			return nil, sdkerrors.Wrapf(types.ErrInvalidRequest, "collection %s still has a tokenization denom as a pool asset", collection.CollectionId.String())
		}
	}

	// Purge all collection-related state before deleting the collection
	// This includes balances, approval trackers, challenge trackers, approval versions, and ETH signature trackers
	if err := k.PurgeCollectionState(ctx, collection.CollectionId); err != nil {
		return nil, err
	}

	k.DeleteCollectionFromStore(ctx, collection.CollectionId)

	msgStr, err := MarshalMessageForEvent(msg)
	if err != nil {
		return nil, err
	}

	EmitMessageAndIndexerEvents(ctx,
		sdk.NewAttribute(sdk.AttributeKeyModule, "tokenization"),
		sdk.NewAttribute(sdk.AttributeKeySender, msg.Creator),
		sdk.NewAttribute("msg_type", "delete_collection"),
		sdk.NewAttribute("msg", msgStr),
	)
	return &types.MsgDeleteCollectionResponse{}, nil
}
