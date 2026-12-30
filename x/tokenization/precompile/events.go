package tokenization

import (
	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

// Note: Read-only query handlers intentionally do not emit Cosmos events so
// STATICCALL and view calls remain side-effect-free across EVM and direct SDK
// contexts. The helpers below are retained as exported functions for API
// compatibility.

// EmitGetBalanceAmountEventSingle emits an event for a getBalanceAmount query via precompile (single ID/time)
func EmitGetBalanceAmountEventSingle(
	ctx sdk.Context,
	collectionId sdkmath.Uint,
	userAddress string,
	tokenId sdkmath.Uint,
	ownershipTime sdkmath.Uint,
	totalAmount sdkmath.Uint,
) {
	ctx.EventManager().EmitEvent(
		sdk.NewEvent(
			"precompile_get_balance_amount",
			sdk.NewAttribute(sdk.AttributeKeyModule, "evm_precompile"),
			sdk.NewAttribute("collection_id", collectionId.String()),
			sdk.NewAttribute("user_address", userAddress),
			sdk.NewAttribute("token_id", tokenId.String()),
			sdk.NewAttribute("ownership_time", ownershipTime.String()),
			sdk.NewAttribute("total_amount", totalAmount.String()),
		),
	)
}

// EmitGetTotalSupplyEventSingle emits an event for a getTotalSupply query via precompile (single ID/time)
func EmitGetTotalSupplyEventSingle(
	ctx sdk.Context,
	collectionId sdkmath.Uint,
	tokenId sdkmath.Uint,
	ownershipTime sdkmath.Uint,
	totalAmount sdkmath.Uint,
) {
	ctx.EventManager().EmitEvent(
		sdk.NewEvent(
			"precompile_get_total_supply",
			sdk.NewAttribute(sdk.AttributeKeyModule, "evm_precompile"),
			sdk.NewAttribute("collection_id", collectionId.String()),
			sdk.NewAttribute("token_id", tokenId.String()),
			sdk.NewAttribute("ownership_time", ownershipTime.String()),
			sdk.NewAttribute("total_amount", totalAmount.String()),
		),
	)
}
