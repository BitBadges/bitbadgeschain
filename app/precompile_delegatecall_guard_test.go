package app

import (
	"encoding/hex"
	"fmt"
	"math/big"
	"testing"

	sdk "github.com/cosmos/cosmos-sdk/types"
	evmtypes "github.com/cosmos/evm/x/vm/types"
	"github.com/cosmos/gogoproto/proto"
	ethcommon "github.com/ethereum/go-ethereum/common"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	ethcrypto "github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	gammprecompile "github.com/bitbadges/bitbadgeschain/x/gamm/precompile"
	sendmanagerprecompile "github.com/bitbadges/bitbadgeschain/x/sendmanager/precompile"
	tokenizationprecompile "github.com/bitbadges/bitbadgeschain/x/tokenization/precompile"
)

// buildPrecompileProxyInitCode assembles minimal EVM initcode for a proxy
// contract that forwards calldata to a 2-byte precompile address using either
// DELEGATECALL (opcode 0xf4) or CALLCODE (opcode 0xf2) and propagates revert
// or return data.
func buildPrecompileProxyInitCode(targetAddr ethcommon.Address, useCallCode bool) []byte {
	addrBytes := targetAddr.Bytes()
	hi, lo := addrBytes[18], addrBytes[19]

	var runtime []byte
	if !useCallCode {
		// DELEGATECALL proxy runtime (36 bytes = 0x24):
		//   00: CALLDATASIZE, PUSH1 0, PUSH1 0, CALLDATACOPY
		//   06: PUSH1 0, PUSH1 0, CALLDATASIZE, PUSH1 0, PUSH2 addr, GAS, DELEGATECALL
		//   12: RETURNDATASIZE, PUSH1 0, PUSH1 0, RETURNDATACOPY
		//   18: PUSH1 0x1f, JUMPI
		//   1b: RETURNDATASIZE, PUSH1 0, REVERT
		//   1f: JUMPDEST, RETURNDATASIZE, PUSH1 0, RETURN
		runtime = []byte{
			0x36, 0x60, 0x00, 0x60, 0x00, 0x37,
			0x60, 0x00, 0x60, 0x00, 0x36, 0x60, 0x00, 0x61, hi, lo, 0x5a, 0xf4,
			0x3d, 0x60, 0x00, 0x60, 0x00, 0x3e,
			0x60, 0x1f, 0x57,
			0x3d, 0x60, 0x00, 0xfd,
			0x5b, 0x3d, 0x60, 0x00, 0xf3,
		}
	} else {
		// CALLCODE proxy runtime (38 bytes = 0x26):
		//   00: CALLDATASIZE, PUSH1 0, PUSH1 0, CALLDATACOPY
		//   06: PUSH1 0, PUSH1 0, CALLDATASIZE, PUSH1 0, PUSH1 0 (value), PUSH2 addr, GAS, CALLCODE
		//   14: RETURNDATASIZE, PUSH1 0, PUSH1 0, RETURNDATACOPY
		//   1a: PUSH1 0x21, JUMPI
		//   1d: RETURNDATASIZE, PUSH1 0, REVERT
		//   21: JUMPDEST, RETURNDATASIZE, PUSH1 0, RETURN
		runtime = []byte{
			0x36, 0x60, 0x00, 0x60, 0x00, 0x37,
			0x60, 0x00, 0x60, 0x00, 0x36, 0x60, 0x00, 0x60, 0x00, 0x61, hi, lo, 0x5a, 0xf2,
			0x3d, 0x60, 0x00, 0x60, 0x00, 0x3e,
			0x60, 0x21, 0x57,
			0x3d, 0x60, 0x00, 0xfd,
			0x5b, 0x3d, 0x60, 0x00, 0xf3,
		}
	}

	n := byte(len(runtime))
	deploy := []byte{0x60, n, 0x60, 0x0c, 0x60, 0x00, 0x39, 0x60, n, 0x60, 0x00, 0xf3}
	return append(deploy, runtime...)
}

// TestCustomPrecompilesRejectDelegateCallAndCallCode verifies that
// state-changing methods across all three custom precompiles (0x1001
// tokenization, 0x1002 gamm, 0x1003 sendmanager) reject both DELEGATECALL and
// CALLCODE invocations in the EVM, while read-only query methods continue to
// work.
func TestCustomPrecompilesRejectDelegateCallAndCallCode(t *testing.T) {
	require.NoError(t, tokenizationprecompile.GetABILoadError())
	require.NoError(t, gammprecompile.GetABILoadError())
	require.NoError(t, sendmanagerprecompile.GetABILoadError())

	tokenizationTxCalldata, err := tokenizationprecompile.ABI.Pack(tokenizationprecompile.TransferTokensMethod, `{}`)
	require.NoError(t, err)
	tokenizationQueryCalldata, err := tokenizationprecompile.ABI.Pack(tokenizationprecompile.RangeContainsMethod, big.NewInt(1), big.NewInt(10), big.NewInt(5))
	require.NoError(t, err)
	gammTxCalldata, err := gammprecompile.ABI.Pack(gammprecompile.SwapExactAmountInMethod, `{}`)
	require.NoError(t, err)
	sendManagerTxCalldata, err := sendmanagerprecompile.ABI.Pack(sendmanagerprecompile.SendMethod, `{"to_address":"","amount":[]}`)
	require.NoError(t, err)

	bbApp := Setup(false)
	ctx := bbApp.NewContext(false)
	key, from := newFundedEVMAccount(t, bbApp, ctx)
	require.NoError(t, bbApp.EnableAllPrecompiles(ctx))

	signer := ethtypes.NewEIP155Signer(evmChainID(t))
	height := int64(1)

	targets := []struct {
		name          string
		addr          ethcommon.Address
		txCalldata    []byte
		queryCalldata []byte
	}{
		{
			name:          "tokenization_0x1001",
			addr:          ethcommon.HexToAddress(tokenizationprecompile.TokenizationPrecompileAddress),
			txCalldata:    tokenizationTxCalldata,
			queryCalldata: tokenizationQueryCalldata,
		},
		{
			name:       "gamm_0x1002",
			addr:       ethcommon.HexToAddress(gammprecompile.GammPrecompileAddress),
			txCalldata: gammTxCalldata,
		},
		{
			name:       "sendmanager_0x1003",
			addr:       ethcommon.HexToAddress(sendmanagerprecompile.SendManagerPrecompileAddress),
			txCalldata: sendManagerTxCalldata,
		},
	}

	for _, target := range targets {
		for _, mode := range []struct {
			name        string
			useCallCode bool
		}{
			{name: "delegatecall", useCallCode: false},
			{name: "callcode", useCallCode: true},
		} {
			t.Run(fmt.Sprintf("%s_%s", target.name, mode.name), func(t *testing.T) {
				deployNonce := nonceOf(t, bbApp, from)
				initCode := buildPrecompileProxyInitCode(target.addr, mode.useCallCode)
				deployTx, err := ethtypes.SignTx(
					ethtypes.NewContractCreation(deployNonce, big.NewInt(0), 500_000, testGasPrice, initCode),
					signer,
					key,
				)
				require.NoError(t, err)
				deployRes := deliverBlock(t, bbApp, height, from, deployTx)
				height++
				require.Equal(t, uint32(0), deployRes[0].Code, "proxy deploy failed: %s", deployRes[0].Log)

				proxyAddr := ethcrypto.CreateAddress(from, deployNonce)

				// State-changing call through proxy must revert.
				callTx, err := ethtypes.SignTx(
					ethtypes.NewTransaction(nonceOf(t, bbApp, from), proxyAddr, big.NewInt(0), 500_000, testGasPrice, target.txCalldata),
					signer,
					key,
				)
				require.NoError(t, err)
				callRes := deliverBlock(t, bbApp, height, from, callTx)
				height++

				var txMsgData sdk.TxMsgData
				require.NoError(t, proto.Unmarshal(callRes[0].Data, &txMsgData))
				require.Len(t, txMsgData.MsgResponses, 1)
				var evmResp evmtypes.MsgEthereumTxResponse
				require.NoError(t, proto.Unmarshal(txMsgData.MsgResponses[0].Value, &evmResp))
				require.NotEmpty(t, evmResp.VmError,
					"%s via %s must revert (ret=%s)", target.name, mode.name, hex.EncodeToString(evmResp.Ret))

				// Read-only query through proxy continues to succeed when applicable.
				if len(target.queryCalldata) > 0 {
					qTx, err := ethtypes.SignTx(
						ethtypes.NewTransaction(nonceOf(t, bbApp, from), proxyAddr, big.NewInt(0), 500_000, testGasPrice, target.queryCalldata),
						signer,
						key,
					)
					require.NoError(t, err)
					qRes := deliverBlock(t, bbApp, height, from, qTx)
					height++

					var qMsgData sdk.TxMsgData
					require.NoError(t, proto.Unmarshal(qRes[0].Data, &qMsgData))
					require.Len(t, qMsgData.MsgResponses, 1)
					var qEvmResp evmtypes.MsgEthereumTxResponse
					require.NoError(t, proto.Unmarshal(qMsgData.MsgResponses[0].Value, &qEvmResp))
					require.Empty(t, qEvmResp.VmError, "read-only query via %s should succeed: %s", mode.name, qEvmResp.VmError)
					require.NotEmpty(t, qEvmResp.Ret)
				}
			})
		}
	}
}
