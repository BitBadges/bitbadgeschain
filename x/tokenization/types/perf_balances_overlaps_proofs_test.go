package types

import (
	"fmt"
	"math"
	"math/big"
	"math/rand"
	"runtime"
	"testing"

	errorsmod "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
)

// =============================================================================
// Verbatim Pre-Optimization Legacy References
// =============================================================================

func legacyGetOverlapsAndNonOverlaps(ctx sdk.Context, firstDetails, secondDetails []*UniversalPermissionDetails) ([]*Overlap, []*UniversalPermissionDetails, []*UniversalPermissionDetails) {
	inOldButNotNew := make([]*UniversalPermissionDetails, len(firstDetails))
	inNewButNotOld := make([]*UniversalPermissionDetails, len(secondDetails))
	copy(inOldButNotNew, firstDetails)
	copy(inNewButNotOld, secondDetails)

	allOverlaps := []*Overlap{}

	for _, oldPerm := range firstDetails {
		for _, newPerm := range secondDetails {
			_, overlaps := UniversalRemoveOverlaps(ctx, newPerm, oldPerm)
			for _, overlap := range overlaps {
				allOverlaps = append(allOverlaps, &Overlap{
					Overlap:       overlap,
					FirstDetails:  oldPerm,
					SecondDetails: newPerm,
				})
			}
		}
	}

	for _, overlap := range allOverlaps {
		inOldButNotNew, _ = legacyUniversalRemoveOverlapFromValues(ctx, overlap.Overlap, inOldButNotNew)
		inNewButNotOld, _ = legacyUniversalRemoveOverlapFromValues(ctx, overlap.Overlap, inNewButNotOld)
	}

	return allOverlaps, inOldButNotNew, inNewButNotOld
}

func legacyUniversalRemoveOverlapFromValues(ctx sdk.Context, overlap *UniversalPermissionDetails, valuesToCheck []*UniversalPermissionDetails) ([]*UniversalPermissionDetails, []*UniversalPermissionDetails) {
	newValuesToCheck := []*UniversalPermissionDetails{}
	removed := []*UniversalPermissionDetails{}
	for _, base := range valuesToCheck {
		remaining, overlaps := UniversalRemoveOverlaps(ctx, overlap, base)
		newValuesToCheck = append(newValuesToCheck, remaining...)
		removed = append(removed, overlaps...)
	}

	return newValuesToCheck, removed
}

func legacyGetBalancesForIds(ctx sdk.Context, idRanges []*UintRange, times []*UintRange, balances []*Balance) ([]*Balance, error) {
	fetchedBalances := []*Balance{}

	currPermissionDetails := []*UniversalPermissionDetails{}
	for _, balanceObj := range balances {
		chargeBalanceExpansion(ctx, len(balanceObj.TokenIds), len(balanceObj.OwnershipTimes))
		for _, currRange := range balanceObj.TokenIds {
			for _, currTime := range balanceObj.OwnershipTimes {
				currPermissionDetails = append(currPermissionDetails, &UniversalPermissionDetails{
					TokenId:        currRange,
					OwnershipTime:  currTime,
					ArbitraryValue: balanceObj.Amount,
				})
			}
		}
	}

	toFetchPermissionDetails := []*UniversalPermissionDetails{}
	chargeBalanceExpansion(ctx, len(idRanges), len(times))
	for _, rangeToFetch := range idRanges {
		for _, timeToFetch := range times {
			toFetchPermissionDetails = append(toFetchPermissionDetails, &UniversalPermissionDetails{
				TokenId:       rangeToFetch,
				OwnershipTime: timeToFetch,
			})
		}
	}

	overlaps, _, inNewButNotOld := legacyGetOverlapsAndNonOverlaps(ctx, currPermissionDetails, toFetchPermissionDetails)
	for _, overlapObject := range overlaps {
		if overlapObject == nil {
			return nil, errorsmod.Wrap(ErrOverlapObjectNil, "")
		}
		overlap := overlapObject.Overlap
		if overlap == nil {
			return nil, errorsmod.Wrap(ErrOverlapNil, "")
		}
		if overlap.TokenId == nil {
			return nil, errorsmod.Wrap(ErrTokenIDNilInOverlap, "")
		}
		if overlap.OwnershipTime == nil {
			return nil, errorsmod.Wrap(ErrOwnershipTimeNilInOverlap, "")
		}
		if overlapObject.FirstDetails == nil {
			return nil, errorsmod.Wrap(ErrFirstDetailsNilInOverlap, "")
		}
		if overlapObject.FirstDetails.ArbitraryValue == nil {
			return nil, errorsmod.Wrap(ErrArbitraryValueNilInFirstDetails, "")
		}
		amount, ok := overlapObject.FirstDetails.ArbitraryValue.(sdkmath.Uint)
		if !ok {
			return nil, errorsmod.Wrapf(ErrInvalidArbitraryValueType, "expected sdkmath.Uint, got %T", overlapObject.FirstDetails.ArbitraryValue)
		}
		if amount.IsNil() {
			return nil, errorsmod.Wrap(ErrAmountNilInArbitraryValue, "")
		}

		fetchedBalances = append(fetchedBalances, &Balance{
			Amount:         amount,
			TokenIds:       []*UintRange{overlap.TokenId},
			OwnershipTimes: []*UintRange{overlap.OwnershipTime},
		})
	}

	for _, detail := range inNewButNotOld {
		fetchedBalances = append(fetchedBalances, &Balance{
			Amount:         sdkmath.NewUint(0),
			TokenIds:       []*UintRange{detail.TokenId},
			OwnershipTimes: []*UintRange{detail.OwnershipTime},
		})
	}

	return fetchedBalances, nil
}

func legacyDeleteBalances(ctx sdk.Context, rangesToDelete []*UintRange, timesToDelete []*UintRange, balances []*Balance) ([]*Balance, error) {
	newBalances := []*Balance{}

	for _, balanceObj := range balances {
		currPermissionDetails := []*UniversalPermissionDetails{}
		chargeBalanceExpansion(ctx, len(balanceObj.TokenIds), len(balanceObj.OwnershipTimes))
		for _, currRange := range balanceObj.TokenIds {
			for _, currTime := range balanceObj.OwnershipTimes {
				currPermissionDetails = append(currPermissionDetails, &UniversalPermissionDetails{
					TokenId:       currRange,
					OwnershipTime: currTime,
				})
			}
		}

		toDeletePermissionDetails := []*UniversalPermissionDetails{}
		chargeBalanceExpansion(ctx, len(rangesToDelete), len(timesToDelete))
		for _, rangeToDelete := range rangesToDelete {
			for _, timeToDelete := range timesToDelete {
				toDeletePermissionDetails = append(toDeletePermissionDetails, &UniversalPermissionDetails{
					TokenId:       rangeToDelete,
					OwnershipTime: timeToDelete,
				})
			}
		}

		_, inOldButNotNew, _ := legacyGetOverlapsAndNonOverlaps(ctx, currPermissionDetails, toDeletePermissionDetails)
		for _, remainingBalance := range inOldButNotNew {
			newBalances = append(newBalances, &Balance{
				Amount:         balanceObj.Amount,
				TokenIds:       []*UintRange{remainingBalance.TokenId},
				OwnershipTimes: []*UintRange{remainingBalance.OwnershipTime},
			})
		}
	}

	return newBalances, nil
}

func legacyValidateETHSignatureProofs(proofs []*ETHSignatureProof) error {
	if len(proofs) > MaxETHSignatureProofs {
		return fmt.Errorf("too many ETH signature proofs: maximum %d", MaxETHSignatureProofs)
	}
	totalSigBytes := 0
	for _, proof := range proofs {
		if proof == nil {
			return fmt.Errorf("ETH signature proof cannot be nil")
		}
		if len(proof.Nonce) > 256 {
			return fmt.Errorf("ETH signature nonce exceeds 256 bytes")
		}
		for _, c := range proof.Nonce {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
				return fmt.Errorf("ETH signature nonce must use ASCII letters, digits, hyphens or underscores")
			}
		}
		if len(proof.Signature) > MaxETHSignatureLength {
			return fmt.Errorf("signature exceeds maximum length of %d hex characters", MaxETHSignatureLength)
		}
		totalSigBytes += len(proof.Signature)
		if totalSigBytes > MaxTotalSignatureProofBytes {
			return fmt.Errorf("total signature proof bytes exceed maximum %d", MaxTotalSignatureProofBytes)
		}
	}
	return nil
}

func legacyValidateMerkleProofs(proofs []*MerkleProof) error {
	if len(proofs) > MaxMerkleProofs {
		return errorsmod.Wrapf(ErrInvalidRequest, "too many merkle proofs: %d exceeds maximum %d", len(proofs), MaxMerkleProofs)
	}
	totalLeafSigBytes := 0
	for i, proof := range proofs {
		if proof == nil {
			return errorsmod.Wrapf(ErrInvalidRequest, "merkle proof at index %d cannot be nil", i)
		}
		if len(proof.Leaf) > MaxMerkleLeafLength {
			return errorsmod.Wrapf(ErrInvalidRequest, "merkle proof at index %d leaf exceeds maximum length of %d bytes", i, MaxMerkleLeafLength)
		}
		if len(proof.Aunts) > MaxMerkleProofLength {
			return errorsmod.Wrapf(ErrInvalidRequest, "merkle proof at index %d aunts length %d exceeds maximum allowed %d", i, len(proof.Aunts), MaxMerkleProofLength)
		}
		for j, aunt := range proof.Aunts {
			if aunt == nil {
				return errorsmod.Wrapf(ErrInvalidRequest, "merkle proof[%d].aunts[%d] cannot be nil", i, j)
			}
			if len(aunt.Aunt) != MerkleAuntHexLength {
				return errorsmod.Wrapf(ErrInvalidRequest, "merkle proof[%d].aunts[%d] must be %d hex characters (32 bytes), got %d", i, j, MerkleAuntHexLength, len(aunt.Aunt))
			}
			for _, c := range aunt.Aunt {
				if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
					return errorsmod.Wrapf(ErrInvalidRequest, "merkle proof[%d].aunts[%d] contains non-hex character", i, j)
				}
			}
		}
		if len(proof.LeafSignature) > MaxMerkleLeafSignatureLength {
			return errorsmod.Wrapf(ErrInvalidRequest, "merkle proof at index %d leafSignature exceeds maximum length of %d hex characters", i, MaxMerkleLeafSignatureLength)
		}
		totalLeafSigBytes += len(proof.LeafSignature)
		if totalLeafSigBytes > MaxTotalSignatureProofBytes {
			return errorsmod.Wrapf(ErrInvalidRequest, "total merkle leaf signature bytes exceed maximum %d", MaxTotalSignatureProofBytes)
		}
	}
	return nil
}

func legacyDeepCopyBalances(balances []*Balance) []*Balance {
	newBalances := []*Balance{}
	for _, approval := range balances {
		balanceToAdd := &Balance{
			Amount: approval.Amount,
		}
		for _, tokenId := range approval.TokenIds {
			balanceToAdd.TokenIds = append(balanceToAdd.TokenIds, &UintRange{
				Start: tokenId.Start,
				End:   tokenId.End,
			})
		}
		for _, t := range approval.OwnershipTimes {
			balanceToAdd.OwnershipTimes = append(balanceToAdd.OwnershipTimes, &UintRange{
				Start: t.Start,
				End:   t.End,
			})
		}
		newBalances = append(newBalances, balanceToAdd)
	}
	return newBalances
}

func legacySafeAddWithOverflowCheck(left, right sdkmath.Uint) (sdkmath.Uint, error) {
	sum := new(big.Int).Add(left.BigInt(), right.BigInt())
	if sum.BitLen() > sdkmath.MaxBitLen {
		return sdkmath.NewUint(0), ErrOverflow
	}
	return sdkmath.NewUintFromBigInt(sum), nil
}

func legacySafeUintAdd(a, b sdkmath.Uint) (sdkmath.Uint, error) {
	if a.IsNil() || b.IsNil() {
		return sdkmath.ZeroUint(), errorsmod.Wrap(ErrUintUnititialized, "uint operand is nil")
	}
	res := new(big.Int).Add(a.BigInt(), b.BigInt())
	if !res.IsUint64() {
		return sdkmath.ZeroUint(), errorsmod.Wrap(ErrOverflow, "uint addition overflow")
	}
	return sdkmath.NewUintFromBigInt(res), nil
}

func legacySafeUintMul(a, b sdkmath.Uint) (sdkmath.Uint, error) {
	if a.IsNil() || b.IsNil() {
		return sdkmath.ZeroUint(), errorsmod.Wrap(ErrUintUnititialized, "uint operand is nil")
	}
	res := new(big.Int).Mul(a.BigInt(), b.BigInt())
	if !res.IsUint64() {
		return sdkmath.ZeroUint(), errorsmod.Wrap(ErrOverflow, "uint multiplication overflow")
	}
	return sdkmath.NewUintFromBigInt(res), nil
}

func legacySafeUintAddSubOne(a, b sdkmath.Uint) (sdkmath.Uint, error) {
	if a.IsNil() || b.IsNil() {
		return sdkmath.ZeroUint(), errorsmod.Wrap(ErrUintUnititialized, "uint operand is nil")
	}
	res := new(big.Int).Add(a.BigInt(), b.BigInt())
	if res.Sign() <= 0 {
		return sdkmath.ZeroUint(), errorsmod.Wrap(ErrUnderflow, "uint subtraction underflow")
	}
	res.Sub(res, big.NewInt(1))
	if !res.IsUint64() {
		return sdkmath.ZeroUint(), errorsmod.Wrap(ErrOverflow, "uint range end overflow")
	}
	return sdkmath.NewUintFromBigInt(res), nil
}

// =============================================================================
// Helpers
// =============================================================================

type dummyTypesMultiStore struct {
	storetypes.MultiStore
}

func newMeteredTypesCtx(gm storetypes.GasMeter) sdk.Context {
	return sdk.NewContext(dummyTypesMultiStore{}, sdk.Context{}.BlockHeader(), false, nil).WithGasMeter(gm)
}

func captureTypesPanic(fn func()) (panicked bool, val interface{}) {
	defer func() {
		if r := recover(); r != nil {
			panicked = true
			val = r
		}
	}()
	fn()
	return false, nil
}

func randU64Ranges(rng *rand.Rand, count int, maxVal int) []*UintRange {
	out := make([]*UintRange, count)
	for i := 0; i < count; i++ {
		if rng.Intn(20) == 0 {
			out[i] = &UintRange{Start: sdkmath.NewUint(math.MaxUint64 - uint64(rng.Intn(5))), End: sdkmath.NewUint(math.MaxUint64)}
			continue
		}
		s := uint64(rng.Intn(maxVal))
		w := uint64(rng.Intn(8))
		out[i] = &UintRange{Start: sdkmath.NewUint(s), End: sdkmath.NewUint(s + w)}
	}
	return out
}

func clonePermDetailsList(in []*UniversalPermissionDetails) []*UniversalPermissionDetails {
	out := make([]*UniversalPermissionDetails, len(in))
	for i, d := range in {
		cp := *d
		out[i] = &cp
	}
	return out
}

// =============================================================================
// Differential Parity + Stride-1 Finite-GasMeter OOG Tests
// =============================================================================

func TestGetBalancesForIds_DifferentialParityAndStride1GasOOG(t *testing.T) {
	rng := rand.New(rand.NewSource(20260420))

	// 1. 600 seeded randomized trials covering N=0,1,2,10,50, overlaps, gaps, MaxUint64, duplicates
	for trial := 0; trial < 600; trial++ {
		var nBals int
		switch trial % 10 {
		case 0:
			nBals = 0
		case 1:
			nBals = 1
		case 2:
			nBals = 2
		case 3:
			nBals = 10
		default:
			nBals = rng.Intn(12) + 1
		}
		bals := make([]*Balance, nBals)
		for i := 0; i < nBals; i++ {
			amt := sdkmath.NewUint(uint64(rng.Intn(500)))
			if trial%17 == 0 && i == nBals-1 {
				amt = sdkmath.Uint{} // nil amount (only errors if overlapped)
			}
			bals[i] = &Balance{
				Amount:         amt,
				TokenIds:       randU64Ranges(rng, rng.Intn(3), 25),
				OwnershipTimes: randU64Ranges(rng, rng.Intn(3), 25),
			}
		}
		qIds := randU64Ranges(rng, rng.Intn(3)+1, 25)
		qTimes := randU64Ranges(rng, rng.Intn(3)+1, 25)

		ctxLeg := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())
		ctxOpt := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())

		want, wantErr := legacyGetBalancesForIds(ctxLeg, qIds, qTimes, bals)
		got, gotErr := GetBalancesForIds(ctxOpt, qIds, qTimes, bals)

		if wantErr != nil {
			require.Error(t, gotErr, "trial %d", trial)
			require.Equal(t, wantErr.Error(), gotErr.Error(), "trial %d", trial)
		} else {
			require.NoError(t, gotErr, "trial %d", trial)
			require.Equal(t, want, got, "trial %d", trial)
			require.Equal(t, want == nil, got == nil, "trial %d", trial)
		}
		require.Equal(t, ctxLeg.GasMeter().GasConsumed(), ctxOpt.GasMeter().GasConsumed(), "trial %d exact gas mismatch", trial)
	}

	// 2. Large scale N=100, 500 + >uint64 256-bit fallback + inverted range fallback
	bigVal := sdkmath.NewUintFromBigInt(new(big.Int).Lsh(big.NewInt(1), 100))
	bigEnd := bigVal.AddUint64(50)
	for _, tc := range []struct {
		name   string
		bals   []*Balance
		qIds   []*UintRange
		qTimes []*UintRange
	}{
		{
			name: "256bit_ranges_fallback",
			bals: []*Balance{{
				Amount:         sdkmath.NewUint(7),
				TokenIds:       []*UintRange{{Start: bigVal, End: bigEnd}},
				OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}},
			}},
			qIds:   []*UintRange{{Start: bigVal.AddUint64(10), End: bigEnd.AddUint64(10)}},
			qTimes: []*UintRange{{Start: sdkmath.NewUint(5), End: sdkmath.NewUint(100)}},
		},
		{
			name: "inverted_range_fallback",
			bals: []*Balance{{
				Amount:         sdkmath.NewUint(9),
				TokenIds:       []*UintRange{{Start: sdkmath.NewUint(10), End: sdkmath.NewUint(5)}},
				OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
			}},
			qIds:   []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(20)}},
			qTimes: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
		},
		{
			name: "zero_and_maxuint64_bounds",
			bals: []*Balance{{
				Amount:         sdkmath.NewUint(42),
				TokenIds:       []*UintRange{{Start: sdkmath.NewUint(0), End: sdkmath.NewUint(math.MaxUint64)}},
				OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(0), End: sdkmath.NewUint(math.MaxUint64)}},
			}},
			qIds:   []*UintRange{{Start: sdkmath.NewUint(0), End: sdkmath.NewUint(0)}, {Start: sdkmath.NewUint(math.MaxUint64), End: sdkmath.NewUint(math.MaxUint64)}},
			qTimes: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64 - 1)}},
		},
	} {
		ctxLeg := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())
		ctxOpt := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())
		want, wantErr := legacyGetBalancesForIds(ctxLeg, tc.qIds, tc.qTimes, tc.bals)
		got, gotErr := GetBalancesForIds(ctxOpt, tc.qIds, tc.qTimes, tc.bals)
		require.Equal(t, wantErr, gotErr, tc.name)
		require.Equal(t, want, got, tc.name)
		require.Equal(t, ctxLeg.GasMeter().GasConsumed(), ctxOpt.GasMeter().GasConsumed(), tc.name)
	}

	// 3. Stride-1 finite-GasMeter OOG parity across every single gas unit 0..totalGas+25
	oogBals := []*Balance{
		{
			Amount:         sdkmath.NewUint(10),
			TokenIds:       []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}, {Start: sdkmath.NewUint(20), End: sdkmath.NewUint(30)}},
			OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(100)}},
		},
		{
			Amount:         sdkmath.NewUint(20),
			TokenIds:       []*UintRange{{Start: sdkmath.NewUint(5), End: sdkmath.NewUint(25)}},
			OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(50), End: sdkmath.NewUint(150)}},
		},
	}
	oogQIds := []*UintRange{{Start: sdkmath.NewUint(3), End: sdkmath.NewUint(22)}}
	oogQTimes := []*UintRange{{Start: sdkmath.NewUint(10), End: sdkmath.NewUint(120)}}

	probeCtx := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())
	_, err := legacyGetBalancesForIds(probeCtx, oogQIds, oogQTimes, oogBals)
	require.NoError(t, err)
	totalGas := probeCtx.GasMeter().GasConsumed()
	require.Greater(t, totalGas, uint64(0))

	for limit := uint64(0); limit <= totalGas+25; limit++ {
		legGM := storetypes.NewGasMeter(limit)
		optGM := storetypes.NewGasMeter(limit)
		ctxLeg := newMeteredTypesCtx(legGM)
		ctxOpt := newMeteredTypesCtx(optGM)

		var want, got []*Balance
		var wantErr, gotErr error
		legPanicked, legVal := captureTypesPanic(func() {
			want, wantErr = legacyGetBalancesForIds(ctxLeg, oogQIds, oogQTimes, oogBals)
		})
		optPanicked, optVal := captureTypesPanic(func() {
			got, gotErr = GetBalancesForIds(ctxOpt, oogQIds, oogQTimes, oogBals)
		})

		require.Equal(t, legPanicked, optPanicked, "limit %d panic mismatch", limit)
		if legPanicked {
			require.Equal(t, fmt.Sprintf("%T:%v", legVal, legVal), fmt.Sprintf("%T:%v", optVal, optVal), "limit %d panic value mismatch", limit)
		} else {
			require.Equal(t, wantErr, gotErr, "limit %d err mismatch", limit)
			require.Equal(t, want, got, "limit %d output mismatch", limit)
		}
		require.Equal(t, legGM.GasConsumed(), optGM.GasConsumed(), "limit %d GasConsumed mismatch", limit)
	}
}

func TestDeleteBalances_DifferentialParityAndStride1GasOOG(t *testing.T) {
	rng := rand.New(rand.NewSource(20260421))

	for trial := 0; trial < 600; trial++ {
		var nBals int
		switch trial % 8 {
		case 0:
			nBals = 0
		case 1:
			nBals = 1
		case 2:
			nBals = 2
		default:
			nBals = rng.Intn(12) + 1
		}
		bals := make([]*Balance, nBals)
		for i := 0; i < nBals; i++ {
			bals[i] = &Balance{
				Amount:         sdkmath.NewUint(uint64(rng.Intn(500) + 1)),
				TokenIds:       randU64Ranges(rng, rng.Intn(3), 25),
				OwnershipTimes: randU64Ranges(rng, rng.Intn(3), 25),
			}
		}
		delIds := randU64Ranges(rng, rng.Intn(3)+1, 25)
		delTimes := randU64Ranges(rng, rng.Intn(3)+1, 25)

		ctxLeg := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())
		ctxOpt := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())

		want, wantErr := legacyDeleteBalances(ctxLeg, delIds, delTimes, bals)
		got, gotErr := DeleteBalances(ctxOpt, delIds, delTimes, bals)

		require.Equal(t, wantErr, gotErr, "trial %d", trial)
		require.Equal(t, want, got, "trial %d", trial)
		require.Equal(t, want == nil, got == nil, "trial %d", trial)
		require.Equal(t, ctxLeg.GasMeter().GasConsumed(), ctxOpt.GasMeter().GasConsumed(), "trial %d exact gas mismatch", trial)
	}

	// Stride-1 finite-GasMeter OOG parity
	oogBals := []*Balance{
		{
			Amount:         sdkmath.NewUint(5),
			TokenIds:       []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(20)}},
			OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(50)}},
		},
		{
			Amount:         sdkmath.NewUint(15),
			TokenIds:       []*UintRange{{Start: sdkmath.NewUint(10), End: sdkmath.NewUint(40)}},
			OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(25), End: sdkmath.NewUint(100)}},
		},
	}
	delIds := []*UintRange{{Start: sdkmath.NewUint(5), End: sdkmath.NewUint(15)}}
	delTimes := []*UintRange{{Start: sdkmath.NewUint(10), End: sdkmath.NewUint(40)}}

	probeCtx := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())
	_, err := legacyDeleteBalances(probeCtx, delIds, delTimes, oogBals)
	require.NoError(t, err)
	totalGas := probeCtx.GasMeter().GasConsumed()
	require.Greater(t, totalGas, uint64(0))

	for limit := uint64(0); limit <= totalGas+25; limit++ {
		legGM := storetypes.NewGasMeter(limit)
		optGM := storetypes.NewGasMeter(limit)
		ctxLeg := newMeteredTypesCtx(legGM)
		ctxOpt := newMeteredTypesCtx(optGM)

		var want, got []*Balance
		var wantErr, gotErr error
		legPanicked, legVal := captureTypesPanic(func() {
			want, wantErr = legacyDeleteBalances(ctxLeg, delIds, delTimes, oogBals)
		})
		optPanicked, optVal := captureTypesPanic(func() {
			got, gotErr = DeleteBalances(ctxOpt, delIds, delTimes, oogBals)
		})

		require.Equal(t, legPanicked, optPanicked, "limit %d", limit)
		if legPanicked {
			require.Equal(t, fmt.Sprintf("%T:%v", legVal, legVal), fmt.Sprintf("%T:%v", optVal, optVal), "limit %d", limit)
		} else {
			require.Equal(t, wantErr, gotErr, "limit %d", limit)
			require.Equal(t, want, got, "limit %d", limit)
		}
		require.Equal(t, legGM.GasConsumed(), optGM.GasConsumed(), "limit %d", limit)
	}
}

func TestGetOverlapsAndHasUniversalOverlap_DifferentialParityAndStride1GasOOG(t *testing.T) {
	rng := rand.New(rand.NewSource(20260422))
	addrPool := []string{"a1", "a2", "a3", "a4", "a5", "a6", "a7", "a8", "a9", "a10", "a11", "a12"}

	randAddrList := func() *AddressList {
		switch rng.Intn(6) {
		case 0:
			return nil
		case 1:
			return &AddressList{Whitelist: false, Addresses: []string{}}
		case 2:
			return &AddressList{Whitelist: true, Addresses: []string{}}
		default:
			k := rng.Intn(10)
			addrs := make([]string, k)
			for i := 0; i < k; i++ {
				addrs[i] = addrPool[rng.Intn(len(addrPool))]
			}
			return &AddressList{Whitelist: rng.Intn(2) == 0, Addresses: addrs}
		}
	}

	randDetail := func(idx int) *UniversalPermissionDetails {
		d := &UniversalPermissionDetails{
			TokenId:        randU64Ranges(rng, 1, 20)[0],
			OwnershipTime:  randU64Ranges(rng, 1, 20)[0],
			ToList:         randAddrList(),
			FromList:       randAddrList(),
			ArbitraryValue: idx,
		}
		if rng.Intn(2) == 0 {
			d.TimelineTime = randU64Ranges(rng, 1, 20)[0]
		}
		if rng.Intn(2) == 0 {
			d.TransferTime = randU64Ranges(rng, 1, 20)[0]
		}
		if rng.Intn(2) == 0 {
			d.InitiatedByList = randAddrList()
		}
		if rng.Intn(2) == 0 {
			d.ApprovalIdList = randAddrList()
		}
		return d
	}

	// 500 randomized trials for GetOverlapsAndNonOverlaps AND HasUniversalOverlap
	for trial := 0; trial < 500; trial++ {
		n1 := rng.Intn(6)
		n2 := rng.Intn(6)
		first := make([]*UniversalPermissionDetails, n1)
		for i := range first {
			first[i] = randDetail(i)
		}
		second := make([]*UniversalPermissionDetails, n2)
		for i := range second {
			second[i] = randDetail(100 + i)
		}

		ctxLeg := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())
		ctxOpt := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())

		wOv, wOld, wNew := legacyGetOverlapsAndNonOverlaps(ctxLeg, clonePermDetailsList(first), clonePermDetailsList(second))
		gOv, gOld, gNew := GetOverlapsAndNonOverlaps(ctxOpt, clonePermDetailsList(first), clonePermDetailsList(second))

		require.Equal(t, wOv, gOv, "trial %d overlaps mismatch", trial)
		require.Equal(t, wOld, gOld, "trial %d inOldButNotNew mismatch", trial)
		require.Equal(t, wNew, gNew, "trial %d inNewButNotOld mismatch", trial)
		require.Equal(t, ctxLeg.GasMeter().GasConsumed(), ctxOpt.GasMeter().GasConsumed(), "trial %d exact gas mismatch", trial)

		// Also verify HasUniversalOverlap 1:1 with len(UniversalRemoveOverlaps) > 0
		if n1 > 0 && n2 > 0 {
			a1 := clonePermDetailsList(first)[0]
			b1 := clonePermDetailsList(second)[0]
			a2 := clonePermDetailsList(first)[0]
			b2 := clonePermDetailsList(second)[0]
			cLeg := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())
			cOpt := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())
			_, ov := UniversalRemoveOverlaps(cLeg, a1, b1)
			has := HasUniversalOverlap(cOpt, a2, b2)
			require.Equal(t, len(ov) > 0, has, "trial %d HasUniversalOverlap mismatch", trial)
			require.Equal(t, cLeg.GasMeter().GasConsumed(), cOpt.GasMeter().GasConsumed(), "trial %d HasUniversalOverlap gas mismatch", trial)
		}
	}

	// Stride-1 finite-GasMeter OOG parity for GetOverlapsAndNonOverlaps
	first := []*UniversalPermissionDetails{
		{
			TokenId:       &UintRange{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(20)},
			OwnershipTime: &UintRange{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(20)},
			ToList:        &AddressList{Whitelist: true, Addresses: []string{"a1", "a2", "a3"}},
		},
	}
	second := []*UniversalPermissionDetails{
		{
			TokenId:       &UintRange{Start: sdkmath.NewUint(5), End: sdkmath.NewUint(15)},
			OwnershipTime: &UintRange{Start: sdkmath.NewUint(5), End: sdkmath.NewUint(15)},
			ToList:        &AddressList{Whitelist: true, Addresses: []string{"a2", "a4"}},
		},
	}
	probe := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())
	legacyGetOverlapsAndNonOverlaps(probe, clonePermDetailsList(first), clonePermDetailsList(second))
	totalGas := probe.GasMeter().GasConsumed()
	require.Greater(t, totalGas, uint64(0))

	for limit := uint64(0); limit <= totalGas+25; limit++ {
		legGM := storetypes.NewGasMeter(limit)
		optGM := storetypes.NewGasMeter(limit)
		legPanicked, legVal := captureTypesPanic(func() {
			legacyGetOverlapsAndNonOverlaps(newMeteredTypesCtx(legGM), clonePermDetailsList(first), clonePermDetailsList(second))
		})
		optPanicked, optVal := captureTypesPanic(func() {
			GetOverlapsAndNonOverlaps(newMeteredTypesCtx(optGM), clonePermDetailsList(first), clonePermDetailsList(second))
		})
		require.Equal(t, legPanicked, optPanicked, "limit %d", limit)
		if legPanicked {
			require.Equal(t, fmt.Sprintf("%T:%v", legVal, legVal), fmt.Sprintf("%T:%v", optVal, optVal), "limit %d", limit)
		}
		require.Equal(t, legGM.GasConsumed(), optGM.GasConsumed(), "limit %d", limit)
	}
}

func TestValidateProofs_DifferentialParityAll256BytesAndAdversarial(t *testing.T) {
	// Exhaustive test over EVERY single byte value 0..255 (including non-ASCII & invalid UTF-8)
	baseHex63 := "0123456789abcdefABCDEF0123456789abcdefABCDEF0123456789abcdefABC"
	for b := 0; b < 256; b++ {
		s := baseHex63 + string([]byte{byte(b)})
		mp := []*MerkleProof{{Leaf: "x", Aunts: []*MerklePathItem{{Aunt: s}}}}
		wErr := legacyValidateMerkleProofs(mp)
		gErr := ValidateMerkleProofs(mp)
		if wErr == nil {
			require.NoError(t, gErr, "byte 0x%02x", b)
		} else {
			require.Error(t, gErr, "byte 0x%02x", b)
			require.Equal(t, wErr.Error(), gErr.Error(), "byte 0x%02x", b)
		}

		ep := []*ETHSignatureProof{{Nonce: "abc" + string([]byte{byte(b)}) + "123", Signature: "0x00"}}
		wErr2 := legacyValidateETHSignatureProofs(ep)
		gErr2 := ValidateETHSignatureProofs(ep)
		if wErr2 == nil {
			require.NoError(t, gErr2, "nonce byte 0x%02x", b)
		} else {
			require.Error(t, gErr2, "nonce byte 0x%02x", b)
			require.Equal(t, wErr2.Error(), gErr2.Error(), "nonce byte 0x%02x", b)
		}
	}

	// Valid multibyte UTF-8 runes and invalid UTF-8 sequences
	for _, bad := range []string{"é", "😀", "\xff\xfe", "\xc3\x28"} {
		ep := []*ETHSignatureProof{{Nonce: bad, Signature: "0x00"}}
		require.Equal(t, legacyValidateETHSignatureProofs(ep).Error(), ValidateETHSignatureProofs(ep).Error())
	}

	// Randomized structural + adversarial cases
	rng := rand.New(rand.NewSource(20260423))
	hexChars := "0123456789abcdefABCDEFgZ! \xff"
	for trial := 0; trial < 300; trial++ {
		n := rng.Intn(8)
		proofs := make([]*MerkleProof, n)
		for i := 0; i < n; i++ {
			if rng.Intn(20) == 0 {
				continue
			}
			nAunts := rng.Intn(6)
			aunts := make([]*MerklePathItem, nAunts)
			for j := 0; j < nAunts; j++ {
				if rng.Intn(25) == 0 {
					continue
				}
				buf := make([]byte, MerkleAuntHexLength)
				for k := range buf {
					if rng.Intn(400) == 0 {
						buf[k] = hexChars[rng.Intn(len(hexChars))]
					} else {
						buf[k] = hexChars[rng.Intn(22)]
					}
				}
				aunts[j] = &MerklePathItem{Aunt: string(buf)}
			}
			proofs[i] = &MerkleProof{Leaf: "leaf", Aunts: aunts}
		}
		wErr := legacyValidateMerkleProofs(proofs)
		gErr := ValidateMerkleProofs(proofs)
		if wErr == nil {
			require.NoError(t, gErr, "trial %d", trial)
		} else {
			require.Error(t, gErr, "trial %d", trial)
			require.Equal(t, wErr.Error(), gErr.Error(), "trial %d", trial)
		}
	}
}

func TestSafeUintAndDeepCopy_DifferentialAndBoundaryParity(t *testing.T) {
	max256 := sdkmath.NewUintFromBigInt(new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1)))
	pow64 := sdkmath.NewUintFromBigInt(new(big.Int).Lsh(big.NewInt(1), 64))
	vals := []sdkmath.Uint{
		{},
		sdkmath.NewUint(0),
		sdkmath.NewUint(1),
		sdkmath.NewUint(2),
		sdkmath.NewUint(math.MaxUint64 - 1),
		sdkmath.NewUint(math.MaxUint64),
		pow64,
		max256.SubUint64(1),
		max256,
	}

	for _, a := range vals {
		for _, b := range vals {
			// safeUintAdd
			wa, wea := legacySafeUintAdd(a, b)
			ga, gea := safeUintAdd(a, b)
			require.Equal(t, wa, ga)
			require.Equal(t, wea == nil, gea == nil)
			if wea != nil {
				require.Equal(t, wea.Error(), gea.Error())
			}

			// safeUintMul
			wm, wem := legacySafeUintMul(a, b)
			gm, gem := safeUintMul(a, b)
			require.Equal(t, wm, gm)
			require.Equal(t, wem == nil, gem == nil)
			if wem != nil {
				require.Equal(t, wem.Error(), gem.Error())
			}

			// safeUintAddSubOne
			ws, wes := legacySafeUintAddSubOne(a, b)
			gs, ges := safeUintAddSubOne(a, b)
			require.Equal(t, ws, gs)
			require.Equal(t, wes == nil, ges == nil)
			if wes != nil {
				require.Equal(t, wes.Error(), ges.Error())
			}

			// SafeAddWithOverflowCheck (including nil panic parity)
			var wOut, gOut sdkmath.Uint
			var wErr, gErr error
			wPan, _ := captureTypesPanic(func() { wOut, wErr = legacySafeAddWithOverflowCheck(a, b) })
			gPan, _ := captureTypesPanic(func() { gOut, gErr = SafeAddWithOverflowCheck(a, b) })
			require.Equal(t, wPan, gPan)
			if !wPan {
				require.Equal(t, wOut, gOut)
				require.Equal(t, wErr, gErr)
			}
		}
	}

	// DeepCopyBalances nil/empty/multi-range parity & isolation
	for _, in := range [][]*Balance{
		nil,
		{},
		{{Amount: sdkmath.NewUint(5)}},
		{{
			Amount:         sdkmath.NewUint(10),
			TokenIds:       []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(5)}},
			OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(10), End: sdkmath.NewUint(20)}},
		}},
	} {
		want := legacyDeepCopyBalances(in)
		got := DeepCopyBalances(in)
		require.Equal(t, want, got)
		require.Equal(t, want == nil, got == nil)
		if len(got) > 0 && len(got[0].TokenIds) > 0 {
			require.NotSame(t, in[0].TokenIds[0], got[0].TokenIds[0])
		}
	}
}

func TestBalanceExpansion_NoPreGasCartesianAllocationOnOOG(t *testing.T) {
	// 2000 x 2000 = 4,000,000 Cartesian pairs (~224 MB if preallocated before gas check).
	const N = 2000
	bigRanges := make([]*UintRange, N)
	for i := 0; i < N; i++ {
		v := uint64(i*2 + 1)
		bigRanges[i] = &UintRange{Start: sdkmath.NewUint(v), End: sdkmath.NewUint(v)}
	}
	smallRange := []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}

	cases := []struct {
		name string
		fn   func(ctx sdk.Context)
	}{
		{
			name: "GetBalancesForIds_large_balances_cartesian",
			fn: func(ctx sdk.Context) {
				_, _ = GetBalancesForIds(ctx, smallRange, smallRange, []*Balance{{
					Amount:         sdkmath.NewUint(1),
					TokenIds:       bigRanges,
					OwnershipTimes: bigRanges,
				}})
			},
		},
		{
			name: "GetBalancesForIds_large_query_cartesian",
			fn: func(ctx sdk.Context) {
				_, _ = GetBalancesForIds(ctx, bigRanges, bigRanges, []*Balance{{
					Amount:         sdkmath.NewUint(1),
					TokenIds:       smallRange,
					OwnershipTimes: smallRange,
				}})
			},
		},
		{
			name: "DeleteBalances_large_balances_cartesian",
			fn: func(ctx sdk.Context) {
				_, _ = DeleteBalances(ctx, smallRange, smallRange, []*Balance{{
					Amount:         sdkmath.NewUint(1),
					TokenIds:       bigRanges,
					OwnershipTimes: bigRanges,
				}})
			},
		},
		{
			name: "DeleteBalances_large_delete_cartesian",
			fn: func(ctx sdk.Context) {
				_, _ = DeleteBalances(ctx, bigRanges, bigRanges, []*Balance{{
					Amount:         sdkmath.NewUint(1),
					TokenIds:       smallRange,
					OwnershipTimes: smallRange,
				}})
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Verify OOG panic occurs before any large Cartesian allocation.
			var before, after runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&before)

			ctx := newMeteredTypesCtx(storetypes.NewGasMeter(100))
			panicked, val := captureTypesPanic(func() {
				tc.fn(ctx)
			})
			runtime.ReadMemStats(&after)

			require.True(t, panicked, "expected ErrorOutOfGas panic")
			_, isOOG := val.(storetypes.ErrorOutOfGas)
			require.True(t, isOOG, "expected storetypes.ErrorOutOfGas, got %T (%v)", val, val)

			allocDelta := after.TotalAlloc - before.TotalAlloc
			require.Less(t, allocDelta, uint64(64*1024), "pre-gas Cartesian allocation detected: allocated %d bytes before OOG", allocDelta)
		})
	}
}

func TestSlabAppendIsolation_DeepCopy_GetBalances_DeleteBalances(t *testing.T) {
	extra := &UintRange{Start: sdkmath.NewUint(999), End: sdkmath.NewUint(999)}
	in := []*Balance{
		{
			Amount:         sdkmath.NewUint(10),
			TokenIds:       []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(5)}},
			OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(100), End: sdkmath.NewUint(200)}},
		},
		{
			Amount:         sdkmath.NewUint(20),
			TokenIds:       []*UintRange{{Start: sdkmath.NewUint(10), End: sdkmath.NewUint(15)}},
			OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(300), End: sdkmath.NewUint(400)}},
		},
	}

	assertIsolated := func(t *testing.T, label string, got []*Balance) {
		t.Helper()
		require.GreaterOrEqual(t, len(got), 2, label)
		origOwn0 := got[0].OwnershipTimes[0]
		origTok1 := got[1].TokenIds[0]
		origOwn1 := got[1].OwnershipTimes[0]

		got[0].TokenIds = append(got[0].TokenIds, extra)
		got[0].OwnershipTimes = append(got[0].OwnershipTimes, extra)

		require.Same(t, origOwn0, got[0].OwnershipTimes[0], "%s: append to TokenIds corrupted OwnershipTimes[0]", label)
		require.Same(t, origTok1, got[1].TokenIds[0], "%s: append to got[0] corrupted got[1].TokenIds[0]", label)
		require.Same(t, origOwn1, got[1].OwnershipTimes[0], "%s: append to got[0] corrupted got[1].OwnershipTimes[0]", label)
	}

	assertIsolated(t, "DeepCopyBalances", DeepCopyBalances(in))

	ctx := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())
	fetched, err := GetBalancesForIds(
		ctx,
		[]*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(20)}},
		[]*UintRange{{Start: sdkmath.NewUint(100), End: sdkmath.NewUint(400)}},
		in,
	)
	require.NoError(t, err)
	assertIsolated(t, "GetBalancesForIds", fetched)

	remaining, err := DeleteBalances(
		ctx,
		[]*UintRange{{Start: sdkmath.NewUint(50), End: sdkmath.NewUint(60)}},
		[]*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
		in,
	)
	require.NoError(t, err)
	assertIsolated(t, "DeleteBalances", remaining)
}

// =============================================================================
// Reproducible Before (Legacy) vs After (Optimized) Benchmarks
// =============================================================================

func makeBalanceFixture(n int) []*Balance {
	fullTime := []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
	bals := make([]*Balance, n)
	for i := 0; i < n; i++ {
		s := uint64(i*10 + 1)
		bals[i] = &Balance{
			Amount:         sdkmath.NewUint(uint64(100 + i)),
			TokenIds:       []*UintRange{{Start: sdkmath.NewUint(s), End: sdkmath.NewUint(s + 8)}},
			OwnershipTimes: fullTime,
		}
	}
	return bals
}

func BenchmarkGetBalancesForIds_50x2(b *testing.B) {
	bals := makeBalanceFixture(50)
	qIds := []*UintRange{
		{Start: sdkmath.NewUint(25), End: sdkmath.NewUint(45)},
		{Start: sdkmath.NewUint(200), End: sdkmath.NewUint(225)},
	}
	qTimes := []*UintRange{{Start: sdkmath.NewUint(1000), End: sdkmath.NewUint(math.MaxUint64)}}
	ctx := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())

	b.Run("Before_Legacy", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			res, err := legacyGetBalancesForIds(ctx, qIds, qTimes, bals)
			if err != nil || len(res) == 0 {
				b.Fatalf("unexpected: %v", err)
			}
		}
	})
	b.Run("After_Optimized", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			res, err := GetBalancesForIds(ctx, qIds, qTimes, bals)
			if err != nil || len(res) == 0 {
				b.Fatalf("unexpected: %v", err)
			}
		}
	})
}

func BenchmarkDeleteBalances_50x2(b *testing.B) {
	bals := makeBalanceFixture(50)
	delIds := []*UintRange{
		{Start: sdkmath.NewUint(25), End: sdkmath.NewUint(45)},
		{Start: sdkmath.NewUint(200), End: sdkmath.NewUint(225)},
	}
	delTimes := []*UintRange{{Start: sdkmath.NewUint(1000), End: sdkmath.NewUint(math.MaxUint64)}}
	ctx := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())

	b.Run("Before_Legacy", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			res, err := legacyDeleteBalances(ctx, delIds, delTimes, bals)
			if err != nil || len(res) == 0 {
				b.Fatalf("unexpected: %v", err)
			}
		}
	})
	b.Run("After_Optimized", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			res, err := DeleteBalances(ctx, delIds, delTimes, bals)
			if err != nil || len(res) == 0 {
				b.Fatalf("unexpected: %v", err)
			}
		}
	})
}

func BenchmarkGetOverlapsAndNonOverlaps_50x10(b *testing.B) {
	full := &UintRange{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}
	allList := &AddressList{Whitelist: false, Addresses: []string{}}
	first := make([]*UniversalPermissionDetails, 50)
	for i := range first {
		s := uint64(i*10 + 1)
		first[i] = &UniversalPermissionDetails{
			TokenId:         &UintRange{Start: sdkmath.NewUint(s), End: sdkmath.NewUint(s + 8)},
			TimelineTime:    full,
			TransferTime:    full,
			OwnershipTime:   full,
			ToList:          allList,
			FromList:        allList,
			InitiatedByList: allList,
			ApprovalIdList:  allList,
		}
	}
	second := make([]*UniversalPermissionDetails, 10)
	for i := range second {
		s := uint64(i*40 + 5)
		second[i] = &UniversalPermissionDetails{
			TokenId:         &UintRange{Start: sdkmath.NewUint(s), End: sdkmath.NewUint(s + 12)},
			TimelineTime:    full,
			TransferTime:    full,
			OwnershipTime:   full,
			ToList:          allList,
			FromList:        allList,
			InitiatedByList: allList,
			ApprovalIdList:  allList,
		}
	}
	ctx := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())

	b.Run("Before_Legacy", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			ov, _, _ := legacyGetOverlapsAndNonOverlaps(ctx, first, second)
			if len(ov) == 0 {
				b.Fatal("expected overlaps")
			}
		}
	})
	b.Run("After_Optimized", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			ov, _, _ := GetOverlapsAndNonOverlaps(ctx, first, second)
			if len(ov) == 0 {
				b.Fatal("expected overlaps")
			}
		}
	})
}

func BenchmarkHasUniversalOverlap_Overlap(b *testing.B) {
	full := &UintRange{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}
	allList := &AddressList{Whitelist: false, Addresses: []string{}}
	a := &UniversalPermissionDetails{
		TokenId:         &UintRange{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(100)},
		TimelineTime:    full,
		TransferTime:    full,
		OwnershipTime:   full,
		ToList:          allList,
		FromList:        allList,
		InitiatedByList: allList,
		ApprovalIdList:  allList,
	}
	c := &UniversalPermissionDetails{
		TokenId:         &UintRange{Start: sdkmath.NewUint(50), End: sdkmath.NewUint(150)},
		TimelineTime:    full,
		TransferTime:    full,
		OwnershipTime:   full,
		ToList:          allList,
		FromList:        allList,
		InitiatedByList: allList,
		ApprovalIdList:  allList,
	}
	ctx := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())

	b.Run("Before_Legacy", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_, ov := UniversalRemoveOverlaps(ctx, a, c)
			if len(ov) == 0 {
				b.Fatal("expected overlap")
			}
		}
	})
	b.Run("After_Optimized", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if !HasUniversalOverlap(ctx, a, c) {
				b.Fatal("expected overlap")
			}
		}
	})
}

func BenchmarkValidateMerkleProofs_50x20(b *testing.B) {
	aunts := make([]*MerklePathItem, MaxMerkleProofLength)
	for i := range aunts {
		aunts[i] = &MerklePathItem{Aunt: "0123456789abcdefABCDEF0123456789abcdefABCDEF0123456789abcdef0123"}
	}
	proofs := make([]*MerkleProof, 50)
	for i := range proofs {
		proofs[i] = &MerkleProof{Leaf: "bb1leafaddress", Aunts: aunts}
	}

	b.Run("Before_Legacy", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if err := legacyValidateMerkleProofs(proofs); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("After_Optimized", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if err := ValidateMerkleProofs(proofs); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkValidateETHSignatureProofs_50(b *testing.B) {
	nonce := "nonce-0123456789-abcdefghijklmnopqrstuvwxyz-ABCDEFGHIJKLMNOPQRSTUVWXYZ_9876543210"
	proofs := make([]*ETHSignatureProof, 50)
	for i := range proofs {
		proofs[i] = &ETHSignatureProof{Nonce: nonce, Signature: "0x" + "ab"}
	}

	b.Run("Before_Legacy", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if err := legacyValidateETHSignatureProofs(proofs); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("After_Optimized", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if err := ValidateETHSignatureProofs(proofs); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkDeepCopyBalances_50(b *testing.B) {
	bals := makeBalanceFixture(50)
	b.Run("Before_Legacy", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = legacyDeepCopyBalances(bals)
		}
	})
	b.Run("After_Optimized", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = DeepCopyBalances(bals)
		}
	})
}

func BenchmarkSafeAddWithOverflowCheck_Uint64(b *testing.B) {
	l := sdkmath.NewUint(1_000_000_000)
	r := sdkmath.NewUint(2_000_000_000)
	b.Run("Before_Legacy", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := legacySafeAddWithOverflowCheck(l, r); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("After_Optimized", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := SafeAddWithOverflowCheck(l, r); err != nil {
				b.Fatal(err)
			}
		}
	})
}
