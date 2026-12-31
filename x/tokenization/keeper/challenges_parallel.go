package keeper

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"runtime"
	"sync"
	"sync/atomic"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	cmtmldsa65 "github.com/cometbft/cometbft/crypto/mldsa65"
	sdk "github.com/cosmos/cosmos-sdk/types"
	ethcommon "github.com/ethereum/go-ethereum/common"
	"github.com/storyicon/sigverify"
)

const (
	// Parallelization thresholds keep single-proof and small-batch executions strictly
	// zero-goroutine serial so latency on small transactions has zero spawn overhead.
	parallelMLDSA65Threshold = 2
	parallelETHSecpThreshold = 4
	parallelMerkleThreshold  = 8

	// Cap worker goroutines to avoid oversubscription on high-core hosts.
	maxProofVerifyWorkers = 16

	// Maximum wave sizes bound parallel dispatch granularity while incremental
	// wave sizing keeps speculative work proportional to proofs already checked.
	signatureParallelMaxWave = 64
	merkleParallelWaveSize   = 32
)

// hexNibbleTable maps ASCII hex characters to their 4-bit value, or 0xFF if invalid.
var hexNibbleTable = func() [256]byte {
	var t [256]byte
	for i := range t {
		t[i] = 0xFF
	}
	for c := byte('0'); c <= '9'; c++ {
		t[c] = c - '0'
	}
	for c := byte('a'); c <= 'f'; c++ {
		t[c] = c - 'a' + 10
	}
	for c := byte('A'); c <= 'F'; c++ {
		t[c] = c - 'A' + 10
	}
	return t
}()

type mldsaVerifyResult struct {
	decodeOK bool
	verified bool
}

type ethMerkleVerifyResult struct {
	sigValid bool
	merkleOK bool
}

type mldsaMerkleVerifyResult struct {
	decodeOK bool
	sigValid bool
	merkleOK bool
}

func proofVerifyWorkerCount(jobs int, threshold int) int {
	if jobs < threshold {
		return 1
	}
	procs := runtime.GOMAXPROCS(0)
	if procs <= 1 {
		return 1
	}
	workers := procs
	if workers > maxProofVerifyWorkers {
		workers = maxProofVerifyWorkers
	}
	if workers > jobs {
		workers = jobs
	}
	return workers
}

func gasRemaining(ctx sdk.Context) uint64 {
	gm := ctx.GasMeter()
	if gm == nil {
		return math.MaxUint64
	}
	return gm.GasRemaining()
}

func affordableCount(rem, perItem uint64, maxItems int) int {
	if perItem == 0 || maxItems <= 0 {
		return maxItems
	}
	q := rem / perItem
	if q >= uint64(maxItems) {
		return maxItems
	}
	return int(q)
}

func nextIncrementalWaveLen(maxWave, affordable, chargedSoFar int) int {
	limit := chargedSoFar
	if limit < 1 {
		limit = 1
	}
	waveLen := maxWave
	if affordable < waveLen {
		waveLen = affordable
	}
	if limit < waveLen {
		waveLen = limit
	}
	return waveLen
}

func (k Keeper) recordProofVerify() {
	if k.proofVerifyCounter != nil {
		k.proofVerifyCounter.Add(1)
	}
}

// runParallelIndexed executes pure read-only work fn(idx) for idx in [0, n) across
// a bounded worker pool using atomic work claiming. Each invocation MUST only write
// to its own disjoint slot idx and MUST NOT touch ctx, GasMeter, KVStore, or events.
func runParallelIndexed(n int, workers int, fn func(idx int)) {
	if workers <= 1 || n <= 1 {
		for i := 0; i < n; i++ {
			fn(i)
		}
		return
	}
	if workers > n {
		workers = n
	}
	var nextIdx atomic.Int64
	var wg sync.WaitGroup
	wg.Add(workers - 1)
	for w := 1; w < workers; w++ {
		// determinism-ok: pure read-only crypto into indexed slots; gas, state, and errors reduced serially in 0..N-1 order
		go func() {
			defer wg.Done()
			for {
				idx := int(nextIdx.Add(1) - 1)
				if idx >= n {
					return
				}
				fn(idx)
			}
		}()
	}
	for {
		idx := int(nextIdx.Add(1) - 1)
		if idx >= n {
			break
		}
		fn(idx)
	}
	wg.Wait()
}

// runParallelChunks executes pure read-only work fn(start, end) partitioning [0, n)
// into contiguous chunks across a bounded worker pool for uniform-cost tasks such as
// fixed-depth Merkle path verification.
func runParallelChunks(n int, workers int, fn func(start, end int)) {
	if workers <= 1 || n <= 1 {
		fn(0, n)
		return
	}
	if workers > n {
		workers = n
	}
	chunk := (n + workers - 1) / workers
	var wg sync.WaitGroup
	for w := 1; w < workers; w++ {
		start := w * chunk
		if start >= n {
			break
		}
		end := start + chunk
		if end > n {
			end = n
		}
		wg.Add(1)
		// determinism-ok: pure read-only crypto into indexed slots; gas, state, and errors reduced serially in 0..N-1 order
		go func(s, e int) {
			defer wg.Done()
			fn(s, e)
		}(start, end)
	}
	end0 := chunk
	if end0 > n {
		end0 = n
	}
	fn(0, end0)
	wg.Wait()
}

// verifyMerklePathPure computes a SHA-256 Merkle path check with zero heap allocations
// (for leaves <= 128 bytes) and zero side effects (no ctx, no GasMeter, no KVStore).
func verifyMerklePathPure(leaf string, expectedRoot string, aunts []*types.MerklePathItem) bool {
	var currHash [32]byte
	if len(leaf) <= 128 {
		var leafBuf [128]byte
		n := copy(leafBuf[:], leaf)
		currHash = sha256.Sum256(leafBuf[:n])
	} else {
		currHash = sha256.Sum256([]byte(leaf))
	}

	var combined [64]byte
	for _, aunt := range aunts {
		if aunt == nil || len(aunt.Aunt) != types.MerkleAuntHexLength {
			return false
		}
		auntStr := aunt.Aunt
		_ = auntStr[types.MerkleAuntHexLength-1]
		var dst []byte
		if aunt.OnRight {
			copy(combined[:32], currHash[:])
			dst = combined[32:]
		} else {
			dst = combined[:32]
			copy(combined[32:], currHash[:])
		}
		_ = dst[31]
		var invalid byte
		for i := 0; i < 32; i++ {
			hi := hexNibbleTable[auntStr[2*i]]
			lo := hexNibbleTable[auntStr[2*i+1]]
			invalid |= hi | lo
			dst[i] = (hi << 4) | lo
		}
		if invalid&0xF0 != 0 {
			return false
		}
		currHash = sha256.Sum256(combined[:])
	}

	if len(expectedRoot) != 64 {
		return false
	}
	var hexCurrHash [64]byte
	hex.Encode(hexCurrHash[:], currHash[:])
	for i := 0; i < 64; i++ {
		if hexCurrHash[i] != expectedRoot[i] {
			return false
		}
	}
	return true
}

// chargeMerklePathGas charges the exact sequence of GasMeter operations performed by
// CheckMerklePath for a validated proof of depth `steps`, preserving stride-1 OOG parity.
func chargeMerklePathGas(ctx sdk.Context, steps int) {
	gm := ctx.GasMeter()
	if gm == nil {
		return
	}
	gm.ConsumeGas(types.MerklePathBaseGas, "merkle path leaf hash")
	for i := 0; i < steps; i++ {
		gm.ConsumeGas(types.MerklePathStepGas, "merkle path step")
	}
}

func ethChallengeSigMsg(
	bindTransferPayload bool,
	chainID, nonce, initiatorAddress, collectionIdStr, approverAddress, approvalLevel, approvalId, challengeId, transferDigest string,
) string {
	if bindTransferPayload {
		return types.ETHSignatureChallengeMessageBound(chainID, nonce, initiatorAddress, collectionIdStr, approverAddress, approvalLevel, approvalId, challengeId, transferDigest)
	}
	return types.ETHSignatureChallengeMessage(chainID, nonce, initiatorAddress, collectionIdStr, approverAddress, approvalLevel, approvalId, challengeId)
}

func merkleLeafSigMsg(
	algo types.SignatureAlgorithm,
	chainID, leafValue, creatorAddress, collectionIdStr, approverAddress, approvalLevel, approvalId, challengeId string,
) string {
	if algo == types.SignatureAlgorithm_SIGNATURE_ALGORITHM_UNSPECIFIED {
		return leafValue + "-" + creatorAddress
	}
	return types.MerkleLeafSignatureMessage(
		chainID,
		leafValue,
		creatorAddress,
		collectionIdStr,
		approverAddress,
		approvalLevel,
		approvalId,
		challengeId,
	)
}

func merkleIneligibleDetailedError(
	proof *types.MerkleProof,
	expectedProofLenInt int,
	useCreatorAddressAsLeaf bool,
	creatorAddress string,
) string {
	if len(proof.Aunts) != expectedProofLenInt {
		return "invalid proof length"
	}
	leafValue := proof.Leaf
	if useCreatorAddressAsLeaf {
		leafValue = creatorAddress
	}
	if leafValue == "" {
		return "empty leaf"
	}
	return "invalid leaf signature"
}

// handleETHSecp256k1Challenge verifies 1-of-N ETH secp256k1 proofs for a single challenge
// using deterministic indexed-slot parallel verification when eligible & gas-affordable
// batch size meets parallelETHSecpThreshold.
func (k Keeper) handleETHSecp256k1Challenge(
	ctx sdk.Context,
	collectionId sdkmath.Uint,
	collectionIdStr string,
	chainID string,
	initiatorAddress string,
	approverAddress string,
	approvalLevel string,
	approvalId string,
	challenge *types.ETHSignatureChallenge,
	ethAddress ethcommon.Address,
	transferDigest string,
	ethSignatureProofs []*types.ETHSignatureProof,
) bool {
	challengeId := challenge.ChallengeTrackerId
	bindPayload := challenge.BindTransferPayload

	// Fast zero-overhead serial path when batch is below threshold or single-core.
	if proofVerifyWorkerCount(len(ethSignatureProofs), parallelETHSecpThreshold) <= 1 {
		for _, proof := range ethSignatureProofs {
			if proof.Nonce == "" || proof.Signature == "" || len(proof.Signature) > types.MaxETHSecp256k1SignatureHexLength {
				continue
			}
			signatureString := ethChallengeSigMsg(bindPayload, chainID, proof.Nonce, initiatorAddress, collectionIdStr, approverAddress, approvalLevel, approvalId, challengeId, transferDigest)
			ctx.GasMeter().ConsumeGas(types.ETHSignatureRecoveryGas, "ETH signature recovery")
			k.recordProofVerify()
			isValid, err := sigverify.VerifyEllipticCurveHexSignatureEx(ethAddress, []byte(signatureString), proof.Signature)
			if !isValid || err != nil {
				continue
			}
			if k.checkAndRecordETHSignatureUse(ctx, collectionId, collectionIdStr, initiatorAddress, approverAddress, approvalLevel, approvalId, challengeId, bindPayload, transferDigest, proof) {
				return true
			}
		}
		return false
	}

	candidates := make([]int, 0, len(ethSignatureProofs))
	for i, proof := range ethSignatureProofs {
		if proof.Nonce == "" || proof.Signature == "" || len(proof.Signature) > types.MaxETHSecp256k1SignatureHexLength {
			continue
		}
		candidates = append(candidates, i)
	}
	if len(candidates) == 0 {
		return false
	}

	// Verify the first eligible proof serially before dispatching any parallel wave.
	pos := 0
	chargedSoFar := 0
	{
		proof := ethSignatureProofs[candidates[0]]
		signatureString := ethChallengeSigMsg(bindPayload, chainID, proof.Nonce, initiatorAddress, collectionIdStr, approverAddress, approvalLevel, approvalId, challengeId, transferDigest)
		ctx.GasMeter().ConsumeGas(types.ETHSignatureRecoveryGas, "ETH signature recovery")
		chargedSoFar++
		pos = 1
		k.recordProofVerify()
		isValid, err := sigverify.VerifyEllipticCurveHexSignatureEx(ethAddress, []byte(signatureString), proof.Signature)
		if isValid && err == nil {
			if k.checkAndRecordETHSignatureUse(ctx, collectionId, collectionIdStr, initiatorAddress, approverAddress, approvalLevel, approvalId, challengeId, bindPayload, transferDigest, proof) {
				return true
			}
		}
	}

	for pos < len(candidates) {
		remaining := len(candidates) - pos
		affordable := affordableCount(gasRemaining(ctx), types.ETHSignatureRecoveryGas, remaining)
		if proofVerifyWorkerCount(affordable, parallelETHSecpThreshold) <= 1 {
			for ; pos < len(candidates); pos++ {
				proof := ethSignatureProofs[candidates[pos]]
				signatureString := ethChallengeSigMsg(bindPayload, chainID, proof.Nonce, initiatorAddress, collectionIdStr, approverAddress, approvalLevel, approvalId, challengeId, transferDigest)
				ctx.GasMeter().ConsumeGas(types.ETHSignatureRecoveryGas, "ETH signature recovery")
				k.recordProofVerify()
				isValid, err := sigverify.VerifyEllipticCurveHexSignatureEx(ethAddress, []byte(signatureString), proof.Signature)
				if !isValid || err != nil {
					continue
				}
				if k.checkAndRecordETHSignatureUse(ctx, collectionId, collectionIdStr, initiatorAddress, approverAddress, approvalLevel, approvalId, challengeId, bindPayload, transferDigest, proof) {
					return true
				}
			}
			return false
		}

		waveLen := nextIncrementalWaveLen(signatureParallelMaxWave, affordable, chargedSoFar)
		workers := proofVerifyWorkerCount(waveLen, parallelETHSecpThreshold)
		if workers <= 1 {
			proof := ethSignatureProofs[candidates[pos]]
			pos++
			signatureString := ethChallengeSigMsg(bindPayload, chainID, proof.Nonce, initiatorAddress, collectionIdStr, approverAddress, approvalLevel, approvalId, challengeId, transferDigest)
			ctx.GasMeter().ConsumeGas(types.ETHSignatureRecoveryGas, "ETH signature recovery")
			chargedSoFar++
			k.recordProofVerify()
			isValid, err := sigverify.VerifyEllipticCurveHexSignatureEx(ethAddress, []byte(signatureString), proof.Signature)
			if !isValid || err != nil {
				continue
			}
			if k.checkAndRecordETHSignatureUse(ctx, collectionId, collectionIdStr, initiatorAddress, approverAddress, approvalLevel, approvalId, challengeId, bindPayload, transferDigest, proof) {
				return true
			}
			continue
		}

		waveCandidates := candidates[pos : pos+waveLen]
		results := make([]bool, waveLen)

		runParallelIndexed(waveLen, workers, func(s int) {
			proof := ethSignatureProofs[waveCandidates[s]]
			signatureString := ethChallengeSigMsg(bindPayload, chainID, proof.Nonce, initiatorAddress, collectionIdStr, approverAddress, approvalLevel, approvalId, challengeId, transferDigest)
			k.recordProofVerify()
			isValid, err := sigverify.VerifyEllipticCurveHexSignatureEx(ethAddress, []byte(signatureString), proof.Signature)
			results[s] = isValid && err == nil
		})

		for s := 0; s < waveLen; s++ {
			proof := ethSignatureProofs[waveCandidates[s]]
			ctx.GasMeter().ConsumeGas(types.ETHSignatureRecoveryGas, "ETH signature recovery")
			chargedSoFar++
			if !results[s] {
				continue
			}
			if k.checkAndRecordETHSignatureUse(ctx, collectionId, collectionIdStr, initiatorAddress, approverAddress, approvalLevel, approvalId, challengeId, bindPayload, transferDigest, proof) {
				return true
			}
		}

		pos += waveLen
	}
	return false
}

// handleETHMLDSA65Challenge verifies 1-of-N ML-DSA-65 proofs for a single challenge
// while preserving lazy single pubkey unpacking, exact gas charging, stride-1 OOG
// panic points, and deterministic indexed-slot parallel verification for N >= 2.
func (k Keeper) handleETHMLDSA65Challenge(
	ctx sdk.Context,
	collectionId sdkmath.Uint,
	collectionIdStr string,
	chainID string,
	initiatorAddress string,
	approverAddress string,
	approvalLevel string,
	approvalId string,
	challenge *types.ETHSignatureChallenge,
	transferDigest string,
	ethSignatureProofs []*types.ETHSignatureProof,
) (bool, string, error) {
	challengeId := challenge.ChallengeTrackerId
	signerAddress := challenge.Signer
	bindPayload := challenge.BindTransferPayload

	var (
		mldsaPubKey       cmtmldsa65.PubKey
		mldsaPubKeyParsed bool
	)

	// Fast zero-overhead serial path when batch is below threshold or single-core.
	if proofVerifyWorkerCount(len(ethSignatureProofs), parallelMLDSA65Threshold) <= 1 {
		for _, proof := range ethSignatureProofs {
			if proof.Nonce == "" || proof.Signature == "" || !types.HasMLDSA65SignatureHexLength(proof.Signature) {
				continue
			}
			ctx.GasMeter().ConsumeGas(types.MLDSA65SignatureDecodeGas, "ML-DSA-65 challenge signature hex decode")
			sigBytes, err := types.DecodeMLDSA65SignatureHex(proof.Signature)
			if err != nil {
				continue
			}
			if !mldsaPubKeyParsed {
				ctx.GasMeter().ConsumeGas(types.MLDSA65PubKeyUnpackGas, "ML-DSA-65 pubkey unpack")
				pubBytes, err := types.ValidateMLDSA65PublicKeyHex(signerAddress)
				if err != nil {
					detErrMsg := fmt.Sprintf("invalid ML-DSA-65 signer: %s", err.Error())
					return false, detErrMsg, sdkerrors.Wrap(types.ErrInvalidAddress, detErrMsg)
				}
				parsed, err := k.parseMLDSA65PubKey(pubBytes)
				if err != nil {
					detErrMsg := fmt.Sprintf("invalid ML-DSA-65 signer: %s", err.Error())
					return false, detErrMsg, sdkerrors.Wrap(types.ErrInvalidAddress, detErrMsg)
				}
				mldsaPubKey = parsed
				mldsaPubKeyParsed = true
			}
			signatureString := ethChallengeSigMsg(bindPayload, chainID, proof.Nonce, initiatorAddress, collectionIdStr, approverAddress, approvalLevel, approvalId, challengeId, transferDigest)
			ctx.GasMeter().ConsumeGas(types.MLDSA65SignatureVerifyGas, "ML-DSA-65 challenge signature verify")
			k.recordProofVerify()
			if !mldsaPubKey.VerifySignature([]byte(signatureString), sigBytes) {
				continue
			}
			if k.checkAndRecordETHSignatureUse(ctx, collectionId, collectionIdStr, initiatorAddress, approverAddress, approvalLevel, approvalId, challengeId, bindPayload, transferDigest, proof) {
				return true, "", nil
			}
		}
		return false, "", nil
	}

	candidates := make([]int, 0, len(ethSignatureProofs))
	for i, proof := range ethSignatureProofs {
		if proof.Nonce == "" || proof.Signature == "" || !types.HasMLDSA65SignatureHexLength(proof.Signature) {
			continue
		}
		candidates = append(candidates, i)
	}

	// Step 1: Consume any leading malformed-hex proofs serially until the first valid-hex
	// proof triggers the single lazy ML-DSA-65 public key unpack, then verify that first
	// proof serially before dispatching any parallel wave.
	pos := 0
	chargedSoFar := 0
	for pos < len(candidates) {
		proof := ethSignatureProofs[candidates[pos]]
		ctx.GasMeter().ConsumeGas(types.MLDSA65SignatureDecodeGas, "ML-DSA-65 challenge signature hex decode")
		sigBytes, err := types.DecodeMLDSA65SignatureHex(proof.Signature)
		if err != nil {
			pos++
			continue
		}
		ctx.GasMeter().ConsumeGas(types.MLDSA65PubKeyUnpackGas, "ML-DSA-65 pubkey unpack")
		pubBytes, err := types.ValidateMLDSA65PublicKeyHex(signerAddress)
		if err != nil {
			detErrMsg := fmt.Sprintf("invalid ML-DSA-65 signer: %s", err.Error())
			return false, detErrMsg, sdkerrors.Wrap(types.ErrInvalidAddress, detErrMsg)
		}
		parsed, err := k.parseMLDSA65PubKey(pubBytes)
		if err != nil {
			detErrMsg := fmt.Sprintf("invalid ML-DSA-65 signer: %s", err.Error())
			return false, detErrMsg, sdkerrors.Wrap(types.ErrInvalidAddress, detErrMsg)
		}
		mldsaPubKey = parsed
		mldsaPubKeyParsed = true

		signatureString := ethChallengeSigMsg(bindPayload, chainID, proof.Nonce, initiatorAddress, collectionIdStr, approverAddress, approvalLevel, approvalId, challengeId, transferDigest)
		ctx.GasMeter().ConsumeGas(types.MLDSA65SignatureVerifyGas, "ML-DSA-65 challenge signature verify")
		chargedSoFar++
		pos++
		k.recordProofVerify()
		if mldsaPubKey.VerifySignature([]byte(signatureString), sigBytes) {
			if k.checkAndRecordETHSignatureUse(ctx, collectionId, collectionIdStr, initiatorAddress, approverAddress, approvalLevel, approvalId, challengeId, bindPayload, transferDigest, proof) {
				return true, "", nil
			}
		}
		break
	}

	if !mldsaPubKeyParsed {
		return false, "", nil
	}

	// Step 2: Process remaining candidates with incremental wave sizing bounded by
	// proofs already verified and charged.
	const perExtraProofGas = types.MLDSA65SignatureDecodeGas + types.MLDSA65SignatureVerifyGas
	for pos < len(candidates) {
		remaining := len(candidates) - pos
		affordable := affordableCount(gasRemaining(ctx), perExtraProofGas, remaining)
		if proofVerifyWorkerCount(affordable, parallelMLDSA65Threshold) <= 1 {
			for ; pos < len(candidates); pos++ {
				proof := ethSignatureProofs[candidates[pos]]
				ctx.GasMeter().ConsumeGas(types.MLDSA65SignatureDecodeGas, "ML-DSA-65 challenge signature hex decode")
				sigBytes, err := types.DecodeMLDSA65SignatureHex(proof.Signature)
				if err != nil {
					continue
				}
				signatureString := ethChallengeSigMsg(bindPayload, chainID, proof.Nonce, initiatorAddress, collectionIdStr, approverAddress, approvalLevel, approvalId, challengeId, transferDigest)
				ctx.GasMeter().ConsumeGas(types.MLDSA65SignatureVerifyGas, "ML-DSA-65 challenge signature verify")
				k.recordProofVerify()
				if !mldsaPubKey.VerifySignature([]byte(signatureString), sigBytes) {
					continue
				}
				if k.checkAndRecordETHSignatureUse(ctx, collectionId, collectionIdStr, initiatorAddress, approverAddress, approvalLevel, approvalId, challengeId, bindPayload, transferDigest, proof) {
					return true, "", nil
				}
			}
			return false, "", nil
		}

		waveLen := nextIncrementalWaveLen(signatureParallelMaxWave, affordable, chargedSoFar)
		workers := proofVerifyWorkerCount(waveLen, parallelMLDSA65Threshold)
		if workers <= 1 {
			proof := ethSignatureProofs[candidates[pos]]
			pos++
			ctx.GasMeter().ConsumeGas(types.MLDSA65SignatureDecodeGas, "ML-DSA-65 challenge signature hex decode")
			sigBytes, err := types.DecodeMLDSA65SignatureHex(proof.Signature)
			if err != nil {
				continue
			}
			signatureString := ethChallengeSigMsg(bindPayload, chainID, proof.Nonce, initiatorAddress, collectionIdStr, approverAddress, approvalLevel, approvalId, challengeId, transferDigest)
			ctx.GasMeter().ConsumeGas(types.MLDSA65SignatureVerifyGas, "ML-DSA-65 challenge signature verify")
			chargedSoFar++
			k.recordProofVerify()
			if !mldsaPubKey.VerifySignature([]byte(signatureString), sigBytes) {
				continue
			}
			if k.checkAndRecordETHSignatureUse(ctx, collectionId, collectionIdStr, initiatorAddress, approverAddress, approvalLevel, approvalId, challengeId, bindPayload, transferDigest, proof) {
				return true, "", nil
			}
			continue
		}

		waveStart := pos
		results := make([]mldsaVerifyResult, waveLen)

		runParallelIndexed(waveLen, workers, func(s int) {
			proof := ethSignatureProofs[candidates[waveStart+s]]
			sigBytes, err := types.DecodeMLDSA65SignatureHex(proof.Signature)
			if err != nil {
				return
			}
			signatureString := ethChallengeSigMsg(bindPayload, chainID, proof.Nonce, initiatorAddress, collectionIdStr, approverAddress, approvalLevel, approvalId, challengeId, transferDigest)
			k.recordProofVerify()
			results[s] = mldsaVerifyResult{
				decodeOK: true,
				verified: mldsaPubKey.VerifySignature([]byte(signatureString), sigBytes),
			}
		})

		for s := 0; s < waveLen; s++ {
			proof := ethSignatureProofs[candidates[waveStart+s]]
			ctx.GasMeter().ConsumeGas(types.MLDSA65SignatureDecodeGas, "ML-DSA-65 challenge signature hex decode")
			if !results[s].decodeOK {
				continue
			}
			ctx.GasMeter().ConsumeGas(types.MLDSA65SignatureVerifyGas, "ML-DSA-65 challenge signature verify")
			chargedSoFar++
			if !results[s].verified {
				continue
			}
			if k.checkAndRecordETHSignatureUse(ctx, collectionId, collectionIdStr, initiatorAddress, approverAddress, approvalLevel, approvalId, challengeId, bindPayload, transferDigest, proof) {
				return true, "", nil
			}
		}

		pos += waveLen
	}
	return false, "", nil
}

// handleMerkleNoSignerChallenge verifies 1-of-N unsigned Merkle proofs for a single
// challenge using static-chunked indexed-slot parallel SHA-256 verification when
// eligible & gas-affordable count meets parallelMerkleThreshold.
func (k Keeper) handleMerkleNoSignerChallenge(
	ctx sdk.Context,
	collectionId sdkmath.Uint,
	collectionIdStr string,
	creatorAddress string,
	approverAddress string,
	approvalLevel string,
	approvalId string,
	challenge *types.MerkleChallenge,
	expectedProofLenInt int,
	leftmostLeafIndex sdkmath.Uint,
	useLeafIndexForTransferOrder bool,
	merkleProofs []*types.MerkleProof,
	simulation bool,
	numIncrements sdkmath.Uint,
) (hasValidSolution bool, detailedErrorStr string, outNumIncrements sdkmath.Uint, fatalDetErrMsg string, fatalErr error) {
	outNumIncrements = numIncrements
	root := challenge.Root
	challengeId := challenge.ChallengeTrackerId
	useCreator := challenge.UseCreatorAddressAsLeaf

	reduceSerialFrom := func(startIdx int) (bool, string, sdkmath.Uint, string, error) {
		for idx := startIdx; idx < len(merkleProofs); idx++ {
			proof := merkleProofs[idx]
			detailedErrorStr = ""
			if len(proof.Aunts) != expectedProofLenInt {
				detailedErrorStr = "invalid proof length"
				continue
			}
			leafValue := proof.Leaf
			if useCreator {
				leafValue = creatorAddress
			}
			if leafValue == "" {
				detailedErrorStr = "empty leaf"
				continue
			}
			var (
				leafIndex       sdkmath.Uint
				leafIndexLoaded bool
			)
			if useLeafIndexForTransferOrder {
				leafIndex = GetLeafIndex(proof.Aunts)
				leafIndexLoaded = true
				if leafIndex.LT(leftmostLeafIndex) {
					detErrMsg := fmt.Sprintf("leaf index %s is less than leftmost leaf index %s, invalid for predetermined balance calculation", leafIndex.String(), leftmostLeafIndex.String())
					return false, detailedErrorStr, outNumIncrements, detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
				}
				outNumIncrements = leafIndex.Sub(leftmostLeafIndex)
			}
			chargeMerklePathGas(ctx, expectedProofLenInt)
			k.recordProofVerify()
			if !verifyMerklePathPure(leafValue, root, proof.Aunts) {
				detailedErrorStr = ""
				continue
			}
			if !leafIndexLoaded {
				leafIndex = GetLeafIndex(proof.Aunts)
			}
			useErrStr, fDet, fErr, ok := k.checkAndRecordMerkleLeafUse(ctx, collectionId, collectionIdStr, creatorAddress, approverAddress, approvalLevel, approvalId, challengeId, challenge.MaxUsesPerLeaf, leafIndex, leftmostLeafIndex, simulation)
			if fErr != nil {
				return false, detailedErrorStr, outNumIncrements, fDet, fErr
			}
			if !ok {
				detailedErrorStr = useErrStr
				continue
			}
			return true, detailedErrorStr, outNumIncrements, "", nil
		}
		return false, detailedErrorStr, outNumIncrements, "", nil
	}

	if proofVerifyWorkerCount(len(merkleProofs), parallelMerkleThreshold) <= 1 {
		return reduceSerialFrom(0)
	}

	eligible := make([]int, 0, len(merkleProofs))
	for i, proof := range merkleProofs {
		if len(proof.Aunts) != expectedProofLenInt {
			continue
		}
		leafValue := proof.Leaf
		if useCreator {
			leafValue = creatorAddress
		}
		if leafValue == "" {
			continue
		}
		eligible = append(eligible, i)
	}

	merklePathGas := types.MerklePathBaseGas + uint64(expectedProofLenInt)*types.MerklePathStepGas
	proofCursor := 0
	pos := 0
	chargedSoFar := 0

	reduceSerialOne := func(targetIdx int) (done bool, valid bool, fDet string, fErr error) {
		for ; proofCursor < targetIdx; proofCursor++ {
			detailedErrorStr = merkleIneligibleDetailedError(merkleProofs[proofCursor], expectedProofLenInt, useCreator, creatorAddress)
		}
		proofCursor = targetIdx + 1

		proof := merkleProofs[targetIdx]
		detailedErrorStr = ""
		leafValue := proof.Leaf
		if useCreator {
			leafValue = creatorAddress
		}
		var (
			leafIndex       sdkmath.Uint
			leafIndexLoaded bool
		)
		if useLeafIndexForTransferOrder {
			leafIndex = GetLeafIndex(proof.Aunts)
			leafIndexLoaded = true
			if leafIndex.LT(leftmostLeafIndex) {
				detErrMsg := fmt.Sprintf("leaf index %s is less than leftmost leaf index %s, invalid for predetermined balance calculation", leafIndex.String(), leftmostLeafIndex.String())
				return true, false, detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
			}
			outNumIncrements = leafIndex.Sub(leftmostLeafIndex)
		}
		chargeMerklePathGas(ctx, expectedProofLenInt)
		chargedSoFar++
		k.recordProofVerify()
		if !verifyMerklePathPure(leafValue, root, proof.Aunts) {
			detailedErrorStr = ""
			return false, false, "", nil
		}
		if !leafIndexLoaded {
			leafIndex = GetLeafIndex(proof.Aunts)
		}
		useErrStr, fDet, fErr, ok := k.checkAndRecordMerkleLeafUse(ctx, collectionId, collectionIdStr, creatorAddress, approverAddress, approvalLevel, approvalId, challengeId, challenge.MaxUsesPerLeaf, leafIndex, leftmostLeafIndex, simulation)
		if fErr != nil {
			return true, false, fDet, fErr
		}
		if !ok {
			detailedErrorStr = useErrStr
			return false, false, "", nil
		}
		return true, true, "", nil
	}

	// Verify the first eligible proof serially before dispatching any parallel wave.
	if len(eligible) > 0 {
		done, valid, fDet, fErr := reduceSerialOne(eligible[0])
		pos = 1
		if done {
			return valid, detailedErrorStr, outNumIncrements, fDet, fErr
		}
	}

	for pos < len(eligible) {
		remaining := len(eligible) - pos
		affordable := affordableCount(gasRemaining(ctx), merklePathGas, remaining)
		if proofVerifyWorkerCount(affordable, parallelMerkleThreshold) <= 1 {
			return reduceSerialFrom(proofCursor)
		}

		waveLen := nextIncrementalWaveLen(merkleParallelWaveSize, affordable, chargedSoFar)
		workers := proofVerifyWorkerCount(waveLen, parallelMerkleThreshold)
		if workers <= 1 {
			done, valid, fDet, fErr := reduceSerialOne(eligible[pos])
			pos++
			if done {
				return valid, detailedErrorStr, outNumIncrements, fDet, fErr
			}
			continue
		}

		waveEligible := eligible[pos : pos+waveLen]
		results := make([]bool, waveLen)

		runParallelChunks(waveLen, workers, func(start, end int) {
			for s := start; s < end; s++ {
				proof := merkleProofs[waveEligible[s]]
				leafValue := proof.Leaf
				if useCreator {
					leafValue = creatorAddress
				}
				k.recordProofVerify()
				results[s] = verifyMerklePathPure(leafValue, root, proof.Aunts)
			}
		})

		for s := 0; s < waveLen; s++ {
			targetIdx := waveEligible[s]
			for ; proofCursor < targetIdx; proofCursor++ {
				detailedErrorStr = merkleIneligibleDetailedError(merkleProofs[proofCursor], expectedProofLenInt, useCreator, creatorAddress)
			}
			proofCursor = targetIdx + 1

			proof := merkleProofs[targetIdx]
			detailedErrorStr = ""
			var (
				leafIndex       sdkmath.Uint
				leafIndexLoaded bool
			)
			if useLeafIndexForTransferOrder {
				leafIndex = GetLeafIndex(proof.Aunts)
				leafIndexLoaded = true
				if leafIndex.LT(leftmostLeafIndex) {
					detErrMsg := fmt.Sprintf("leaf index %s is less than leftmost leaf index %s, invalid for predetermined balance calculation", leafIndex.String(), leftmostLeafIndex.String())
					return false, detailedErrorStr, outNumIncrements, detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
				}
				outNumIncrements = leafIndex.Sub(leftmostLeafIndex)
			}
			chargeMerklePathGas(ctx, expectedProofLenInt)
			chargedSoFar++
			if !results[s] {
				detailedErrorStr = ""
				continue
			}
			if !leafIndexLoaded {
				leafIndex = GetLeafIndex(proof.Aunts)
			}
			useErrStr, fDet, fErr, ok := k.checkAndRecordMerkleLeafUse(ctx, collectionId, collectionIdStr, creatorAddress, approverAddress, approvalLevel, approvalId, challengeId, challenge.MaxUsesPerLeaf, leafIndex, leftmostLeafIndex, simulation)
			if fErr != nil {
				return false, detailedErrorStr, outNumIncrements, fDet, fErr
			}
			if !ok {
				detailedErrorStr = useErrStr
				continue
			}
			return true, detailedErrorStr, outNumIncrements, "", nil
		}

		pos += waveLen
	}

	// Reduce any trailing ineligible proofs so detailedErrorStr matches serial exactly.
	for ; proofCursor < len(merkleProofs); proofCursor++ {
		detailedErrorStr = merkleIneligibleDetailedError(merkleProofs[proofCursor], expectedProofLenInt, useCreator, creatorAddress)
	}
	return false, detailedErrorStr, outNumIncrements, "", nil
}

// handleMerkleETHSignerChallenge verifies 1-of-N Merkle proofs with ETH secp256k1
// leaf signatures (UNSPECIFIED legacy or explicit ETH_SECP256K1) using deterministic
// indexed-slot parallel verification when batch size meets parallelETHSecpThreshold.
func (k Keeper) handleMerkleETHSignerChallenge(
	ctx sdk.Context,
	collectionId sdkmath.Uint,
	collectionIdStr string,
	chainID string,
	creatorAddress string,
	approverAddress string,
	approvalLevel string,
	approvalId string,
	challenge *types.MerkleChallenge,
	ethAddress ethcommon.Address,
	expectedProofLenInt int,
	leftmostLeafIndex sdkmath.Uint,
	useLeafIndexForTransferOrder bool,
	merkleProofs []*types.MerkleProof,
	simulation bool,
	numIncrements sdkmath.Uint,
) (hasValidSolution bool, detailedErrorStr string, outNumIncrements sdkmath.Uint, fatalDetErrMsg string, fatalErr error) {
	outNumIncrements = numIncrements
	root := challenge.Root
	challengeId := challenge.ChallengeTrackerId
	useCreator := challenge.UseCreatorAddressAsLeaf
	algo := challenge.LeafSignerAlgorithm

	reduceSerialFrom := func(startIdx int) (bool, string, sdkmath.Uint, string, error) {
		for idx := startIdx; idx < len(merkleProofs); idx++ {
			proof := merkleProofs[idx]
			detailedErrorStr = ""
			if len(proof.Aunts) != expectedProofLenInt {
				detailedErrorStr = "invalid proof length"
				continue
			}
			leafValue := proof.Leaf
			if useCreator {
				leafValue = creatorAddress
			}
			if leafValue == "" {
				detailedErrorStr = "empty leaf"
				continue
			}
			leafSignature := proof.LeafSignature
			if len(leafSignature) > types.MaxETHSecp256k1SignatureHexLength {
				detailedErrorStr = "invalid leaf signature"
				continue
			}
			leafSignatureString := merkleLeafSigMsg(algo, chainID, leafValue, creatorAddress, collectionIdStr, approverAddress, approvalLevel, approvalId, challengeId)
			ctx.GasMeter().ConsumeGas(types.ETHSignatureRecoveryGas, "ETH signature recovery")
			k.recordProofVerify()
			isValid, err := sigverify.VerifyEllipticCurveHexSignatureEx(ethAddress, []byte(leafSignatureString), leafSignature)
			if !isValid || err != nil {
				detailedErrorStr = "invalid leaf signature"
				continue
			}
			var (
				leafIndex       sdkmath.Uint
				leafIndexLoaded bool
			)
			if useLeafIndexForTransferOrder {
				leafIndex = GetLeafIndex(proof.Aunts)
				leafIndexLoaded = true
				if leafIndex.LT(leftmostLeafIndex) {
					detErrMsg := fmt.Sprintf("leaf index %s is less than leftmost leaf index %s, invalid for predetermined balance calculation", leafIndex.String(), leftmostLeafIndex.String())
					return false, detailedErrorStr, outNumIncrements, detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
				}
				outNumIncrements = leafIndex.Sub(leftmostLeafIndex)
			}
			chargeMerklePathGas(ctx, expectedProofLenInt)
			if !verifyMerklePathPure(leafValue, root, proof.Aunts) {
				detailedErrorStr = ""
				continue
			}
			if !leafIndexLoaded {
				leafIndex = GetLeafIndex(proof.Aunts)
			}
			useErrStr, fDet, fErr, ok := k.checkAndRecordMerkleLeafUse(ctx, collectionId, collectionIdStr, creatorAddress, approverAddress, approvalLevel, approvalId, challengeId, challenge.MaxUsesPerLeaf, leafIndex, leftmostLeafIndex, simulation)
			if fErr != nil {
				return false, detailedErrorStr, outNumIncrements, fDet, fErr
			}
			if !ok {
				detailedErrorStr = useErrStr
				continue
			}
			return true, detailedErrorStr, outNumIncrements, "", nil
		}
		return false, detailedErrorStr, outNumIncrements, "", nil
	}

	if proofVerifyWorkerCount(len(merkleProofs), parallelETHSecpThreshold) <= 1 {
		return reduceSerialFrom(0)
	}

	eligible := make([]int, 0, len(merkleProofs))
	for i, proof := range merkleProofs {
		if len(proof.Aunts) != expectedProofLenInt {
			continue
		}
		leafValue := proof.Leaf
		if useCreator {
			leafValue = creatorAddress
		}
		if leafValue == "" || len(proof.LeafSignature) > types.MaxETHSecp256k1SignatureHexLength {
			continue
		}
		eligible = append(eligible, i)
	}

	proofCursor := 0
	pos := 0
	chargedSoFar := 0

	reduceSerialOne := func(targetIdx int) (done bool, valid bool, fDet string, fErr error) {
		for ; proofCursor < targetIdx; proofCursor++ {
			detailedErrorStr = merkleIneligibleDetailedError(merkleProofs[proofCursor], expectedProofLenInt, useCreator, creatorAddress)
		}
		proofCursor = targetIdx + 1

		proof := merkleProofs[targetIdx]
		detailedErrorStr = ""
		leafValue := proof.Leaf
		if useCreator {
			leafValue = creatorAddress
		}
		leafSignatureString := merkleLeafSigMsg(algo, chainID, leafValue, creatorAddress, collectionIdStr, approverAddress, approvalLevel, approvalId, challengeId)
		ctx.GasMeter().ConsumeGas(types.ETHSignatureRecoveryGas, "ETH signature recovery")
		chargedSoFar++
		k.recordProofVerify()
		isValid, err := sigverify.VerifyEllipticCurveHexSignatureEx(ethAddress, []byte(leafSignatureString), proof.LeafSignature)
		if !isValid || err != nil {
			detailedErrorStr = "invalid leaf signature"
			return false, false, "", nil
		}
		var (
			leafIndex       sdkmath.Uint
			leafIndexLoaded bool
		)
		if useLeafIndexForTransferOrder {
			leafIndex = GetLeafIndex(proof.Aunts)
			leafIndexLoaded = true
			if leafIndex.LT(leftmostLeafIndex) {
				detErrMsg := fmt.Sprintf("leaf index %s is less than leftmost leaf index %s, invalid for predetermined balance calculation", leafIndex.String(), leftmostLeafIndex.String())
				return true, false, detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
			}
			outNumIncrements = leafIndex.Sub(leftmostLeafIndex)
		}
		chargeMerklePathGas(ctx, expectedProofLenInt)
		if !verifyMerklePathPure(leafValue, root, proof.Aunts) {
			detailedErrorStr = ""
			return false, false, "", nil
		}
		if !leafIndexLoaded {
			leafIndex = GetLeafIndex(proof.Aunts)
		}
		useErrStr, fDet, fErr, ok := k.checkAndRecordMerkleLeafUse(ctx, collectionId, collectionIdStr, creatorAddress, approverAddress, approvalLevel, approvalId, challengeId, challenge.MaxUsesPerLeaf, leafIndex, leftmostLeafIndex, simulation)
		if fErr != nil {
			return true, false, fDet, fErr
		}
		if !ok {
			detailedErrorStr = useErrStr
			return false, false, "", nil
		}
		return true, true, "", nil
	}

	// Verify the first eligible proof serially before dispatching any parallel wave.
	if len(eligible) > 0 {
		done, valid, fDet, fErr := reduceSerialOne(eligible[0])
		pos = 1
		if done {
			return valid, detailedErrorStr, outNumIncrements, fDet, fErr
		}
	}

	for pos < len(eligible) {
		remaining := len(eligible) - pos
		affordable := affordableCount(gasRemaining(ctx), types.ETHSignatureRecoveryGas, remaining)
		if proofVerifyWorkerCount(affordable, parallelETHSecpThreshold) <= 1 {
			return reduceSerialFrom(proofCursor)
		}

		waveLen := nextIncrementalWaveLen(signatureParallelMaxWave, affordable, chargedSoFar)
		workers := proofVerifyWorkerCount(waveLen, parallelETHSecpThreshold)
		if workers <= 1 {
			done, valid, fDet, fErr := reduceSerialOne(eligible[pos])
			pos++
			if done {
				return valid, detailedErrorStr, outNumIncrements, fDet, fErr
			}
			continue
		}

		waveEligible := eligible[pos : pos+waveLen]
		results := make([]ethMerkleVerifyResult, waveLen)

		runParallelIndexed(waveLen, workers, func(s int) {
			proof := merkleProofs[waveEligible[s]]
			leafValue := proof.Leaf
			if useCreator {
				leafValue = creatorAddress
			}
			leafSignatureString := merkleLeafSigMsg(algo, chainID, leafValue, creatorAddress, collectionIdStr, approverAddress, approvalLevel, approvalId, challengeId)
			k.recordProofVerify()
			isValid, err := sigverify.VerifyEllipticCurveHexSignatureEx(ethAddress, []byte(leafSignatureString), proof.LeafSignature)
			if !isValid || err != nil {
				return
			}
			results[s] = ethMerkleVerifyResult{
				sigValid: true,
				merkleOK: verifyMerklePathPure(leafValue, root, proof.Aunts),
			}
		})

		for s := 0; s < waveLen; s++ {
			targetIdx := waveEligible[s]
			for ; proofCursor < targetIdx; proofCursor++ {
				detailedErrorStr = merkleIneligibleDetailedError(merkleProofs[proofCursor], expectedProofLenInt, useCreator, creatorAddress)
			}
			proofCursor = targetIdx + 1

			proof := merkleProofs[targetIdx]
			detailedErrorStr = ""
			ctx.GasMeter().ConsumeGas(types.ETHSignatureRecoveryGas, "ETH signature recovery")
			chargedSoFar++
			if !results[s].sigValid {
				detailedErrorStr = "invalid leaf signature"
				continue
			}
			var (
				leafIndex       sdkmath.Uint
				leafIndexLoaded bool
			)
			if useLeafIndexForTransferOrder {
				leafIndex = GetLeafIndex(proof.Aunts)
				leafIndexLoaded = true
				if leafIndex.LT(leftmostLeafIndex) {
					detErrMsg := fmt.Sprintf("leaf index %s is less than leftmost leaf index %s, invalid for predetermined balance calculation", leafIndex.String(), leftmostLeafIndex.String())
					return false, detailedErrorStr, outNumIncrements, detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
				}
				outNumIncrements = leafIndex.Sub(leftmostLeafIndex)
			}
			chargeMerklePathGas(ctx, expectedProofLenInt)
			if !results[s].merkleOK {
				detailedErrorStr = ""
				continue
			}
			if !leafIndexLoaded {
				leafIndex = GetLeafIndex(proof.Aunts)
			}
			useErrStr, fDet, fErr, ok := k.checkAndRecordMerkleLeafUse(ctx, collectionId, collectionIdStr, creatorAddress, approverAddress, approvalLevel, approvalId, challengeId, challenge.MaxUsesPerLeaf, leafIndex, leftmostLeafIndex, simulation)
			if fErr != nil {
				return false, detailedErrorStr, outNumIncrements, fDet, fErr
			}
			if !ok {
				detailedErrorStr = useErrStr
				continue
			}
			return true, detailedErrorStr, outNumIncrements, "", nil
		}

		pos += waveLen
	}

	for ; proofCursor < len(merkleProofs); proofCursor++ {
		detailedErrorStr = merkleIneligibleDetailedError(merkleProofs[proofCursor], expectedProofLenInt, useCreator, creatorAddress)
	}
	return false, detailedErrorStr, outNumIncrements, "", nil
}

// handleMerkleMLDSA65SignerChallenge verifies 1-of-N Merkle proofs with ML-DSA-65
// leaf signatures using deterministic indexed-slot parallel verification for N >= 2,
// while preserving lazy single pubkey unpacking and exact gas/OOG/error parity.
func (k Keeper) handleMerkleMLDSA65SignerChallenge(
	ctx sdk.Context,
	collectionId sdkmath.Uint,
	collectionIdStr string,
	chainID string,
	creatorAddress string,
	approverAddress string,
	approvalLevel string,
	approvalId string,
	challenge *types.MerkleChallenge,
	expectedProofLenInt int,
	leftmostLeafIndex sdkmath.Uint,
	useLeafIndexForTransferOrder bool,
	merkleProofs []*types.MerkleProof,
	simulation bool,
	numIncrements sdkmath.Uint,
) (hasValidSolution bool, detailedErrorStr string, outNumIncrements sdkmath.Uint, fatalDetErrMsg string, fatalErr error) {
	outNumIncrements = numIncrements
	root := challenge.Root
	challengeId := challenge.ChallengeTrackerId
	useCreator := challenge.UseCreatorAddressAsLeaf

	var (
		mldsaLeafPubKey       cmtmldsa65.PubKey
		mldsaLeafPubKeyParsed bool
	)

	reduceSerialFrom := func(startIdx int) (bool, string, sdkmath.Uint, string, error) {
		for idx := startIdx; idx < len(merkleProofs); idx++ {
			proof := merkleProofs[idx]
			detailedErrorStr = ""
			if len(proof.Aunts) != expectedProofLenInt {
				detailedErrorStr = "invalid proof length"
				continue
			}
			leafValue := proof.Leaf
			if useCreator {
				leafValue = creatorAddress
			}
			if leafValue == "" {
				detailedErrorStr = "empty leaf"
				continue
			}
			leafSignature := proof.LeafSignature
			if !types.HasMLDSA65SignatureHexLength(leafSignature) {
				detailedErrorStr = "invalid leaf signature"
				continue
			}
			ctx.GasMeter().ConsumeGas(types.MLDSA65SignatureDecodeGas, "ML-DSA-65 leaf signature hex decode")
			sigBytes, err := types.DecodeMLDSA65SignatureHex(leafSignature)
			if err != nil {
				detailedErrorStr = "invalid leaf signature"
				continue
			}
			if !mldsaLeafPubKeyParsed {
				ctx.GasMeter().ConsumeGas(types.MLDSA65PubKeyUnpackGas, "ML-DSA-65 pubkey unpack")
				pubBytes, err := types.ValidateMLDSA65PublicKeyHex(challenge.LeafSigner)
				if err != nil {
					detErrMsg := fmt.Sprintf("invalid ML-DSA-65 leaf signer: %s", err.Error())
					return false, detailedErrorStr, outNumIncrements, detErrMsg, sdkerrors.Wrap(ErrInvalidLeafSigner, detErrMsg)
				}
				parsed, err := k.parseMLDSA65PubKey(pubBytes)
				if err != nil {
					detErrMsg := fmt.Sprintf("invalid ML-DSA-65 leaf signer: %s", err.Error())
					return false, detailedErrorStr, outNumIncrements, detErrMsg, sdkerrors.Wrap(ErrInvalidLeafSigner, detErrMsg)
				}
				mldsaLeafPubKey = parsed
				mldsaLeafPubKeyParsed = true
			}
			leafSignatureString := types.MerkleLeafSignatureMessage(
				chainID,
				leafValue,
				creatorAddress,
				collectionIdStr,
				approverAddress,
				approvalLevel,
				approvalId,
				challengeId,
			)
			ctx.GasMeter().ConsumeGas(types.MLDSA65SignatureVerifyGas, "ML-DSA-65 leaf signature verify")
			k.recordProofVerify()
			if !mldsaLeafPubKey.VerifySignature([]byte(leafSignatureString), sigBytes) {
				detailedErrorStr = "invalid leaf signature"
				continue
			}
			var (
				leafIndex       sdkmath.Uint
				leafIndexLoaded bool
			)
			if useLeafIndexForTransferOrder {
				leafIndex = GetLeafIndex(proof.Aunts)
				leafIndexLoaded = true
				if leafIndex.LT(leftmostLeafIndex) {
					detErrMsg := fmt.Sprintf("leaf index %s is less than leftmost leaf index %s, invalid for predetermined balance calculation", leafIndex.String(), leftmostLeafIndex.String())
					return false, detailedErrorStr, outNumIncrements, detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
				}
				outNumIncrements = leafIndex.Sub(leftmostLeafIndex)
			}
			chargeMerklePathGas(ctx, expectedProofLenInt)
			if !verifyMerklePathPure(leafValue, root, proof.Aunts) {
				detailedErrorStr = ""
				continue
			}
			if !leafIndexLoaded {
				leafIndex = GetLeafIndex(proof.Aunts)
			}
			useErrStr, fDet, fErr, ok := k.checkAndRecordMerkleLeafUse(ctx, collectionId, collectionIdStr, creatorAddress, approverAddress, approvalLevel, approvalId, challengeId, challenge.MaxUsesPerLeaf, leafIndex, leftmostLeafIndex, simulation)
			if fErr != nil {
				return false, detailedErrorStr, outNumIncrements, fDet, fErr
			}
			if !ok {
				detailedErrorStr = useErrStr
				continue
			}
			return true, detailedErrorStr, outNumIncrements, "", nil
		}
		return false, detailedErrorStr, outNumIncrements, "", nil
	}

	if proofVerifyWorkerCount(len(merkleProofs), parallelMLDSA65Threshold) <= 1 {
		return reduceSerialFrom(0)
	}

	// Step 1: Scan serially until the first eligible proof decodes cleanly and unpacks
	// the ML-DSA-65 leaf signer public key once, then verify that first proof serially
	// before dispatching any parallel wave.
	proofCursor := 0
	chargedSoFar := 0
	for proofCursor < len(merkleProofs) {
		proof := merkleProofs[proofCursor]
		detailedErrorStr = ""
		if len(proof.Aunts) != expectedProofLenInt {
			detailedErrorStr = "invalid proof length"
			proofCursor++
			continue
		}
		leafValue := proof.Leaf
		if useCreator {
			leafValue = creatorAddress
		}
		if leafValue == "" {
			detailedErrorStr = "empty leaf"
			proofCursor++
			continue
		}
		if !types.HasMLDSA65SignatureHexLength(proof.LeafSignature) {
			detailedErrorStr = "invalid leaf signature"
			proofCursor++
			continue
		}
		ctx.GasMeter().ConsumeGas(types.MLDSA65SignatureDecodeGas, "ML-DSA-65 leaf signature hex decode")
		sigBytes, err := types.DecodeMLDSA65SignatureHex(proof.LeafSignature)
		if err != nil {
			detailedErrorStr = "invalid leaf signature"
			proofCursor++
			continue
		}
		ctx.GasMeter().ConsumeGas(types.MLDSA65PubKeyUnpackGas, "ML-DSA-65 pubkey unpack")
		pubBytes, err := types.ValidateMLDSA65PublicKeyHex(challenge.LeafSigner)
		if err != nil {
			detErrMsg := fmt.Sprintf("invalid ML-DSA-65 leaf signer: %s", err.Error())
			return false, detailedErrorStr, outNumIncrements, detErrMsg, sdkerrors.Wrap(ErrInvalidLeafSigner, detErrMsg)
		}
		parsed, err := k.parseMLDSA65PubKey(pubBytes)
		if err != nil {
			detErrMsg := fmt.Sprintf("invalid ML-DSA-65 leaf signer: %s", err.Error())
			return false, detailedErrorStr, outNumIncrements, detErrMsg, sdkerrors.Wrap(ErrInvalidLeafSigner, detErrMsg)
		}
		mldsaLeafPubKey = parsed
		mldsaLeafPubKeyParsed = true

		proofCursor++
		leafSignatureString := types.MerkleLeafSignatureMessage(
			chainID,
			leafValue,
			creatorAddress,
			collectionIdStr,
			approverAddress,
			approvalLevel,
			approvalId,
			challengeId,
		)
		ctx.GasMeter().ConsumeGas(types.MLDSA65SignatureVerifyGas, "ML-DSA-65 leaf signature verify")
		chargedSoFar++
		k.recordProofVerify()
		if !mldsaLeafPubKey.VerifySignature([]byte(leafSignatureString), sigBytes) {
			detailedErrorStr = "invalid leaf signature"
			break
		}
		var (
			leafIndex       sdkmath.Uint
			leafIndexLoaded bool
		)
		if useLeafIndexForTransferOrder {
			leafIndex = GetLeafIndex(proof.Aunts)
			leafIndexLoaded = true
			if leafIndex.LT(leftmostLeafIndex) {
				detErrMsg := fmt.Sprintf("leaf index %s is less than leftmost leaf index %s, invalid for predetermined balance calculation", leafIndex.String(), leftmostLeafIndex.String())
				return false, detailedErrorStr, outNumIncrements, detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
			}
			outNumIncrements = leafIndex.Sub(leftmostLeafIndex)
		}
		chargeMerklePathGas(ctx, expectedProofLenInt)
		if !verifyMerklePathPure(leafValue, root, proof.Aunts) {
			detailedErrorStr = ""
			break
		}
		if !leafIndexLoaded {
			leafIndex = GetLeafIndex(proof.Aunts)
		}
		useErrStr, fDet, fErr, ok := k.checkAndRecordMerkleLeafUse(ctx, collectionId, collectionIdStr, creatorAddress, approverAddress, approvalLevel, approvalId, challengeId, challenge.MaxUsesPerLeaf, leafIndex, leftmostLeafIndex, simulation)
		if fErr != nil {
			return false, detailedErrorStr, outNumIncrements, fDet, fErr
		}
		if !ok {
			detailedErrorStr = useErrStr
			break
		}
		return true, detailedErrorStr, outNumIncrements, "", nil
	}

	if !mldsaLeafPubKeyParsed {
		return false, detailedErrorStr, outNumIncrements, "", nil
	}

	// Collect all eligible proof indices after the first verified proof.
	eligible := make([]int, 0, len(merkleProofs)-proofCursor)
	for i := proofCursor; i < len(merkleProofs); i++ {
		proof := merkleProofs[i]
		if len(proof.Aunts) != expectedProofLenInt {
			continue
		}
		leafValue := proof.Leaf
		if useCreator {
			leafValue = creatorAddress
		}
		if leafValue == "" || !types.HasMLDSA65SignatureHexLength(proof.LeafSignature) {
			continue
		}
		eligible = append(eligible, i)
	}

	reduceSerialOne := func(targetIdx int) (done bool, valid bool, fDet string, fErr error) {
		for ; proofCursor < targetIdx; proofCursor++ {
			detailedErrorStr = merkleIneligibleDetailedError(merkleProofs[proofCursor], expectedProofLenInt, useCreator, creatorAddress)
		}
		proofCursor = targetIdx + 1

		proof := merkleProofs[targetIdx]
		detailedErrorStr = ""
		ctx.GasMeter().ConsumeGas(types.MLDSA65SignatureDecodeGas, "ML-DSA-65 leaf signature hex decode")
		sigBytes, err := types.DecodeMLDSA65SignatureHex(proof.LeafSignature)
		if err != nil {
			detailedErrorStr = "invalid leaf signature"
			return false, false, "", nil
		}
		leafValue := proof.Leaf
		if useCreator {
			leafValue = creatorAddress
		}
		leafSignatureString := types.MerkleLeafSignatureMessage(
			chainID,
			leafValue,
			creatorAddress,
			collectionIdStr,
			approverAddress,
			approvalLevel,
			approvalId,
			challengeId,
		)
		ctx.GasMeter().ConsumeGas(types.MLDSA65SignatureVerifyGas, "ML-DSA-65 leaf signature verify")
		chargedSoFar++
		k.recordProofVerify()
		if !mldsaLeafPubKey.VerifySignature([]byte(leafSignatureString), sigBytes) {
			detailedErrorStr = "invalid leaf signature"
			return false, false, "", nil
		}
		var (
			leafIndex       sdkmath.Uint
			leafIndexLoaded bool
		)
		if useLeafIndexForTransferOrder {
			leafIndex = GetLeafIndex(proof.Aunts)
			leafIndexLoaded = true
			if leafIndex.LT(leftmostLeafIndex) {
				detErrMsg := fmt.Sprintf("leaf index %s is less than leftmost leaf index %s, invalid for predetermined balance calculation", leafIndex.String(), leftmostLeafIndex.String())
				return true, false, detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
			}
			outNumIncrements = leafIndex.Sub(leftmostLeafIndex)
		}
		chargeMerklePathGas(ctx, expectedProofLenInt)
		if !verifyMerklePathPure(leafValue, root, proof.Aunts) {
			detailedErrorStr = ""
			return false, false, "", nil
		}
		if !leafIndexLoaded {
			leafIndex = GetLeafIndex(proof.Aunts)
		}
		useErrStr, fDet, fErr, ok := k.checkAndRecordMerkleLeafUse(ctx, collectionId, collectionIdStr, creatorAddress, approverAddress, approvalLevel, approvalId, challengeId, challenge.MaxUsesPerLeaf, leafIndex, leftmostLeafIndex, simulation)
		if fErr != nil {
			return true, false, fDet, fErr
		}
		if !ok {
			detailedErrorStr = useErrStr
			return false, false, "", nil
		}
		return true, true, "", nil
	}

	const perExtraProofGas = types.MLDSA65SignatureDecodeGas + types.MLDSA65SignatureVerifyGas
	pos := 0
	for pos < len(eligible) {
		remaining := len(eligible) - pos
		affordable := affordableCount(gasRemaining(ctx), perExtraProofGas, remaining)
		if proofVerifyWorkerCount(affordable, parallelMLDSA65Threshold) <= 1 {
			return reduceSerialFrom(proofCursor)
		}

		waveLen := nextIncrementalWaveLen(signatureParallelMaxWave, affordable, chargedSoFar)
		workers := proofVerifyWorkerCount(waveLen, parallelMLDSA65Threshold)
		if workers <= 1 {
			done, valid, fDet, fErr := reduceSerialOne(eligible[pos])
			pos++
			if done {
				return valid, detailedErrorStr, outNumIncrements, fDet, fErr
			}
			continue
		}

		waveEligible := eligible[pos : pos+waveLen]
		results := make([]mldsaMerkleVerifyResult, waveLen)

		runParallelIndexed(waveLen, workers, func(s int) {
			proof := merkleProofs[waveEligible[s]]
			sigBytes, err := types.DecodeMLDSA65SignatureHex(proof.LeafSignature)
			if err != nil {
				return
			}
			leafValue := proof.Leaf
			if useCreator {
				leafValue = creatorAddress
			}
			leafSignatureString := types.MerkleLeafSignatureMessage(
				chainID,
				leafValue,
				creatorAddress,
				collectionIdStr,
				approverAddress,
				approvalLevel,
				approvalId,
				challengeId,
			)
			k.recordProofVerify()
			sigValid := mldsaLeafPubKey.VerifySignature([]byte(leafSignatureString), sigBytes)
			merkleOK := false
			if sigValid {
				merkleOK = verifyMerklePathPure(leafValue, root, proof.Aunts)
			}
			results[s] = mldsaMerkleVerifyResult{
				decodeOK: true,
				sigValid: sigValid,
				merkleOK: merkleOK,
			}
		})

		for s := 0; s < waveLen; s++ {
			targetIdx := waveEligible[s]
			for ; proofCursor < targetIdx; proofCursor++ {
				detailedErrorStr = merkleIneligibleDetailedError(merkleProofs[proofCursor], expectedProofLenInt, useCreator, creatorAddress)
			}
			proofCursor = targetIdx + 1

			proof := merkleProofs[targetIdx]
			detailedErrorStr = ""
			ctx.GasMeter().ConsumeGas(types.MLDSA65SignatureDecodeGas, "ML-DSA-65 leaf signature hex decode")
			if !results[s].decodeOK {
				detailedErrorStr = "invalid leaf signature"
				continue
			}
			ctx.GasMeter().ConsumeGas(types.MLDSA65SignatureVerifyGas, "ML-DSA-65 leaf signature verify")
			chargedSoFar++
			if !results[s].sigValid {
				detailedErrorStr = "invalid leaf signature"
				continue
			}
			var (
				leafIndex       sdkmath.Uint
				leafIndexLoaded bool
			)
			if useLeafIndexForTransferOrder {
				leafIndex = GetLeafIndex(proof.Aunts)
				leafIndexLoaded = true
				if leafIndex.LT(leftmostLeafIndex) {
					detErrMsg := fmt.Sprintf("leaf index %s is less than leftmost leaf index %s, invalid for predetermined balance calculation", leafIndex.String(), leftmostLeafIndex.String())
					return false, detailedErrorStr, outNumIncrements, detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
				}
				outNumIncrements = leafIndex.Sub(leftmostLeafIndex)
			}
			chargeMerklePathGas(ctx, expectedProofLenInt)
			if !results[s].merkleOK {
				detailedErrorStr = ""
				continue
			}
			if !leafIndexLoaded {
				leafIndex = GetLeafIndex(proof.Aunts)
			}
			useErrStr, fDet, fErr, ok := k.checkAndRecordMerkleLeafUse(ctx, collectionId, collectionIdStr, creatorAddress, approverAddress, approvalLevel, approvalId, challengeId, challenge.MaxUsesPerLeaf, leafIndex, leftmostLeafIndex, simulation)
			if fErr != nil {
				return false, detailedErrorStr, outNumIncrements, fDet, fErr
			}
			if !ok {
				detailedErrorStr = useErrStr
				continue
			}
			return true, detailedErrorStr, outNumIncrements, "", nil
		}

		pos += waveLen
	}

	for ; proofCursor < len(merkleProofs); proofCursor++ {
		detailedErrorStr = merkleIneligibleDetailedError(merkleProofs[proofCursor], expectedProofLenInt, useCreator, creatorAddress)
	}
	return false, detailedErrorStr, outNumIncrements, "", nil
}
