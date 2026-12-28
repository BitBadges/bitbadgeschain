package gamm

import (
	"testing"

	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/vm"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	gammkeeper "github.com/bitbadges/bitbadgeschain/x/gamm/keeper"
)

func TestNewPrecompile(t *testing.T) {
	// Create a mock keeper (this would need to be properly initialized in real tests)
	// For now, this is a placeholder test structure
	var keeper gammkeeper.Keeper

	precompile := NewPrecompile(keeper, nil)
	require.NotNil(t, precompile)
	require.Equal(t, GammPrecompileAddress, precompile.ContractAddress.Hex())
}

func TestGetABILoadError(t *testing.T) {
	// Test that ABI loading error can be retrieved
	err := GetABILoadError()
	// ABI should load successfully, so error should be nil
	require.NoError(t, err)
}

func TestPrecompileAddress(t *testing.T) {
	// Verify the precompile address is correct
	require.Equal(t, "0x0000000000000000000000000000000000001002", GammPrecompileAddress)
}

func TestGammPrecompileRejectsNonZeroValue(t *testing.T) {
	var keeper gammkeeper.Keeper
	p := NewPrecompile(keeper, nil)
	ctx := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
	caller := common.HexToAddress("0x1111111111111111111111111111111111111111")
	input, err := p.ABI.Pack(GetNumPoolsMethod, `{}`)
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

func TestGammPrecompileRejectsDelegatedStateChange(t *testing.T) {
	var keeper gammkeeper.Keeper
	p := NewPrecompile(keeper, nil)
	ctx := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
	caller := common.HexToAddress("0x1111111111111111111111111111111111111111")
	proxyAddr := common.HexToAddress("0x9999999999999999999999999999999999999999")

	txMethods := []string{
		JoinPoolMethod,
		ExitPoolMethod,
		SwapExactAmountInMethod,
		SwapExactAmountInWithIBCTransferMethod,
		CreatePoolMethod,
	}
	for _, methodName := range txMethods {
		t.Run(methodName, func(t *testing.T) {
			input, err := p.ABI.Pack(methodName, `{}`)
			require.NoError(t, err)

			contract := vm.NewContract(caller, proxyAddr, uint256.NewInt(0), 500_000, nil)
			contract.Input = input

			_, err = p.Execute(ctx, contract, false)
			require.Error(t, err)
			require.Contains(t, err.Error(), "delegated or callcode")
		})
	}
}

