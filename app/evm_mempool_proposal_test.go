package app

import (
	"encoding/json"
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
	"github.com/cosmos/cosmos-sdk/client/tx"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	sdkserver "github.com/cosmos/cosmos-sdk/server"
	servertypes "github.com/cosmos/cosmos-sdk/server/types"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	simapp "github.com/cosmos/cosmos-sdk/testutil/sims"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	txtypes "github.com/cosmos/cosmos-sdk/types/tx"
	signingtypes "github.com/cosmos/cosmos-sdk/types/tx/signing"
	authsigning "github.com/cosmos/cosmos-sdk/x/auth/signing"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	"github.com/cosmos/cosmos-sdk/x/authz"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	evmtypes "github.com/cosmos/evm/x/vm/types"
	"github.com/cosmos/gogoproto/proto"
	ethcommon "github.com/ethereum/go-ethereum/common"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/stretchr/testify/require"

	appparams "github.com/bitbadges/bitbadgeschain/app/params"
)

func buildEmptyRawEthTxBytes(t *testing.T, withEthExtension bool) []byte {
	t.Helper()

	msgAny, err := codectypes.NewAnyWithValue(&evmtypes.MsgEthereumTx{})
	require.NoError(t, err)

	body := &txtypes.TxBody{
		Messages: []*codectypes.Any{msgAny},
	}
	if withEthExtension {
		extAny, err := codectypes.NewAnyWithValue(&evmtypes.ExtensionOptionsEthereumTx{})
		require.NoError(t, err)
		body.ExtensionOptions = []*codectypes.Any{extAny}
	}

	rawTx := &txtypes.Tx{
		Body: body,
		AuthInfo: &txtypes.AuthInfo{
			Fee: &txtypes.Fee{
				GasLimit: 21_000,
			},
		},
	}

	bz, err := proto.Marshal(rawTx)
	require.NoError(t, err)
	return bz
}

func buildAuthzNestedEmptyRawEthTxBytes(t *testing.T, grantee sdk.AccAddress, nestingDepth int) []byte {
	t.Helper()

	innerAny, err := codectypes.NewAnyWithValue(&evmtypes.MsgEthereumTx{})
	require.NoError(t, err)

	current := innerAny
	for i := 0; i < nestingDepth; i++ {
		execMsg := &authz.MsgExec{
			Grantee: grantee.String(),
			Msgs:    []*codectypes.Any{current},
		}
		current, err = codectypes.NewAnyWithValue(execMsg)
		require.NoError(t, err)
	}

	rawTx := &txtypes.Tx{
		Body: &txtypes.TxBody{
			Messages: []*codectypes.Any{current},
		},
		AuthInfo: &txtypes.AuthInfo{
			Fee: &txtypes.Fee{
				GasLimit: 200_000,
			},
		},
	}

	bz, err := proto.Marshal(rawTx)
	require.NoError(t, err)
	return bz
}

func buildSignedSecp256k1SendTx(
	t *testing.T,
	bbApp *App,
	priv *secp256k1.PrivKey,
	recipient sdk.AccAddress,
	accNum, seq uint64,
	gasLimit uint64,
	feeAmt int64,
	sendAmt int64,
) []byte {
	t.Helper()

	sender := sdk.AccAddress(priv.PubKey().Address())
	msg := banktypes.NewMsgSend(
		sender,
		recipient,
		sdk.NewCoins(sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(sendAmt))),
	)

	builder := bbApp.txConfig.NewTxBuilder()
	require.NoError(t, builder.SetMsgs(msg))
	builder.SetGasLimit(gasLimit)
	builder.SetFeeAmount(sdk.NewCoins(sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(feeAmt))))

	sigV2 := signingtypes.SignatureV2{
		PubKey: priv.PubKey(),
		Data: &signingtypes.SingleSignatureData{
			SignMode:  signingtypes.SignMode_SIGN_MODE_DIRECT,
			Signature: nil,
		},
		Sequence: seq,
	}
	require.NoError(t, builder.SetSignatures(sigV2))

	signerData := authsigning.SignerData{
		ChainID:       bbApp.ChainID(),
		AccountNumber: accNum,
		Sequence:      seq,
		PubKey:        priv.PubKey(),
		Address:       sender.String(),
	}
	sigV2, err := tx.SignWithPrivKey(
		t.Context(),
		signingtypes.SignMode_SIGN_MODE_DIRECT,
		signerData,
		builder,
		priv,
		bbApp.txConfig,
		seq,
	)
	require.NoError(t, err)
	require.NoError(t, builder.SetSignatures(sigV2))

	bz, err := bbApp.txConfig.TxEncoder()(builder.GetTx())
	require.NoError(t, err)
	return bz
}

// TestEVMMempoolRejectsEmptyRawMsgEthereumTx verifies that a protobuf tx
// containing a MsgEthereumTx with an empty Raw payload is rejected cleanly
// without panicking across the wrapped decoder, InsertTx, CheckTx,
// ProcessProposal, and direct AnteHandler invocations.
func TestEVMMempoolRejectsEmptyRawMsgEthereumTx(t *testing.T) {
	bbApp := SetupWithAppOptions(false, map[string]interface{}{
		sdkserver.FlagMempoolMaxTxs: 0,
	})
	t.Cleanup(func() { _ = bbApp.Close() })
	require.NotNil(t, bbApp.EVMMempool)

	granteeAddr := sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address())
	cases := []struct {
		name    string
		txBytes []byte
	}{
		{
			name:    "without_extension_option",
			txBytes: buildEmptyRawEthTxBytes(t, false),
		},
		{
			name:    "with_ethereum_extension_option",
			txBytes: buildEmptyRawEthTxBytes(t, true),
		},
		{
			name:    "nested_in_authz_msg_exec",
			txBytes: buildAuthzNestedEmptyRawEthTxBytes(t, granteeAddr, 1),
		},
		{
			name:    "deeply_nested_in_authz_msg_exec",
			txBytes: buildAuthzNestedEmptyRawEthTxBytes(t, granteeAddr, 3),
		},
		{
			name:    "authz_msg_exec_exceeding_max_nesting_depth",
			txBytes: buildAuthzNestedEmptyRawEthTxBytes(t, granteeAddr, maxEthTxAuthzNestingDepth),
		},
	}

	decoder := safeEVMMempoolTxDecoder(bbApp.TxDecode)
	blockTime := time.Unix(1_700_000_000, 0).UTC()

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			txBytes := tc.txBytes

			// 1. Wrapped decoder rejects before mempool inspection.
			var decodeErr error
			require.NotPanics(t, func() {
				_, decodeErr = decoder(txBytes)
			})
			require.ErrorIs(t, decodeErr, sdkerrors.ErrInvalidRequest)

			// 2. Actual App.InsertTx handler rejects without panic.
			var insertErr error
			require.NotPanics(t, func() {
				_, insertErr = bbApp.InsertTx(&abci.RequestInsertTx{Tx: txBytes})
			})
			require.ErrorIs(t, insertErr, sdkerrors.ErrInvalidRequest)

			// 3. Actual App.CheckTx handler rejects without panic.
			var checkErr error
			require.NotPanics(t, func() {
				_, checkErr = bbApp.CheckTx(&abci.RequestCheckTx{
					Tx:   txBytes,
					Type: abci.CheckTxType_New,
				})
			})
			require.ErrorIs(t, checkErr, sdkerrors.ErrInvalidRequest)

			// 4. Actual App.ProcessProposal handler rejects without panic.
			var propRes *abci.ResponseProcessProposal
			var propErr error
			require.NotPanics(t, func() {
				propRes, propErr = bbApp.ProcessProposal(&abci.RequestProcessProposal{
					Height: 1,
					Time:   blockTime,
					Txs:    [][]byte{txBytes},
				})
			})
			require.NoError(t, propErr)
			require.Equal(t, abci.ResponseProcessProposal_REJECT, propRes.Status)

			// 5. Direct AnteHandler invocation (both standard and ReCheckTx modes)
			// rejects cleanly without dereferencing a nil eth transaction.
			rawDecoded, err := bbApp.TxDecode(txBytes)
			require.NoError(t, err)
			for _, isReCheck := range []bool{false, true} {
				anteCtx, _ := bbApp.NewContext(isReCheck).
					WithIsReCheckTx(isReCheck).
					WithTxBytes(txBytes).
					WithGasMeter(storetypes.NewGasMeter(200_000)).
					CacheContext()
				var anteErr error
				require.NotPanics(t, func() {
					_, anteErr = bbApp.AnteHandler()(anteCtx, rawDecoded, false)
				})
				require.ErrorIs(t, anteErr, sdkerrors.ErrInvalidRequest)
			}
		})
	}
}

// TestEVMMempoolProcessProposalValidation verifies that configureEVMMempool
// wires BaseApp's ProcessProposal handler so valid mixed Cosmos + EVM proposals
// are accepted while invalid transactions and proposals exceeding
// ConsensusParams.Block.MaxGas are rejected.
func TestEVMMempoolProcessProposalValidation(t *testing.T) {
	bbApp := SetupWithAppOptions(false, map[string]interface{}{
		sdkserver.FlagMempoolMaxTxs: 0,
	})
	t.Cleanup(func() { _ = bbApp.Close() })
	require.NotNil(t, bbApp.EVMMempool)

	blockTime := time.Unix(1_700_000_000, 0).UTC()
	ctx := bbApp.NewContext(false)

	// Fund a Cosmos sender and an EVM sender before committing block 1 so
	// ProcessProposal at height 2 reads the funded state from committed store.
	cosmosPriv := secp256k1.GenPrivKey()
	cosmosAddr := sdk.AccAddress(cosmosPriv.PubKey().Address())
	recipientAddr := sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address())
	fundCosmosAccount(t, bbApp, ctx, cosmosAddr, 5_000_000_000_000)

	ethKey, ethFrom := newFundedEVMAccount(t, bbApp, ctx)
	ethTo := ethcommon.BytesToAddress(recipientAddr.Bytes())

	_, err := bbApp.FinalizeBlock(&abci.RequestFinalizeBlock{
		Height: 1,
		Time:   blockTime,
	})
	require.NoError(t, err)
	_, err = bbApp.Commit()
	require.NoError(t, err)

	readCtx := bbApp.NewContextLegacy(true, cmtproto.Header{Height: 1, Time: blockTime})
	cosmosAcc := bbApp.AccountKeeper.GetAccount(readCtx, cosmosAddr)
	require.NotNil(t, cosmosAcc)

	signer := ethtypes.NewEIP155Signer(evmChainID(t))
	buildEthTx := func(nonce uint64, gasLimit uint64) []byte {
		signed, err := ethtypes.SignTx(
			ethtypes.NewTransaction(nonce, ethTo, big.NewInt(0), gasLimit, testGasPrice, nil),
			signer,
			ethKey,
		)
		require.NoError(t, err)
		return encodeEthTx(t, bbApp, signed, ethFrom)
	}

	validCosmosTx := buildSignedSecp256k1SendTx(
		t, bbApp, cosmosPriv, recipientAddr,
		cosmosAcc.GetAccountNumber(), cosmosAcc.GetSequence(),
		200_000, 2_000_000, 1_000,
	)
	validEthTx := buildEthTx(0, 100_000)

	t.Run("accepts_valid_cosmos_and_evm_proposal", func(t *testing.T) {
		res, err := bbApp.ProcessProposal(&abci.RequestProcessProposal{
			Height: 2,
			Time:   blockTime.Add(5 * time.Second),
			Txs:    [][]byte{validCosmosTx, validEthTx},
		})
		require.NoError(t, err)
		require.Equal(t, abci.ResponseProcessProposal_ACCEPT, res.Status)
	})

	t.Run("accepts_multi_tx_sequential_nonces_same_cosmos_sender", func(t *testing.T) {
		seqTxs := make([][]byte, 0, 3)
		for seq := uint64(0); seq < 3; seq++ {
			seqTxs = append(seqTxs, buildSignedSecp256k1SendTx(
				t, bbApp, cosmosPriv, recipientAddr,
				cosmosAcc.GetAccountNumber(), cosmosAcc.GetSequence()+seq,
				200_000, 2_000_000, 1_000,
			))
		}
		res, err := bbApp.ProcessProposal(&abci.RequestProcessProposal{
			Height: 2,
			Time:   blockTime.Add(5 * time.Second),
			Txs:    seqTxs,
		})
		require.NoError(t, err)
		require.Equal(t, abci.ResponseProcessProposal_ACCEPT, res.Status)
	})

	t.Run("accepts_multi_tx_sequential_nonces_same_evm_sender", func(t *testing.T) {
		// Exercises sequential nonce tracking and x/evmbank fee deductions
		// across multiple EVM transactions from the same sender in one proposal.
		seqEthTxs := make([][]byte, 0, 3)
		for nonce := uint64(0); nonce < 3; nonce++ {
			seqEthTxs = append(seqEthTxs, buildEthTx(nonce, 100_000))
		}
		res, err := bbApp.ProcessProposal(&abci.RequestProcessProposal{
			Height: 2,
			Time:   blockTime.Add(5 * time.Second),
			Txs:    seqEthTxs,
		})
		require.NoError(t, err)
		require.Equal(t, abci.ResponseProcessProposal_ACCEPT, res.Status)
	})

	t.Run("rejects_undecodable_tx_bytes", func(t *testing.T) {
		res, err := bbApp.ProcessProposal(&abci.RequestProcessProposal{
			Height: 2,
			Time:   blockTime.Add(5 * time.Second),
			Txs:    [][]byte{[]byte("not-a-valid-protobuf-tx")},
		})
		require.NoError(t, err)
		require.Equal(t, abci.ResponseProcessProposal_REJECT, res.Status)
	})

	t.Run("rejects_invalid_nonce_evm_tx", func(t *testing.T) {
		badNonceEthTx := buildEthTx(99, 100_000)
		res, err := bbApp.ProcessProposal(&abci.RequestProcessProposal{
			Height: 2,
			Time:   blockTime.Add(5 * time.Second),
			Txs:    [][]byte{badNonceEthTx},
		})
		require.NoError(t, err)
		require.Equal(t, abci.ResponseProcessProposal_REJECT, res.Status)
	})

	t.Run("rejects_evm_proposal_exceeding_block_max_gas", func(t *testing.T) {
		// DefaultConsensusParams.Block.MaxGas is 2_000_000; 5 valid sequential EVM
		// txs with 500_000 gas each total 2_500_000 > 2_000_000.
		overGasTxs := make([][]byte, 0, 5)
		for nonce := uint64(0); nonce < 5; nonce++ {
			overGasTxs = append(overGasTxs, buildEthTx(nonce, 500_000))
		}
		res, err := bbApp.ProcessProposal(&abci.RequestProcessProposal{
			Height: 2,
			Time:   blockTime.Add(5 * time.Second),
			Txs:    overGasTxs,
		})
		require.NoError(t, err)
		require.Equal(t, abci.ResponseProcessProposal_REJECT, res.Status)
	})

	t.Run("rejects_cosmos_proposal_exceeding_block_max_gas", func(t *testing.T) {
		// 5 valid sequential Cosmos txs with 500_000 gas each total 2_500_000 > 2_000_000.
		overGasTxs := make([][]byte, 0, 5)
		for seq := uint64(0); seq < 5; seq++ {
			overGasTxs = append(overGasTxs, buildSignedSecp256k1SendTx(
				t, bbApp, cosmosPriv, recipientAddr,
				cosmosAcc.GetAccountNumber(), cosmosAcc.GetSequence()+seq,
				500_000, 5_000_000, 1_000,
			))
		}
		res, err := bbApp.ProcessProposal(&abci.RequestProcessProposal{
			Height: 2,
			Time:   blockTime.Add(5 * time.Second),
			Txs:    overGasTxs,
		})
		require.NoError(t, err)
		require.Equal(t, abci.ResponseProcessProposal_REJECT, res.Status)
	})
}

// TestProcessProposalValidatesWhenMempoolDisabled verifies that ProcessProposal
// enforces identical transaction and Block.MaxGas validation even when the
// app-side EVM mempool is disabled via mempool.max-txs=-1.
func TestProcessProposalValidatesWhenMempoolDisabled(t *testing.T) {
	bbApp := SetupWithAppOptions(false, map[string]interface{}{
		sdkserver.FlagMempoolMaxTxs: -1,
	})
	require.Nil(t, bbApp.EVMMempool, "precondition: app-side mempool is disabled")

	blockTime := time.Unix(1_700_000_000, 0).UTC()
	ctx := bbApp.NewContext(false)

	cosmosPriv := secp256k1.GenPrivKey()
	cosmosAddr := sdk.AccAddress(cosmosPriv.PubKey().Address())
	recipientAddr := sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address())
	fundCosmosAccount(t, bbApp, ctx, cosmosAddr, 5_000_000_000_000)

	ethKey, ethFrom := newFundedEVMAccount(t, bbApp, ctx)
	ethTo := ethcommon.BytesToAddress(recipientAddr.Bytes())

	_, err := bbApp.FinalizeBlock(&abci.RequestFinalizeBlock{
		Height: 1,
		Time:   blockTime,
	})
	require.NoError(t, err)
	_, err = bbApp.Commit()
	require.NoError(t, err)

	readCtx := bbApp.NewContextLegacy(true, cmtproto.Header{Height: 1, Time: blockTime})
	cosmosAcc := bbApp.AccountKeeper.GetAccount(readCtx, cosmosAddr)
	require.NotNil(t, cosmosAcc)

	signer := ethtypes.NewEIP155Signer(evmChainID(t))
	buildEthTx := func(nonce uint64, gasLimit uint64) []byte {
		signed, err := ethtypes.SignTx(
			ethtypes.NewTransaction(nonce, ethTo, big.NewInt(0), gasLimit, testGasPrice, nil),
			signer,
			ethKey,
		)
		require.NoError(t, err)
		return encodeEthTx(t, bbApp, signed, ethFrom)
	}

	validCosmosTx := buildSignedSecp256k1SendTx(
		t, bbApp, cosmosPriv, recipientAddr,
		cosmosAcc.GetAccountNumber(), cosmosAcc.GetSequence(),
		200_000, 2_000_000, 1_000,
	)
	validEthTx := buildEthTx(0, 100_000)

	t.Run("accepts_valid_proposal", func(t *testing.T) {
		res, err := bbApp.ProcessProposal(&abci.RequestProcessProposal{
			Height: 2,
			Time:   blockTime.Add(5 * time.Second),
			Txs:    [][]byte{validCosmosTx, validEthTx},
		})
		require.NoError(t, err)
		require.Equal(t, abci.ResponseProcessProposal_ACCEPT, res.Status)
	})

	t.Run("rejects_invalid_tx", func(t *testing.T) {
		res, err := bbApp.ProcessProposal(&abci.RequestProcessProposal{
			Height: 2,
			Time:   blockTime.Add(5 * time.Second),
			Txs:    [][]byte{[]byte("invalid-tx-bytes")},
		})
		require.NoError(t, err)
		require.Equal(t, abci.ResponseProcessProposal_REJECT, res.Status)
	})

	t.Run("rejects_empty_raw_eth_tx", func(t *testing.T) {
		res, err := bbApp.ProcessProposal(&abci.RequestProcessProposal{
			Height: 2,
			Time:   blockTime.Add(5 * time.Second),
			Txs:    [][]byte{buildEmptyRawEthTxBytes(t, true)},
		})
		require.NoError(t, err)
		require.Equal(t, abci.ResponseProcessProposal_REJECT, res.Status)
	})

	t.Run("rejects_over_gas_proposal", func(t *testing.T) {
		overGasTxs := make([][]byte, 0, 5)
		for nonce := uint64(0); nonce < 5; nonce++ {
			overGasTxs = append(overGasTxs, buildEthTx(nonce, 500_000))
		}
		res, err := bbApp.ProcessProposal(&abci.RequestProcessProposal{
			Height: 2,
			Time:   blockTime.Add(5 * time.Second),
			Txs:    overGasTxs,
		})
		require.NoError(t, err)
		require.Equal(t, abci.ResponseProcessProposal_REJECT, res.Status)
	})
}

func setupSequentialBlockGasTestApp(t *testing.T, maxBlockGas int64) *App {
	t.Helper()

	evmtypes.NewEVMConfigurator().ResetTestConfig()

	valPriv := ed25519.GenPrivKeyFromSecret([]byte("bb-block-gas-meter-val-seed"))
	validator := tmtypes.NewValidator(valPriv.PubKey(), 824639203360100)
	valSet := tmtypes.NewValidatorSet([]*tmtypes.Validator{validator})

	genPriv := secp256k1.GenPrivKeyFromSecret([]byte("bb-block-gas-meter-gen-seed"))
	acc := authtypes.NewBaseAccount(genPriv.PubKey().Address().Bytes(), genPriv.PubKey(), 0, 0)
	balance := banktypes.Balance{
		Address: acc.GetAddress().String(),
		Coins:   sdk.NewCoins(sdk.NewCoin("ustake", sdkmath.NewInt(100000000000000))),
	}

	var appOpts servertypes.AppOptions = overlaidAppOptions{
		base: simapp.NewAppOptionsWithFlagHome(t.TempDir()),
		overlay: map[string]interface{}{
			sdkserver.FlagMempoolMaxTxs: -1,
		},
	}

	bbApp, err := New(log.NewNopLogger(), dbm.NewMemDB(), true, appOpts, baseapp.SetIAVLSyncPruning(true))
	require.NoError(t, err)

	consensusParams := *DefaultConsensusParams
	blockParams := *DefaultConsensusParams.Block
	blockParams.MaxGas = maxBlockGas
	consensusParams.Block = &blockParams

	genesisState := bbApp.DefaultGenesis()
	genesisState = GenesisStateWithValSet(bbApp, genesisState, valSet, []authtypes.GenesisAccount{acc}, balance)
	stateBytes, err := json.MarshalIndent(genesisState, "", " ")
	require.NoError(t, err)

	_, _ = bbApp.InitChain(&abci.RequestInitChain{
		Validators:      []abci.ValidatorUpdate{},
		ConsensusParams: &consensusParams,
		AppStateBytes:   stateBytes,
	})

	return bbApp
}

// TestSequentialRunnerEnforcesBlockGasMeter verifies that under default
// (non-parallel) app options, BaseApp's cumulative BlockGasMeter remains active
// during FinalizeBlock and rejects transactions once cumulative gas consumption
// exceeds ConsensusParams.Block.MaxGas for both Cosmos and EVM transactions.
func TestSequentialRunnerEnforcesBlockGasMeter(t *testing.T) {
	t.Run("cosmos_transactions", func(t *testing.T) {
		const blockMaxGas = int64(150_000)
		const sendAmount = int64(1_000)

		bbApp := setupSequentialBlockGasTestApp(t, blockMaxGas)
		blockTime := time.Unix(1_700_000_000, 0).UTC()
		ctx := bbApp.NewContext(false)

		senderPriv := secp256k1.GenPrivKey()
		senderAddr := sdk.AccAddress(senderPriv.PubKey().Address())
		recipientAddr := sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address())
		fundCosmosAccount(t, bbApp, ctx, senderAddr, 5_000_000_000_000)

		senderAcc := bbApp.AccountKeeper.GetAccount(ctx, senderAddr)
		require.NotNil(t, senderAcc)

		// Build 5 valid sequential Cosmos MsgSend txs, each under blockMaxGas on
		// its own (gasLimit 140_000, actual gas ~60-85k), so the first tx(s) succeed
		// while later txs in the same block hit the cumulative 150_000 Block.MaxGas limit.
		const numTxs = 5
		rawTxs := make([][]byte, 0, numTxs)
		for seq := uint64(0); seq < numTxs; seq++ {
			rawTxs = append(rawTxs, buildSignedSecp256k1SendTx(
				t, bbApp, senderPriv, recipientAddr,
				senderAcc.GetAccountNumber(), senderAcc.GetSequence()+seq,
				140_000, 2_000_000, sendAmount,
			))
		}

		res, err := bbApp.FinalizeBlock(&abci.RequestFinalizeBlock{
			Height: 1,
			Time:   blockTime,
			Txs:    rawTxs,
		})
		require.NoError(t, err)
		require.Len(t, res.TxResults, numTxs)
		_, err = bbApp.Commit()
		require.NoError(t, err)

		var succeeded int
		var outOfGas int
		var cumulativeSuccessGas int64
		for i, txRes := range res.TxResults {
			if txRes.Code == 0 {
				succeeded++
				cumulativeSuccessGas += txRes.GasUsed
			} else {
				require.Equal(t, sdkerrors.ErrOutOfGas.ABCICode(), txRes.Code,
					"tx %d expected ErrOutOfGas after exhausting Block.MaxGas, got code=%d log=%s",
					i, txRes.Code, txRes.Log)
				outOfGas++
			}
		}

		require.GreaterOrEqual(t, succeeded, 1, "at least one tx must fit within Block.MaxGas")
		require.GreaterOrEqual(t, outOfGas, 1, "subsequent txs must fail with ErrOutOfGas once Block.MaxGas is exhausted")
		require.LessOrEqual(t, cumulativeSuccessGas, blockMaxGas,
			"total gas used by succeeded txs must not exceed Block.MaxGas")

		postCtx := bbApp.NewContextLegacy(true, cmtproto.Header{Height: 1, Time: blockTime})
		gotBalance := bbApp.BankKeeper.GetBalance(postCtx, recipientAddr, appparams.BaseCoinUnit).Amount
		require.Equal(t, sdkmath.NewInt(int64(succeeded)*sendAmount), gotBalance,
			"recipient balance must reflect only the transactions that fit within Block.MaxGas")
	})

	t.Run("evm_transactions", func(t *testing.T) {
		// Each simple EVM transfer declares gasLimit = 50_000 and consumes
		// 25_000 gas (21_000 intrinsic gas floored by MinGasMultiplier 0.5 * 50_000,
		// strictly less than gasLimit). With Block.MaxGas = 80_000:
		//   - Single-counted actual gas consumption fits exactly 3 txs (3 * 25_000 = 75_000 <= 80_000).
		//   - Double-counted gas or gasLimit accounting (50_000/tx) would fail after 1 tx.
		//   - Tx 3 hits Block.MaxGas during consumeBlockGas (75_000 + 25_000 > 80_000),
		//     reverting its message execution (value transfer) after ante commits nonce 3->4.
		//   - Tx 4 short-circuits before ante because BlockGasMeter.IsOutOfGas() is already true,
		//     leaving the sender nonce at 4 (not 5).
		const blockMaxGas = int64(80_000)
		const evmTxGasLimit = uint64(50_000)
		const expectedSingleTxGas = int64(25_000)
		const transferUbadge = int64(1_000)
		transferWei := new(big.Int).Mul(big.NewInt(transferUbadge), ubadgeToWeiFactor)

		bbApp := setupSequentialBlockGasTestApp(t, blockMaxGas)
		blockTime := time.Unix(1_700_000_000, 0).UTC()
		ctx := bbApp.NewContext(false)

		ethKey, ethFrom := newFundedEVMAccount(t, bbApp, ctx)
		recipientAddr := sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address())
		ethTo := ethcommon.BytesToAddress(recipientAddr.Bytes())
		signer := ethtypes.NewEIP155Signer(evmChainID(t))

		const numTxs = 5
		rawTxs := make([][]byte, 0, numTxs)
		for nonce := uint64(0); nonce < numTxs; nonce++ {
			signed, err := ethtypes.SignTx(
				ethtypes.NewTransaction(nonce, ethTo, transferWei, evmTxGasLimit, testGasPrice, nil),
				signer,
				ethKey,
			)
			require.NoError(t, err)
			rawTxs = append(rawTxs, encodeEthTx(t, bbApp, signed, ethFrom))
		}

		res, err := bbApp.FinalizeBlock(&abci.RequestFinalizeBlock{
			Height: 1,
			Time:   blockTime,
			Txs:    rawTxs,
		})
		require.NoError(t, err)
		require.Len(t, res.TxResults, numTxs)
		_, err = bbApp.Commit()
		require.NoError(t, err)

		var cumulativeSuccessGas int64
		for i := 0; i < 3; i++ {
			txRes := res.TxResults[i]
			require.Equal(t, uint32(0), txRes.Code, "tx %d should succeed within Block.MaxGas: %s", i, txRes.Log)
			require.Equal(t, expectedSingleTxGas, txRes.GasUsed, "tx %d should consume exact single-counted EVM gas (< gasLimit)", i)
			require.Less(t, uint64(txRes.GasUsed), evmTxGasLimit)
			cumulativeSuccessGas += txRes.GasUsed
		}
		require.Equal(t, int64(75_000), cumulativeSuccessGas)

		for i := 3; i < numTxs; i++ {
			txRes := res.TxResults[i]
			require.Equal(t, sdkerrors.ErrOutOfGas.ABCICode(), txRes.Code,
				"tx %d expected ErrOutOfGas after exhausting Block.MaxGas, got code=%d log=%s",
				i, txRes.Code, txRes.Log)
		}

		postCtx := bbApp.NewContextLegacy(true, cmtproto.Header{Height: 1, Time: blockTime})
		gotRecipientBal := bbApp.BankKeeper.GetBalance(postCtx, recipientAddr, appparams.BaseCoinUnit).Amount
		require.Equal(t, sdkmath.NewInt(3*transferUbadge), gotRecipientBal,
			"recipient balance must reflect only the 3 EVM transfers that fit within Block.MaxGas")
		require.Equal(t, uint64(4), nonceOf(t, bbApp, ethFrom),
			"tx 3 ante commits before block gas exhaustion while tx 4 short-circuits before ante")
	})
}
