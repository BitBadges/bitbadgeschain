package keeper

import (
	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

type msgServer struct {
	*Keeper
}

// NewMsgServerImpl returns an implementation of the MsgServer interface
// for the provided Keeper.
func NewMsgServerImpl(keeper *Keeper) types.MsgServer {
	return &msgServer{Keeper: keeper}
}

var _ types.MsgServer = msgServer{}

// resolveCollectionWithAutoPrev resolves a collection ID, handling the case where collectionId is 0
// (used for multi-msg transactions). If collectionId is 0, it uses the next collection ID minus 1.
// Fetches the collection once (avoiding a separate Has check before Get) and returns the loaded
// collection and its resolved ID, or an error if underflow would occur or the collection doesn't exist.
func (k msgServer) resolveCollectionWithAutoPrev(ctx sdk.Context, collectionId sdkmath.Uint) (*types.TokenCollection, sdkmath.Uint, error) {
	var resolvedId sdkmath.Uint
	if err := types.ValidateUintId(collectionId, true); err != nil {
		return nil, sdkmath.Uint{}, sdkerrors.Wrapf(types.ErrInvalidCollectionID, "invalid collection id: %s", err)
	}
	if collectionId.Equal(sdkmath.NewUint(0)) {
		nextCollectionId := k.GetNextCollectionId(ctx)
		// Prevent underflow by checking if nextCollectionId is greater than 0
		if nextCollectionId.IsZero() {
			return nil, sdkmath.Uint{}, sdkerrors.Wrapf(types.ErrInvalidRequest, "cannot calculate collection ID: next collection ID is zero")
		}
		resolvedId = nextCollectionId.Sub(sdkmath.NewUint(1))
	} else {
		resolvedId = collectionId
	}

	// Single Get validates existence and returns the collection without a redundant Has check.
	collection, found := k.GetCollectionFromStore(ctx, resolvedId)
	if !found {
		return nil, sdkmath.Uint{}, sdkerrors.Wrapf(ErrCollectionNotExists, "resolved collection ID %s does not exist", resolvedId.String())
	}

	return collection, resolvedId, nil
}
