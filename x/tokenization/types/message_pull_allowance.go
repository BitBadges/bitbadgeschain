package types

import (
	"strings"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

const (
	TypeMsgGrantCoinPullAllowance   = "msg_grant_coin_pull_allowance"
	TypeMsgRevokeCoinPullAllowance  = "msg_revoke_coin_pull_allowance"
	TypeMsgExecuteCoinPullAllowance = "msg_execute_coin_pull_allowance"
)

var (
	_ sdk.Msg = &MsgGrantCoinPullAllowance{}
	_ sdk.Msg = &MsgRevokeCoinPullAllowance{}
	_ sdk.Msg = &MsgExecuteCoinPullAllowance{}
)

func validateAllowanceId(id string) error {
	if id == "" {
		return sdkerrors.Wrapf(ErrInvalidRequest, "allowanceId cannot be empty")
	}
	if strings.Contains(id, "/") {
		return sdkerrors.Wrapf(ErrInvalidRequest, "allowanceId cannot contain '/'")
	}
	return ValidateApprovalId(id)
}

func (msg *MsgGrantCoinPullAllowance) Route() string { return RouterKey }
func (msg *MsgGrantCoinPullAllowance) Type() string  { return TypeMsgGrantCoinPullAllowance }
func (msg *MsgGrantCoinPullAllowance) GetSigners() []sdk.AccAddress {
	subscriber := sdk.MustAccAddressFromBech32(msg.Subscriber)
	return []sdk.AccAddress{subscriber}
}
func (msg *MsgGrantCoinPullAllowance) GetSignBytes() []byte {
	bz := AminoCdc.MustMarshalJSON(msg)
	return sdk.MustSortJSON(bz)
}

func (msg *MsgGrantCoinPullAllowance) ValidateBasic() error {
	if msg.Subscriber == "" {
		return sdkerrors.Wrapf(ErrInvalidAddress, "subscriber address cannot be empty")
	}
	if err := ValidateAddress(msg.Subscriber, false); err != nil {
		return sdkerrors.Wrapf(ErrInvalidAddress, "invalid subscriber address (%s)", err)
	}
	if err := validateAllowanceId(msg.AllowanceId); err != nil {
		return sdkerrors.Wrapf(err, "invalid allowanceId")
	}
	if msg.Beneficiary != "" {
		if err := ValidateAddress(msg.Beneficiary, false); err != nil {
			return sdkerrors.Wrapf(ErrInvalidAddress, "invalid beneficiary address (%s)", err)
		}
	}
	if err := ValidateUintId(msg.CollectionId, false); err != nil {
		return sdkerrors.Wrapf(err, "invalid collectionId")
	}
	if msg.ApprovalId == "" {
		return sdkerrors.Wrapf(ErrInvalidRequest, "approvalId cannot be empty")
	}
	if msg.MaxAmountPerPeriod.IsNil() || msg.MaxAmountPerPeriod.IsZero() {
		return sdkerrors.Wrapf(ErrInvalidRequest, "maxAmountPerPeriod must be > 0")
	}
	if !msg.Quantity.IsNil() && !msg.Quantity.BigInt().IsUint64() {
		return sdkerrors.Wrapf(ErrUintGreaterThanMax, "quantity exceeds uint64 max")
	}
	if err := ValidateUintId(msg.StartTimeMs, false); err != nil {
		return sdkerrors.Wrapf(err, "invalid startTimeMs")
	}
	if !msg.ChargeWindowBeforeMs.IsNil() && !msg.ChargeWindowBeforeMs.BigInt().IsUint64() {
		return sdkerrors.Wrapf(ErrUintGreaterThanMax, "chargeWindowBeforeMs exceeds uint64 max")
	}
	if !msg.GraceWindowAfterMs.IsNil() && !msg.GraceWindowAfterMs.BigInt().IsUint64() {
		return sdkerrors.Wrapf(ErrUintGreaterThanMax, "graceWindowAfterMs exceeds uint64 max")
	}
	if !msg.ValidUntilMs.IsNil() && !msg.ValidUntilMs.IsZero() {
		if !msg.ValidUntilMs.BigInt().IsUint64() {
			return sdkerrors.Wrapf(ErrUintGreaterThanMax, "validUntilMs exceeds uint64 max")
		}
		if msg.ValidUntilMs.LT(msg.StartTimeMs) {
			return sdkerrors.Wrapf(ErrInvalidRequest, "validUntilMs cannot be before startTimeMs")
		}
	}
	if !msg.MaxExecutorFee.IsNil() && msg.MaxExecutorFee.GT(msg.MaxAmountPerPeriod) {
		return sdkerrors.Wrapf(ErrInvalidRequest, "maxExecutorFee cannot exceed maxAmountPerPeriod")
	}
	return nil
}

func (msg *MsgRevokeCoinPullAllowance) Route() string { return RouterKey }
func (msg *MsgRevokeCoinPullAllowance) Type() string  { return TypeMsgRevokeCoinPullAllowance }
func (msg *MsgRevokeCoinPullAllowance) GetSigners() []sdk.AccAddress {
	subscriber := sdk.MustAccAddressFromBech32(msg.Subscriber)
	return []sdk.AccAddress{subscriber}
}
func (msg *MsgRevokeCoinPullAllowance) GetSignBytes() []byte {
	bz := AminoCdc.MustMarshalJSON(msg)
	return sdk.MustSortJSON(bz)
}

func (msg *MsgRevokeCoinPullAllowance) ValidateBasic() error {
	if msg.Subscriber == "" {
		return sdkerrors.Wrapf(ErrInvalidAddress, "subscriber address cannot be empty")
	}
	if err := ValidateAddress(msg.Subscriber, false); err != nil {
		return sdkerrors.Wrapf(ErrInvalidAddress, "invalid subscriber address (%s)", err)
	}
	if err := ValidateUintId(msg.CollectionId, false); err != nil {
		return sdkerrors.Wrapf(err, "invalid collectionId")
	}
	if err := validateAllowanceId(msg.AllowanceId); err != nil {
		return sdkerrors.Wrapf(err, "invalid allowanceId")
	}
	return nil
}

func (msg *MsgExecuteCoinPullAllowance) Route() string { return RouterKey }
func (msg *MsgExecuteCoinPullAllowance) Type() string  { return TypeMsgExecuteCoinPullAllowance }
func (msg *MsgExecuteCoinPullAllowance) GetSigners() []sdk.AccAddress {
	executor := sdk.MustAccAddressFromBech32(msg.Executor)
	return []sdk.AccAddress{executor}
}
func (msg *MsgExecuteCoinPullAllowance) GetSignBytes() []byte {
	bz := AminoCdc.MustMarshalJSON(msg)
	return sdk.MustSortJSON(bz)
}

func (msg *MsgExecuteCoinPullAllowance) ValidateBasic() error {
	if msg.Executor == "" {
		return sdkerrors.Wrapf(ErrInvalidAddress, "executor address cannot be empty")
	}
	if err := ValidateAddress(msg.Executor, false); err != nil {
		return sdkerrors.Wrapf(ErrInvalidAddress, "invalid executor address (%s)", err)
	}
	if msg.Subscriber == "" {
		return sdkerrors.Wrapf(ErrInvalidAddress, "subscriber address cannot be empty")
	}
	if err := ValidateAddress(msg.Subscriber, false); err != nil {
		return sdkerrors.Wrapf(ErrInvalidAddress, "invalid subscriber address (%s)", err)
	}
	if err := ValidateUintId(msg.CollectionId, false); err != nil {
		return sdkerrors.Wrapf(err, "invalid collectionId")
	}
	if err := validateAllowanceId(msg.AllowanceId); err != nil {
		return sdkerrors.Wrapf(err, "invalid allowanceId")
	}
	if msg.ExecutorFeeAddress != "" {
		if err := ValidateAddress(msg.ExecutorFeeAddress, false); err != nil {
			return sdkerrors.Wrapf(ErrInvalidAddress, "invalid executorFeeAddress (%s)", err)
		}
	}
	if !msg.RequestedExecutorFee.IsNil() && msg.RequestedExecutorFee.GT(sdkmath.ZeroUint()) {
		feeAddr := msg.ExecutorFeeAddress
		if feeAddr == "" {
			feeAddr = msg.Executor
		}
		if err := ValidateAddress(feeAddr, false); err != nil {
			return sdkerrors.Wrapf(ErrInvalidAddress, "valid executor fee recipient is required when requestedExecutorFee > 0")
		}
	}
	return nil
}
