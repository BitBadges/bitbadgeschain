package app

import (
	"math/big"
	"testing"

	sdk "github.com/cosmos/cosmos-sdk/types"
	evmtypes "github.com/cosmos/evm/x/vm/types"
	"github.com/cosmos/gogoproto/proto"
	ethcommon "github.com/ethereum/go-ethereum/common"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/stretchr/testify/require"

	gammprecompile "github.com/bitbadges/bitbadgeschain/x/gamm/precompile"
	sendmanagerprecompile "github.com/bitbadges/bitbadgeschain/x/sendmanager/precompile"
	tokenizationprecompile "github.com/bitbadges/bitbadgeschain/x/tokenization/precompile"
)

// TestCustomPrecompilesRejectNonZeroMsgValue verifies CHAIN-H2:
// calling any custom BitBadges precompile (0x1001 tokenization, 0x1002 gamm,
// 0x1003 sendmanager) with msg.value > 0 reverts in the EVM and leaves the
// precompile's balance at zero.
func TestCustomPrecompilesRejectNonZeroMsgValue(t *testing.T) {
	require.NoError(t, tokenizationprecompile.GetABILoadError())
	require.NoError(t, gammprecompile.GetABILoadError())
	require.NoError(t, sendmanagerprecompile.GetABILoadError())

	tokenizationCalldata, err := tokenizationprecompile.ABI.Pack("rangeContains", big.NewInt(1), big.NewInt(10), big.NewInt(5))
	require.NoError(t, err)

	gammCalldata, err := gammprecompile.ABI.Pack(gammprecompile.GetNumPoolsMethod, `{}`)
	require.NoError(t, err)

	sendManagerCalldata, err := sendmanagerprecompile.ABI.Pack(sendmanagerprecompile.SendMethod, `{"to_address":"","amount":[]}`)
	require.NoError(t, err)

	cases := []struct {
		name     string
		addr     ethcommon.Address
		calldata []byte
	}{
		{
			name:     "tokenization 0x1001",
			addr:     ethcommon.HexToAddress(tokenizationprecompile.TokenizationPrecompileAddress),
			calldata: tokenizationCalldata,
		},
		{
			name:     "gamm 0x1002",
			addr:     ethcommon.HexToAddress(gammprecompile.GammPrecompileAddress),
			calldata: gammCalldata,
		},
		{
			name:     "sendmanager 0x1003",
			addr:     ethcommon.HexToAddress(sendmanagerprecompile.SendManagerPrecompileAddress),
			calldata: sendManagerCalldata,
		},
		{
			name:     "tokenization 0x1001 empty calldata",
			addr:     ethcommon.HexToAddress(tokenizationprecompile.TokenizationPrecompileAddress),
			calldata: []byte{},
		},
		{
			name:     "tokenization 0x1001 short calldata",
			addr:     ethcommon.HexToAddress(tokenizationprecompile.TokenizationPrecompileAddress),
			calldata: []byte{0xde, 0xad},
		},
		{
			name:     "tokenization 0x1001 unknown selector",
			addr:     ethcommon.HexToAddress(tokenizationprecompile.TokenizationPrecompileAddress),
			calldata: []byte{0xde, 0xad, 0xbe, 0xef},
		},
		{
			name:     "gamm 0x1002 empty calldata",
			addr:     ethcommon.HexToAddress(gammprecompile.GammPrecompileAddress),
			calldata: []byte{},
		},
		{
			name:     "gamm 0x1002 short calldata",
			addr:     ethcommon.HexToAddress(gammprecompile.GammPrecompileAddress),
			calldata: []byte{0xde, 0xad},
		},
		{
			name:     "gamm 0x1002 unknown selector",
			addr:     ethcommon.HexToAddress(gammprecompile.GammPrecompileAddress),
			calldata: []byte{0xde, 0xad, 0xbe, 0xef},
		},
		{
			name:     "sendmanager 0x1003 empty calldata",
			addr:     ethcommon.HexToAddress(sendmanagerprecompile.SendManagerPrecompileAddress),
			calldata: []byte{},
		},
		{
			name:     "sendmanager 0x1003 short calldata",
			addr:     ethcommon.HexToAddress(sendmanagerprecompile.SendManagerPrecompileAddress),
			calldata: []byte{0xde, 0xad},
		},
		{
			name:     "sendmanager 0x1003 unknown selector",
			addr:     ethcommon.HexToAddress(sendmanagerprecompile.SendManagerPrecompileAddress),
			calldata: []byte{0xde, 0xad, 0xbe, 0xef},
		},
	}

	app := Setup(false)
	ctx := app.NewContext(false)
	key, from := newFundedEVMAccount(t, app, ctx)
	require.NoError(t, app.EnableAllPrecompiles(ctx))

	extDenom := evmtypes.GetEVMCoinExtendedDenom()
	nonZeroValue := new(big.Int).Mul(big.NewInt(10), ubadgeToWeiFactor)

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tx, err := ethtypes.SignTx(
				ethtypes.NewTransaction(nonceOf(t, app, from), tc.addr, nonZeroValue, 300_000, testGasPrice, tc.calldata),
				ethtypes.NewEIP155Signer(evmChainID(t)),
				key,
			)
			require.NoError(t, err)

			results := deliverBlock(t, app, int64(i+1), from, tx)
			require.Len(t, results, 1)

			var txMsgData sdk.TxMsgData
			require.NoError(t, proto.Unmarshal(results[0].Data, &txMsgData))
			require.Len(t, txMsgData.MsgResponses, 1)

			var evmResp evmtypes.MsgEthereumTxResponse
			require.NoError(t, proto.Unmarshal(txMsgData.MsgResponses[0].Value, &evmResp))
			require.NotEmpty(t, evmResp.VmError, "call to %s with msg.value > 0 must revert", tc.name)
			require.Contains(t, evmResp.VmError, "non-payable", "revert reason for %s must indicate non-payable", tc.name)

			checkCtx := app.NewContext(true)
			precompileBal := app.PreciseBankKeeper.GetBalance(checkCtx, sdk.AccAddress(tc.addr.Bytes()), extDenom)
			require.True(t, precompileBal.Amount.IsZero(),
				"precompile %s balance must remain zero after reverted value call, got %s", tc.name, precompileBal.String())
		})
	}
}
