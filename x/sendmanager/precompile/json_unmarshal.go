package precompile

import (
	"encoding/json"
	"fmt"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/vm"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/bitbadges/bitbadgeschain/pkg/evmcompat"
	sendmanagertypes "github.com/bitbadges/bitbadgeschain/x/sendmanager/types"
)

// convertEVMAddressToBech32 converts an EVM address (0x...) to bech32 format if needed
// If the address is already in bech32 format, it returns it unchanged
// If it's an EVM address, it converts it to bech32
// Note: Invalid addresses are passed through for validation by ValidateBasic() which
// provides more comprehensive error messages. This function only handles format conversion.
func convertEVMAddressToBech32(addr string) string {
	if addr == "" {
		return addr // Empty is allowed (optional field)
	}
	// Check if it's already a bech32 address
	if _, err := sdk.AccAddressFromBech32(addr); err == nil {
		// Already valid bech32, return as-is
		return addr
	}
	// Check if it's an EVM address (0x...)
	if common.IsHexAddress(addr) {
		evmAddr := common.HexToAddress(addr)
		return sdk.AccAddress(evmAddr.Bytes()).String()
	}
	// Invalid format - return as-is for ValidateBasic() to catch with proper error context
	return addr
}

// isZeroAddressString reports whether addr represents the canonical zero address
// in hex (0x000...000 / 000...000) or all-zero bech32 form.
func isZeroAddressString(addr string) bool {
	if addr == "0x0000000000000000000000000000000000000000" ||
		addr == "0X0000000000000000000000000000000000000000" ||
		addr == "0000000000000000000000000000000000000000" {
		return true
	}
	accAddr, err := sdk.AccAddressFromBech32(addr)
	if err != nil {
		return false
	}
	if accAddr.Empty() {
		return true
	}
	for _, b := range accAddr {
		if b != 0 {
			return false
		}
	}
	return true
}

// VerifyCaller verifies that the caller address is valid
func VerifyCaller(caller common.Address) error {
	if caller == (common.Address{}) {
		return ErrInvalidInput("caller address is zero")
	}
	return nil
}

// unmarshalMsgFromJSON unmarshals a JSON string into the appropriate Msg type based on method name
// and sets the from_address field from the contract caller.
func (p Precompile) unmarshalMsgFromJSON(ctx sdk.Context, methodName string, jsonStr string, contract *vm.Contract) (sdk.Msg, error) {
	// Get caller address
	caller := contract.Caller()
	if err := VerifyCaller(caller); err != nil {
		return nil, err
	}
	senderCosmosAddr := sdk.AccAddress(caller.Bytes()).String()

	opts := evmcompat.DefaultJSONBudgetOptions()
	opts.MaxStringLength = MaxStringLength
	opts.GasPerValue = 100
	if err := evmcompat.ValidateJSONInput(ctx, jsonStr, opts); err != nil {
		return nil, ErrInvalidInput(fmt.Sprintf("invalid JSON input: %s", err))
	}

	// Create the appropriate Msg type based on method name
	var msg sdk.Msg
	switch methodName {
	case SendMethod:
		msg = &sendmanagertypes.MsgSendWithAliasRouting{}
	default:
		return nil, ErrInvalidInput(fmt.Sprintf("unknown method: %s", methodName))
	}

	// Unmarshal JSON into the message
	if err := json.Unmarshal([]byte(jsonStr), msg); err != nil {
		return nil, ErrInvalidInput(fmt.Sprintf("failed to unmarshal JSON into %T: %s", msg, err))
	}

	// Set from_address field from contract caller (security: override any value in JSON)
	// Also convert ToAddress from EVM to bech32 format if needed
	switch m := msg.(type) {
	case *sendmanagertypes.MsgSendWithAliasRouting:
		m.FromAddress = senderCosmosAddr
		// Convert ToAddress from EVM to bech32 format and reject zero recipients
		if m.ToAddress != "" {
			if isZeroAddressString(m.ToAddress) {
				return nil, ErrInvalidInput("to_address cannot be zero address")
			}
			m.ToAddress = convertEVMAddressToBech32(m.ToAddress)
			if isZeroAddressString(m.ToAddress) {
				return nil, ErrInvalidInput("to_address cannot be zero address")
			}
		}
	}

	// Validate message using ValidateBasic
	// Use panic recovery to handle cases where ValidateBasic might panic on nil/uninitialized fields
	if validator, ok := msg.(interface{ ValidateBasic() error }); ok {
		var validationErr error
		func() {
			defer func() {
				if r := recover(); r != nil {
					// Convert panic to error - this handles cases where ValidateBasic panics on nil fields
					// This is a safety measure for production readiness
					validationErr = fmt.Errorf("validation panic: %s", r)
				}
			}()
			validationErr = validator.ValidateBasic()
		}()
		if validationErr != nil {
			return nil, ErrInvalidInput(fmt.Sprintf("message validation failed: %s", validationErr))
		}
	}

	return msg, nil
}
