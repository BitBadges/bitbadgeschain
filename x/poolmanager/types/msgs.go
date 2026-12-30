package types

import (
	"fmt"

	errorsmod "cosmossdk.io/errors"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"

	"github.com/bitbadges/bitbadgeschain/pkg/bech32fast"
)

// constants.
const (
	TypeMsgSwapExactAmountIn                     = "swap_exact_amount_in"
	TypeMsgSwapExactAmountOut                    = "swap_exact_amount_out"
	TypeMsgSplitRouteSwapExactAmountIn           = "split_route_swap_exact_amount_in"
	TypeMsgSplitRouteSwapExactAmountOut          = "split_route_swap_exact_amount_out"
	TypeMsgSetDenomPairTakerFee                  = "set_denom_pair_taker_fee"
	TypeMsgSetTakerFeeShareAgreementForDenomPair = "set_taker_fee_share_agreement_for_denom_pair"
	TypeMsgSetRegisteredAlloyedPool              = "set_registered_alloyed_pool"
	TypeMsgUpdateParams                          = "update_params"
)

var _ sdk.Msg = &MsgSwapExactAmountIn{}

func (msg MsgSwapExactAmountIn) Route() string { return RouterKey }
func (msg MsgSwapExactAmountIn) Type() string  { return TypeMsgSwapExactAmountIn }
func (msg MsgSwapExactAmountIn) ValidateBasic() error {
	if err := bech32fast.ValidateAccAddress(msg.Sender); err != nil {
		return errorsmod.Wrapf(sdkerrors.ErrInvalidAddress, "Invalid sender address (%s)", err)
	}

	if err := SwapAmountInRoutes(msg.Routes).Validate(); err != nil {
		return err
	}

	if msg.TokenIn.Amount.IsNil() || !msg.TokenIn.IsValid() || !msg.TokenIn.IsPositive() {
		// TODO: remove sdk errors
		return errorsmod.Wrap(sdkerrors.ErrInvalidCoins, msg.TokenIn.String())
	}

	if msg.TokenOutMinAmount.IsNil() || !msg.TokenOutMinAmount.IsPositive() {
		return nonPositiveAmountError{msg.TokenOutMinAmount.String()}
	}

	return nil
}

func (msg MsgSwapExactAmountIn) GetSigners() []sdk.AccAddress {
	sender, err := bech32fast.AccAddressFromBech32(msg.Sender)
	if err != nil {
		panic(err)
	}
	return []sdk.AccAddress{sender}
}

var _ sdk.Msg = &MsgSwapExactAmountOut{}

func (msg MsgSwapExactAmountOut) Route() string { return RouterKey }
func (msg MsgSwapExactAmountOut) Type() string  { return TypeMsgSwapExactAmountOut }
func (msg MsgSwapExactAmountOut) ValidateBasic() error {
	if err := bech32fast.ValidateAccAddress(msg.Sender); err != nil {
		return errorsmod.Wrapf(sdkerrors.ErrInvalidAddress, "Invalid sender address (%s)", err)
	}

	if err := SwapAmountOutRoutes(msg.Routes).Validate(); err != nil {
		return err
	}

	if msg.TokenOut.Amount.IsNil() || !msg.TokenOut.IsValid() || !msg.TokenOut.IsPositive() {
		return errorsmod.Wrap(sdkerrors.ErrInvalidCoins, msg.TokenOut.String())
	}

	if msg.TokenInMaxAmount.IsNil() || !msg.TokenInMaxAmount.IsPositive() {
		return nonPositiveAmountError{msg.TokenInMaxAmount.String()}
	}

	return nil
}

func (msg MsgSwapExactAmountOut) GetSigners() []sdk.AccAddress {
	sender, err := bech32fast.AccAddressFromBech32(msg.Sender)
	if err != nil {
		panic(err)
	}
	return []sdk.AccAddress{sender}
}

var _ sdk.Msg = &MsgSplitRouteSwapExactAmountIn{}

func (msg MsgSplitRouteSwapExactAmountIn) Route() string { return RouterKey }
func (msg MsgSplitRouteSwapExactAmountIn) Type() string  { return TypeMsgSplitRouteSwapExactAmountIn }

func (msg MsgSplitRouteSwapExactAmountIn) ValidateBasic() error {
	_, err := sdk.AccAddressFromBech32(msg.Sender)
	if err != nil {
		return InvalidSenderError{Sender: msg.Sender}
	}

	if err := sdk.ValidateDenom(msg.TokenInDenom); err != nil {
		return err
	}

	if err := ValidateSwapAmountInSplitRoute(msg.Routes); err != nil {
		return err
	}

	if msg.TokenOutMinAmount.IsNil() || !msg.TokenOutMinAmount.IsPositive() {
		return nonPositiveAmountError{msg.TokenOutMinAmount.String()}
	}

	return nil
}

func (msg MsgSplitRouteSwapExactAmountIn) GetSigners() []sdk.AccAddress {
	sender, err := sdk.AccAddressFromBech32(msg.Sender)
	if err != nil {
		panic(err)
	}
	return []sdk.AccAddress{sender}
}

var _ sdk.Msg = &MsgSplitRouteSwapExactAmountOut{}

func (msg MsgSplitRouteSwapExactAmountOut) Route() string { return RouterKey }
func (msg MsgSplitRouteSwapExactAmountOut) Type() string  { return TypeMsgSplitRouteSwapExactAmountOut }

func (msg MsgSplitRouteSwapExactAmountOut) ValidateBasic() error {
	_, err := sdk.AccAddressFromBech32(msg.Sender)
	if err != nil {
		return InvalidSenderError{Sender: msg.Sender}
	}

	if err := sdk.ValidateDenom(msg.TokenOutDenom); err != nil {
		return err
	}

	if err := ValidateSwapAmountOutSplitRoute(msg.Routes); err != nil {
		return err
	}

	if msg.TokenInMaxAmount.IsNil() || !msg.TokenInMaxAmount.IsPositive() {
		return nonPositiveAmountError{msg.TokenInMaxAmount.String()}
	}

	return nil
}

func (msg MsgSplitRouteSwapExactAmountOut) GetSigners() []sdk.AccAddress {
	sender, err := sdk.AccAddressFromBech32(msg.Sender)
	if err != nil {
		panic(err)
	}
	return []sdk.AccAddress{sender}
}

var _ sdk.Msg = &MsgSetDenomPairTakerFee{}

func (msg MsgSetDenomPairTakerFee) Route() string { return RouterKey }
func (msg MsgSetDenomPairTakerFee) Type() string  { return TypeMsgSetDenomPairTakerFee }

func (msg MsgSetDenomPairTakerFee) ValidateBasic() error {
	_, err := sdk.AccAddressFromBech32(msg.Sender)
	if err != nil {
		return InvalidSenderError{Sender: msg.Sender}
	}

	return validateDenomPairTakerFees(msg.DenomPairTakerFee)
}

func (msg MsgSetDenomPairTakerFee) GetSigners() []sdk.AccAddress {
	sender, err := sdk.AccAddressFromBech32(msg.Sender)
	if err != nil {
		panic(err)
	}
	return []sdk.AccAddress{sender}
}

var _ sdk.Msg = &MsgSetTakerFeeShareAgreementForDenom{}

func (msg MsgSetTakerFeeShareAgreementForDenom) Route() string { return RouterKey }
func (msg MsgSetTakerFeeShareAgreementForDenom) Type() string {
	return TypeMsgSetTakerFeeShareAgreementForDenomPair
}

func (msg MsgSetTakerFeeShareAgreementForDenom) ValidateBasic() error {
	_, err := sdk.AccAddressFromBech32(msg.Sender)
	if err != nil {
		return InvalidSenderError{Sender: msg.Sender}
	}

	_, err = sdk.AccAddressFromBech32(msg.SkimAddress)
	if err != nil {
		return fmt.Errorf("invalid skim address: %s", msg.SkimAddress)
	}

	if msg.SkimPercent.IsNil() || msg.SkimPercent.GT(OneDec) || msg.SkimPercent.IsNegative() {
		return fmt.Errorf("invalid skim percent: %s", msg.SkimPercent)
	}

	if err := sdk.ValidateDenom(msg.Denom); err != nil {
		return err
	}

	return nil
}

func (msg MsgSetTakerFeeShareAgreementForDenom) GetSigners() []sdk.AccAddress {
	sender, err := sdk.AccAddressFromBech32(msg.Sender)
	if err != nil {
		panic(err)
	}
	return []sdk.AccAddress{sender}
}

var _ sdk.Msg = &MsgSetRegisteredAlloyedPool{}

func (msg MsgSetRegisteredAlloyedPool) Route() string { return RouterKey }
func (msg MsgSetRegisteredAlloyedPool) Type() string {
	return TypeMsgSetRegisteredAlloyedPool
}

func (msg MsgSetRegisteredAlloyedPool) ValidateBasic() error {
	_, err := sdk.AccAddressFromBech32(msg.Sender)
	if err != nil {
		return InvalidSenderError{Sender: msg.Sender}
	}

	if msg.PoolId <= 0 {
		return fmt.Errorf("invalid pool id: %d", msg.PoolId)
	}

	return nil
}

func (msg MsgSetRegisteredAlloyedPool) GetSigners() []sdk.AccAddress {
	sender, err := sdk.AccAddressFromBech32(msg.Sender)
	if err != nil {
		panic(err)
	}
	return []sdk.AccAddress{sender}
}

var _ sdk.Msg = &MsgUpdateParams{}

func (msg MsgUpdateParams) Route() string { return RouterKey }
func (msg MsgUpdateParams) Type() string  { return TypeMsgUpdateParams }
func (msg MsgUpdateParams) ValidateBasic() error {
	if _, err := sdk.AccAddressFromBech32(msg.Authority); err != nil {
		return errorsmod.Wrapf(sdkerrors.ErrInvalidAddress, "invalid authority address (%s)", err)
	}

	return msg.Params.Validate()
}

func (msg MsgUpdateParams) GetSigners() []sdk.AccAddress {
	authority, err := sdk.AccAddressFromBech32(msg.Authority)
	if err != nil {
		panic(err)
	}
	return []sdk.AccAddress{authority}
}
