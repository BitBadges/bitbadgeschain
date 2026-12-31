package gamm

import (
	"sort"
	"testing"

	cmn "github.com/cosmos/evm/precompiles/common"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/vm"
	"github.com/holiman/uint256"

	gammkeeper "github.com/bitbadges/bitbadgeschain/x/gamm/keeper"
)

// FuzzPrecompileRunCalldata exercises RequiredGas, SetupABI, Run guardrails,
// and JSON unmarshaling/metering across arbitrary calldata to ensure zero panics.
func FuzzPrecompileRunCalldata(f *testing.F) {
	p := NewPrecompile(gammkeeper.Keeper{}, nil)

	f.Add([]byte{}, true)
	f.Add([]byte{0xde, 0xad, 0xbe, 0xef}, true)
	f.Add([]byte{0xde, 0xad, 0xbe, 0xef, 0x01, 0x02}, false)
	if packed, err := p.ABI.Pack(ExitPoolMethod, `{"pool_id":1,"share_in_amount":"0","token_out_mins":[]}`); err == nil {
		f.Add(packed, false)
	}
	if packed, err := p.ABI.Pack(GetPoolMethod, `{"pool_id":"bad"}`); err == nil {
		f.Add(packed, true)
	}

	caller := common.HexToAddress("0x1111111111111111111111111111111111111111")

	f.Fuzz(func(t *testing.T, calldata []byte, readOnly bool) {
		if len(calldata) > 64*1024 {
			calldata = calldata[:64*1024]
		}
		gas := p.RequiredGas(calldata)
		if len(calldata) >= 4 && gas < GasUnknownMethodBase {
			t.Fatalf("RequiredGas(%d bytes) = %d < minimum floor %d", len(calldata), gas, GasUnknownMethodBase)
		}

		ctx := sdk.Context{}.WithGasMeter(storetypes.NewGasMeter(2_000_000))
		contract := vm.NewContract(caller, p.ContractAddress, uint256.NewInt(0), 2_000_000, nil)
		contract.Input = calldata

		defer func() {
			if r := recover(); r != nil {
				if _, isOOG := r.(storetypes.ErrorOutOfGas); !isOOG {
					t.Fatalf("unexpected panic in gamm calldata fuzz (readOnly=%v): %v", readOnly, r)
				}
			}
		}()

		method, args, err := cmn.SetupABI(p.ABI, contract, readOnly, p.IsTransaction)
		if err != nil {
			// Exercise full Execute path on invalid ABI/selector/readonly inputs.
			_, _ = p.Execute(ctx, contract, readOnly)
			return
		}
		if len(args) != 1 {
			return
		}
		jsonStr, ok := args[0].(string)
		if !ok {
			return
		}
		if p.IsTransaction(method) {
			msg, uErr := p.unmarshalMsgFromJSON(ctx, method.Name, jsonStr, contract)
			if uErr == nil && msg != nil {
				_ = MeterMessage(ctx, msg)
			}
			return
		}
		_, _ = p.unmarshalQueryFromJSON(ctx, method.Name, jsonStr)
	})
}

// FuzzUnmarshal exercises unmarshalMsgFromJSON, MeterMessage, and unmarshalQueryFromJSON
// across all GAMM precompile methods with arbitrary JSON inputs.
func FuzzUnmarshal(f *testing.F) {
	f.Add(uint8(0), `{}`, true)
	f.Add(uint8(1), `{"pool_id":1,"share_in_amount":"100","token_out_mins":[]}`, false)
	f.Add(uint8(2), `{"routes":[{"pool_id":1,"token_out_denom":"uatom"}],"token_in":{"denom":"ubadge","amount":"100"},"token_out_min_amount":"1"}`, false)
	f.Add(uint8(3), `{"pagination":{"limit":999999}}`, true)
	f.Add(uint8(4), `{"pool_id":"1"}`, false)

	p := NewPrecompile(gammkeeper.Keeper{}, nil)
	var txMethods, queryMethods []string
	for name := range p.ABI.Methods {
		m := p.ABI.Methods[name]
		if p.IsTransaction(&m) {
			txMethods = append(txMethods, name)
		} else {
			queryMethods = append(queryMethods, name)
		}
	}
	sort.Strings(txMethods)
	sort.Strings(queryMethods)

	caller := common.HexToAddress("0x1111111111111111111111111111111111111111")

	f.Fuzz(func(t *testing.T, selector uint8, jsonStr string, isQuery bool) {
		if len(jsonStr) > 32*1024 {
			jsonStr = jsonStr[:32*1024]
		}
		ctx := sdk.Context{}.WithGasMeter(storetypes.NewGasMeter(2_000_000))
		contract := vm.NewContract(caller, p.ContractAddress, uint256.NewInt(0), 2_000_000, nil)

		defer func() {
			if r := recover(); r != nil {
				if _, isOOG := r.(storetypes.ErrorOutOfGas); !isOOG {
					t.Fatalf("unexpected panic in gamm FuzzUnmarshal (isQuery=%v): %v", isQuery, r)
				}
			}
		}()

		if isQuery && len(queryMethods) > 0 {
			methodName := queryMethods[int(selector)%len(queryMethods)]
			_, _ = p.unmarshalQueryFromJSON(ctx, methodName, jsonStr)
		} else if len(txMethods) > 0 {
			methodName := txMethods[int(selector)%len(txMethods)]
			msg, err := p.unmarshalMsgFromJSON(ctx, methodName, jsonStr, contract)
			if err == nil && msg != nil {
				_ = MeterMessage(ctx, msg)
			}
		}
	})
}
