package app

import (
	"bytes"
	"crypto/ecdsa"
	"encoding/json"
	"fmt"
	"math/big"
	"testing"
	"time"

	log "cosmossdk.io/log/v2"
	sdkmath "cosmossdk.io/math"
	abci "github.com/cometbft/cometbft/abci/types"
	"github.com/cometbft/cometbft/crypto/ed25519"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	tmtypes "github.com/cometbft/cometbft/types"
	dbm "github.com/cosmos/cosmos-db"
	"github.com/cosmos/cosmos-sdk/baseapp"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	sdkserver "github.com/cosmos/cosmos-sdk/server"
	servertypes "github.com/cosmos/cosmos-sdk/server/types"
	simapp "github.com/cosmos/cosmos-sdk/testutil/sims"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	evmtypes "github.com/cosmos/evm/x/vm/types"
	ethcommon "github.com/ethereum/go-ethereum/common"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	ethcrypto "github.com/ethereum/go-ethereum/crypto"
	"github.com/cosmos/gogoproto/proto"
	"github.com/stretchr/testify/require"

	appparams "github.com/bitbadges/bitbadgeschain/app/params"
)

// parallelOpts turns on the block-STM tx runner for a test app.
func parallelOpts() map[string]interface{} {
	return map[string]interface{}{EVMParallelExecutionFlag: true}
}

// nonCommutativeAccumulatorInitCode deploys a contract whose storage slot 0
// evolves via the non-commutative recurrence:
//
//	slot0 = slot0 * 2 + calldataload(0)
//
// and emits a 32-byte LOG0 containing the new slot0 value before returning it.
// Any reordering or lost conflict between concurrent transactions immediately
// diverges both the emitted log payload and the final storage state.
//
//	deploy  (12 bytes = 0x0c): 601b 600c 6000 39 601b 6000 f3
//	runtime (27 bytes = 0x1b):
//	  6000 54          PUSH1 0, SLOAD            (old)
//	  6002 02          PUSH1 2, MUL              (old * 2)
//	  6000 35          PUSH1 0, CALLDATALOAD     (arg)
//	  01               ADD                       (newVal = old*2 + arg)
//	  80 6000 55       DUP1, PUSH1 0, SSTORE     (slot0 = newVal)
//	  6000 52          PUSH1 0, MSTORE           (mem[0..32] = newVal)
//	  6020 6000 a0     PUSH1 32, PUSH1 0, LOG0   (log newVal)
//	  6020 6000 f3     PUSH1 32, PUSH1 0, RETURN (return newVal)
const nonCommutativeAccumulatorInitCode = "601b600c600039601b6000f3" +
	"600054600202600035018060005560005260206000a060206000f3"

// TestEVMParallelRunnerPreservesLogIndexing checks that the block-STM runner
// produces the same block-scoped log numbering as the sequential one.
func TestEVMParallelRunnerPreservesLogIndexing(t *testing.T) {
	app := SetupWithAppOptions(false, parallelOpts())
	ctx := app.NewContext(false)

	key, from := newFundedEVMAccount(t, app, ctx)
	contract := deployLogEmitter(t, app, key, from, 1)

	nonce := nonceOf(t, app, from)
	results := deliverBlock(t, app, 2, from,
		callLogEmitter(t, key, contract, nonce),
		callLogEmitter(t, key, contract, nonce+1),
	)

	first := ethLogs(t, results[0])
	second := ethLogs(t, results[1])
	require.Len(t, first, logsPerCall)
	require.Len(t, second, logsPerCall)

	require.Equal(t,
		[]uint64{0, 1, 2, 3},
		[]uint64{first[0].Index, first[1].Index, second[0].Index, second[1].Index},
		"block-STM must number logs block-globally, exactly as the sequential runner does")

	require.Equal(t,
		[]uint64{0, 0, 1, 1},
		[]uint64{first[0].TxIndex, first[1].TxIndex, second[0].TxIndex, second[1].TxIndex},
		"block-STM must preserve transaction ordering in TxIndex")
}

// TestEVMParallelRunnerConfigExplicitlyDisablesBlockGasMeterAndWarns verifies
// that configureTxRunner explicitly disables the block gas meter (so
// SetBlockSTMTxRunner succeeds even when EnableBlockGasMeter is supplied via
// BaseApp options) and logs a clear startup warning when parallel execution is
// enabled.
func TestEVMParallelRunnerConfigExplicitlyDisablesBlockGasMeterAndWarns(t *testing.T) {
	evmtypes.NewEVMConfigurator().ResetTestConfig()

	var logBuf bytes.Buffer
	logger := log.NewLogger(&logBuf)
	db := dbm.NewMemDB()

	var appOpts servertypes.AppOptions = overlaidAppOptions{
		base: simapp.NewAppOptionsWithFlagHome(t.TempDir()),
		overlay: map[string]interface{}{
			sdkserver.FlagMempoolMaxTxs: -1,
			EVMParallelExecutionFlag:    true,
		},
	}

	// Pass baseapp.EnableBlockGasMeter() explicitly: without configureTxRunner
	// calling SetDisableBlockGasMeter(true) before installing the STM runner,
	// BaseApp.SetBlockSTMTxRunner panics.
	var bbApp *App
	var err error
	require.NotPanics(t, func() {
		bbApp, err = New(
			logger,
			db,
			true,
			appOpts,
			baseapp.SetIAVLSyncPruning(true),
			baseapp.EnableBlockGasMeter(),
		)
	})
	require.NoError(t, err)
	require.NotNil(t, bbApp)

	logged := logBuf.String()
	require.Contains(t, logged, "WRN")
	require.Contains(t, logged, "EXPERIMENTAL")
	require.Contains(t, logged, EVMParallelExecutionFlag)
}

func setupDeterministicEVMTestApp(t *testing.T, parallel bool) *App {
	t.Helper()

	evmtypes.NewEVMConfigurator().ResetTestConfig()

	valPriv := ed25519.GenPrivKeyFromSecret([]byte("bb-evm-determinism-validator-seed"))
	validator := tmtypes.NewValidator(valPriv.PubKey(), 824639203360100)
	valSet := tmtypes.NewValidatorSet([]*tmtypes.Validator{validator})

	genPriv := secp256k1.GenPrivKeyFromSecret([]byte("bb-evm-determinism-genesis-seed"))
	acc := authtypes.NewBaseAccount(genPriv.PubKey().Address().Bytes(), genPriv.PubKey(), 0, 0)
	balance := banktypes.Balance{
		Address: acc.GetAddress().String(),
		Coins:   sdk.NewCoins(sdk.NewCoin("ustake", sdkmath.NewInt(100000000000000))),
	}

	opts := map[string]interface{}{
		sdkserver.FlagMempoolMaxTxs: -1,
	}
	if parallel {
		opts[EVMParallelExecutionFlag] = true
	}

	var appOpts servertypes.AppOptions = overlaidAppOptions{
		base:    simapp.NewAppOptionsWithFlagHome(t.TempDir()),
		overlay: opts,
	}

	bbApp, err := New(log.NewNopLogger(), dbm.NewMemDB(), true, appOpts, baseapp.SetIAVLSyncPruning(true))
	require.NoError(t, err)

	genesisState := bbApp.DefaultGenesis()
	genesisState = GenesisStateWithValSet(bbApp, genesisState, valSet, []authtypes.GenesisAccount{acc}, balance)
	stateBytes, err := json.MarshalIndent(genesisState, "", " ")
	require.NoError(t, err)

	// Mirror SetupWithAppOptions: GenesisStateWithValSet omits staking delegations,
	// so InitChain returns a staking empty-validator-set error after initializing
	// auth/bank/EVM genesis state.
	_, _ = bbApp.InitChain(&abci.RequestInitChain{
		Validators:      []abci.ValidatorUpdate{},
		ConsensusParams: DefaultConsensusParams,
		AppStateBytes:   stateBytes,
	})

	return bbApp
}

func deterministicECDSAKey(t *testing.T, tag byte) (*ecdsa.PrivateKey, ethcommon.Address) {
	t.Helper()
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = tag + byte(i) + 1
	}
	key, err := ethcrypto.ToECDSA(raw)
	require.NoError(t, err)
	return key, ethcrypto.PubkeyToAddress(key.PublicKey)
}

func fundDeterministicEVMAccount(t *testing.T, bbApp *App, ctx sdk.Context, addr ethcommon.Address) {
	t.Helper()
	maxCost := new(big.Int).Mul(testGasPrice, big.NewInt(int64(maxTestGasLimit)))
	maxCost.Mul(maxCost, big.NewInt(txFundingHeadroom))
	funds := sdk.NewCoins(sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewIntFromBigInt(maxCost)))
	require.NoError(t, bbApp.BankKeeper.MintCoins(ctx, "mint", funds))
	require.NoError(t, bbApp.BankKeeper.SendCoinsFromModuleToAccount(ctx, "mint", sdk.AccAddress(addr.Bytes()), funds))
}

type conflictingBlockOutcome struct {
	appHash      []byte
	txResults    []*abci.ExecTxResult
	retValues    []uint64
	logIndices   []uint64
	logTxIndices []uint64
	finalSlot0   uint64
	nonces       []uint64
	balances     []string
}

func runConflictingEVMBlock(t *testing.T, parallel bool) conflictingBlockOutcome {
	t.Helper()

	bbApp := setupDeterministicEVMTestApp(t, parallel)
	blockTime := time.Unix(1_700_000_000, 0).UTC()
	initCtx := bbApp.NewContext(false)

	keyA, addrA := deterministicECDSAKey(t, 0x10)
	keyB, addrB := deterministicECDSAKey(t, 0x20)
	keyC, addrC := deterministicECDSAKey(t, 0x30)
	for _, addr := range []ethcommon.Address{addrA, addrB, addrC} {
		fundDeterministicEVMAccount(t, bbApp, initCtx, addr)
	}

	chainID := evmChainID(t)
	signer := ethtypes.NewEIP155Signer(chainID)

	// Block 1: deploy the shared non-commutative accumulator contract from addrA.
	deployTx, err := ethtypes.SignTx(
		ethtypes.NewContractCreation(0, big.NewInt(0), 500_000, testGasPrice, ethcommon.FromHex(nonCommutativeAccumulatorInitCode)),
		signer,
		keyA,
	)
	require.NoError(t, err)
	deployRes, err := bbApp.FinalizeBlock(&abci.RequestFinalizeBlock{
		Height: 1,
		Time:   blockTime,
		Txs:    [][]byte{encodeEthTx(t, bbApp, deployTx, addrA)},
	})
	require.NoError(t, err)
	require.Equal(t, uint32(0), deployRes.TxResults[0].Code, "deploy failed: %s", deployRes.TxResults[0].Log)
	_, err = bbApp.Commit()
	require.NoError(t, err)

	contractAddr := ethcrypto.CreateAddress(addrA, 0)

	// Block 2: interleaved conflicting calls from 3 senders touching the same contract slot 0
	// as well as sequential nonces on the same senders.
	type callSpec struct {
		key   *ecdsa.PrivateKey
		from  ethcommon.Address
		nonce uint64
		arg   uint64
	}
	calls := []callSpec{
		{key: keyA, from: addrA, nonce: 1, arg: 1},
		{key: keyB, from: addrB, nonce: 0, arg: 2},
		{key: keyA, from: addrA, nonce: 2, arg: 3},
		{key: keyC, from: addrC, nonce: 0, arg: 5},
		{key: keyB, from: addrB, nonce: 1, arg: 7},
		{key: keyA, from: addrA, nonce: 3, arg: 11},
	}

	rawTxs := make([][]byte, 0, len(calls))
	for _, c := range calls {
		calldata := ethcommon.LeftPadBytes(new(big.Int).SetUint64(c.arg).Bytes(), 32)
		ethTx, err := ethtypes.SignTx(
			ethtypes.NewTransaction(c.nonce, contractAddr, big.NewInt(0), 250_000, testGasPrice, calldata),
			signer,
			c.key,
		)
		require.NoError(t, err)
		rawTxs = append(rawTxs, encodeEthTx(t, bbApp, ethTx, c.from))
	}

	block2Res, err := bbApp.FinalizeBlock(&abci.RequestFinalizeBlock{
		Height: 2,
		Time:   blockTime.Add(5 * time.Second),
		Txs:    rawTxs,
	})
	require.NoError(t, err)
	require.Len(t, block2Res.TxResults, len(calls))
	_, err = bbApp.Commit()
	require.NoError(t, err)

	retValues := make([]uint64, 0, len(calls))
	logIndices := make([]uint64, 0, len(calls))
	logTxIndices := make([]uint64, 0, len(calls))
	for i, res := range block2Res.TxResults {
		require.Equal(t, uint32(0), res.Code, "tx %d failed: %s", i, res.Log)
		var txMsgData sdk.TxMsgData
		require.NoError(t, proto.Unmarshal(res.Data, &txMsgData))
		require.Len(t, txMsgData.MsgResponses, 1)
		var evmResp evmtypes.MsgEthereumTxResponse
		require.NoError(t, proto.Unmarshal(txMsgData.MsgResponses[0].Value, &evmResp))
		require.Empty(t, evmResp.VmError, "tx %d reverted: %s", i, evmResp.VmError)
		require.Len(t, evmResp.Ret, 32)
		retVal := new(big.Int).SetBytes(evmResp.Ret).Uint64()
		retValues = append(retValues, retVal)

		require.Len(t, evmResp.Logs, 1)
		require.Equal(t, evmResp.Ret, evmResp.Logs[0].Data, "tx %d log payload must match return value", i)
		logIndices = append(logIndices, evmResp.Logs[0].Index)
		logTxIndices = append(logTxIndices, evmResp.Logs[0].TxIndex)
	}

	postCtx := bbApp.NewContextLegacy(true, cmtproto.Header{Height: 2, Time: blockTime.Add(5 * time.Second)})
	slot0 := bbApp.EVMKeeper.GetState(postCtx, contractAddr, ethcommon.Hash{})
	finalSlot0 := new(big.Int).SetBytes(slot0.Bytes()).Uint64()

	addrs := []ethcommon.Address{addrA, addrB, addrC}
	nonces := make([]uint64, len(addrs))
	balances := make([]string, len(addrs))
	for i, addr := range addrs {
		nonces[i] = nonceOf(t, bbApp, addr)
		balances[i] = bbApp.BankKeeper.GetBalance(postCtx, sdk.AccAddress(addr.Bytes()), appparams.BaseCoinUnit).Amount.String()
	}

	return conflictingBlockOutcome{
		appHash:      append([]byte(nil), block2Res.AppHash...),
		txResults:    block2Res.TxResults,
		retValues:    retValues,
		logIndices:   logIndices,
		logTxIndices: logTxIndices,
		finalSlot0:   finalSlot0,
		nonces:       nonces,
		balances:     balances,
	}
}

// TestEVMParallelRunnerDeterminismConflictingTxs executes a block of
// non-commutative conflicting EVM transactions across a sequential baseline and
// repeated independent parallel (block-STM) runs, verifying exact equivalence
// of AppHash, per-tx results, return values, log indices, storage state,
// nonces, and balances.
func TestEVMParallelRunnerDeterminismConflictingTxs(t *testing.T) {
	// Expected recurrence: 0 -> 1 -> 4 -> 11 -> 27 -> 61 -> 133
	expectedSeq := []uint64{1, 4, 11, 27, 61, 133}
	expectedLogIdx := []uint64{0, 1, 2, 3, 4, 5}

	baseline := runConflictingEVMBlock(t, false)
	require.Equal(t, expectedSeq, baseline.retValues)
	require.Equal(t, uint64(133), baseline.finalSlot0)
	require.Equal(t, expectedLogIdx, baseline.logIndices)
	require.Equal(t, expectedLogIdx, baseline.logTxIndices)

	const parallelRuns = 5
	for run := 0; run < parallelRuns; run++ {
		t.Run(fmt.Sprintf("parallel_run_%d", run+1), func(t *testing.T) {
			got := runConflictingEVMBlock(t, true)
			require.Equal(t, baseline.appHash, got.appHash, "AppHash must match sequential baseline")
			require.Equal(t, baseline.retValues, got.retValues, "non-commutative return values must match sequential order")
			require.Equal(t, baseline.finalSlot0, got.finalSlot0, "final contract slot 0 must match sequential baseline")
			require.Equal(t, baseline.logIndices, got.logIndices, "block-global log indices must match sequential baseline")
			require.Equal(t, baseline.logTxIndices, got.logTxIndices, "log tx indices must match sequential baseline")
			require.Equal(t, baseline.nonces, got.nonces, "account nonces must match sequential baseline")
			require.Equal(t, baseline.balances, got.balances, "account balances must match sequential baseline")

			require.Len(t, got.txResults, len(baseline.txResults))
			for i := range baseline.txResults {
				require.Equal(t, baseline.txResults[i].Code, got.txResults[i].Code, "tx %d Code mismatch", i)
				require.Equal(t, baseline.txResults[i].GasUsed, got.txResults[i].GasUsed, "tx %d GasUsed mismatch", i)
				require.Equal(t, baseline.txResults[i].Data, got.txResults[i].Data, "tx %d Data mismatch", i)
			}
		})
	}
}
