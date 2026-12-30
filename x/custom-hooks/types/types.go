package types

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	errorsmod "cosmossdk.io/errors"
	sdk "github.com/cosmos/cosmos-sdk/types"
	channeltypes "github.com/lfdt-ibc/ibc-go/v11/modules/core/04-channel/types"
	ibcexported "github.com/lfdt-ibc/ibc-go/v11/modules/core/exported"
)

var (
	rePackagePath = regexp.MustCompile(`(github\.com|golang\.org|go\.pkg\.dev|gopkg\.in)/[^\s]*`)
	reFileLine    = regexp.MustCompile(`\w+\.\[redacted\]:\d+`)
)

// SetDeterministicError sets a deterministic error message in the transient store.
// This should be called before returning an error to capture a deterministic error string.
// The error message should be deterministic (no traces, logs, or non-deterministic values).
// Panics if the error message contains patterns indicating stack traces or non-deterministic content.
// Uses transient store so the value is automatically cleared at the end of the transaction.
// SetDeterministicError stores an error message in the transient store for deterministic error handling.
// This function validates that the error message doesn't contain non-deterministic content like stack traces.
//
// Limitations: This uses pattern matching to detect non-deterministic content, which may:
//   - False-positive on legitimate content containing these patterns (e.g., ".go" in a message about Go files)
//   - Miss some non-deterministic patterns not covered by the checks
//
// For production use, consider:
//   - Using structured error types with predefined error codes
//   - Creating an allowlist of safe error message formats
//   - Implementing more sophisticated validation based on error source
func SetDeterministicError(ctx sdk.Context, errorMsg string) {
	// Sanitize the error message by replacing non-deterministic patterns instead of panicking.
	// This prevents chain halts from unexpected error messages while still ensuring determinism.

	// Sanitize file paths (indicated by ".go" or file extensions)
	errorMsg = strings.ReplaceAll(errorMsg, ".go", ".[redacted]")

	// Sanitize goroutine IDs (e.g., "goroutine 123")
	errorMsg = strings.ReplaceAll(errorMsg, "goroutine", "[redacted]")

	// Sanitize runtime package references (runtime.xxx)
	errorMsg = strings.ReplaceAll(errorMsg, "runtime.", "[redacted].")

	// Sanitize "panic" keyword (often in stack traces)
	errorMsg = strings.ReplaceAll(errorMsg, "panic(", "[redacted](")
	errorMsg = strings.ReplaceAll(errorMsg, "panic:", "[redacted]:")

	// Sanitize full package paths (github.com/... or similar)
	errorMsg = rePackagePath.ReplaceAllString(errorMsg, "[redacted-path]")

	// Sanitize file paths with line numbers (e.g., "file.go:123")
	errorMsg = reFileLine.ReplaceAllString(errorMsg, "[redacted-location]")

	// Store in transient store - this persists across function calls even when context is passed by value
	// Transient stores are automatically cleared at the end of each transaction
	// Gracefully handle cases where transient store is not available (e.g., when called through EVM precompile)
	// Deterministic errors are only needed for IBC hooks, so we can skip storing them if the store isn't available
	func() {
		defer func() {
			if r := recover(); r != nil {
				// Transient store not available - this is OK when called through EVM precompile
				// Deterministic errors are only needed for IBC hooks, not for EVM transactions
			}
		}()
		store := ctx.TransientStore(TransientStoreKey)
		store.Set(DeterministicErrorKey, []byte(errorMsg))
	}()
}

// GetDeterministicError retrieves the deterministic error message from the transient store, if any.
// Returns the error message and true if found, empty string and false otherwise.
// Gracefully handles cases where transient store is not available (e.g., when called through EVM precompile).
func GetDeterministicError(ctx sdk.Context) (string, bool) {
	var value []byte
	func() {
		defer func() {
			if r := recover(); r != nil {
				// Transient store not available - return empty result
			}
		}()
		store := ctx.TransientStore(TransientStoreKey)
		value = store.Get(DeterministicErrorKey)
	}()
	if len(value) == 0 {
		return "", false
	}
	return string(value), true
}

// ClearDeterministicError clears any deterministic error message from the transient store.
// This should be called before starting a new operation to avoid using stale error messages.
// Gracefully handles cases where transient store is not available (e.g., when called through EVM precompile).
func ClearDeterministicError(ctx sdk.Context) {
	func() {
		defer func() {
			if r := recover(); r != nil {
				// Transient store not available - nothing to clear, this is OK
			}
		}()
		store := ctx.TransientStore(TransientStoreKey)
		store.Delete(DeterministicErrorKey)
	}()
}

// WrapErr sets a deterministic error in transient store and returns a wrapped error.
// The detMsg is used both for caching and as the format string for the error.
// Usage: return customhookstypes.WrapErr(&ctx, errType, detMsg, args...)
func WrapErr(ctx *sdk.Context, errType error, detMsg string, args ...interface{}) error {
	// Use detMsg as the format string - if it has format verbs, format it first for caching
	var cachedMsg string
	if len(args) > 0 {
		cachedMsg = fmt.Sprintf(detMsg, args...)
	} else {
		cachedMsg = detMsg
	}
	SetDeterministicError(*ctx, cachedMsg)
	// Use Wrap when no args (to avoid linter warning about non-constant format string)
	if len(args) == 0 {
		return errorsmod.Wrap(errType, detMsg)
	}
	return errorsmod.Wrapf(errType, detMsg, args...)
}

// WrapErrSimple sets a deterministic error in transient store and returns a wrapped error.
// This is for cases where detMsg is already a complete string (not a format string).
// Usage: return customhookstypes.WrapErrSimple(&ctx, errType, detMsg)
func WrapErrSimple(ctx *sdk.Context, errType error, detMsg string) error {
	SetDeterministicError(*ctx, detMsg)
	return errorsmod.Wrap(errType, detMsg)
}

// Err sets a deterministic error in transient store and returns a new error.
// The detMsg is used both for caching and as the format string for the error.
// Usage: return customhookstypes.Err(&ctx, detMsg, args...)
func Err(ctx *sdk.Context, detMsg string, args ...interface{}) error {
	// Use detMsg as the format string - if it has format verbs, format it first for caching
	var cachedMsg string
	if len(args) > 0 {
		cachedMsg = fmt.Sprintf(detMsg, args...)
	} else {
		cachedMsg = detMsg
	}
	SetDeterministicError(*ctx, cachedMsg)
	return errorsmod.Wrap(ErrDeterministicError, cachedMsg)
}

// HookData represents the data that can be executed via IBC hooks
type HookData struct {
	SwapAndAction  *SwapAndAction        `json:"swap_and_action,omitempty"`
	TransferTokens *TransferTokensAction `json:"transfer_tokens,omitempty"`
}

// TransferTokensAction represents an IBC hook that triggers a MsgTransferTokens on receive.
// Use case: send IBC tokens with a memo to mint/transfer BitBadges tokens in one cross-chain tx.
// Transfers is kept as json.RawMessage (snake_case) and converted to protobuf types via
// UnmarshalTransfersFromJSON which re-keys snake_case→camelCase and unmarshals into proto types directly.
type TransferTokensAction struct {
	CollectionId   string          `json:"collection_id"`
	Transfers      json.RawMessage `json:"transfers"`
	FailOnError    bool            `json:"fail_on_error"`
	RecoverAddress string          `json:"recover_address,omitempty"`
}

// SwapAndAction represents the Skip-style format for swap and action
type SwapAndAction struct {
	UserSwap                  *UserSwap       `json:"user_swap,omitempty"`
	MinAsset                  *MinAsset       `json:"min_asset,omitempty"`
	TimeoutTimestamp          *uint64         `json:"timeout_timestamp,omitempty"`
	PostSwapAction            *PostSwapAction `json:"post_swap_action,omitempty"`
	DestinationRecoverAddress string          `json:"destination_recover_address,omitempty"`
	Affiliates                []Affiliate     `json:"affiliates,omitempty"`
}

// UserSwap contains the swap operation
type UserSwap struct {
	SwapExactAssetIn *SwapExactAssetIn `json:"swap_exact_asset_in,omitempty"`
}

// SwapExactAssetIn contains the swap operations
type SwapExactAssetIn struct {
	SwapVenueName string      `json:"swap_venue_name,omitempty"`
	Operations    []Operation `json:"operations"`
}

// Operation represents a single swap operation
type Operation struct {
	Pool     string `json:"pool"` // Pool ID as string
	DenomIn  string `json:"denom_in"`
	DenomOut string `json:"denom_out"`
}

// MinAsset represents the minimum asset output
type MinAsset struct {
	Native *NativeAsset `json:"native,omitempty"`
}

// NativeAsset represents a native asset
type NativeAsset struct {
	Denom  string `json:"denom"`
	Amount string `json:"amount"`
}

// PostSwapAction contains actions to execute after swap
type PostSwapAction struct {
	IBCTransfer *IBCTransferInfo `json:"ibc_transfer,omitempty"`
	Transfer    *TransferInfo    `json:"transfer,omitempty"`
}

// TransferInfo contains local transfer information
type TransferInfo struct {
	ToAddress string `json:"to_address"`
}

// IBCTransferInfo contains IBC transfer information
type IBCTransferInfo struct {
	IBCInfo *IBCInfo `json:"ibc_info,omitempty"`
}

// IBCInfo contains IBC transfer details
type IBCInfo struct {
	SourceChannel  string `json:"source_channel"`
	Receiver       string `json:"receiver"`
	Memo           string `json:"memo,omitempty"`
	RecoverAddress string `json:"recover_address,omitempty"`
}

// Affiliate represents an affiliate fee recipient
type Affiliate struct {
	BasisPointsFee string `json:"basis_points_fee"`
	Address        string `json:"address"`
}

const (
	// MaxMemoSize is the maximum size (in bytes) for IBC memo data
	// Security: LOW-009 - Prevents DoS attacks via extremely large memo payloads
	// 64KB is a reasonable limit that allows most legitimate memos while preventing abuse
	MaxMemoSize = 64 * 1024 // 64KB
)

// ParseHookDataFromMemo parses hook data from IBC memo
// Security: LOW-009 - Validates memo size before unmarshaling to prevent DoS attacks
func ParseHookDataFromMemo(memo string) (*HookData, error) {
	if len(memo) == 0 {
		return nil, nil
	}

	// Security: Validate memo size before unmarshaling to prevent DoS
	if len(memo) > MaxMemoSize {
		return nil, errorsmod.Wrapf(ErrMemoSizeExceedsMaximum, "size: %d bytes, max: %d bytes", len(memo), MaxMemoSize)
	}

	var memoObj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(memo), &memoObj); err != nil {
		// Standard ICS-20 memos may be arbitrary plaintext (e.g. exchange deposit tags like "123456")
		// or non-object JSON. Pass through cleanly as having no custom hook data.
		return nil, nil
	}
	if memoObj == nil {
		return nil, nil
	}

	isNonNullJSON := func(raw json.RawMessage) bool {
		trimmed := bytes.TrimSpace(raw)
		return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
	}

	swapAndActionRaw, hasSwapAndAction := memoObj["swap_and_action"]
	if hasSwapAndAction && !isNonNullJSON(swapAndActionRaw) {
		hasSwapAndAction = false
	}
	transferTokensRaw, hasTransferTokens := memoObj["transfer_tokens"]
	if hasTransferTokens && !isNonNullJSON(transferTokensRaw) {
		hasTransferTokens = false
	}

	// Enforce mutual exclusivity
	if hasSwapAndAction && hasTransferTokens {
		return nil, errorsmod.Wrap(ErrMutuallyExclusiveHooks, "memo cannot contain both swap_and_action and transfer_tokens")
	}

	// Check for swap_and_action key
	if hasSwapAndAction {
		var swapAndAction SwapAndAction
		if err := json.Unmarshal(swapAndActionRaw, &swapAndAction); err != nil {
			return nil, err
		}

		return &HookData{
			SwapAndAction: &swapAndAction,
		}, nil
	}

	// Check for transfer_tokens key
	if hasTransferTokens {
		var transferTokens TransferTokensAction
		if err := json.Unmarshal(transferTokensRaw, &transferTokens); err != nil {
			return nil, err
		}

		return &HookData{
			TransferTokens: &transferTokens,
		}, nil
	}

	return nil, nil
}

// NewCustomErrorAcknowledgement creates a custom error acknowledgement with a deterministic error string
// IMPORTANT: The error string must be deterministic (no traces, logs, or non-deterministic values)
// This is used instead of channeltypes.NewErrorAcknowledgement to provide more friendly error messages
func NewCustomErrorAcknowledgement(errorMsg string) ibcexported.Acknowledgement {
	return channeltypes.Acknowledgement{
		Response: &channeltypes.Acknowledgement_Error{
			Error: fmt.Sprintf("swap-and-action-hooks: %s", errorMsg),
		},
	}
}

// NewSuccessAcknowledgement creates a success acknowledgement
// This is used internally to indicate successful execution
func NewSuccessAcknowledgement() ibcexported.Acknowledgement {
	return channeltypes.NewResultAcknowledgement([]byte("success"))
}

// IsSuccessAcknowledgement checks if an acknowledgement indicates success
func IsSuccessAcknowledgement(ack ibcexported.Acknowledgement) bool {
	return ack.Success()
}

// GetAckError extracts the error message from an acknowledgement.
// Returns the error message and true if the acknowledgement is an error, empty string and false otherwise.
func GetAckError(ack ibcexported.Acknowledgement) (string, bool) {
	channelAck, ok := ack.(channeltypes.Acknowledgement)
	if !ok {
		return "", false
	}
	if errResp, ok := channelAck.Response.(*channeltypes.Acknowledgement_Error); ok {
		return errResp.Error, true
	}
	return "", false
}
