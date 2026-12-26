package evmcompat

import (
	"fmt"

	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	cmn "github.com/cosmos/evm/precompiles/common"
	"github.com/ethereum/go-ethereum/core/vm"
)

// RunNativeAction delegates to cosmos/evm's RunNativeAction with a shared
// panic-to-revert boundary. Out-of-gas panics propagate to cosmos/evm's gas
// handler, while unexpected non-OOG panics are converted into an error so
// cosmos/evm bills consumed gas and returns a clean EVM revert.
func RunNativeAction(p cmn.Precompile, evm *vm.EVM, contract *vm.Contract, action cmn.NativeAction) ([]byte, error) {
	return p.RunNativeAction(evm, contract, func(ctx sdk.Context) (bz []byte, err error) {
		defer func() {
			if r := recover(); r != nil {
				switch v := r.(type) {
				case storetypes.ErrorOutOfGas:
					panic(r)
				case storetypes.ErrorGasOverflow:
					panic(storetypes.ErrorOutOfGas{Descriptor: v.Descriptor})
				default:
					ctx.Logger().Error("precompile native action recovered panic", "panic", fmt.Sprintf("%v", r))
					bz = nil
					err = fmt.Errorf("precompile execution failed: %v", r)
				}
			}
		}()
		return action(ctx)
	})
}
