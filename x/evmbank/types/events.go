package types

import (
	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

const (
	EventTypeFractionalBalanceChange = "fractional_balance_change"

	AttributeKeyAddress = "address"
	AttributeKeyDelta   = "delta"
)

// NewEventFractionalBalanceChange builds the event emitted whenever an
// account's stored fractional balance changes.
func NewEventFractionalBalanceChange(addr sdk.AccAddress, before, after sdkmath.Int) sdk.Event {
	return sdk.NewEvent(
		EventTypeFractionalBalanceChange,
		sdk.NewAttribute(AttributeKeyAddress, addr.String()),
		sdk.NewAttribute(AttributeKeyDelta, after.Sub(before).String()),
	)
}

// EmitEventFractionalBalanceChange emits a fractional balance delta event on ctx.
func EmitEventFractionalBalanceChange(ctx sdk.Context, addr sdk.AccAddress, before, after sdkmath.Int) {
	ctx.EventManager().EmitEvent(NewEventFractionalBalanceChange(addr, before, after))
}
