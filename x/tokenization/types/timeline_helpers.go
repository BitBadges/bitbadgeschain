package types

import (
	sdk "github.com/cosmos/cosmos-sdk/types"
)

func GetCurrentManager(ctx sdk.Context, collection *TokenCollection) string {
	return collection.Manager
}

func GetIsArchived(ctx sdk.Context, collection *TokenCollection) bool {
	return collection.IsArchived
}
