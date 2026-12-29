package types

import (
	"fmt"
	"math"
	"math/big"
	"math/rand"
	"reflect"
	"strings"
	"testing"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/bech32"
	"github.com/stretchr/testify/require"
)

func init() {
	cfg := sdk.GetConfig()
	if cfg.GetBech32AccountAddrPrefix() != "bb" {
		cfg.SetBech32PrefixForAccount("bb", "bbpub")
		cfg.SetBech32PrefixForValidator("bbvaloper", "bbvaloperpub")
		cfg.SetBech32PrefixForConsensusNode("bbvalcons", "bbvalconspub")
	}
}

func makeDeterministicBech32Addr(seed uint64) string {
	var bz [20]byte
	for i := 0; i < 8; i++ {
		bz[19-i] = byte(seed >> (8 * i))
	}
	bz[0] = 0x11
	addr, err := bech32.ConvertAndEncode(sdk.GetConfig().GetBech32AccountAddrPrefix(), bz[:])
	if err != nil {
		panic(err)
	}
	return addr
}

func makeUnsortedDisjointRanges(n int, startOffset, stride, width uint64, seed int64) []*UintRange {
	rng := rand.New(rand.NewSource(seed))
	out := make([]*UintRange, n)
	for i := 0; i < n; i++ {
		s := startOffset + uint64(i)*stride
		out[i] = &UintRange{
			Start: sdkmath.NewUint(s),
			End:   sdkmath.NewUint(s + width),
		}
	}
	rng.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	return out
}

func makeUnsortedOverlappingRanges(n int, maxCoord uint64, maxWidth uint64, seed int64) []*UintRange {
	rng := rand.New(rand.NewSource(seed))
	out := make([]*UintRange, n)
	for i := 0; i < n; i++ {
		s := uint64(rng.Int63n(int64(maxCoord))) + 1
		w := uint64(rng.Int63n(int64(maxWidth)))
		out[i] = &UintRange{
			Start: sdkmath.NewUint(s),
			End:   sdkmath.NewUint(s + w),
		}
	}
	return out
}

// =============================================================================
// Benchmarks
// =============================================================================

func BenchmarkRemoveUintRanges_UnsortedDisjoint1000x1000(b *testing.B) {
	base := makeUnsortedDisjointRanges(1000, 10, 100, 50, 101)
	toRemove := makeUnsortedDisjointRanges(1000, 25, 100, 10, 202)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rem, removed := RemoveUintRangesFromUintRanges(toRemove, base)
		if len(rem) == 0 || len(removed) == 0 {
			b.Fatal("unexpected empty result")
		}
	}
}

func BenchmarkRemoveUintRanges_UnsortedOverlapping1000x1000(b *testing.B) {
	base := makeUnsortedOverlappingRanges(1000, 50000, 40, 303)
	toRemove := makeUnsortedOverlappingRanges(1000, 50000, 40, 404)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rem, _ := RemoveUintRangesFromUintRanges(toRemove, base)
		if rem == nil {
			b.Fatal("unexpected nil result")
		}
	}
}

func makeCreditTokenCollectionFixture(numApprovals, numPaths int) *TokenCollection {
	fullRange := []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(MaxUint64Value)}}
	oneRange := []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}

	paths := make([]*CosmosCoinWrapperPath, numPaths)
	for i := 0; i < numPaths; i++ {
		paths[i] = &CosmosCoinWrapperPath{
			Address: makeDeterministicBech32Addr(uint64(1000 + i)),
			Denom:   fmt.Sprintf("wrap%d", i),
		}
	}

	approvals := make([]*CollectionApproval, 0, numApprovals+1)
	coin := sdk.NewCoin("ubadge", sdkmath.NewInt(100))
	approvals = append(approvals, &CollectionApproval{
		ApprovalId:        "credit-mint",
		FromListId:        MintAddress,
		ToListId:          "All",
		InitiatedByListId: "All",
		TransferTimes:     fullRange,
		TokenIds:          oneRange,
		OwnershipTimes:    fullRange,
		ApprovalCriteria: &ApprovalCriteria{
			OverridesFromOutgoingApprovals: true,
			CoinTransfers: []*CoinTransfer{{
				To:    makeDeterministicBech32Addr(99999),
				Coins: []*sdk.Coin{&coin},
			}},
			PredeterminedBalances: &PredeterminedBalances{
				IncrementedBalances: &IncrementedBalances{
					StartBalances: []*Balance{{
						Amount:         sdkmath.NewUint(1),
						TokenIds:       oneRange,
						OwnershipTimes: fullRange,
					}},
				},
			},
		},
	})

	for i := 0; i < numApprovals; i++ {
		pathAddr := paths[i%numPaths].Address
		approvals = append(approvals, &CollectionApproval{
			ApprovalId:        fmt.Sprintf("wrap-approval-%d", i),
			FromListId:        pathAddr,
			ToListId:          "AllWithoutMint",
			InitiatedByListId: "AllWithoutMint",
			TransferTimes:     fullRange,
			TokenIds:          oneRange,
			OwnershipTimes:    fullRange,
			ApprovalCriteria: &ApprovalCriteria{
				MustPrioritize:       true,
				AllowSpecialWrapping: true,
			},
		})
	}

	return &TokenCollection{
		CollectionId:           sdkmath.NewUint(1),
		ValidTokenIds:          oneRange,
		Invariants:             &CollectionInvariants{NoCustomOwnershipTimes: true},
		CosmosCoinWrapperPaths: paths,
		CollectionApprovals:    approvals,
		CollectionPermissions: &CollectionPermissions{
			CanUpdateCollectionApprovals: []*CollectionApprovalPermission{{
				ApprovalId:                "All",
				FromListId:                "AllWithoutMint",
				ToListId:                  "AllWithoutMint",
				InitiatedByListId:         "AllWithoutMint",
				TransferTimes:             fullRange,
				TokenIds:                  fullRange,
				OwnershipTimes:            fullRange,
				PermanentlyForbiddenTimes: fullRange,
			}},
		},
	}
}

func makeLargeApprovalsCollectionFixture(numApprovals int) *TokenCollection {
	fullRange := []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(MaxUint64Value)}}
	oneRange := []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}

	approvals := make([]*CollectionApproval, numApprovals)
	for i := 0; i < numApprovals; i++ {
		addrA := makeDeterministicBech32Addr(uint64(2000 + i*2))
		addrB := makeDeterministicBech32Addr(uint64(2001 + i*2))
		approvals[i] = &CollectionApproval{
			ApprovalId:        fmt.Sprintf("app-%d", i),
			FromListId:        addrA + ":" + addrB,
			ToListId:          addrB,
			InitiatedByListId: addrA,
			TransferTimes:     fullRange,
			TokenIds:          oneRange,
			OwnershipTimes:    fullRange,
		}
	}

	return &TokenCollection{
		CollectionId:        sdkmath.NewUint(2),
		ValidTokenIds:       oneRange,
		CollectionApprovals: approvals,
	}
}

func BenchmarkVerifyAllStandards_CreditToken500x200(b *testing.B) {
	col := makeCreditTokenCollectionFixture(500, 200)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res := VerifyAllStandards(col)
		if len(res) == 0 {
			b.Fatal("expected Credit Token to verify")
		}
	}
}

func BenchmarkVerifyAllStandards_LargeApprovals1000(b *testing.B) {
	col := makeLargeApprovalsCollectionFixture(1000)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = VerifyAllStandards(col)
	}
}

func BenchmarkValidateURI_2000(b *testing.B) {
	uris := make([]string, 2000)
	for i := 0; i < 2000; i++ {
		uris[i] = fmt.Sprintf("https://metadata.bitbadges.io/collections/12345/tokens/%d.json?v=2", i)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, u := range uris {
			if err := ValidateURI(u); err != nil {
				b.Fatal(err)
			}
		}
	}
}

func BenchmarkValidateAltTimeChecks_500(b *testing.B) {
	atc := &AltTimeChecks{
		OfflineHours:          []*UintRange{{Start: sdkmath.NewUint(0), End: sdkmath.NewUint(5)}, {Start: sdkmath.NewUint(22), End: sdkmath.NewUint(23)}},
		OfflineDays:           []*UintRange{{Start: sdkmath.NewUint(0), End: sdkmath.NewUint(0)}, {Start: sdkmath.NewUint(6), End: sdkmath.NewUint(6)}},
		OfflineMonths:         []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(2)}, {Start: sdkmath.NewUint(11), End: sdkmath.NewUint(12)}},
		OfflineDaysOfMonth:    []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(5)}, {Start: sdkmath.NewUint(28), End: sdkmath.NewUint(31)}},
		OfflineWeeksOfYear:    []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}, {Start: sdkmath.NewUint(40), End: sdkmath.NewUint(53)}},
		TimezoneOffsetMinutes: sdkmath.NewUint(300),
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for j := 0; j < 500; j++ {
			if err := ValidateAltTimeChecks(atc); err != nil {
				b.Fatal(err)
			}
		}
	}
}

func BenchmarkFindDuplicateAddress_2000(b *testing.B) {
	addrs := make([]string, 2000)
	for i := 0; i < 1999; i++ {
		addrs[i] = makeDeterministicBech32Addr(uint64(5000 + i))
	}
	addrs[1999] = addrs[1000]
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if dup, idx1, idx2 := findDuplicateInStringArray(addrs); idx1 < 0 || idx2 < 0 || dup == "" {
			b.Fatal("expected duplicate")
		}
	}
}

// =============================================================================
// Differential Parity & Boundary Tests
// =============================================================================

func assertUintRangesExactEqual(t *testing.T, expected, actual []*UintRange, label string) {
	t.Helper()
	require.Equal(t, expected == nil, actual == nil, "%s: nil-vs-empty mismatch", label)
	require.Len(t, actual, len(expected), "%s: length mismatch", label)
	for i := range expected {
		require.Equal(t, expected[i].Start.String(), actual[i].Start.String(), "%s[%d].Start mismatch", label, i)
		require.Equal(t, expected[i].End.String(), actual[i].End.String(), "%s[%d].End mismatch", label, i)
	}
}

func assertErrorsExactEqual(t *testing.T, expected, actual error, label string) {
	t.Helper()
	if expected == nil {
		require.NoError(t, actual, "%s: expected nil error", label)
		return
	}
	require.Error(t, actual, "%s: expected error %v", label, expected)
	require.Equal(t, expected.Error(), actual.Error(), "%s: error string mismatch", label)
	expCS, expCode, _ := sdkerrors.ABCIInfo(expected, false)
	actCS, actCode, _ := sdkerrors.ABCIInfo(actual, false)
	require.Equal(t, expCS, actCS, "%s: error codespace mismatch", label)
	require.Equal(t, expCode, actCode, "%s: error code mismatch", label)
}

func TestRemoveUintRangesFromUintRanges_DifferentialParity(t *testing.T) {
	rng := rand.New(rand.NewSource(20261229))
	maxUint256 := sdkmath.NewUintFromBigInt(new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1)))
	overUint64 := sdkmath.NewUintFromBigInt(new(big.Int).Add(new(big.Int).SetUint64(math.MaxUint64), big.NewInt(1)))

	boundaryVals := []sdkmath.Uint{
		sdkmath.ZeroUint(),
		sdkmath.NewUint(1),
		sdkmath.NewUint(2),
		sdkmath.NewUint(10),
		sdkmath.NewUint(math.MaxUint64 - 1),
		sdkmath.NewUint(math.MaxUint64),
		overUint64,
		overUint64.AddUint64(5),
		maxUint256.SubUint64(1),
		maxUint256,
	}

	makeRandRange := func(useBoundary bool) *UintRange {
		if useBoundary && rng.Intn(3) == 0 {
			a := boundaryVals[rng.Intn(len(boundaryVals))]
			b := boundaryVals[rng.Intn(len(boundaryVals))]
			if a.GT(b) {
				a, b = b, a
			}
			return &UintRange{Start: a, End: b}
		}
		s := uint64(rng.Intn(120))
		w := uint64(rng.Intn(30))
		return &UintRange{Start: sdkmath.NewUint(s), End: sdkmath.NewUint(s + w)}
	}

	for trial := 0; trial < 600; trial++ {
		useBoundary := trial%4 == 0
		k := rng.Intn(35) + 1
		m := rng.Intn(35) + 1
		// Ensure majority of trials cross the k*m > 64 interval-tree threshold.
		if trial%5 != 0 {
			k = rng.Intn(25) + 10
			m = rng.Intn(25) + 10
		}

		toRemove := make([]*UintRange, k)
		for i := range toRemove {
			toRemove[i] = makeRandRange(useBoundary)
		}
		base := make([]*UintRange, m)
		for i := range base {
			base[i] = makeRandRange(useBoundary)
		}

		toRemoveSnap := DeepCopyRanges(toRemove)
		baseSnap := DeepCopyRanges(base)

		expRem, expRemoved := removeUintRangesFromUintRangesSlow(DeepCopyRanges(toRemove), DeepCopyRanges(base))
		gotRem, gotRemoved := RemoveUintRangesFromUintRanges(toRemove, base)

		assertUintRangesExactEqual(t, expRem, gotRem, fmt.Sprintf("trial %d remaining", trial))
		assertUintRangesExactEqual(t, expRemoved, gotRemoved, fmt.Sprintf("trial %d removed", trial))
		// Verify caller inputs were not mutated in place.
		assertUintRangesExactEqual(t, toRemoveSnap, toRemove, fmt.Sprintf("trial %d toRemove immutability", trial))
		assertUintRangesExactEqual(t, baseSnap, base, fmt.Sprintf("trial %d base immutability", trial))
	}
}

func TestRemoveUintRangesFromUintRanges_BoundaryCases(t *testing.T) {
	maxUint256 := sdkmath.NewUintFromBigInt(new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1)))
	overUint64 := sdkmath.NewUintFromBigInt(new(big.Int).Add(new(big.Int).SetUint64(math.MaxUint64), big.NewInt(1)))

	cases := []struct {
		name     string
		toRemove []*UintRange
		base     []*UintRange
	}{
		{name: "both nil", toRemove: nil, base: nil},
		{name: "empty remove", toRemove: []*UintRange{}, base: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}}},
		{name: "empty base", toRemove: []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}}, base: []*UintRange{}},
		{
			name:     "full removal to empty non-nil",
			toRemove: makeUnsortedDisjointRanges(15, 0, 10, 9, 1),
			base:     makeUnsortedDisjointRanges(15, 0, 10, 9, 2),
		},
		{
			name: "zero and MaxUint64 and MaxUint256 unsorted",
			toRemove: []*UintRange{
				{Start: maxUint256, End: maxUint256},
				{Start: sdkmath.ZeroUint(), End: sdkmath.ZeroUint()},
				{Start: sdkmath.NewUint(math.MaxUint64), End: overUint64},
				{Start: sdkmath.NewUint(5), End: sdkmath.NewUint(5)},
				{Start: sdkmath.NewUint(3), End: sdkmath.NewUint(4)},
				{Start: sdkmath.NewUint(10), End: sdkmath.NewUint(12)},
				{Start: sdkmath.NewUint(20), End: sdkmath.NewUint(25)},
				{Start: sdkmath.NewUint(30), End: sdkmath.NewUint(35)},
				{Start: sdkmath.NewUint(40), End: sdkmath.NewUint(45)},
			},
			base: []*UintRange{
				{Start: sdkmath.ZeroUint(), End: maxUint256},
				{Start: sdkmath.NewUint(math.MaxUint64 - 5), End: overUint64.AddUint64(5)},
				{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(50)},
				{Start: sdkmath.NewUint(2), End: sdkmath.NewUint(6)},
				{Start: sdkmath.NewUint(6), End: sdkmath.NewUint(10)},
				{Start: sdkmath.NewUint(11), End: sdkmath.NewUint(20)},
				{Start: sdkmath.NewUint(21), End: sdkmath.NewUint(30)},
				{Start: sdkmath.NewUint(31), End: sdkmath.NewUint(40)},
				{Start: sdkmath.NewUint(41), End: sdkmath.NewUint(50)},
			},
		},
		{
			name: "inverted range fallback",
			toRemove: []*UintRange{
				{Start: sdkmath.NewUint(10), End: sdkmath.NewUint(5)},
				{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(3)},
			},
			base: makeUnsortedDisjointRanges(40, 1, 5, 3, 7),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			expRem, expRemoved := removeUintRangesFromUintRangesSlow(DeepCopyRanges(tc.toRemove), DeepCopyRanges(tc.base))
			if len(tc.toRemove) == 0 {
				expRem = tc.base
				expRemoved = []*UintRange{}
			} else if len(tc.base) == 0 {
				expRem = []*UintRange{}
				expRemoved = []*UintRange{}
			}
			gotRem, gotRemoved := RemoveUintRangesFromUintRanges(tc.toRemove, tc.base)
			assertUintRangesExactEqual(t, expRem, gotRem, tc.name+" remaining")
			assertUintRangesExactEqual(t, expRemoved, gotRemoved, tc.name+" removed")
		})
	}
}

// Verbatim legacy helpers for differential parity verification.
func legacyListIdIsExactMint(id string) bool {
	wl, addrs, known := resolveStaticAddressList(id)
	return known && wl && len(addrs) == 1 && addrs[0] == MintAddress
}

func legacyListIdMayIncludeMint(id string) bool {
	if id == "" || listIdIsEmptyOrNone(id) {
		return false
	}
	wl, addrs, known := resolveStaticAddressList(id)
	if !known {
		return true
	}
	hasMint := false
	for _, addr := range addrs {
		if addr == MintAddress {
			hasMint = true
			break
		}
	}
	if !wl {
		return !hasMint
	}
	return hasMint
}

func legacyIsConcreteAddressListId(id string) bool {
	if id == "" || strings.TrimSpace(id) != id {
		return false
	}
	if strings.HasPrefix(id, "!") || strings.HasPrefix(id, "AllWithout") {
		return false
	}
	if strings.ContainsAny(id, "()") {
		return false
	}
	switch id {
	case "All", "AllWithMint", "None", MintAddress, TotalAddress:
		return false
	}
	for _, part := range strings.Split(id, ":") {
		if part == "" || strings.HasPrefix(part, "!") || strings.HasPrefix(part, "AllWithout") {
			return false
		}
		switch part {
		case "All", "AllWithMint", "None", MintAddress, TotalAddress:
			return false
		}
	}
	return true
}

func legacyIsUnspendableBurnAddress(toListId string) bool {
	if toListId == "" || strings.ContainsAny(toListId, ":!()") {
		return false
	}
	if toListId != strings.ToLower(toListId) {
		return false
	}
	hrp, bz, err := bech32.DecodeAndConvert(toListId)
	if err != nil || len(bz) != 20 {
		return false
	}
	expectedPrefix := sdk.GetConfig().GetBech32AccountAddrPrefix()
	if expectedPrefix == "" || hrp != expectedPrefix {
		return false
	}
	allZero := true
	for _, b := range bz {
		if b != 0 {
			allZero = false
			break
		}
	}
	if allZero {
		return true
	}
	for i := 0; i < 18; i++ {
		if bz[i] != 0 {
			return false
		}
	}
	return bz[18] == 0xde && bz[19] == 0xad
}

func legacyIsScopedSpecialPathApproval(c *TokenCollection, a *CollectionApproval) bool {
	if c == nil || a == nil || a.ApprovalCriteria == nil || !a.ApprovalCriteria.MustPrioritize {
		return false
	}
	crit := a.ApprovalCriteria
	if crit.AllowBackedMinting && hasValidBackedPath(c) {
		backingAddr := c.Invariants.CosmosCoinBackedPath.Address
		if ValidateAddress(backingAddr, false) == nil && (a.FromListId == backingAddr) != (a.ToListId == backingAddr) {
			return true
		}
	}
	if crit.AllowSpecialWrapping && len(c.CosmosCoinWrapperPaths) > 0 {
		fromIsWrapper := false
		toIsWrapper := false
		for _, p := range c.CosmosCoinWrapperPaths {
			if p == nil || p.Address == "" || ValidateAddress(p.Address, false) != nil {
				continue
			}
			if a.FromListId == p.Address {
				fromIsWrapper = true
			}
			if a.ToListId == p.Address {
				toIsWrapper = true
			}
		}
		if fromIsWrapper != toIsWrapper {
			return true
		}
	}
	return false
}

func TestVerifyStandardsHelpers_DifferentialParity(t *testing.T) {
	rng := rand.New(rand.NewSource(778899))
	addrPool := make([]string, 10)
	for i := range addrPool {
		addrPool[i] = makeDeterministicBech32Addr(uint64(3000 + i))
	}

	var zero20, dead20, nearDead20 [20]byte
	dead20[18], dead20[19] = 0xde, 0xad
	nearDead20[18], nearDead20[19] = 0xde, 0xae
	prefix := sdk.GetConfig().GetBech32AccountAddrPrefix()
	zeroAddr, _ := bech32.ConvertAndEncode(prefix, zero20[:])
	deadAddr, _ := bech32.ConvertAndEncode(prefix, dead20[:])
	nearDeadAddr, _ := bech32.ConvertAndEncode(prefix, nearDead20[:])
	wrongPrefixZero, _ := bech32.ConvertAndEncode("cosmos", zero20[:])
	shortZero, _ := bech32.ConvertAndEncode(prefix, make([]byte, 19))
	longZero, _ := bech32.ConvertAndEncode(prefix, make([]byte, 21))

	atoms := []string{
		"", "Mint", "All", "AllWithMint", "AllWithout", "AllWithoutMint", "None", "Total",
		"!Mint", "!(Mint)", "!All", "!(All)", "!AllWithMint", "!(AllWithMint)",
		"!AllWithout", "!AllWithoutMint", "!(AllWithoutMint)", "!AllWithoutMint)",
		"!None", "!(None)", "!", "!(", "!()", "()", "custom-list", " Mint ",
		zeroAddr, deadAddr, strings.ToUpper(zeroAddr), strings.ToUpper(deadAddr),
		nearDeadAddr, wrongPrefixZero, shortZero, longZero,
		addrPool[0], addrPool[1], strings.ToUpper(addrPool[0]),
	}

	inputs := make([]string, 0, 700)
	inputs = append(inputs, atoms...)
	for i := 0; i < 650; i++ {
		partsCount := rng.Intn(4) + 1
		parts := make([]string, partsCount)
		for j := 0; j < partsCount; j++ {
			switch rng.Intn(7) {
			case 0:
				parts[j] = MintAddress
			case 1, 2:
				parts[j] = addrPool[rng.Intn(len(addrPool))]
			case 3:
				parts[j] = "invalid-addr"
			case 4:
				parts[j] = ""
			case 5:
				parts[j] = "All"
			case 6:
				parts[j] = "AllWithoutMint"
			}
		}
		expr := strings.Join(parts, ":")
		switch rng.Intn(6) {
		case 0:
			// as-is
		case 1:
			expr = "!" + expr
		case 2:
			expr = "!(" + expr + ")"
		case 3:
			expr = "AllWithout" + expr
		case 4:
			expr = "!AllWithout" + expr
		case 5:
			expr = "!(AllWithout" + expr + ")"
		}
		inputs = append(inputs, expr)
	}

	for _, id := range inputs {
		require.Equal(t, legacyListIdIsExactMint(id), listIdIsExactMint(id), "listIdIsExactMint(%q)", id)
		require.Equal(t, legacyListIdMayIncludeMint(id), listIdMayIncludeMint(id), "listIdMayIncludeMint(%q)", id)
		require.Equal(t, legacyIsConcreteAddressListId(id), isConcreteAddressListId(id), "isConcreteAddressListId(%q)", id)
		require.Equal(t, legacyIsUnspendableBurnAddress(id), isUnspendableBurnAddress(id), "isUnspendableBurnAddress(%q)", id)
	}

	// Verify 500 randomized CreditToken + VerifyAllStandards parity trials.
	fullRange := []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(MaxUint64Value)}}
	oneRange := []*UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}
	coin := sdk.NewCoin("ubadge", sdkmath.NewInt(10))

	for trial := 0; trial < 500; trial++ {
		numPaths := rng.Intn(6)
		paths := make([]*CosmosCoinWrapperPath, numPaths)
		for i := 0; i < numPaths; i++ {
			switch rng.Intn(5) {
			case 0:
				paths[i] = nil
			case 1:
				paths[i] = &CosmosCoinWrapperPath{Address: ""}
			case 2:
				paths[i] = &CosmosCoinWrapperPath{Address: "not-a-valid-addr"}
			default:
				paths[i] = &CosmosCoinWrapperPath{Address: addrPool[rng.Intn(len(addrPool))]}
			}
		}

		var inv *CollectionInvariants
		if rng.Intn(2) == 0 {
			inv = &CollectionInvariants{NoCustomOwnershipTimes: rng.Intn(2) == 0}
			if rng.Intn(2) == 0 {
				inv.CosmosCoinBackedPath = &CosmosCoinBackedPath{
					Address: addrPool[rng.Intn(len(addrPool))],
					Conversion: &Conversion{
						SideA: &ConversionSideAWithDenom{Denom: "ubadge", Amount: sdkmath.NewUint(1)},
						SideB: []*Balance{{Amount: sdkmath.NewUint(1), TokenIds: oneRange, OwnershipTimes: fullRange}},
					},
				}
			}
		}

		numApprovals := rng.Intn(12)
		approvals := make([]*CollectionApproval, numApprovals)
		for i := 0; i < numApprovals; i++ {
			from := inputs[rng.Intn(len(atoms))]
			to := inputs[rng.Intn(len(atoms))]
			var crit *ApprovalCriteria
			if rng.Intn(4) != 0 {
				crit = &ApprovalCriteria{
					MustPrioritize:                 rng.Intn(2) == 0,
					AllowSpecialWrapping:           rng.Intn(2) == 0,
					AllowBackedMinting:             rng.Intn(2) == 0,
					OverridesFromOutgoingApprovals: rng.Intn(2) == 0,
				}
				if rng.Intn(3) == 0 {
					crit.CoinTransfers = []*CoinTransfer{{To: addrPool[0], Coins: []*sdk.Coin{&coin}}}
				}
			}
			approvals[i] = &CollectionApproval{
				ApprovalId:        fmt.Sprintf("a%d", i),
				FromListId:        from,
				ToListId:          to,
				InitiatedByListId: "All",
				TransferTimes:     fullRange,
				TokenIds:          oneRange,
				OwnershipTimes:    fullRange,
				ApprovalCriteria:  crit,
			}
		}

		col := &TokenCollection{
			CollectionId:           sdkmath.NewUint(uint64(trial + 1)),
			ValidTokenIds:          oneRange,
			Invariants:             inv,
			CosmosCoinWrapperPaths: paths,
			CollectionApprovals:    approvals,
		}

		// Compare specialPathAddressCache vs legacyIsScopedSpecialPathApproval for every approval.
		var spCache specialPathAddressCache
		for _, a := range approvals {
			require.Equal(t,
				legacyIsScopedSpecialPathApproval(col, a),
				spCache.isScopedSpecialPathApproval(col, a),
				"trial %d approval %s special path mismatch", trial, a.ApprovalId,
			)
		}

		// Compare cached VerifyAllStandards against uncached per-standard VerifyStandard calls.
		var expectedVerified []string
		for _, std := range CanonicalVerifiableStandards {
			if len(VerifyStandard(col, std)) == 0 {
				expectedVerified = append(expectedVerified, std)
			}
		}
		gotVerified := VerifyAllStandards(col)
		require.Equal(t, expectedVerified, gotVerified, "trial %d VerifyAllStandards cache parity", trial)
	}
}

func TestValidateURI_DifferentialParity(t *testing.T) {
	legacyValidateURI := func(uri string) error {
		if uri == "" {
			return nil
		}
		if !reUri.MatchString(uri) {
			return sdkerrors.Wrapf(ErrInvalidURI, "invalid URI: %s", uri)
		}
		return nil
	}

	// Exhaustive test over all 256 byte values in scheme, after ':', and body positions.
	for b := 0; b < 256; b++ {
		c := string([]byte{byte(b)})
		samples := []string{
			c,
			c + ":x",
			"a" + c + ":x",
			"http:" + c,
			"http://" + c,
			"http://a" + c + "b",
		}
		for _, s := range samples {
			assertErrorsExactEqual(t, legacyValidateURI(s), ValidateURI(s), fmt.Sprintf("byte 0x%02x sample %q", b, s))
		}
	}

	explicit := []string{
		"", ":", "a:", ":b", "a:b", "a:/", "a://", "a:///",
		"http://example.com", "ipfs://QmHash", "a:\vb", "a:\u00a0b",
		"a:b c", "a:b\tc", "a:b\nc", "a:b\fc", "a:b\rc",
		"abc_123:xyz", "abc-123:xyz", "a:\xff\xfe", "\xff:abc",
	}
	for _, s := range explicit {
		assertErrorsExactEqual(t, legacyValidateURI(s), ValidateURI(s), fmt.Sprintf("explicit %q", s))
	}

	rng := rand.New(rand.NewSource(90909))
	alphabet := []byte("abcXYZ019_:/- \t\n\f\r\v.?#&=!@")
	for trial := 0; trial < 600; trial++ {
		n := rng.Intn(32)
		buf := make([]byte, n)
		for i := range buf {
			if rng.Intn(10) == 0 {
				buf[i] = byte(rng.Intn(256))
			} else {
				buf[i] = alphabet[rng.Intn(len(alphabet))]
			}
		}
		s := string(buf)
		assertErrorsExactEqual(t, legacyValidateURI(s), ValidateURI(s), fmt.Sprintf("trial %d %q", trial, s))
	}
}

func TestValidateCosmosWrapperPath_DifferentialParity(t *testing.T) {
	legacySymbol := func(symbol string) error {
		if symbol == "" {
			return nil
		}
		if !reCosmosWrapperPath.MatchString(symbol) {
			return sdkerrors.Wrapf(ErrInvalidRequest, "symbol contains invalid characters - only a-zA-Z, _, {, }, and - are allowed: %s", symbol)
		}
		return nil
	}
	legacyDenom := func(denom string) error {
		if denom == "" {
			return sdkerrors.Wrapf(ErrInvalidRequest, "denom cannot be empty")
		}
		if !reCosmosWrapperPath.MatchString(denom) {
			return sdkerrors.Wrapf(ErrInvalidRequest, "denom contains invalid characters - only a-zA-Z, _, {, }, and - are allowed: %s", denom)
		}
		if strings.Count(denom, "{id}") > 1 {
			return sdkerrors.Wrapf(ErrInvalidRequest, "denom may contain the {id} placeholder at most once: %s", denom)
		}
		substituted := strings.ReplaceAll(denom, "{id}", "1")
		if strings.ContainsAny(substituted, "{}") {
			return sdkerrors.Wrapf(ErrInvalidRequest, "denom contains braces other than the {id} placeholder: %s", denom)
		}
		if err := sdk.ValidateDenom("badges:1:" + substituted); err != nil {
			return sdkerrors.Wrapf(ErrInvalidRequest, "denom is not a valid bank denom: %s", denom)
		}
		return nil
	}

	for b := 0; b < 256; b++ {
		s := "ab" + string([]byte{byte(b)}) + "cd"
		assertErrorsExactEqual(t, legacySymbol(s), ValidateCosmosWrapperPathSymbol(s), fmt.Sprintf("symbol byte 0x%02x", b))
		assertErrorsExactEqual(t, legacyDenom(s), ValidateCosmosWrapperPathDenom(s), fmt.Sprintf("denom byte 0x%02x", b))
	}

	rng := rand.New(rand.NewSource(445566))
	chars := "abcXYZ_{}-012 !:"
	for trial := 0; trial < 500; trial++ {
		n := rng.Intn(20)
		buf := make([]byte, n)
		for i := range buf {
			buf[i] = chars[rng.Intn(len(chars))]
		}
		s := string(buf)
		assertErrorsExactEqual(t, legacySymbol(s), ValidateCosmosWrapperPathSymbol(s), fmt.Sprintf("trial %d symbol", trial))
		assertErrorsExactEqual(t, legacyDenom(s), ValidateCosmosWrapperPathDenom(s), fmt.Sprintf("trial %d denom", trial))
	}
}

func legacyValidateTimeRanges(ranges []*UintRange, min, max uint64, fieldName string) error {
	if len(ranges) == 0 {
		return nil
	}
	seenValues := make(map[uint64]bool)
	for i, r := range ranges {
		if r == nil {
			return sdkerrors.Wrapf(ErrInvalidRequest, "%s range at index %d is nil", fieldName, i)
		}
		if r.Start.IsNil() || r.End.IsNil() {
			return sdkerrors.Wrapf(ErrUintUnititialized, "%s range at index %d has nil start or end", fieldName, i)
		}
		if !r.Start.BigInt().IsUint64() {
			return sdkerrors.Wrapf(ErrInvalidRequest, "%s range at index %d has start value that exceeds uint64 range (maximum is %d)", fieldName, i, max)
		}
		if !r.End.BigInt().IsUint64() {
			return sdkerrors.Wrapf(ErrInvalidRequest, "%s range at index %d has end value that exceeds uint64 range (maximum is %d)", fieldName, i, max)
		}
		start := r.Start.Uint64()
		end := r.End.Uint64()
		if start < min {
			return sdkerrors.Wrapf(ErrInvalidRequest, "%s range at index %d has start value %d which is below minimum %d", fieldName, i, start, min)
		}
		if end < min {
			return sdkerrors.Wrapf(ErrInvalidRequest, "%s range at index %d has end value %d which is below minimum %d", fieldName, i, end, min)
		}
		if start > max {
			return sdkerrors.Wrapf(ErrInvalidRequest, "%s range at index %d has start value %d which exceeds maximum %d", fieldName, i, start, max)
		}
		if end > max {
			return sdkerrors.Wrapf(ErrInvalidRequest, "%s range at index %d has end value %d which exceeds maximum %d", fieldName, i, end, max)
		}
		if start > end {
			return sdkerrors.Wrapf(ErrInvalidRequest, "%s range at index %d has start %d greater than end %d (wrapping not allowed, use two separate ranges)", fieldName, i, start, end)
		}
		for val := start; val <= end; val++ {
			if seenValues[val] {
				return sdkerrors.Wrapf(ErrInvalidRequest, "%s range at index %d contains duplicate value %d that was already defined in another range", fieldName, i, val)
			}
			seenValues[val] = true
		}
	}
	return nil
}

func TestValidateAltTimeChecks_DifferentialParity(t *testing.T) {
	rng := rand.New(rand.NewSource(112233))
	overUint64 := sdkmath.NewUintFromBigInt(new(big.Int).Add(new(big.Int).SetUint64(math.MaxUint64), big.NewInt(1)))

	domains := []struct {
		min, max uint64
		name     string
	}{
		{0, 23, "offline hours"},
		{0, 6, "offline days"},
		{1, 12, "offline months"},
		{1, 31, "offline days of month"},
		{1, 53, "offline weeks of year"},
		{0, 63, "bitmask max 63"},
		{0, 100, "map fallback 100"},
	}

	for trial := 0; trial < 600; trial++ {
		dom := domains[trial%len(domains)]
		n := rng.Intn(8)
		ranges := make([]*UintRange, n)
		for i := 0; i < n; i++ {
			switch rng.Intn(20) {
			case 0:
				ranges[i] = nil
			case 1:
				ranges[i] = &UintRange{Start: sdkmath.Uint{}, End: sdkmath.NewUint(dom.min)}
			case 2:
				ranges[i] = &UintRange{Start: overUint64, End: overUint64}
			case 3:
				ranges[i] = &UintRange{Start: sdkmath.NewUint(math.MaxUint64), End: sdkmath.NewUint(math.MaxUint64)}
			default:
				s := uint64(rng.Intn(int(dom.max) + 4))
				e := uint64(rng.Intn(int(dom.max) + 4))
				ranges[i] = &UintRange{Start: sdkmath.NewUint(s), End: sdkmath.NewUint(e)}
			}
		}
		exp := legacyValidateTimeRanges(ranges, dom.min, dom.max, dom.name)
		got := validateTimeRanges(ranges, dom.min, dom.max, dom.name)
		assertErrorsExactEqual(t, exp, got, fmt.Sprintf("trial %d domain %s", trial, dom.name))
	}

	// Boundary checks on ValidateAltTimeChecks timezone offset.
	require.NoError(t, ValidateAltTimeChecks(nil))
	require.NoError(t, ValidateAltTimeChecks(&AltTimeChecks{TimezoneOffsetMinutes: sdkmath.ZeroUint()}))
	require.NoError(t, ValidateAltTimeChecks(&AltTimeChecks{TimezoneOffsetMinutes: sdkmath.NewUint(MaxTimezoneOffsetMinutes)}))
	require.Error(t, ValidateAltTimeChecks(&AltTimeChecks{TimezoneOffsetMinutes: sdkmath.NewUint(MaxTimezoneOffsetMinutes + 1)}))
	require.Error(t, ValidateAltTimeChecks(&AltTimeChecks{TimezoneOffsetMinutes: sdkmath.NewUint(math.MaxUint64)}))
	require.Error(t, ValidateAltTimeChecks(&AltTimeChecks{TimezoneOffsetMinutes: overUint64}))
}

func TestFindDuplicateAddress_DifferentialParity(t *testing.T) {
	rng := rand.New(rand.NewSource(654321))
	addrPool := make([]string, 30)
	for i := range addrPool {
		addrPool[i] = makeDeterministicBech32Addr(uint64(8000 + i))
	}

	for trial := 0; trial < 500; trial++ {
		n := rng.Intn(40)
		arr := make([]string, n)
		for i := 0; i < n; i++ {
			arr[i] = addrPool[rng.Intn(len(addrPool))]
		}
		hasDup := duplicateInStringArray(arr)
		dup, idx1, idx2 := findDuplicateInStringArray(arr)
		require.Equal(t, hasDup, idx1 >= 0, "trial %d duplicate bool mismatch", trial)
		if hasDup {
			require.Greater(t, idx2, idx1)
			require.Equal(t, dup, arr[idx1])
			require.Equal(t, dup, arr[idx2])
		} else {
			require.Equal(t, "", dup)
			require.Equal(t, -1, idx1)
			require.Equal(t, -1, idx2)
		}
	}

	// Verify ValidateAddressList and ValidateAddressListInput exact error strings on duplicates.
	dupList := &AddressList{
		ListId:    "my-list",
		Addresses: []string{addrPool[0], addrPool[1], addrPool[0]},
	}
	err := ValidateAddressList(dupList)
	require.Error(t, err)
	require.True(t, reflect.TypeOf(err) != nil)
	require.Contains(t, err.Error(), fmt.Sprintf("duplicate address '%s' found at indices 0 and 2", addrPool[0]))

	dupInput := &AddressListInput{
		ListId:    "my-list",
		Addresses: []string{addrPool[2], addrPool[3], addrPool[2]},
	}
	err = ValidateAddressListInput(dupInput)
	require.Error(t, err)
	require.Contains(t, err.Error(), fmt.Sprintf("duplicate address '%s' found at indices 0 and 2", addrPool[2]))
}
