// Package tokenization implements a precompiled contract for the BitBadges tokenization module.
// This precompile enables Solidity smart contracts to interact with the tokenization system
// through a standardized EVM interface.
//
// The precompile is available at address 0x0000000000000000000000000000000000001001 and provides
// both transaction methods (state-changing operations) and query methods (read-only operations).
//
// Transaction Methods:
//   - transferTokens: Transfer tokens from the caller to one or more recipients
//   - setIncomingApproval: Set an incoming approval for the caller
//   - setOutgoingApproval: Set an outgoing approval for the caller
//
// Query Methods:
//   - getCollection: Query collection data by ID
//   - getBalance: Query balance data for a user address
//   - getBalanceAmount: Query balance amount for specific token IDs and ownership times
//   - getTotalSupply: Query total supply for specific token IDs and ownership times
//   - And many more query methods for approvals, trackers, votes, etc.
//
// All methods use structured error handling with error codes for consistent error reporting.
// Input validation is performed on all parameters to ensure security and correctness.
package tokenization

import (
	"bytes"
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math/big"
	"reflect"
	"strings"

	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/pkg/evmcompat"
	tokenizationkeeper "github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	tokenizationtypes "github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	cmn "github.com/cosmos/evm/precompiles/common"
	"github.com/cosmos/gogoproto/proto"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/vm"
)

const (
	// Base gas costs for transactions
	// IMPORTANT: These values are DEDUCTED from the transaction gas before the precompile runs.
	// The actual execution gas comes from the remaining gas (contract.Gas after deduction).
	// Setting these too high causes "out of gas" errors because there's not enough remaining
	// gas for the Cosmos SDK operations. Keep these as minimal entry fees.
	GasTransferTokensBase            = 30_000
	GasSetIncomingApprovalBase       = 20_000
	GasSetOutgoingApprovalBase       = 20_000
	GasCreateCollectionBase          = 50_000
	GasUpdateCollectionBase          = 40_000
	GasDeleteCollectionBase          = 20_000
	GasCreateAddressListsBase        = 30_000
	GasUpdateUserApprovalsBase       = 30_000
	GasDeleteIncomingApprovalBase    = 15_000
	GasDeleteOutgoingApprovalBase    = 15_000
	GasPurgeApprovalsBase            = 25_000
	GasCreateDynamicStoreBase        = 20_000
	GasUpdateDynamicStoreBase        = 20_000
	GasDeleteDynamicStoreBase        = 15_000
	GasSetDynamicStoreValueBase      = 15_000
	GasSetValidTokenIdsBase          = 20_000
	GasSetManagerBase                = 15_000
	GasSetCollectionMetadataBase     = 15_000
	GasSetTokenMetadataBase          = 20_000
	GasSetCustomDataBase             = 15_000
	GasSetStandardsBase              = 15_000
	GasSetCollectionApprovalsBase    = 30_000
	GasSetIsArchivedBase             = 15_000
	GasCastVoteBase                  = 15_000
	GasUniversalUpdateCollectionBase = 50_000

	// Gas costs per element for dynamic calculations
	GasPerRecipient          = 5_000
	GasPerTokenIdRange       = 1_000
	GasPerOwnershipTimeRange = 1_000
	GasPerApprovalField      = 500
	GasPerAddressListEntry   = 200

	// Gas costs for queries (lower since they're read-only)
	GasGetCollectionBase         = 3_000
	GasGetBalanceBase            = 3_000
	GasGetAddressList            = 5_000
	GasGetApprovalTracker        = 5_000
	GasGetChallengeTracker       = 5_000
	GasGetETHSignatureTracker    = 5_000
	GasGetDynamicStore           = 5_000
	GasGetDynamicStoreValue      = 5_000
	GasGetWrappableBalances      = 5_000
	GasIsAddressReservedProtocol = 2_000
	GasGetAllReservedProtocol    = 5_000
	GasGetVote                   = 5_000
	GasGetVotes                  = 5_000
	GasGetCollectionStats        = 3_000
	GasGetBalanceForToken        = 3_000
	GasResolveDenom              = 3_000
	GasParams                    = 2_000
	GasGetBalanceAmountBase      = 3_000
	GasGetTotalSupplyBase        = 3_000
	GasPerQueryRange             = 500
	GasConvertAddress            = 500 // Pure address conversion (no state access)
	GasRangeContains             = 200 // Simple range check
	GasRangesOverlap             = 200 // Two range overlap check
	GasSearchInRanges            = 500 // Search in JSON ranges array
	GasGetBalanceForIdAndTime    = 500 // Parse JSON and search balances
	GasGetReservedListId         = 300 // Reserved list ID generation
	GasExecuteMultipleBase       = 10_000
	GasPerMessageInBatch         = 1_000
	GasPerInputChunk             = 100  // Gas per 32-byte chunk of input for JSON parsing cost (security fix)
	MaxMessagesPerBatch          = 50   // Maximum number of messages allowed in executeMultiple batch
	MaxQueryArraySize            = 1000 // Maximum size for tokenIds and ownershipTimes arrays in queries
)

var _ vm.PrecompiledContract = &Precompile{}

// Name implements vm.PrecompiledContract (geth 1.17).
func (Precompile) Name() string {
	return "tokenization"
}

var (
	// Embed abi json file to the executable binary. Needed when importing as dependency.
	//
	//go:embed abi.json
	f   []byte
	ABI abi.ABI
	// abiLoadError stores any error from ABI loading for lazy error reporting
	abiLoadError error
)

func init() {
	// abi.json is a Hardhat artifact ({_format, contractName, abi, ...}),
	// not a bare ABI array. cosmos/evm v0.6's cmn.LoadABI unwrapped it; v0.7
	// removed that helper and its replacement rejects contracts with no
	// bytecode, which precompile interfaces always are. So unwrap it here.
	var artifact struct {
		ABI json.RawMessage `json:"abi"`
	}
	if abiLoadError = json.Unmarshal(f, &artifact); abiLoadError == nil {
		ABI, abiLoadError = abi.JSON(bytes.NewReader(artifact.ABI))
	}
	if abiLoadError != nil {
		// Log the error but don't panic - the error will be returned when the precompile is used
		// This allows the chain to start even if the ABI is malformed, but the precompile will be disabled
		fmt.Printf("WARNING: Failed to load tokenization precompile ABI: %v\n", abiLoadError)
	}
}

// GetABILoadError returns any error that occurred during ABI loading
// This can be checked by callers to verify the precompile is properly initialized
func GetABILoadError() error {
	return abiLoadError
}

// Precompile defines the tokenization precompile
type Precompile struct {
	cmn.Precompile

	abi.ABI
	tokenizationKeeper *tokenizationkeeper.Keeper
}

// NewPrecompile creates a new tokenization Precompile instance implementing the
// PrecompiledContract interface.
//
// bankKeeper feeds the balance handler that replays the bank events emitted
// by the keeper (coin transfers, wrapping) into the EVM StateDB, so that a
// balance the precompile moved is not overwritten by the StateDB at commit.
// It may be nil only for unit tests that never run inside the EVM.
func NewPrecompile(
	tokenizationKeeper *tokenizationkeeper.Keeper,
	bankKeeper cmn.BankKeeper,
) *Precompile {
	p := &Precompile{
		Precompile: cmn.Precompile{
			KvGasConfig:          storetypes.KVGasConfig(),
			TransientKVGasConfig: storetypes.TransientGasConfig(),
			ContractAddress:      common.HexToAddress(TokenizationPrecompileAddress),
		},
		ABI:                ABI,
		tokenizationKeeper: tokenizationKeeper,
	}
	if bankKeeper != nil {
		p.BalanceHandlerFactory = evmcompat.NewBalanceHandlerFactory(bankKeeper)
	}
	return p
}

// TokenizationPrecompileAddress is the address of the tokenization precompile
// Using standard precompile address range: 0x0000000000000000000000000000000000001001
const TokenizationPrecompileAddress = "0x0000000000000000000000000000000000001001"

// GetCallerAddress gets the caller address and converts it to Cosmos format
// This should be used for ALL transaction methods to set the Creator field
// SECURITY: This ensures the creator is always the actual caller, preventing impersonation
// The caller is obtained from contract.Caller() which returns the EVM msg.sender
// and cannot be spoofed by malicious contracts
func (p Precompile) GetCallerAddress(contract *vm.Contract) (string, error) {
	caller := contract.Caller()
	if err := VerifyCaller(caller); err != nil {
		return "", err
	}
	return sdk.AccAddress(caller.Bytes()).String(), nil
}

// RequiredGas calculates the precompiled contract's base gas rate.
// Returns a conservative estimate that accounts for Cosmos SDK operations to help
// estimateGas converge on a working value.
func (p Precompile) RequiredGas(input []byte) uint64 {
	// NOTE: This check avoid panicking when trying to decode the method ID
	if len(input) < 4 {
		return 0
	}

	methodID := input[:4]

	method, err := p.MethodById(methodID)
	if err != nil {
		// This should never happen since this method is going to fail during Run
		return 0
	}

	// Get base gas for the method
	var baseGas uint64
	var isTransaction bool

	// For methods that require dynamic gas calculation, we return a base amount
	// The actual gas will be calculated in Execute based on input size
	switch method.Name {
	// Transaction methods
	case TransferTokensMethod:
		baseGas = GasTransferTokensBase
		isTransaction = true
	case SetIncomingApprovalMethod:
		baseGas = GasSetIncomingApprovalBase
		isTransaction = true
	case SetOutgoingApprovalMethod:
		baseGas = GasSetOutgoingApprovalBase
		isTransaction = true
	case CreateCollectionMethod:
		baseGas = GasCreateCollectionBase
		isTransaction = true
	case UpdateCollectionMethod:
		baseGas = GasUpdateCollectionBase
		isTransaction = true
	case DeleteCollectionMethod:
		baseGas = GasDeleteCollectionBase
		isTransaction = true
	case CreateAddressListsMethod:
		baseGas = GasCreateAddressListsBase
		isTransaction = true
	case UpdateUserApprovalsMethod:
		baseGas = GasUpdateUserApprovalsBase
		isTransaction = true
	case DeleteIncomingApprovalMethod:
		baseGas = GasDeleteIncomingApprovalBase
		isTransaction = true
	case DeleteOutgoingApprovalMethod:
		baseGas = GasDeleteOutgoingApprovalBase
		isTransaction = true
	case PurgeApprovalsMethod:
		baseGas = GasPurgeApprovalsBase
		isTransaction = true
	case CreateDynamicStoreMethod:
		baseGas = GasCreateDynamicStoreBase
		isTransaction = true
	case UpdateDynamicStoreMethod:
		baseGas = GasUpdateDynamicStoreBase
		isTransaction = true
	case DeleteDynamicStoreMethod:
		baseGas = GasDeleteDynamicStoreBase
		isTransaction = true
	case SetDynamicStoreValueMethod:
		baseGas = GasSetDynamicStoreValueBase
		isTransaction = true
	case SetValidTokenIdsMethod:
		baseGas = GasSetValidTokenIdsBase
		isTransaction = true
	case SetManagerMethod:
		baseGas = GasSetManagerBase
		isTransaction = true
	case SetCollectionMetadataMethod:
		baseGas = GasSetCollectionMetadataBase
		isTransaction = true
	case SetTokenMetadataMethod:
		baseGas = GasSetTokenMetadataBase
		isTransaction = true
	case SetCustomDataMethod:
		baseGas = GasSetCustomDataBase
		isTransaction = true
	case SetStandardsMethod:
		baseGas = GasSetStandardsBase
		isTransaction = true
	case SetCollectionApprovalsMethod:
		baseGas = GasSetCollectionApprovalsBase
		isTransaction = true
	case SetIsArchivedMethod:
		baseGas = GasSetIsArchivedBase
		isTransaction = true
	case CastVoteMethod:
		baseGas = GasCastVoteBase
		isTransaction = true
	case UniversalUpdateCollectionMethod:
		baseGas = GasUniversalUpdateCollectionBase
		isTransaction = true
	case ExecuteMultipleMethod:
		// Compute O(1) base gas estimate; per-message gas is charged in HandleExecuteMultiple
		// after SetupABI validates input bounds and unpacks the arguments.
		baseGas = GasExecuteMultipleBase
		isTransaction = true
	// Query methods
	case GetCollectionMethod:
		baseGas = GasGetCollectionBase
	case GetBalanceMethod:
		baseGas = GasGetBalanceBase
	case GetAddressListMethod:
		baseGas = GasGetAddressList
	case GetApprovalTrackerMethod:
		baseGas = GasGetApprovalTracker
	case GetChallengeTrackerMethod:
		baseGas = GasGetChallengeTracker
	case GetETHSignatureTrackerMethod:
		baseGas = GasGetETHSignatureTracker
	case GetDynamicStoreMethod:
		baseGas = GasGetDynamicStore
	case GetDynamicStoreValueMethod:
		baseGas = GasGetDynamicStoreValue
	case GetWrappableBalancesMethod:
		baseGas = GasGetWrappableBalances
	case IsAddressReservedProtocolMethod:
		baseGas = GasIsAddressReservedProtocol
	case GetAllReservedProtocolAddressesMethod:
		baseGas = GasGetAllReservedProtocol
	case GetVoteMethod:
		baseGas = GasGetVote
	case GetVotesMethod:
		baseGas = GasGetVotes
	case GetCollectionStatsMethod:
		baseGas = GasGetCollectionStats
	case GetBalanceForTokenMethod:
		baseGas = GasGetBalanceForToken
	case ResolveDenomMethod:
		baseGas = GasResolveDenom
	case ParamsMethod:
		baseGas = GasParams
	case GetBalanceAmountMethod:
		baseGas = GasGetBalanceAmountBase
	case GetTotalSupplyMethod:
		baseGas = GasGetTotalSupplyBase
	// Pure address converter methods
	case ConvertEvmAddressToBech32Method, ConvertBech32ToEvmAddressMethod:
		baseGas = GasConvertAddress
	// Utility helper methods (pure, no state access)
	case RangeContainsMethod:
		baseGas = GasRangeContains
	case RangesOverlapMethod:
		baseGas = GasRangesOverlap
	case SearchInRangesMethod:
		baseGas = GasSearchInRanges
	case GetBalanceForIdAndTimeMethod:
		baseGas = GasGetBalanceForIdAndTime
	case GetReservedListIdMethod:
		baseGas = GasGetReservedListId
	default:
		return 0
	}

	// Every method is priced by input size: the JSON has to be parsed and
	// validated before the per-element charges in MeterMessage can apply.
	baseGas += uint64(len(input)/32) * GasPerInputChunk

	// Add buffer for Cosmos SDK operations to help estimateGas converge
	// Transactions need more buffer due to state writes, bank transfers, etc.
	if isTransaction {
		return baseGas + 200_000
	}

	// Queries need less buffer but still need some for state reads
	return baseGas + 50_000
}

func (p Precompile) Run(evm *vm.EVM, contract *vm.Contract, readonly bool) ([]byte, error) {
	// Check if ABI loaded successfully during init
	if abiLoadError != nil {
		return nil, fmt.Errorf("tokenization precompile unavailable: ABI failed to load: %w", abiLoadError)
	}

	// Reject any value transfer: tokenization precompile is strictly non-payable
	if v := contract.Value(); v != nil && v.Sign() > 0 {
		return nil, fmt.Errorf("tokenization precompile is non-payable: cannot accept msg.value %s", v.String())
	}

	// Verify contract.Input is set
	if len(contract.Input) == 0 {
		return nil, fmt.Errorf("contract.Input is empty - precompile cannot execute without input data")
	}

	return evmcompat.RunNativeAction(p.Precompile, evm, contract, func(ctx sdk.Context) ([]byte, error) {
		result, methodName, err := p.ExecuteWithMethodName(ctx, contract, readonly)

		// Gas is tracked by the EVM, we log the method for monitoring
		LogPrecompileUsage(ctx, methodName, err == nil, 0, err)

		return result, err
	})
}

// Execute executes the precompiled contract tokenization methods defined in the ABI.
// Deprecated: Use ExecuteWithMethodName instead for better performance (avoids double method lookup).
func (p Precompile) Execute(ctx sdk.Context, contract *vm.Contract, readOnly bool) ([]byte, error) {
	bz, _, err := p.ExecuteWithMethodName(ctx, contract, readOnly)
	return bz, err
}

// precheckExecuteMultipleBatchSize rejects executeMultiple ABI payloads whose
// declared tuple[] length exceeds MaxMessagesPerBatch before cmn.SetupABI
// materializes the unpacked slice via reflection. Truncated or malformed offsets
// return nil so cmn.SetupABI reports its standard ABI decode errors unchanged.
func precheckExecuteMultipleBatchSize(argsBz []byte) error {
	if len(argsBz) < 64 {
		return nil
	}
	for i := 0; i < 24; i++ {
		if argsBz[i] != 0 {
			return nil
		}
	}
	arrOff := binary.BigEndian.Uint64(argsBz[24:32])
	if arrOff > uint64(len(argsBz)-32) {
		return nil
	}
	for i := arrOff; i < arrOff+24; i++ {
		if argsBz[i] != 0 {
			return ErrInvalidInput(fmt.Sprintf("messages array exceeds maximum batch size (max %d)", MaxMessagesPerBatch))
		}
	}
	batchLen := binary.BigEndian.Uint64(argsBz[arrOff+24 : arrOff+32])
	if batchLen > MaxMessagesPerBatch {
		return ErrInvalidInput(fmt.Sprintf("messages array exceeds maximum batch size: %d > %d", batchLen, MaxMessagesPerBatch))
	}
	return nil
}

// ExecuteWithMethodName executes the precompiled contract and returns the method name for logging.
// This avoids the double MethodById() lookup that occurs when logging separately.
func (p Precompile) ExecuteWithMethodName(ctx sdk.Context, contract *vm.Contract, readOnly bool) ([]byte, string, error) {
	if contract != nil {
		if v := contract.Value(); v != nil && v.Sign() > 0 {
			return nil, "unknown", fmt.Errorf("tokenization precompile is non-payable: cannot accept msg.value %s", v.String())
		}
		if !readOnly && len(contract.Input) >= 4 {
			if m, ok := p.ABI.Methods[ExecuteMultipleMethod]; ok && bytes.Equal(contract.Input[:4], m.ID) {
				if contract.Address() != p.Address() {
					return nil, ExecuteMultipleMethod, fmt.Errorf("tokenization precompile state-changing method %s does not support delegated or callcode execution", ExecuteMultipleMethod)
				}
				if err := precheckExecuteMultipleBatchSize(contract.Input[4:]); err != nil {
					return nil, ExecuteMultipleMethod, err
				}
			}
		}
	}

	method, args, err := cmn.SetupABI(p.ABI, contract, readOnly, p.IsTransaction)
	if err != nil {
		return nil, "unknown", fmt.Errorf("SetupABI failed: %w", err)
	}

	if p.IsTransaction(method) && contract.Address() != p.Address() {
		return nil, method.Name, fmt.Errorf("tokenization precompile state-changing method %s does not support delegated or callcode execution", method.Name)
	}

	// Handle executeMultiple specially as it has different argument structure
	if method.Name == ExecuteMultipleMethod {
		if len(args) != 1 {
			return nil, method.Name, ErrInvalidInput(fmt.Sprintf("expected 1 unpacked argument, got %d", len(args)))
		}

		// ABI unpacks tuple arrays - handle different formats using args already validated by SetupABI
		var messages []interface{}

		// Case 1: []interface{} (most common)
		if msgs, ok := args[0].([]interface{}); ok {
			messages = msgs
		} else {
			// Case 2: Struct slice with JSON tags (what go-ethereum ABI returns for tuples)
			// Use reflection to handle the struct slice
			val := reflect.ValueOf(args[0])
			if val.Kind() == reflect.Slice {
				messages = make([]interface{}, val.Len())
				for i := 0; i < val.Len(); i++ {
					elem := val.Index(i)
					if elem.Kind() == reflect.Struct {
						// Extract MessageType and MsgJson fields
						msgTypeField := elem.FieldByName("MessageType")
						msgJsonField := elem.FieldByName("MsgJson")

						if msgTypeField.IsValid() && msgJsonField.IsValid() {
							// Convert to []interface{} format [messageType, msgJson]
							messages[i] = []interface{}{
								msgTypeField.String(),
								msgJsonField.String(),
							}
						} else {
							return nil, method.Name, ErrInvalidInput(fmt.Sprintf(
								"struct at index %d missing MessageType or MsgJson fields", i))
						}
					} else {
						// If not a struct, try to use as-is
						messages[i] = elem.Interface()
					}
				}
			} else {
				return nil, method.Name, ErrInvalidInput(fmt.Sprintf(
					"expected messages array (slice), got type %T. "+
						"Value: %+v. "+
						"This indicates the ABI tuple array format is not as expected.",
					args[0], args[0]))
			}
		}

		bz, err := p.HandleExecuteMultiple(ctx, method, messages, contract)
		return bz, method.Name, err
	}

	// Handle pure address converter methods (no state access, no JSON)
	if method.Name == ConvertEvmAddressToBech32Method {
		bz, err := p.HandleConvertEvmAddressToBech32(method, args)
		return bz, method.Name, err
	}
	if method.Name == ConvertBech32ToEvmAddressMethod {
		bz, err := p.HandleConvertBech32ToEvmAddress(method, args)
		return bz, method.Name, err
	}

	// Handle pure utility helper methods (no state access)
	if method.Name == RangeContainsMethod {
		bz, err := p.HandleRangeContains(method, args)
		return bz, method.Name, err
	}
	if method.Name == RangesOverlapMethod {
		bz, err := p.HandleRangesOverlap(method, args)
		return bz, method.Name, err
	}
	if method.Name == SearchInRangesMethod {
		bz, err := p.HandleSearchInRanges(ctx, method, args)
		return bz, method.Name, err
	}
	if method.Name == GetBalanceForIdAndTimeMethod {
		bz, err := p.HandleGetBalanceForIdAndTime(ctx, method, args)
		return bz, method.Name, err
	}
	if method.Name == GetReservedListIdMethod {
		bz, err := p.HandleGetReservedListId(method, args)
		return bz, method.Name, err
	}

	// Extract JSON string from args for other methods
	if len(args) != 1 {
		return nil, method.Name, ErrInvalidInput(fmt.Sprintf("expected 1 argument (JSON string), got %d", len(args)))
	}

	jsonStr, ok := args[0].(string)
	if !ok {
		return nil, method.Name, ErrInvalidInput("expected JSON string as first argument")
	}

	// Route to transaction or query handler
	var bz []byte
	if p.IsTransaction(method) {
		bz, err = p.HandleTransaction(ctx, method, jsonStr, contract)
	} else {
		bz, err = p.handleQueryReadOnly(ctx, method, jsonStr)
	}

	return bz, method.Name, err
}

// handleQueryReadOnly dispatches a query on a throw-away branch of the store.
//
// Some query paths share keeper code with transactions and write on first
// access: GetBalanceOrApplyDefault initialises the approval versions of an
// address that has no stored balance. A view method called from inside a
// transaction or STATICCALL must not leave behind store writes or emitted
// events, so both store mutations and events on the branch are discarded.
// Gas already consumed stays charged.
func (p Precompile) handleQueryReadOnly(ctx sdk.Context, method *abi.Method, jsonStr string) ([]byte, error) {
	branch := evmcompat.NewAtomicContext(ctx)
	defer branch.Rollback()
	queryCtx := branch.Ctx()

	switch method.Name {
	case GetBalanceAmountMethod:
		return p.HandleGetBalanceAmount(queryCtx, method, jsonStr)
	case GetTotalSupplyMethod:
		return p.HandleGetTotalSupply(queryCtx, method, jsonStr)
	case GetAllReservedProtocolAddressesMethod:
		return p.HandleGetAllReservedProtocolAddresses(queryCtx, method, jsonStr)
	case IsAddressReservedProtocolMethod:
		return p.HandleIsAddressReservedProtocol(queryCtx, method, jsonStr)
	default:
		return p.HandleQuery(queryCtx, method, jsonStr)
	}
}

// HandleTransaction handles a transaction by unmarshaling JSON and executing via keeper
func (p Precompile) HandleTransaction(ctx sdk.Context, method *abi.Method, jsonStr string, contract *vm.Contract) ([]byte, error) {
	// Unmarshal JSON to Msg
	msg, err := p.unmarshalMsgFromJSON(ctx, method.Name, jsonStr, contract)
	if err != nil {
		return nil, fmt.Errorf("failed to unmarshal JSON for method %s: %w", method.Name, err)
	}

	// Execute message via keeper
	msgServer := tokenizationkeeper.NewMsgServerImpl(p.tokenizationKeeper)

	// Route to appropriate handler based on message type
	// Extract return values according to ABI outputs
	var result interface{}
	switch m := msg.(type) {
	case *tokenizationtypes.MsgTransferTokens:
		_, err = msgServer.TransferTokens(ctx, m)
		result = true // ABI: bool success
	case *tokenizationtypes.MsgSetIncomingApproval:
		_, err = msgServer.SetIncomingApproval(ctx, m)
		result = true // ABI: bool success
	case *tokenizationtypes.MsgSetOutgoingApproval:
		_, err = msgServer.SetOutgoingApproval(ctx, m)
		result = true // ABI: bool success
	case *tokenizationtypes.MsgCreateCollection:
		resp, createErr := msgServer.CreateCollection(ctx, m)
		err = createErr
		if err != nil {
			// Error will be handled below
		} else if resp == nil {
			return nil, WrapError(fmt.Errorf("response is nil"), ErrorCodeInternalError, "CreateCollection returned nil response")
		} else {
			result = resp.CollectionId.BigInt() // ABI: uint256 collectionId
		}
	case *tokenizationtypes.MsgUpdateCollection:
		resp, updateErr := msgServer.UpdateCollection(ctx, m)
		err = updateErr
		if err != nil {
			// Error will be handled below
		} else if resp == nil {
			return nil, WrapError(fmt.Errorf("response is nil"), ErrorCodeInternalError, "UpdateCollection returned nil response")
		} else {
			result = resp.CollectionId.BigInt() // ABI: uint256 collectionId
		}
	case *tokenizationtypes.MsgDeleteCollection:
		_, err = msgServer.DeleteCollection(ctx, m)
		result = true // ABI: bool success
	case *tokenizationtypes.MsgCreateAddressLists:
		_, err = msgServer.CreateAddressLists(ctx, m)
		result = true // ABI: bool success
	case *tokenizationtypes.MsgUpdateUserApprovals:
		_, err = msgServer.UpdateUserApprovals(ctx, m)
		result = true // ABI: bool success
	case *tokenizationtypes.MsgDeleteIncomingApproval:
		_, err = msgServer.DeleteIncomingApproval(ctx, m)
		result = true // ABI: bool success
	case *tokenizationtypes.MsgDeleteOutgoingApproval:
		_, err = msgServer.DeleteOutgoingApproval(ctx, m)
		result = true // ABI: bool success
	case *tokenizationtypes.MsgPurgeApprovals:
		resp, purgeErr := msgServer.PurgeApprovals(ctx, m)
		err = purgeErr
		if err != nil {
			// Error will be handled below
		} else if resp == nil {
			return nil, WrapError(fmt.Errorf("response is nil"), ErrorCodeInternalError, "PurgeApprovals returned nil response")
		} else {
			result = resp.NumPurged.BigInt() // ABI: uint256 numPurged
		}
	case *tokenizationtypes.MsgCreateDynamicStore:
		resp, createErr := msgServer.CreateDynamicStore(ctx, m)
		err = createErr
		if err != nil {
			// Error will be handled below
		} else if resp == nil {
			return nil, WrapError(fmt.Errorf("response is nil"), ErrorCodeInternalError, "CreateDynamicStore returned nil response")
		} else {
			result = resp.StoreId.BigInt() // ABI: uint256 storeId
		}
	case *tokenizationtypes.MsgUpdateDynamicStore:
		_, err = msgServer.UpdateDynamicStore(ctx, m)
		result = true // ABI: bool success
	case *tokenizationtypes.MsgDeleteDynamicStore:
		_, err = msgServer.DeleteDynamicStore(ctx, m)
		result = true // ABI: bool success
	case *tokenizationtypes.MsgSetDynamicStoreValue:
		_, err = msgServer.SetDynamicStoreValue(ctx, m)
		result = true // ABI: bool success
	case *tokenizationtypes.MsgSetValidTokenIds:
		resp, setErr := msgServer.SetValidTokenIds(ctx, m)
		err = setErr
		if err != nil {
			// Error will be handled below
		} else if resp == nil {
			return nil, WrapError(fmt.Errorf("response is nil"), ErrorCodeInternalError, "SetValidTokenIds returned nil response")
		} else {
			result = resp.CollectionId.BigInt() // ABI: uint256 collectionId
		}
	case *tokenizationtypes.MsgSetManager:
		resp, setErr := msgServer.SetManager(ctx, m)
		err = setErr
		if err != nil {
			// Error will be handled below
		} else if resp == nil {
			return nil, WrapError(fmt.Errorf("response is nil"), ErrorCodeInternalError, "SetManager returned nil response")
		} else {
			result = resp.CollectionId.BigInt() // ABI: uint256 collectionId
		}
	case *tokenizationtypes.MsgSetCollectionMetadata:
		resp, setErr := msgServer.SetCollectionMetadata(ctx, m)
		err = setErr
		if err != nil {
			// Error will be handled below
		} else if resp == nil {
			return nil, WrapError(fmt.Errorf("response is nil"), ErrorCodeInternalError, "SetCollectionMetadata returned nil response")
		} else {
			result = resp.CollectionId.BigInt() // ABI: uint256 collectionId
		}
	case *tokenizationtypes.MsgSetTokenMetadata:
		resp, setErr := msgServer.SetTokenMetadata(ctx, m)
		err = setErr
		if err != nil {
			// Error will be handled below
		} else if resp == nil {
			return nil, WrapError(fmt.Errorf("response is nil"), ErrorCodeInternalError, "SetTokenMetadata returned nil response")
		} else {
			result = resp.CollectionId.BigInt() // ABI: uint256 collectionId
		}
	case *tokenizationtypes.MsgSetCustomData:
		resp, setErr := msgServer.SetCustomData(ctx, m)
		err = setErr
		if err != nil {
			// Error will be handled below
		} else if resp == nil {
			return nil, WrapError(fmt.Errorf("response is nil"), ErrorCodeInternalError, "SetCustomData returned nil response")
		} else {
			result = resp.CollectionId.BigInt() // ABI: uint256 collectionId
		}
	case *tokenizationtypes.MsgSetStandards:
		resp, setErr := msgServer.SetStandards(ctx, m)
		err = setErr
		if err != nil {
			// Error will be handled below
		} else if resp == nil {
			return nil, WrapError(fmt.Errorf("response is nil"), ErrorCodeInternalError, "SetStandards returned nil response")
		} else {
			result = resp.CollectionId.BigInt() // ABI: uint256 collectionId
		}
	case *tokenizationtypes.MsgSetCollectionApprovals:
		resp, setErr := msgServer.SetCollectionApprovals(ctx, m)
		err = setErr
		if err != nil {
			// Error will be handled below
		} else if resp == nil {
			return nil, WrapError(fmt.Errorf("response is nil"), ErrorCodeInternalError, "SetCollectionApprovals returned nil response")
		} else {
			result = resp.CollectionId.BigInt() // ABI: uint256 collectionId
		}
	case *tokenizationtypes.MsgSetIsArchived:
		resp, setErr := msgServer.SetIsArchived(ctx, m)
		err = setErr
		if err != nil {
			// Error will be handled below
		} else if resp == nil {
			return nil, WrapError(fmt.Errorf("response is nil"), ErrorCodeInternalError, "SetIsArchived returned nil response")
		} else {
			result = resp.CollectionId.BigInt() // ABI: uint256 collectionId
		}
	case *tokenizationtypes.MsgCastVote:
		_, err = msgServer.CastVote(ctx, m)
		result = true // ABI: bool success
	case *tokenizationtypes.MsgUniversalUpdateCollection:
		resp, updateErr := msgServer.UniversalUpdateCollection(ctx, m)
		err = updateErr
		if err != nil {
			// Error will be handled below
		} else if resp == nil {
			return nil, WrapError(fmt.Errorf("response is nil"), ErrorCodeInternalError, "UniversalUpdateCollection returned nil response")
		} else {
			result = resp.CollectionId.BigInt() // ABI: uint256 collectionId
		}
	default:
		return nil, ErrInvalidInput(fmt.Sprintf("unsupported message type for method: %s", method.Name))
	}

	if err != nil {
		return nil, WrapError(err, ErrorCodeTransferFailed, "transaction failed")
	}

	// Pack response - methods return specific values (collectionId, storeId) or bool success
	// Check if method has outputs defined
	if len(method.Outputs) == 0 {
		return []byte{}, nil
	}

	packed, packErr := method.Outputs.Pack(result)
	if packErr != nil {
		return nil, WrapError(packErr, ErrorCodeInternalError, "failed to pack result")
	}
	if len(packed) == 0 {
		return nil, WrapError(fmt.Errorf("packing returned empty result"), ErrorCodeInternalError, "packing returned empty byte slice")
	}
	return packed, nil
}

// HandleExecuteMultiple handles multiple messages in a single atomic transaction
func (p Precompile) HandleExecuteMultiple(ctx sdk.Context, method *abi.Method, messages []interface{}, contract *vm.Contract) ([]byte, error) {
	if len(messages) == 0 {
		return nil, ErrInvalidInput("messages array cannot be empty")
	}

	// Enforce maximum batch size
	if len(messages) > MaxMessagesPerBatch {
		return nil, ErrInvalidInput(fmt.Sprintf("messages array exceeds maximum batch size: %d > %d", len(messages), MaxMessagesPerBatch))
	}

	// Charge per-message batch gas after SetupABI has verified input bounds.
	ctx.GasMeter().ConsumeGas(uint64(len(messages))*GasPerMessageInBatch, "executeMultiple batch messages")

	// Execute the entire batch inside an atomic context so that if any message
	// fails (or packing fails), all prior state mutations and events from
	// earlier messages in the batch are rolled back cleanly in both EVM and
	// direct Cosmos contexts.
	atomic := evmcompat.NewAtomicContext(ctx)
	defer atomic.Rollback()
	batchCtx := atomic.Ctx()

	msgServer := tokenizationkeeper.NewMsgServerImpl(p.tokenizationKeeper)
	results := make([][]byte, 0, len(messages))

	// Process each message sequentially
	for i, msgInterface := range messages {
		var messageType, msgJson string

		// Parse message tuple - can be either []interface{} or map[string]interface{}
		if msgTuple, ok := msgInterface.([]interface{}); ok && len(msgTuple) == 2 {
			// Tuple as slice: [messageType, msgJson]
			var ok1, ok2 bool
			messageType, ok1 = msgTuple[0].(string)
			msgJson, ok2 = msgTuple[1].(string)
			if !ok1 || !ok2 {
				return nil, WrapErrorWithContext(
					fmt.Errorf("invalid message tuple types at index %d", i),
					ErrorCodeInvalidInput,
					"messageType and msgJson must be strings",
					fmt.Sprintf("message index %d", i),
				)
			}
		} else if msgMap, ok := msgInterface.(map[string]interface{}); ok {
			// Tuple as map: {"messageType": "...", "msgJson": "..."}
			var ok1, ok2 bool
			messageType, ok1 = msgMap["messageType"].(string)
			msgJson, ok2 = msgMap["msgJson"].(string)
			if !ok1 || !ok2 {
				return nil, WrapErrorWithContext(
					fmt.Errorf("invalid message map format at index %d", i),
					ErrorCodeInvalidInput,
					"message map must contain 'messageType' and 'msgJson' string fields",
					fmt.Sprintf("message index %d", i),
				)
			}
		} else {
			return nil, WrapErrorWithContext(
				fmt.Errorf("invalid message format at index %d: expected tuple or map", i),
				ErrorCodeInvalidInput,
				"each message must be a tuple [messageType, msgJson] or map {messageType, msgJson}",
				fmt.Sprintf("message index %d", i),
			)
		}

		// Route and unmarshal message
		msg, err := p.routeMessageByType(batchCtx, messageType, msgJson, contract)
		if err != nil {
			return nil, WrapErrorWithContext(
				err,
				ErrorCodeInvalidInput,
				"failed to route message",
				fmt.Sprintf("message index %d, type: %s", i, messageType),
			)
		}

		// Execute message via keeper
		var result interface{}
		switch m := msg.(type) {
		case *tokenizationtypes.MsgTransferTokens:
			_, err = msgServer.TransferTokens(batchCtx, m)
			if err == nil {
				result = true
			}
		case *tokenizationtypes.MsgSetIncomingApproval:
			_, err = msgServer.SetIncomingApproval(batchCtx, m)
			if err == nil {
				result = true
			}
		case *tokenizationtypes.MsgSetOutgoingApproval:
			_, err = msgServer.SetOutgoingApproval(batchCtx, m)
			if err == nil {
				result = true
			}
		case *tokenizationtypes.MsgCreateCollection:
			resp, createErr := msgServer.CreateCollection(batchCtx, m)
			err = createErr
			if err == nil {
				if resp == nil {
					return nil, WrapErrorWithContext(
						fmt.Errorf("response is nil"),
						ErrorCodeInternalError,
						"CreateCollection returned nil response",
						fmt.Sprintf("message index %d", i),
					)
				}
				result = resp.CollectionId.BigInt()
			}
		case *tokenizationtypes.MsgUpdateCollection:
			resp, updateErr := msgServer.UpdateCollection(batchCtx, m)
			err = updateErr
			if err == nil {
				if resp == nil {
					return nil, WrapErrorWithContext(
						fmt.Errorf("response is nil"),
						ErrorCodeInternalError,
						"UpdateCollection returned nil response",
						fmt.Sprintf("message index %d", i),
					)
				}
				result = resp.CollectionId.BigInt()
			}
		case *tokenizationtypes.MsgDeleteCollection:
			_, err = msgServer.DeleteCollection(batchCtx, m)
			if err == nil {
				result = true
			}
		case *tokenizationtypes.MsgCreateAddressLists:
			_, err = msgServer.CreateAddressLists(batchCtx, m)
			if err == nil {
				result = true
			}
		case *tokenizationtypes.MsgUpdateUserApprovals:
			_, err = msgServer.UpdateUserApprovals(batchCtx, m)
			if err == nil {
				result = true
			}
		case *tokenizationtypes.MsgDeleteIncomingApproval:
			_, err = msgServer.DeleteIncomingApproval(batchCtx, m)
			if err == nil {
				result = true
			}
		case *tokenizationtypes.MsgDeleteOutgoingApproval:
			_, err = msgServer.DeleteOutgoingApproval(batchCtx, m)
			if err == nil {
				result = true
			}
		case *tokenizationtypes.MsgPurgeApprovals:
			resp, purgeErr := msgServer.PurgeApprovals(batchCtx, m)
			err = purgeErr
			if err == nil {
				if resp == nil {
					return nil, WrapErrorWithContext(
						fmt.Errorf("response is nil"),
						ErrorCodeInternalError,
						"PurgeApprovals returned nil response",
						fmt.Sprintf("message index %d", i),
					)
				}
				result = resp.NumPurged.BigInt()
			}
		case *tokenizationtypes.MsgCreateDynamicStore:
			resp, createErr := msgServer.CreateDynamicStore(batchCtx, m)
			err = createErr
			if err == nil {
				if resp == nil {
					return nil, WrapErrorWithContext(
						fmt.Errorf("response is nil"),
						ErrorCodeInternalError,
						"CreateDynamicStore returned nil response",
						fmt.Sprintf("message index %d", i),
					)
				}
				result = resp.StoreId.BigInt()
			}
		case *tokenizationtypes.MsgUpdateDynamicStore:
			_, err = msgServer.UpdateDynamicStore(batchCtx, m)
			if err == nil {
				result = true
			}
		case *tokenizationtypes.MsgDeleteDynamicStore:
			_, err = msgServer.DeleteDynamicStore(batchCtx, m)
			if err == nil {
				result = true
			}
		case *tokenizationtypes.MsgSetDynamicStoreValue:
			_, err = msgServer.SetDynamicStoreValue(batchCtx, m)
			if err == nil {
				result = true
			}
		case *tokenizationtypes.MsgSetValidTokenIds:
			resp, setErr := msgServer.SetValidTokenIds(batchCtx, m)
			err = setErr
			if err == nil {
				if resp == nil {
					return nil, WrapErrorWithContext(
						fmt.Errorf("response is nil"),
						ErrorCodeInternalError,
						"SetValidTokenIds returned nil response",
						fmt.Sprintf("message index %d", i),
					)
				}
				result = resp.CollectionId.BigInt()
			}
		case *tokenizationtypes.MsgSetManager:
			resp, setErr := msgServer.SetManager(batchCtx, m)
			err = setErr
			if err == nil {
				if resp == nil {
					return nil, WrapErrorWithContext(
						fmt.Errorf("response is nil"),
						ErrorCodeInternalError,
						"SetManager returned nil response",
						fmt.Sprintf("message index %d", i),
					)
				}
				result = resp.CollectionId.BigInt()
			}
		case *tokenizationtypes.MsgSetCollectionMetadata:
			resp, setErr := msgServer.SetCollectionMetadata(batchCtx, m)
			err = setErr
			if err == nil {
				if resp == nil {
					return nil, WrapErrorWithContext(
						fmt.Errorf("response is nil"),
						ErrorCodeInternalError,
						"SetCollectionMetadata returned nil response",
						fmt.Sprintf("message index %d", i),
					)
				}
				result = resp.CollectionId.BigInt()
			}
		case *tokenizationtypes.MsgSetTokenMetadata:
			resp, setErr := msgServer.SetTokenMetadata(batchCtx, m)
			err = setErr
			if err == nil {
				if resp == nil {
					return nil, WrapErrorWithContext(
						fmt.Errorf("response is nil"),
						ErrorCodeInternalError,
						"SetTokenMetadata returned nil response",
						fmt.Sprintf("message index %d", i),
					)
				}
				result = resp.CollectionId.BigInt()
			}
		case *tokenizationtypes.MsgSetCustomData:
			resp, setErr := msgServer.SetCustomData(batchCtx, m)
			err = setErr
			if err == nil {
				if resp == nil {
					return nil, WrapErrorWithContext(
						fmt.Errorf("response is nil"),
						ErrorCodeInternalError,
						"SetCustomData returned nil response",
						fmt.Sprintf("message index %d", i),
					)
				}
				result = resp.CollectionId.BigInt()
			}
		case *tokenizationtypes.MsgSetStandards:
			resp, setErr := msgServer.SetStandards(batchCtx, m)
			err = setErr
			if err == nil {
				if resp == nil {
					return nil, WrapErrorWithContext(
						fmt.Errorf("response is nil"),
						ErrorCodeInternalError,
						"SetStandards returned nil response",
						fmt.Sprintf("message index %d", i),
					)
				}
				result = resp.CollectionId.BigInt()
			}
		case *tokenizationtypes.MsgSetCollectionApprovals:
			resp, setErr := msgServer.SetCollectionApprovals(batchCtx, m)
			err = setErr
			if err == nil {
				if resp == nil {
					return nil, WrapErrorWithContext(
						fmt.Errorf("response is nil"),
						ErrorCodeInternalError,
						"SetCollectionApprovals returned nil response",
						fmt.Sprintf("message index %d", i),
					)
				}
				result = resp.CollectionId.BigInt()
			}
		case *tokenizationtypes.MsgSetIsArchived:
			resp, setErr := msgServer.SetIsArchived(batchCtx, m)
			err = setErr
			if err == nil {
				if resp == nil {
					return nil, WrapErrorWithContext(
						fmt.Errorf("response is nil"),
						ErrorCodeInternalError,
						"SetIsArchived returned nil response",
						fmt.Sprintf("message index %d", i),
					)
				}
				result = resp.CollectionId.BigInt()
			}
		case *tokenizationtypes.MsgCastVote:
			_, err = msgServer.CastVote(batchCtx, m)
			if err == nil {
				result = true
			}
		case *tokenizationtypes.MsgUniversalUpdateCollection:
			resp, updateErr := msgServer.UniversalUpdateCollection(batchCtx, m)
			err = updateErr
			if err == nil {
				if resp == nil {
					return nil, WrapErrorWithContext(
						fmt.Errorf("response is nil"),
						ErrorCodeInternalError,
						"UniversalUpdateCollection returned nil response",
						fmt.Sprintf("message index %d", i),
					)
				}
				result = resp.CollectionId.BigInt()
			}
		default:
			return nil, WrapErrorWithContext(
				fmt.Errorf("unsupported message type: %T", msg),
				ErrorCodeInvalidInput,
				"unsupported message type",
				fmt.Sprintf("message index %d, type: %s", i, messageType),
			)
		}

		// If execution failed, return error (atomic rollback handled by transaction context)
		if err != nil {
			return nil, WrapErrorWithContext(
				err,
				ErrorCodeTransferFailed,
				"message execution failed",
				fmt.Sprintf("message index %d, type: %s", i, messageType),
			)
		}

		// Pack result as bytes
		var resultBytes []byte
		if result != nil {
			// Determine result type and pack accordingly
			switch r := result.(type) {
			case bool:
				// Pack bool as ABI-encoded uint256 (32 bytes: 0x00...00 or 0x00...01)
				// ABI encoding requires booleans to be 32 bytes
				resultBytes = make([]byte, 32)
				if r {
					resultBytes[31] = 0x01
				}
				// else: all bytes remain 0x00
			case *big.Int:
				// Validate uint256 bounds before packing - never truncate silently
				if r.Cmp(MaxUint256) > 0 {
					return nil, WrapErrorWithContext(
						fmt.Errorf("value exceeds uint256 maximum (2^256-1)"),
						ErrorCodeInternalError,
						"result overflow: cannot pack value larger than uint256",
						fmt.Sprintf("message index %d", i),
					)
				}
				if r.Sign() < 0 {
					return nil, WrapErrorWithContext(
						fmt.Errorf("negative value cannot be packed as uint256"),
						ErrorCodeInternalError,
						"result underflow: negative values not allowed",
						fmt.Sprintf("message index %d", i),
					)
				}
				// Pack uint256 as bytes (32 bytes)
				resultBytes = r.Bytes()
				// Pad to 32 bytes if needed
				if len(resultBytes) < 32 {
					padded := make([]byte, 32)
					copy(padded[32-len(resultBytes):], resultBytes)
					resultBytes = padded
				}
			default:
				// For other types, try to marshal as JSON then convert to bytes
				jsonBytes, jsonErr := json.Marshal(result)
				if jsonErr != nil {
					return nil, WrapErrorWithContext(
						jsonErr,
						ErrorCodeInternalError,
						"failed to marshal result",
						fmt.Sprintf("message index %d", i),
					)
				}
				resultBytes = jsonBytes
			}
		}

		results = append(results, resultBytes)
	}

	// Pack results: (bool success, bytes[] results)
	success := true
	packed, packErr := method.Outputs.Pack(success, results)
	if packErr != nil {
		return nil, WrapError(packErr, ErrorCodeInternalError, "failed to pack results")
	}

	atomic.Commit()
	return packed, nil
}

// HandleQuery handles a query by unmarshaling JSON and executing via keeper
func (p Precompile) HandleQuery(ctx sdk.Context, method *abi.Method, jsonStr string) ([]byte, error) {
	// Unmarshal JSON to QueryRequest
	queryReq, err := p.unmarshalQueryFromJSON(ctx, method.Name, jsonStr)
	if err != nil {
		return nil, err
	}

	// Validate query request before processing
	if err := p.validateQueryRequest(queryReq); err != nil {
		return nil, err
	}

	// Execute query via keeper
	var resp interface{}
	switch req := queryReq.(type) {
	case *tokenizationtypes.QueryGetCollectionRequest:
		resp, err = p.tokenizationKeeper.GetCollection(ctx, req)
	case *tokenizationtypes.QueryGetBalanceRequest:
		resp, err = p.tokenizationKeeper.GetBalance(ctx, req)
	case *tokenizationtypes.QueryGetAddressListRequest:
		resp, err = p.tokenizationKeeper.GetAddressList(ctx, req)
	case *tokenizationtypes.QueryGetApprovalTrackerRequest:
		resp, err = p.tokenizationKeeper.GetApprovalTracker(ctx, req)
	case *tokenizationtypes.QueryGetChallengeTrackerRequest:
		resp, err = p.tokenizationKeeper.GetChallengeTracker(ctx, req)
	case *tokenizationtypes.QueryGetETHSignatureTrackerRequest:
		resp, err = p.tokenizationKeeper.GetETHSignatureTracker(ctx, req)
	case *tokenizationtypes.QueryGetDynamicStoreRequest:
		resp, err = p.tokenizationKeeper.GetDynamicStore(ctx, req)
	case *tokenizationtypes.QueryGetDynamicStoreValueRequest:
		resp, err = p.tokenizationKeeper.GetDynamicStoreValue(ctx, req)
	case *tokenizationtypes.QueryGetWrappableBalancesRequest:
		resp, err = p.tokenizationKeeper.GetWrappableBalances(ctx, req)
	case *tokenizationtypes.QueryIsAddressReservedProtocolRequest:
		resp, err = p.tokenizationKeeper.IsAddressReservedProtocol(ctx, req)
	case *tokenizationtypes.QueryGetAllReservedProtocolAddressesRequest:
		resp, err = p.tokenizationKeeper.GetAllReservedProtocolAddresses(ctx, req)
	case *tokenizationtypes.QueryGetVoteRequest:
		resp, err = p.tokenizationKeeper.GetVote(ctx, req)
	case *tokenizationtypes.QueryGetVotesRequest:
		resp, err = p.tokenizationKeeper.GetVotes(ctx, req)
	case *tokenizationtypes.QueryGetCollectionStatsRequest:
		resp, err = p.tokenizationKeeper.GetCollectionStats(ctx, req)
	case *tokenizationtypes.QueryGetBalanceForTokenRequest:
		resp, err = p.tokenizationKeeper.GetBalanceForToken(ctx, req)
	case *tokenizationtypes.QueryResolveDenomRequest:
		resp, err = p.tokenizationKeeper.ResolveDenom(ctx, req)
	case *tokenizationtypes.QueryParamsRequest:
		resp, err = p.tokenizationKeeper.Params(ctx, req)
	default:
		return nil, ErrInvalidInput(fmt.Sprintf("unsupported query type for method: %s", method.Name))
	}

	if err != nil {
		return nil, WrapError(err, ErrorCodeQueryFailed, "query failed")
	}

	// A nil *QueryFooResponse assigned to `resp` (an interface{}) is not an
	// interface nil -- it is (type=*QueryFooResponse, value=nil). Every type
	// assertion below therefore succeeds on it, and the branches that read a
	// field off the concrete response then dereference the nil pointer and
	// panic the node.
	//
	// The trailing ModuleCdc.Marshal path happens to survive a typed nil
	// (codec.ProtoCodec returns empty bytes where gogoproto's proto.Marshal
	// panics), but it would return an empty success to the caller, which is
	// its own defect. Same guard covers both.
	//
	// No tokenization query handler returns (nil, nil) today; this guards the
	// next one that does. Same shape as the mainnet panic fixed in PR #112.
	if isTypedNil(resp) {
		return nil, WrapError(fmt.Errorf("querier returned a nil %T with no error", resp),
			ErrorCodeInternalError, "invalid response type")
	}

	// Handle special query methods that return uint256 instead of bytes
	switch method.Name {
	case GetChallengeTrackerMethod:
		if challengeResp, ok := resp.(*tokenizationtypes.QueryGetChallengeTrackerResponse); ok {
			// Parse numUsed string to uint256
			numUsed, err := sdkmath.ParseUint(challengeResp.NumUsed)
			if err != nil {
				return nil, WrapError(err, ErrorCodeInternalError, "failed to parse numUsed")
			}
			return method.Outputs.Pack(numUsed.BigInt())
		}
		return nil, WrapError(fmt.Errorf("invalid response type for getChallengeTracker"), ErrorCodeInternalError, "expected QueryGetChallengeTrackerResponse")
	case GetETHSignatureTrackerMethod:
		if ethResp, ok := resp.(*tokenizationtypes.QueryGetETHSignatureTrackerResponse); ok {
			// Parse numUsed string to uint256
			numUsed, err := sdkmath.ParseUint(ethResp.NumUsed)
			if err != nil {
				return nil, WrapError(err, ErrorCodeInternalError, "failed to parse numUsed")
			}
			return method.Outputs.Pack(numUsed.BigInt())
		}
		return nil, WrapError(fmt.Errorf("invalid response type for getETHSignatureTracker"), ErrorCodeInternalError, "expected QueryGetETHSignatureTrackerResponse")
	case GetWrappableBalancesMethod:
		if wrappableResp, ok := resp.(*tokenizationtypes.QueryGetWrappableBalancesResponse); ok {
			if wrappableResp.Amount.IsNil() {
				return method.Outputs.Pack(big.NewInt(0))
			}
			amtBig := wrappableResp.Amount.BigInt()
			if err := CheckOverflow(amtBig, "amount"); err != nil {
				return nil, WrapError(err, ErrorCodeInternalError, "wrappable balance exceeds uint256 maximum")
			}
			return method.Outputs.Pack(amtBig)
		}
		return nil, WrapError(fmt.Errorf("invalid response type for getWrappableBalances"), ErrorCodeInternalError, "expected QueryGetWrappableBalancesResponse")
	case GetBalanceForTokenMethod:
		if balResp, ok := resp.(*tokenizationtypes.QueryGetBalanceForTokenResponse); ok {
			balUint, err := sdkmath.ParseUint(balResp.Balance)
			if err != nil {
				return nil, WrapError(err, ErrorCodeInternalError, "failed to parse balance")
			}
			balBig := balUint.BigInt()
			if err := CheckOverflow(balBig, "balance"); err != nil {
				return nil, WrapError(err, ErrorCodeInternalError, "balance exceeds uint256 maximum")
			}
			return method.Outputs.Pack(balBig)
		}
		return nil, WrapError(fmt.Errorf("invalid response type for getBalanceForToken"), ErrorCodeInternalError, "expected QueryGetBalanceForTokenResponse")
	}

	// Marshal response to bytes (protobuf) for all other queries
	// Type assert to proto.Message
	if protoMsg, ok := resp.(proto.Message); ok {
		bz, err := tokenizationtypes.ModuleCdc.Marshal(protoMsg)
		if err != nil {
			return nil, WrapError(err, ErrorCodeInternalError, "failed to marshal query response")
		}
		return method.Outputs.Pack(bz)
	}

	return nil, WrapError(fmt.Errorf("response is not a proto.Message"), ErrorCodeInternalError, "invalid response type")
}

// isTypedNil reports whether v holds a nil pointer inside a non-nil interface.
// `v == nil` is false for those, which is exactly what makes them dangerous.
func isTypedNil(v interface{}) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Ptr, reflect.Map, reflect.Slice, reflect.Interface, reflect.Func, reflect.Chan:
		return rv.IsNil()
	default:
		return false
	}
}

// validateQueryRequest validates query request inputs
func (p Precompile) validateQueryRequest(queryReq interface{}) error {
	switch req := queryReq.(type) {
	case *tokenizationtypes.QueryGetCollectionRequest:
		// Validate collection ID
		if req.CollectionId == "" {
			return ErrInvalidInput("collection ID cannot be empty")
		}
		collectionId, err := sdkmath.ParseUint(req.CollectionId)
		if err != nil {
			return ErrInvalidInput(fmt.Sprintf("invalid collection ID: %s", err))
		}
		if collectionId.IsZero() {
			return ErrInvalidInput("collection ID cannot be zero")
		}
	case *tokenizationtypes.QueryGetBalanceRequest:
		// Validate collection ID
		if req.CollectionId == "" {
			return ErrInvalidInput("collection ID cannot be empty")
		}
		collectionId, err := sdkmath.ParseUint(req.CollectionId)
		if err != nil {
			return ErrInvalidInput(fmt.Sprintf("invalid collection ID: %s", err))
		}
		if collectionId.IsZero() {
			return ErrInvalidInput("collection ID cannot be zero")
		}
		// Validate address
		if req.Address == "" {
			return ErrInvalidInput("address cannot be empty")
		}
		// Check if address is zero (all zeros)
		accAddr, err := sdk.AccAddressFromBech32(req.Address)
		if err == nil {
			// Check if it's a zero address (all bytes are zero)
			if accAddr.Empty() {
				return ErrInvalidInput("address cannot be zero address")
			}
			// Check if all bytes are zero
			allZero := true
			for _, b := range accAddr {
				if b != 0 {
					allZero = false
					break
				}
			}
			if allZero {
				return ErrInvalidInput("address cannot be zero address")
			}
		}
		// Also check if it's a hex zero address
		if req.Address == "0x0000000000000000000000000000000000000000" || req.Address == "0000000000000000000000000000000000000000" {
			return ErrInvalidInput("address cannot be zero address")
		}
	case *tokenizationtypes.QueryGetDynamicStoreRequest:
		// Validate store ID
		if req.StoreId == "" {
			return ErrInvalidInput("store ID cannot be empty")
		}
		storeId, err := sdkmath.ParseUint(req.StoreId)
		if err != nil {
			return ErrInvalidInput(fmt.Sprintf("invalid store ID: %s", err))
		}
		if storeId.IsZero() {
			return ErrInvalidInput("store ID cannot be zero")
		}
	case *tokenizationtypes.QueryGetDynamicStoreValueRequest:
		// Validate store ID
		if req.StoreId == "" {
			return ErrInvalidInput("store ID cannot be empty")
		}
		storeId, err := sdkmath.ParseUint(req.StoreId)
		if err != nil {
			return ErrInvalidInput(fmt.Sprintf("invalid store ID: %s", err))
		}
		if storeId.IsZero() {
			return ErrInvalidInput("store ID cannot be zero")
		}
		// Validate address
		if req.Address == "" {
			return ErrInvalidInput("address cannot be empty")
		}
		// Check if address is zero
		accAddr, err := sdk.AccAddressFromBech32(req.Address)
		if err == nil {
			if accAddr.Empty() {
				return ErrInvalidInput("address cannot be zero address")
			}
			// Check if all bytes are zero
			allZero := true
			for _, b := range accAddr {
				if b != 0 {
					allZero = false
					break
				}
			}
			if allZero {
				return ErrInvalidInput("address cannot be zero address")
			}
		}
		if req.Address == "0x0000000000000000000000000000000000000000" || req.Address == "0000000000000000000000000000000000000000" {
			return ErrInvalidInput("address cannot be zero address")
		}
	case *tokenizationtypes.QueryGetApprovalTrackerRequest:
		// Validate collection ID
		if req.CollectionId == "" {
			return ErrInvalidInput("collection ID cannot be empty")
		}
		collectionId, err := sdkmath.ParseUint(req.CollectionId)
		if err != nil {
			return ErrInvalidInput(fmt.Sprintf("invalid collection ID: %s", err))
		}
		if collectionId.IsZero() {
			return ErrInvalidInput("collection ID cannot be zero")
		}
		// Validate addresses - empty string means zero address, which is invalid
		if req.ApproverAddress == "" {
			return ErrInvalidInput("approver address cannot be empty or zero address")
		}
		accAddr, err := sdk.AccAddressFromBech32(req.ApproverAddress)
		if err == nil {
			if accAddr.Empty() {
				return ErrInvalidInput("approver address cannot be zero address")
			}
			// Check if all bytes are zero
			allZero := true
			for _, b := range accAddr {
				if b != 0 {
					allZero = false
					break
				}
			}
			if allZero {
				return ErrInvalidInput("approver address cannot be zero address")
			}
		}
		if req.ApproverAddress == "0x0000000000000000000000000000000000000000" || req.ApproverAddress == "0000000000000000000000000000000000000000" {
			return ErrInvalidInput("approver address cannot be zero address")
		}
		if req.ApprovedAddress == "" {
			return ErrInvalidInput("approved address cannot be empty or zero address")
		}
		accAddr2, err := sdk.AccAddressFromBech32(req.ApprovedAddress)
		if err == nil {
			if accAddr2.Empty() {
				return ErrInvalidInput("approved address cannot be zero address")
			}
			// Check if all bytes are zero
			allZero := true
			for _, b := range accAddr2 {
				if b != 0 {
					allZero = false
					break
				}
			}
			if allZero {
				return ErrInvalidInput("approved address cannot be zero address")
			}
		}
		if req.ApprovedAddress == "0x0000000000000000000000000000000000000000" || req.ApprovedAddress == "0000000000000000000000000000000000000000" {
			return ErrInvalidInput("approved address cannot be zero address")
		}
	case *tokenizationtypes.QueryGetVoteRequest:
		// Validate addresses - both are required and cannot be zero
		if req.VoterAddress == "" {
			return ErrInvalidInput("voter address cannot be empty or zero address")
		}
		accAddr, err := sdk.AccAddressFromBech32(req.VoterAddress)
		if err == nil {
			if accAddr.Empty() {
				return ErrInvalidInput("voter address cannot be zero address")
			}
			// Check if all bytes are zero
			allZero := true
			for _, b := range accAddr {
				if b != 0 {
					allZero = false
					break
				}
			}
			if allZero {
				return ErrInvalidInput("voter address cannot be zero address")
			}
		}
		if req.VoterAddress == "0x0000000000000000000000000000000000000000" || req.VoterAddress == "0000000000000000000000000000000000000000" {
			return ErrInvalidInput("voter address cannot be zero address")
		}
		if req.ApproverAddress == "" {
			return ErrInvalidInput("approver address cannot be empty or zero address")
		}
		accAddr2, err := sdk.AccAddressFromBech32(req.ApproverAddress)
		if err == nil {
			if accAddr2.Empty() {
				return ErrInvalidInput("approver address cannot be zero address")
			}
			// Check if all bytes are zero
			allZero := true
			for _, b := range accAddr2 {
				if b != 0 {
					allZero = false
					break
				}
			}
			if allZero {
				return ErrInvalidInput("approver address cannot be zero address")
			}
		}
		if req.ApproverAddress == "0x0000000000000000000000000000000000000000" || req.ApproverAddress == "0000000000000000000000000000000000000000" {
			return ErrInvalidInput("approver address cannot be zero address")
		}
	case *tokenizationtypes.QueryGetVotesRequest:
		// Validate approver address - required, cannot be empty or zero
		if req.ApproverAddress == "" {
			return ErrInvalidInput("approver address cannot be empty or zero address")
		}
		accAddr, err := sdk.AccAddressFromBech32(req.ApproverAddress)
		if err == nil {
			if accAddr.Empty() {
				return ErrInvalidInput("approver address cannot be zero address")
			}
			// Check if all bytes are zero
			allZero := true
			for _, b := range accAddr {
				if b != 0 {
					allZero = false
					break
				}
			}
			if allZero {
				return ErrInvalidInput("approver address cannot be zero address")
			}
		}
		if req.ApproverAddress == "0x0000000000000000000000000000000000000000" || req.ApproverAddress == "0000000000000000000000000000000000000000" {
			return ErrInvalidInput("approver address cannot be zero address")
		}
	case *tokenizationtypes.QueryGetChallengeTrackerRequest:
		// Validate leaf index (should be non-negative if provided)
		if req.LeafIndex != "" {
			leafIndex, err := sdkmath.ParseUint(req.LeafIndex)
			if err != nil {
				return ErrInvalidInput(fmt.Sprintf("invalid leaf index: %s", err))
			}
			// Leaf index can be 0, so we just validate it's a valid uint
			_ = leafIndex
		}
	case *tokenizationtypes.QueryGetAddressListRequest:
		// Validate list ID
		if req.ListId == "" {
			return ErrInvalidInput("list ID cannot be empty")
		}
	case *tokenizationtypes.QueryGetCollectionStatsRequest:
		if req.CollectionId == "" {
			return ErrInvalidInput("collection ID cannot be empty")
		}
		collectionId, err := sdkmath.ParseUint(req.CollectionId)
		if err != nil {
			return ErrInvalidInput(fmt.Sprintf("invalid collection ID: %s", err))
		}
		if collectionId.IsZero() {
			return ErrInvalidInput("collection ID cannot be zero")
		}
	}
	return nil
}

// HandleGetBalanceAmount handles getBalanceAmount query with custom logic
// This returns the exact balance amount for a single (tokenId, ownershipTime) combination.
// Uses the same logic as the SDK's getBalanceForIdAndTime function.
func (p Precompile) HandleGetBalanceAmount(ctx sdk.Context, method *abi.Method, jsonStr string) ([]byte, error) {
	if err := meterJSONInput(ctx, jsonStr); err != nil {
		return nil, ErrInvalidInput(fmt.Sprintf("invalid query JSON input: %s", err))
	}

	// Parse JSON request - single token ID and ownership time
	var req struct {
		CollectionId  string `json:"collectionId"`
		Address       string `json:"address"`
		UserAddress   string `json:"userAddress"`
		TokenId       string `json:"tokenId"`
		OwnershipTime string `json:"ownershipTime"`
	}
	if err := json.Unmarshal([]byte(jsonStr), &req); err != nil {
		return nil, ErrInvalidInput(fmt.Sprintf("failed to unmarshal JSON: %s", err))
	}
	if req.Address == "" && req.UserAddress != "" {
		req.Address = req.UserAddress
	}

	// Convert collectionId
	collectionId, err := sdkmath.ParseUint(req.CollectionId)
	if err != nil {
		return nil, ErrInvalidInput(fmt.Sprintf("invalid collectionId: %s", err))
	}
	if collectionId.IsZero() {
		return nil, ErrInvalidInput("collection ID cannot be zero")
	}

	// Parse tokenId
	tokenId, err := sdkmath.ParseUint(req.TokenId)
	if err != nil {
		return nil, ErrInvalidInput(fmt.Sprintf("invalid tokenId: %s", err))
	}

	// Parse ownershipTime
	ownershipTime, err := sdkmath.ParseUint(req.OwnershipTime)
	if err != nil {
		return nil, ErrInvalidInput(fmt.Sprintf("invalid ownershipTime: %s", err))
	}

	// Validate and normalize address so empty and malformed strings are rejected
	// instead of silently resolving to collection DefaultBalances, while canonical
	// zero addresses return 0 directly for EIP-20/ERC-3643 balanceOf(address(0))
	// compatibility without leaking DefaultBalances.
	normalizedAddr, isZeroAddr, err := normalizeBalanceQueryAddress(req.Address)
	if err != nil {
		return nil, err
	}

	// Get collection
	collection, found := p.tokenizationKeeper.GetCollectionFromStore(ctx, collectionId)
	if !found {
		return nil, ErrCollectionNotFound(req.CollectionId)
	}

	if isZeroAddr {
		return method.Outputs.Pack(big.NewInt(0))
	}

	// Get user balance store (read-only so no store writes or write gas are incurred)
	userBalanceStore, _, err := p.tokenizationKeeper.GetBalanceOrApplyDefaultReadOnly(ctx, collection, normalizedAddr)
	if err != nil {
		return nil, WrapError(err, ErrorCodeQueryFailed, "failed to get balance")
	}

	// Get the balance amount for this specific token ID and ownership time
	// This mirrors the SDK's getBalanceForIdAndTime function
	totalAmount := getBalanceForIdAndTime(userBalanceStore.Balances, tokenId, ownershipTime)

	// Validate uint256 bounds before returning to EVM
	bigIntResult := totalAmount.BigInt()
	if err := CheckOverflow(bigIntResult, "balanceAmount"); err != nil {
		return nil, WrapError(err, ErrorCodeInternalError, "balance exceeds uint256 maximum")
	}

	// Return uint256
	return method.Outputs.Pack(bigIntResult)
}

// normalizeBalanceQueryAddress validates and normalizes an address for balance
// queries. "Mint" and "Total" pass through unchanged, canonical zero addresses
// (0x000...000 or all-zero bech32) are flagged via isZero=true so callers can
// return 0 without consulting DefaultBalances, non-zero 20-byte 0x hex addresses
// are converted to bech32, and valid non-zero bech32 addresses are accepted.
// Empty and malformed addresses are rejected.
func normalizeBalanceQueryAddress(addr string) (normalized string, isZero bool, err error) {
	if addr == "" {
		return "", false, ErrInvalidInput("address cannot be empty")
	}
	if tokenizationtypes.IsMintOrTotalAddress(addr) {
		return addr, false, nil
	}
	if addr == "0x0000000000000000000000000000000000000000" ||
		addr == "0X0000000000000000000000000000000000000000" ||
		addr == "0000000000000000000000000000000000000000" {
		return "", true, nil
	}
	if strings.HasPrefix(addr, "0x") || strings.HasPrefix(addr, "0X") {
		if !common.IsHexAddress(addr) {
			return "", false, ErrInvalidInput("invalid address: expected a 20-byte 0x address")
		}
		evmAddr := common.HexToAddress(addr)
		if evmAddr == (common.Address{}) {
			return "", true, nil
		}
		return sdk.AccAddress(evmAddr.Bytes()).String(), false, nil
	}
	accAddr, parseErr := sdk.AccAddressFromBech32(addr)
	if parseErr != nil {
		return "", false, ErrInvalidInput("invalid address: expected a valid bech32 address, a 0x address, Mint or Total")
	}
	if accAddr.Empty() {
		return "", true, nil
	}
	allZero := true
	for _, b := range accAddr {
		if b != 0 {
			allZero = false
			break
		}
	}
	if allZero {
		return "", true, nil
	}
	return addr, false, nil
}

// getBalanceForIdAndTime returns the balance amount for a specific token ID and ownership time.
// This mirrors the SDK's getBalanceForIdAndTime function - it sums all matching balance amounts
// since the same (id, time) could appear in multiple overlapping Balance objects.
func getBalanceForIdAndTime(balances []*tokenizationtypes.Balance, tokenId sdkmath.Uint, ownershipTime sdkmath.Uint) sdkmath.Uint {
	amount := sdkmath.ZeroUint()

	for _, balance := range balances {
		if balance == nil {
			continue
		}

		// Check if tokenId is in this balance's token ID ranges
		foundTokenId := false
		for _, tokenRange := range balance.TokenIds {
			if tokenRange != nil && tokenId.GTE(tokenRange.Start) && tokenId.LTE(tokenRange.End) {
				foundTokenId = true
				break
			}
		}

		if !foundTokenId {
			continue
		}

		// Check if ownershipTime is in this balance's ownership time ranges
		foundTime := false
		for _, timeRange := range balance.OwnershipTimes {
			if timeRange != nil && ownershipTime.GTE(timeRange.Start) && ownershipTime.LTE(timeRange.End) {
				foundTime = true
				break
			}
		}

		if foundTime {
			amount = amount.Add(balance.Amount)
		}
	}

	return amount
}

// HandleGetTotalSupply handles getTotalSupply query with custom logic
// This returns the exact total supply for a single (tokenId, ownershipTime) combination.
func (p Precompile) HandleGetTotalSupply(ctx sdk.Context, method *abi.Method, jsonStr string) ([]byte, error) {
	if err := meterJSONInput(ctx, jsonStr); err != nil {
		return nil, ErrInvalidInput(fmt.Sprintf("invalid query JSON input: %s", err))
	}

	// Parse JSON request - single token ID and ownership time
	var req struct {
		CollectionId  string `json:"collectionId"`
		TokenId       string `json:"tokenId"`
		OwnershipTime string `json:"ownershipTime"`
	}
	if err := json.Unmarshal([]byte(jsonStr), &req); err != nil {
		return nil, ErrInvalidInput(fmt.Sprintf("failed to unmarshal JSON: %s", err))
	}

	// Convert collectionId
	collectionId, err := sdkmath.ParseUint(req.CollectionId)
	if err != nil {
		return nil, ErrInvalidInput(fmt.Sprintf("invalid collectionId: %s", err))
	}
	if collectionId.IsZero() {
		return nil, ErrInvalidInput("collection ID cannot be zero")
	}

	// Parse tokenId
	tokenId, err := sdkmath.ParseUint(req.TokenId)
	if err != nil {
		return nil, ErrInvalidInput(fmt.Sprintf("invalid tokenId: %s", err))
	}

	// Parse ownershipTime
	ownershipTime, err := sdkmath.ParseUint(req.OwnershipTime)
	if err != nil {
		return nil, ErrInvalidInput(fmt.Sprintf("invalid ownershipTime: %s", err))
	}

	// Get collection (validate it exists)
	_, found := p.tokenizationKeeper.GetCollectionFromStore(ctx, collectionId)
	if !found {
		return nil, ErrCollectionNotFound(req.CollectionId)
	}

	// Get all balances for the collection (from Total address)
	// Note: We need to get the Total address balance directly from the store,
	// as GetBalanceOrApplyDefault returns an empty store for Total address
	totalAddress := tokenizationtypes.TotalAddress
	balanceKey := tokenizationkeeper.ConstructBalanceKey(totalAddress, collectionId)
	userBalanceStore, found := p.tokenizationKeeper.GetUserBalanceFromStore(ctx, balanceKey)
	if !found {
		// If Total address balance doesn't exist, return 0
		userBalanceStore = &tokenizationtypes.UserBalanceStore{Balances: []*tokenizationtypes.Balance{}}
	}

	// Get the total supply for this specific token ID and ownership time
	totalAmount := getBalanceForIdAndTime(userBalanceStore.Balances, tokenId, ownershipTime)

	// Validate uint256 bounds before returning to EVM
	bigIntResult := totalAmount.BigInt()
	if err := CheckOverflow(bigIntResult, "totalSupply"); err != nil {
		return nil, WrapError(err, ErrorCodeInternalError, "total supply exceeds uint256 maximum")
	}

	// Return uint256
	return method.Outputs.Pack(bigIntResult)
}

// HandleGetAllReservedProtocolAddresses handles getAllReservedProtocolAddresses query with custom logic
func (p Precompile) HandleGetAllReservedProtocolAddresses(ctx sdk.Context, method *abi.Method, jsonStr string) ([]byte, error) {
	// Parse JSON request (empty request is fine)
	var req struct{}
	if jsonStr != "" && jsonStr != "{}" {
		if err := meterJSONInput(ctx, jsonStr); err != nil {
			return nil, ErrInvalidInput(fmt.Sprintf("invalid query JSON input: %s", err))
		}
		if err := json.Unmarshal([]byte(jsonStr), &req); err != nil {
			return nil, ErrInvalidInput(fmt.Sprintf("failed to unmarshal JSON: %s", err))
		}
	}

	// Call keeper query
	queryReq := &tokenizationtypes.QueryGetAllReservedProtocolAddressesRequest{}
	resp, err := p.tokenizationKeeper.GetAllReservedProtocolAddresses(ctx, queryReq)
	if err != nil {
		return nil, WrapError(err, ErrorCodeQueryFailed, "query failed")
	}

	// Convert 20-byte EVM-representable Cosmos addresses to EVM addresses.
	// Skip non-20-byte addresses (such as 32-byte module addresses) to avoid lossy truncation.
	evmAddresses := make([]common.Address, 0, len(resp.Addresses))
	for _, cosmosAddr := range resp.Addresses {
		accAddr, parseErr := sdk.AccAddressFromBech32(cosmosAddr)
		if parseErr != nil {
			if common.IsHexAddress(cosmosAddr) {
				evmAddresses = append(evmAddresses, common.HexToAddress(cosmosAddr))
			}
			continue
		}
		if len(accAddr) != common.AddressLength {
			continue
		}
		evmAddresses = append(evmAddresses, common.BytesToAddress(accAddr.Bytes()))
	}

	// Pack as address[] according to ABI
	return method.Outputs.Pack(evmAddresses)
}

// HandleIsAddressReservedProtocol handles isAddressReservedProtocol query with custom logic
func (p Precompile) HandleIsAddressReservedProtocol(ctx sdk.Context, method *abi.Method, jsonStr string) ([]byte, error) {
	if err := meterJSONInput(ctx, jsonStr); err != nil {
		return nil, ErrInvalidInput(fmt.Sprintf("invalid query JSON input: %s", err))
	}

	// Parse JSON request
	var req tokenizationtypes.QueryIsAddressReservedProtocolRequest
	if err := json.Unmarshal([]byte(jsonStr), &req); err != nil {
		return nil, ErrInvalidInput(fmt.Sprintf("failed to unmarshal JSON: %s", err))
	}

	// Validate address - cannot be empty or zero
	if req.Address == "" {
		return nil, ErrInvalidInput("address cannot be empty or zero address")
	}
	if req.Address == "0x0000000000000000000000000000000000000000" || req.Address == "0000000000000000000000000000000000000000" {
		return nil, ErrInvalidInput("address cannot be zero address")
	}

	// Normalize 0x EVM hex addresses to bech32 before lookup.
	req.Address = convertEVMAddressToBech32(req.Address)

	accAddr, err := sdk.AccAddressFromBech32(req.Address)
	if err == nil {
		if accAddr.Empty() {
			return nil, ErrInvalidInput("address cannot be zero address")
		}
		// Check if all bytes are zero
		allZero := true
		for _, b := range accAddr {
			if b != 0 {
				allZero = false
				break
			}
		}
		if allZero {
			return nil, ErrInvalidInput("address cannot be zero address")
		}
	}

	// Call keeper query
	resp, err := p.tokenizationKeeper.IsAddressReservedProtocol(ctx, &req)
	if err != nil {
		return nil, WrapError(err, ErrorCodeQueryFailed, "query failed")
	}

	// Return bool according to ABI
	return method.Outputs.Pack(resp.IsReservedProtocol)
}

// HandleConvertEvmAddressToBech32 converts an EVM address (0x) to BitBadges bech32 (bb1)
// This is a pure function - no state access required
func (p Precompile) HandleConvertEvmAddressToBech32(method *abi.Method, args []interface{}) ([]byte, error) {
	if len(args) != 1 {
		return nil, ErrInvalidInput("expected 1 argument (address)")
	}

	evmAddr, ok := args[0].(common.Address)
	if !ok {
		return nil, ErrInvalidInput("expected address type for first argument")
	}

	// Zero address (0x0000...0000) converts to valid bb1 address (bb1qqqqq...)
	// This allows consistent round-trip conversion
	bech32Addr := sdk.AccAddress(evmAddr.Bytes()).String()

	return method.Outputs.Pack(bech32Addr)
}

// HandleConvertBech32ToEvmAddress converts a bech32 address (bb1) to EVM address (0x)
// This is a pure function - no state access required
func (p Precompile) HandleConvertBech32ToEvmAddress(method *abi.Method, args []interface{}) ([]byte, error) {
	if len(args) != 1 {
		return nil, ErrInvalidInput("expected 1 argument (string)")
	}

	bech32Str, ok := args[0].(string)
	if !ok {
		return nil, ErrInvalidInput("expected string type for first argument")
	}

	accAddr, err := sdk.AccAddressFromBech32(bech32Str)
	if err != nil {
		return nil, ErrInvalidInput(fmt.Sprintf("invalid bech32 address: %s", err))
	}
	if len(accAddr) != common.AddressLength {
		return nil, ErrInvalidInput(fmt.Sprintf("bech32 address length (%d bytes) is not a 20-byte EVM address", len(accAddr)))
	}

	evmAddr := common.BytesToAddress(accAddr.Bytes())

	return method.Outputs.Pack(evmAddr)
}

// HandleRangeContains checks if a value is within a range (inclusive)
// This is a pure function - no state access required
func (p Precompile) HandleRangeContains(method *abi.Method, args []interface{}) ([]byte, error) {
	if len(args) != 3 {
		return nil, ErrInvalidInput("expected 3 arguments (start, end, value)")
	}

	start, ok := args[0].(*big.Int)
	if !ok || start == nil {
		return nil, ErrInvalidInput("expected uint256 for start")
	}
	end, ok := args[1].(*big.Int)
	if !ok || end == nil {
		return nil, ErrInvalidInput("expected uint256 for end")
	}
	value, ok := args[2].(*big.Int)
	if !ok || value == nil {
		return nil, ErrInvalidInput("expected uint256 for value")
	}

	// Check if value >= start && value <= end
	result := value.Cmp(start) >= 0 && value.Cmp(end) <= 0

	return method.Outputs.Pack(result)
}

// HandleRangesOverlap checks if two ranges overlap
// This is a pure function - no state access required
func (p Precompile) HandleRangesOverlap(method *abi.Method, args []interface{}) ([]byte, error) {
	if len(args) != 4 {
		return nil, ErrInvalidInput("expected 4 arguments (start1, end1, start2, end2)")
	}

	start1, ok := args[0].(*big.Int)
	if !ok || start1 == nil {
		return nil, ErrInvalidInput("expected uint256 for start1")
	}
	end1, ok := args[1].(*big.Int)
	if !ok || end1 == nil {
		return nil, ErrInvalidInput("expected uint256 for end1")
	}
	start2, ok := args[2].(*big.Int)
	if !ok || start2 == nil {
		return nil, ErrInvalidInput("expected uint256 for start2")
	}
	end2, ok := args[3].(*big.Int)
	if !ok || end2 == nil {
		return nil, ErrInvalidInput("expected uint256 for end2")
	}

	// Ranges overlap if: start1 <= end2 && start2 <= end1
	result := start1.Cmp(end2) <= 0 && start2.Cmp(end1) <= 0

	return method.Outputs.Pack(result)
}

// parseBoundedUint256String parses a decimal string within uint256 bounds and rejects overly long digit strings.
func parseBoundedUint256String(s string) (*big.Int, bool) {
	if len(s) == 0 || len(s) > 78 {
		return nil, false
	}
	n, ok := new(big.Int).SetString(s, 10)
	if !ok || n.Sign() < 0 || n.Cmp(MaxUint256) > 0 {
		return nil, false
	}
	return n, true
}

// HandleSearchInRanges searches if a value exists in any range in a JSON-encoded array
// This is a pure function - no state access required
func (p Precompile) HandleSearchInRanges(ctx sdk.Context, method *abi.Method, args []interface{}) ([]byte, error) {
	if len(args) != 2 {
		return nil, ErrInvalidInput("expected 2 arguments (rangesJson, value)")
	}

	rangesJson, ok := args[0].(string)
	if !ok {
		return nil, ErrInvalidInput("expected string for rangesJson")
	}
	value, ok := args[1].(*big.Int)
	if !ok || value == nil {
		return nil, ErrInvalidInput("expected uint256 for value")
	}

	if err := meterJSONInput(ctx, rangesJson); err != nil {
		return nil, ErrInvalidInput(fmt.Sprintf("invalid ranges JSON: %s", err))
	}

	// Parse JSON array of ranges
	var ranges []struct {
		Start string `json:"start"`
		End   string `json:"end"`
	}

	if err := json.Unmarshal([]byte(rangesJson), &ranges); err != nil {
		return nil, ErrInvalidInput(fmt.Sprintf("invalid ranges JSON: %s", err))
	}

	// Search through ranges
	for _, r := range ranges {
		start, startOk := parseBoundedUint256String(r.Start)
		end, endOk := parseBoundedUint256String(r.End)
		if !startOk || !endOk {
			continue // Skip invalid ranges
		}

		if value.Cmp(start) >= 0 && value.Cmp(end) <= 0 {
			return method.Outputs.Pack(true)
		}
	}

	return method.Outputs.Pack(false)
}

// HandleGetBalanceForIdAndTime gets the balance amount for a specific token ID and time from a JSON-encoded balances array
// This is a pure function - no state access required
func (p Precompile) HandleGetBalanceForIdAndTime(ctx sdk.Context, method *abi.Method, args []interface{}) ([]byte, error) {
	if len(args) != 3 {
		return nil, ErrInvalidInput("expected 3 arguments (balancesJson, tokenId, time)")
	}

	balancesJson, ok := args[0].(string)
	if !ok {
		return nil, ErrInvalidInput("expected string for balancesJson")
	}
	tokenId, ok := args[1].(*big.Int)
	if !ok || tokenId == nil {
		return nil, ErrInvalidInput("expected uint256 for tokenId")
	}
	time, ok := args[2].(*big.Int)
	if !ok || time == nil {
		return nil, ErrInvalidInput("expected uint256 for time")
	}

	if err := meterJSONInput(ctx, balancesJson); err != nil {
		return nil, ErrInvalidInput(fmt.Sprintf("invalid balances JSON: %s", err))
	}

	// Parse JSON array of balances
	var balances []struct {
		Amount   string `json:"amount"`
		BadgeIds []struct {
			Start string `json:"start"`
			End   string `json:"end"`
		} `json:"badgeIds"`
		OwnershipTimes []struct {
			Start string `json:"start"`
			End   string `json:"end"`
		} `json:"ownershipTimes"`
	}

	if err := json.Unmarshal([]byte(balancesJson), &balances); err != nil {
		return nil, ErrInvalidInput(fmt.Sprintf("invalid balances JSON: %s", err))
	}

	// Sum all matching balances with uint256 overflow protection
	total := big.NewInt(0)
	for _, b := range balances {
		// Check if tokenId is in badgeIds ranges
		tokenMatch := false
		for _, r := range b.BadgeIds {
			start, startOk := parseBoundedUint256String(r.Start)
			end, endOk := parseBoundedUint256String(r.End)
			if !startOk || !endOk {
				continue
			}
			if tokenId.Cmp(start) >= 0 && tokenId.Cmp(end) <= 0 {
				tokenMatch = true
				break
			}
		}
		if !tokenMatch {
			continue
		}

		// Check if time is in ownershipTimes ranges
		timeMatch := false
		for _, r := range b.OwnershipTimes {
			start, startOk := parseBoundedUint256String(r.Start)
			end, endOk := parseBoundedUint256String(r.End)
			if !startOk || !endOk {
				continue
			}
			if time.Cmp(start) >= 0 && time.Cmp(end) <= 0 {
				timeMatch = true
				break
			}
		}
		if !timeMatch {
			continue
		}

		// Accumulate matching balance amount
		amount, amountOk := parseBoundedUint256String(b.Amount)
		if !amountOk {
			continue
		}
		total.Add(total, amount)
		if total.Cmp(MaxUint256) > 0 {
			return nil, ErrInvalidInput("summed balance amount overflows uint256")
		}
	}

	return method.Outputs.Pack(total)
}

// HandleGetReservedListId returns the reserved list ID for a specific address
// This is a pure function - no state access required
func (p Precompile) HandleGetReservedListId(method *abi.Method, args []interface{}) ([]byte, error) {
	if len(args) != 1 {
		return nil, ErrInvalidInput("expected 1 argument (address)")
	}

	addr, ok := args[0].(common.Address)
	if !ok {
		return nil, ErrInvalidInput("expected address type")
	}

	// Convert to bech32 format
	bech32Addr := sdk.AccAddress(addr.Bytes()).String()

	// Reserved list ID format is the bech32 address itself
	listId := bech32Addr

	return method.Outputs.Pack(listId)
}

// transactionMethods is a map of method names that are transactions (state-changing).
// Using a map provides O(1) lookup instead of O(n) switch statement.
var transactionMethods = map[string]bool{
	TransferTokensMethod:            true,
	SetIncomingApprovalMethod:       true,
	SetOutgoingApprovalMethod:       true,
	CreateCollectionMethod:          true,
	UpdateCollectionMethod:          true,
	DeleteCollectionMethod:          true,
	CreateAddressListsMethod:        true,
	UpdateUserApprovalsMethod:       true,
	DeleteIncomingApprovalMethod:    true,
	DeleteOutgoingApprovalMethod:    true,
	PurgeApprovalsMethod:            true,
	CreateDynamicStoreMethod:        true,
	UpdateDynamicStoreMethod:        true,
	DeleteDynamicStoreMethod:        true,
	SetDynamicStoreValueMethod:      true,
	SetValidTokenIdsMethod:          true,
	SetManagerMethod:                true,
	SetCollectionMetadataMethod:     true,
	SetTokenMetadataMethod:          true,
	SetCustomDataMethod:             true,
	SetStandardsMethod:              true,
	SetCollectionApprovalsMethod:    true,
	SetIsArchivedMethod:             true,
	CastVoteMethod:                  true,
	UniversalUpdateCollectionMethod: true,
	ExecuteMultipleMethod:           true,
}

// IsTransaction checks if the given method name corresponds to a transaction or query.
// Uses O(1) map lookup for better performance.
func (Precompile) IsTransaction(method *abi.Method) bool {
	return transactionMethods[method.Name]
}

// Method name constants
const (
	// Transaction methods
	TransferTokensMethod            = "transferTokens"
	SetIncomingApprovalMethod       = "setIncomingApproval"
	SetOutgoingApprovalMethod       = "setOutgoingApproval"
	CreateCollectionMethod          = "createCollection"
	UpdateCollectionMethod          = "updateCollection"
	DeleteCollectionMethod          = "deleteCollection"
	CreateAddressListsMethod        = "createAddressLists"
	UpdateUserApprovalsMethod       = "updateUserApprovals"
	DeleteIncomingApprovalMethod    = "deleteIncomingApproval"
	DeleteOutgoingApprovalMethod    = "deleteOutgoingApproval"
	PurgeApprovalsMethod            = "purgeApprovals"
	CreateDynamicStoreMethod        = "createDynamicStore"
	UpdateDynamicStoreMethod        = "updateDynamicStore"
	DeleteDynamicStoreMethod        = "deleteDynamicStore"
	SetDynamicStoreValueMethod      = "setDynamicStoreValue"
	SetValidTokenIdsMethod          = "setValidTokenIds"
	SetManagerMethod                = "setManager"
	SetCollectionMetadataMethod     = "setCollectionMetadata"
	SetTokenMetadataMethod          = "setTokenMetadata"
	SetCustomDataMethod             = "setCustomData"
	SetStandardsMethod              = "setStandards"
	SetCollectionApprovalsMethod    = "setCollectionApprovals"
	SetIsArchivedMethod             = "setIsArchived"
	CastVoteMethod                  = "castVote"
	UniversalUpdateCollectionMethod = "universalUpdateCollection"
	ExecuteMultipleMethod           = "executeMultiple"

	// Query methods
	GetCollectionMethod                   = "getCollection"
	GetBalanceMethod                      = "getBalance"
	GetAddressListMethod                  = "getAddressList"
	GetApprovalTrackerMethod              = "getApprovalTracker"
	GetChallengeTrackerMethod             = "getChallengeTracker"
	GetETHSignatureTrackerMethod          = "getETHSignatureTracker"
	GetDynamicStoreMethod                 = "getDynamicStore"
	GetDynamicStoreValueMethod            = "getDynamicStoreValue"
	GetWrappableBalancesMethod            = "getWrappableBalances"
	IsAddressReservedProtocolMethod       = "isAddressReservedProtocol"
	GetAllReservedProtocolAddressesMethod = "getAllReservedProtocolAddresses"
	GetVoteMethod                         = "getVote"
	GetVotesMethod                        = "getVotes"
	GetCollectionStatsMethod              = "getCollectionStats"
	GetBalanceForTokenMethod              = "getBalanceForToken"
	ResolveDenomMethod                    = "resolveDenom"
	ParamsMethod                          = "params"
	GetBalanceAmountMethod                = "getBalanceAmount"
	GetTotalSupplyMethod                  = "getTotalSupply"

	// Address converter methods (pure, no state access)
	ConvertEvmAddressToBech32Method = "convertEvmAddressToBech32"
	ConvertBech32ToEvmAddressMethod = "convertBech32ToEvmAddress"

	// Utility helper methods (pure, no state access)
	RangeContainsMethod          = "rangeContains"
	RangesOverlapMethod          = "rangesOverlap"
	SearchInRangesMethod         = "searchInRanges"
	GetBalanceForIdAndTimeMethod = "getBalanceForIdAndTime"
	GetReservedListIdMethod      = "getReservedListId"
)
