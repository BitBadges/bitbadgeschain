package tokenization

import (
	"math/big"
	"strings"
	"testing"

	"github.com/bitbadges/bitbadgeschain/pkg/evmcompat"
	tokenizationkeeper "github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/vm"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"
)

func TestExecuteMultipleRequiredGasIsConstant(t *testing.T) {
	p := NewPrecompile(&tokenizationkeeper.Keeper{}, nil)
	method := p.ABI.Methods[ExecuteMultipleMethod]

	type batchEntry struct {
		MessageType string `abi:"messageType"`
		MsgJson     string `abi:"msgJson"`
	}

	smallMsg, err := p.ABI.Pack(ExecuteMultipleMethod, []batchEntry{
		{MessageType: "/tokenization.MsgTransferTokens", MsgJson: `{}`},
	})
	require.NoError(t, err)

	largeBatch := make([]batchEntry, 50)
	for i := range largeBatch {
		largeBatch[i] = batchEntry{MessageType: "/tokenization.MsgTransferTokens", MsgJson: `{"collectionId":"1"}`}
	}
	largeMsg, err := p.ABI.Pack(ExecuteMultipleMethod, largeBatch)
	require.NoError(t, err)

	// RequiredGas computes base + linear calldata chunk gas + tx buffer without ABI unpacking.
	const txGasBuffer uint64 = 200_000
	expectedSmall := GasExecuteMultipleBase + uint64(len(smallMsg)/32)*GasPerInputChunk + txGasBuffer
	expectedLarge := GasExecuteMultipleBase + uint64(len(largeMsg)/32)*GasPerInputChunk + txGasBuffer
	require.Equal(t, expectedSmall, p.RequiredGas(smallMsg))
	require.Equal(t, expectedLarge, p.RequiredGas(largeMsg))
	require.Equal(t, ExecuteMultipleMethod, method.Name)

	// Malformed ABI tail must not cause panic or expensive unpacking in RequiredGas.
	malformed := append(append([]byte{}, method.ID...), make([]byte, 128)...)
	require.Equal(t, GasExecuteMultipleBase+uint64(len(malformed)/32)*GasPerInputChunk+txGasBuffer, p.RequiredGas(malformed))
}

func TestJSONBudgetRejectsOversizedNumbers(t *testing.T) {
	ctx := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
	hugeNum := `{"collectionId":` + strings.Repeat("9", evmcompat.DefaultMaxJSONNumberLength+1) + `}`
	require.Error(t, meterJSONInput(ctx, hugeNum))

	okNum := `{"collectionId":` + strings.Repeat("9", 30) + `}`
	require.NoError(t, meterJSONInput(ctx, okNum))
}

func TestParseBoundedUint256String(t *testing.T) {
	v, ok := parseBoundedUint256String("12345")
	require.True(t, ok)
	require.Equal(t, "12345", v.String())

	// Oversized decimal string (> 80 chars) rejected before math.ParseUint
	_, ok = parseBoundedUint256String(strings.Repeat("9", 81))
	require.False(t, ok)

	// Overflow > 2^256-1 rejected
	_, ok = parseBoundedUint256String("115792089237316195423570985008687907853269984665640564039457584007913129639936")
	require.False(t, ok)
}

func TestConvertBech32ToEvmAddressRejectsNon20ByteAddresses(t *testing.T) {
	p := NewPrecompile(&tokenizationkeeper.Keeper{}, nil)
	method := p.ABI.Methods[ConvertBech32ToEvmAddressMethod]

	// Standard 20-byte account address succeeds
	addr20 := sdk.AccAddress(common.HexToAddress("0x1111111111111111111111111111111111111111").Bytes())
	out, err := p.HandleConvertBech32ToEvmAddress(&method, []interface{}{addr20.String()})
	require.NoError(t, err)
	require.NotEmpty(t, out)

	// 32-byte derived account address must return error instead of silently truncating
	raw32 := make([]byte, 32)
	for i := range raw32 {
		raw32[i] = byte(i + 1)
	}
	addr32 := sdk.AccAddress(raw32)
	require.Equal(t, 32, len(addr32))
	_, err = p.HandleConvertBech32ToEvmAddress(&method, []interface{}{addr32.String()})
	require.Error(t, err)
}

func TestConvertEVMAddressToBech32MatchesKeeperFormat(t *testing.T) {
	hexAddr := "0x2222222222222222222222222222222222222222"
	bech32Addr := convertEVMAddressToBech32(hexAddr)
	expected := sdk.AccAddress(common.HexToAddress(hexAddr).Bytes()).String()
	require.Equal(t, expected, bech32Addr)

	// Unrecognized address string passes through unchanged
	require.Equal(t, "not-an-address", convertEVMAddressToBech32("not-an-address"))
}

// TestHandleGetBalanceForIdAndTimeSumsAllMatchesWithOverflowCheck verifies Precompile L-3:
// HandleGetBalanceForIdAndTime sums all matching entries for (tokenId, time) instead of
// returning on the first match, and rejects sums that overflow uint256.
func TestHandleGetBalanceForIdAndTimeSumsAllMatchesWithOverflowCheck(t *testing.T) {
	p := NewPrecompile(&tokenizationkeeper.Keeper{}, nil)
	ctx := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
	method := p.ABI.Methods[GetBalanceForIdAndTimeMethod]

	// Two overlapping entries matching tokenId=5, time=100 -> 25 + 75 = 100, plus one non-matching entry (999)
	balancesJSON := `[
		{"amount":"25","badgeIds":[{"start":"1","end":"10"}],"ownershipTimes":[{"start":"50","end":"200"}]},
		{"amount":"999","badgeIds":[{"start":"20","end":"30"}],"ownershipTimes":[{"start":"50","end":"200"}]},
		{"amount":"75","badgeIds":[{"start":"5","end":"5"}],"ownershipTimes":[{"start":"100","end":"150"}]}
	]`

	out, err := p.HandleGetBalanceForIdAndTime(ctx, &method, []interface{}{balancesJSON, big.NewInt(5), big.NewInt(100)})
	require.NoError(t, err)
	unpacked, err := method.Outputs.Unpack(out)
	require.NoError(t, err)
	require.Len(t, unpacked, 1)
	require.Equal(t, 0, unpacked[0].(*big.Int).Cmp(big.NewInt(100)), "expected summed balance 100, got %s", unpacked[0].(*big.Int).String())

	// Non-matching query returns 0
	out, err = p.HandleGetBalanceForIdAndTime(ctx, &method, []interface{}{balancesJSON, big.NewInt(99), big.NewInt(100)})
	require.NoError(t, err)
	unpacked, err = method.Outputs.Unpack(out)
	require.NoError(t, err)
	require.Equal(t, 0, unpacked[0].(*big.Int).Cmp(big.NewInt(0)), "expected 0 for non-matching query, got %s", unpacked[0].(*big.Int).String())

	// Overflow: MaxUint256 + 1 must return an error
	overflowJSON := `[
		{"amount":"` + MaxUint256.String() + `","badgeIds":[{"start":"1","end":"1"}],"ownershipTimes":[{"start":"1","end":"10"}]},
		{"amount":"1","badgeIds":[{"start":"1","end":"1"}],"ownershipTimes":[{"start":"1","end":"10"}]}
	]`
	_, err = p.HandleGetBalanceForIdAndTime(ctx, &method, []interface{}{overflowJSON, big.NewInt(1), big.NewInt(5)})
	require.Error(t, err)
	require.Contains(t, err.Error(), "overflows uint256")
}

// TestTokenizationPrecompileRejectsNonZeroValue verifies CHAIN-H2 directly on Precompile.Run and Execute.
func TestTokenizationPrecompileRejectsNonZeroValue(t *testing.T) {
	p := NewPrecompile(&tokenizationkeeper.Keeper{}, nil)
	ctx := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
	caller := common.HexToAddress("0x1111111111111111111111111111111111111111")
	input, err := p.ABI.Pack(RangeContainsMethod, big.NewInt(1), big.NewInt(10), big.NewInt(5))
	require.NoError(t, err)

	contract := vm.NewContract(caller, p.ContractAddress, uint256.NewInt(1), 500_000, nil)
	contract.Input = input

	_, err = p.Run(nil, contract, false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "non-payable")

	_, err = p.Execute(ctx, contract, false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "non-payable")
}

func TestTokenizationPrecompileRejectsDelegatedStateChange(t *testing.T) {
	p := NewPrecompile(&tokenizationkeeper.Keeper{}, nil)
	ctx := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
	caller := common.HexToAddress("0x1111111111111111111111111111111111111111")
	proxyAddr := common.HexToAddress("0x9999999999999999999999999999999999999999")

	// State-changing single method with contract.Address() != p.Address() must be rejected.
	transferInput, err := p.ABI.Pack(TransferTokensMethod, `{}`)
	require.NoError(t, err)
	delegatedTransfer := vm.NewContract(caller, proxyAddr, uint256.NewInt(0), 500_000, nil)
	delegatedTransfer.Input = transferInput

	_, err = p.Execute(ctx, delegatedTransfer, false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "delegated or callcode")

	// State-changing executeMultiple with contract.Address() != p.Address() must be rejected.
	type batchEntry struct {
		MessageType string `abi:"messageType"`
		MsgJson     string `abi:"msgJson"`
	}
	batchInput, err := p.ABI.Pack(ExecuteMultipleMethod, []batchEntry{
		{MessageType: "/tokenization.MsgTransferTokens", MsgJson: `{}`},
	})
	require.NoError(t, err)
	delegatedBatch := vm.NewContract(caller, proxyAddr, uint256.NewInt(0), 500_000, nil)
	delegatedBatch.Input = batchInput

	_, err = p.Execute(ctx, delegatedBatch, false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "delegated or callcode")

	// Pure/read-only query method continues to execute.
	queryInput, err := p.ABI.Pack(RangeContainsMethod, big.NewInt(1), big.NewInt(10), big.NewInt(5))
	require.NoError(t, err)
	delegatedQuery := vm.NewContract(caller, proxyAddr, uint256.NewInt(0), 500_000, nil)
	delegatedQuery.Input = queryInput

	out, err := p.Execute(ctx, delegatedQuery, true)
	require.NoError(t, err)
	require.NotEmpty(t, out)
}
