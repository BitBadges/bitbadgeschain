package evmcompat

import (
	"errors"
	"fmt"

	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	cmn "github.com/cosmos/evm/precompiles/common"
	"github.com/ethereum/go-ethereum/core/vm"
)

var errPrecompileExecutionFailed = errors.New("precompile execution failed")

// RunNativeAction delegates to cosmos/evm's RunNativeAction with a shared
// panic-to-revert boundary. Out-of-gas panics propagate to cosmos/evm's gas
// handler, while unexpected non-OOG panics are converted into a fixed
// deterministic error so cosmos/evm bills consumed gas and returns a clean,
// consensus-deterministic EVM revert.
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
					if logger := ctx.Logger(); logger != nil {
						logger.Error("precompile native action recovered panic", "panic", fmt.Sprintf("%v", r))
					}
					bz = nil
					err = errPrecompileExecutionFailed
				}
			}
		}()
		return action(ctx)
	})
}
