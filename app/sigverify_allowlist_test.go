package app

import (
	"testing"

	sdkmath "cosmossdk.io/math"
	abci "github.com/cometbft/cometbft/abci/types"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/crypto/keys/ed25519"
	"github.com/cosmos/cosmos-sdk/crypto/keys/mldsa65"
	kmultisig "github.com/cosmos/cosmos-sdk/crypto/keys/multisig"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1eth"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256r1"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	sdkserver "github.com/cosmos/cosmos-sdk/server"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	signingtypes "github.com/cosmos/cosmos-sdk/types/tx/signing"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	evmethsecp256k1 "github.com/cosmos/evm/crypto/ethsecp256k1"
	"github.com/stretchr/testify/require"

	appparams "github.com/bitbadges/bitbadgeschain/app/params"
	legacyethsecp256k1 "github.com/bitbadges/bitbadgeschain/chain-handlers/ethereum/crypto/ethsecp256k1"
)

func TestValidatePubKeyDecorator_EnforcesStrictAllowlist(t *testing.T) {
	bbApp := Setup(false)
	ctx := bbApp.NewContext(false)

	mlPriv, err := mldsa65.GenPrivKey()
	require.NoError(t, err)
	ethPriv, err := evmethsecp256k1.GenerateKey()
	require.NoError(t, err)
	secpPriv := secp256k1.GenPrivKey()
	edPriv := ed25519.GenPrivKey()
	r1Priv, err := secp256r1.GenPrivKey()
	require.NoError(t, err)

	senderAddr := sdk.AccAddress(secpPriv.PubKey().Address())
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

	makeRawLegacyMultisig := func(sub cryptotypes.PubKey) *kmultisig.LegacyAminoPubKey {
		anyPK, err := codectypes.NewAnyWithValue(sub)
		require.NoError(t, err)
		return &kmultisig.LegacyAminoPubKey{
			Threshold: 1,
			PubKeys:   []*codectypes.Any{anyPK},
		}
	}

	decorator := NewValidatePubKeyDecorator()
	noopNext := func(c sdk.Context, _ sdk.Tx, _ bool) (sdk.Context, error) { return c, nil }

	t.Run("accepts_allowlisted_pubkeys", func(t *testing.T) {
		validKeys := []struct {
			name string
			pk   cryptotypes.PubKey
		}{
			{name: "mldsa65", pk: mlPriv.PubKey()},
			{name: "eth_secp256k1", pk: ethPriv.PubKey()},
			{name: "secp256k1", pk: secpPriv.PubKey()},
			{
				name: "hybrid_multisig_of_allowlisted_keys",
				pk: kmultisig.NewLegacyAminoPubKey(2, []cryptotypes.PubKey{
					mlPriv.PubKey(),
					ethPriv.PubKey(),
					secpPriv.PubKey(),
				}),
			},
		}

		for _, tc := range validKeys {
			t.Run(tc.name, func(t *testing.T) {
				tx, _ := makeTxWithPubKey(tc.pk)
				_, err := decorator.AnteHandle(ctx, tx, false, noopNext)
				require.NoError(t, err)
			})
		}
	})

	t.Run("rejects_unsupported_and_malformed_pubkeys_without_panic", func(t *testing.T) {
		rejectedKeys := []struct {
			name string
			pk   cryptotypes.PubKey
		}{
			{
				name: "secp256k1eth_nil_key",
				pk:   &secp256k1eth.PubKey{Key: nil},
			},
			{
				name: "secp256k1eth_valid_length",
				pk:   &secp256k1eth.PubKey{Key: ethPriv.PubKey().Bytes()},
			},
			{
				name: "secp256r1_nil_key",
				pk:   &secp256r1.PubKey{Key: nil},
			},
			{
				name: "secp256r1_valid",
				pk:   r1Priv.PubKey(),
			},
			{
				name: "ed25519_valid",
				pk:   edPriv.PubKey(),
			},
			{
				name: "ed25519_nil_key",
				pk:   &ed25519.PubKey{Key: nil},
			},
			{
				name: "legacy_ethereum_pubkey_valid",
				pk:   &legacyethsecp256k1.PubKey{Key: ethPriv.PubKey().Bytes()},
			},
			{
				name: "legacy_ethereum_pubkey_nil_key",
				pk:   &legacyethsecp256k1.PubKey{Key: nil},
			},
			{
				name: "multisig_wrapping_secp256r1_valid",
				pk:   makeRawLegacyMultisig(r1Priv.PubKey()),
			},
			{
				name: "multisig_wrapping_secp256r1_nil_key",
				pk:   makeRawLegacyMultisig(&secp256r1.PubKey{Key: nil}),
			},
			{
				name: "multisig_wrapping_ed25519",
				pk:   makeRawLegacyMultisig(edPriv.PubKey()),
			},
			{
				name: "multisig_wrapping_secp256k1eth_nil_key",
				pk:   makeRawLegacyMultisig(&secp256k1eth.PubKey{Key: nil}),
			},
		}

		for _, tc := range rejectedKeys {
			t.Run(tc.name, func(t *testing.T) {
				tx, bz := makeTxWithPubKey(tc.pk)

				var decErr error
				require.NotPanics(t, func() {
					_, decErr = decorator.AnteHandle(ctx, tx, false, noopNext)
				})
				require.ErrorIs(t, decErr, sdkerrors.ErrInvalidPubKey)
				require.Contains(t, decErr.Error(), "unsupported pubkey type")

				anteCtx, _ := ctx.WithTxBytes(bz).WithGasMeter(storetypes.NewGasMeter(300_000)).CacheContext()
				var anteErr error
				require.NotPanics(t, func() {
					_, anteErr = bbApp.AnteHandler()(anteCtx, tx, false)
				})
				require.ErrorIs(t, anteErr, sdkerrors.ErrInvalidPubKey)
			})
		}
	})
}

// TestEVMMempoolRejectsMalformedAndUnsupportedPubKeys verifies that
// safeEVMMempoolTxDecoder rejects malformed and unsupported signer public keys
// before transactions enter the EVMMempool InsertTx or CheckTx paths.
func TestEVMMempoolRejectsMalformedAndUnsupportedPubKeys(t *testing.T) {
	bbApp := SetupWithAppOptions(false, map[string]interface{}{
		sdkserver.FlagMempoolMaxTxs: 0,
	})
	t.Cleanup(func() { _ = bbApp.Close() })
	require.NotNil(t, bbApp.EVMMempool)

	ctx := bbApp.NewContext(false)
	senderAddr := sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address())
	recipientAddr := sdk.AccAddress(secp256k1.GenPrivKey().PubKey().Address())
	fundCosmosAccount(t, bbApp, ctx, senderAddr, 5_000_000_000_000)

	sendMsg := banktypes.NewMsgSend(
		senderAddr,
		recipientAddr,
		sdk.NewCoins(sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(1_000))),
	)

	makeTxBytesWithPubKey := func(pk cryptotypes.PubKey) []byte {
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
		bz, err := bbApp.txConfig.TxEncoder()(builder.GetTx())
		require.NoError(t, err)
		return bz
	}

	makeRawLegacyMultisig := func(sub cryptotypes.PubKey) *kmultisig.LegacyAminoPubKey {
		anyPK, err := codectypes.NewAnyWithValue(sub)
		require.NoError(t, err)
		return &kmultisig.LegacyAminoPubKey{
			Threshold: 1,
			PubKeys:   []*codectypes.Any{anyPK},
		}
	}

	edPriv := ed25519.GenPrivKey()
	cases := []struct {
		name string
		pk   cryptotypes.PubKey
	}{
		{
			name: "secp256k1eth_nil_key",
			pk:   &secp256k1eth.PubKey{Key: nil},
		},
		{
			name: "secp256r1_nil_key",
			pk:   &secp256r1.PubKey{Key: nil},
		},
		{
			name: "short_mldsa65_key",
			pk:   &mldsa65.PubKey{Key: []byte{1, 2, 3, 4}},
		},
		{
			name: "ed25519_key",
			pk:   edPriv.PubKey(),
		},
		{
			name: "multisig_wrapping_secp256k1eth_nil_key",
			pk:   makeRawLegacyMultisig(&secp256k1eth.PubKey{Key: nil}),
		},
		{
			name: "multisig_wrapping_secp256r1_nil_key",
			pk:   makeRawLegacyMultisig(&secp256r1.PubKey{Key: nil}),
		},
		{
			name: "multisig_wrapping_short_mldsa65_key",
			pk:   makeRawLegacyMultisig(&mldsa65.PubKey{Key: []byte{9, 9, 9}}),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			txBytes := makeTxBytesWithPubKey(tc.pk)

			var insertErr error
			require.NotPanics(t, func() {
				_, insertErr = bbApp.InsertTx(&abci.RequestInsertTx{Tx: txBytes})
			})
			require.ErrorIs(t, insertErr, sdkerrors.ErrInvalidPubKey)

			var checkErr error
			require.NotPanics(t, func() {
				_, checkErr = bbApp.CheckTx(&abci.RequestCheckTx{
					Tx:   txBytes,
					Type: abci.CheckTxType_New,
				})
			})
			require.ErrorIs(t, checkErr, sdkerrors.ErrInvalidPubKey)
		})
	}
}
