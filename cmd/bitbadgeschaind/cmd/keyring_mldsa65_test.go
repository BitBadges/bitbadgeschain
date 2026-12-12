package cmd

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	cryptocodec "github.com/cosmos/cosmos-sdk/crypto/codec"
	"github.com/cosmos/cosmos-sdk/crypto/hd"
	"github.com/cosmos/cosmos-sdk/crypto/keyring"
	"github.com/cosmos/cosmos-sdk/crypto/keys/mldsa65"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	sdk "github.com/cosmos/cosmos-sdk/types"
	signingtypes "github.com/cosmos/cosmos-sdk/types/tx/signing"
	evmcryptocodec "github.com/cosmos/evm/crypto/codec"
	"github.com/cosmos/evm/crypto/ethsecp256k1"
	evmhd "github.com/cosmos/evm/crypto/hd"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/app/params"
)

func init() {
	params.SetAddressPrefixes()
}

func newBitBadgesTestCodec() codec.Codec {
	registry := codectypes.NewInterfaceRegistry()
	cryptocodec.RegisterInterfaces(registry)
	evmcryptocodec.RegisterInterfaces(registry)
	return codec.NewProtoCodec(registry)
}

func TestBitBadgesKeyringOption_SupportedAlgorithms(t *testing.T) {
	origLen := len(evmhd.SupportedAlgorithms)

	var opts keyring.Options
	BitBadgesKeyringOption()(&opts)

	// eth_secp256k1 stays first, secp256k1 preserved, ml_dsa_65 appended.
	require.Len(t, opts.SupportedAlgos, 3)
	require.Equal(t, evmhd.EthSecp256k1Type, opts.SupportedAlgos[0].Name())
	require.True(t, opts.SupportedAlgos.Contains(evmhd.EthSecp256k1))
	require.True(t, opts.SupportedAlgos.Contains(hd.Secp256k1))
	require.True(t, opts.SupportedAlgos.Contains(hd.MlDsa65))

	// Ledger algos remain unchanged (no ML-DSA-65 on Ledger hardware wallets).
	require.Len(t, opts.SupportedAlgosLedger, 2)
	require.True(t, opts.SupportedAlgosLedger.Contains(evmhd.EthSecp256k1))
	require.True(t, opts.SupportedAlgosLedger.Contains(hd.Secp256k1))
	require.False(t, opts.SupportedAlgosLedger.Contains(hd.MlDsa65))

	// Applying BitBadgesKeyringOption must not mutate upstream evmhd.SupportedAlgorithms.
	require.Len(t, evmhd.SupportedAlgorithms, origLen)
	require.False(t, evmhd.SupportedAlgorithms.Contains(hd.MlDsa65))
}

func TestKeyring_CreateRetrieveSign_AllAlgorithms(t *testing.T) {
	cdc := newBitBadgesTestCodec()
	kr := keyring.NewInMemory(cdc, BitBadgesKeyringOption())

	cases := []struct {
		name         string
		algoType     hd.PubKeyType
		expectedType any
	}{
		{name: "mldsa65-key", algoType: hd.MlDsa65Type, expectedType: &mldsa65.PubKey{}},
		{name: "eth-key", algoType: evmhd.EthSecp256k1Type, expectedType: &ethsecp256k1.PubKey{}},
		{name: "secp-key", algoType: hd.Secp256k1Type, expectedType: &secp256k1.PubKey{}},
	}

	supported, _ := kr.SupportedAlgorithms()
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			algo, err := keyring.NewSigningAlgoFromString(string(tc.algoType), supported)
			require.NoError(t, err)

			hdPath := hd.CreateHDPath(sdk.GetConfig().GetCoinType(), 0, uint32(i)).String()
			rec, mnemonic, err := kr.NewMnemonic(tc.name, keyring.English, hdPath, "", algo)
			require.NoError(t, err)
			require.NotEmpty(t, mnemonic)

			// Retrieve by name
			byName, err := kr.Key(tc.name)
			require.NoError(t, err)
			addr, err := byName.GetAddress()
			require.NoError(t, err)
			require.True(t, strings.HasPrefix(addr.String(), "bb1"), "expected bb1... address, got %s", addr.String())

			// Retrieve by address
			byAddr, err := kr.KeyByAddress(addr)
			require.NoError(t, err)
			require.Equal(t, tc.name, byAddr.Name)

			pub, err := rec.GetPubKey()
			require.NoError(t, err)
			require.IsType(t, tc.expectedType, pub)
			require.Equal(t, string(tc.algoType), pub.Type())

			// Sign & verify round-trip
			msg := []byte("bitbadges post-quantum signing test payload")
			sig, sigPub, err := kr.SignByAddress(addr, msg, signingtypes.SignMode_SIGN_MODE_DIRECT)
			require.NoError(t, err)
			require.True(t, pub.Equals(sigPub))
			require.True(t, pub.VerifySignature(msg, sig), "signature failed VerifySignature for %s", tc.algoType)
			require.False(t, pub.VerifySignature([]byte("tampered"), sig), "tampered message must fail VerifySignature")

			// Deterministic mnemonic recovery for ML-DSA-65
			if tc.algoType == hd.MlDsa65Type {
				kr2 := keyring.NewInMemory(cdc, BitBadgesKeyringOption())
				recovered, err := kr2.NewAccount("recovered", mnemonic, "", hdPath, algo)
				require.NoError(t, err)
				recPub, err := recovered.GetPubKey()
				require.NoError(t, err)
				recAddr, err := recovered.GetAddress()
				require.NoError(t, err)
				require.True(t, pub.Equals(recPub), "mnemonic recovery must yield identical ML-DSA-65 pubkey")
				require.Equal(t, addr, recAddr, "mnemonic recovery must yield identical ML-DSA-65 address")
			}
		})
	}
}

func TestKeyringCLI_KeysAddAndListKeyTypes_MlDsa65(t *testing.T) {
	home := t.TempDir()

	// 1. `keys list-key-types` exposes eth_secp256k1, secp256k1, and ml_dsa_65
	t.Run("list-key-types", func(t *testing.T) {
		root := NewRootCmd()
		var stdout, stderr bytes.Buffer
		root.SetOut(&stdout)
		root.SetErr(&stderr)
		root.SetArgs([]string{"keys", "list-key-types", "--home", home, "--keyring-backend", "test"})

		require.NoError(t, root.Execute(), "stderr: %s", stderr.String())
		out := stdout.String()
		require.Contains(t, out, string(evmhd.EthSecp256k1Type))
		require.Contains(t, out, string(hd.Secp256k1Type))
		require.Contains(t, out, string(hd.MlDsa65Type))
	})

	// 2. `keys add pq-cli --algo ml_dsa_65` creates and persists a valid ML-DSA-65 key
	var createdAddr string
	t.Run("keys-add-mldsa65", func(t *testing.T) {
		root := NewRootCmd()
		var stdout, stderr bytes.Buffer
		root.SetOut(&stdout)
		root.SetErr(&stderr)
		root.SetArgs([]string{
			"keys", "add", "pq-cli",
			"--algo", string(hd.MlDsa65Type),
			"--keyring-backend", "test",
			"--home", home,
			"--output", "json",
		})

		require.NoError(t, root.Execute(), "stdout: %s\nstderr: %s", stdout.String(), stderr.String())

		var payload struct {
			Name    string `json:"name"`
			Address string `json:"address"`
			PubKey  string `json:"pubkey"`
		}
		require.NoError(t, json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &payload), "raw output: %s", stdout.String())
		require.Equal(t, "pq-cli", payload.Name)
		require.True(t, strings.HasPrefix(payload.Address, "bb1"), "expected bb1... address, got %s", payload.Address)
		require.Contains(t, payload.PubKey, "mldsa65")
		createdAddr = payload.Address
	})

	// 3. `keys show pq-cli` retrieves the persisted ML-DSA-65 key
	t.Run("keys-show-mldsa65", func(t *testing.T) {
		root := NewRootCmd()
		var stdout, stderr bytes.Buffer
		root.SetOut(&stdout)
		root.SetErr(&stderr)
		root.SetArgs([]string{
			"keys", "show", "pq-cli",
			"--keyring-backend", "test",
			"--home", home,
			"--output", "json",
		})

		require.NoError(t, root.Execute(), "stderr: %s", stderr.String())
		require.Contains(t, stdout.String(), createdAddr)
		require.Contains(t, stdout.String(), "mldsa65")
	})

	// 4. `keys add pq-dry --algo ml_dsa_65 --dry-run` works without persisting to disk
	t.Run("keys-add-mldsa65-dry-run", func(t *testing.T) {
		root := NewRootCmd()
		var stdout, stderr bytes.Buffer
		root.SetOut(&stdout)
		root.SetErr(&stderr)
		root.SetArgs([]string{
			"keys", "add", "pq-dry",
			"--algo", string(hd.MlDsa65Type),
			"--dry-run",
			"--keyring-backend", "test",
			"--home", home,
			"--output", "json",
		})

		require.NoError(t, root.Execute(), "stdout: %s\nstderr: %s", stdout.String(), stderr.String())
		require.Contains(t, stdout.String(), "pq-dry")
		require.Contains(t, stdout.String(), "mldsa65")

		// Confirm pq-dry was NOT written to the on-disk keyring
		showRoot := NewRootCmd()
		var showOut, showErr bytes.Buffer
		showRoot.SetOut(&showOut)
		showRoot.SetErr(&showErr)
		showRoot.SetArgs([]string{"keys", "show", "pq-dry", "--keyring-backend", "test", "--home", home})
		require.Error(t, showRoot.Execute(), "dry-run key must not be persisted to disk")
	})
}
