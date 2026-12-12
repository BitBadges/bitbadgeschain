package app

import (
	"encoding/hex"
	"fmt"
	"math/big"
	"testing"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	evmtypes "github.com/cosmos/evm/x/vm/types"
	"github.com/cosmos/gogoproto/proto"
	ethcommon "github.com/ethereum/go-ethereum/common"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	sendmanagerprecompile "github.com/bitbadges/bitbadgeschain/x/sendmanager/precompile"
)

// TestSendManagerPrecompileSendPersistsAfterCommit moves bank coins through
// the sendmanager precompile inside a signed EVM transaction and checks the
// balances after the block is committed.
//
// At commit x/vm writes every dirty StateDB account's balance back to the
// bank. A plain call leaves the sender's object clean, but as soon as the same
// transaction also moves EVM value (via a payable contract forwarding a 0-value
// call to the non-payable 0x1003 precompile) the StateDB objects are dirty and
// their StateDB balances win. A bank send performed by a precompile therefore
// has to be mirrored into the StateDB, or the commit hands the sender its coins
// back.
func TestSendManagerPrecompileSendPersistsAfterCommit(t *testing.T) {
	t.Run("value=0", func(t *testing.T) {
		app := Setup(false)
		ctx := app.NewContext(false)
		require.NoError(t, app.EnableAllPrecompiles(ctx))

		denom := evmtypes.GetEVMCoinDenom()
		key, from := newFundedEVMAccount(t, app, ctx)
		to := newEVMAddress(t)
		fromAcc := sdk.AccAddress(from.Bytes())
		toAcc := sdk.AccAddress(to.Bytes())
		fromBefore := app.BankKeeper.GetBalance(ctx, fromAcc, denom).Amount

		const amount = int64(1_000)
		msgJSON := fmt.Sprintf(`{"to_address":%q,"amount":[{"denom":%q,"amount":"%d"}]}`, to.Hex(), denom, amount)
		input, err := sendmanagerprecompile.ABI.Pack(sendmanagerprecompile.SendMethod, msgJSON)
		require.NoError(t, err)

		precompileAddr := ethcommon.HexToAddress(sendmanagerprecompile.SendManagerPrecompileAddress)
		nonce := nonceOf(t, app, from)
		tx, err := ethtypes.SignTx(
			ethtypes.NewTransaction(nonce, precompileAddr, big.NewInt(0), maxTestGasLimit, testGasPrice, input),
			ethtypes.NewEIP155Signer(evmChainID(t)),
			key,
		)
		require.NoError(t, err)

		res := deliverBlock(t, app, 1, from, tx)
		require.Equal(t, uint32(0), res[0].Code, "tx failed: %s", res[0].Log)
		_ = ethLogs(t, res[0])

		ctx = app.NewContext(true)
		feeUnits := new(big.Int).Div(new(big.Int).Mul(testGasPrice, big.NewInt(res[0].GasUsed)), ubadgeToWeiFactor)

		wantFrom := fromBefore.Sub(sdkmath.NewInt(amount)).Sub(sdkmath.NewIntFromBigInt(feeUnits))
		require.Equal(t, wantFrom.String(), app.BankKeeper.GetBalance(ctx, fromAcc, denom).Amount.String(),
			"sender must be poorer by exactly the sent amount and the fee after commit")
		require.Equal(t, sdkmath.NewInt(amount).String(), app.BankKeeper.GetBalance(ctx, toAcc, denom).Amount.String(),
			"recipient must hold exactly the sent amount after commit")

		// The EVM's view agrees with x/bank on both sides.
		wantToWei := new(big.Int).Mul(big.NewInt(amount), ubadgeToWeiFactor)
		evmRes, err := app.EVMKeeper.Balance(ctx, &evmtypes.QueryBalanceRequest{Address: to.Hex()})
		require.NoError(t, err)
		require.Equal(t, wantToWei.String(), evmRes.Balance)

		wantFromWei := new(big.Int).Mul(wantFrom.BigInt(), ubadgeToWeiFactor)
		evmRes, err = app.EVMKeeper.Balance(ctx, &evmtypes.QueryBalanceRequest{Address: from.Hex()})
		require.NoError(t, err)
		require.Equal(t, wantFromWei.String(), evmRes.Balance)
	})

	t.Run("payable_relay_value=1", func(t *testing.T) {
		// A payable relay contract accepts msg.value=1 (dirtying both sender and
		// contract StateDB balances) and forwards a 0-value CALL to 0x1003.
		app := Setup(false)
		ctx := app.NewContext(false)
		require.NoError(t, app.EnableAllPrecompiles(ctx))

		denom := evmtypes.GetEVMCoinDenom()
		key, from := newFundedEVMAccount(t, app, ctx)
		to := newEVMAddress(t)
		toAcc := sdk.AccAddress(to.Bytes())

		// Runtime (31 bytes): CALLDATACOPY(0, 0, calldatasize), CALL(gas, 0x1003, 0, 0, calldatasize, 0, 0), revert if 0.
		initCode, err := hex.DecodeString("601f600c600039601f6000f33660006000376000600036600060006110035af115601957005b60006000fd")
		require.NoError(t, err)

		deployNonce := nonceOf(t, app, from)
		deployTx, err := ethtypes.SignTx(
			ethtypes.NewContractCreation(deployNonce, big.NewInt(0), maxTestGasLimit, testGasPrice, initCode),
			ethtypes.NewEIP155Signer(evmChainID(t)),
			key,
		)
		require.NoError(t, err)
		res := deliverBlock(t, app, 1, from, deployTx)
		require.Equal(t, uint32(0), res[0].Code, "deploy failed: %s", res[0].Log)
		_ = ethLogs(t, res[0])

		contractAddr := crypto.CreateAddress(from, deployNonce)
		contractAcc := sdk.AccAddress(contractAddr.Bytes())

		const amount = int64(1_000)
		const valueUnits = int64(1)

		msgJSON := fmt.Sprintf(`{"to_address":%q,"amount":[{"denom":%q,"amount":"%d"}]}`, to.Hex(), denom, amount)
		input, err := sendmanagerprecompile.ABI.Pack(sendmanagerprecompile.SendMethod, msgJSON)
		require.NoError(t, err)

		fromAcc := sdk.AccAddress(from.Bytes())
		fromBefore := app.BankKeeper.GetBalance(app.NewContext(true), fromAcc, denom).Amount

		// Send (amount + valueUnits) as msg.value to the payable relay contract; it forwards 0-value CALL to 0x1003
		// to transfer `amount` from contractAddr to `to`, leaving `valueUnits` in contractAddr.
		totalSentValue := amount + valueUnits
		callTx, err := ethtypes.SignTx(
			ethtypes.NewTransaction(nonceOf(t, app, from), contractAddr, new(big.Int).Mul(big.NewInt(totalSentValue), ubadgeToWeiFactor), maxTestGasLimit, testGasPrice, input),
			ethtypes.NewEIP155Signer(evmChainID(t)),
			key,
		)
		require.NoError(t, err)

		res = deliverBlock(t, app, 2, from, callTx)
		require.Equal(t, uint32(0), res[0].Code, "relay tx failed: %s", res[0].Log)
		_ = ethLogs(t, res[0])

		ctx = app.NewContext(true)
		feeUnits := new(big.Int).Div(new(big.Int).Mul(testGasPrice, big.NewInt(res[0].GasUsed)), ubadgeToWeiFactor)

		wantFrom := fromBefore.Sub(sdkmath.NewInt(totalSentValue)).Sub(sdkmath.NewIntFromBigInt(feeUnits))
		require.Equal(t, wantFrom.String(), app.BankKeeper.GetBalance(ctx, fromAcc, denom).Amount.String(),
			"sender must be poorer by sent value + fee after commit")
		require.Equal(t, sdkmath.NewInt(valueUnits).String(), app.BankKeeper.GetBalance(ctx, contractAcc, denom).Amount.String(),
			"relay contract must retain exactly valueUnits after forwarding amount via 0x1003")
		require.Equal(t, sdkmath.NewInt(amount).String(), app.BankKeeper.GetBalance(ctx, toAcc, denom).Amount.String(),
			"recipient must hold exactly the sent amount after commit")
	})

	t.Run("direct_value=1_rejected_non_payable", func(t *testing.T) {
		app := Setup(false)
		ctx := app.NewContext(false)
		require.NoError(t, app.EnableAllPrecompiles(ctx))

		denom := evmtypes.GetEVMCoinDenom()
		key, from := newFundedEVMAccount(t, app, ctx)
		to := newEVMAddress(t)
		toAcc := sdk.AccAddress(to.Bytes())

		const amount = int64(1_000)
		msgJSON := fmt.Sprintf(`{"to_address":%q,"amount":[{"denom":%q,"amount":"%d"}]}`, to.Hex(), denom, amount)
		input, err := sendmanagerprecompile.ABI.Pack(sendmanagerprecompile.SendMethod, msgJSON)
		require.NoError(t, err)

		precompileAddr := ethcommon.HexToAddress(sendmanagerprecompile.SendManagerPrecompileAddress)
		tx, err := ethtypes.SignTx(
			ethtypes.NewTransaction(nonceOf(t, app, from), precompileAddr, new(big.Int).Mul(big.NewInt(1), ubadgeToWeiFactor), maxTestGasLimit, testGasPrice, input),
			ethtypes.NewEIP155Signer(evmChainID(t)),
			key,
		)
		require.NoError(t, err)

		res := deliverBlock(t, app, 1, from, tx)
		var txMsgData sdk.TxMsgData
		require.NoError(t, proto.Unmarshal(res[0].Data, &txMsgData))
		var evmResp evmtypes.MsgEthereumTxResponse
		require.NoError(t, proto.Unmarshal(txMsgData.MsgResponses[0].Value, &evmResp))
		require.Contains(t, evmResp.VmError, "non-payable")
		require.True(t, app.BankKeeper.GetBalance(app.NewContext(true), toAcc, denom).Amount.IsZero())
	})
}
