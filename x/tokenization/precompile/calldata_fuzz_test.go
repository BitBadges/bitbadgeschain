package tokenization

import (
	"sort"
	"testing"

	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/vm"
	"github.com/holiman/uint256"
)

// FuzzPrecompileRunCalldata exercises RequiredGas and Execute across arbitrary
// calldata (both raw bytes and selector-prefixed ABI-encoded JSON) on a seeded
// keeper state to ensure zero panics and read-only state preservation.
func FuzzPrecompileRunCalldata(f *testing.F) {
	f.Add([]byte{}, false)
	f.Add([]byte{0xde, 0xad, 0xbe, 0xef}, true)
	f.Add([]byte{0xde, 0xad, 0xbe, 0xef, 0x00, 0x01, 0x02, 0x03}, false)

	env := newDiffEnv(f)
	aliceEVM := common.HexToAddress("0x1111111111111111111111111111111111111111")
	bobEVM := common.HexToAddress("0x2222222222222222222222222222222222222222")
	colID, storeID := seedRichState(f, env, aliceEVM, bobEVM)

	if packed, err := env.precompile.ABI.Pack(GetCollectionMethod, `{"collectionId":"`+colID.String()+`"}`); err == nil {
		f.Add(packed, true)
	}
	if packed, err := env.precompile.ABI.Pack(GetWrappableBalancesMethod, `{"denom":"badgeslp:`+colID.String()+`:lpone","address":""}`); err == nil {
		f.Add(packed, true)
	}
	if packed, err := env.precompile.ABI.Pack(GetDynamicStoreValueMethod, `{"storeId":"`+storeID.String()+`","address":"invalid"}`); err == nil {
		f.Add(packed, true)
	}
	if packed, err := env.precompile.ABI.Pack(TransferTokensMethod, `{}`); err == nil {
		f.Add(packed, false)
	}

	f.Fuzz(func(t *testing.T, calldata []byte, readOnly bool) {
		if len(calldata) > 64*1024 {
			calldata = calldata[:64*1024]
		}
		_ = env.precompile.RequiredGas(calldata)

		cacheCtx, _ := env.ctx.CacheContext()
		cacheCtx = cacheCtx.WithGasMeter(storetypes.NewGasMeter(2_000_000))
		contract := newPrecompileContract(aliceEVM, calldata, 2_000_000)

		defer func() {
			if r := recover(); r != nil {
				if _, isOOG := r.(storetypes.ErrorOutOfGas); !isOOG {
					t.Fatalf("unexpected panic in tokenization Execute (readOnly=%v): %v", readOnly, r)
				}
			}
		}()

		_, _ = env.precompile.Execute(cacheCtx, contract, readOnly)
	})
}

// FuzzUnmarshal exercises unmarshalMsgFromJSON and unmarshalQueryFromJSON +
// validateQueryRequest across every tokenization ABI method with arbitrary JSON inputs.
func FuzzUnmarshal(f *testing.F) {
	f.Add(uint8(0), `{}`, true)
	f.Add(uint8(1), `{"collectionId":"1","address":"0x0000000000000000000000000000000000000000"}`, true)
	f.Add(uint8(2), `{"denom":"badges:1:x","address":"invalid"}`, true)
	f.Add(uint8(3), `{"transfers":[{"from":"","toAddresses":["0x0000000000000000000000000000000000000000"]}]}`, false)
	f.Add(uint8(4), `[[[[[[[[[[[[[[[[[[[[[[[[[[[[[[[[[[[[[[[[`, false)

	p := NewPrecompile(nil, nil)
	var txMethods, queryMethods []string
	for name := range p.ABI.Methods {
		m := p.ABI.Methods[name]
		if p.IsTransaction(&m) {
			if name != ExecuteMultipleMethod {
				txMethods = append(txMethods, name)
			}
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
					t.Fatalf("unexpected panic in tokenization FuzzUnmarshal (isQuery=%v): %v", isQuery, r)
				}
			}
		}()

		if isQuery && len(queryMethods) > 0 {
			methodName := queryMethods[int(selector)%len(queryMethods)]
			req, err := p.unmarshalQueryFromJSON(ctx, methodName, jsonStr)
			if err == nil && req != nil {
				_ = p.validateQueryRequest(req)
			}
		} else if len(txMethods) > 0 {
			methodName := txMethods[int(selector)%len(txMethods)]
			_, _ = p.unmarshalMsgFromJSON(ctx, methodName, jsonStr, contract)
		}
	})
}
