package keeper

import (
	"fmt"
	"math"
	"math/rand"
	"testing"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
)

// =============================================================================
// Benchmarks
// =============================================================================

func makePermissionDetailsFixture(n int, seed int64) []*types.UniversalPermissionDetails {
	rng := rand.New(rand.NewSource(seed))
	out := make([]*types.UniversalPermissionDetails, n)
	for i := 0; i < n; i++ {
		// Mix unique starts and repeated ties to stress tie-reversal behavior
		start := uint64(rng.Intn(n/4 + 1))
		out[i] = &types.UniversalPermissionDetails{
			TokenId:        &types.UintRange{Start: sdkmath.NewUint(start), End: sdkmath.NewUint(start + 5)},
			ArbitraryValue: i,
		}
	}
	return out
}

func legacySortPermissionDetailsByTokenIDStart(handled []*types.UniversalPermissionDetails) []*types.UniversalPermissionDetails {
	returnArr := []*types.UniversalPermissionDetails{}
	for _, handledItem := range handled {
		idxToInsert := 0
		for idxToInsert < len(returnArr) && handledItem.TokenId.Start.GT(returnArr[idxToInsert].TokenId.Start) {
			idxToInsert++
		}
		returnArr = append(returnArr, nil)
		copy(returnArr[idxToInsert+1:], returnArr[idxToInsert:])
		returnArr[idxToInsert] = handledItem
	}
	return returnArr
}

func BenchmarkSortPermissionDetails_2000(b *testing.B) {
	items := makePermissionDetailsFixture(2000, 12345)
	b.Run("LegacyInsertionSort", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = legacySortPermissionDetailsByTokenIDStart(items)
		}
	})
	b.Run("OptimizedStableSort", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = sortPermissionDetailsByTokenIDStart(items)
		}
	})
}

func BenchmarkExecuteCoinTransfers_AllowedDenoms1000x200(b *testing.B) {
	var k Keeper
	ctx := sdk.Context{}

	allowedDenoms := make([]string, 1000)
	for i := 0; i < 1000; i++ {
		allowedDenoms[i] = fmt.Sprintf("udenom%04d", i)
	}
	// Trigger rejection on the very last coin so the full denom check runs without needing bank/store
	coins := make([]*sdk.Coin, 200)
	for i := 0; i < 199; i++ {
		c := sdk.NewCoin(allowedDenoms[len(allowedDenoms)-1-(i%10)], sdkmath.NewInt(1))
		coins[i] = &c
	}
	lastCoin := sdk.NewCoin("udisallowed", sdkmath.NewInt(1))
	coins[199] = &lastCoin

	coinTransfers := []*types.CoinTransfer{{To: "bb1test", Coins: coins}}
	meta := TransferMetadata{InitiatedBy: "bb1init", ApproverAddress: "bb1approver", ApprovalLevel: "outgoing"}
	settings := &types.UserApprovalSettings{AllowedDenoms: allowedDenoms}
	used := []CoinTransfers{}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := k.ExecuteCoinTransfers(ctx, coinTransfers, meta, &used, nil, settings)
		if err == nil {
			b.Fatal("expected disallowed denom error")
		}
	}
}

func BenchmarkGetLeafIndex_Depth20(b *testing.B) {
	aunts := make([]*types.MerklePathItem, 20)
	for i := range aunts {
		aunts[i] = &types.MerklePathItem{
			Aunt:    "0000000000000000000000000000000000000000000000000000000000000000",
			OnRight: i%2 == 0,
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = GetLeafIndex(aunts)
	}
}

func BenchmarkHandleMerkleChallenges_10x50Proofs(b *testing.B) {
	var k Keeper
	// 10 challenges, 50 proofs each, depth 20, failing on root check after computing leafIndex & leftmostLeafIndex
	challenges := make([]*types.MerkleChallenge, 10)
	for i := range challenges {
		challenges[i] = &types.MerkleChallenge{
			Root:                    "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff",
			ExpectedProofLength:     sdkmath.NewUint(20),
			ChallengeTrackerId:      fmt.Sprintf("ch-%d", i),
			UseCreatorAddressAsLeaf: true,
			MaxUsesPerLeaf:          sdkmath.NewUint(1),
		}
	}
	aunts := make([]*types.MerklePathItem, 20)
	for i := range aunts {
		aunts[i] = &types.MerklePathItem{
			Aunt:    "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			OnRight: i%2 == 0,
		}
	}
	proofs := make([]*types.MerkleProof, 50)
	for i := range proofs {
		proofs[i] = &types.MerkleProof{Leaf: "leaf", Aunts: aunts}
	}
	transfer := &types.Transfer{MerkleProofs: proofs}
	approval := &types.CollectionApproval{
		ApprovalId:       "app-1",
		ApprovalCriteria: &types.ApprovalCriteria{MerkleChallenges: challenges},
	}
	meta := TransferMetadata{InitiatedBy: "bb1creator", ApprovalLevel: "collection"}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ctx := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
		_, _, _ = k.HandleMerkleChallenges(ctx, sdkmath.NewUint(1), transfer, approval, meta, true)
	}
}

// =============================================================================
// Verbatim Legacy Reference Copies & Gas Parity Differential Tests
// =============================================================================

func legacyGetLeafIndex(aunts []*types.MerklePathItem) sdkmath.Uint {
	leafIndex := sdkmath.NewUint(1)
	for i := len(aunts) - 1; i >= 0; i-- {
		aunt := aunts[i]
		if aunt == nil {
			continue
		}
		if aunt.OnRight {
			leafIndex = leafIndex.Mul(sdkmath.NewUint(2))
		} else {
			leafIndex = leafIndex.Mul(sdkmath.NewUint(2)).Add(sdkmath.NewUint(1))
		}
	}
	return leafIndex
}

func legacyCheckAllowedDenoms(coinTransfers []*types.CoinTransfer, allowedDenoms []string) (string, error) {
	if len(allowedDenoms) > 0 {
		for _, ct := range coinTransfers {
			for _, coin := range ct.Coins {
				allowed := false
				for _, denom := range allowedDenoms {
					if coin.Denom == denom {
						allowed = true
						break
					}
				}
				if !allowed {
					detErrMsg := fmt.Sprintf("denom %s is not allowed by collection approval settings (allowed: %v)", coin.Denom, allowedDenoms)
					return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
				}
			}
		}
	}
	return "", nil
}

func legacyGetFirstMatchOnlyWithApprovalCriteria(ctx sdk.Context, permissions []*types.UniversalPermission) ([]*types.UniversalPermissionDetails, error) {
	handled := []*types.UniversalPermissionDetails{}
	for _, permission := range permissions {
		tokenIds := types.GetUintRangesWithOptions(permission.TokenIds, permission.UsesTokenIds)
		timelineTimes := types.GetUintRangesWithOptions(permission.TimelineTimes, permission.UsesTimelineTimes)
		transferTimes := types.GetUintRangesWithOptions(permission.TransferTimes, permission.UsesTransferTimes)
		ownershipTimes := types.GetUintRangesWithOptions(permission.OwnershipTimes, permission.UsesOwnershipTimes)
		permanentlyPermittedTimes := types.GetUintRangesWithOptions(permission.PermanentlyPermittedTimes, true)
		permanentlyForbiddenTimes := types.GetUintRangesWithOptions(permission.PermanentlyForbiddenTimes, true)

		toList := types.GetListWithOptions(permission.ToList, permission.UsesToList)
		fromList := types.GetListWithOptions(permission.FromList, permission.UsesFromList)
		initiatedByList := types.GetListWithOptions(permission.InitiatedByList, permission.UsesInitiatedByList)
		approvalIdList := types.GetListWithOptions(permission.ApprovalIdList, permission.UsesApprovalId)

		for _, tokenId := range tokenIds {
			for _, timelineTime := range timelineTimes {
				for _, transferTime := range transferTimes {
					for _, ownershipTime := range ownershipTimes {
						approval := permission.ArbitraryValue.(*types.CollectionApproval)
						arbValue := []*ApprovalCriteriaWithIsApproved{
							{
								ApprovalCriteria: approval.ApprovalCriteria,
								Uri:              approval.Uri,
								CustomData:       approval.CustomData,
							},
						}

						brokenDown := []*types.UniversalPermissionDetails{
							{
								TokenId:         tokenId,
								TimelineTime:    timelineTime,
								TransferTime:    transferTime,
								OwnershipTime:   ownershipTime,
								ToList:          toList,
								FromList:        fromList,
								InitiatedByList: initiatedByList,
								ApprovalIdList:  approvalIdList,
								ArbitraryValue:  arbValue,
							},
						}

						overlaps, inBrokenDownButNotHandled, inHandledButNotBrokenDown := types.GetOverlapsAndNonOverlaps(ctx, brokenDown, handled)
						handled = []*types.UniversalPermissionDetails{}
						handled = append(handled, inHandledButNotBrokenDown...)
						handled = append(handled, inBrokenDownButNotHandled...)

						for _, overlap := range overlaps {
							secondCriteria, ok := overlap.SecondDetails.ArbitraryValue.([]*ApprovalCriteriaWithIsApproved)
							if !ok {
								return nil, sdkerrors.Wrapf(types.ErrInvalidArbitraryValueType, "expected []*ApprovalCriteriaWithIsApproved for SecondDetails, got %T", overlap.SecondDetails.ArbitraryValue)
							}
							firstCriteria, ok := overlap.FirstDetails.ArbitraryValue.([]*ApprovalCriteriaWithIsApproved)
							if !ok {
								return nil, sdkerrors.Wrapf(types.ErrInvalidArbitraryValueType, "expected []*ApprovalCriteriaWithIsApproved for FirstDetails, got %T", overlap.FirstDetails.ArbitraryValue)
							}
							mergedApprovalCriteria := secondCriteria
							mergedApprovalCriteria = append(mergedApprovalCriteria, firstCriteria...)

							handled = append(handled, &types.UniversalPermissionDetails{
								TimelineTime:              overlap.Overlap.TimelineTime,
								TokenId:                   overlap.Overlap.TokenId,
								TransferTime:              overlap.Overlap.TransferTime,
								OwnershipTime:             overlap.Overlap.OwnershipTime,
								ToList:                    overlap.Overlap.ToList,
								FromList:                  overlap.Overlap.FromList,
								InitiatedByList:           overlap.Overlap.InitiatedByList,
								ApprovalIdList:            overlap.Overlap.ApprovalIdList,
								PermanentlyPermittedTimes: permanentlyPermittedTimes,
								PermanentlyForbiddenTimes: permanentlyForbiddenTimes,
								ArbitraryValue:            mergedApprovalCriteria,
							})
						}
					}
				}
			}
		}
	}

	return legacySortPermissionDetailsByTokenIDStart(handled), nil
}

func TestGetFirstMatchOnlyWithApprovalCriteria_GasAndOutputParity(t *testing.T) {
	rng := rand.New(rand.NewSource(20260414))

	// Empty input nil-vs-empty parity
	ctxOptEmpty := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
	ctxLegEmpty := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
	gotEmpty, err1 := GetFirstMatchOnlyWithApprovalCriteria(ctxOptEmpty, nil)
	wantEmpty, err2 := legacyGetFirstMatchOnlyWithApprovalCriteria(ctxLegEmpty, nil)
	require.NoError(t, err1)
	require.NoError(t, err2)
	require.Equal(t, wantEmpty, gotEmpty)
	require.Equal(t, wantEmpty == nil, gotEmpty == nil)
	require.Equal(t, ctxLegEmpty.GasMeter().GasConsumed(), ctxOptEmpty.GasMeter().GasConsumed())

	// 500 seeded randomized trials with exact GasConsumed and output parity
	for trial := 0; trial < 500; trial++ {
		nPerms := 1 + rng.Intn(6)
		perms := make([]*types.UniversalPermission, nPerms)
		for i := 0; i < nPerms; i++ {
			k := 1 + rng.Intn(3)
			tids := make([]*types.UintRange, k)
			for j := 0; j < k; j++ {
				s := uint64(1 + rng.Intn(20))
				e := s + uint64(rng.Intn(5))
				tids[j] = &types.UintRange{Start: sdkmath.NewUint(s), End: sdkmath.NewUint(e)}
			}
			perms[i] = &types.UniversalPermission{
				TokenIds:     tids,
				UsesTokenIds: true,
				ArbitraryValue: &types.CollectionApproval{
					ApprovalId: fmt.Sprintf("a-%d", i),
					Uri:        fmt.Sprintf("https://example.com/%d", i),
					CustomData: fmt.Sprintf("cd-%d", i),
				},
			}
		}

		ctxOpt := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
		ctxLeg := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())

		got, gotErr := GetFirstMatchOnlyWithApprovalCriteria(ctxOpt, perms)
		want, wantErr := legacyGetFirstMatchOnlyWithApprovalCriteria(ctxLeg, perms)
		require.Equal(t, wantErr, gotErr, "trial %d", trial)
		require.Equal(t, want, got, "trial %d", trial)
		require.Equal(t, ctxLeg.GasMeter().GasConsumed(), ctxOpt.GasMeter().GasConsumed(), "trial %d gas mismatch", trial)
	}
}

func TestExecuteCoinTransfers_AllowedDenoms_GasAndErrorParity(t *testing.T) {
	var k Keeper
	rng := rand.New(rand.NewSource(20260415))

	for trial := 0; trial < 500; trial++ {
		nAllowed := rng.Intn(25)
		allowed := make([]string, nAllowed)
		for i := 0; i < nAllowed; i++ {
			allowed[i] = fmt.Sprintf("udenom%d", i)
		}
		if nAllowed > 2 && rng.Intn(3) == 0 {
			// Inject duplicates in allowedDenoms
			allowed[nAllowed-1] = allowed[0]
		}

		nTransfers := 1 + rng.Intn(4)
		cts := make([]*types.CoinTransfer, nTransfers)
		for i := 0; i < nTransfers; i++ {
			nCoins := 1 + rng.Intn(5)
			coins := make([]*sdk.Coin, nCoins)
			for j := 0; j < nCoins; j++ {
				denom := fmt.Sprintf("udenom%d", rng.Intn(nAllowed+4))
				c := sdk.NewCoin(denom, sdkmath.NewInt(1+int64(rng.Intn(100))))
				coins[j] = &c
			}
			cts[i] = &types.CoinTransfer{To: "bb1dest", Coins: coins}
		}

		level := "outgoing"
		if trial%2 == 0 {
			level = "incoming"
		}
		meta := TransferMetadata{InitiatedBy: "bb1init", ApproverAddress: "bb1approver", ApprovalLevel: level}
		settings := &types.UserApprovalSettings{AllowedDenoms: allowed}
		used := []CoinTransfers{}

		ctxOpt := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
		gotMsg, gotErr := k.ExecuteCoinTransfers(ctxOpt, cts, meta, &used, nil, settings)
		wantMsg, wantErr := legacyCheckAllowedDenoms(cts, allowed)

		// All allowed -> ExecuteCoinTransfers proceeds past denom check and fails on collection == nil
		if wantErr == nil {
			require.Equal(t, "collection is nil", gotMsg, "trial %d", trial)
			require.Error(t, gotErr, "trial %d", trial)
		} else {
			require.Equal(t, wantMsg, gotMsg, "trial %d", trial)
			require.Equal(t, wantErr.Error(), gotErr.Error(), "trial %d", trial)
		}
		require.Equal(t, uint64(0), ctxOpt.GasMeter().GasConsumed(), "trial %d gas must remain 0", trial)
	}
}

func TestGetLeafIndex_DifferentialParity_500TrialsAndBoundaries(t *testing.T) {
	// Explicit boundaries: empty, nil aunt, depth 1, 20, 62, 63, 70 (beyond uint64!)
	for _, depth := range []int{0, 1, 2, 20, 61, 62, 63, 64, 70} {
		aunts := make([]*types.MerklePathItem, depth)
		for i := range aunts {
			aunts[i] = &types.MerklePathItem{OnRight: i%3 == 0}
		}
		require.Equal(t, legacyGetLeafIndex(aunts), GetLeafIndex(aunts), "depth %d", depth)
	}
	// With nil entries
	require.Equal(t,
		legacyGetLeafIndex([]*types.MerklePathItem{nil, {OnRight: true}, nil, {OnRight: false}}),
		GetLeafIndex([]*types.MerklePathItem{nil, {OnRight: true}, nil, {OnRight: false}}),
	)

	rng := rand.New(rand.NewSource(20260416))
	for trial := 0; trial < 500; trial++ {
		depth := rng.Intn(75)
		aunts := make([]*types.MerklePathItem, depth)
		for i := 0; i < depth; i++ {
			if rng.Intn(15) == 0 {
				aunts[i] = nil
			} else {
				aunts[i] = &types.MerklePathItem{OnRight: rng.Intn(2) == 0}
			}
		}
		require.Equal(t, legacyGetLeafIndex(aunts), GetLeafIndex(aunts), "trial %d", trial)
	}
}

func TestSortPermissionDetailsByTokenIDStart_DifferentialParity_500Trials(t *testing.T) {
	// Boundary: nil, empty, single, all-equal ties, MaxUint64
	for _, tc := range []struct {
		name string
		in   []*types.UniversalPermissionDetails
	}{
		{"nil", nil},
		{"empty", []*types.UniversalPermissionDetails{}},
		{"single", []*types.UniversalPermissionDetails{{TokenId: &types.UintRange{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}, ArbitraryValue: 0}}},
		{"all_ties", []*types.UniversalPermissionDetails{
			{TokenId: &types.UintRange{Start: sdkmath.NewUint(5), End: sdkmath.NewUint(5)}, ArbitraryValue: "first"},
			{TokenId: &types.UintRange{Start: sdkmath.NewUint(5), End: sdkmath.NewUint(5)}, ArbitraryValue: "second"},
			{TokenId: &types.UintRange{Start: sdkmath.NewUint(5), End: sdkmath.NewUint(5)}, ArbitraryValue: "third"},
		}},
		{"zero_and_maxuint64", []*types.UniversalPermissionDetails{
			{TokenId: &types.UintRange{Start: sdkmath.NewUint(math.MaxUint64), End: sdkmath.NewUint(math.MaxUint64)}, ArbitraryValue: 1},
			{TokenId: &types.UintRange{Start: sdkmath.NewUint(0), End: sdkmath.NewUint(0)}, ArbitraryValue: 2},
			{TokenId: &types.UintRange{Start: sdkmath.NewUint(math.MaxUint64), End: sdkmath.NewUint(math.MaxUint64)}, ArbitraryValue: 3},
			{TokenId: &types.UintRange{Start: sdkmath.NewUint(0), End: sdkmath.NewUint(0)}, ArbitraryValue: 4},
		}},
	} {
		got := sortPermissionDetailsByTokenIDStart(tc.in)
		want := legacySortPermissionDetailsByTokenIDStart(tc.in)
		require.Equal(t, want, got, tc.name)
		require.Equal(t, want == nil, got == nil, tc.name)
	}

	rng := rand.New(rand.NewSource(20260418))
	for trial := 0; trial < 500; trial++ {
		n := rng.Intn(60)
		items := make([]*types.UniversalPermissionDetails, n)
		maxKey := 1 + rng.Intn(12)
		for i := 0; i < n; i++ {
			s := uint64(rng.Intn(maxKey))
			items[i] = &types.UniversalPermissionDetails{
				TokenId:        &types.UintRange{Start: sdkmath.NewUint(s), End: sdkmath.NewUint(s)},
				ArbitraryValue: i,
			}
		}
		got := sortPermissionDetailsByTokenIDStart(items)
		want := legacySortPermissionDetailsByTokenIDStart(items)
		require.Equal(t, want, got, "trial %d", trial)
	}
}

func TestHandleMerkleChallenges_GasAndResultParity(t *testing.T) {
	var k Keeper
	aunts := make([]*types.MerklePathItem, 20)
	for i := range aunts {
		aunts[i] = &types.MerklePathItem{
			Aunt:    "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			OnRight: i%2 == 0,
		}
	}
	proofs := make([]*types.MerkleProof, 5)
	for i := range proofs {
		proofs[i] = &types.MerkleProof{Leaf: fmt.Sprintf("leaf-%d", i), Aunts: aunts}
	}
	challenges := []*types.MerkleChallenge{
		{
			Root:                    "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff",
			ExpectedProofLength:     sdkmath.NewUint(20),
			ChallengeTrackerId:      "c1",
			UseCreatorAddressAsLeaf: true,
			MaxUsesPerLeaf:          sdkmath.NewUint(1),
		},
	}
	transfer := &types.Transfer{MerkleProofs: proofs}
	approval := &types.CollectionApproval{
		ApprovalId:       "app-1",
		ApprovalCriteria: &types.ApprovalCriteria{MerkleChallenges: challenges},
	}
	meta := TransferMetadata{InitiatedBy: "bb1creator", ApprovalLevel: "collection"}

	// Exact GasConsumed check: 5 proofs * (MerklePathBaseGas + 20 * MerklePathStepGas)
	expectedGas := uint64(len(proofs)) * (types.MerklePathBaseGas + uint64(len(aunts))*types.MerklePathStepGas)
	ctx := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
	detErr, numInc, err := k.HandleMerkleChallenges(ctx, sdkmath.NewUint(1), transfer, approval, meta, true)
	require.Error(t, err)
	require.Equal(t, "does not satisfy whitelist - ", detErr)
	require.True(t, numInc.IsZero())
	require.Equal(t, expectedGas, ctx.GasMeter().GasConsumed(), "HandleMerkleChallenges gas meter must match exact path metering")

	// Oversized proof error must still trigger after challenge[0] nil/root/expectedProofLength checks
	badProofs := []*types.MerkleProof{{Leaf: "x", Aunts: make([]*types.MerklePathItem, MaxMerkleProofLength+1)}}
	ctxBad := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
	_, _, err = k.HandleMerkleChallenges(ctxBad, sdkmath.NewUint(1), &types.Transfer{MerkleProofs: badProofs}, approval, meta, true)
	require.Error(t, err)
	require.Equal(t, uint64(0), ctxBad.GasMeter().GasConsumed())
}
