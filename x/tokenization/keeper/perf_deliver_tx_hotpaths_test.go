package keeper_test

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	keepertest "github.com/bitbadges/bitbadgeschain/x/tokenization/testutil/keeper"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/bech32"
	"github.com/stretchr/testify/require"
)

// =============================================================================
// Verbatim Pre-Optimization References
// =============================================================================

func refCheckAddresses(k *keeper.Keeper, ctx sdk.Context, addressListId string, addressToCheck string) (bool, error) {
	addressList, err := k.GetAddressListById(ctx, addressListId)
	if err != nil {
		return false, err
	}
	found := false
	for _, address := range addressList.Addresses {
		if address == addressToCheck {
			found = true
			break
		}
	}
	if !addressList.Whitelist {
		found = !found
	}
	return found, nil
}

func refConstructBalanceKey(address string, id sdkmath.Uint) string {
	return strings.Join([]string{id.String(), address}, keeper.BalanceKeyDelimiter)
}

func refConstructApprovalVersionKey(collectionId sdkmath.Uint, approvalLevel, approverAddress, approvalId string) string {
	return strings.Join([]string{collectionId.String(), approvalLevel, approverAddress, approvalId}, keeper.BalanceKeyDelimiter)
}

func refConstructV2TrackerKey(collectionID sdkmath.Uint, fields ...string) string {
	encoded := make([]byte, 0)
	for _, field := range fields {
		encoded = binary.AppendUvarint(encoded, uint64(len(field)))
		encoded = append(encoded, field...)
	}
	return collectionID.String() + "-v2-" + hex.EncodeToString(encoded)
}

func refAppendSelfInitiatedOutgoingApproval(currApprovals []*types.UserOutgoingApproval, userAddress string) []*types.UserOutgoingApproval {
	return append([]*types.UserOutgoingApproval{
		{
			ToListId:          "AllWithMint",
			InitiatedByListId: userAddress,
			TransferTimes: []*types.UintRange{
				{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(uint64(math.MaxUint64))},
			},
			OwnershipTimes: []*types.UintRange{
				{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(uint64(math.MaxUint64))},
			},
			TokenIds: []*types.UintRange{
				{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)},
			},
			ApprovalId: "self-initiated-outgoing",
			Version:    sdkmath.NewUint(0),
		},
	}, currApprovals...)
}

func makeKeeperTestAddr(t testing.TB, seed byte) string {
	t.Helper()
	raw := make([]byte, 20)
	for i := range raw {
		raw[i] = seed + byte(i*13+1)
	}
	s, err := bech32.ConvertAndEncode(sdk.GetConfig().GetBech32AccountAddrPrefix(), raw)
	require.NoError(t, err)
	return s
}

func runKeeperWithFiniteGas(baseCtx sdk.Context, limit uint64, fn func(sdk.Context)) (panicked bool, desc string) {
	ctx := baseCtx.WithGasMeter(storetypes.NewGasMeter(limit))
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

// =============================================================================
// Differential, Gas-Meter, Stride-1 OOG & Slab Isolation Tests
// =============================================================================

func TestCheckAddressesDifferentialAndGasParity(t *testing.T) {
	k, ctx := keepertest.TokenizationKeeper(t)
	addr1 := makeKeeperTestAddr(t, 1)
	addr2 := makeKeeperTestAddr(t, 2)
	addr3 := makeKeeperTestAddr(t, 3)

	// Store custom whitelist and blacklist in KVStore so both fast-path and KVStore-fallback paths are tested.
	require.NoError(t, k.SetAddressListInStore(ctx, types.AddressList{
		ListId:    "customwl",
		Addresses: []string{addr1, addr2},
		Whitelist: true,
	}))
	require.NoError(t, k.SetAddressListInStore(ctx, types.AddressList{
		ListId:    "custombl",
		Addresses: []string{addr2},
		Whitelist: false,
	}))

	listIDs := []string{
		"All", "AllWithMint", "None", "Mint", "AllWithoutMint",
		"!All", "!(All)", "!AllWithMint", "!(AllWithMint)",
		"!None", "!(None)", "!Mint", "!(Mint)",
		"!AllWithoutMint", "!(AllWithoutMint)",
		addr1, "!" + addr1, "!(" + addr1 + ")",
		addr1 + ":" + addr2, "!" + addr1 + ":" + addr2,
		"AllWithout" + addr1, "AllWithout" + addr1 + ":" + addr2,
		"!AllWithout" + addr1 + ":" + addr2,
		"AllWithout", "", addr1 + ":", addr1 + ":invalid",
		"customwl", "!customwl", "!(customwl)",
		"custombl", "!custombl", "!(custombl)",
		"nonexistentlist", "!nonexistentlist",
	}
	targets := []string{addr1, addr2, addr3, types.MintAddress}

	for _, listID := range listIDs {
		for _, target := range targets {
			refCtx := ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
			optCtx := ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())

			wantFound, wantErr := refCheckAddresses(k, refCtx, listID, target)
			gotFound, gotErr := k.CheckAddresses(optCtx, listID, target)

			require.Equal(t, wantFound, gotFound, "listID=%q target=%q", listID, target)
			if wantErr == nil {
				require.NoError(t, gotErr, "listID=%q target=%q", listID, target)
			} else {
				require.Error(t, gotErr, "listID=%q target=%q", listID, target)
				require.Equal(t, wantErr.Error(), gotErr.Error(), "listID=%q target=%q", listID, target)
			}
			require.Equal(t, refCtx.GasMeter().GasConsumed(), optCtx.GasMeter().GasConsumed(),
				"gas mismatch for listID=%q target=%q", listID, target)

			// Stride-1 finite-GasMeter OOG parity on KVStore-backed cases.
			totalGas := refCtx.GasMeter().GasConsumed()
			if totalGas > 0 && target == addr1 {
				for limit := uint64(0); limit <= totalGas+50; limit++ {
					pRef, dRef := runKeeperWithFiniteGas(ctx, limit, func(c sdk.Context) {
						_, _ = refCheckAddresses(k, c, listID, target)
					})
					pOpt, dOpt := runKeeperWithFiniteGas(ctx, limit, func(c sdk.Context) {
						_, _ = k.CheckAddresses(c, listID, target)
					})
					require.Equal(t, pRef, pOpt, "listID=%q limit=%d", listID, limit)
					require.Equal(t, dRef, dOpt, "listID=%q limit=%d", listID, limit)
				}
			}
		}
	}
}

func TestTransfersExpandersSlabAppendIsolation(t *testing.T) {
	addr := makeKeeperTestAddr(t, 5)
	existing := []*types.UserOutgoingApproval{{ApprovalId: "existing"}}

	out := keeper.AppendSelfInitiatedOutgoingApproval(existing, addr)
	ref := refAppendSelfInitiatedOutgoingApproval(existing, addr)
	require.Equal(t, ref, out)

	// Full-slice-expression isolation test: appending to TransferTimes must NOT overwrite OwnershipTimes or TokenIds.
	extra := &types.UintRange{Start: sdkmath.NewUint(99), End: sdkmath.NewUint(100)}
	out[0].TransferTimes = append(out[0].TransferTimes, extra)
	require.Len(t, out[0].OwnershipTimes, 1)
	require.True(t, out[0].OwnershipTimes[0].Start.Equal(sdkmath.NewUint(1)))
	require.True(t, out[0].OwnershipTimes[0].End.Equal(sdkmath.NewUint(math.MaxUint64)))
	require.Len(t, out[0].TokenIds, 1)
	require.True(t, out[0].TokenIds[0].Start.Equal(sdkmath.NewUint(1)))
	require.True(t, out[0].TokenIds[0].End.Equal(sdkmath.NewUint(math.MaxUint64)))

	// Same isolation check for AppendAllIncomingApproval and AppendSelfInitiatedIncomingApproval.
	in1 := keeper.AppendAllIncomingApproval(nil)
	in1[0].TransferTimes = append(in1[0].TransferTimes, extra)
	require.True(t, in1[0].OwnershipTimes[0].Start.Equal(sdkmath.NewUint(1)))
	require.True(t, in1[0].TokenIds[0].Start.Equal(sdkmath.NewUint(1)))

	in2 := keeper.AppendSelfInitiatedIncomingApproval(nil, addr)
	in2[0].OwnershipTimes = append(in2[0].OwnershipTimes, extra)
	require.True(t, in2[0].TokenIds[0].Start.Equal(sdkmath.NewUint(1)))
}

func TestKeysEncodingDifferentialParity(t *testing.T) {
	addr := makeKeeperTestAddr(t, 9)
	ids := []sdkmath.Uint{
		sdkmath.NewUint(1),
		sdkmath.NewUint(42),
		sdkmath.NewUint(math.MaxUint64),
		sdkmath.NewUint(math.MaxUint64).AddUint64(1),
	}

	for _, id := range ids {
		require.Equal(t, refConstructBalanceKey(addr, id), keeper.ConstructBalanceKey(addr, id))
		require.Equal(t,
			refConstructApprovalVersionKey(id, "collection", addr, "app-1"),
			keeper.ConstructApprovalVersionKey(id, "collection", addr, "app-1"),
		)
		require.Equal(t,
			refConstructV2TrackerKey(id, addr, "app-1", "tracker-1", "collection", "overall", ""),
			keeper.ConstructApprovalTrackerKey(id, addr, "app-1", "tracker-1", "collection", "overall", ""),
		)
		require.Equal(t,
			refConstructV2TrackerKey(id, addr, "collection", "app-1", "ch-1", "7"),
			keeper.ConstructUsedClaimChallengeKey(id, addr, "collection", "app-1", "ch-1", sdkmath.NewUint(7)),
		)
	}

	// Valid and invalid GetDetailsFromBalanceKey cases.
	_, err := keeper.GetDetailsFromBalanceKey("42-" + addr)
	require.NoError(t, err)
	for _, bad := range []string{"", "nodash", "-addr", "0-" + addr, "abc-" + addr, "1-", "1-a-b"} {
		_, err := keeper.GetDetailsFromBalanceKey(bad)
		require.Error(t, err, "expected error for %q", bad)
	}
}

func TestCheckMerklePathParity(t *testing.T) {
	_, ctx := keepertest.TokenizationKeeper(t)

	// Build a valid depth-4 Merkle path.
	leaf := "secret-leaf-value"
	curr := sha256.Sum256([]byte(leaf))
	aunts := make([]*types.MerklePathItem, 4)
	for i := 0; i < 4; i++ {
		sibling := sha256.Sum256([]byte(fmt.Sprintf("sibling-%d", i)))
		onRight := i%2 == 0
		var combined [64]byte
		if onRight {
			copy(combined[:32], curr[:])
			copy(combined[32:], sibling[:])
		} else {
			copy(combined[:32], sibling[:])
			copy(combined[32:], curr[:])
		}
		curr = sha256.Sum256(combined[:])
		aunts[i] = &types.MerklePathItem{
			Aunt:    hex.EncodeToString(sibling[:]),
			OnRight: onRight,
		}
	}
	root := hex.EncodeToString(curr[:])

	validCtx := ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
	require.NoError(t, keeper.CheckMerklePath(validCtx, leaf, root, aunts))
	require.Equal(t, types.MerklePathBaseGas+4*types.MerklePathStepGas, validCtx.GasMeter().GasConsumed())

	err := keeper.CheckMerklePath(ctx, leaf, strings.Repeat("0", 64), aunts)
	require.Error(t, err)
	require.Contains(t, err.Error(), root)
}

func TestDeductAndGetUserApprovals_CheckerParityAndStride1OOG(t *testing.T) {
	k, ctx := keepertest.TokenizationKeeper(t)
	ctx = ctx.WithBlockTime(time.UnixMilli(5000))

	from := makeKeeperTestAddr(t, 10)
	to := makeKeeperTestAddr(t, 11)
	other := makeKeeperTestAddr(t, 12)
	fullRange := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}

	// Build collection with 15 non-matching approvals + 1 matching approval with criteria.
	approvals := make([]*types.CollectionApproval, 0, 16)
	for i := 0; i < 15; i++ {
		approvals = append(approvals, &types.CollectionApproval{
			FromListId:        other,
			ToListId:          "All",
			InitiatedByListId: "All",
			TransferTimes:     fullRange,
			TokenIds:          []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
			OwnershipTimes:    fullRange,
			ApprovalId:        fmt.Sprintf("miss-%d", i),
			ApprovalCriteria:  &types.ApprovalCriteria{OverridesFromOutgoingApprovals: true},
		})
	}
	approvals = append(approvals, &types.CollectionApproval{
		FromListId:        from,
		ToListId:          to,
		InitiatedByListId: from,
		TransferTimes:     fullRange,
		TokenIds:          []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
		OwnershipTimes:    fullRange,
		ApprovalId:        "match-15",
		ApprovalCriteria: &types.ApprovalCriteria{
			RequireFromEqualsInitiatedBy:   true,
			OverridesFromOutgoingApprovals: false,
			OverridesToIncomingApprovals:   false,
		},
	})

	col := &types.TokenCollection{
		CollectionId:        sdkmath.NewUint(1),
		ValidTokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
		Invariants:          &types.CollectionInvariants{NoForcefulPostMintTransfers: true},
		CollectionApprovals: approvals,
	}
	require.NoError(t, k.SetCollectionInStore(ctx, col, true))

	transfer := &types.Transfer{
		From:        from,
		ToAddresses: []string{to},
		Balances: []*types.Balance{{
			Amount:         sdkmath.NewUint(5),
			TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(2)}},
			OwnershipTimes: fullRange,
		}},
	}
	meta := keeper.TransferMetadata{
		From:          from,
		To:            to,
		InitiatedBy:   from,
		ApprovalLevel: "collection",
	}

	// Verify success and exact checker failure error formatting.
	infCtx := ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
	var used []keeper.ApprovalsUsed
	var cts []keeper.CoinTransfers
	userChecks, err := k.DeductAndGetUserApprovals(
		infCtx, col, transfer.Balances, transfer, col.CollectionApprovals,
		meta, &keeper.EventTracking{ApprovalsUsed: &used, CoinTransfers: &cts}, "collection", nil,
	)
	require.NoError(t, err)
	require.Len(t, userChecks, 2)
	require.Len(t, used, 1)
	require.Equal(t, "match-15", used[0].ApprovalId)

	// Verify ReservedProtocolAddress checker parity when OverridesFromOutgoingApprovals=true && from!=initiator.
	require.NoError(t, k.SetReservedProtocolAddressInStore(ctx, from, true))
	colReserved := &types.TokenCollection{
		CollectionId:  sdkmath.NewUint(2),
		ValidTokenIds: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
		CollectionApprovals: []*types.CollectionApproval{{
			FromListId:        from,
			ToListId:          to,
			InitiatedByListId: "All",
			TransferTimes:     fullRange,
			TokenIds:          []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
			OwnershipTimes:    fullRange,
			ApprovalId:        "force-from-reserved",
			ApprovalCriteria:  &types.ApprovalCriteria{OverridesFromOutgoingApprovals: true},
		}},
	}
	metaOtherInit := keeper.TransferMetadata{
		From:          from,
		To:            to,
		InitiatedBy:   other,
		ApprovalLevel: "collection",
	}
	var used2 []keeper.ApprovalsUsed
	var cts2 []keeper.CoinTransfers
	_, err = k.DeductAndGetUserApprovals(
		ctx.WithGasMeter(storetypes.NewInfiniteGasMeter()), colReserved, transfer.Balances, transfer, colReserved.CollectionApprovals,
		metaOtherInit, &keeper.EventTracking{ApprovalsUsed: &used2, CoinTransfers: &cts2}, "collection", nil,
	)
	require.Error(t, err)
	require.Contains(t, err.Error(), "ReservedProtocolAddress: forceful transfers that bypass user approvals from reserved protocol addresses are globally disallowed")

	// Stride-1 finite-GasMeter OOG sweep on DeductAndGetUserApprovals (ensure clean OOG below totalGas, success at >= totalGas).
	totalGas := infCtx.GasMeter().GasConsumed()
	require.Greater(t, totalGas, uint64(0))
	for limit := uint64(0); limit <= totalGas+20; limit++ {
		cacheCtx, _ := ctx.CacheContext()
		var u []keeper.ApprovalsUsed
		var c []keeper.CoinTransfers
		panicked, _ := runKeeperWithFiniteGas(cacheCtx, limit, func(gc sdk.Context) {
			_, _ = k.DeductAndGetUserApprovals(
				gc, col, transfer.Balances, transfer, col.CollectionApprovals,
				meta, &keeper.EventTracking{ApprovalsUsed: &u, CoinTransfers: &c}, "collection", nil,
			)
		})
		if limit < totalGas {
			require.True(t, panicked, "expected OOG at gas limit %d < totalGas %d", limit, totalGas)
		} else {
			require.False(t, panicked, "unexpected OOG at gas limit %d >= totalGas %d", limit, totalGas)
		}
	}
}

// =============================================================================
// Benchmarks (Legacy vs Optimized)
// =============================================================================

func BenchmarkCheckAddresses_SingleAddr_Legacy(b *testing.B) {
	k, ctx := keepertest.TokenizationKeeper(b)
	addr := makeKeeperTestAddr(b, 21)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ok, err := refCheckAddresses(k, ctx, addr, addr)
		if err != nil || !ok {
			b.Fatal(err)
		}
	}
}

func BenchmarkCheckAddresses_SingleAddr_Optimized(b *testing.B) {
	k, ctx := keepertest.TokenizationKeeper(b)
	addr := makeKeeperTestAddr(b, 21)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ok, err := k.CheckAddresses(ctx, addr, addr)
		if err != nil || !ok {
			b.Fatal(err)
		}
	}
}

func BenchmarkCheckAddresses_AllReserved_Legacy(b *testing.B) {
	k, ctx := keepertest.TokenizationKeeper(b)
	addr := makeKeeperTestAddr(b, 22)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ok, err := refCheckAddresses(k, ctx, "AllWithoutMint", addr)
		if err != nil || !ok {
			b.Fatal(err)
		}
	}
}

func BenchmarkCheckAddresses_AllReserved_Optimized(b *testing.B) {
	k, ctx := keepertest.TokenizationKeeper(b)
	addr := makeKeeperTestAddr(b, 22)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ok, err := k.CheckAddresses(ctx, "AllWithoutMint", addr)
		if err != nil || !ok {
			b.Fatal(err)
		}
	}
}

func BenchmarkConstructBalanceKey_Legacy(b *testing.B) {
	addr := makeKeeperTestAddr(b, 23)
	id := sdkmath.NewUint(123456)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = refConstructBalanceKey(addr, id)
	}
}

func BenchmarkConstructBalanceKey_Optimized(b *testing.B) {
	addr := makeKeeperTestAddr(b, 23)
	id := sdkmath.NewUint(123456)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = keeper.ConstructBalanceKey(addr, id)
	}
}

func BenchmarkConstructV2TrackerKey_Legacy(b *testing.B) {
	addr := makeKeeperTestAddr(b, 24)
	id := sdkmath.NewUint(42)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = refConstructV2TrackerKey(id, addr, "approval-1", "tracker-1", "collection", "overall", "")
	}
}

func BenchmarkConstructV2TrackerKey_Optimized(b *testing.B) {
	addr := makeKeeperTestAddr(b, 24)
	id := sdkmath.NewUint(42)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = keeper.ConstructApprovalTrackerKey(id, addr, "approval-1", "tracker-1", "collection", "overall", "")
	}
}

func BenchmarkAppendSelfInitiatedOutgoingApproval_Legacy(b *testing.B) {
	addr := makeKeeperTestAddr(b, 25)
	existing := make([]*types.UserOutgoingApproval, 4)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = refAppendSelfInitiatedOutgoingApproval(existing, addr)
	}
}

func BenchmarkAppendSelfInitiatedOutgoingApproval_Optimized(b *testing.B) {
	addr := makeKeeperTestAddr(b, 25)
	existing := make([]*types.UserOutgoingApproval, 4)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = keeper.AppendSelfInitiatedOutgoingApproval(existing, addr)
	}
}

func BenchmarkDeductAndGetUserApprovals_30Approvals(b *testing.B) {
	k, ctx := keepertest.TokenizationKeeper(b)
	ctx = ctx.WithBlockTime(time.UnixMilli(5000))
	from := makeKeeperTestAddr(b, 30)
	to := makeKeeperTestAddr(b, 31)
	other := makeKeeperTestAddr(b, 32)
	fullRange := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}

	approvals := make([]*types.CollectionApproval, 0, 30)
	for i := 0; i < 29; i++ {
		approvals = append(approvals, &types.CollectionApproval{
			FromListId:        other,
			ToListId:          "All",
			InitiatedByListId: "All",
			TransferTimes:     fullRange,
			TokenIds:          []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(100)}},
			OwnershipTimes:    fullRange,
			ApprovalId:        fmt.Sprintf("miss-%d", i),
			ApprovalCriteria:  &types.ApprovalCriteria{OverridesFromOutgoingApprovals: true},
		})
	}
	approvals = append(approvals, &types.CollectionApproval{
		FromListId:        from,
		ToListId:          to,
		InitiatedByListId: from,
		TransferTimes:     fullRange,
		TokenIds:          []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(100)}},
		OwnershipTimes:    fullRange,
		ApprovalId:        "match",
		ApprovalCriteria: &types.ApprovalCriteria{
			RequireFromEqualsInitiatedBy: true,
		},
	})

	col := &types.TokenCollection{
		CollectionId:        sdkmath.NewUint(1),
		ValidTokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(100)}},
		CollectionApprovals: approvals,
	}
	transfer := &types.Transfer{
		From:        from,
		ToAddresses: []string{to},
		Balances: []*types.Balance{{
			Amount:         sdkmath.NewUint(1),
			TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
			OwnershipTimes: fullRange,
		}},
	}
	meta := keeper.TransferMetadata{From: from, To: to, InitiatedBy: from, ApprovalLevel: "collection"}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var used []keeper.ApprovalsUsed
		var cts []keeper.CoinTransfers
		if _, err := k.DeductAndGetUserApprovals(
			ctx, col, transfer.Balances, transfer, col.CollectionApprovals,
			meta, &keeper.EventTracking{ApprovalsUsed: &used, CoinTransfers: &cts}, "collection", nil,
		); err != nil {
			b.Fatal(err)
		}
	}
}
