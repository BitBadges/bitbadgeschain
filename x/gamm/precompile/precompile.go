// Package gamm implements a precompiled contract for the BitBadges gamm module.
// This precompile enables Solidity smart contracts to interact with liquidity pools
// through a standardized EVM interface.
//
// The precompile is available at address 0x0000000000000000000000000000000000001002 and provides
// both transaction methods (state-changing operations) and query methods (read-only operations).
//
// Transaction Methods:
//   - joinPool: Join a liquidity pool by providing tokens
//   - exitPool: Exit a liquidity pool by burning shares
//   - swapExactAmountIn: Swap tokens with exact input amount
//   - swapExactAmountInWithIBCTransfer: Swap tokens and transfer via IBC
//
// Query Methods:
//   - getPool: Query pool data by ID
//   - getPools: Query all pools with pagination
//   - calcJoinPoolNoSwapShares: Calculate shares for joining pool without swap
//   - calcExitPoolCoinsFromShares: Calculate tokens received for exiting pool
//   - And more query methods for pool information
//
// All methods use structured error handling with error codes for consistent error reporting.
// Input validation is performed on all parameters to ensure security and correctness.
package gamm

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"math/big"
	"reflect"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/vm"

	cmn "github.com/cosmos/evm/precompiles/common"

	"github.com/cosmos/gogoproto/proto"

	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/bitbadges/bitbadgeschain/pkg/evmcompat"
	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	gammkeeper "github.com/bitbadges/bitbadgeschain/x/gamm/keeper"
	"github.com/bitbadges/bitbadgeschain/x/gamm/poolmodels/balancer"
	gammtypes "github.com/bitbadges/bitbadgeschain/x/gamm/types"
	poolmanagertypes "github.com/bitbadges/bitbadgeschain/x/poolmanager/types"
)

// GetTakerFeesTrackerResponse holds cumulative taker fees tracked by x/poolmanager.
type GetTakerFeesTrackerResponse struct {
	TakerFeesToStakers         []sdk.Coin
	TakerFeesToCommunityPool   []sdk.Coin
	HeightAccountingStartsFrom int64
}

var _ vm.PrecompiledContract = &Precompile{}

// Name implements vm.PrecompiledContract (geth 1.17).
func (Precompile) Name() string {
	return "gamm"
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
		fmt.Printf("WARNING: Failed to load gamm precompile ABI: %v\n", abiLoadError)
	}
}

// GetABILoadError returns any error that occurred during ABI loading
// This can be checked by callers to verify the precompile is properly initialized
func GetABILoadError() error {
	return abiLoadError
}

// ValidatePrecompileEnabled validates that the precompile is properly configured and enabled.
// This checks:
//   - ABI loaded successfully
//   - Precompile address is valid
//   - Basic structure is correct
//
// Note: This cannot verify that the precompile is enabled in the EVM keeper without
// access to the keeper. For production, ensure the precompile address is in the
// genesis state's active_static_precompiles array.
func ValidatePrecompileEnabled() error {
	// Check ABI loading
	if abiLoadError != nil {
		return fmt.Errorf("gamm precompile ABI failed to load: %w", abiLoadError)
	}

	// Check ABI is valid
	if len(ABI.Methods) == 0 {
		return fmt.Errorf("gamm precompile ABI has no methods")
	}

	// Check precompile address is valid
	precompileAddr := common.HexToAddress(GammPrecompileAddress)
	if precompileAddr == (common.Address{}) {
		return fmt.Errorf("gamm precompile address is zero")
	}

	// Verify required methods exist
	requiredMethods := []string{
		JoinPoolMethod,
		ExitPoolMethod,
		SwapExactAmountInMethod,
		CreatePoolMethod,
		GetPoolMethod,
	}
	for _, methodName := range requiredMethods {
		if _, found := ABI.Methods[methodName]; !found {
			return fmt.Errorf("required method %s not found in ABI", methodName)
		}
	}

	return nil
}

// Precompile defines the gamm precompile
type Precompile struct {
	cmn.Precompile

	abi.ABI
	gammKeeper gammkeeper.Keeper
}

// NewPrecompile creates a new gamm Precompile instance implementing the
// PrecompiledContract interface.
//
// bankKeeper feeds the balance handler that replays the bank events emitted
// by the keeper (swap inputs and outputs, pool joins and exits) into the EVM
// StateDB, so that a balance the precompile moved is not overwritten by the
// StateDB at commit. It may be nil only for unit tests that never run inside
// the EVM.
func NewPrecompile(
	gammKeeper gammkeeper.Keeper,
	bankKeeper cmn.BankKeeper,
) *Precompile {
	p := &Precompile{
		Precompile: cmn.Precompile{
			KvGasConfig:          storetypes.KVGasConfig(),
			TransientKVGasConfig: storetypes.TransientGasConfig(),
			ContractAddress:      common.HexToAddress(GammPrecompileAddress),
		},
		ABI:        ABI,
		gammKeeper: gammKeeper,
	}
	if bankKeeper != nil {
		p.BalanceHandlerFactory = evmcompat.NewBalanceHandlerFactory(bankKeeper)
	}
	return p
}

// GammPrecompileAddress is the address of the gamm precompile
// Using standard precompile address range: 0x0000000000000000000000000000000000001002
const GammPrecompileAddress = "0x0000000000000000000000000000000000001002"

// GetCallerAddress gets the caller address and converts it to Cosmos format
// This should be used for ALL transaction methods to set the Sender field
// SECURITY: This ensures the sender is always the actual caller, preventing impersonation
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
// For methods that use JSON string arguments, we return a conservative estimate
// that accounts for typical Cosmos SDK operations (state reads/writes, bank transfers).
// This ensures estimateGas binary search converges on a reasonable value.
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

	// Return a conservative gas estimate that accounts for Cosmos SDK operations.
	// The base gas is a minimum, but transactions (especially swaps) typically need
	// much more gas due to state reads/writes, bank transfers, and pool calculations.
	// We add a buffer to help estimateGas converge on a working value.
	baseGas := p.getBaseGas(method.Name)

	// Every method is priced by input size: the JSON has to be parsed and
	// validated before the per-element charges in MeterMessage can apply.
	baseGas += uint64(len(input)/32) * GasPerInputChunk

	// For transaction methods, add a significant buffer for Cosmos SDK operations
	// Swaps typically use 150k-300k gas depending on pool complexity
	if p.IsTransaction(method) {
		return baseGas + 200_000 // Conservative estimate for state operations
	}

	// Queries need less gas but still need buffer for state reads
	return baseGas + 50_000
}

// getBaseGas returns the base gas cost for a method
func (p Precompile) getBaseGas(methodName string) uint64 {
	switch methodName {
	// Transaction methods
	case JoinPoolMethod:
		return GasJoinPoolBase
	case ExitPoolMethod:
		return GasExitPoolBase
	case SwapExactAmountInMethod:
		return GasSwapExactAmountInBase
	case SwapExactAmountInWithIBCTransferMethod:
		return GasSwapExactAmountInWithIBCTransferBase
	case CreatePoolMethod:
		return GasCreatePoolBase
	// Query methods
	case GetPoolMethod:
		return GasGetPoolBase
	case GetPoolsMethod:
		return GasGetPoolsBase
	case GetPoolTypeMethod:
		return GasGetPoolTypeBase
	case CalcJoinPoolNoSwapSharesMethod:
		return GasCalcJoinPoolNoSwapSharesBase
	case CalcExitPoolCoinsFromSharesMethod:
		return GasCalcExitPoolCoinsFromSharesBase
	case CalcJoinPoolSharesMethod:
		return GasCalcJoinPoolSharesBase
	case GetPoolParamsMethod:
		return GasGetPoolParamsBase
	case GetTotalSharesMethod:
		return GasGetTotalSharesBase
	case GetTotalLiquidityMethod:
		return GasGetTotalLiquidityBase
	case SpotPriceMethod:
		return GasSpotPriceBase
	case GetTotalVolumeForPoolMethod:
		return GasGetTotalVolumeForPoolBase
	case GetTakerFeesTrackerMethod:
		return GasGetTakerFeesTrackerBase
	case EstimateSwapExactAmountInMethod:
		return GasEstimateSwapExactAmountInBase
	case EstimateSwapExactAmountOutMethod:
		return GasEstimateSwapExactAmountOutBase
	case GetTotalPoolLiquidityMethod:
		return GasGetTotalPoolLiquidityBase
	case GetTradingPairTakerFeeMethod:
		return GasGetTradingPairTakerFeeBase
	case GetNumPoolsMethod:
		return GasGetNumPoolsBase
	}
	return 0
}

func (p Precompile) Run(evm *vm.EVM, contract *vm.Contract, readonly bool) ([]byte, error) {
	// Check if ABI loaded successfully during init
	if abiLoadError != nil {
		return nil, fmt.Errorf("gamm precompile unavailable: ABI failed to load: %w", abiLoadError)
	}

	// Reject any value transfer: gamm precompile is strictly non-payable
	if v := contract.Value(); v != nil && v.Sign() > 0 {
		return nil, fmt.Errorf("gamm precompile is non-payable: cannot accept msg.value %s", v.String())
	}

	return evmcompat.RunNativeAction(p.Precompile, evm, contract, func(ctx sdk.Context) ([]byte, error) {
		result, methodName, err := p.ExecuteWithMethodName(ctx, contract, readonly)

		// Gas is tracked by the EVM, we log the method for monitoring
		LogPrecompileUsage(ctx, methodName, err == nil, 0, err)

		return result, err
	})
}

// Execute executes the precompiled contract gamm methods defined in the ABI.
// Deprecated: Use ExecuteWithMethodName instead for better performance (avoids double method lookup).
func (p Precompile) Execute(ctx sdk.Context, contract *vm.Contract, readOnly bool) ([]byte, error) {
	bz, _, err := p.ExecuteWithMethodName(ctx, contract, readOnly)
	return bz, err
}

// ExecuteWithMethodName executes the precompiled contract and returns the method name for logging.
// This avoids the double MethodById() lookup that occurs when logging separately.
func (p Precompile) ExecuteWithMethodName(ctx sdk.Context, contract *vm.Contract, readOnly bool) ([]byte, string, error) {
	if contract != nil {
		if v := contract.Value(); v != nil && v.Sign() > 0 {
			return nil, "unknown", fmt.Errorf("gamm precompile is non-payable: cannot accept msg.value %s", v.String())
		}
	}

	method, args, err := cmn.SetupABI(p.ABI, contract, readOnly, p.IsTransaction)
	if err != nil {
		return nil, "unknown", err
	}

	if p.IsTransaction(method) && contract.Address() != p.Address() {
		return nil, method.Name, fmt.Errorf("gamm precompile state-changing method %s does not support delegated or callcode execution", method.Name)
	}

	// Extract JSON string from args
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
		bz, err = p.HandleQuery(ctx, method, jsonStr)
	}

	return bz, method.Name, err
}

// HandleTransaction handles a transaction by unmarshaling JSON and executing via keeper
func (p Precompile) HandleTransaction(ctx sdk.Context, method *abi.Method, jsonStr string, contract *vm.Contract) ([]byte, error) {
	// Unmarshal JSON to Msg
	msg, err := p.unmarshalMsgFromJSON(ctx, method.Name, jsonStr, contract)
	if err != nil {
		return nil, err
	}

	if err := MeterMessage(ctx, msg); err != nil {
		return nil, err
	}

	// Execute message via keeper
	msgServer := gammkeeper.NewMsgServerImpl(&p.gammKeeper)

	// Route to appropriate handler based on message type
	var resp interface{}
	switch m := msg.(type) {
	case *gammtypes.MsgJoinPool:
		resp, err = msgServer.JoinPool(ctx, m)
	case *gammtypes.MsgExitPool:
		resp, err = msgServer.ExitPool(ctx, m)
	case *gammtypes.MsgSwapExactAmountIn:
		resp, err = msgServer.SwapExactAmountIn(ctx, m)
	case *gammtypes.MsgSwapExactAmountInWithIBCTransfer:
		resp, err = msgServer.SwapExactAmountInWithIBCTransfer(ctx, m)
	case *balancer.MsgCreateBalancerPool:
		// Use balancer msg server for pool creation
		balancerMsgServer := gammkeeper.NewBalancerMsgServerImpl(&p.gammKeeper)
		resp, err = balancerMsgServer.CreateBalancerPool(ctx, m)
	default:
		return nil, ErrInvalidInput(fmt.Sprintf("unsupported message type for method: %s", method.Name))
	}

	if err != nil {
		// Use operation-specific error codes for better error handling
		var errorCode ErrorCode
		var errorMsg string
		switch msg.(type) {
		case *gammtypes.MsgJoinPool:
			errorCode = ErrorCodeJoinPoolFailed
			errorMsg = "join pool failed"
		case *gammtypes.MsgExitPool:
			errorCode = ErrorCodeExitPoolFailed
			errorMsg = "exit pool failed"
		case *gammtypes.MsgSwapExactAmountIn:
			errorCode = ErrorCodeSwapFailed
			errorMsg = "swap failed"
		case *gammtypes.MsgSwapExactAmountInWithIBCTransfer:
			errorCode = ErrorCodeSwapFailed
			errorMsg = "swap with IBC transfer failed"
		case *balancer.MsgCreateBalancerPool:
			errorCode = ErrorCodeInternalError
			errorMsg = "create pool failed"
		default:
			errorCode = ErrorCodeInternalError
			errorMsg = "transaction failed"
		}
		return nil, WrapError(err, errorCode, errorMsg)
	}

	// Pack response based on method output type
	// All BigInt values are checked for overflow before packing to prevent silent truncation
	switch method.Name {
	case JoinPoolMethod:
		if joinResp, ok := resp.(*gammtypes.MsgJoinPoolResponse); ok {
			shareOut := joinResp.ShareOutAmount.BigInt()
			if err := CheckUint256Overflow(shareOut, "shareOutAmount"); err != nil {
				return nil, WrapError(err, ErrorCodeInternalError, "share amount exceeds uint256 maximum")
			}
			tokensIn, err := ConvertCoinsToEVMSafe(joinResp.TokenIn, "tokenIn")
			if err != nil {
				return nil, WrapError(err, ErrorCodeInternalError, "token amount exceeds uint256 maximum")
			}
			return method.Outputs.Pack(shareOut, tokensIn)
		}
		return nil, WrapError(fmt.Errorf("invalid response type for joinPool"), ErrorCodeInternalError, "expected MsgJoinPoolResponse")
	case ExitPoolMethod:
		if exitResp, ok := resp.(*gammtypes.MsgExitPoolResponse); ok {
			tokensOut, err := ConvertCoinsToEVMSafe(exitResp.TokenOut, "tokenOut")
			if err != nil {
				return nil, WrapError(err, ErrorCodeInternalError, "token amount exceeds uint256 maximum")
			}
			return method.Outputs.Pack(tokensOut)
		}
		return nil, WrapError(fmt.Errorf("invalid response type for exitPool"), ErrorCodeInternalError, "expected MsgExitPoolResponse")
	case SwapExactAmountInMethod:
		if swapResp, ok := resp.(*gammtypes.MsgSwapExactAmountInResponse); ok {
			tokenOut := swapResp.TokenOutAmount.BigInt()
			if err := CheckUint256Overflow(tokenOut, "tokenOutAmount"); err != nil {
				return nil, WrapError(err, ErrorCodeInternalError, "token amount exceeds uint256 maximum")
			}
			return method.Outputs.Pack(tokenOut)
		}
		return nil, WrapError(fmt.Errorf("invalid response type for swapExactAmountIn"), ErrorCodeInternalError, "expected MsgSwapExactAmountInResponse")
	case SwapExactAmountInWithIBCTransferMethod:
		if swapResp, ok := resp.(*gammtypes.MsgSwapExactAmountInWithIBCTransferResponse); ok {
			tokenOut := swapResp.TokenOutAmount.BigInt()
			if err := CheckUint256Overflow(tokenOut, "tokenOutAmount"); err != nil {
				return nil, WrapError(err, ErrorCodeInternalError, "token amount exceeds uint256 maximum")
			}
			return method.Outputs.Pack(tokenOut)
		}
		return nil, WrapError(fmt.Errorf("invalid response type for swapExactAmountInWithIBCTransfer"), ErrorCodeInternalError, "expected MsgSwapExactAmountInWithIBCTransferResponse")
	case CreatePoolMethod:
		if createResp, ok := resp.(*balancer.MsgCreateBalancerPoolResponse); ok {
			// Convert uint64 to *big.Int for ABI packing (uint64 always fits in uint256)
			poolIdBigInt := big.NewInt(0).SetUint64(createResp.PoolID)
			return method.Outputs.Pack(poolIdBigInt)
		}
		return nil, WrapError(fmt.Errorf("invalid response type for createPool"), ErrorCodeInternalError, "expected MsgCreateBalancerPoolResponse")
	default:
		return nil, WrapError(fmt.Errorf("unsupported transaction method: %s", method.Name), ErrorCodeInternalError, "method not handled in response packing")
	}
}

// HandleQuery handles a query by unmarshaling JSON and executing via keeper
func (p Precompile) HandleQuery(ctx sdk.Context, method *abi.Method, jsonStr string) ([]byte, error) {
	// Unmarshal JSON to QueryRequest
	queryReq, err := p.unmarshalQueryFromJSON(ctx, method.Name, jsonStr)
	if err != nil {
		return nil, err
	}

	// Execute query via keeper querier
	querier := gammkeeper.NewQuerier(p.gammKeeper)
	var resp interface{}

	switch req := queryReq.(type) {
	case *gammtypes.QueryPoolRequest:
		resp, err = querier.Pool(ctx, req)
	case *gammtypes.QueryPoolsRequest:
		const maxPoolsPageLimit uint64 = 100
		if req.Pagination != nil && req.Pagination.Limit > maxPoolsPageLimit {
			return nil, ErrInvalidInput(fmt.Sprintf("pagination limit (%d) exceeds maximum allowed (%d)", req.Pagination.Limit, maxPoolsPageLimit))
		}
		resp, err = querier.Pools(ctx, req)
	case *gammtypes.QueryPoolTypeRequest:
		resp, err = querier.PoolType(ctx, req)
	case *gammtypes.QueryCalcJoinPoolNoSwapSharesRequest:
		if err := ValidateArraySizeAllowEmpty(len(req.TokensIn), MaxCoins, "tokensIn"); err != nil {
			return nil, err
		}
		ctx.GasMeter().ConsumeGas(uint64(len(req.TokensIn))*GasPerCoin, "precompile query elements")
		resp, err = querier.CalcJoinPoolNoSwapShares(ctx, req)
	case *gammtypes.QueryCalcExitPoolCoinsFromSharesRequest:
		resp, err = querier.CalcExitPoolCoinsFromShares(ctx, req)
	case *gammtypes.QueryCalcJoinPoolSharesRequest:
		if err := ValidateArraySizeAllowEmpty(len(req.TokensIn), MaxCoins, "tokensIn"); err != nil {
			return nil, err
		}
		ctx.GasMeter().ConsumeGas(uint64(len(req.TokensIn))*GasPerCoin, "precompile query elements")
		resp, err = querier.CalcJoinPoolShares(ctx, req)
	case *gammtypes.QueryPoolParamsRequest:
		resp, err = querier.PoolParams(ctx, req)
	case *gammtypes.QueryTotalSharesRequest:
		resp, err = querier.TotalShares(ctx, req)
	case *gammtypes.QueryTotalLiquidityRequest:
		resp, err = querier.TotalLiquidity(ctx, req)
	case *gammtypes.QuerySpotPriceRequest:
		resp, err = querier.SpotPrice(ctx, req)
	case *poolmanagertypes.TotalVolumeForPoolRequest:
		pm := p.gammKeeper.GetPoolManager()
		if pm == nil {
			return nil, WrapError(fmt.Errorf("pool manager not set"), ErrorCodeInternalError, "pool manager unavailable")
		}
		if err := ValidatePoolId(req.PoolId); err != nil {
			return nil, err
		}
		// Ensure pool exists before returning its volume
		if _, poolErr := pm.GetPool(ctx, req.PoolId); poolErr != nil {
			err = poolErr
		} else {
			resp = &poolmanagertypes.TotalVolumeForPoolResponse{
				Volume: pm.GetTotalVolumeForPool(ctx, req.PoolId),
			}
		}
	case *GetTakerFeesTrackerRequest:
		pm := p.gammKeeper.GetPoolManager()
		if pm == nil {
			return nil, WrapError(fmt.Errorf("pool manager not set"), ErrorCodeInternalError, "pool manager unavailable")
		}
		resp = &GetTakerFeesTrackerResponse{
			TakerFeesToStakers:         pm.GetTakerFeeTrackerForStakers(ctx),
			TakerFeesToCommunityPool:   pm.GetTakerFeeTrackerForCommunityPool(ctx),
			HeightAccountingStartsFrom: pm.GetTakerFeeTrackerStartHeight(ctx),
		}
	case *gammtypes.QuerySwapExactAmountInRequest:
		if err := ValidateArraySize(len(req.Routes), MaxRoutes, "routes"); err != nil {
			return nil, err
		}
		ctx.GasMeter().ConsumeGas(uint64(len(req.Routes))*GasPerRoute, "estimateSwapExactAmountIn routes")
		resp, err = querier.EstimateSwapExactAmountIn(ctx, req)
	case *gammtypes.QuerySwapExactAmountOutRequest:
		if err := ValidateArraySize(len(req.Routes), MaxRoutes, "routes"); err != nil {
			return nil, err
		}
		ctx.GasMeter().ConsumeGas(uint64(len(req.Routes))*GasPerRoute, "estimateSwapExactAmountOut routes")
		resp, err = querier.EstimateSwapExactAmountOut(ctx, req)
	case *gammtypes.QueryTotalPoolLiquidityRequest:
		resp, err = querier.TotalPoolLiquidity(ctx, req)
	case *poolmanagertypes.TradingPairTakerFeeRequest:
		if req.Denom_0 == "" || req.Denom_1 == "" {
			return nil, ErrInvalidInput("denom_0 and denom_1 cannot be empty")
		}
		var takerFee osmomath.Dec
		var feeErr error
		if pm, ok := p.gammKeeper.GetPoolManager().(interface {
			EffectiveTakerFee(ctx sdk.Context, tokenInDenom, tokenOutDenom string) (osmomath.Dec, error)
		}); ok {
			takerFee, feeErr = pm.EffectiveTakerFee(ctx, req.Denom_0, req.Denom_1)
		} else {
			takerFee, feeErr = p.gammKeeper.GetTradingPairTakerFee(ctx, req.Denom_0, req.Denom_1)
		}
		if feeErr != nil {
			err = feeErr
		} else {
			resp = &poolmanagertypes.TradingPairTakerFeeResponse{
				TakerFee: takerFee,
			}
		}
	case *gammtypes.QueryNumPoolsRequest:
		resp, err = querier.NumPools(ctx, req)
	default:
		return nil, ErrInvalidInput(fmt.Sprintf("unsupported query type for method: %s", method.Name))
	}

	if err != nil {
		return nil, WrapError(err, ErrorCodeQueryFailed, "query failed")
	}

	return p.packQueryResponse(method, resp)
}

// packQueryResponse encodes a querier response into the method's ABI outputs.
//
// Split out of HandleQuery so the typed-nil guard below is directly testable.
func (p Precompile) packQueryResponse(method *abi.Method, resp interface{}) ([]byte, error) {
	// A nil *QueryFooResponse assigned to this interface{} is not an interface
	// nil -- it is (type=*QueryFooResponse, value=nil). Every type assertion
	// below therefore succeeds on it, and the branch then either dereferences
	// the nil pointer or hands it to proto.Marshal, which dereferences it too.
	// Either way the node panics rather than returning an error to the caller.
	//
	// This is the shape that panicked mainnet in compareApprovalCriteria
	// (PR #112). No gamm querier returns (nil, nil) today, so this is a guard
	// against the next one that does, not a live fix.
	if isTypedNil(resp) {
		return nil, WrapError(fmt.Errorf("querier returned a nil %T with no error", resp),
			ErrorCodeInternalError, "invalid response type")
	}

	// Handle different return types
	// All BigInt values are checked for overflow before packing to prevent silent truncation
	switch method.Name {
	case GetPoolTypeMethod:
		if poolTypeResp, ok := resp.(*gammtypes.QueryPoolTypeResponse); ok {
			return method.Outputs.Pack(poolTypeResp.PoolType)
		}
	case GetTotalSharesMethod:
		// ABI expects struct Coin (tuple), not bytes
		if totalSharesResp, ok := resp.(*gammtypes.QueryTotalSharesResponse); ok {
			coinStruct, err := ConvertCoinToEVMSafe(totalSharesResp.TotalShares, "totalShares")
			if err != nil {
				return nil, WrapError(err, ErrorCodeInternalError, "share amount exceeds uint256 maximum")
			}
			return method.Outputs.Pack(coinStruct)
		}
		return nil, WrapError(fmt.Errorf("response is not QueryTotalSharesResponse"), ErrorCodeInternalError, "invalid response type")
	case GetTotalLiquidityMethod:
		// ABI expects struct Coin[] (tuple[]), not bytes
		if totalLiquidityResp, ok := resp.(*gammtypes.QueryTotalLiquidityResponse); ok {
			coinsStruct, err := ConvertCoinsToEVMSafe(totalLiquidityResp.Liquidity, "liquidity")
			if err != nil {
				return nil, WrapError(err, ErrorCodeInternalError, "liquidity amount exceeds uint256 maximum")
			}
			return method.Outputs.Pack(coinsStruct)
		}
		return nil, WrapError(fmt.Errorf("response is not QueryTotalLiquidityResponse"), ErrorCodeInternalError, "invalid response type")
	case CalcJoinPoolNoSwapSharesMethod:
		// ABI expects (tokensOut tuple[], sharesOut uint256), not bytes
		if calcResp, ok := resp.(*gammtypes.QueryCalcJoinPoolNoSwapSharesResponse); ok {
			tokensOutStruct, err := ConvertCoinsToEVMSafe(calcResp.TokensOut, "tokensOut")
			if err != nil {
				return nil, WrapError(err, ErrorCodeInternalError, "token amount exceeds uint256 maximum")
			}
			sharesOutBigInt := calcResp.SharesOut.BigInt()
			if err := CheckUint256Overflow(sharesOutBigInt, "sharesOut"); err != nil {
				return nil, WrapError(err, ErrorCodeInternalError, "shares amount exceeds uint256 maximum")
			}
			return method.Outputs.Pack(tokensOutStruct, sharesOutBigInt)
		}
		return nil, WrapError(fmt.Errorf("response is not QueryCalcJoinPoolNoSwapSharesResponse"), ErrorCodeInternalError, "invalid response type")
	case CalcExitPoolCoinsFromSharesMethod:
		// ABI expects tokensOut tuple[], not bytes
		if calcResp, ok := resp.(*gammtypes.QueryCalcExitPoolCoinsFromSharesResponse); ok {
			tokensOutStruct, err := ConvertCoinsToEVMSafe(calcResp.TokensOut, "tokensOut")
			if err != nil {
				return nil, WrapError(err, ErrorCodeInternalError, "token amount exceeds uint256 maximum")
			}
			return method.Outputs.Pack(tokensOutStruct)
		}
		return nil, WrapError(fmt.Errorf("response is not QueryCalcExitPoolCoinsFromSharesResponse"), ErrorCodeInternalError, "invalid response type")
	case CalcJoinPoolSharesMethod:
		// ABI expects (shareOutAmount uint256, tokensOut tuple[]), not bytes
		if calcResp, ok := resp.(*gammtypes.QueryCalcJoinPoolSharesResponse); ok {
			shareOutBigInt := calcResp.ShareOutAmount.BigInt()
			if err := CheckUint256Overflow(shareOutBigInt, "shareOutAmount"); err != nil {
				return nil, WrapError(err, ErrorCodeInternalError, "share amount exceeds uint256 maximum")
			}
			tokensOutStruct, err := ConvertCoinsToEVMSafe(calcResp.TokensOut, "tokensOut")
			if err != nil {
				return nil, WrapError(err, ErrorCodeInternalError, "token amount exceeds uint256 maximum")
			}
			return method.Outputs.Pack(shareOutBigInt, tokensOutStruct)
		}
		return nil, WrapError(fmt.Errorf("response is not QueryCalcJoinPoolSharesResponse"), ErrorCodeInternalError, "invalid response type")
	case GetPoolMethod, GetPoolsMethod, GetPoolParamsMethod:
		// Marshal response to bytes (protobuf)
		if protoMsg, ok := resp.(proto.Message); ok {
			bz, err := proto.Marshal(protoMsg)
			if err != nil {
				return nil, WrapError(err, ErrorCodeInternalError, "failed to marshal query response")
			}
			return method.Outputs.Pack(bz)
		}
		return nil, WrapError(fmt.Errorf("response is not a proto.Message"), ErrorCodeInternalError, "invalid response type")
	case SpotPriceMethod:
		if spResp, ok := resp.(*gammtypes.QuerySpotPriceResponse); ok {
			return method.Outputs.Pack(spResp.SpotPrice)
		}
		return nil, WrapError(fmt.Errorf("response is not QuerySpotPriceResponse"), ErrorCodeInternalError, "invalid response type")
	case GetTotalVolumeForPoolMethod:
		if volResp, ok := resp.(*poolmanagertypes.TotalVolumeForPoolResponse); ok {
			coinsStruct, err := ConvertCoinsToEVMSafe(volResp.Volume, "volume")
			if err != nil {
				return nil, WrapError(err, ErrorCodeInternalError, "volume amount exceeds uint256 maximum")
			}
			return method.Outputs.Pack(coinsStruct)
		}
		return nil, WrapError(fmt.Errorf("response is not TotalVolumeForPoolResponse"), ErrorCodeInternalError, "invalid response type")
	case GetTakerFeesTrackerMethod:
		if trackerResp, ok := resp.(*GetTakerFeesTrackerResponse); ok {
			stakersCoins, err := ConvertCoinsToEVMSafe(sdk.Coins(trackerResp.TakerFeesToStakers), "takerFeesToStakers")
			if err != nil {
				return nil, WrapError(err, ErrorCodeInternalError, "taker fee amount exceeds uint256 maximum")
			}
			communityCoins, err := ConvertCoinsToEVMSafe(sdk.Coins(trackerResp.TakerFeesToCommunityPool), "takerFeesToCommunityPool")
			if err != nil {
				return nil, WrapError(err, ErrorCodeInternalError, "taker fee amount exceeds uint256 maximum")
			}
			return method.Outputs.Pack(stakersCoins, communityCoins, trackerResp.HeightAccountingStartsFrom)
		}
		return nil, WrapError(fmt.Errorf("response is not GetTakerFeesTrackerResponse"), ErrorCodeInternalError, "invalid response type")
	case EstimateSwapExactAmountInMethod:
		if estResp, ok := resp.(*gammtypes.QuerySwapExactAmountInResponse); ok {
			outBigInt := estResp.TokenOutAmount.BigInt()
			if err := CheckUint256Overflow(outBigInt, "tokenOutAmount"); err != nil {
				return nil, WrapError(err, ErrorCodeInternalError, "tokenOutAmount exceeds uint256 maximum")
			}
			return method.Outputs.Pack(outBigInt)
		}
		return nil, WrapError(fmt.Errorf("response is not QuerySwapExactAmountInResponse"), ErrorCodeInternalError, "invalid response type")
	case EstimateSwapExactAmountOutMethod:
		if estResp, ok := resp.(*gammtypes.QuerySwapExactAmountOutResponse); ok {
			inBigInt := estResp.TokenInAmount.BigInt()
			if err := CheckUint256Overflow(inBigInt, "tokenInAmount"); err != nil {
				return nil, WrapError(err, ErrorCodeInternalError, "tokenInAmount exceeds uint256 maximum")
			}
			return method.Outputs.Pack(inBigInt)
		}
		return nil, WrapError(fmt.Errorf("response is not QuerySwapExactAmountOutResponse"), ErrorCodeInternalError, "invalid response type")
	case GetTotalPoolLiquidityMethod:
		if liqResp, ok := resp.(*gammtypes.QueryTotalPoolLiquidityResponse); ok {
			coinsStruct, err := ConvertCoinsToEVMSafe(liqResp.Liquidity, "liquidity")
			if err != nil {
				return nil, WrapError(err, ErrorCodeInternalError, "liquidity amount exceeds uint256 maximum")
			}
			return method.Outputs.Pack(coinsStruct)
		}
		return nil, WrapError(fmt.Errorf("response is not QueryTotalPoolLiquidityResponse"), ErrorCodeInternalError, "invalid response type")
	case GetTradingPairTakerFeeMethod:
		if feeResp, ok := resp.(*poolmanagertypes.TradingPairTakerFeeResponse); ok {
			return method.Outputs.Pack(feeResp.TakerFee.String())
		}
		return nil, WrapError(fmt.Errorf("response is not TradingPairTakerFeeResponse"), ErrorCodeInternalError, "invalid response type")
	case GetNumPoolsMethod:
		if numResp, ok := resp.(*gammtypes.QueryNumPoolsResponse); ok {
			return method.Outputs.Pack(numResp.NumPools)
		}
		return nil, WrapError(fmt.Errorf("response is not QueryNumPoolsResponse"), ErrorCodeInternalError, "invalid response type")
	}

	// Default: marshal to bytes
	if protoMsg, ok := resp.(proto.Message); ok {
		bz, err := proto.Marshal(protoMsg)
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

// transactionMethods is a map of method names that are transactions (state-changing).
// Using a map provides O(1) lookup instead of O(n) switch statement.
var transactionMethods = map[string]bool{
	JoinPoolMethod:                         true,
	ExitPoolMethod:                         true,
	SwapExactAmountInMethod:                true,
	SwapExactAmountInWithIBCTransferMethod: true,
	CreatePoolMethod:                       true,
}

// IsTransaction checks if the given method name corresponds to a transaction or query.
// Uses O(1) map lookup for better performance.
func (Precompile) IsTransaction(method *abi.Method) bool {
	return transactionMethods[method.Name]
}

// Method name constants
const (
	// Transaction methods
	JoinPoolMethod                         = "joinPool"
	ExitPoolMethod                         = "exitPool"
	SwapExactAmountInMethod                = "swapExactAmountIn"
	SwapExactAmountInWithIBCTransferMethod = "swapExactAmountInWithIBCTransfer"
	CreatePoolMethod                       = "createPool"

	// Query methods
	GetPoolMethod                     = "getPool"
	GetPoolsMethod                    = "getPools"
	GetPoolTypeMethod                 = "getPoolType"
	CalcJoinPoolNoSwapSharesMethod    = "calcJoinPoolNoSwapShares"
	CalcExitPoolCoinsFromSharesMethod = "calcExitPoolCoinsFromShares"
	CalcJoinPoolSharesMethod          = "calcJoinPoolShares"
	GetPoolParamsMethod               = "getPoolParams"
	GetTotalSharesMethod              = "getTotalShares"
	GetTotalLiquidityMethod           = "getTotalLiquidity"
	SpotPriceMethod                   = "spotPrice"
	GetTotalVolumeForPoolMethod       = "getTotalVolumeForPool"
	GetTakerFeesTrackerMethod         = "getTakerFeesTracker"
	EstimateSwapExactAmountInMethod   = "estimateSwapExactAmountIn"
	EstimateSwapExactAmountOutMethod  = "estimateSwapExactAmountOut"
	GetTotalPoolLiquidityMethod       = "getTotalPoolLiquidity"
	GetTradingPairTakerFeeMethod      = "getTradingPairTakerFee"
	GetNumPoolsMethod                 = "getNumPools"
)

// LogPrecompileUsage logs precompile usage for monitoring
func LogPrecompileUsage(ctx sdk.Context, method string, success bool, gasUsed uint64, err error) {
	logger := ctx.Logger()

	if err != nil {
		// Extract error code if it's a PrecompileError
		if precompileErr, ok := err.(*PrecompileError); ok {
			logFields := []interface{}{
				"method", method,
				"error_code", precompileErr.Code,
				"error_message", precompileErr.Message,
				"gas_used", gasUsed,
			}
			// Include error details if available (contains underlying error)
			if precompileErr.Details != "" {
				logFields = append(logFields, "error_details", precompileErr.Details)
			}
			logger.Debug("precompile error", logFields...)
		} else {
			logger.Debug("precompile error",
				"method", method,
				"error", err.Error(),
				"gas_used", gasUsed,
			)
		}
	} else {
		logger.Debug("precompile success",
			"method", method,
			"gas_used", gasUsed,
		)
	}
}
