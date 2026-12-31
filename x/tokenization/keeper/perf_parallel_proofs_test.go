package keeper_test

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"runtime"
	"strings"
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/app"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	ethcrypto "github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"
)

// recordingGasMeter wraps a GasMeter to capture every cumulative gas checkpoint
// so stride-1 OOG parity tests can exhaustively exercise every single ConsumeGas boundary.
type recordingGasMeter struct {
	storetypes.GasMeter
	checkpoints []uint64
}

func (m *recordingGasMeter) ConsumeGas(amount storetypes.Gas, descriptor string) {
	m.GasMeter.ConsumeGas(amount, descriptor)
	m.checkpoints = append(m.checkpoints, m.GasMeter.GasConsumed())
}

// buildDeepMerkleProof generates a valid Merkle proof of exact depth (0..20) and its matching root.
func buildDeepMerkleProof(leaf string, depth int, seedByte byte) (rootHex string, aunts []*types.MerklePathItem) {
	aunts = make([]*types.MerklePathItem, depth)
	curr := sha256.Sum256([]byte(leaf))
	var combined [64]byte
	for i := 0; i < depth; i++ {
		var sibling [32]byte
		for b := range sibling {
			sibling[b] = seedByte + byte(i*7+b)
		}
		onRight := (i+int(seedByte))%2 == 0
		aunts[i] = &types.MerklePathItem{
			Aunt:    hex.EncodeToString(sibling[:]),
			OnRight: onRight,
		}
		if onRight {
			copy(combined[:32], curr[:])
			copy(combined[32:], sibling[:])
		} else {
			copy(combined[:32], sibling[:])
			copy(combined[32:], curr[:])
		}
		curr = sha256.Sum256(combined[:])
	}
	return hex.EncodeToString(curr[:]), aunts
}

func deterministicETHKeyPair(t testing.TB, seedByte byte) (privHex string, addrHex string) {
	t.Helper()
	var privBytes [32]byte
	for i := range privBytes {
		privBytes[i] = seedByte + byte(i+1)
	}
	priv, err := ethcrypto.ToECDSA(privBytes[:])
	require.NoError(t, err)
	return hex.EncodeToString(ethcrypto.FromECDSA(priv)), ethcrypto.PubkeyToAddress(priv.PublicKey).Hex()
}

type challengeOutcome struct {
	detErrMsg     string
	errStr        string
	numIncrements string
	gasConsumed   uint64
	panicked      bool
	oogDesc       string
	unpacks       int64
	events        []string
	trackerState  []string
}

func serializeEvents(events sdk.Events) []string {
	out := make([]string, len(events))
	for i, ev := range events {
		var sb strings.Builder
		sb.WriteString(ev.Type)
		for _, attr := range ev.Attributes {
			sb.WriteByte('|')
			sb.WriteString(attr.Key)
			sb.WriteByte('=')
			sb.WriteString(attr.Value)
		}
		out[i] = sb.String()
	}
	return out
}

func runWithProcs(procs int, fn func() challengeOutcome) challengeOutcome {
	prev := runtime.GOMAXPROCS(procs)
	defer runtime.GOMAXPROCS(prev)
	return fn()
}

func captureOOG(ctx sdk.Context, fn func() (string, sdkmath.Uint, error), unpackCounter func() int64, snapshotTrackers func(sdk.Context) []string) (out challengeOutcome) {
	defer func() {
		if r := recover(); r != nil {
			out.panicked = true
			out.gasConsumed = ctx.GasMeter().GasConsumed()
			if oog, ok := r.(storetypes.ErrorOutOfGas); ok {
				out.oogDesc = oog.Descriptor
			} else {
				out.oogDesc = fmt.Sprintf("non-oog-panic:%v", r)
			}
			if unpackCounter != nil {
				out.unpacks = unpackCounter()
			}
		}
	}()
	detErr, inc, err := fn()
	out.detErrMsg = detErr
	if err != nil {
		out.errStr = err.Error()
	}
	out.numIncrements = inc.String()
	out.gasConsumed = ctx.GasMeter().GasConsumed()
	if unpackCounter != nil {
		out.unpacks = unpackCounter()
	}
	out.events = serializeEvents(ctx.EventManager().Events())
	if snapshotTrackers != nil {
		out.trackerState = snapshotTrackers(ctx)
	}
	return out
}

func TestParallelProofs_DifferentialParityAcrossGOMAXPROCS(t *testing.T) {
	chain := app.Setup(false)
	baseCtx := chain.NewContext(false).WithChainID("bitbadges-parallel-test")
	meta := keeper.TransferMetadata{
		InitiatedBy:     alice,
		ApproverAddress: "",
		ApprovalLevel:   "collection",
	}
	colID := sdkmath.NewUint(1)
	procsToTest := []int{1, 2, 4, 8}

	// Deterministic keys for ML-DSA-65 and ETH secp256k1.
	mldsaValidPriv, mldsaValidPub := deterministicMLDSA65Key(11)
	mldsaWrongPriv, _ := deterministicMLDSA65Key(22)
	mldsaValidPriv2, mldsaValidPub2 := deterministicMLDSA65Key(33)
	ethValidPriv, ethValidAddr := deterministicETHKeyPair(t, 41)
	ethWrongPriv, _ := deterministicETHKeyPair(t, 52)
	ethValidPriv2, ethValidAddr2 := deterministicETHKeyPair(t, 63)

	// Malformed trailing hex of exact ML-DSA-65 length.
	malformedMLDSAHex := "0x" + strings.Repeat("ab", 3308) + "zz"
	wrongLenSig := "0x" + strings.Repeat("cd", 65)

	type parityCase struct {
		name  string
		setup func(ctx sdk.Context)
		run   func(ctx sdk.Context, k keeper.Keeper) (string, sdkmath.Uint, error)
		snap  func(ctx sdk.Context, k keeper.Keeper) []string
	}

	var cases []parityCase

	// 1. ETHSignatureChallenge ML-DSA-65: mixed batch with leading bad hex, reused valid nonce,
	// post-unpack bad hex, wrong-key sigs, and final valid unused sig (unbound + payload-bound).
	for _, bound := range []bool{false, true} {
		bound := bound
		approval := &types.CollectionApproval{
			ApprovalId: "par-mldsa-eth",
			ApprovalCriteria: &types.ApprovalCriteria{
				EthSignatureChallenges: []*types.ETHSignatureChallenge{
					{
						Signer:              mldsaValidPub,
						ChallengeTrackerId:  "ch-mldsa",
						Algorithm:           types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65,
						BindTransferPayload: bound,
					},
				},
			},
		}
		const digest = "deadbeefcafebabe0123456789abcdef0123456789abcdef0123456789abcdef"
		msgFor := func(nonce string) string {
			if bound {
				return types.ETHSignatureChallengeMessageBound("bitbadges-parallel-test", nonce, alice, "1", "", "collection", "par-mldsa-eth", "ch-mldsa", digest)
			}
			return types.ETHSignatureChallengeMessage("bitbadges-parallel-test", nonce, alice, "1", "", "collection", "par-mldsa-eth", "ch-mldsa")
		}
		proofs := []*types.ETHSignatureProof{
			{Nonce: "", Signature: malformedMLDSAHex},           // skipped: empty nonce
			{Nonce: "short", Signature: wrongLenSig},            // skipped: wrong len
			{Nonce: "lead-bad-1", Signature: malformedMLDSAHex}, // leading bad hex #1
			{Nonce: "lead-bad-2", Signature: malformedMLDSAHex}, // leading bad hex #2
			{Nonce: "wrong-0", Signature: signMLDSA65Hex(mldsaWrongPriv, msgFor("wrong-0"), true)},
			{Nonce: "reused-1", Signature: signMLDSA65Hex(mldsaValidPriv, msgFor("reused-1"), true)}, // valid sig but already used in KVStore!
			{Nonce: "mid-bad", Signature: malformedMLDSAHex},                                         // bad hex after unpack
			{Nonce: "wrong-1", Signature: signMLDSA65Hex(mldsaWrongPriv, msgFor("wrong-1"), false)},
			{Nonce: "wrong-2", Signature: signMLDSA65Hex(mldsaWrongPriv, msgFor("wrong-2"), true)},
			{Nonce: "valid-final", Signature: signMLDSA65Hex(mldsaValidPriv, msgFor("valid-final"), true)},
		}
		reusedKey := keeper.ConstructETHSignatureTrackerKey(colID, "", "collection", "par-mldsa-eth", "ch-mldsa", "reused-1")
		finalKey := keeper.ConstructETHSignatureTrackerKey(colID, "", "collection", "par-mldsa-eth", "ch-mldsa", "valid-final")

		cases = append(cases, parityCase{
			name: fmt.Sprintf("ETHChallenge_MLDSA65_MixedSuccess_bound=%v", bound),
			setup: func(ctx sdk.Context) {
				_, err := chain.TokenizationKeeper.IncrementETHSignatureTrackerInStore(ctx, reusedKey)
				require.NoError(t, err)
			},
			run: func(ctx sdk.Context, k keeper.Keeper) (string, sdkmath.Uint, error) {
				det, err := k.HandleETHSignatureChallenges(ctx, colID, &types.Transfer{EthSignatureProofs: proofs}, approval, meta, func(sdk.Context) (string, error) {
					return digest, nil
				})
				return det, sdkmath.ZeroUint(), err
			},
			snap: func(ctx sdk.Context, k keeper.Keeper) []string {
				u1, e1 := k.GetETHSignatureTrackerFromStore(ctx, reusedKey)
				u2, e2 := k.GetETHSignatureTrackerFromStore(ctx, finalKey)
				return []string{fmt.Sprintf("reused=%s:%v", u1, e1), fmt.Sprintf("final=%s:%v", u2, e2)}
			},
		})

		// All-failing variant (omit final valid proof).
		failProofs := proofs[:len(proofs)-1]
		cases = append(cases, parityCase{
			name: fmt.Sprintf("ETHChallenge_MLDSA65_AllFail_bound=%v", bound),
			setup: func(ctx sdk.Context) {
				_, err := chain.TokenizationKeeper.IncrementETHSignatureTrackerInStore(ctx, reusedKey)
				require.NoError(t, err)
			},
			run: func(ctx sdk.Context, k keeper.Keeper) (string, sdkmath.Uint, error) {
				det, err := k.HandleETHSignatureChallenges(ctx, colID, &types.Transfer{EthSignatureProofs: failProofs}, approval, meta, func(sdk.Context) (string, error) {
					return digest, nil
				})
				return det, sdkmath.ZeroUint(), err
			},
		})
	}

	// 2. ETHSignatureChallenge ML-DSA-65 multi-challenge (2 challenges, 8 proofs) + invalid pubkey signer.
	{
		multiApproval := &types.CollectionApproval{
			ApprovalId: "par-mldsa-multi",
			ApprovalCriteria: &types.ApprovalCriteria{
				EthSignatureChallenges: []*types.ETHSignatureChallenge{
					{Signer: mldsaValidPub, ChallengeTrackerId: "mc-1", Algorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65},
					{Signer: mldsaValidPub2, ChallengeTrackerId: "mc-2", Algorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65},
				},
			},
		}
		var multiProofs []*types.ETHSignatureProof
		for i := 0; i < 3; i++ {
			n := fmt.Sprintf("decoy-%d", i)
			m := types.ETHSignatureChallengeMessage("bitbadges-parallel-test", n, alice, "1", "", "collection", "par-mldsa-multi", "mc-1")
			multiProofs = append(multiProofs, &types.ETHSignatureProof{Nonce: n, Signature: signMLDSA65Hex(mldsaWrongPriv, m, true)})
		}
		m1 := types.ETHSignatureChallengeMessage("bitbadges-parallel-test", "ok-1", alice, "1", "", "collection", "par-mldsa-multi", "mc-1")
		multiProofs = append(multiProofs, &types.ETHSignatureProof{Nonce: "ok-1", Signature: signMLDSA65Hex(mldsaValidPriv, m1, true)})
		for i := 3; i < 6; i++ {
			n := fmt.Sprintf("decoy-%d", i)
			m := types.ETHSignatureChallengeMessage("bitbadges-parallel-test", n, alice, "1", "", "collection", "par-mldsa-multi", "mc-2")
			multiProofs = append(multiProofs, &types.ETHSignatureProof{Nonce: n, Signature: signMLDSA65Hex(mldsaWrongPriv, m, true)})
		}
		m2 := types.ETHSignatureChallengeMessage("bitbadges-parallel-test", "ok-2", alice, "1", "", "collection", "par-mldsa-multi", "mc-2")
		multiProofs = append(multiProofs, &types.ETHSignatureProof{Nonce: "ok-2", Signature: signMLDSA65Hex(mldsaValidPriv2, m2, true)})

		cases = append(cases, parityCase{
			name: "ETHChallenge_MLDSA65_MultiChallenge",
			run: func(ctx sdk.Context, k keeper.Keeper) (string, sdkmath.Uint, error) {
				det, err := k.HandleETHSignatureChallenges(ctx, colID, &types.Transfer{EthSignatureProofs: multiProofs}, multiApproval, meta, nil)
				return det, sdkmath.ZeroUint(), err
			},
		})

		badPubApproval := &types.CollectionApproval{
			ApprovalId: "par-mldsa-badpub",
			ApprovalCriteria: &types.ApprovalCriteria{
				EthSignatureChallenges: []*types.ETHSignatureChallenge{
					{Signer: "0x" + strings.Repeat("00", 1952), ChallengeTrackerId: "badpub", Algorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65},
				},
			},
		}
		badPubProofs := []*types.ETHSignatureProof{
			{Nonce: "bad-hex", Signature: malformedMLDSAHex},
			{Nonce: "ok-1", Signature: signMLDSA65Hex(mldsaValidPriv, m1, true)},
			{Nonce: "ok-2", Signature: signMLDSA65Hex(mldsaValidPriv, m1, true)},
		}
		cases = append(cases, parityCase{
			name: "ETHChallenge_MLDSA65_InvalidSignerPubKeyPrecedence",
			run: func(ctx sdk.Context, k keeper.Keeper) (string, sdkmath.Uint, error) {
				det, err := k.HandleETHSignatureChallenges(ctx, colID, &types.Transfer{EthSignatureProofs: badPubProofs}, badPubApproval, meta, nil)
				return det, sdkmath.ZeroUint(), err
			},
		})
	}

	// 3. ETHSignatureChallenge ETH secp256k1: mixed batch (14 proofs) with reused nonce, oversized sigs,
	// wrong-signer sigs, and valid final proof, plus multi-challenge and all-fail variants.
	{
		ethApproval := &types.CollectionApproval{
			ApprovalId: "par-eth-secp",
			ApprovalCriteria: &types.ApprovalCriteria{
				EthSignatureChallenges: []*types.ETHSignatureChallenge{
					{Signer: ethValidAddr, ChallengeTrackerId: "ec-1", Algorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ETH_SECP256K1},
					{Signer: ethValidAddr2, ChallengeTrackerId: "ec-2", Algorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_UNSPECIFIED},
				},
			},
		}
		var ethProofs []*types.ETHSignatureProof
		ethProofs = append(ethProofs, &types.ETHSignatureProof{Nonce: "", Signature: "0x1234"})
		ethProofs = append(ethProofs, &types.ETHSignatureProof{Nonce: "oversized", Signature: malformedMLDSAHex})
		for i := 0; i < 6; i++ {
			n := fmt.Sprintf("eth-wrong-%d", i)
			m := types.ETHSignatureChallengeMessage("bitbadges-parallel-test", n, alice, "1", "", "collection", "par-eth-secp", "ec-1")
			sig, err := signEIP191Hex(ethWrongPriv, m)
			require.NoError(t, err)
			ethProofs = append(ethProofs, &types.ETHSignatureProof{Nonce: n, Signature: sig})
		}
		// Reused valid proof for ec-1
		reusedMsg := types.ETHSignatureChallengeMessage("bitbadges-parallel-test", "eth-reused", alice, "1", "", "collection", "par-eth-secp", "ec-1")
		reusedSig, err := signEIP191Hex(ethValidPriv, reusedMsg)
		require.NoError(t, err)
		ethProofs = append(ethProofs, &types.ETHSignatureProof{Nonce: "eth-reused", Signature: reusedSig})
		// Valid proof for ec-1
		validMsg1 := types.ETHSignatureChallengeMessage("bitbadges-parallel-test", "eth-ok-1", alice, "1", "", "collection", "par-eth-secp", "ec-1")
		validSig1, err := signEIP191Hex(ethValidPriv, validMsg1)
		require.NoError(t, err)
		ethProofs = append(ethProofs, &types.ETHSignatureProof{Nonce: "eth-ok-1", Signature: validSig1})
		// More wrong proofs then valid proof for ec-2
		for i := 0; i < 4; i++ {
			n := fmt.Sprintf("eth-wrong2-%d", i)
			m := types.ETHSignatureChallengeMessage("bitbadges-parallel-test", n, alice, "1", "", "collection", "par-eth-secp", "ec-2")
			sig, err := signEIP191Hex(ethWrongPriv, m)
			require.NoError(t, err)
			ethProofs = append(ethProofs, &types.ETHSignatureProof{Nonce: n, Signature: sig})
		}
		validMsg2 := types.ETHSignatureChallengeMessage("bitbadges-parallel-test", "eth-ok-2", alice, "1", "", "collection", "par-eth-secp", "ec-2")
		validSig2, err := signEIP191Hex(ethValidPriv2, validMsg2)
		require.NoError(t, err)
		ethProofs = append(ethProofs, &types.ETHSignatureProof{Nonce: "eth-ok-2", Signature: validSig2})

		ethReusedKey := keeper.ConstructETHSignatureTrackerKey(colID, "", "collection", "par-eth-secp", "ec-1", "eth-reused")
		ethOK1Key := keeper.ConstructETHSignatureTrackerKey(colID, "", "collection", "par-eth-secp", "ec-1", "eth-ok-1")
		ethOK2Key := keeper.ConstructETHSignatureTrackerKey(colID, "", "collection", "par-eth-secp", "ec-2", "eth-ok-2")

		cases = append(cases, parityCase{
			name: "ETHChallenge_Secp256k1_MultiChallengeMixedSuccess",
			setup: func(ctx sdk.Context) {
				_, err := chain.TokenizationKeeper.IncrementETHSignatureTrackerInStore(ctx, ethReusedKey)
				require.NoError(t, err)
			},
			run: func(ctx sdk.Context, k keeper.Keeper) (string, sdkmath.Uint, error) {
				det, err := k.HandleETHSignatureChallenges(ctx, colID, &types.Transfer{EthSignatureProofs: ethProofs}, ethApproval, meta, nil)
				return det, sdkmath.ZeroUint(), err
			},
			snap: func(ctx sdk.Context, k keeper.Keeper) []string {
				u1, e1 := k.GetETHSignatureTrackerFromStore(ctx, ethOK1Key)
				u2, e2 := k.GetETHSignatureTrackerFromStore(ctx, ethOK2Key)
				return []string{fmt.Sprintf("ok1=%s:%v", u1, e1), fmt.Sprintf("ok2=%s:%v", u2, e2)}
			},
		})
	}

	// 4. MerkleChallenge unsigned (depth 16, 24 proofs): mixed ineligible + exceeded maxUses + valid,
	// plus all-fail with trailing ineligible proof (verifies exact detailedErrorStr & numIncrements!).
	{
		const depth = 16
		validLeaf := "merkle-valid-leaf"
		rootHex, validAunts := buildDeepMerkleProof(validLeaf, depth, 7)
		leftmost := sdkmath.NewUint(uint64(1) << depth)
		validLeafOffset := keeper.GetLeafIndex(validAunts).Sub(leftmost)

		// Another valid proof whose leaf uses are pre-exhausted? Note: same root & different leaf
		// isn't trivially in same tree unless we build a real sibling, so we test validAunts with MaxUses=1
		// in an all-fail test where validAunts is exhausted, AND a success test where validAunts is unused!
		merkleApproval := &types.CollectionApproval{
			ApprovalId: "par-merkle-unsigned",
			ApprovalCriteria: &types.ApprovalCriteria{
				MerkleChallenges: []*types.MerkleChallenge{
					{
						Root:                rootHex,
						ExpectedProofLength: sdkmath.NewUint(depth),
						MaxUsesPerLeaf:      sdkmath.NewUint(1),
						ChallengeTrackerId:  "mk-u",
					},
				},
				PredeterminedBalances: &types.PredeterminedBalances{
					OrderCalculationMethod: &types.PredeterminedOrderCalculationMethod{
						UseMerkleChallengeLeafIndex: true,
						ChallengeTrackerId:          "mk-u",
					},
				},
			},
		}

		var mProofs []*types.MerkleProof
		mProofs = append(mProofs, &types.MerkleProof{Leaf: "short", Aunts: validAunts[:depth-1]}) // invalid proof length
		mProofs = append(mProofs, &types.MerkleProof{Leaf: "", Aunts: validAunts})                // empty leaf
		for i := 0; i < 18; i++ {
			_, wrongAunts := buildDeepMerkleProof(fmt.Sprintf("wrong-leaf-%d", i), depth, byte(20+i))
			mProofs = append(mProofs, &types.MerkleProof{Leaf: fmt.Sprintf("wrong-leaf-%d", i), Aunts: wrongAunts})
		}
		mProofs = append(mProofs, &types.MerkleProof{Leaf: validLeaf, Aunts: validAunts})

		cases = append(cases, parityCase{
			name: "MerkleChallenge_Unsigned_MixedSuccessWithLeafIndex",
			run: func(ctx sdk.Context, k keeper.Keeper) (string, sdkmath.Uint, error) {
				return k.HandleMerkleChallenges(ctx, colID, &types.Transfer{MerkleProofs: mProofs}, merkleApproval, meta, false)
			},
			snap: func(ctx sdk.Context, k keeper.Keeper) []string {
				u, err := k.GetChallengeTrackerFromStore(ctx, colID, "", "collection", "par-merkle-unsigned", "mk-u", validLeafOffset)
				require.NoError(t, err)
				return []string{fmt.Sprintf("used=%s", u.String())}
			},
		})

		// Exhausted valid proof + trailing wrong-length proof -> verifies exact detailedErrorStr ("invalid proof length")!
		exhaustedProofs := append(append([]*types.MerkleProof(nil), mProofs...), &types.MerkleProof{Leaf: "tail", Aunts: validAunts[:2]})
		cases = append(cases, parityCase{
			name: "MerkleChallenge_Unsigned_ExhaustedAndTrailingDetailedErr",
			setup: func(ctx sdk.Context) {
				_, err := chain.TokenizationKeeper.IncrementChallengeTrackerInStore(ctx, colID, "", "collection", "par-merkle-unsigned", "mk-u", validLeafOffset)
				require.NoError(t, err)
			},
			run: func(ctx sdk.Context, k keeper.Keeper) (string, sdkmath.Uint, error) {
				return k.HandleMerkleChallenges(ctx, colID, &types.Transfer{MerkleProofs: exhaustedProofs}, merkleApproval, meta, false)
			},
		})
	}

	// 5. MerkleChallenge with ETH secp256k1 leaf signer (both explicit and legacy UNSPECIFIED).
	for _, algo := range []types.SignatureAlgorithm{
		types.SignatureAlgorithm_SIGNATURE_ALGORITHM_UNSPECIFIED,
		types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ETH_SECP256K1,
	} {
		algo := algo
		const depth = 10
		validLeaf := "merkle-eth-leaf"
		rootHex, validAunts := buildDeepMerkleProof(validLeaf, depth, 91)
		approval := &types.CollectionApproval{
			ApprovalId: "par-merkle-eth",
			ApprovalCriteria: &types.ApprovalCriteria{
				MerkleChallenges: []*types.MerkleChallenge{
					{
						Root:                rootHex,
						ExpectedProofLength: sdkmath.NewUint(depth),
						MaxUsesPerLeaf:      sdkmath.NewUint(1),
						ChallengeTrackerId:  "mk-eth",
						LeafSigner:          ethValidAddr,
						LeafSignerAlgorithm: algo,
					},
				},
			},
		}
		leafMsg := func(leaf string) string {
			if algo == types.SignatureAlgorithm_SIGNATURE_ALGORITHM_UNSPECIFIED {
				return leaf + "-" + alice
			}
			return types.MerkleLeafSignatureMessage("bitbadges-parallel-test", leaf, alice, "1", "", "collection", "par-merkle-eth", "mk-eth")
		}
		var mProofs []*types.MerkleProof
		mProofs = append(mProofs, &types.MerkleProof{Leaf: validLeaf, Aunts: validAunts[:depth-1]})
		mProofs = append(mProofs, &types.MerkleProof{Leaf: validLeaf, Aunts: validAunts, LeafSignature: malformedMLDSAHex})
		for i := 0; i < 6; i++ {
			lf := fmt.Sprintf("bad-eth-leaf-%d", i)
			sig, err := signEIP191Hex(ethWrongPriv, leafMsg(lf))
			require.NoError(t, err)
			mProofs = append(mProofs, &types.MerkleProof{Leaf: lf, Aunts: validAunts, LeafSignature: sig})
		}
		// Valid signature for wrong leaf (passes sig check, fails Merkle path!)
		wrongTreeLeaf := "signed-but-not-in-tree"
		wrongTreeSig, err := signEIP191Hex(ethValidPriv, leafMsg(wrongTreeLeaf))
		require.NoError(t, err)
		mProofs = append(mProofs, &types.MerkleProof{Leaf: wrongTreeLeaf, Aunts: validAunts, LeafSignature: wrongTreeSig})
		// Valid signature + valid Merkle proof
		validSig, err := signEIP191Hex(ethValidPriv, leafMsg(validLeaf))
		require.NoError(t, err)
		mProofs = append(mProofs, &types.MerkleProof{Leaf: validLeaf, Aunts: validAunts, LeafSignature: validSig})

		cases = append(cases, parityCase{
			name: fmt.Sprintf("MerkleChallenge_ETHLeafSigner_algo=%d_Success", algo),
			run: func(ctx sdk.Context, k keeper.Keeper) (string, sdkmath.Uint, error) {
				return k.HandleMerkleChallenges(ctx, colID, &types.Transfer{MerkleProofs: mProofs}, approval, meta, false)
			},
		})

		failProofs := append(append([]*types.MerkleProof(nil), mProofs[:len(mProofs)-1]...), &types.MerkleProof{Leaf: "", Aunts: validAunts})
		cases = append(cases, parityCase{
			name: fmt.Sprintf("MerkleChallenge_ETHLeafSigner_algo=%d_AllFailTrailingEmptyLeaf", algo),
			run: func(ctx sdk.Context, k keeper.Keeper) (string, sdkmath.Uint, error) {
				return k.HandleMerkleChallenges(ctx, colID, &types.Transfer{MerkleProofs: failProofs}, approval, meta, false)
			},
		})
	}

	// 6. MerkleChallenge with ML-DSA-65 leaf signer: leading bad hex, wrong-key, valid-sig-wrong-merkle, valid final!
	{
		const depth = 10
		validLeaf := "merkle-mldsa-leaf"
		rootHex, validAunts := buildDeepMerkleProof(validLeaf, depth, 105)
		approval := &types.CollectionApproval{
			ApprovalId: "par-merkle-mldsa",
			ApprovalCriteria: &types.ApprovalCriteria{
				MerkleChallenges: []*types.MerkleChallenge{
					{
						Root:                rootHex,
						ExpectedProofLength: sdkmath.NewUint(depth),
						MaxUsesPerLeaf:      sdkmath.NewUint(1),
						ChallengeTrackerId:  "mk-mldsa",
						LeafSigner:          mldsaValidPub,
						LeafSignerAlgorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65,
					},
				},
			},
		}
		leafMsg := func(leaf string) string {
			return types.MerkleLeafSignatureMessage("bitbadges-parallel-test", leaf, alice, "1", "", "collection", "par-merkle-mldsa", "mk-mldsa")
		}
		wrongTreeLeaf := "mldsa-signed-wrong-leaf"
		mProofs := []*types.MerkleProof{
			{Leaf: validLeaf, Aunts: validAunts[:2], LeafSignature: wrongLenSig},
			{Leaf: validLeaf, Aunts: validAunts, LeafSignature: wrongLenSig},
			{Leaf: validLeaf, Aunts: validAunts, LeafSignature: malformedMLDSAHex},
			{Leaf: "w0", Aunts: validAunts, LeafSignature: signMLDSA65Hex(mldsaWrongPriv, leafMsg("w0"), true)},
			{Leaf: "mid-bad", Aunts: validAunts, LeafSignature: malformedMLDSAHex},
			{Leaf: wrongTreeLeaf, Aunts: validAunts, LeafSignature: signMLDSA65Hex(mldsaValidPriv, leafMsg(wrongTreeLeaf), true)},
			{Leaf: "w1", Aunts: validAunts, LeafSignature: signMLDSA65Hex(mldsaWrongPriv, leafMsg("w1"), false)},
			{Leaf: validLeaf, Aunts: validAunts, LeafSignature: signMLDSA65Hex(mldsaValidPriv, leafMsg(validLeaf), true)},
		}
		cases = append(cases, parityCase{
			name: "MerkleChallenge_MLDSA65LeafSigner_MixedSuccess",
			run: func(ctx sdk.Context, k keeper.Keeper) (string, sdkmath.Uint, error) {
				return k.HandleMerkleChallenges(ctx, colID, &types.Transfer{MerkleProofs: mProofs}, approval, meta, false)
			},
		})
		cases = append(cases, parityCase{
			name: "MerkleChallenge_MLDSA65LeafSigner_AllFail",
			run: func(ctx sdk.Context, k keeper.Keeper) (string, sdkmath.Uint, error) {
				return k.HandleMerkleChallenges(ctx, colID, &types.Transfer{MerkleProofs: mProofs[:len(mProofs)-1]}, approval, meta, false)
			},
		})
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			var baseline challengeOutcome
			for idx, procs := range procsToTest {
				out := runWithProcs(procs, func() challengeOutcome {
					cachedCtx, _ := baseCtx.CacheContext()
					if tc.setup != nil {
						tc.setup(cachedCtx)
					}
					runCtx := cachedCtx.WithGasMeter(storetypes.NewInfiniteGasMeter()).WithEventManager(sdk.NewEventManager())
					instKeeper, unpacks := keeper.WithMLDSA65PubKeyUnpackCounter(*chain.TokenizationKeeper)
					var snapFn func(sdk.Context) []string
					if tc.snap != nil {
						snapFn = func(c sdk.Context) []string { return tc.snap(c, instKeeper) }
					}
					return captureOOG(runCtx, func() (string, sdkmath.Uint, error) {
						return tc.run(runCtx, instKeeper)
					}, unpacks.Load, snapFn)
				})
				if idx == 0 {
					baseline = out
					require.False(t, baseline.panicked, "baseline must not panic")
				} else {
					require.Equal(t, baseline, out, "parity mismatch at GOMAXPROCS=%d vs GOMAXPROCS=1", procs)
				}
			}
		})
	}
}

func TestParallelProofs_Stride1OOGParity(t *testing.T) {
	chain := app.Setup(false)
	baseCtx := chain.NewContext(false).WithChainID("bitbadges-oog-test")
	meta := keeper.TransferMetadata{
		InitiatedBy:     alice,
		ApproverAddress: "",
		ApprovalLevel:   "collection",
	}
	colID := sdkmath.NewUint(1)

	mldsaValidPriv, mldsaValidPub := deterministicMLDSA65Key(71)
	mldsaWrongPriv, _ := deterministicMLDSA65Key(72)
	ethValidPriv, ethValidAddr := deterministicETHKeyPair(t, 81)
	ethWrongPriv, _ := deterministicETHKeyPair(t, 82)
	malformedMLDSAHex := "0x" + strings.Repeat("ab", 3308) + "zz"

	type oogScenario struct {
		name           string
		fullStride1    bool
		run            func(ctx sdk.Context, k keeper.Keeper) (string, sdkmath.Uint, error)
		checkUnpacksEq bool
	}

	var scenarios []oogScenario

	// 1a. Unsigned Merkle depth-4, 10 proofs -> FULL literal stride-1 sweep across EVERY gas integer 0..totalGas+2!
	{
		const depth = 4
		validLeaf := "oog-merkle-valid"
		rootHex, validAunts := buildDeepMerkleProof(validLeaf, depth, 5)
		approval := &types.CollectionApproval{
			ApprovalId: "oog-merkle",
			ApprovalCriteria: &types.ApprovalCriteria{
				MerkleChallenges: []*types.MerkleChallenge{
					{
						Root:                rootHex,
						ExpectedProofLength: sdkmath.NewUint(depth),
						MaxUsesPerLeaf:      sdkmath.NewUint(1),
						ChallengeTrackerId:  "oog-m",
					},
				},
			},
		}
		proofs := make([]*types.MerkleProof, 0, 10)
		for i := 0; i < 9; i++ {
			_, wrongAunts := buildDeepMerkleProof(fmt.Sprintf("w-%d", i), depth, byte(10+i))
			proofs = append(proofs, &types.MerkleProof{Leaf: fmt.Sprintf("w-%d", i), Aunts: wrongAunts})
		}
		proofs = append(proofs, &types.MerkleProof{Leaf: validLeaf, Aunts: validAunts})

		scenarios = append(scenarios, oogScenario{
			name:        "UnsignedMerkle_Depth4_N10_FullStride1",
			fullStride1: true,
			run: func(ctx sdk.Context, k keeper.Keeper) (string, sdkmath.Uint, error) {
				return k.HandleMerkleChallenges(ctx, colID, &types.Transfer{MerkleProofs: proofs}, approval, meta, false)
			},
		})
	}

	// 1b. Unsigned Merkle max depth-20, 16 proofs -> boundary stride-1 sweep across GOMAXPROCS=1, 4, 8!
	{
		const depth = types.MaxMerkleProofLength
		validLeaf := "oog-merkle-d20-valid"
		rootHex, validAunts := buildDeepMerkleProof(validLeaf, depth, 15)
		approval := &types.CollectionApproval{
			ApprovalId: "oog-merkle-d20",
			ApprovalCriteria: &types.ApprovalCriteria{
				MerkleChallenges: []*types.MerkleChallenge{
					{
						Root:                rootHex,
						ExpectedProofLength: sdkmath.NewUint(depth),
						MaxUsesPerLeaf:      sdkmath.NewUint(1),
						ChallengeTrackerId:  "oog-m20",
					},
				},
			},
		}
		proofs := make([]*types.MerkleProof, 0, 16)
		for i := 0; i < 15; i++ {
			_, wrongAunts := buildDeepMerkleProof(fmt.Sprintf("wd20-%d", i), depth, byte(30+i))
			proofs = append(proofs, &types.MerkleProof{Leaf: fmt.Sprintf("wd20-%d", i), Aunts: wrongAunts})
		}
		proofs = append(proofs, &types.MerkleProof{Leaf: validLeaf, Aunts: validAunts})

		scenarios = append(scenarios, oogScenario{
			name: "UnsignedMerkle_Depth20_N16_BoundaryStride1",
			run: func(ctx sdk.Context, k keeper.Keeper) (string, sdkmath.Uint, error) {
				return k.HandleMerkleChallenges(ctx, colID, &types.Transfer{MerkleProofs: proofs}, approval, meta, false)
			},
		})
	}

	// 2. ETHSignatureChallenge ML-DSA-65 (N=5: leading bad hex, 2 wrong, mid bad hex, valid final).
	{
		approval := &types.CollectionApproval{
			ApprovalId: "oog-mldsa",
			ApprovalCriteria: &types.ApprovalCriteria{
				EthSignatureChallenges: []*types.ETHSignatureChallenge{
					{Signer: mldsaValidPub, ChallengeTrackerId: "oog-pq", Algorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65},
				},
			},
		}
		msgFor := func(n string) string {
			return types.ETHSignatureChallengeMessage("bitbadges-oog-test", n, alice, "1", "", "collection", "oog-mldsa", "oog-pq")
		}
		proofs := []*types.ETHSignatureProof{
			{Nonce: "bad-0", Signature: malformedMLDSAHex},
			{Nonce: "w-1", Signature: signMLDSA65Hex(mldsaWrongPriv, msgFor("w-1"), true)},
			{Nonce: "w-2", Signature: signMLDSA65Hex(mldsaWrongPriv, msgFor("w-2"), true)},
			{Nonce: "bad-3", Signature: malformedMLDSAHex},
			{Nonce: "ok-4", Signature: signMLDSA65Hex(mldsaValidPriv, msgFor("ok-4"), true)},
		}
		scenarios = append(scenarios, oogScenario{
			name:           "ETHChallenge_MLDSA65_N5_BoundaryStride1",
			checkUnpacksEq: true,
			run: func(ctx sdk.Context, k keeper.Keeper) (string, sdkmath.Uint, error) {
				det, err := k.HandleETHSignatureChallenges(ctx, colID, &types.Transfer{EthSignatureProofs: proofs}, approval, meta, nil)
				return det, sdkmath.ZeroUint(), err
			},
		})
	}

	// 3. ETHSignatureChallenge secp256k1 (N=8: 7 wrong + 1 valid).
	{
		approval := &types.CollectionApproval{
			ApprovalId: "oog-eth",
			ApprovalCriteria: &types.ApprovalCriteria{
				EthSignatureChallenges: []*types.ETHSignatureChallenge{
					{Signer: ethValidAddr, ChallengeTrackerId: "oog-ec", Algorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ETH_SECP256K1},
				},
			},
		}
		msgFor := func(n string) string {
			return types.ETHSignatureChallengeMessage("bitbadges-oog-test", n, alice, "1", "", "collection", "oog-eth", "oog-ec")
		}
		proofs := make([]*types.ETHSignatureProof, 0, 8)
		for i := 0; i < 7; i++ {
			n := fmt.Sprintf("w-%d", i)
			sig, err := signEIP191Hex(ethWrongPriv, msgFor(n))
			require.NoError(t, err)
			proofs = append(proofs, &types.ETHSignatureProof{Nonce: n, Signature: sig})
		}
		sigOK, err := signEIP191Hex(ethValidPriv, msgFor("ok"))
		require.NoError(t, err)
		proofs = append(proofs, &types.ETHSignatureProof{Nonce: "ok", Signature: sigOK})

		scenarios = append(scenarios, oogScenario{
			name: "ETHChallenge_Secp256k1_N8_BoundaryStride1",
			run: func(ctx sdk.Context, k keeper.Keeper) (string, sdkmath.Uint, error) {
				det, err := k.HandleETHSignatureChallenges(ctx, colID, &types.Transfer{EthSignatureProofs: proofs}, approval, meta, nil)
				return det, sdkmath.ZeroUint(), err
			},
		})
	}

	// 4. MerkleChallenge with ML-DSA-65 leaf signer (N=5, depth 6).
	{
		const depth = 6
		validLeaf := "oog-m-mldsa"
		rootHex, validAunts := buildDeepMerkleProof(validLeaf, depth, 19)
		approval := &types.CollectionApproval{
			ApprovalId: "oog-mk-mldsa",
			ApprovalCriteria: &types.ApprovalCriteria{
				MerkleChallenges: []*types.MerkleChallenge{
					{
						Root:                rootHex,
						ExpectedProofLength: sdkmath.NewUint(depth),
						MaxUsesPerLeaf:      sdkmath.NewUint(1),
						ChallengeTrackerId:  "oog-mk-pq",
						LeafSigner:          mldsaValidPub,
						LeafSignerAlgorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65,
					},
				},
			},
		}
		leafMsg := func(leaf string) string {
			return types.MerkleLeafSignatureMessage("bitbadges-oog-test", leaf, alice, "1", "", "collection", "oog-mk-mldsa", "oog-mk-pq")
		}
		proofs := []*types.MerkleProof{
			{Leaf: "bad-0", Aunts: validAunts, LeafSignature: malformedMLDSAHex},
			{Leaf: "w-1", Aunts: validAunts, LeafSignature: signMLDSA65Hex(mldsaWrongPriv, leafMsg("w-1"), true)},
			{Leaf: "signed-wrong-tree", Aunts: validAunts, LeafSignature: signMLDSA65Hex(mldsaValidPriv, leafMsg("signed-wrong-tree"), true)},
			{Leaf: "w-2", Aunts: validAunts, LeafSignature: signMLDSA65Hex(mldsaWrongPriv, leafMsg("w-2"), true)},
			{Leaf: validLeaf, Aunts: validAunts, LeafSignature: signMLDSA65Hex(mldsaValidPriv, leafMsg(validLeaf), true)},
		}
		scenarios = append(scenarios, oogScenario{
			name:           "MerkleChallenge_MLDSA65Leaf_N5_BoundaryStride1",
			checkUnpacksEq: true,
			run: func(ctx sdk.Context, k keeper.Keeper) (string, sdkmath.Uint, error) {
				return k.HandleMerkleChallenges(ctx, colID, &types.Transfer{MerkleProofs: proofs}, approval, meta, false)
			},
		})
	}

	// 5. MerkleChallenge with ETH secp256k1 leaf signer (N=6, depth 6).
	{
		const depth = 6
		validLeaf := "oog-m-eth"
		rootHex, validAunts := buildDeepMerkleProof(validLeaf, depth, 29)
		approval := &types.CollectionApproval{
			ApprovalId: "oog-mk-eth",
			ApprovalCriteria: &types.ApprovalCriteria{
				MerkleChallenges: []*types.MerkleChallenge{
					{
						Root:                rootHex,
						ExpectedProofLength: sdkmath.NewUint(depth),
						MaxUsesPerLeaf:      sdkmath.NewUint(1),
						ChallengeTrackerId:  "oog-mk-ec",
						LeafSigner:          ethValidAddr,
						LeafSignerAlgorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ETH_SECP256K1,
					},
				},
			},
		}
		leafMsg := func(leaf string) string {
			return types.MerkleLeafSignatureMessage("bitbadges-oog-test", leaf, alice, "1", "", "collection", "oog-mk-eth", "oog-mk-ec")
		}
		proofs := make([]*types.MerkleProof, 0, 6)
		for i := 0; i < 4; i++ {
			lf := fmt.Sprintf("w-%d", i)
			sig, err := signEIP191Hex(ethWrongPriv, leafMsg(lf))
			require.NoError(t, err)
			proofs = append(proofs, &types.MerkleProof{Leaf: lf, Aunts: validAunts, LeafSignature: sig})
		}
		sigWrongTree, err := signEIP191Hex(ethValidPriv, leafMsg("wrong-tree"))
		require.NoError(t, err)
		proofs = append(proofs, &types.MerkleProof{Leaf: "wrong-tree", Aunts: validAunts, LeafSignature: sigWrongTree})
		sigOK, err := signEIP191Hex(ethValidPriv, leafMsg(validLeaf))
		require.NoError(t, err)
		proofs = append(proofs, &types.MerkleProof{Leaf: validLeaf, Aunts: validAunts, LeafSignature: sigOK})

		scenarios = append(scenarios, oogScenario{
			name: "MerkleChallenge_ETHLeaf_N6_BoundaryStride1",
			run: func(ctx sdk.Context, k keeper.Keeper) (string, sdkmath.Uint, error) {
				return k.HandleMerkleChallenges(ctx, colID, &types.Transfer{MerkleProofs: proofs}, approval, meta, false)
			},
		})
	}

	for _, sc := range scenarios {
		sc := sc
		t.Run(sc.name, func(t *testing.T) {
			// Record every ConsumeGas checkpoint at GOMAXPROCS=1.
			rec := &recordingGasMeter{GasMeter: storetypes.NewInfiniteGasMeter()}
			runWithProcs(1, func() challengeOutcome {
				cachedCtx, _ := baseCtx.CacheContext()
				runCtx := cachedCtx.WithGasMeter(rec).WithEventManager(sdk.NewEventManager())
				return captureOOG(runCtx, func() (string, sdkmath.Uint, error) {
					return sc.run(runCtx, *chain.TokenizationKeeper)
				}, nil, nil)
			})
			totalGas := rec.GasConsumed()
			require.Greater(t, totalGas, uint64(0))

			var limits []uint64
			if sc.fullStride1 {
				limits = make([]uint64, 0, totalGas+3)
				for l := uint64(0); l <= totalGas+2; l++ {
					limits = append(limits, l)
				}
			} else {
				seen := make(map[uint64]struct{}, len(rec.checkpoints)*3+4)
				addLimit := func(v uint64) {
					if _, ok := seen[v]; !ok {
						seen[v] = struct{}{}
						limits = append(limits, v)
					}
				}
				addLimit(0)
				addLimit(1)
				for _, cp := range rec.checkpoints {
					if cp >= 2 {
						addLimit(cp - 2)
					}
					if cp >= 1 {
						addLimit(cp - 1)
					}
					addLimit(cp)
					addLimit(cp + 1)
				}
				addLimit(totalGas + 2)
			}

			for _, limit := range limits {
				runAt := func(procs int) challengeOutcome {
					return runWithProcs(procs, func() challengeOutcome {
						cachedCtx, _ := baseCtx.CacheContext()
						runCtx := cachedCtx.WithGasMeter(storetypes.NewGasMeter(limit)).WithEventManager(sdk.NewEventManager())
						instKeeper, unpacks := keeper.WithMLDSA65PubKeyUnpackCounter(*chain.TokenizationKeeper)
						var cnt func() int64
						if sc.checkUnpacksEq {
							cnt = unpacks.Load
						}
						return captureOOG(runCtx, func() (string, sdkmath.Uint, error) {
							return sc.run(runCtx, instKeeper)
						}, cnt, nil)
					})
				}

				o1 := runAt(1)
				o4 := runAt(4)
				require.Equal(t, o1, o4, "stride-1 OOG mismatch at limit=%d (GOMAXPROCS=1 vs 4)", limit)
				if !sc.fullStride1 {
					o8 := runAt(8)
					require.Equal(t, o1, o8, "stride-1 OOG mismatch at limit=%d (GOMAXPROCS=1 vs 8)", limit)
				}
			}
		})
	}
}

func TestParallelProofs_SingleProofZeroGoroutines(t *testing.T) {
	chain := app.Setup(false)
	prev := runtime.GOMAXPROCS(4)
	defer runtime.GOMAXPROCS(prev)

	baseCtx := chain.NewContext(false).WithChainID("bitbadges-single-test")
	meta := keeper.TransferMetadata{InitiatedBy: alice, ApprovalLevel: "collection"}
	colID := sdkmath.NewUint(1)

	// ML-DSA-65 N=1
	mldsaPriv, mldsaPub := deterministicMLDSA65Key(91)
	mldsaMsg := types.ETHSignatureChallengeMessage("bitbadges-single-test", "n1", alice, "1", "", "collection", "s-mldsa", "c1")
	mldsaApproval := &types.CollectionApproval{
		ApprovalId: "s-mldsa",
		ApprovalCriteria: &types.ApprovalCriteria{
			EthSignatureChallenges: []*types.ETHSignatureChallenge{
				{Signer: mldsaPub, ChallengeTrackerId: "c1", Algorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65},
			},
		},
	}
	ctx1, _ := baseCtx.CacheContext()
	ctx1 = ctx1.WithGasMeter(storetypes.NewInfiniteGasMeter())
	_, err := chain.TokenizationKeeper.HandleETHSignatureChallenges(ctx1, colID, &types.Transfer{
		EthSignatureProofs: []*types.ETHSignatureProof{{Nonce: "n1", Signature: signMLDSA65Hex(mldsaPriv, mldsaMsg, true)}},
	}, mldsaApproval, meta, nil)
	require.NoError(t, err)

	// ETH secp256k1 N=1
	ethPriv, ethAddr := deterministicETHKeyPair(t, 92)
	ethMsg := types.ETHSignatureChallengeMessage("bitbadges-single-test", "n1", alice, "1", "", "collection", "s-eth", "c1")
	ethSig, err := signEIP191Hex(ethPriv, ethMsg)
	require.NoError(t, err)
	ethApproval := &types.CollectionApproval{
		ApprovalId: "s-eth",
		ApprovalCriteria: &types.ApprovalCriteria{
			EthSignatureChallenges: []*types.ETHSignatureChallenge{
				{Signer: ethAddr, ChallengeTrackerId: "c1", Algorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ETH_SECP256K1},
			},
		},
	}
	ctx2, _ := baseCtx.CacheContext()
	ctx2 = ctx2.WithGasMeter(storetypes.NewInfiniteGasMeter())
	_, err = chain.TokenizationKeeper.HandleETHSignatureChallenges(ctx2, colID, &types.Transfer{
		EthSignatureProofs: []*types.ETHSignatureProof{{Nonce: "n1", Signature: ethSig}},
	}, ethApproval, meta, nil)
	require.NoError(t, err)

	// Merkle depth-20 N=1
	rootHex, aunts := buildDeepMerkleProof("single-leaf", types.MaxMerkleProofLength, 93)
	merkleApproval := &types.CollectionApproval{
		ApprovalId: "s-merkle",
		ApprovalCriteria: &types.ApprovalCriteria{
			MerkleChallenges: []*types.MerkleChallenge{
				{Root: rootHex, ExpectedProofLength: sdkmath.NewUint(types.MaxMerkleProofLength), MaxUsesPerLeaf: sdkmath.NewUint(1), ChallengeTrackerId: "m1"},
			},
		},
	}
	ctx3, _ := baseCtx.CacheContext()
	ctx3 = ctx3.WithGasMeter(storetypes.NewInfiniteGasMeter())
	_, _, err = chain.TokenizationKeeper.HandleMerkleChallenges(ctx3, colID, &types.Transfer{
		MerkleProofs: []*types.MerkleProof{{Leaf: "single-leaf", Aunts: aunts}},
	}, merkleApproval, meta, true)
	require.NoError(t, err)
}

func TestParallelProofs_IncrementalWaveSizingAndFastPath(t *testing.T) {
	chain := app.Setup(false)
	baseCtx := chain.NewContext(false).WithChainID("bitbadges-wave-test")
	meta := keeper.TransferMetadata{
		InitiatedBy:     alice,
		ApproverAddress: "",
		ApprovalLevel:   "collection",
	}
	colID := sdkmath.NewUint(1)

	mldsaValidPriv, mldsaValidPub := deterministicMLDSA65Key(201)
	mldsaWrongPriv, _ := deterministicMLDSA65Key(202)
	ethValidPriv, ethValidAddr := deterministicETHKeyPair(t, 203)
	ethWrongPriv, _ := deterministicETHKeyPair(t, 204)

	const (
		totalProofs = 38
		merkleDepth = 6
	)
	winIndices := []int{0, 1, 2, 5, 10, 35}
	procsToTest := []int{1, 4, 8}

	// Pre-build reusable invalid and valid proof fixtures for all 5 handlers.
	validLeaf := "wave-valid-leaf"
	merkleRoot, validAunts := buildDeepMerkleProof(validLeaf, merkleDepth, 211)
	wrongMerkleProofs := make([]*types.MerkleProof, totalProofs)
	for i := 0; i < totalProofs; i++ {
		lf := fmt.Sprintf("wave-wrong-leaf-%d", i)
		_, aunts := buildDeepMerkleProof(lf, merkleDepth, byte(212+i))
		wrongMerkleProofs[i] = &types.MerkleProof{Leaf: lf, Aunts: aunts}
	}

	ethApproval := &types.CollectionApproval{
		ApprovalId: "wave-eth",
		ApprovalCriteria: &types.ApprovalCriteria{
			EthSignatureChallenges: []*types.ETHSignatureChallenge{
				{Signer: ethValidAddr, ChallengeTrackerId: "w-eth", Algorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ETH_SECP256K1},
			},
		},
	}
	ethMsg := func(nonce string) string {
		return types.ETHSignatureChallengeMessage("bitbadges-wave-test", nonce, alice, "1", "", "collection", "wave-eth", "w-eth")
	}
	wrongETHProofs := make([]*types.ETHSignatureProof, totalProofs)
	for i := 0; i < totalProofs; i++ {
		n := fmt.Sprintf("eth-wrong-%d", i)
		sig, err := signEIP191Hex(ethWrongPriv, ethMsg(n))
		require.NoError(t, err)
		wrongETHProofs[i] = &types.ETHSignatureProof{Nonce: n, Signature: sig}
	}
	validETHSig, err := signEIP191Hex(ethValidPriv, ethMsg("eth-win"))
	require.NoError(t, err)
	validETHProof := &types.ETHSignatureProof{Nonce: "eth-win", Signature: validETHSig}

	mldsaApproval := &types.CollectionApproval{
		ApprovalId: "wave-mldsa",
		ApprovalCriteria: &types.ApprovalCriteria{
			EthSignatureChallenges: []*types.ETHSignatureChallenge{
				{Signer: mldsaValidPub, ChallengeTrackerId: "w-mldsa", Algorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65},
			},
		},
	}
	mldsaMsg := func(nonce string) string {
		return types.ETHSignatureChallengeMessage("bitbadges-wave-test", nonce, alice, "1", "", "collection", "wave-mldsa", "w-mldsa")
	}
	wrongMLDSAProofs := make([]*types.ETHSignatureProof, totalProofs)
	for i := 0; i < totalProofs; i++ {
		n := fmt.Sprintf("mldsa-wrong-%d", i)
		wrongMLDSAProofs[i] = &types.ETHSignatureProof{Nonce: n, Signature: signMLDSA65Hex(mldsaWrongPriv, mldsaMsg(n), true)}
	}
	validMLDSAProof := &types.ETHSignatureProof{Nonce: "mldsa-win", Signature: signMLDSA65Hex(mldsaValidPriv, mldsaMsg("mldsa-win"), true)}

	merkleUnsignedApproval := &types.CollectionApproval{
		ApprovalId: "wave-mk-u",
		ApprovalCriteria: &types.ApprovalCriteria{
			MerkleChallenges: []*types.MerkleChallenge{
				{
					Root:                merkleRoot,
					ExpectedProofLength: sdkmath.NewUint(merkleDepth),
					MaxUsesPerLeaf:      sdkmath.NewUint(1),
					ChallengeTrackerId:  "w-mk-u",
				},
			},
		},
	}

	merkleETHApproval := &types.CollectionApproval{
		ApprovalId: "wave-mk-eth",
		ApprovalCriteria: &types.ApprovalCriteria{
			MerkleChallenges: []*types.MerkleChallenge{
				{
					Root:                merkleRoot,
					ExpectedProofLength: sdkmath.NewUint(merkleDepth),
					MaxUsesPerLeaf:      sdkmath.NewUint(1),
					ChallengeTrackerId:  "w-mk-eth",
					LeafSigner:          ethValidAddr,
					LeafSignerAlgorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ETH_SECP256K1,
				},
			},
		},
	}
	merkleETHLeafMsg := func(leaf string) string {
		return types.MerkleLeafSignatureMessage("bitbadges-wave-test", leaf, alice, "1", "", "collection", "wave-mk-eth", "w-mk-eth")
	}
	wrongMerkleETHProofs := make([]*types.MerkleProof, totalProofs)
	for i := 0; i < totalProofs; i++ {
		lf := fmt.Sprintf("mk-eth-wrong-%d", i)
		sig, err := signEIP191Hex(ethWrongPriv, merkleETHLeafMsg(lf))
		require.NoError(t, err)
		wrongMerkleETHProofs[i] = &types.MerkleProof{Leaf: lf, Aunts: validAunts, LeafSignature: sig}
	}
	validMerkleETHSig, err := signEIP191Hex(ethValidPriv, merkleETHLeafMsg(validLeaf))
	require.NoError(t, err)
	validMerkleETHProof := &types.MerkleProof{Leaf: validLeaf, Aunts: validAunts, LeafSignature: validMerkleETHSig}

	merkleMLDSAApproval := &types.CollectionApproval{
		ApprovalId: "wave-mk-mldsa",
		ApprovalCriteria: &types.ApprovalCriteria{
			MerkleChallenges: []*types.MerkleChallenge{
				{
					Root:                merkleRoot,
					ExpectedProofLength: sdkmath.NewUint(merkleDepth),
					MaxUsesPerLeaf:      sdkmath.NewUint(1),
					ChallengeTrackerId:  "w-mk-mldsa",
					LeafSigner:          mldsaValidPub,
					LeafSignerAlgorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65,
				},
			},
		},
	}
	merkleMLDSALeafMsg := func(leaf string) string {
		return types.MerkleLeafSignatureMessage("bitbadges-wave-test", leaf, alice, "1", "", "collection", "wave-mk-mldsa", "w-mk-mldsa")
	}
	wrongMerkleMLDSAProofs := make([]*types.MerkleProof, totalProofs)
	for i := 0; i < totalProofs; i++ {
		lf := fmt.Sprintf("mk-mldsa-wrong-%d", i)
		wrongMerkleMLDSAProofs[i] = &types.MerkleProof{Leaf: lf, Aunts: validAunts, LeafSignature: signMLDSA65Hex(mldsaWrongPriv, merkleMLDSALeafMsg(lf), true)}
	}
	validMerkleMLDSAProof := &types.MerkleProof{Leaf: validLeaf, Aunts: validAunts, LeafSignature: signMLDSA65Hex(mldsaValidPriv, merkleMLDSALeafMsg(validLeaf), true)}

	type handlerSpec struct {
		name  string
		build func(winIdx int) func(ctx sdk.Context, k keeper.Keeper) (string, sdkmath.Uint, error)
	}

	handlers := []handlerSpec{
		{
			name: "UnsignedMerkle",
			build: func(winIdx int) func(ctx sdk.Context, k keeper.Keeper) (string, sdkmath.Uint, error) {
				proofs := make([]*types.MerkleProof, totalProofs)
				copy(proofs, wrongMerkleProofs)
				proofs[winIdx] = &types.MerkleProof{Leaf: validLeaf, Aunts: validAunts}
				return func(ctx sdk.Context, k keeper.Keeper) (string, sdkmath.Uint, error) {
					return k.HandleMerkleChallenges(ctx, colID, &types.Transfer{MerkleProofs: proofs}, merkleUnsignedApproval, meta, false)
				}
			},
		},
		{
			name: "ETHSecp256k1",
			build: func(winIdx int) func(ctx sdk.Context, k keeper.Keeper) (string, sdkmath.Uint, error) {
				proofs := make([]*types.ETHSignatureProof, totalProofs)
				copy(proofs, wrongETHProofs)
				proofs[winIdx] = validETHProof
				return func(ctx sdk.Context, k keeper.Keeper) (string, sdkmath.Uint, error) {
					det, err := k.HandleETHSignatureChallenges(ctx, colID, &types.Transfer{EthSignatureProofs: proofs}, ethApproval, meta, nil)
					return det, sdkmath.ZeroUint(), err
				}
			},
		},
		{
			name: "ETHMLDSA65",
			build: func(winIdx int) func(ctx sdk.Context, k keeper.Keeper) (string, sdkmath.Uint, error) {
				proofs := make([]*types.ETHSignatureProof, totalProofs)
				copy(proofs, wrongMLDSAProofs)
				proofs[winIdx] = validMLDSAProof
				return func(ctx sdk.Context, k keeper.Keeper) (string, sdkmath.Uint, error) {
					det, err := k.HandleETHSignatureChallenges(ctx, colID, &types.Transfer{EthSignatureProofs: proofs}, mldsaApproval, meta, nil)
					return det, sdkmath.ZeroUint(), err
				}
			},
		},
		{
			name: "MerkleETHSigner",
			build: func(winIdx int) func(ctx sdk.Context, k keeper.Keeper) (string, sdkmath.Uint, error) {
				proofs := make([]*types.MerkleProof, totalProofs)
				copy(proofs, wrongMerkleETHProofs)
				proofs[winIdx] = validMerkleETHProof
				return func(ctx sdk.Context, k keeper.Keeper) (string, sdkmath.Uint, error) {
					return k.HandleMerkleChallenges(ctx, colID, &types.Transfer{MerkleProofs: proofs}, merkleETHApproval, meta, false)
				}
			},
		},
		{
			name: "MerkleMLDSA65Signer",
			build: func(winIdx int) func(ctx sdk.Context, k keeper.Keeper) (string, sdkmath.Uint, error) {
				proofs := make([]*types.MerkleProof, totalProofs)
				copy(proofs, wrongMerkleMLDSAProofs)
				proofs[winIdx] = validMerkleMLDSAProof
				return func(ctx sdk.Context, k keeper.Keeper) (string, sdkmath.Uint, error) {
					return k.HandleMerkleChallenges(ctx, colID, &types.Transfer{MerkleProofs: proofs}, merkleMLDSAApproval, meta, false)
				}
			},
		},
	}

	for _, h := range handlers {
		h := h
		t.Run(h.name, func(t *testing.T) {
			for _, winIdx := range winIndices {
				winIdx := winIdx
				runFn := h.build(winIdx)

				t.Run(fmt.Sprintf("winIdx=%d", winIdx), func(t *testing.T) {
					var baseline challengeOutcome
					for idx, procs := range procsToTest {
						var executed int64
						out := runWithProcs(procs, func() challengeOutcome {
							cachedCtx, _ := baseCtx.CacheContext()
							runCtx := cachedCtx.WithGasMeter(storetypes.NewInfiniteGasMeter()).WithEventManager(sdk.NewEventManager())
							instKeeper, verifyCount := keeper.WithProofVerifyCounter(*chain.TokenizationKeeper)
							res := captureOOG(runCtx, func() (string, sdkmath.Uint, error) {
								return runFn(runCtx, instKeeper)
							}, nil, nil)
							executed = verifyCount.Load()
							return res
						})
						require.False(t, out.panicked, "unexpected panic at procs=%d", procs)
						require.Empty(t, out.errStr, "expected winning proof at idx=%d to succeed", winIdx)

						if idx == 0 {
							baseline = out
							require.Equal(t, int64(winIdx+1), executed, "serial path must execute exactly winIdx+1 verifications")
						} else {
							require.Equal(t, baseline, out, "parity mismatch at GOMAXPROCS=%d vs GOMAXPROCS=1", procs)
							if winIdx == 0 {
								require.Equal(t, int64(1), executed, "proof 0 fast path must execute zero extra verifications at GOMAXPROCS=%d", procs)
							} else {
								require.LessOrEqual(t, executed, int64(2*(winIdx+1)), "executed verifications must stay bounded at <= 2x checked proofs (procs=%d)", procs)
							}
						}
					}

					// Verify exact OOG parity at gas boundaries when proof 0 succeeds and across wave boundaries at winIdx=35.
					if winIdx == 0 || winIdx == 35 {
						rec := &recordingGasMeter{GasMeter: storetypes.NewInfiniteGasMeter()}
						runWithProcs(1, func() challengeOutcome {
							cachedCtx, _ := baseCtx.CacheContext()
							runCtx := cachedCtx.WithGasMeter(rec).WithEventManager(sdk.NewEventManager())
							return captureOOG(runCtx, func() (string, sdkmath.Uint, error) {
								return runFn(runCtx, *chain.TokenizationKeeper)
							}, nil, nil)
						})
						totalGas := rec.GasConsumed()
						require.Greater(t, totalGas, uint64(0))

						limits := []uint64{0, 1, totalGas - 1, totalGas}
						if len(rec.checkpoints) > 0 {
							firstCP := rec.checkpoints[0]
							if firstCP > 1 {
								limits = append(limits, firstCP-1, firstCP)
							}
							midCP := rec.checkpoints[len(rec.checkpoints)/2]
							if midCP > 1 {
								limits = append(limits, midCP-1, midCP)
							}
						}
						for _, limit := range limits {
							o1 := runWithProcs(1, func() challengeOutcome {
								cachedCtx, _ := baseCtx.CacheContext()
								runCtx := cachedCtx.WithGasMeter(storetypes.NewGasMeter(limit)).WithEventManager(sdk.NewEventManager())
								return captureOOG(runCtx, func() (string, sdkmath.Uint, error) {
									return runFn(runCtx, *chain.TokenizationKeeper)
								}, nil, nil)
							})
							o4 := runWithProcs(4, func() challengeOutcome {
								cachedCtx, _ := baseCtx.CacheContext()
								runCtx := cachedCtx.WithGasMeter(storetypes.NewGasMeter(limit)).WithEventManager(sdk.NewEventManager())
								return captureOOG(runCtx, func() (string, sdkmath.Uint, error) {
									return runFn(runCtx, *chain.TokenizationKeeper)
								}, nil, nil)
							})
							require.Equal(t, o1, o4, "OOG parity mismatch at winIdx=%d limit=%d", winIdx, limit)
						}
					}
				})
			}
		})
	}
}

// --- Benchmarks (run with GOMAXPROCS=1 vs GOMAXPROCS=4 and -benchmem) ---

func benchMLDSA65Batch(b *testing.B, n int) {
	chain := app.Setup(false)
	baseCtx := chain.NewContext(false).WithChainID("bitbadges-bench")
	_, pubValidHex := deterministicMLDSA65Key(101)
	privWrong, _ := deterministicMLDSA65Key(102)

	approval := &types.CollectionApproval{
		ApprovalId: "bench-mldsa",
		ApprovalCriteria: &types.ApprovalCriteria{
			EthSignatureChallenges: []*types.ETHSignatureChallenge{
				{Signer: pubValidHex, ChallengeTrackerId: "ch", Algorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65},
			},
		},
	}
	proofs := make([]*types.ETHSignatureProof, n)
	for i := 0; i < n; i++ {
		nonce := fmt.Sprintf("bench-%d", i)
		msg := types.ETHSignatureChallengeMessage("bitbadges-bench", nonce, alice, "1", "", "collection", "bench-mldsa", "ch")
		proofs[i] = &types.ETHSignatureProof{Nonce: nonce, Signature: signMLDSA65Hex(privWrong, msg, true)}
	}
	transfer := &types.Transfer{EthSignatureProofs: proofs}
	meta := keeper.TransferMetadata{InitiatedBy: alice, ApprovalLevel: "collection"}
	colID := sdkmath.NewUint(1)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ctx := baseCtx.WithGasMeter(storetypes.NewInfiniteGasMeter())
		_, err := chain.TokenizationKeeper.HandleETHSignatureChallenges(ctx, colID, transfer, approval, meta, nil)
		if err == nil {
			b.Fatal("expected invalid signature error")
		}
	}
}

func BenchmarkParallelProofs_MLDSA65_Single(b *testing.B)  { benchMLDSA65Batch(b, 1) }
func BenchmarkParallelProofs_MLDSA65_Batch8(b *testing.B)  { benchMLDSA65Batch(b, 8) }
func BenchmarkParallelProofs_MLDSA65_Batch16(b *testing.B) { benchMLDSA65Batch(b, 16) }

func benchETHSecp256k1Batch(b *testing.B, n int) {
	chain := app.Setup(false)
	baseCtx := chain.NewContext(false).WithChainID("bitbadges-bench")
	_, addrValid := deterministicETHKeyPair(b, 111)
	privWrong, _ := deterministicETHKeyPair(b, 112)

	approval := &types.CollectionApproval{
		ApprovalId: "bench-eth",
		ApprovalCriteria: &types.ApprovalCriteria{
			EthSignatureChallenges: []*types.ETHSignatureChallenge{
				{Signer: addrValid, ChallengeTrackerId: "ch", Algorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ETH_SECP256K1},
			},
		},
	}
	proofs := make([]*types.ETHSignatureProof, n)
	for i := 0; i < n; i++ {
		nonce := fmt.Sprintf("bench-%d", i)
		msg := types.ETHSignatureChallengeMessage("bitbadges-bench", nonce, alice, "1", "", "collection", "bench-eth", "ch")
		sig, err := signEIP191Hex(privWrong, msg)
		if err != nil {
			b.Fatal(err)
		}
		proofs[i] = &types.ETHSignatureProof{Nonce: nonce, Signature: sig}
	}
	transfer := &types.Transfer{EthSignatureProofs: proofs}
	meta := keeper.TransferMetadata{InitiatedBy: alice, ApprovalLevel: "collection"}
	colID := sdkmath.NewUint(1)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ctx := baseCtx.WithGasMeter(storetypes.NewInfiniteGasMeter())
		_, err := chain.TokenizationKeeper.HandleETHSignatureChallenges(ctx, colID, transfer, approval, meta, nil)
		if err == nil {
			b.Fatal("expected invalid signature error")
		}
	}
}

func BenchmarkParallelProofs_ETHSecp256k1_Single(b *testing.B)  { benchETHSecp256k1Batch(b, 1) }
func BenchmarkParallelProofs_ETHSecp256k1_Batch8(b *testing.B)  { benchETHSecp256k1Batch(b, 8) }
func BenchmarkParallelProofs_ETHSecp256k1_Batch16(b *testing.B) { benchETHSecp256k1Batch(b, 16) }

func benchMerkleDepth20Batch(b *testing.B, n int) {
	chain := app.Setup(false)
	baseCtx := chain.NewContext(false).WithChainID("bitbadges-bench")
	const depth = types.MaxMerkleProofLength
	targetRoot, _ := buildDeepMerkleProof("target-leaf", depth, 121)

	approval := &types.CollectionApproval{
		ApprovalId: "bench-merkle",
		ApprovalCriteria: &types.ApprovalCriteria{
			MerkleChallenges: []*types.MerkleChallenge{
				{
					Root:                targetRoot,
					ExpectedProofLength: sdkmath.NewUint(depth),
					MaxUsesPerLeaf:      sdkmath.NewUint(1),
					ChallengeTrackerId:  "ch",
				},
			},
		},
	}
	proofs := make([]*types.MerkleProof, n)
	for i := 0; i < n; i++ {
		lf := fmt.Sprintf("bench-leaf-%d", i)
		_, aunts := buildDeepMerkleProof(lf, depth, byte(130+i))
		proofs[i] = &types.MerkleProof{Leaf: lf, Aunts: aunts}
	}
	transfer := &types.Transfer{MerkleProofs: proofs}
	meta := keeper.TransferMetadata{InitiatedBy: alice, ApprovalLevel: "collection"}
	colID := sdkmath.NewUint(1)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ctx := baseCtx.WithGasMeter(storetypes.NewInfiniteGasMeter())
		_, _, err := chain.TokenizationKeeper.HandleMerkleChallenges(ctx, colID, transfer, approval, meta, true)
		if err == nil {
			b.Fatal("expected invalid merkle proof error")
		}
	}
}

func BenchmarkParallelProofs_MerkleDepth20_Single(b *testing.B)  { benchMerkleDepth20Batch(b, 1) }
func BenchmarkParallelProofs_MerkleDepth20_Batch16(b *testing.B) { benchMerkleDepth20Batch(b, 16) }
func BenchmarkParallelProofs_MerkleDepth20_Batch32(b *testing.B) { benchMerkleDepth20Batch(b, 32) }

func BenchmarkParallelProofs_MerkleMLDSA65Leaf_Batch8(b *testing.B) {
	chain := app.Setup(false)
	baseCtx := chain.NewContext(false).WithChainID("bitbadges-bench")
	_, pubValidHex := deterministicMLDSA65Key(141)
	privWrong, _ := deterministicMLDSA65Key(142)
	const depth = 10
	targetRoot, aunts := buildDeepMerkleProof("target-leaf", depth, 143)

	approval := &types.CollectionApproval{
		ApprovalId: "bench-mk-mldsa",
		ApprovalCriteria: &types.ApprovalCriteria{
			MerkleChallenges: []*types.MerkleChallenge{
				{
					Root:                targetRoot,
					ExpectedProofLength: sdkmath.NewUint(depth),
					MaxUsesPerLeaf:      sdkmath.NewUint(1),
					ChallengeTrackerId:  "ch",
					LeafSigner:          pubValidHex,
					LeafSignerAlgorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65,
				},
			},
		},
	}
	proofs := make([]*types.MerkleProof, 8)
	for i := 0; i < 8; i++ {
		lf := fmt.Sprintf("bench-leaf-%d", i)
		msg := types.MerkleLeafSignatureMessage("bitbadges-bench", lf, alice, "1", "", "collection", "bench-mk-mldsa", "ch")
		proofs[i] = &types.MerkleProof{Leaf: lf, Aunts: aunts, LeafSignature: signMLDSA65Hex(privWrong, msg, true)}
	}
	transfer := &types.Transfer{MerkleProofs: proofs}
	meta := keeper.TransferMetadata{InitiatedBy: alice, ApprovalLevel: "collection"}
	colID := sdkmath.NewUint(1)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ctx := baseCtx.WithGasMeter(storetypes.NewInfiniteGasMeter())
		_, _, err := chain.TokenizationKeeper.HandleMerkleChallenges(ctx, colID, transfer, approval, meta, true)
		if err == nil {
			b.Fatal("expected invalid leaf signature error")
		}
	}
}

func BenchmarkParallelProofs_MerkleETHLeaf_Batch8(b *testing.B) {
	chain := app.Setup(false)
	baseCtx := chain.NewContext(false).WithChainID("bitbadges-bench")
	_, addrValid := deterministicETHKeyPair(b, 151)
	privWrong, _ := deterministicETHKeyPair(b, 152)
	const depth = 10
	targetRoot, aunts := buildDeepMerkleProof("target-leaf", depth, 153)

	approval := &types.CollectionApproval{
		ApprovalId: "bench-mk-eth",
		ApprovalCriteria: &types.ApprovalCriteria{
			MerkleChallenges: []*types.MerkleChallenge{
				{
					Root:                targetRoot,
					ExpectedProofLength: sdkmath.NewUint(depth),
					MaxUsesPerLeaf:      sdkmath.NewUint(1),
					ChallengeTrackerId:  "ch",
					LeafSigner:          addrValid,
					LeafSignerAlgorithm: types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ETH_SECP256K1,
				},
			},
		},
	}
	proofs := make([]*types.MerkleProof, 8)
	for i := 0; i < 8; i++ {
		lf := fmt.Sprintf("bench-leaf-%d", i)
		msg := types.MerkleLeafSignatureMessage("bitbadges-bench", lf, alice, "1", "", "collection", "bench-mk-eth", "ch")
		sig, err := signEIP191Hex(privWrong, msg)
		if err != nil {
			b.Fatal(err)
		}
		proofs[i] = &types.MerkleProof{Leaf: lf, Aunts: aunts, LeafSignature: sig}
	}
	transfer := &types.Transfer{MerkleProofs: proofs}
	meta := keeper.TransferMetadata{InitiatedBy: alice, ApprovalLevel: "collection"}
	colID := sdkmath.NewUint(1)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ctx := baseCtx.WithGasMeter(storetypes.NewInfiniteGasMeter())
		_, _, err := chain.TokenizationKeeper.HandleMerkleChallenges(ctx, colID, transfer, approval, meta, true)
		if err == nil {
			b.Fatal("expected invalid leaf signature error")
		}
	}
}
