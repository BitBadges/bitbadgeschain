package types

import (
	"fmt"
	"math"
	"math/rand"
	"strconv"
	"strings"
	"testing"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/bech32"
	"github.com/stretchr/testify/require"
)

// =============================================================================
// Verbatim Pre-Optimization Reference Implementations
// =============================================================================

func legacyValidateAddress(address string, alowMint bool) error {
	if alowMint && (address == "Mint") {
		return nil
	}
	accAddr, err := sdk.AccAddressFromBech32(address)
	if err != nil {
		return sdkerrors.Wrapf(ErrInvalidAddress, "invalid address: %s", err)
	}
	if accAddr.String() != address {
		return sdkerrors.Wrapf(ErrInvalidAddress, "invalid address: %s is not in canonical form (expected %s)", address, accAddr.String())
	}
	return nil
}

func legacyFindDuplicateInStringArray(arr []string) (string, int, int) {
	visited := make(map[string]int, len(arr))
	for i := 0; i < len(arr); i++ {
		if prevIndex, exists := visited[arr[i]]; exists {
			return arr[i], prevIndex, i
		}
		visited[arr[i]] = i
	}
	return "", -1, -1
}

func legacySortUintRangesAndMerge(ids []*UintRange, mergeIntersecting bool) ([]*UintRange, error) {
	sortUintRanges(ids)
	n := len(ids)

	if !mergeIntersecting {
		for i := 1; i < n; i++ {
			if ids[i-1].End.GTE(ids[i].Start) {
				return nil, sdkerrors.Wrap(ErrRangesOverlap, "ranges overlap but mergeIntersecting is not allowed")
			}
		}
	}

	if n > 0 {
		newUintRanges := []*UintRange{CreateUintRange(ids[0].Start, ids[0].End)}
		for i := 1; i < n; i++ {
			prevInsertedRange := newUintRanges[len(newUintRanges)-1]
			currRange := ids[i]

			if currRange.Start.Equal(prevInsertedRange.Start) {
				newUintRanges[len(newUintRanges)-1].End = currRange.End
			} else if currRange.End.GT(prevInsertedRange.End) {
				if currRange.Start.GT(prevInsertedRange.End.AddUint64(1)) {
					newUintRanges = append(newUintRanges, CreateUintRange(currRange.Start, currRange.End))
				} else {
					newUintRanges[len(newUintRanges)-1].End = currRange.End
				}
			}
		}
		return newUintRanges, nil
	}
	return ids, nil
}

func legacyGetOverlappingBalances(ctx sdk.Context, transferBalancesToCheck []*Balance, maxPossible []*Balance) ([]*Balance, error) {
	newBalances := []*Balance{}
	for _, balance := range transferBalancesToCheck {
		prevAmount := balance.Amount

		fetchedBalances, err := GetBalancesForIds(ctx, balance.TokenIds, balance.OwnershipTimes, maxPossible)
		if err != nil {
			return nil, err
		}

		for _, fetchedBalance := range fetchedBalances {
			balanceToAdd := &Balance{
				Amount:         fetchedBalance.Amount,
				TokenIds:       fetchedBalance.TokenIds,
				OwnershipTimes: fetchedBalance.OwnershipTimes,
			}

			if balanceToAdd.Amount.GT(prevAmount) {
				balanceToAdd.Amount = prevAmount
			}

			newBalances = append(newBalances, balanceToAdd)
		}
	}
	return newBalances, nil
}

func legacyEncodeETHSignatureFields(fields ...string) string {
	var out strings.Builder
	for _, field := range fields {
		out.WriteString(strconv.Itoa(len(field)))
		out.WriteByte(':')
		out.WriteString(field)
	}
	return out.String()
}

func legacyETHSignatureChallengeMessage(chainID, nonce, initiator, collectionID, approver, level, approvalID, challengeID string) string {
	return "BitBadges ETH Signature Challenge v2\n" + legacyEncodeETHSignatureFields(chainID, nonce, initiator, collectionID, approver, level, approvalID, challengeID)
}

func legacyValidateMerkleChallenges(challenges []*MerkleChallenge, usingLeafIndexForTransferOrder bool, challengeTrackerIdForTransferOrder string) error {
	if len(challenges) > MaxMerkleChallenges {
		return sdkerrors.Wrapf(ErrInvalidRequest, "too many merkle challenges (max %d, got %d)", MaxMerkleChallenges, len(challenges))
	}
	for i, challenge := range challenges {
		if challenge == nil {
			return sdkerrors.Wrapf(ErrInvalidRequest, "merkle challenge at index %d is nil", i)
		}
		if challenge.Root == "" {
			return sdkerrors.Wrapf(ErrInvalidRequest, "merkle challenge at index %d has empty root", i)
		}
		if challenge.ExpectedProofLength.IsNil() {
			return sdkerrors.Wrapf(ErrUintUnititialized, "expected proof length is uninitialized")
		}
		if challenge.MaxUsesPerLeaf.IsNil() {
			return sdkerrors.Wrapf(ErrUintUnititialized, "max uses per leaf is uninitialized")
		}
		if challenge.ChallengeTrackerId != "" {
			if err := ValidateApprovalId(challenge.ChallengeTrackerId); err != nil {
				return sdkerrors.Wrapf(ErrInvalidRequest, "invalid challengeTrackerId: %s", err)
			}
		}
		switch challenge.LeafSignerAlgorithm {
		case SignatureAlgorithm_SIGNATURE_ALGORITHM_UNSPECIFIED:
			if challenge.LeafSigner != "" {
				if err := ValidateStrictETHAddress(challenge.LeafSigner); err != nil {
					return sdkerrors.Wrapf(err, "merkle challenge at index %d has invalid leafSigner", i)
				}
			}
		case SignatureAlgorithm_SIGNATURE_ALGORITHM_ETH_SECP256K1:
			if challenge.LeafSigner == "" {
				return sdkerrors.Wrapf(ErrInvalidRequest, "merkle challenge at index %d has empty leafSigner with leafSignerAlgorithm %s", i, challenge.LeafSignerAlgorithm.String())
			}
			if err := ValidateStrictETHAddress(challenge.LeafSigner); err != nil {
				return sdkerrors.Wrapf(err, "merkle challenge at index %d has invalid leafSigner", i)
			}
		case SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65:
			if challenge.LeafSigner == "" {
				return sdkerrors.Wrapf(ErrInvalidRequest, "merkle challenge at index %d has empty leafSigner with leafSignerAlgorithm %s", i, challenge.LeafSignerAlgorithm.String())
			}
			if _, err := ValidateMLDSA65PublicKeyHex(challenge.LeafSigner); err != nil {
				return sdkerrors.Wrapf(err, "merkle challenge at index %d has invalid ML-DSA-65 leafSigner", i)
			}
		default:
			return sdkerrors.Wrapf(ErrInvalidRequest, "merkle challenge at index %d has unknown leafSignerAlgorithm: %d", i, challenge.LeafSignerAlgorithm)
		}

		maxOneUsePerLeaf := challenge.MaxUsesPerLeaf.Equal(sdkmath.NewUint(1))
		if !maxOneUsePerLeaf && usingLeafIndexForTransferOrder && challenge.ChallengeTrackerId == challengeTrackerIdForTransferOrder {
			return ErrPrimaryChallengeMustBeOneUsePerLeaf
		}
		if !maxOneUsePerLeaf && !challenge.UseCreatorAddressAsLeaf {
			return ErrCanOnlyUseMaxOneUsePerLeafWithWhitelistTree
		}
		for j := i + 1; j < len(challenges); j++ {
			if challenges[j] == nil {
				continue
			}
			if challenge.ChallengeTrackerId == challenges[j].ChallengeTrackerId {
				return sdkerrors.Wrapf(ErrInvalidRequest, "duplicate challenge ids")
			}
		}
	}
	return nil
}

func legacyCastIncomingTransfers(transfers []*UserIncomingApproval, toAddress string) []*CollectionApproval {
	collectionTransfers := make([]*CollectionApproval, 0, len(transfers))
	for _, transfer := range transfers {
		collectionTransfers = append(collectionTransfers, CastIncomingTransferToCollectionTransfer(transfer, toAddress))
	}
	return collectionTransfers
}

func legacyVerifyAllStandardsUncached(collection *TokenCollection) []string {
	if collection == nil {
		return nil
	}
	var verified []string
	for _, std := range CanonicalVerifiableStandards {
		if len(VerifyStandard(collection, std)) == 0 {
			verified = append(verified, std)
		}
	}
	return verified
}

func makeTestBech32Addr(t testing.TB, prefix string, raw []byte) string {
	t.Helper()
	s, err := bech32.ConvertAndEncode(prefix, raw)
	require.NoError(t, err)
	return s
}

func testAddrFromSeed(t testing.TB, seed byte) string {
	t.Helper()
	raw := make([]byte, 20)
	for i := range raw {
		raw[i] = seed + byte(i*7)
	}
	return makeTestBech32Addr(t, sdk.GetConfig().GetBech32AccountAddrPrefix(), raw)
}

// =============================================================================
// Differential Parity & Edge-Case Tests
// =============================================================================

func TestValidateAddressDifferentialParity(t *testing.T) {
	prefix := sdk.GetConfig().GetBech32AccountAddrPrefix()
	rng := rand.New(rand.NewSource(42))

	candidates := []string{
		"",
		" ",
		"Mint",
		"mint",
		"MINT",
		"Total",
		"All",
		prefix + "1",
		prefix + "1qqqqqq",
		prefix + "1qqqqqqq",
	}

	// Valid addresses of boundary & random lengths (1, 2, 19, 20, 32, 64, 128, 255, and invalid 256).
	lengths := []int{1, 2, 3, 19, 20, 32, 64, 128, 255, 256}
	for _, l := range lengths {
		raw := make([]byte, l)
		for i := range raw {
			raw[i] = byte(rng.Intn(256))
		}
		addr := makeTestBech32Addr(t, prefix, raw)
		candidates = append(candidates, addr, strings.ToUpper(addr), " "+addr, addr+" ")

		// Corrupt a single character inside data/checksum.
		if len(addr) > len(prefix)+2 {
			b := []byte(addr)
			if b[len(b)-1] == 'q' {
				b[len(b)-1] = 'p'
			} else {
				b[len(b)-1] = 'q'
			}
			candidates = append(candidates, string(b))
		}
	}

	// Wrong prefixes.
	wrongPrefixes := []string{"other", "valoper", "UPPER"}
	for _, wp := range wrongPrefixes {
		raw := make([]byte, 20)
		raw[0] = 0xAB
		s, err := bech32.ConvertAndEncode(strings.ToLower(wp), raw)
		require.NoError(t, err)
		candidates = append(candidates, s)
	}

	// 500 randomized 20-byte addresses + mutations.
	for i := 0; i < 500; i++ {
		raw := make([]byte, 20)
		for j := range raw {
			raw[j] = byte(rng.Intn(256))
		}
		addr := makeTestBech32Addr(t, prefix, raw)
		candidates = append(candidates, addr)
		if i%10 == 0 {
			candidates = append(candidates, strings.ToUpper(addr))
		}
		if i%15 == 0 {
			// Mixed case
			b := []byte(addr)
			b[len(prefix)+2] = byte(strings.ToUpper(string(b[len(prefix)+2]))[0])
			candidates = append(candidates, string(b))
		}
	}

	for _, allowMint := range []bool{false, true} {
		for _, cand := range candidates {
			wantErr := legacyValidateAddress(cand, allowMint)
			gotErr := ValidateAddress(cand, allowMint)
			if wantErr == nil {
				require.NoError(t, gotErr, "cand=%q allowMint=%v", cand, allowMint)
			} else {
				require.Error(t, gotErr, "cand=%q allowMint=%v", cand, allowMint)
				require.Equal(t, wantErr.Error(), gotErr.Error(), "cand=%q allowMint=%v", cand, allowMint)
			}
		}
	}
}

func TestFindDuplicateInStringArrayDifferentialParity(t *testing.T) {
	rng := rand.New(rand.NewSource(99))
	sizes := []int{0, 1, 2, 3, 7, 8, 9, 10, 32, 64}
	for _, n := range sizes {
		for trial := 0; trial < 40; trial++ {
			arr := make([]string, n)
			domain := n
			if trial%2 == 0 {
				domain = n*2 + 1
			}
			if domain == 0 {
				domain = 1
			}
			for i := 0; i < n; i++ {
				arr[i] = fmt.Sprintf("addr-%d", rng.Intn(domain))
			}
			wVal, wFirst, wSecond := legacyFindDuplicateInStringArray(arr)
			gVal, gFirst, gSecond := findDuplicateInStringArray(arr)
			require.Equal(t, wVal, gVal)
			require.Equal(t, wFirst, gFirst)
			require.Equal(t, wSecond, gSecond)
			require.Equal(t, wFirst >= 0, duplicateInStringArray(arr))
		}
	}
}

func TestValidateMerkleChallengesDifferentialParity(t *testing.T) {
	rng := rand.New(rand.NewSource(123))
	for trial := 0; trial < 100; trial++ {
		n := rng.Intn(MaxMerkleChallenges + 2)
		challenges := make([]*MerkleChallenge, n)
		for i := 0; i < n; i++ {
			if rng.Intn(25) == 0 {
				challenges[i] = nil
				continue
			}
			root := "abcdef0123456789"
			if rng.Intn(30) == 0 {
				root = ""
			}
			trackerId := fmt.Sprintf("t%d", rng.Intn(max(1, n)))
			if rng.Intn(15) == 0 {
				trackerId = "bad id!"
			}
			maxUses := sdkmath.NewUint(1)
			if rng.Intn(15) == 0 {
				maxUses = sdkmath.NewUint(2)
			}
			challenges[i] = &MerkleChallenge{
				Root:                    root,
				ExpectedProofLength:     sdkmath.NewUint(4),
				MaxUsesPerLeaf:          maxUses,
				ChallengeTrackerId:      trackerId,
				UseCreatorAddressAsLeaf: rng.Intn(2) == 0,
			}
		}

		wantErr := legacyValidateMerkleChallenges(challenges, trial%2 == 0, "t0")
		gotErr := ValidateMerkleChallenges(challenges, trial%2 == 0, "t0")
		if wantErr == nil {
			require.NoError(t, gotErr)
		} else {
			require.Error(t, gotErr)
			require.Equal(t, wantErr.Error(), gotErr.Error())
		}
	}
}

func TestSortUintRangesAndMergeDifferentialParity(t *testing.T) {
	rng := rand.New(rand.NewSource(777))
	for trial := 0; trial < 200; trial++ {
		n := rng.Intn(25)
		orig := make([]*UintRange, n)
		for i := 0; i < n; i++ {
			s := uint64(rng.Intn(60) + 1)
			e := s + uint64(rng.Intn(8))
			orig[i] = &UintRange{Start: sdkmath.NewUint(s), End: sdkmath.NewUint(e)}
		}
		if trial%20 == 0 && n > 0 {
			orig[0] = &UintRange{Start: sdkmath.NewUint(math.MaxUint64 - 5), End: sdkmath.NewUint(math.MaxUint64)}
		}

		for _, mergeIntersecting := range []bool{false, true} {
			inLegacy := DeepCopyRanges(orig)
			inOpt := DeepCopyRanges(orig)

			want, wantErr := legacySortUintRangesAndMerge(inLegacy, mergeIntersecting)
			got, gotErr := SortUintRangesAndMerge(inOpt, mergeIntersecting)
			if wantErr != nil {
				require.Error(t, gotErr)
				require.Equal(t, wantErr.Error(), gotErr.Error())
				continue
			}
			require.NoError(t, gotErr)
			require.Len(t, got, len(want))
			for i := range want {
				require.True(t, want[i].Start.Equal(got[i].Start))
				require.True(t, want[i].End.Equal(got[i].End))
			}

			// Verify caller input ranges are not aliased by returned slice elements.
			if len(got) > 0 && len(inOpt) > 0 {
				origStart := inOpt[0].Start
				got[0].Start = sdkmath.NewUint(999999)
				require.True(t, inOpt[0].Start.Equal(origStart))
			}
		}
	}
}

func TestRemoveUintRangesIntervalTreeDifferentialParity(t *testing.T) {
	rng := rand.New(rand.NewSource(2026))
	for trial := 0; trial < 80; trial++ {
		baseN := 12 + rng.Intn(40)
		rmN := 8 + rng.Intn(30)
		base := make([]*UintRange, baseN)
		rm := make([]*UintRange, rmN)
		for i := 0; i < baseN; i++ {
			s := uint64(rng.Intn(500) + 1)
			e := s + uint64(rng.Intn(25))
			base[i] = &UintRange{Start: sdkmath.NewUint(s), End: sdkmath.NewUint(e)}
		}
		for i := 0; i < rmN; i++ {
			s := uint64(rng.Intn(500) + 1)
			e := s + uint64(rng.Intn(25))
			rm[i] = &UintRange{Start: sdkmath.NewUint(s), End: sdkmath.NewUint(e)}
		}

		wantRem, wantRemoved := removeUintRangesFromUintRangesSlow(DeepCopyRanges(rm), DeepCopyRanges(base))
		gotRem, gotRemoved := RemoveUintRangesFromUintRanges(DeepCopyRanges(rm), DeepCopyRanges(base))

		require.Len(t, gotRem, len(wantRem))
		for i := range wantRem {
			require.True(t, wantRem[i].Start.Equal(gotRem[i].Start))
			require.True(t, wantRem[i].End.Equal(gotRem[i].End))
		}
		require.Len(t, gotRemoved, len(wantRemoved))
		for i := range wantRemoved {
			require.True(t, wantRemoved[i].Start.Equal(gotRemoved[i].Start))
			require.True(t, wantRemoved[i].End.Equal(gotRemoved[i].End))
		}
	}
}

func TestGetOverlappingBalancesDifferentialAndStride1OOGParity(t *testing.T) {
	rng := rand.New(rand.NewSource(31415))
	for trial := 0; trial < 40; trial++ {
		nA := 1 + rng.Intn(4)
		nB := 1 + rng.Intn(6)
		a := make([]*Balance, nA)
		for i := 0; i < nA; i++ {
			s := uint64(rng.Intn(20) + 1)
			a[i] = &Balance{
				Amount:         sdkmath.NewUint(uint64(rng.Intn(10) + 1)),
				TokenIds:       []*UintRange{{Start: sdkmath.NewUint(s), End: sdkmath.NewUint(s + uint64(rng.Intn(5)))}},
				OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(100)}},
			}
		}
		b := make([]*Balance, nB)
		for i := 0; i < nB; i++ {
			s := uint64(rng.Intn(20) + 1)
			b[i] = &Balance{
				Amount:         sdkmath.NewUint(uint64(rng.Intn(10) + 1)),
				TokenIds:       []*UintRange{{Start: sdkmath.NewUint(s), End: sdkmath.NewUint(s + uint64(rng.Intn(5)))}},
				OwnershipTimes: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(100)}},
			}
		}

		ctxLegacy := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
		ctxOpt := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())

		want, wantErr := legacyGetOverlappingBalances(ctxLegacy, DeepCopyBalances(a), DeepCopyBalances(b))
		got, gotErr := GetOverlappingBalances(ctxOpt, DeepCopyBalances(a), DeepCopyBalances(b))
		require.NoError(t, wantErr)
		require.NoError(t, gotErr)
		require.Equal(t, ctxLegacy.GasMeter().GasConsumed(), ctxOpt.GasMeter().GasConsumed())
		require.Len(t, got, len(want))
		for i := range want {
			require.True(t, want[i].Amount.Equal(got[i].Amount))
			require.Equal(t, compareUintRangesOrder(want[i].TokenIds, got[i].TokenIds), 0)
			require.Equal(t, compareUintRangesOrder(want[i].OwnershipTimes, got[i].OwnershipTimes), 0)
		}

		// Stride-1 finite-GasMeter OOG parity on the first 3 trials.
		if trial < 3 {
			totalGas := ctxLegacy.GasMeter().GasConsumed()
			for limit := uint64(0); limit <= totalGas+50; limit++ {
				panickedLegacy, descLegacy := runWithFiniteGas(limit, func(c sdk.Context) {
					_, _ = legacyGetOverlappingBalances(c, DeepCopyBalances(a), DeepCopyBalances(b))
				})
				panickedOpt, descOpt := runWithFiniteGas(limit, func(c sdk.Context) {
					_, _ = GetOverlappingBalances(c, DeepCopyBalances(a), DeepCopyBalances(b))
				})
				require.Equal(t, panickedLegacy, panickedOpt, "trial=%d limit=%d", trial, limit)
				require.Equal(t, descLegacy, descOpt, "trial=%d limit=%d", trial, limit)
			}
		}
	}
}

func runWithFiniteGas(limit uint64, fn func(sdk.Context)) (panicked bool, desc string) {
	ctx := sdk.Context{}.WithGasMeter(storetypes.NewGasMeter(limit))
	defer func() {
		if r := recover(); r != nil {
			panicked = true
			if oog, ok := r.(storetypes.ErrorOutOfGas); ok {
				desc = oog.Descriptor
			} else {
				desc = fmt.Sprint(r)
			}
		}
	}()
	fn(ctx)
	return false, ""
}

func TestCastApprovalsSlabIsolationAndParity(t *testing.T) {
	in := []*UserIncomingApproval{
		{
			FromListId:        "Mint",
			InitiatedByListId: "All",
			ApprovalId:        "a1",
			TransferTimes:     []*UintRange{{Start: uintOne, End: uintMaxUint64}},
			OwnershipTimes:    []*UintRange{{Start: uintOne, End: uintMaxUint64}},
			TokenIds:          []*UintRange{{Start: uintOne, End: uintTwo}},
			ApprovalCriteria:  &IncomingApprovalCriteria{MustPrioritize: true},
			Version:           sdkmath.NewUint(1),
		},
		nil,
		{
			FromListId:        "All",
			InitiatedByListId: "All",
			ApprovalId:        "a2",
			TransferTimes:     []*UintRange{{Start: uintOne, End: uintMaxUint64}},
			OwnershipTimes:    []*UintRange{{Start: uintOne, End: uintMaxUint64}},
			TokenIds:          []*UintRange{{Start: uintOne, End: uintOne}},
			Version:           sdkmath.NewUint(2),
		},
	}

	want := legacyCastIncomingTransfers(in, "bb1test")
	got := CastIncomingTransfersToCollectionTransfers(in, "bb1test")
	require.Equal(t, want, got)

	// Verify mutating one slab-allocated approval or criteria does not affect siblings.
	got[0].ApprovalId = "mutated"
	require.Equal(t, "a2", got[2].ApprovalId)
	got[0].ApprovalCriteria.MustPrioritize = false
	require.True(t, in[0].ApprovalCriteria.MustPrioritize)
}

func TestETHSignatureMessagesDifferentialParity(t *testing.T) {
	cases := [][8]string{
		{"bitbadges-1", "nonce1", "bb1init", "1", "bb1approver", "collection", "app-1", "ch-1"},
		{"", "", "", "0", "", "", "", ""},
		{"chain-long-name-12345", strings.Repeat("n", 120), "bb1abc", "9999999999", "", "outgoing", "approval_with_underscore", "challenge-99"},
	}
	for _, tc := range cases {
		require.Equal(t,
			legacyETHSignatureChallengeMessage(tc[0], tc[1], tc[2], tc[3], tc[4], tc[5], tc[6], tc[7]),
			ETHSignatureChallengeMessage(tc[0], tc[1], tc[2], tc[3], tc[4], tc[5], tc[6], tc[7]),
		)
		require.Equal(t,
			"BitBadges ETH Signature Challenge v3\n"+legacyEncodeETHSignatureFields(tc[0], tc[1], tc[2], tc[3], tc[4], tc[5], tc[6], tc[7], "deadbeef"),
			ETHSignatureChallengeMessageBound(tc[0], tc[1], tc[2], tc[3], tc[4], tc[5], tc[6], tc[7], "deadbeef"),
		)
		require.Equal(t,
			"bitbadges-merkle-leaf-v1\n"+legacyEncodeETHSignatureFields(tc[0], tc[1], tc[2], tc[3], tc[4], tc[5], tc[6], tc[7]),
			MerkleLeafSignatureMessage(tc[0], tc[1], tc[2], tc[3], tc[4], tc[5], tc[6], tc[7]),
		)
		require.Equal(t,
			"BitBadges ETH Signature Tracker v2\n"+legacyEncodeETHSignatureFields(tc[3], tc[4], tc[5], tc[6], tc[7], tc[1]),
			ETHSignatureTrackerScope(tc[3], tc[4], tc[5], tc[6], tc[7], tc[1]),
		)
	}
}

func TestVerifyAllStandardsDifferentialParity(t *testing.T) {
	addr1 := testAddrFromSeed(t, 1)
	addr2 := testAddrFromSeed(t, 2)
	fullRange := []*UintRange{{Start: uintOne, End: uintMaxUint64}}
	frozenAction := []*ActionPermission{{PermanentlyForbiddenTimes: fullRange}}
	frozenTokenIds := []*TokenIdsActionPermission{{TokenIds: fullRange, PermanentlyForbiddenTimes: fullRange}}
	frozenApprovals := []*CollectionApprovalPermission{{
		FromListId:                "All",
		ToListId:                  "All",
		InitiatedByListId:         "All",
		ApprovalId:                "All",
		TransferTimes:             fullRange,
		TokenIds:                  fullRange,
		OwnershipTimes:            fullRange,
		PermanentlyForbiddenTimes: fullRange,
	}}

	makeSubApproval := func(id string, denoms ...string) *CollectionApproval {
		coins := make([]*sdk.Coin, len(denoms))
		for i, d := range denoms {
			c := sdk.NewCoin(d, sdkmath.NewInt(100))
			coins[i] = &c
		}
		return &CollectionApproval{
			FromListId:        MintAddress,
			ToListId:          "All",
			InitiatedByListId: "All",
			TransferTimes:     fullRange,
			TokenIds:          []*UintRange{{Start: uintOne, End: sdkmath.NewUint(5)}},
			OwnershipTimes:    fullRange,
			ApprovalId:        id,
			ApprovalCriteria: &ApprovalCriteria{
				OverridesFromOutgoingApprovals: true,
				CoinTransfers:                  []*CoinTransfer{{To: addr1, Coins: coins}},
				PredeterminedBalances: &PredeterminedBalances{
					IncrementedBalances: &IncrementedBalances{
						StartBalances: []*Balance{{
							Amount:         uintOne,
							TokenIds:       []*UintRange{{Start: uintOne, End: uintOne}},
							OwnershipTimes: fullRange,
						}},
						DurationFromTimestamp:  sdkmath.NewUint(86400000),
						AllowOverrideTimestamp: true,
					},
				},
			},
		}
	}

	collections := []*TokenCollection{
		nil,
		{},
		{
			CollectionId:  uintOne,
			ValidTokenIds: []*UintRange{{Start: uintOne, End: uintOne}},
			Invariants: &CollectionInvariants{
				NoCustomOwnershipTimes:      true,
				NoForcefulPostMintTransfers: true,
				DisablePoolCreation:         true,
				MaxSupplyPerId:              uintOne,
			},
			CollectionPermissions: &CollectionPermissions{
				CanDeleteCollection:              frozenAction,
				CanArchiveCollection:             frozenAction,
				CanUpdateStandards:               frozenAction,
				CanUpdateCustomData:              frozenAction,
				CanUpdateManager:                 frozenAction,
				CanUpdateCollectionMetadata:      frozenAction,
				CanAddMoreAliasPaths:             frozenAction,
				CanAddMoreCosmosCoinWrapperPaths: frozenAction,
				CanUpdateValidTokenIds:           frozenTokenIds,
				CanUpdateTokenMetadata:           frozenTokenIds,
				CanUpdateCollectionApprovals:     frozenApprovals,
			},
			CollectionApprovals: []*CollectionApproval{
				{
					FromListId:        MintAddress,
					ToListId:          "All",
					InitiatedByListId: addr1,
					TransferTimes:     []*UintRange{{Start: uintOne, End: sdkmath.NewUint(100000)}},
					TokenIds:          []*UintRange{{Start: uintOne, End: uintOne}},
					OwnershipTimes:    fullRange,
					ApprovalId:        "mint-1",
					ApprovalCriteria: &ApprovalCriteria{
						OverridesFromOutgoingApprovals: true,
						MaxNumTransfers:                &MaxNumTransfers{OverallMaxNumTransfers: uintOne},
					},
				},
			},
		},
		// Subscription collection with single denom & multi-denom cases
		{
			CollectionId:        uintTwo,
			ValidTokenIds:       []*UintRange{{Start: uintOne, End: sdkmath.NewUint(5)}},
			CollectionApprovals: []*CollectionApproval{makeSubApproval("sub-1", "ubadge", "ubadge")},
		},
		{
			CollectionId:        sdkmath.NewUint(3),
			ValidTokenIds:       []*UintRange{{Start: uintOne, End: sdkmath.NewUint(5)}},
			CollectionApprovals: []*CollectionApproval{makeSubApproval("sub-multi", "ubadge", "uatom")},
		},
		// Large collection with 60 mixed approvals
		func() *TokenCollection {
			apps := make([]*CollectionApproval, 60)
			for i := 0; i < 60; i++ {
				from := addr1
				if i%3 == 0 {
					from = MintAddress
				} else if i%3 == 1 {
					from = addr2
				}
				apps[i] = &CollectionApproval{
					FromListId:        from,
					ToListId:          "All",
					InitiatedByListId: "All",
					TransferTimes:     fullRange,
					TokenIds:          []*UintRange{{Start: uintOne, End: sdkmath.NewUint(10)}},
					OwnershipTimes:    fullRange,
					ApprovalId:        fmt.Sprintf("app-%d", i),
					ApprovalCriteria: &ApprovalCriteria{
						OverridesFromOutgoingApprovals: true,
					},
				}
			}
			return &TokenCollection{
				CollectionId:  sdkmath.NewUint(4),
				ValidTokenIds: []*UintRange{{Start: uintOne, End: sdkmath.NewUint(10)}},
				Invariants:    &CollectionInvariants{NoCustomOwnershipTimes: true},
				CollectionPermissions: &CollectionPermissions{
					CanArchiveCollection:         frozenAction,
					CanUpdateCollectionApprovals: frozenApprovals,
				},
				CollectionApprovals: apps,
			}
		}(),
	}

	for idx, col := range collections {
		want := legacyVerifyAllStandardsUncached(col)
		got := VerifyAllStandards(col)
		require.Equal(t, want, got, "collection index %d", idx)
	}
}

// =============================================================================
// Benchmarks (Legacy vs Optimized)
// =============================================================================

func BenchmarkValidateAddress_Legacy(b *testing.B) {
	addr := testAddrFromSeed(b, 7)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := legacyValidateAddress(addr, false); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkValidateAddress_Optimized(b *testing.B) {
	addr := testAddrFromSeed(b, 7)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := ValidateAddress(addr, false); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkValidateTransfer_SingleRecipient(b *testing.B) {
	from := testAddrFromSeed(b, 1)
	to := testAddrFromSeed(b, 2)
	transfer := &Transfer{
		From:        from,
		ToAddresses: []string{to},
		Balances: []*Balance{{
			Amount:         sdkmath.NewUint(10),
			TokenIds:       []*UintRange{{Start: uintOne, End: uintOne}},
			OwnershipTimes: []*UintRange{{Start: uintOne, End: uintMaxUint64}},
		}},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := ValidateTransfer(sdk.Context{}, transfer, false); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSortUintRangesAndMerge_Legacy(b *testing.B) {
	base := make([]*UintRange, 64)
	for i := 0; i < 64; i++ {
		base[i] = &UintRange{Start: sdkmath.NewUint(uint64(i*3 + 1)), End: sdkmath.NewUint(uint64(i*3 + 2))}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := legacySortUintRangesAndMerge(base, false); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSortUintRangesAndMerge_Optimized(b *testing.B) {
	base := make([]*UintRange, 64)
	for i := 0; i < 64; i++ {
		base[i] = &UintRange{Start: sdkmath.NewUint(uint64(i*3 + 1)), End: sdkmath.NewUint(uint64(i*3 + 2))}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := SortUintRangesAndMerge(base, false); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkVerifyAllStandards_LegacyUncached(b *testing.B) {
	col := benchCollectionForStandards(b, 50)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = legacyVerifyAllStandardsUncached(col)
	}
}

func BenchmarkVerifyAllStandards_OptimizedCached(b *testing.B) {
	col := benchCollectionForStandards(b, 50)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = VerifyAllStandards(col)
	}
}

func benchCollectionForStandards(b *testing.B, numApprovals int) *TokenCollection {
	b.Helper()
	addr := testAddrFromSeed(b, 11)
	fullRange := []*UintRange{{Start: uintOne, End: uintMaxUint64}}
	frozenAction := []*ActionPermission{{PermanentlyForbiddenTimes: fullRange}}
	frozenApprovals := []*CollectionApprovalPermission{{
		FromListId:                "All",
		ToListId:                  "All",
		InitiatedByListId:         "All",
		ApprovalId:                "All",
		TransferTimes:             fullRange,
		TokenIds:                  fullRange,
		OwnershipTimes:            fullRange,
		PermanentlyForbiddenTimes: fullRange,
	}}
	apps := make([]*CollectionApproval, numApprovals)
	for i := 0; i < numApprovals; i++ {
		from := addr
		if i%2 == 0 {
			from = MintAddress
		}
		apps[i] = &CollectionApproval{
			FromListId:        from,
			ToListId:          "All",
			InitiatedByListId: "All",
			TransferTimes:     fullRange,
			TokenIds:          []*UintRange{{Start: uintOne, End: sdkmath.NewUint(10)}},
			OwnershipTimes:    fullRange,
			ApprovalId:        fmt.Sprintf("app-%d", i),
			ApprovalCriteria:  &ApprovalCriteria{OverridesFromOutgoingApprovals: true},
		}
	}
	return &TokenCollection{
		CollectionId:  uintOne,
		ValidTokenIds: []*UintRange{{Start: uintOne, End: uintOne}},
		Invariants:    &CollectionInvariants{NoCustomOwnershipTimes: true},
		CollectionPermissions: &CollectionPermissions{
			CanArchiveCollection:         frozenAction,
			CanUpdateCollectionApprovals: frozenApprovals,
		},
		CollectionApprovals: apps,
	}
}

func BenchmarkETHSignatureChallengeMessage_Legacy(b *testing.B) {
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = legacyETHSignatureChallengeMessage("bitbadges-1", "nonce-123456", "bb1init", "42", "bb1approver", "collection", "app-1", "ch-1")
	}
}

func BenchmarkETHSignatureChallengeMessage_Optimized(b *testing.B) {
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = ETHSignatureChallengeMessage("bitbadges-1", "nonce-123456", "bb1init", "42", "bb1approver", "collection", "app-1", "ch-1")
	}
}

func BenchmarkCastIncomingTransfers_Legacy(b *testing.B) {
	in := make([]*UserIncomingApproval, 32)
	for i := range in {
		in[i] = &UserIncomingApproval{
			FromListId:        "All",
			InitiatedByListId: "All",
			ApprovalId:        fmt.Sprintf("in-%d", i),
			ApprovalCriteria:  &IncomingApprovalCriteria{MustPrioritize: true},
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = legacyCastIncomingTransfers(in, "bb1recipient")
	}
}

func BenchmarkCastIncomingTransfers_Optimized(b *testing.B) {
	in := make([]*UserIncomingApproval, 32)
	for i := range in {
		in[i] = &UserIncomingApproval{
			FromListId:        "All",
			InitiatedByListId: "All",
			ApprovalId:        fmt.Sprintf("in-%d", i),
			ApprovalCriteria:  &IncomingApprovalCriteria{MustPrioritize: true},
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = CastIncomingTransfersToCollectionTransfers(in, "bb1recipient")
	}
}
