package types

import (
	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

const TypeMsgTransferTokens = "transfer_tokens"

var _ sdk.Msg = &MsgTransferTokens{}

func NewMsgTransferTokens(creator string, collectionId sdkmath.Uint, transfers []*Transfer, creatorOverride string) *MsgTransferTokens {
	return &MsgTransferTokens{
		Creator:      creator,
		CollectionId: collectionId,
		Transfers:    transfers,
	}
}

func (msg *MsgTransferTokens) Route() string {
	return RouterKey
}

func (msg *MsgTransferTokens) Type() string {
	return TypeMsgTransferTokens
}

func (msg *MsgTransferTokens) GetSigners() []sdk.AccAddress {
	// MustAccAddressFromBech32 panics if address is invalid, which is expected
	// since ValidateBasic() should have already validated the address
	creator := sdk.MustAccAddressFromBech32(msg.Creator)
	return []sdk.AccAddress{creator}
}

func (msg *MsgTransferTokens) GetSignBytes() []byte {
	bz := AminoCdc.MustMarshalJSON(msg)
	return sdk.MustSortJSON(bz)
}

func (msg *MsgTransferTokens) CheckAndCleanMsg(ctx sdk.Context, canChangeValues bool) error {
	err := ValidateAddress(msg.Creator, false)
	if err != nil {
		return sdkerrors.Wrapf(ErrInvalidAddress, "invalid creator address (%s)", err)
	}

	if err := ValidateUintId(msg.CollectionId, true); err != nil {
		return sdkerrors.Wrapf(ErrInvalidCollectionID, "invalid collection id: %s", err)
	}

	if len(msg.Transfers) == 0 {
		return sdkerrors.Wrapf(ErrInvalidTransfers, "transfers cannot be empty")
	}

	for i, transfer := range msg.Transfers {
		if transfer == nil {
			return sdkerrors.Wrapf(ErrInvalidTransfers, "transfer at index %d cannot be nil", i)
		}
		err = ValidateTransfer(ctx, transfer, canChangeValues)
		if err != nil {
			return err
		}
	}

	return nil
}

func (msg *MsgTransferTokens) ValidateBasic() error {
	return msg.CheckAndCleanMsg(sdk.Context{}, false)
}
