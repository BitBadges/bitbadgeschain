package precompile

import (
	"testing"

	cmn "github.com/cosmos/evm/precompiles/common"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/vm"
	"github.com/holiman/uint256"

	sendmanagerkeeper "github.com/bitbadges/bitbadgeschain/x/sendmanager/keeper"
	sendmanagertypes "github.com/bitbadges/bitbadgeschain/x/sendmanager/types"
)

// FuzzPrecompileRunCalldata exercises RequiredGas, Run guardrails, SetupABI,
// and JSON unmarshaling/validation across arbitrary calldata to ensure zero panics.
func FuzzPrecompileRunCalldata(f *testing.F) {
	p := NewPrecompile(sendmanagerkeeper.Keeper{}, nil)

	f.Add([]byte{}, false)
	f.Add([]byte{0xde, 0xad, 0xbe, 0xef}, false)
	f.Add([]byte{0xde, 0xad, 0xbe, 0xef}, true)
	if packed, err := p.ABI.Pack(SendMethod, `{}`); err == nil {
		f.Add(packed, false)
	}
	if packed, err := p.ABI.Pack(SendMethod, `{"to_address":"0x0000000000000000000000000000000000000000","amount":[{"denom":"ubadge","amount":"1"}]}`); err == nil {
		f.Add(packed, false)
	}

	caller := common.HexToAddress("0x1111111111111111111111111111111111111111")

	f.Fuzz(func(t *testing.T, calldata []byte, readOnly bool) {
		if len(calldata) > 64*1024 {
			calldata = calldata[:64*1024]
		}
		_ = p.RequiredGas(calldata)

		ctx := sdk.Context{}.WithGasMeter(storetypes.NewGasMeter(2_000_000))
		contract := vm.NewContract(caller, p.ContractAddress, uint256.NewInt(0), 2_000_000, nil)
		contract.Input = calldata

		defer func() {
			if r := recover(); r != nil {
				if _, isOOG := r.(storetypes.ErrorOutOfGas); !isOOG {
					t.Fatalf("unexpected panic in sendmanager calldata fuzz (readOnly=%v): %v", readOnly, r)
				}
			}
		}()

		if readOnly {
			_, _ = p.Run(nil, contract, true)
			_, _ = p.Execute(ctx, contract, true)
			return
		}

		method, args, err := cmn.SetupABI(p.ABI, contract, false, p.IsTransaction)
		if err != nil {
			_, _ = p.Execute(ctx, contract, false)
			return
		}
		if len(args) != 1 {
			return
		}
		jsonStr, ok := args[0].(string)
		if !ok {
			return
		}
		msg, uErr := p.unmarshalMsgFromJSON(ctx, method.Name, jsonStr, contract)
		if uErr == nil && msg != nil {
			if sendMsg, ok := msg.(*sendmanagertypes.MsgSendWithAliasRouting); ok {
				_ = ValidateArraySize(len(sendMsg.Amount), MaxCoins, "amount")
			}
		}
	})
}

// FuzzUnmarshal exercises unmarshalMsgFromJSON on arbitrary JSON inputs and verifies
// zero panics as well as the caller-override and non-zero recipient invariants.
func FuzzUnmarshal(f *testing.F) {
	f.Add(`{}`)
	f.Add(`{"to_address":"0x0000000000000000000000000000000000000000","amount":[{"denom":"ubadge","amount":"1"}]}`)
	f.Add(`{"from_address":"bb1other","to_address":"0x2222222222222222222222222222222222222222","amount":[{"denom":"ubadge","amount":"100"}]}`)
	f.Add(`{"to_address":"not-an-address","amount":[{"denom":"ubadge","amount":"-1"}]}`)

	p := NewPrecompile(sendmanagerkeeper.Keeper{}, nil)
	caller := common.HexToAddress("0x1111111111111111111111111111111111111111")
	expectedSender := sdk.AccAddress(caller.Bytes()).String()

	f.Fuzz(func(t *testing.T, jsonStr string) {
		if len(jsonStr) > 32*1024 {
			jsonStr = jsonStr[:32*1024]
		}
		ctx := sdk.Context{}.WithGasMeter(storetypes.NewGasMeter(2_000_000))
		contract := vm.NewContract(caller, p.ContractAddress, uint256.NewInt(0), 2_000_000, nil)

		defer func() {
			if r := recover(); r != nil {
				if _, isOOG := r.(storetypes.ErrorOutOfGas); !isOOG {
					t.Fatalf("unexpected panic in sendmanager unmarshalMsgFromJSON: %v", r)
				}
			}
		}()

		msg, err := p.unmarshalMsgFromJSON(ctx, SendMethod, jsonStr, contract)
		if err != nil {
			return
		}
		sendMsg, ok := msg.(*sendmanagertypes.MsgSendWithAliasRouting)
		if !ok {
			t.Fatalf("unexpected msg type %T", msg)
		}
		if sendMsg.FromAddress != expectedSender {
			t.Fatalf("FromAddress must match caller %s, got %s", expectedSender, sendMsg.FromAddress)
		}
		if isZeroAddressString(sendMsg.ToAddress) {
			t.Fatalf("zero ToAddress %q must not pass unmarshalMsgFromJSON", sendMsg.ToAddress)
		}
	})
}
