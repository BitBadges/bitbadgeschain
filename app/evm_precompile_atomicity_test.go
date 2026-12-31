package app

import (
	"crypto/ecdsa"
	"encoding/binary"
	"fmt"
	"math"
	"math/big"
	"testing"

	abci "github.com/cometbft/cometbft/abci/types"
	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	precisebanktypes "github.com/bitbadges/bitbadgeschain/x/evmbank/types"
	evmtypes "github.com/cosmos/evm/x/vm/types"
	"github.com/cosmos/gogoproto/proto"
	ethcommon "github.com/ethereum/go-ethereum/common"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	ethcrypto "github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	appparams "github.com/bitbadges/bitbadgeschain/app/params"
	sendmanagerprecompile "github.com/bitbadges/bitbadgeschain/x/sendmanager/precompile"
	tokenizationkeeper "github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	tokenizationprecompile "github.com/bitbadges/bitbadgeschain/x/tokenization/precompile"
	tokenizationtypes "github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

// wrapRuntimeAsInitCode wraps EVM runtime bytecode in a 14-byte deployment
// constructor (CODECOPY + RETURN) with no Solidity compiler dependency.
func wrapRuntimeAsInitCode(runtime []byte) []byte {
	n := len(runtime)
	init := make([]byte, 0, 14+n)
	init = append(init,
		0x61, byte(n>>8), byte(n), // PUSH2 runtimeLen
		0x60, 0x0e, // PUSH1 14 (offset of runtime in initcode)
		0x60, 0x00, // PUSH1 0 (memory destOffset)
		0x39,                      // CODECOPY
		0x61, byte(n>>8), byte(n), // PUSH2 runtimeLen
		0x60, 0x00, // PUSH1 0
		0xf3, // RETURN
	)
	init = append(init, runtime...)
	return init
}

// buildCallThenRevertInitCode builds a contract whose runtime forwards all
// calldata via CALL to target, stores the CALL boolean result (1 or 0) as a
// 32-byte word at memory[0..31], and unconditionally REVERTs with those 32 bytes.
// Observing revert data == 0x...01 proves the inner precompile call SUCCEEDED
// and mutated state before the outer frame reverted.
func buildCallThenRevertInitCode(target ethcommon.Address) []byte {
	runtime := make([]byte, 0, 48)
	runtime = append(runtime,
		0x36,       // CALLDATASIZE
		0x60, 0x00, // PUSH1 0
		0x60, 0x00, // PUSH1 0
		0x37,       // CALLDATACOPY(0, 0, calldatasize)
		0x60, 0x00, // PUSH1 0 (retSize)
		0x60, 0x00, // PUSH1 0 (retOffset)
		0x36,       // CALLDATASIZE (argsSize)
		0x60, 0x00, // PUSH1 0 (argsOffset)
		0x60, 0x00, // PUSH1 0 (value)
		0x73, // PUSH20 target
	)
	runtime = append(runtime, target.Bytes()...)
	runtime = append(runtime,
		0x5a,       // GAS
		0xf1,       // CALL -> [ok]
		0x60, 0x00, // PUSH1 0
		0x52,       // MSTORE(0, ok)
		0x60, 0x20, // PUSH1 32
		0x60, 0x00, // PUSH1 0
		0xfd, // REVERT(0, 32)
	)
	return wrapRuntimeAsInitCode(runtime)
}

type subcallSpec struct {
	target ethcommon.Address
	offset uint16
	length uint16
}

// buildTryCatchOrchestratorInitCode builds a contract that executes a sequence
// of CALLs against slices of its calldata (mirroring Solidity try/catch),
// persists each subcall's success flag (0 or 1) in EVM storage slot i, writes
// sentinel 0xCAFE to slot 0xFF, and returns successfully.
func buildTryCatchOrchestratorInitCode(calls []subcallSpec) []byte {
	var runtime []byte
	for i, c := range calls {
		var lenBuf, offBuf [2]byte
		binary.BigEndian.PutUint16(lenBuf[:], c.length)
		binary.BigEndian.PutUint16(offBuf[:], c.offset)

		// Copy calldata[offset : offset+length] -> mem[0..length]
		runtime = append(runtime,
			0x61, lenBuf[0], lenBuf[1], // PUSH2 length
			0x61, offBuf[0], offBuf[1], // PUSH2 offset
			0x60, 0x00, // PUSH1 0
			0x37, // CALLDATACOPY
			// CALL(gas=GAS, addr=target, value=0, argsOffset=0, argsSize=length, retOffset=0, retSize=0)
			0x60, 0x00, // retSize
			0x60, 0x00, // retOffset
			0x61, lenBuf[0], lenBuf[1], // argsSize
			0x60, 0x00, // argsOffset
			0x60, 0x00, // value
			0x73, // PUSH20 target
		)
		runtime = append(runtime, c.target.Bytes()...)
		runtime = append(runtime,
			0x5a,          // GAS
			0xf1,          // CALL -> [ok]
			0x60, byte(i), // PUSH1 slot(i)
			0x55, // SSTORE(i, ok)
		)
	}
	// Sentinel SSTORE(0xFF, 0xCAFE) + RETURN(1)
	runtime = append(runtime,
		0x61, 0xca, 0xfe, // PUSH2 0xCAFE
		0x60, 0xff, // PUSH1 0xFF
		0x55,       // SSTORE
		0x60, 0x01, // PUSH1 1
		0x60, 0x00, // PUSH1 0
		0x52,       // MSTORE(0, 1)
		0x60, 0x20, // PUSH1 32
		0x60, 0x00, // PUSH1 0
		0xf3, // RETURN(0, 32)
	)
	return wrapRuntimeAsInitCode(runtime)
}

func deployContractViaBlock(t *testing.T, bbApp *App, key *ecdsa.PrivateKey, from ethcommon.Address, height int64, initCode []byte) ethcommon.Address {
	t.Helper()
	nonce := nonceOf(t, bbApp, from)
	tx, err := ethtypes.SignTx(
		ethtypes.NewContractCreation(nonce, big.NewInt(0), maxTestGasLimit, testGasPrice, initCode),
		ethtypes.NewEIP155Signer(evmChainID(t)),
		key,
	)
	require.NoError(t, err)
	res := deliverBlock(t, bbApp, height, from, tx)
	require.Equal(t, uint32(0), res[0].Code, "contract deploy failed: %s", res[0].Log)
	evmResp := extractEthereumTxResponse(t, res[0])
	require.Empty(t, evmResp.VmError, "contract deploy reverted: %s", evmResp.VmError)
	return ethcrypto.CreateAddress(from, nonce)
}

func extractEthereumTxResponse(t *testing.T, res *abci.ExecTxResult) *evmtypes.MsgEthereumTxResponse {
	t.Helper()
	require.Equal(t, uint32(0), res.Code, "cosmos tx failed: %s", res.Log)
	var txMsgData sdk.TxMsgData
	require.NoError(t, proto.Unmarshal(res.Data, &txMsgData))
	for _, rsp := range txMsgData.MsgResponses {
		var evmResp evmtypes.MsgEthereumTxResponse
		if rsp.TypeUrl == "/"+proto.MessageName(&evmResp) {
			require.NoError(t, proto.Unmarshal(rsp.Value, &evmResp))
			return &evmResp
		}
	}
	t.Fatalf("no MsgEthereumTxResponse found in tx result")
	return nil
}

func assertEVMParityAndBankConservation(t *testing.T, bbApp *App, ctx sdk.Context, addrs ...ethcommon.Address) {
	t.Helper()
	// 1. Bank supply conservation across every denom.
	sumByDenom := make(map[string]sdkmath.Int)
	bbApp.BankKeeper.IterateAllBalances(ctx, func(_ sdk.AccAddress, coin sdk.Coin) bool {
		require.True(t, coin.Amount.IsPositive())
		if prev, ok := sumByDenom[coin.Denom]; ok {
			sumByDenom[coin.Denom] = prev.Add(coin.Amount)
		} else {
			sumByDenom[coin.Denom] = coin.Amount
		}
		return false
	})
	bbApp.BankKeeper.IterateTotalSupply(ctx, func(coin sdk.Coin) bool {
		sum := sumByDenom[coin.Denom]
		require.True(t, coin.Amount.Equal(sum),
			"bank supply mismatch for %s: GetSupply=%s != sum=%s", coin.Denom, coin.Amount, sum)
		return false
	})

	// 2. PreciseBank reserve solvency (9-decimal ubadge <-> 18-decimal abadge, factor 1e9).
	factor := precisebanktypes.ConversionFactor()
	require.Equal(t, sdkmath.NewInt(1_000_000_000), factor)
	sumFrac := bbApp.PreciseBankKeeper.GetTotalSumFractionalBalances(ctx)
	rem := bbApp.PreciseBankKeeper.GetRemainderAmount(ctx)
	reserveAddr := authtypes.NewModuleAddress(precisebanktypes.ModuleName)
	reserveInt := bbApp.BankKeeper.GetBalance(ctx, reserveAddr, precisebanktypes.IntegerCoinDenom()).Amount
	require.True(t, sumFrac.Add(rem).Equal(reserveInt.Mul(factor)),
		"precisebank reserve insolvent: frac(%s)+rem(%s) != reserve(%s)*1e9", sumFrac, rem, reserveInt)

	// 3. Per-address EVM <-> Cosmos balance parity.
	for _, ethAddr := range addrs {
		acc := sdk.AccAddress(ethAddr.Bytes())
		bankAmt := bbApp.BankKeeper.GetBalance(ctx, acc, appparams.BaseCoinUnit).Amount
		frac := bbApp.PreciseBankKeeper.GetFractionalBalance(ctx, acc)
		expectedWei := bankAmt.Mul(factor).Add(frac)
		evmRes, err := bbApp.EVMKeeper.Balance(ctx, &evmtypes.QueryBalanceRequest{Address: ethAddr.Hex()})
		require.NoError(t, err)
		require.Equal(t, expectedWei.String(), evmRes.Balance,
			"EVM/Cosmos parity mismatch for %s: evm=%s != expected=%s", ethAddr.Hex(), evmRes.Balance, expectedWei)
	}
}

func fundAccountUbadge(t *testing.T, bbApp *App, ctx sdk.Context, addr ethcommon.Address, amount int64) {
	t.Helper()
	coins := sdk.NewCoins(sdk.NewInt64Coin(appparams.BaseCoinUnit, amount))
	require.NoError(t, bbApp.BankKeeper.MintCoins(ctx, "mint", coins))
	require.NoError(t, bbApp.BankKeeper.SendCoinsFromModuleToAccount(ctx, "mint", sdk.AccAddress(addr.Bytes()), coins))
}

func createCollectionManagedBy(t *testing.T, bbApp *App, ctx sdk.Context, manager ethcommon.Address, initialCustomData string) sdkmath.Uint {
	t.Helper()
	managerBech32 := sdk.AccAddress(manager.Bytes()).String()
	tokSrv := tokenizationkeeper.NewMsgServerImpl(bbApp.TokenizationKeeper)
	resp, err := tokSrv.UniversalUpdateCollection(ctx, &tokenizationtypes.MsgUniversalUpdateCollection{
		Creator:             managerBech32,
		CollectionId:        sdkmath.ZeroUint(),
		UpdateValidTokenIds: true,
		ValidTokenIds: []*tokenizationtypes.UintRange{
			{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)},
		},
		UpdateManager: true,
		Manager:       managerBech32,
		UpdateCollectionPermissions: true,
		CollectionPermissions:       &tokenizationtypes.CollectionPermissions{},
		UpdateCollectionMetadata:    true,
		CollectionMetadata:          &tokenizationtypes.CollectionMetadata{Uri: "ipfs://atomicity-test"},
		UpdateCustomData:            true,
		CustomData:                  initialCustomData,
		DefaultBalances: &tokenizationtypes.UserBalanceStore{
			Balances:                                  []*tokenizationtypes.Balance{},
			AutoApproveSelfInitiatedOutgoingTransfers: true,
			AutoApproveSelfInitiatedIncomingTransfers: true,
			AutoApproveAllIncomingTransfers:           true,
		},
		UpdateCollectionApprovals: true,
		CollectionApprovals: []*tokenizationtypes.CollectionApproval{
			{
				ApprovalId:        "mint-all",
				FromListId:        tokenizationtypes.MintAddress,
				ToListId:          "All",
				InitiatedByListId: managerBech32,
				TransferTimes:     []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}},
				TokenIds:          []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
				OwnershipTimes:    []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}},
				ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					OverridesToIncomingApprovals:   true,
				},
			},
		},
	})
	require.NoError(t, err)
	return resp.CollectionId
}

// TestCrossModuleEVMPrecompileRevertAtomicityViaFinalizeBlock drives real,
// signed Ethereum transactions through app.FinalizeBlock + app.Commit() to
// verify cross-module KV/bank rollback atomicity across EVM precompiles:
//
//  (a) Outer EVM call reverts AFTER a stateful sendmanager or tokenization
//      precompile call succeeds: ZERO Cosmos bank or tokenization KV mutations
//      survive commit, gas is cleanly charged, and EVM<->Cosmos parity holds.
//  (b) Outer EVM call catches inner failing/reverting precompile subcalls
//      (try/catch semantics) while succeeding overall: reverted subcall bank
//      mutations roll back completely while outer bank, tokenization, and EVM
//      storage writes commit atomically.
func TestCrossModuleEVMPrecompileRevertAtomicityViaFinalizeBlock(t *testing.T) {
	t.Run("outer_revert_rolls_back_sendmanager_and_tokenization_precompile_writes", func(t *testing.T) {
		bbApp := Setup(false)
		ctx := bbApp.NewContext(false)
		require.NoError(t, bbApp.EnableAllPrecompiles(ctx))

		key, eoa := newFundedEVMAccount(t, bbApp, ctx)
		recipient := newEVMAddress(t)
		sendPrecompileAddr := ethcommon.HexToAddress(sendmanagerprecompile.SendManagerPrecompileAddress)
		tokPrecompileAddr := ethcommon.HexToAddress(tokenizationprecompile.TokenizationPrecompileAddress)

		// Predict deterministic CREATE addresses for nonces 0 and 1 before block 1
		// so all setup funding and collection creation live cleanly in initial state.
		predictedSendReverter := ethcrypto.CreateAddress(eoa, 0)
		predictedTokReverter := ethcrypto.CreateAddress(eoa, 1)
		fundAccountUbadge(t, bbApp, ctx, predictedSendReverter, 10_000)
		collID := createCollectionManagedBy(t, bbApp, ctx, predictedTokReverter, "initial-immutable-custom-data")

		// Deploy CallThenRevert contracts targeting sendmanager (block 1) and tokenization (block 2).
		sendReverter := deployContractViaBlock(t, bbApp, key, eoa, bbApp.LastBlockHeight()+1, buildCallThenRevertInitCode(sendPrecompileAddr))
		require.Equal(t, predictedSendReverter, sendReverter)
		tokReverter := deployContractViaBlock(t, bbApp, key, eoa, bbApp.LastBlockHeight()+1, buildCallThenRevertInitCode(tokPrecompileAddr))
		require.Equal(t, predictedTokReverter, tokReverter)

		// --- Case (a1): sendmanager precompile succeeds inside CallThenRevert, then outer frame reverts ---
		ctx = bbApp.NewContext(true)
		eoaBefore := bbApp.BankKeeper.GetBalance(ctx, sdk.AccAddress(eoa.Bytes()), appparams.BaseCoinUnit).Amount
		contractBefore := bbApp.BankKeeper.GetBalance(ctx, sdk.AccAddress(sendReverter.Bytes()), appparams.BaseCoinUnit).Amount
		require.Equal(t, sdkmath.NewInt(10_000), contractBefore)

		sendMsgJSON := fmt.Sprintf(`{"to_address":%q,"amount":[{"denom":%q,"amount":"4321"}]}`, recipient.Hex(), appparams.BaseCoinUnit)
		sendInput, err := sendmanagerprecompile.ABI.Pack(sendmanagerprecompile.SendMethod, sendMsgJSON)
		require.NoError(t, err)

		nonce := nonceOf(t, bbApp, eoa)
		txSendRevert, err := ethtypes.SignTx(
			ethtypes.NewTransaction(nonce, sendReverter, big.NewInt(0), maxTestGasLimit, testGasPrice, sendInput),
			ethtypes.NewEIP155Signer(evmChainID(t)),
			key,
		)
		require.NoError(t, err)

		resSend := deliverBlock(t, bbApp, bbApp.LastBlockHeight()+1, eoa, txSendRevert)
		evmRespSend := extractEthereumTxResponse(t, resSend[0])
		require.NotEmpty(t, evmRespSend.VmError, "outer contract must have reverted")
		require.Len(t, evmRespSend.Ret, 32, "revert payload must carry 32-byte precompile CALL result")
		require.Equal(t, byte(1), evmRespSend.Ret[31],
			"inner sendmanager precompile CALL must have returned 1 (success) before outer REVERT")
		require.Positive(t, resSend[0].GasUsed, "gas must be charged on reverted EVM tx")

		// Verify ZERO bank mutations survived, gas was charged cleanly to EOA, and parity holds.
		ctx = bbApp.NewContext(true)
		require.Equal(t, sdkmath.NewInt(10_000),
			bbApp.BankKeeper.GetBalance(ctx, sdk.AccAddress(sendReverter.Bytes()), appparams.BaseCoinUnit).Amount,
			"sendReverter bank balance must be completely restored on outer revert")
		require.True(t,
			bbApp.BankKeeper.GetBalance(ctx, sdk.AccAddress(recipient.Bytes()), appparams.BaseCoinUnit).Amount.IsZero(),
			"recipient must receive 0 ubadge when outer EVM call reverts")
		eoaAfter := bbApp.BankKeeper.GetBalance(ctx, sdk.AccAddress(eoa.Bytes()), appparams.BaseCoinUnit).Amount
		require.True(t, eoaAfter.LT(eoaBefore), "EOA must pay gas for reverted EVM tx")
		require.Equal(t, nonce+1, nonceOf(t, bbApp, eoa), "EOA nonce must increment on reverted EVM tx")
		assertEVMParityAndBankConservation(t, bbApp, ctx, eoa, sendReverter, recipient)

		// --- Case (a2): tokenization precompile succeeds inside CallThenRevert, then outer frame reverts ---
		tokPrecompile := tokenizationprecompile.NewPrecompile(bbApp.TokenizationKeeper, bbApp.PreciseBankKeeper)
		tokMsgJSON := fmt.Sprintf(`{"collectionId":%q,"customData":"SHOULD_BE_ROLLED_BACK"}`, collID.String())
		tokInput, err := tokPrecompile.ABI.Pack("setCustomData", tokMsgJSON)
		require.NoError(t, err)

		nonce = nonceOf(t, bbApp, eoa)
		txTokRevert, err := ethtypes.SignTx(
			ethtypes.NewTransaction(nonce, tokReverter, big.NewInt(0), maxTestGasLimit, testGasPrice, tokInput),
			ethtypes.NewEIP155Signer(evmChainID(t)),
			key,
		)
		require.NoError(t, err)

		resTok := deliverBlock(t, bbApp, bbApp.LastBlockHeight()+1, eoa, txTokRevert)
		evmRespTok := extractEthereumTxResponse(t, resTok[0])
		require.NotEmpty(t, evmRespTok.VmError, "outer tokenization reverter must have reverted")
		require.Len(t, evmRespTok.Ret, 32)
		require.Equal(t, byte(1), evmRespTok.Ret[31],
			"inner tokenization precompile CALL must have returned 1 (success) before outer REVERT")

		// Verify ZERO x/tokenization KV mutations survived commit!
		ctx = bbApp.NewContext(true)
		coll, found := bbApp.TokenizationKeeper.GetCollectionFromStore(ctx, collID)
		require.True(t, found)
		require.Equal(t, "initial-immutable-custom-data", coll.CustomData,
			"x/tokenization CustomData write must be completely rolled back on outer EVM revert")
		assertEVMParityAndBankConservation(t, bbApp, ctx, eoa, tokReverter)
	})

	t.Run("try_catch_subcall_revert_rolls_back_only_inner_while_outer_commits", func(t *testing.T) {
		bbApp := Setup(false)
		ctx := bbApp.NewContext(false)
		require.NoError(t, bbApp.EnableAllPrecompiles(ctx))

		key, eoa := newFundedEVMAccount(t, bbApp, ctx)
		victim := newEVMAddress(t)
		winner := newEVMAddress(t)
		sendPrecompileAddr := ethcommon.HexToAddress(sendmanagerprecompile.SendManagerPrecompileAddress)
		tokPrecompileAddr := ethcommon.HexToAddress(tokenizationprecompile.TokenizationPrecompileAddress)

		// Predict deterministic CREATE addresses for nonces 0 (innerReverter) and 1 (orchestrator)
		// so funding & collection setup happen cleanly before block 1.
		predictedInnerReverter := ethcrypto.CreateAddress(eoa, 0)
		predictedOrch := ethcrypto.CreateAddress(eoa, 1)

		collID := createCollectionManagedBy(t, bbApp, ctx, predictedOrch, "before-try-catch")
		fundAccountUbadge(t, bbApp, ctx, predictedInnerReverter, 5_000)
		fundAccountUbadge(t, bbApp, ctx, predictedOrch, 5_000)

		// Deploy inner reverting contract (block 1) that calls sendmanager precompile and then reverts.
		innerReverter := deployContractViaBlock(t, bbApp, key, eoa, bbApp.LastBlockHeight()+1, buildCallThenRevertInitCode(sendPrecompileAddr))
		require.Equal(t, predictedInnerReverter, innerReverter)

		// Prepare 4 subcall payloads to concatenate into orchestrator calldata:
		//  Subcall 0 -> innerReverter: transfers 500 ubadge from innerReverter -> victim, then reverts! (must return ok=0 and roll back!)
		//  Subcall 1 -> sendmanager precompile directly: attempts to send 999_999_999 ubadge (exceeds balance -> fails, ok=0!)
		//  Subcall 2 -> sendmanager precompile directly: sends 123 ubadge from orchestrator -> winner (succeeds, ok=1!)
		//  Subcall 3 -> tokenization precompile directly: updates collection customData (succeeds, ok=1!)
		pay0JSON := fmt.Sprintf(`{"to_address":%q,"amount":[{"denom":%q,"amount":"500"}]}`, victim.Hex(), appparams.BaseCoinUnit)
		pay0, err := sendmanagerprecompile.ABI.Pack(sendmanagerprecompile.SendMethod, pay0JSON)
		require.NoError(t, err)

		pay1JSON := fmt.Sprintf(`{"to_address":%q,"amount":[{"denom":%q,"amount":"999999999"}]}`, victim.Hex(), appparams.BaseCoinUnit)
		pay1, err := sendmanagerprecompile.ABI.Pack(sendmanagerprecompile.SendMethod, pay1JSON)
		require.NoError(t, err)

		pay2JSON := fmt.Sprintf(`{"to_address":%q,"amount":[{"denom":%q,"amount":"123"}]}`, winner.Hex(), appparams.BaseCoinUnit)
		pay2, err := sendmanagerprecompile.ABI.Pack(sendmanagerprecompile.SendMethod, pay2JSON)
		require.NoError(t, err)

		tokPrecompile := tokenizationprecompile.NewPrecompile(bbApp.TokenizationKeeper, bbApp.PreciseBankKeeper)
		pay3JSON := fmt.Sprintf(`{"collectionId":%q,"customData":"committed-after-caught-revert"}`, collID.String())
		pay3, err := tokPrecompile.ABI.Pack("setCustomData", pay3JSON)
		require.NoError(t, err)

		off0 := uint16(0)
		off1 := off0 + uint16(len(pay0))
		off2 := off1 + uint16(len(pay1))
		off3 := off2 + uint16(len(pay2))
		calldata := make([]byte, 0, int(off3)+len(pay3))
		calldata = append(calldata, pay0...)
		calldata = append(calldata, pay1...)
		calldata = append(calldata, pay2...)
		calldata = append(calldata, pay3...)

		orchInitCode := buildTryCatchOrchestratorInitCode([]subcallSpec{
			{target: innerReverter, offset: off0, length: uint16(len(pay0))},
			{target: sendPrecompileAddr, offset: off1, length: uint16(len(pay1))},
			{target: sendPrecompileAddr, offset: off2, length: uint16(len(pay2))},
			{target: tokPrecompileAddr, offset: off3, length: uint16(len(pay3))},
		})
		orchestrator := deployContractViaBlock(t, bbApp, key, eoa, bbApp.LastBlockHeight()+1, orchInitCode)
		require.Equal(t, predictedOrch, orchestrator)

		// Execute orchestrator in next block with ample gas for all 4 subcalls + storage writes.
		nonce := nonceOf(t, bbApp, eoa)
		txOrch, err := ethtypes.SignTx(
			ethtypes.NewTransaction(nonce, orchestrator, big.NewInt(0), 2_000_000, testGasPrice, calldata),
			ethtypes.NewEIP155Signer(evmChainID(t)),
			key,
		)
		require.NoError(t, err)

		res := deliverBlock(t, bbApp, bbApp.LastBlockHeight()+1, eoa, txOrch)
		evmResp := extractEthereumTxResponse(t, res[0])
		require.Empty(t, evmResp.VmError, "outer try/catch orchestrator must succeed cleanly")

		// Inspect committed state:
		ctx = bbApp.NewContext(true)

		// 1. EVM storage confirms exact subcall outcomes: [0]=0 (caught), [1]=0 (caught), [2]=1 (ok), [3]=1 (ok), [0xFF]=0xCAFE.
		require.Equal(t, ethcommon.BigToHash(big.NewInt(0)), bbApp.EVMKeeper.GetState(ctx, orchestrator, ethcommon.BigToHash(big.NewInt(0))), "subcall 0 (inner reverting send) must have failed and been caught")
		require.Equal(t, ethcommon.BigToHash(big.NewInt(0)), bbApp.EVMKeeper.GetState(ctx, orchestrator, ethcommon.BigToHash(big.NewInt(1))), "subcall 1 (insufficient balance send) must have failed and been caught")
		require.Equal(t, ethcommon.BigToHash(big.NewInt(1)), bbApp.EVMKeeper.GetState(ctx, orchestrator, ethcommon.BigToHash(big.NewInt(2))), "subcall 2 (valid send) must have succeeded")
		require.Equal(t, ethcommon.BigToHash(big.NewInt(1)), bbApp.EVMKeeper.GetState(ctx, orchestrator, ethcommon.BigToHash(big.NewInt(3))), "subcall 3 (valid setCustomData) must have succeeded")
		require.Equal(t, ethcommon.BigToHash(big.NewInt(0xCAFE)), bbApp.EVMKeeper.GetState(ctx, orchestrator, ethcommon.BigToHash(big.NewInt(0xFF))), "outer sentinel storage write must persist")

		// 2. Bank state: reverted subcalls left victim with 0 and innerReverter untouched; outer send moved exact 123 ubadge to winner.
		require.True(t, bbApp.BankKeeper.GetBalance(ctx, sdk.AccAddress(victim.Bytes()), appparams.BaseCoinUnit).Amount.IsZero(),
			"victim must hold 0 ubadge (reverted subcalls rolled back)")
		require.Equal(t, sdkmath.NewInt(5_000),
			bbApp.BankKeeper.GetBalance(ctx, sdk.AccAddress(innerReverter.Bytes()), appparams.BaseCoinUnit).Amount,
			"innerReverter balance must be untouched after subcall revert")
		require.Equal(t, sdkmath.NewInt(123),
			bbApp.BankKeeper.GetBalance(ctx, sdk.AccAddress(winner.Bytes()), appparams.BaseCoinUnit).Amount,
			"winner must receive exact 123 ubadge from succeeding outer subcall")
		require.Equal(t, sdkmath.NewInt(5_000-123),
			bbApp.BankKeeper.GetBalance(ctx, sdk.AccAddress(orchestrator.Bytes()), appparams.BaseCoinUnit).Amount,
			"orchestrator balance must decrease by exact 123 ubadge")

		// 3. Tokenization state: subcall 3 committed CustomData cleanly.
		coll, found := bbApp.TokenizationKeeper.GetCollectionFromStore(ctx, collID)
		require.True(t, found)
		require.Equal(t, "committed-after-caught-revert", coll.CustomData)

		// 4. Global EVM <-> Cosmos parity + precisebank solvency + bank supply conservation hold!
		assertEVMParityAndBankConservation(t, bbApp, ctx, eoa, innerReverter, orchestrator, victim, winner)
	})
}
