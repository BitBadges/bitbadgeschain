package app

import (
	"math"
	"strings"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	abci "github.com/cometbft/cometbft/abci/types"
	cmtmldsa65 "github.com/cometbft/cometbft/crypto/mldsa65"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	cryptocodec "github.com/cosmos/cosmos-sdk/crypto/codec"
	"github.com/cosmos/cosmos-sdk/crypto/hd"
	"github.com/cosmos/cosmos-sdk/crypto/keyring"
	"github.com/cosmos/cosmos-sdk/crypto/keys/ed25519"
	"github.com/cosmos/cosmos-sdk/crypto/keys/mldsa65"
	kmultisig "github.com/cosmos/cosmos-sdk/crypto/keys/multisig"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	multisigtypes "github.com/cosmos/cosmos-sdk/crypto/types/multisig"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	signingtypes "github.com/cosmos/cosmos-sdk/types/tx/signing"
	authsigning "github.com/cosmos/cosmos-sdk/x/auth/signing"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	evmante "github.com/cosmos/evm/ante"
	evmcryptocodec "github.com/cosmos/evm/crypto/codec"
	"github.com/cosmos/evm/crypto/ethsecp256k1"
	evmhd "github.com/cosmos/evm/crypto/hd"
	evmmempool "github.com/cosmos/evm/mempool"
	ethcrypto "github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	appparams "github.com/bitbadges/bitbadgeschain/app/params"
	bitbadgesclient "github.com/bitbadges/bitbadgeschain/client"
	tokenizationtypes "github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

// ============================================================================
// Unit tests for BitBadgesSigVerificationGasConsumer
// ============================================================================

func TestBitBadgesSigVerificationGasConsumer_MlDsa65(t *testing.T) {
	priv, err := mldsa65.GenPrivKey()
	require.NoError(t, err)
	pub := priv.PubKey()

	sig := signingtypes.SignatureV2{
		PubKey: pub,
		Data: &signingtypes.SingleSignatureData{
			SignMode: signingtypes.SignMode_SIGN_MODE_DIRECT,
		},
	}

	t.Run("configured_default_cost_enforces_floor", func(t *testing.T) {
		meter := storetypes.NewInfiniteGasMeter()
		params := authtypes.DefaultParams()

		err := BitBadgesSigVerificationGasConsumer(meter, sig, params)
		require.NoError(t, err)
		require.Equal(t, MinSigVerifyCostMlDsa65, meter.GasConsumed())
	})

	t.Run("below_floor_param_clamped_to_floor", func(t *testing.T) {
		meter := storetypes.NewInfiniteGasMeter()
		params := authtypes.DefaultParams()
		params.SigVerifyCostMlDsa65 = 1234

		err := BitBadgesSigVerificationGasConsumer(meter, sig, params)
		require.NoError(t, err)
		require.Equal(t, MinSigVerifyCostMlDsa65, meter.GasConsumed())
	})

	t.Run("above_floor_param_cost_respected", func(t *testing.T) {
		meter := storetypes.NewInfiniteGasMeter()
		params := authtypes.DefaultParams()
		params.SigVerifyCostMlDsa65 = 25_000

		err := BitBadgesSigVerificationGasConsumer(meter, sig, params)
		require.NoError(t, err)
		require.Equal(t, uint64(25_000), meter.GasConsumed())
	})

	t.Run("zero_param_enforces_calibrated_floor", func(t *testing.T) {
		// Pre-upgrade chains whose x/auth params predate SigVerifyCostMlDsa65
		// have SigVerifyCostMlDsa65 == 0 in store; we must enforce the calibrated floor.
		meter := storetypes.NewInfiniteGasMeter()
		params := authtypes.DefaultParams()
		params.SigVerifyCostMlDsa65 = 0

		err := BitBadgesSigVerificationGasConsumer(meter, sig, params)
		require.NoError(t, err)
		require.Equal(t, MinSigVerifyCostMlDsa65, meter.GasConsumed())
		require.GreaterOrEqual(t, meter.GasConsumed(), uint64(16_000))
	})
}

func TestBitBadgesSigVerificationGasConsumer_Multisig(t *testing.T) {
	mlPriv, err := mldsa65.GenPrivKey()
	require.NoError(t, err)
	ethPriv, err := ethsecp256k1.GenerateKey()
	require.NoError(t, err)
	secpPriv := secp256k1.GenPrivKey()

	multiPK := kmultisig.NewLegacyAminoPubKey(2, []cryptotypes.PubKey{
		mlPriv.PubKey(),
		ethPriv.PubKey(),
		secpPriv.PubKey(),
	})

	t.Run("mldsa65_plus_ethsecp256k1_exact_sum", func(t *testing.T) {
		params := authtypes.DefaultParams()
		params.SigVerifyCostMlDsa65 = 20_000

		bitArray := cryptotypes.NewCompactBitArray(3)
		bitArray.SetIndex(0, true)  // mldsa65 -> 20000
		bitArray.SetIndex(1, true)  // eth_secp256k1 -> 21000
		bitArray.SetIndex(2, false) // secp256k1 -> not signed

		sig := signingtypes.SignatureV2{
			PubKey: multiPK,
			Data: &signingtypes.MultiSignatureData{
				BitArray: bitArray,
				Signatures: []signingtypes.SignatureData{
					&signingtypes.SingleSignatureData{SignMode: signingtypes.SignMode_SIGN_MODE_LEGACY_AMINO_JSON},
					&signingtypes.SingleSignatureData{SignMode: signingtypes.SignMode_SIGN_MODE_LEGACY_AMINO_JSON},
				},
			},
		}

		meter := storetypes.NewInfiniteGasMeter()
		err := BitBadgesSigVerificationGasConsumer(meter, sig, params)
		require.NoError(t, err)
		require.Equal(t, multisigFrameGas+uint64(20_000)+evmante.Secp256k1VerifyCost, meter.GasConsumed())
	})

	t.Run("all_three_subkeys_with_zero_mldsa65_param_fallback", func(t *testing.T) {
		params := authtypes.DefaultParams()
		params.SigVerifyCostMlDsa65 = 0

		bitArray := cryptotypes.NewCompactBitArray(3)
		bitArray.SetIndex(0, true) // mldsa65 -> MinSigVerifyCostMlDsa65 (16000)
		bitArray.SetIndex(1, true) // eth_secp256k1 -> 21000
		bitArray.SetIndex(2, true) // secp256k1 -> 1000

		sig := signingtypes.SignatureV2{
			PubKey: multiPK,
			Data: &signingtypes.MultiSignatureData{
				BitArray: bitArray,
				Signatures: []signingtypes.SignatureData{
					&signingtypes.SingleSignatureData{SignMode: signingtypes.SignMode_SIGN_MODE_LEGACY_AMINO_JSON},
					&signingtypes.SingleSignatureData{SignMode: signingtypes.SignMode_SIGN_MODE_LEGACY_AMINO_JSON},
					&signingtypes.SingleSignatureData{SignMode: signingtypes.SignMode_SIGN_MODE_LEGACY_AMINO_JSON},
				},
			},
		}

		meter := storetypes.NewInfiniteGasMeter()
		err := BitBadgesSigVerificationGasConsumer(meter, sig, params)
		require.NoError(t, err)
		expected := multisigFrameGas + MinSigVerifyCostMlDsa65 + evmante.Secp256k1VerifyCost + params.SigVerifyCostSecp256k1
		require.Equal(t, expected, meter.GasConsumed())
	})

	t.Run("rejects_trailing_unused_signatures", func(t *testing.T) {
		params := authtypes.DefaultParams()

		// 1 bit set, 2 signatures supplied -> trailing unconsumed entry rejected
		oneBit := cryptotypes.NewCompactBitArray(3)
		oneBit.SetIndex(0, true)
		err := BitBadgesSigVerificationGasConsumer(storetypes.NewInfiniteGasMeter(), signingtypes.SignatureV2{
			PubKey: multiPK,
			Data: &signingtypes.MultiSignatureData{
				BitArray: oneBit,
				Signatures: []signingtypes.SignatureData{
					&signingtypes.SingleSignatureData{},
					&signingtypes.SingleSignatureData{},
				},
			},
		}, params)
		require.ErrorContains(t, err, "signature size is incorrect")

		// 0 bits set, 1 signature supplied -> trailing unconsumed entry rejected
		zeroBits := cryptotypes.NewCompactBitArray(3)
		err = BitBadgesSigVerificationGasConsumer(storetypes.NewInfiniteGasMeter(), signingtypes.SignatureV2{
			PubKey: multiPK,
			Data: &signingtypes.MultiSignatureData{
				BitArray: zeroBits,
				Signatures: []signingtypes.SignatureData{
					&signingtypes.SingleSignatureData{},
				},
			},
		}, params)
		require.ErrorContains(t, err, "signature size is incorrect")
	})

	t.Run("nested_multisig_depth_limit_and_per_frame_gas", func(t *testing.T) {
		params := authtypes.DefaultParams()
		buildNested := func(depth int) (cryptotypes.PubKey, signingtypes.SignatureData) {
			var pk cryptotypes.PubKey = secpPriv.PubKey()
			var data signingtypes.SignatureData = &signingtypes.SingleSignatureData{}
			for i := 0; i < depth; i++ {
				pk = kmultisig.NewLegacyAminoPubKey(1, []cryptotypes.PubKey{pk})
				bits := cryptotypes.NewCompactBitArray(1)
				bits.SetIndex(0, true)
				data = &signingtypes.MultiSignatureData{
					BitArray:   bits,
					Signatures: []signingtypes.SignatureData{data},
				}
			}
			return pk, data
		}

		// Depths 1..maxMultisigDepth succeed and charge multisigFrameGas per frame.
		for d := 1; d <= maxMultisigDepth; d++ {
			pk, data := buildNested(d)
			meter := storetypes.NewInfiniteGasMeter()
			err := BitBadgesSigVerificationGasConsumer(meter, signingtypes.SignatureV2{
				PubKey: pk,
				Data:   data,
			}, params)
			require.NoError(t, err, "nesting depth %d must be permitted", d)
			require.Equal(t, uint64(d)*multisigFrameGas+params.SigVerifyCostSecp256k1, meter.GasConsumed())
		}

		// Depth maxMultisigDepth+1 is rejected after metering entered frames.
		pkTooDeep, dataTooDeep := buildNested(maxMultisigDepth + 1)
		meter := storetypes.NewInfiniteGasMeter()
		err := BitBadgesSigVerificationGasConsumer(meter, signingtypes.SignatureV2{
			PubKey: pkTooDeep,
			Data:   dataTooDeep,
		}, params)
		require.ErrorContains(t, err, "nesting depth")
		require.Equal(t, uint64(maxMultisigDepth+1)*multisigFrameGas, meter.GasConsumed())

		// Trailing unused signature inside a nested inner frame is rejected.
		innerPK := kmultisig.NewLegacyAminoPubKey(1, []cryptotypes.PubKey{secpPriv.PubKey()})
		outerPK := kmultisig.NewLegacyAminoPubKey(1, []cryptotypes.PubKey{innerPK})
		innerBits := cryptotypes.NewCompactBitArray(1)
		innerBits.SetIndex(0, true)
		outerBits := cryptotypes.NewCompactBitArray(1)
		outerBits.SetIndex(0, true)
		err = BitBadgesSigVerificationGasConsumer(storetypes.NewInfiniteGasMeter(), signingtypes.SignatureV2{
			PubKey: outerPK,
			Data: &signingtypes.MultiSignatureData{
				BitArray: outerBits,
				Signatures: []signingtypes.SignatureData{
					&signingtypes.MultiSignatureData{
						BitArray: innerBits,
						Signatures: []signingtypes.SignatureData{
							&signingtypes.SingleSignatureData{},
							&signingtypes.SingleSignatureData{},
						},
					},
				},
			},
		}, params)
		require.ErrorContains(t, err, "signature size is incorrect")
	})

	t.Run("rejects_malformed_multisig_inputs_without_panic", func(t *testing.T) {
		params := authtypes.DefaultParams()

		// Non-multisig SignatureData
		err := BitBadgesSigVerificationGasConsumer(storetypes.NewInfiniteGasMeter(), signingtypes.SignatureV2{
			PubKey: multiPK,
			Data:   &signingtypes.SingleSignatureData{},
		}, params)
		require.Error(t, err)

		// Nil BitArray
		err = BitBadgesSigVerificationGasConsumer(storetypes.NewInfiniteGasMeter(), signingtypes.SignatureV2{
			PubKey: multiPK,
			Data:   &signingtypes.MultiSignatureData{BitArray: nil},
		}, params)
		require.Error(t, err)

		// Wrong BitArray size
		badBits := cryptotypes.NewCompactBitArray(5)
		badBits.SetIndex(0, true)
		err = BitBadgesSigVerificationGasConsumer(storetypes.NewInfiniteGasMeter(), signingtypes.SignatureV2{
			PubKey: multiPK,
			Data:   &signingtypes.MultiSignatureData{BitArray: badBits},
		}, params)
		require.ErrorContains(t, err, "bit array size is incorrect")

		// More set bits than signatures
		shortBits := cryptotypes.NewCompactBitArray(3)
		shortBits.SetIndex(0, true)
		shortBits.SetIndex(1, true)
		err = BitBadgesSigVerificationGasConsumer(storetypes.NewInfiniteGasMeter(), signingtypes.SignatureV2{
			PubKey: multiPK,
			Data: &signingtypes.MultiSignatureData{
				BitArray:   shortBits,
				Signatures: []signingtypes.SignatureData{&signingtypes.SingleSignatureData{}},
			},
		}, params)
		require.ErrorContains(t, err, "signature size is incorrect")
	})
}

func TestBitBadgesSigVerificationGasConsumer_DelegatedKeyTypes(t *testing.T) {
	params := authtypes.DefaultParams()

	t.Run("eth_secp256k1_unchanged", func(t *testing.T) {
		ethPriv, err := ethsecp256k1.GenerateKey()
		require.NoError(t, err)
		meter := storetypes.NewInfiniteGasMeter()
		err = BitBadgesSigVerificationGasConsumer(meter, signingtypes.SignatureV2{PubKey: ethPriv.PubKey()}, params)
		require.NoError(t, err)
		require.Equal(t, evmante.Secp256k1VerifyCost, meter.GasConsumed())
	})

	t.Run("secp256k1_unchanged", func(t *testing.T) {
		secpPriv := secp256k1.GenPrivKey()
		meter := storetypes.NewInfiniteGasMeter()
		err := BitBadgesSigVerificationGasConsumer(meter, signingtypes.SignatureV2{PubKey: secpPriv.PubKey()}, params)
		require.NoError(t, err)
		require.Equal(t, params.SigVerifyCostSecp256k1, meter.GasConsumed())
	})

	t.Run("ed25519_rejected_after_consuming_gas", func(t *testing.T) {
		edPriv := ed25519.GenPrivKey()
		meter := storetypes.NewInfiniteGasMeter()
		err := BitBadgesSigVerificationGasConsumer(meter, signingtypes.SignatureV2{PubKey: edPriv.PubKey()}, params)
		require.ErrorIs(t, err, sdkerrors.ErrInvalidPubKey)
		require.Equal(t, params.SigVerifyCostED25519, meter.GasConsumed())
	})

	t.Run("nil_pubkey_rejected", func(t *testing.T) {
		meter := storetypes.NewInfiniteGasMeter()
		err := BitBadgesSigVerificationGasConsumer(meter, signingtypes.SignatureV2{PubKey: nil}, params)
		require.ErrorIs(t, err, sdkerrors.ErrInvalidPubKey)
	})
}

// ============================================================================
// End-to-End Chain Execution Tests (AnteHandler + FinalizeBlock + Commit)
// ============================================================================

func newTestKeyring(t *testing.T) keyring.Keyring {
	t.Helper()
	registry := codectypes.NewInterfaceRegistry()
	cryptocodec.RegisterInterfaces(registry)
	evmcryptocodec.RegisterInterfaces(registry)
	cdc := codec.NewProtoCodec(registry)
	return keyring.NewInMemory(cdc, bitbadgesclient.BitBadgesKeyringOption())
}

func fundCosmosAccount(t *testing.T, bbApp *App, ctx sdk.Context, addr sdk.AccAddress, amount int64) {
	t.Helper()
	funds := sdk.NewCoins(sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(amount)))
	require.NoError(t, bbApp.BankKeeper.MintCoins(ctx, "mint", funds))
	require.NoError(t, bbApp.BankKeeper.SendCoinsFromModuleToAccount(ctx, "mint", addr, funds))
}

func buildAndSignDirectTxWithKeyring(
	t *testing.T,
	bbApp *App,
	ctx sdk.Context,
	kr keyring.Keyring,
	signerAddr sdk.AccAddress,
	pub cryptotypes.PubKey,
	chainID string,
	accNum, seq uint64,
	gasLimit uint64,
	feeAmt int64,
	msgs ...sdk.Msg,
) (sdk.Tx, []byte) {
	t.Helper()

	builder := bbApp.txConfig.NewTxBuilder()
	require.NoError(t, builder.SetMsgs(msgs...))
	builder.SetGasLimit(gasLimit)
	builder.SetFeeAmount(sdk.NewCoins(sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(feeAmt))))

	sigV2 := signingtypes.SignatureV2{
		PubKey: pub,
		Data: &signingtypes.SingleSignatureData{
			SignMode: signingtypes.SignMode_SIGN_MODE_DIRECT,
		},
		Sequence: seq,
	}
	require.NoError(t, builder.SetSignatures(sigV2))

	signerData := authsigning.SignerData{
		Address:       signerAddr.String(),
		ChainID:       chainID,
		AccountNumber: accNum,
		Sequence:      seq,
		PubKey:        pub,
	}
	signBytes, err := authsigning.GetSignBytesAdapter(
		ctx,
		bbApp.txConfig.SignModeHandler(),
		signingtypes.SignMode_SIGN_MODE_DIRECT,
		signerData,
		builder.GetTx(),
	)
	require.NoError(t, err)

	sigBytes, _, err := kr.SignByAddress(signerAddr, signBytes, signingtypes.SignMode_SIGN_MODE_DIRECT)
	require.NoError(t, err)

	sigV2.Data = &signingtypes.SingleSignatureData{
		SignMode:  signingtypes.SignMode_SIGN_MODE_DIRECT,
		Signature: sigBytes,
	}
	require.NoError(t, builder.SetSignatures(sigV2))

	tx := builder.GetTx()
	raw, err := bbApp.txConfig.TxEncoder()(tx)
	require.NoError(t, err)
	return tx, raw
}

func deliverCosmosBlock(t *testing.T, bbApp *App, height int64, blockTime time.Time, txBytes ...[]byte) []*abci.ExecTxResult {
	t.Helper()
	res, err := bbApp.FinalizeBlock(&abci.RequestFinalizeBlock{
		Height: height,
		Time:   blockTime,
		Txs:    txBytes,
	})
	require.NoError(t, err)
	require.Len(t, res.TxResults, len(txBytes))
	_, err = bbApp.Commit()
	require.NoError(t, err)
	return res.TxResults
}

func TestMLDSA65AccountEndToEnd(t *testing.T) {
	bbApp := Setup(false)
	blockTime := time.Unix(1_700_000_000, 0).UTC()
	ctx := bbApp.NewContext(false)

	kr := newTestKeyring(t)

	// 1. Generate ML-DSA-65 key via BitBadgesKeyringOption() and verify bb1... address
	rec, _, err := kr.NewMnemonic(
		"pq-alice",
		keyring.English,
		hd.CreateHDPath(sdk.GetConfig().GetCoinType(), 0, 0).String(),
		"",
		hd.MlDsa65,
	)
	require.NoError(t, err)

	aliceAddr, err := rec.GetAddress()
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(aliceAddr.String(), AccountAddressPrefix+"1"),
		"expected %s1... bech32 address, got %s", AccountAddressPrefix, aliceAddr.String())

	alicePub, err := rec.GetPubKey()
	require.NoError(t, err)
	require.IsType(t, &mldsa65.PubKey{}, alicePub)

	// Recipient (also ML-DSA-65 to verify ML-DSA-65 -> ML-DSA-65 transfers)
	bobRec, _, err := kr.NewMnemonic(
		"pq-bob",
		keyring.English,
		hd.CreateHDPath(sdk.GetConfig().GetCoinType(), 0, 1).String(),
		"",
		hd.MlDsa65,
	)
	require.NoError(t, err)
	bobAddr, err := bobRec.GetAddress()
	require.NoError(t, err)

	// Fund Alice with ubadge (9-decimal native denom)
	const initialFunding = int64(5_000_000_000_000)
	fundCosmosAccount(t, bbApp, ctx, aliceAddr, initialFunding)

	aliceAcc := bbApp.AccountKeeper.GetAccount(ctx, aliceAddr)
	require.NotNil(t, aliceAcc)
	require.Nil(t, aliceAcc.GetPubKey(), "freshly funded account should have nil pubkey before first tx")

	// 2. Execute x/bank MsgSend signed by ML-DSA-65 through FULL AnteHandler + FinalizeBlock
	const sendAmount = int64(123_456_789)
	const gasLimit = uint64(400_000)
	const feeAmount = int64(10 * 400_000)

	sendMsg := banktypes.NewMsgSend(
		aliceAddr,
		bobAddr,
		sdk.NewCoins(sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(sendAmount))),
	)
	_, sendTxBytes := buildAndSignDirectTxWithKeyring(
		t, bbApp, ctx, kr, aliceAddr, alicePub,
		bbApp.ChainID(), aliceAcc.GetAccountNumber(), aliceAcc.GetSequence(),
		gasLimit, feeAmount, sendMsg,
	)

	res := deliverCosmosBlock(t, bbApp, 1, blockTime, sendTxBytes)
	require.Equal(t, uint32(0), res[0].Code, "ML-DSA-65 bank MsgSend failed: %s", res[0].Log)

	// Verify state mutations: balances, persisted ML-DSA-65 pubkey, incremented sequence
	postBlock1Ctx := bbApp.NewContextLegacy(true, cmtproto.Header{Height: 1, Time: blockTime})
	bobBal := bbApp.BankKeeper.GetBalance(postBlock1Ctx, bobAddr, appparams.BaseCoinUnit)
	require.Equal(t, sdkmath.NewInt(sendAmount), bobBal.Amount)

	aliceAccAfter1 := bbApp.AccountKeeper.GetAccount(postBlock1Ctx, aliceAddr)
	require.NotNil(t, aliceAccAfter1)
	require.IsType(t, &mldsa65.PubKey{}, aliceAccAfter1.GetPubKey(), "SetPubKeyDecorator must persist *mldsa65.PubKey")
	require.True(t, alicePub.Equals(aliceAccAfter1.GetPubKey()))
	require.Equal(t, uint64(1), aliceAccAfter1.GetSequence())

	// 3. Execute x/tokenization MsgUniversalUpdateCollection (create collection #1)
	createCollMsg := &tokenizationtypes.MsgUniversalUpdateCollection{
		Creator:             aliceAddr.String(),
		CollectionId:        sdkmath.ZeroUint(),
		UpdateValidTokenIds: true,
		ValidTokenIds: []*tokenizationtypes.UintRange{
			{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)},
		},
		UpdateManager:               true,
		Manager:                     aliceAddr.String(),
		UpdateCollectionPermissions: true,
		CollectionPermissions:       &tokenizationtypes.CollectionPermissions{},
		UpdateCollectionMetadata:    true,
		CollectionMetadata:          &tokenizationtypes.CollectionMetadata{Uri: "ipfs://mldsa65-test"},
		UpdateCustomData:            true,
		CustomData:                  "mldsa65-collection",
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
				InitiatedByListId: aliceAddr.String(),
				TransferTimes:     []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}},
				TokenIds:          []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
				OwnershipTimes:    []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}},
				ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					OverridesToIncomingApprovals:   true,
				},
			},
		},
	}

	const tokGasLimit = uint64(1_000_000)
	const tokFeeAmount = int64(10 * 1_000_000)
	_, createCollTxBytes := buildAndSignDirectTxWithKeyring(
		t, bbApp, postBlock1Ctx, kr, aliceAddr, alicePub,
		bbApp.ChainID(), aliceAccAfter1.GetAccountNumber(), aliceAccAfter1.GetSequence(),
		tokGasLimit, tokFeeAmount, createCollMsg,
	)

	res2 := deliverCosmosBlock(t, bbApp, 2, blockTime.Add(5*time.Second), createCollTxBytes)
	require.Equal(t, uint32(0), res2[0].Code, "ML-DSA-65 MsgUniversalUpdateCollection failed: %s", res2[0].Log)

	postBlock2Ctx := bbApp.NewContextLegacy(true, cmtproto.Header{Height: 2, Time: blockTime.Add(5 * time.Second)})
	collResp, err := bbApp.TokenizationKeeper.GetCollection(postBlock2Ctx, &tokenizationtypes.QueryGetCollectionRequest{
		CollectionId: "1",
	})
	require.NoError(t, err)
	require.Equal(t, aliceAddr.String(), collResp.Collection.Manager)
	require.Equal(t, "mldsa65-collection", collResp.Collection.CustomData)

	aliceAccAfter2 := bbApp.AccountKeeper.GetAccount(postBlock2Ctx, aliceAddr)
	require.Equal(t, uint64(2), aliceAccAfter2.GetSequence())

	// 4. Execute x/tokenization MsgTransferTokens (mint token #1 from Mint -> Bob)
	transferMsg := &tokenizationtypes.MsgTransferTokens{
		Creator:      aliceAddr.String(),
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*tokenizationtypes.Transfer{
			{
				From:        tokenizationtypes.MintAddress,
				ToAddresses: []string{bobAddr.String()},
				Balances: []*tokenizationtypes.Balance{
					{
						Amount:         sdkmath.NewUint(5),
						TokenIds:       []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
						OwnershipTimes: []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}},
					},
				},
				PrioritizedApprovals: []*tokenizationtypes.ApprovalIdentifierDetails{
					{
						ApprovalId:    "mint-all",
						ApprovalLevel: "collection",
					},
				},
			},
		},
	}

	_, transferTxBytes := buildAndSignDirectTxWithKeyring(
		t, bbApp, postBlock2Ctx, kr, aliceAddr, alicePub,
		bbApp.ChainID(), aliceAccAfter2.GetAccountNumber(), aliceAccAfter2.GetSequence(),
		tokGasLimit, tokFeeAmount, transferMsg,
	)

	res3 := deliverCosmosBlock(t, bbApp, 3, blockTime.Add(10*time.Second), transferTxBytes)
	require.Equal(t, uint32(0), res3[0].Code, "ML-DSA-65 MsgTransferTokens failed: %s", res3[0].Log)

	postBlock3Ctx := bbApp.NewContextLegacy(true, cmtproto.Header{Height: 3, Time: blockTime.Add(10 * time.Second)})
	balResp, err := bbApp.TokenizationKeeper.GetBalance(postBlock3Ctx, &tokenizationtypes.QueryGetBalanceRequest{
		CollectionId: "1",
		Address:      bobAddr.String(),
	})
	require.NoError(t, err)
	require.Len(t, balResp.Balance.Balances, 1)
	require.Equal(t, sdkmath.NewUint(5), balResp.Balance.Balances[0].Amount)
}

func TestMLDSA65SignatureRejection(t *testing.T) {
	bbApp := Setup(false)
	blockTime := time.Unix(1_700_000_000, 0).UTC()
	ctx := bbApp.NewContextLegacy(false, cmtproto.Header{Height: 1, Time: blockTime, ChainID: bbApp.ChainID()})

	kr := newTestKeyring(t)

	aliceRec, _, err := kr.NewMnemonic("alice", keyring.English, hd.CreateHDPath(sdk.GetConfig().GetCoinType(), 0, 0).String(), "", hd.MlDsa65)
	require.NoError(t, err)
	aliceAddr, err := aliceRec.GetAddress()
	require.NoError(t, err)
	alicePub, err := aliceRec.GetPubKey()
	require.NoError(t, err)

	attackerRec, _, err := kr.NewMnemonic("attacker", keyring.English, hd.CreateHDPath(sdk.GetConfig().GetCoinType(), 0, 1).String(), "", hd.MlDsa65)
	require.NoError(t, err)
	attackerAddr, err := attackerRec.GetAddress()
	require.NoError(t, err)

	recipientAddr := sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address())
	fundCosmosAccount(t, bbApp, ctx, aliceAddr, 5_000_000_000_000)

	acc := bbApp.AccountKeeper.GetAccount(ctx, aliceAddr)
	require.NotNil(t, acc)

	const gasLimit = uint64(400_000)
	const feeAmount = int64(10 * 400_000)
	sendMsg := banktypes.NewMsgSend(
		aliceAddr,
		recipientAddr,
		sdk.NewCoins(sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(1_000))),
	)

	t.Run("tampered_payload_rejected", func(t *testing.T) {
		tamperCtx, _ := ctx.CacheContext()
		signedTx, _ := buildAndSignDirectTxWithKeyring(
			t, bbApp, tamperCtx, kr, aliceAddr, alicePub,
			tamperCtx.ChainID(), acc.GetAccountNumber(), acc.GetSequence(),
			gasLimit, feeAmount, sendMsg,
		)

		wrapped, err := bbApp.txConfig.WrapTxBuilder(signedTx)
		require.NoError(t, err)
		wrapped.SetMemo("tampered-after-signing")

		_, err = bbApp.AnteHandler()(tamperCtx, wrapped.GetTx(), false)
		require.Error(t, err)
		require.ErrorContains(t, err, "signature verification failed")
	})

	t.Run("tampered_signature_bytes_rejected", func(t *testing.T) {
		tamperCtx, _ := ctx.CacheContext()
		signedTx, _ := buildAndSignDirectTxWithKeyring(
			t, bbApp, tamperCtx, kr, aliceAddr, alicePub,
			tamperCtx.ChainID(), acc.GetAccountNumber(), acc.GetSequence(),
			gasLimit, feeAmount, sendMsg,
		)

		sigs, err := signedTx.(authsigning.SigVerifiableTx).GetSignaturesV2()
		require.NoError(t, err)
		single := sigs[0].Data.(*signingtypes.SingleSignatureData)
		corrupted := append([]byte(nil), single.Signature...)
		corrupted[0] ^= 0xff
		sigs[0].Data = &signingtypes.SingleSignatureData{
			SignMode:  signingtypes.SignMode_SIGN_MODE_DIRECT,
			Signature: corrupted,
		}

		wrapped, err := bbApp.txConfig.WrapTxBuilder(signedTx)
		require.NoError(t, err)
		require.NoError(t, wrapped.SetSignatures(sigs...))

		_, err = bbApp.AnteHandler()(tamperCtx, wrapped.GetTx(), false)
		require.Error(t, err)
		require.ErrorContains(t, err, "signature verification failed")
	})

	t.Run("wrong_mldsa65_key_signing_for_account_rejected", func(t *testing.T) {
		wrongKeyCtx, _ := ctx.CacheContext()
		builder := bbApp.txConfig.NewTxBuilder()
		require.NoError(t, builder.SetMsgs(sendMsg))
		builder.SetGasLimit(gasLimit)
		builder.SetFeeAmount(sdk.NewCoins(sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(feeAmount))))

		sigV2 := signingtypes.SignatureV2{
			PubKey:   alicePub,
			Data:     &signingtypes.SingleSignatureData{SignMode: signingtypes.SignMode_SIGN_MODE_DIRECT},
			Sequence: acc.GetSequence(),
		}
		require.NoError(t, builder.SetSignatures(sigV2))

		signerData := authsigning.SignerData{
			Address:       aliceAddr.String(),
			ChainID:       wrongKeyCtx.ChainID(),
			AccountNumber: acc.GetAccountNumber(),
			Sequence:      acc.GetSequence(),
			PubKey:        alicePub,
		}
		signBytes, err := authsigning.GetSignBytesAdapter(
			wrongKeyCtx,
			bbApp.txConfig.SignModeHandler(),
			signingtypes.SignMode_SIGN_MODE_DIRECT,
			signerData,
			builder.GetTx(),
		)
		require.NoError(t, err)

		// Sign with attacker's ML-DSA-65 private key while presenting Alice's pubkey
		attackerSig, _, err := kr.SignByAddress(attackerAddr, signBytes, signingtypes.SignMode_SIGN_MODE_DIRECT)
		require.NoError(t, err)
		sigV2.Data = &signingtypes.SingleSignatureData{
			SignMode:  signingtypes.SignMode_SIGN_MODE_DIRECT,
			Signature: attackerSig,
		}
		require.NoError(t, builder.SetSignatures(sigV2))

		_, err = bbApp.AnteHandler()(wrongKeyCtx, builder.GetTx(), false)
		require.Error(t, err)
		require.ErrorContains(t, err, "signature verification failed")
	})

	t.Run("ecdsa_eip712_style_signature_rejected_for_mldsa65_account", func(t *testing.T) {
		eipCtx, _ := ctx.CacheContext()
		builder := bbApp.txConfig.NewTxBuilder()
		require.NoError(t, builder.SetMsgs(sendMsg))
		builder.SetGasLimit(gasLimit)
		builder.SetFeeAmount(sdk.NewCoins(sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(feeAmount))))

		// Produce a 65-byte ECDSA signature and attach it to Alice's ML-DSA-65 key
		ethPriv, err := ethsecp256k1.GenerateKey()
		require.NoError(t, err)
		fakeHash := ethcrypto.Keccak256([]byte("eip712-payload"))
		ecdsaSig, err := ethPriv.Sign(fakeHash)
		require.NoError(t, err)
		ecdsaSig[ethcrypto.RecoveryIDOffset] += 27

		sigV2 := signingtypes.SignatureV2{
			PubKey: alicePub,
			Data: &signingtypes.SingleSignatureData{
				SignMode:  signingtypes.SignMode_SIGN_MODE_LEGACY_AMINO_JSON,
				Signature: ecdsaSig,
			},
			Sequence: acc.GetSequence(),
		}
		require.NoError(t, builder.SetSignatures(sigV2))

		_, err = bbApp.AnteHandler()(eipCtx, builder.GetTx(), false)
		require.Error(t, err)
		require.ErrorContains(t, err, "signature verification failed")
	})

	t.Run("zero_mldsa65_gas_param_in_store_still_charges_default_cost", func(t *testing.T) {
		runAnteWithMlDsaCost := func(cost uint64) uint64 {
			c, _ := ctx.CacheContext()
			params := bbApp.AccountKeeper.GetParams(c)
			params.SigVerifyCostMlDsa65 = cost
			require.NoError(t, bbApp.AccountKeeper.Params.Set(c, params))

			signedTx, _ := buildAndSignDirectTxWithKeyring(
				t, bbApp, c, kr, aliceAddr, alicePub,
				c.ChainID(), acc.GetAccountNumber(), acc.GetSequence(),
				gasLimit, feeAmount, sendMsg,
			)
			resCtx, err := bbApp.AnteHandler()(c, signedTx, false)
			require.NoError(t, err)
			return resCtx.GasMeter().GasConsumed()
		}

		gasAtZero := runAnteWithMlDsaCost(0)
		gasAtFloor := runAnteWithMlDsaCost(MinSigVerifyCostMlDsa65)
		// 20000 and 21000 both encode as 3-byte protobuf varints, so their KVStore
		// Params read cost is identical and the delta is purely the sig-verify cost.
		gasAt20k := runAnteWithMlDsaCost(20_000)
		gasAt21k := runAnteWithMlDsaCost(21_000)

		require.Equal(t, uint64(1000), gasAt21k-gasAt20k,
			"raising SigVerifyCostMlDsa65 above floor by 1000 must raise ante gas by exactly 1000")

		// Proto3 omits SigVerifyCostMlDsa65==0 (3 bytes shorter per Params read,
		// i.e. ~27 gas across ante reads). Without the floor to
		// MinSigVerifyCostMlDsa65 (16000), gasAtFloor - gasAtZero would be >= 16000.
		require.GreaterOrEqual(t, gasAtFloor, gasAtZero)
		require.Less(t, gasAtFloor-gasAtZero, MinSigVerifyCostMlDsa65,
			"zero stored SigVerifyCostMlDsa65 must still charge MinSigVerifyCostMlDsa65 (%d), not 0 (delta was %d)",
			MinSigVerifyCostMlDsa65, gasAtFloor-gasAtZero)
	})

	t.Run("tampered_tx_in_finalize_block_leaves_state_unchanged", func(t *testing.T) {
		signedTx, _ := buildAndSignDirectTxWithKeyring(
			t, bbApp, ctx, kr, aliceAddr, alicePub,
			bbApp.ChainID(), acc.GetAccountNumber(), acc.GetSequence(),
			gasLimit, feeAmount, sendMsg,
		)
		wrapped, err := bbApp.txConfig.WrapTxBuilder(signedTx)
		require.NoError(t, err)
		wrapped.SetMemo("bad-block-tx")
		badRaw, err := bbApp.txConfig.TxEncoder()(wrapped.GetTx())
		require.NoError(t, err)

		res := deliverCosmosBlock(t, bbApp, 1, blockTime, badRaw)
		require.NotEqual(t, uint32(0), res[0].Code, "tampered ML-DSA-65 tx must fail FinalizeBlock")
		require.Contains(t, res[0].Log, "signature verification failed")

		afterCtx := bbApp.NewContextLegacy(true, cmtproto.Header{Height: 1, Time: blockTime})
		require.True(t, bbApp.BankKeeper.GetBalance(afterCtx, recipientAddr, appparams.BaseCoinUnit).Amount.IsZero(),
			"failed ML-DSA-65 tx must not mutate recipient balance")
	})
}

func TestMLDSA65HybridMultisigEndToEnd(t *testing.T) {
	bbApp := Setup(false)
	blockTime := time.Unix(1_700_000_000, 0).UTC()
	ctx := bbApp.NewContext(false)

	mlPriv, err := mldsa65.GenPrivKey()
	require.NoError(t, err)
	secpPriv := secp256k1.GenPrivKey()

	multiPK := kmultisig.NewLegacyAminoPubKey(2, []cryptotypes.PubKey{
		mlPriv.PubKey(),
		secpPriv.PubKey(),
	})
	multiAddr := sdk.AccAddress(multiPK.Address())
	recipientAddr := sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address())

	fundCosmosAccount(t, bbApp, ctx, multiAddr, 5_000_000_000_000)
	acc := bbApp.AccountKeeper.GetAccount(ctx, multiAddr)
	require.NotNil(t, acc)

	const sendAmount = int64(55_000)
	const gasLimit = uint64(500_000)
	const feeAmount = int64(10 * 500_000)
	sendMsg := banktypes.NewMsgSend(
		multiAddr,
		recipientAddr,
		sdk.NewCoins(sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(sendAmount))),
	)

	builder := bbApp.txConfig.NewTxBuilder()
	require.NoError(t, builder.SetMsgs(sendMsg))
	builder.SetGasLimit(gasLimit)
	builder.SetFeeAmount(sdk.NewCoins(sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(feeAmount))))

	signMode := signingtypes.SignMode_SIGN_MODE_LEGACY_AMINO_JSON
	placeholderSig := signingtypes.SignatureV2{
		PubKey:   multiPK,
		Data:     multisigtypes.NewMultisig(2),
		Sequence: acc.GetSequence(),
	}
	require.NoError(t, builder.SetSignatures(placeholderSig))

	signerData := authsigning.SignerData{
		Address:       multiAddr.String(),
		ChainID:       bbApp.ChainID(),
		AccountNumber: acc.GetAccountNumber(),
		Sequence:      acc.GetSequence(),
		PubKey:        multiPK,
	}
	signBytes, err := authsigning.GetSignBytesAdapter(ctx, bbApp.txConfig.SignModeHandler(), signMode, signerData, builder.GetTx())
	require.NoError(t, err)

	mlSig, err := mlPriv.Sign(signBytes)
	require.NoError(t, err)
	secpSig, err := secpPriv.Sign(signBytes)
	require.NoError(t, err)

	multiSigData := multisigtypes.NewMultisig(2)
	require.NoError(t, multisigtypes.AddSignatureV2(multiSigData, signingtypes.SignatureV2{
		PubKey:   mlPriv.PubKey(),
		Data:     &signingtypes.SingleSignatureData{SignMode: signMode, Signature: mlSig},
		Sequence: acc.GetSequence(),
	}, multiPK.GetPubKeys()))
	require.NoError(t, multisigtypes.AddSignatureV2(multiSigData, signingtypes.SignatureV2{
		PubKey:   secpPriv.PubKey(),
		Data:     &signingtypes.SingleSignatureData{SignMode: signMode, Signature: secpSig},
		Sequence: acc.GetSequence(),
	}, multiPK.GetPubKeys()))

	require.NoError(t, builder.SetSignatures(signingtypes.SignatureV2{
		PubKey:   multiPK,
		Data:     multiSigData,
		Sequence: acc.GetSequence(),
	}))

	txBytes, err := bbApp.txConfig.TxEncoder()(builder.GetTx())
	require.NoError(t, err)

	res := deliverCosmosBlock(t, bbApp, 1, blockTime, txBytes)
	require.Equal(t, uint32(0), res[0].Code, "ML-DSA-65 + secp256k1 hybrid multisig tx failed: %s", res[0].Log)

	postCtx := bbApp.NewContextLegacy(true, cmtproto.Header{Height: 1, Time: blockTime})
	require.Equal(t, sdkmath.NewInt(sendAmount), bbApp.BankKeeper.GetBalance(postCtx, recipientAddr, appparams.BaseCoinUnit).Amount)
}

func TestMLDSA65PlusEthSecp256k1HybridMultisig(t *testing.T) {
	bbApp := Setup(false)
	blockTime := time.Unix(1_700_000_000, 0).UTC()
	ctx := bbApp.NewContext(false)

	mlPriv, err := mldsa65.GenPrivKey()
	require.NoError(t, err)
	ethPriv, err := ethsecp256k1.GenerateKey()
	require.NoError(t, err)

	multiPK := kmultisig.NewLegacyAminoPubKey(2, []cryptotypes.PubKey{
		mlPriv.PubKey(),
		ethPriv.PubKey(),
	})

	// Address derivation must succeed without panicking on kmultisig.AminoCdc.
	var multiAddr sdk.AccAddress
	require.NotPanics(t, func() {
		multiAddr = sdk.AccAddress(multiPK.Address())
	})
	require.Len(t, multiAddr, 20)

	recipientAddr := sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address())
	fundCosmosAccount(t, bbApp, ctx, multiAddr, 5_000_000_000_000)
	acc := bbApp.AccountKeeper.GetAccount(ctx, multiAddr)
	require.NotNil(t, acc)

	const sendAmount = int64(77_000)
	const gasLimit = uint64(500_000)
	const feeAmount = int64(10 * 500_000)
	sendMsg := banktypes.NewMsgSend(
		multiAddr,
		recipientAddr,
		sdk.NewCoins(sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(sendAmount))),
	)

	builder := bbApp.txConfig.NewTxBuilder()
	require.NoError(t, builder.SetMsgs(sendMsg))
	builder.SetGasLimit(gasLimit)
	builder.SetFeeAmount(sdk.NewCoins(sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(feeAmount))))

	signMode := signingtypes.SignMode_SIGN_MODE_LEGACY_AMINO_JSON
	require.NoError(t, builder.SetSignatures(signingtypes.SignatureV2{
		PubKey:   multiPK,
		Data:     multisigtypes.NewMultisig(2),
		Sequence: acc.GetSequence(),
	}))

	signerData := authsigning.SignerData{
		Address:       multiAddr.String(),
		ChainID:       bbApp.ChainID(),
		AccountNumber: acc.GetAccountNumber(),
		Sequence:      acc.GetSequence(),
		PubKey:        multiPK,
	}
	signBytes, err := authsigning.GetSignBytesAdapter(ctx, bbApp.txConfig.SignModeHandler(), signMode, signerData, builder.GetTx())
	require.NoError(t, err)

	mlSig, err := mlPriv.Sign(signBytes)
	require.NoError(t, err)
	ethSig, err := ethPriv.Sign(signBytes)
	require.NoError(t, err)

	multiSigData := multisigtypes.NewMultisig(2)
	require.NoError(t, multisigtypes.AddSignatureV2(multiSigData, signingtypes.SignatureV2{
		PubKey:   mlPriv.PubKey(),
		Data:     &signingtypes.SingleSignatureData{SignMode: signMode, Signature: mlSig},
		Sequence: acc.GetSequence(),
	}, multiPK.GetPubKeys()))
	require.NoError(t, multisigtypes.AddSignatureV2(multiSigData, signingtypes.SignatureV2{
		PubKey:   ethPriv.PubKey(),
		Data:     &signingtypes.SingleSignatureData{SignMode: signMode, Signature: ethSig},
		Sequence: acc.GetSequence(),
	}, multiPK.GetPubKeys()))

	require.NoError(t, builder.SetSignatures(signingtypes.SignatureV2{
		PubKey:   multiPK,
		Data:     multiSigData,
		Sequence: acc.GetSequence(),
	}))

	tx := builder.GetTx()
	txBytes, err := bbApp.txConfig.TxEncoder()(tx)
	require.NoError(t, err)

	// Verify AnteHandler succeeds on a cached context before FinalizeBlock.
	anteCtx, _ := ctx.WithBlockHeight(1).WithChainID(bbApp.ChainID()).WithTxBytes(txBytes).WithGasMeter(storetypes.NewGasMeter(gasLimit)).CacheContext()
	_, err = bbApp.AnteHandler()(anteCtx, tx, false)
	require.NoError(t, err)

	// Deliver in FinalizeBlock and verify balance transfer.
	res := deliverCosmosBlock(t, bbApp, 1, blockTime, txBytes)
	require.Equal(t, uint32(0), res[0].Code, "ML-DSA-65 + eth_secp256k1 hybrid multisig tx failed: %s", res[0].Log)

	postCtx := bbApp.NewContextLegacy(true, cmtproto.Header{Height: 1, Time: blockTime})
	require.Equal(t, sdkmath.NewInt(sendAmount), bbApp.BankKeeper.GetBalance(postCtx, recipientAddr, appparams.BaseCoinUnit).Amount)
}

func TestValidatePubKeyDecorator_RejectsMalformedKeysWithoutPanic(t *testing.T) {
	bbApp := Setup(false)
	ctx := bbApp.NewContext(false)

	mlPriv, err := mldsa65.GenPrivKey()
	require.NoError(t, err)
	senderAddr := sdk.AccAddress(mlPriv.PubKey().Address())
	recipientAddr := sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address())
	fundCosmosAccount(t, bbApp, ctx, senderAddr, 5_000_000_000_000)

	sendMsg := banktypes.NewMsgSend(
		senderAddr,
		recipientAddr,
		sdk.NewCoins(sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(1_000))),
	)

	makeTxWithPubKey := func(pk cryptotypes.PubKey) (sdk.Tx, []byte) {
		builder := bbApp.txConfig.NewTxBuilder()
		require.NoError(t, builder.SetMsgs(sendMsg))
		builder.SetGasLimit(300_000)
		builder.SetFeeAmount(sdk.NewCoins(sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(3_000_000))))
		require.NoError(t, builder.SetSignatures(signingtypes.SignatureV2{
			PubKey: pk,
			Data: &signingtypes.SingleSignatureData{
				SignMode:  signingtypes.SignMode_SIGN_MODE_DIRECT,
				Signature: []byte{1, 2, 3},
			},
			Sequence: 0,
		}))
		tx := builder.GetTx()
		bz, err := bbApp.txConfig.TxEncoder()(tx)
		require.NoError(t, err)
		return tx, bz
	}

	malformedKeys := []struct {
		name string
		pk   cryptotypes.PubKey
	}{
		{
			name: "short_mldsa65_pubkey",
			pk:   &mldsa65.PubKey{Key: []byte{1, 2, 3, 4}},
		},
		{
			name: "empty_mldsa65_pubkey",
			pk:   &mldsa65.PubKey{Key: nil},
		},
		{
			name: "short_ethsecp256k1_pubkey",
			pk:   &ethsecp256k1.PubKey{Key: []byte{1, 2, 3}},
		},
		{
			name: "multisig_with_short_mldsa65_subkey",
			pk: kmultisig.NewLegacyAminoPubKey(1, []cryptotypes.PubKey{
				&mldsa65.PubKey{Key: []byte{9, 9, 9}},
			}),
		},
		{
			name: "multisig_with_nil_subkey",
			pk: &kmultisig.LegacyAminoPubKey{
				Threshold: 1,
				PubKeys:   []*codectypes.Any{{}},
			},
		},
		{
			name: "multisig_with_zero_threshold",
			pk: func() cryptotypes.PubKey {
				anyPK, err := codectypes.NewAnyWithValue(mlPriv.PubKey())
				require.NoError(t, err)
				return &kmultisig.LegacyAminoPubKey{
					Threshold: 0,
					PubKeys:   []*codectypes.Any{anyPK},
				}
			}(),
		},
	}

	for _, tc := range malformedKeys {
		t.Run(tc.name, func(t *testing.T) {
			tx, bz := makeTxWithPubKey(tc.pk)
			anteCtx, _ := ctx.WithTxBytes(bz).WithGasMeter(storetypes.NewGasMeter(300_000)).CacheContext()
			var anteErr error
			require.NotPanics(t, func() {
				_, anteErr = bbApp.AnteHandler()(anteCtx, tx, false)
			})
			require.Error(t, anteErr)
			require.ErrorIs(t, anteErr, sdkerrors.ErrInvalidPubKey)
		})
	}
}

func TestMempoolCosmosRecheckerWithTxBytes(t *testing.T) {
	bbApp := Setup(false)
	ctx := bbApp.NewContext(false)

	kr := newTestKeyring(t)
	rec, _, err := kr.NewMnemonic(
		"pq-mempool-recheck",
		keyring.English,
		hd.CreateHDPath(sdk.GetConfig().GetCoinType(), 0, 0).String(),
		"",
		hd.MlDsa65,
	)
	require.NoError(t, err)
	senderAddr, err := rec.GetAddress()
	require.NoError(t, err)
	senderPub, err := rec.GetPubKey()
	require.NoError(t, err)

	recipientAddr := sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address())
	fundCosmosAccount(t, bbApp, ctx, senderAddr, 5_000_000_000_000)
	acc := bbApp.AccountKeeper.GetAccount(ctx, senderAddr)
	require.NotNil(t, acc)

	sendMsg := banktypes.NewMsgSend(
		senderAddr,
		recipientAddr,
		sdk.NewCoins(sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(1_000))),
	)

	const gasLimit = uint64(300_000)
	tx, rawBytes := buildAndSignDirectTxWithKeyring(
		t, bbApp, ctx, kr, senderAddr, senderPub,
		bbApp.ChainID(), acc.GetAccountNumber(), acc.GetSequence(),
		gasLimit, int64(10*gasLimit), sendMsg,
	)
	require.Greater(t, len(rawBytes), cmtmldsa65.PubKeySize+cmtmldsa65.SignatureSize)

	var observedTxBytesLen int
	wrappedAnte := wrapAnteWithTxBytes(func(c sdk.Context, tx sdk.Tx, sim bool) (sdk.Context, error) {
		observedTxBytesLen = len(c.TxBytes())
		return bbApp.AnteHandler()(c, tx, sim)
	}, bbApp.txConfig.TxEncoder())

	rechecker := evmmempool.NewTxRechecker(wrappedAnte, evmmempool.NewTxEncoder(bbApp.txConfig))
	// Context intentionally has empty TxBytes (as in RecheckCosmos).
	recheckCtx, _ := ctx.WithBlockHeight(1).WithChainID(bbApp.ChainID()).WithTxBytes(nil).WithGasMeter(storetypes.NewGasMeter(gasLimit)).CacheContext()
	postCtx, err := rechecker.RecheckCosmos(recheckCtx, tx)
	require.NoError(t, err)
	require.Equal(t, len(rawBytes), observedTxBytesLen, "wrapAnteWithTxBytes must attach encoded tx bytes")

	params := bbApp.AccountKeeper.GetParams(ctx)
	expectedTxSizeGas := uint64(len(rawBytes)) * params.TxSizeCostPerByte
	require.GreaterOrEqual(t, postCtx.GasMeter().GasConsumed(), expectedTxSizeGas+MinSigVerifyCostMlDsa65)

	// With a gas limit too small to cover tx bytes, RecheckCosmos must reject with out-of-gas.
	underfundedGasLimit := uint64(25_000)
	underfundedTx, _ := buildAndSignDirectTxWithKeyring(
		t, bbApp, ctx, kr, senderAddr, senderPub,
		bbApp.ChainID(), acc.GetAccountNumber(), acc.GetSequence(),
		underfundedGasLimit, int64(10*underfundedGasLimit), sendMsg,
	)
	lowGasCtx, _ := ctx.WithBlockHeight(1).WithChainID(bbApp.ChainID()).WithTxBytes(nil).WithGasMeter(storetypes.NewGasMeter(underfundedGasLimit)).CacheContext()
	_, err = rechecker.RecheckCosmos(lowGasCtx, underfundedTx)
	require.Error(t, err, "recheck must reject ML-DSA-65 tx whose gas limit cannot cover tx-size gas")
}

func TestMLDSA65SimulateGasAccuracy(t *testing.T) {
	bbApp := Setup(false)
	blockTime := time.Unix(1_700_000_000, 0).UTC()
	ctx := bbApp.NewContext(false)

	kr := newTestKeyring(t)
	rec, _, err := kr.NewMnemonic(
		"pq-sim-user",
		keyring.English,
		hd.CreateHDPath(sdk.GetConfig().GetCoinType(), 0, 0).String(),
		"",
		hd.MlDsa65,
	)
	require.NoError(t, err)
	senderAddr, err := rec.GetAddress()
	require.NoError(t, err)
	senderPub, err := rec.GetPubKey()
	require.NoError(t, err)

	recipientAddr := sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address())
	fundCosmosAccount(t, bbApp, ctx, senderAddr, 5_000_000_000_000)
	acc := bbApp.AccountKeeper.GetAccount(ctx, senderAddr)
	require.NotNil(t, acc)

	const gasLimit = uint64(450_000)
	const feeAmt = int64(10 * gasLimit)
	sendMsg := banktypes.NewMsgSend(
		senderAddr,
		recipientAddr,
		sdk.NewCoins(sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(10_000))),
	)

	// 1. First-ever tx (account pubkey not yet on chain; tx carries pubkey with empty signature).
	buildUnsignedTx := func(seq uint64, includePubKey bool) []byte {
		b := bbApp.txConfig.NewTxBuilder()
		require.NoError(t, b.SetMsgs(sendMsg))
		b.SetGasLimit(gasLimit)
		b.SetFeeAmount(sdk.NewCoins(sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(feeAmt))))
		var pk cryptotypes.PubKey
		if includePubKey {
			pk = senderPub
		}
		require.NoError(t, b.SetSignatures(signingtypes.SignatureV2{
			PubKey: pk,
			Data: &signingtypes.SingleSignatureData{
				SignMode: signingtypes.SignMode_SIGN_MODE_DIRECT,
			},
			Sequence: seq,
		}))
		bz, err := bbApp.txConfig.TxEncoder()(b.GetTx())
		require.NoError(t, err)
		return bz
	}

	// Commit an initial empty block so Simulate queries committed state.
	deliverCosmosBlock(t, bbApp, 1, blockTime)

	// Simulate first tx (seq 0) with empty signature.
	simGasInfo0, _, err := bbApp.Simulate(buildUnsignedTx(0, true))
	require.NoError(t, err)

	// Deliver signed first tx (seq 0) and compare actual FinalizeBlock gasUsed.
	_, signedBytes0 := buildAndSignDirectTxWithKeyring(
		t, bbApp, ctx, kr, senderAddr, senderPub,
		bbApp.ChainID(), acc.GetAccountNumber(), 0,
		gasLimit, feeAmt, sendMsg,
	)
	res0 := deliverCosmosBlock(t, bbApp, 2, blockTime.Add(time.Second), signedBytes0)
	require.Equal(t, uint32(0), res0[0].Code, "first ML-DSA-65 tx failed: %s", res0[0].Log)
	require.GreaterOrEqual(t, simGasInfo0.GasUsed, uint64(res0[0].GasUsed),
		"Simulate gas (%d) must not underestimate first ML-DSA-65 tx FinalizeBlock gas (%d)",
		simGasInfo0.GasUsed, res0[0].GasUsed)

	// 2. Subsequent tx (seq 1): pubkey is already stored on-chain, unsigned tx omits pubkey.
	simGasInfo1, _, err := bbApp.Simulate(buildUnsignedTx(1, false))
	require.NoError(t, err)

	postCtx := bbApp.NewContextLegacy(true, cmtproto.Header{Height: 2, Time: blockTime.Add(time.Second)})
	_, signedBytes1 := buildAndSignDirectTxWithKeyring(
		t, bbApp, postCtx, kr, senderAddr, senderPub,
		bbApp.ChainID(), acc.GetAccountNumber(), 1,
		gasLimit, feeAmt, sendMsg,
	)
	res1 := deliverCosmosBlock(t, bbApp, 3, blockTime.Add(2*time.Second), signedBytes1)
	require.Equal(t, uint32(0), res1[0].Code, "second ML-DSA-65 tx failed: %s", res1[0].Log)
	require.GreaterOrEqual(t, simGasInfo1.GasUsed, uint64(res1[0].GasUsed),
		"Simulate gas (%d) must not underestimate subsequent ML-DSA-65 tx FinalizeBlock gas (%d)",
		simGasInfo1.GasUsed, res1[0].GasUsed)
}

func TestExistingEthSecp256k1AndSecp256k1AccountsUnchanged(t *testing.T) {
	cases := []struct {
		name string
		algo keyring.SignatureAlgo
	}{
		{name: "eth_secp256k1", algo: evmhd.EthSecp256k1},
		{name: "secp256k1", algo: hd.Secp256k1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bbApp := Setup(false)
			blockTime := time.Unix(1_700_000_000, 0).UTC()
			ctx := bbApp.NewContext(false)

			kr := newTestKeyring(t)
			rec, _, err := kr.NewMnemonic(
				tc.name+"-sender",
				keyring.English,
				hd.CreateHDPath(sdk.GetConfig().GetCoinType(), 0, 0).String(),
				"",
				tc.algo,
			)
			require.NoError(t, err)
			senderAddr, err := rec.GetAddress()
			require.NoError(t, err)
			senderPub, err := rec.GetPubKey()
			require.NoError(t, err)

			recipientAddr := sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address())
			fundCosmosAccount(t, bbApp, ctx, senderAddr, 5_000_000_000_000)
			acc := bbApp.AccountKeeper.GetAccount(ctx, senderAddr)
			require.NotNil(t, acc)

			const sendAmount = int64(42_000)
			const gasLimit = uint64(300_000)
			const feeAmount = int64(10 * 300_000)
			sendMsg := banktypes.NewMsgSend(
				senderAddr,
				recipientAddr,
				sdk.NewCoins(sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(sendAmount))),
			)

			_, txBytes := buildAndSignDirectTxWithKeyring(
				t, bbApp, ctx, kr, senderAddr, senderPub,
				bbApp.ChainID(), acc.GetAccountNumber(), acc.GetSequence(),
				gasLimit, feeAmount, sendMsg,
			)

			res := deliverCosmosBlock(t, bbApp, 1, blockTime, txBytes)
			require.Equal(t, uint32(0), res[0].Code, "%s MsgSend failed: %s", tc.name, res[0].Log)

			postCtx := bbApp.NewContextLegacy(true, cmtproto.Header{Height: 1, Time: blockTime})
			require.Equal(t, sdkmath.NewInt(sendAmount), bbApp.BankKeeper.GetBalance(postCtx, recipientAddr, appparams.BaseCoinUnit).Amount)
		})
	}
}

func BenchmarkMLDSA65SignatureVerification(b *testing.B) {
	msg := []byte("bitbadges-ante-signature-verification-benchmark-payload")

	b.Run("mldsa65", func(b *testing.B) {
		priv, err := mldsa65.GenPrivKey()
		require.NoError(b, err)
		pub := priv.PubKey()
		sig, err := priv.Sign(msg)
		require.NoError(b, err)
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if !pub.VerifySignature(msg, sig) {
				b.Fatal("mldsa65 verification failed")
			}
		}
	})

	b.Run("secp256k1", func(b *testing.B) {
		priv := secp256k1.GenPrivKey()
		pub := priv.PubKey()
		sig, err := priv.Sign(msg)
		require.NoError(b, err)
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if !pub.VerifySignature(msg, sig) {
				b.Fatal("secp256k1 verification failed")
			}
		}
	})

	b.Run("eth_secp256k1", func(b *testing.B) {
		priv, err := ethsecp256k1.GenerateKey()
		require.NoError(b, err)
		pub := priv.PubKey()
		sig, err := priv.Sign(msg)
		require.NoError(b, err)
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if !pub.VerifySignature(msg, sig) {
				b.Fatal("eth_secp256k1 verification failed")
			}
		}
	})
}
