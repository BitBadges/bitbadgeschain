package precompile

import (
	"strings"
	"testing"

	"github.com/bitbadges/bitbadgeschain/pkg/evmcompat"
	sendmanagerkeeper "github.com/bitbadges/bitbadgeschain/x/sendmanager/keeper"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/vm"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"
)

func TestSendManagerJSONBudgetBounds(t *testing.T) {
	p := NewPrecompile(sendmanagerkeeper.Keeper{}, nil)
	ctx := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
	caller := common.HexToAddress("0x1111111111111111111111111111111111111111")
	contract := vm.NewContract(caller, p.ContractAddress, nil, 1_000_000, nil)

	// Deep nesting rejected
	deep := strings.Repeat("[", evmcompat.DefaultMaxJSONDepth+2) + "0" + strings.Repeat("]", evmcompat.DefaultMaxJSONDepth+2)
	_, err := p.unmarshalMsgFromJSON(ctx, SendMethod, deep, contract)
	require.Error(t, err)

	// Oversized JSON number rejected
	hugeNum := `{"amount":[{"denom":"ubadge","amount":` + strings.Repeat("9", evmcompat.DefaultMaxJSONNumberLength+1) + `}]}`
	_, err = p.unmarshalMsgFromJSON(ctx, SendMethod, hugeNum, contract)
	require.Error(t, err)

	// Trailing garbage rejected
	_, err = p.unmarshalMsgFromJSON(ctx, SendMethod, `{} {}`, contract)
	require.Error(t, err)

	// Leading-zero non-zero recipient address passes unmarshal validation
	validLeadingZero := `{"to_address":"0x0000000000000000000000000000000000000001","amount":[{"denom":"ubadge","amount":"1"}]}`
	_, err = p.unmarshalMsgFromJSON(ctx, SendMethod, validLeadingZero, contract)
	require.NoError(t, err, "leading-zero non-zero address 0x...0001 must not be treated as zero address")
}

func TestSendManagerPrecompileRejectsNonZeroValue(t *testing.T) {
	p := NewPrecompile(sendmanagerkeeper.Keeper{}, nil)
	ctx := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
	caller := common.HexToAddress("0x1111111111111111111111111111111111111111")
	input, err := p.ABI.Pack(SendMethod, `{"to_address":"","amount":[]}`)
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

func TestSendManagerPrecompileRejectsDelegatedExecution(t *testing.T) {
	p := NewPrecompile(sendmanagerkeeper.Keeper{}, nil)
	ctx := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
	caller := common.HexToAddress("0x1111111111111111111111111111111111111111")
	proxyAddr := common.HexToAddress("0x9999999999999999999999999999999999999999")
	input, err := p.ABI.Pack(SendMethod, `{"to_address":"","amount":[]}`)
	require.NoError(t, err)

	contract := vm.NewContract(caller, proxyAddr, uint256.NewInt(0), 500_000, nil)
	contract.Input = input

	_, err = p.Run(nil, contract, false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "delegated or callcode")

	_, err = p.Execute(ctx, contract, false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "delegated or callcode")
}
