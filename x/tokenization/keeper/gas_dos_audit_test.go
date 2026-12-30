package keeper_test

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"runtime"
	"strings"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/vm"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	ibcratelimittypes "github.com/bitbadges/bitbadgeschain/x/ibc-rate-limit/types"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	tokenizationprecompile "github.com/bitbadges/bitbadgeschain/x/tokenization/precompile"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

type gasDoSScenarioReport struct {
	Scenario     string  `json:"scenario"`
	GasConsumed  uint64  `json:"gas_consumed"`
	DurationNS   int64   `json:"duration_ns"`
	AllocBytes   uint64  `json:"alloc_bytes"`
	NSPerGas     float64 `json:"ns_per_gas"`
	BytesPerGas  float64 `json:"bytes_per_gas"`
	BoundedOOG   bool    `json:"bounded_oog"`
	BoundedAlloc uint64  `json:"bounded_alloc_bytes"`
	Notes        string  `json:"notes,omitempty"`
}

func measureGasCPUAlloc(fn func() uint64) (gas uint64, durNS int64, allocBytes uint64) {
	runtime.GC()
	var mBefore, mAfter runtime.MemStats
	runtime.ReadMemStats(&mBefore)
	start := time.Now()
	gas = fn()
	durNS = time.Since(start).Nanoseconds()
	runtime.ReadMemStats(&mAfter)
	if mAfter.TotalAlloc >= mBefore.TotalAlloc {
		allocBytes = mAfter.TotalAlloc - mBefore.TotalAlloc
	}
	return gas, durNS, allocBytes
}

func runUnderBoundedGas(baseCtx sdk.Context, gasLimit uint64, fn func(ctx sdk.Context)) (panickedOOG bool, panicVal interface{}, gasConsumed uint64, allocBytes uint64) {
	runtime.GC()
	var mBefore, mAfter runtime.MemStats
	runtime.ReadMemStats(&mBefore)

	gm := storetypes.NewGasMeter(gasLimit)
	ctx, _ := baseCtx.CacheContext()
	ctx = ctx.WithGasMeter(gm)

	func() {
		defer func() {
			if r := recover(); r != nil {
				panicVal = r
				switch r.(type) {
				case storetypes.ErrorOutOfGas, storetypes.ErrorGasOverflow:
					panickedOOG = true
				}
			}
		}()
		fn(ctx)
	}()

	runtime.ReadMemStats(&mAfter)
	if mAfter.TotalAlloc >= mBefore.TotalAlloc {
		allocBytes = mAfter.TotalAlloc - mBefore.TotalAlloc
	}
	return panickedOOG, panicVal, gm.GasConsumed(), allocBytes
}

func makeDeterministicBech32Addrs(t *testing.T, count int, salt uint32) []string {
	t.Helper()
	out := make([]string, count)
	for i := 0; i < count; i++ {
		var raw [20]byte
		binary.BigEndian.PutUint32(raw[0:4], salt)
		binary.BigEndian.PutUint32(raw[4:8], uint32(i+1))
		raw[19] = byte((i % 251) + 1)
		out[i] = sdk.AccAddress(raw[:]).String()
	}
	return out
}

func makeDisjointUintRanges(count int, startBase uint64, step uint64) []*types.UintRange {
	out := make([]*types.UintRange, count)
	for i := 0; i < count; i++ {
		s := startBase + uint64(i)*step
		out[i] = &types.UintRange{
			Start: sdkmath.NewUint(s),
			End:   sdkmath.NewUint(s),
		}
	}
	return out
}

func makeReport(scenario string, gas uint64, durNS int64, allocBytes uint64, boundedOOG bool, boundedAlloc uint64, notes string) gasDoSScenarioReport {
	var nsPerGas, bytesPerGas float64
	if gas > 0 {
		nsPerGas = float64(durNS) / float64(gas)
		bytesPerGas = float64(allocBytes) / float64(gas)
	} else {
		nsPerGas = math.Inf(1)
		bytesPerGas = math.Inf(1)
	}
	return gasDoSScenarioReport{
		Scenario:     scenario,
		GasConsumed:  gas,
		DurationNS:   durNS,
		AllocBytes:   allocBytes,
		NSPerGas:     math.Round(nsPerGas*100) / 100,
		BytesPerGas:  math.Round(bytesPerGas*100) / 100,
		BoundedOOG:   boundedOOG,
		BoundedAlloc: boundedAlloc,
		Notes:        notes,
	}
}

// TestAdversarialGasPerCPURatio exercises worst-case adversarial payloads across
// BitBadges modules, measuring GasConsumed vs wall-clock ns and heap allocations,
// and asserting bounded work per gas, proportional scaling, and clean OutOfGas
// rejection before large allocations.
func TestAdversarialGasPerCPURatio(t *testing.T) {
	app, baseCtx := newSharedBaseTestEnv()
	k := app.TokenizationKeeper
	msgServer := keeper.NewMsgServerImpl(k)

	const boundedGasLimit uint64 = 500_000
	var reports []gasDoSScenarioReport

	// =========================================================================
	// 1. Fragmented UintRanges 2D balance algebra (GetBalancesForIds)
	// =========================================================================
	t.Run("fragmented_uint_ranges_balance_algebra", func(t *testing.T) {
		tokRanges := makeDisjointUintRanges(100, 1, 2)
		timeRanges := makeDisjointUintRanges(20, 1, 2)
		existing := []*types.Balance{{
			Amount:         sdkmath.NewUint(100),
			TokenIds:       tokRanges,
			OwnershipTimes: timeRanges,
		}}
		queryTok := makeDisjointUintRanges(20, 1, 4)
		queryTime := makeDisjointUintRanges(10, 1, 4)

		gas, durNS, allocBytes := measureGasCPUAlloc(func() uint64 {
			ctx := baseCtx.WithGasMeter(storetypes.NewInfiniteGasMeter())
			_, err := types.GetBalancesForIds(ctx, queryTok, queryTime, existing)
			require.NoError(t, err)
			return ctx.GasMeter().GasConsumed()
		})
		require.GreaterOrEqual(t, gas, uint64(8_000_000), "2D overlap work must scale with pair count")

		// Large Cartesian payload (500 x 100 = 50,000 rects) MUST OOG before allocating megabytes.
		hugeTok := makeDisjointUintRanges(500, 1, 2)
		hugeTime := makeDisjointUintRanges(100, 1, 2)
		hugeExisting := []*types.Balance{{Amount: sdkmath.NewUint(1), TokenIds: hugeTok, OwnershipTimes: hugeTime}}
		oog, pVal, _, bAlloc := runUnderBoundedGas(baseCtx, boundedGasLimit, func(ctx sdk.Context) {
			_, _ = types.GetBalancesForIds(ctx, hugeTok, hugeTime, hugeExisting)
		})
		require.True(t, oog, "expected OOG on 500x100 Cartesian balance expansion, got panic=%v", pVal)
		require.Less(t, bAlloc, uint64(4*1024*1024), "must OOG before allocating >=4MB")

		rep := makeReport("fragmented_uint_ranges_balance_algebra", gas, durNS, allocBytes, oog, bAlloc, "100x20 existing vs 20x10 query")
		require.Less(t, rep.BytesPerGas, 25.0)
		reports = append(reports, rep)
	})

	// =========================================================================
	// 2. Large AddressList inside UniversalRemoveOverlaps / GetFirstMatchOnly
	// =========================================================================
	t.Run("large_address_list_universal_overlap", func(t *testing.T) {
		addrsA := makeDeterministicBech32Addrs(t, 1000, 101)
		addrsB := make([]string, 1000)
		copy(addrsB[:500], addrsA[500:])
		copy(addrsB[500:], makeDeterministicBech32Addrs(t, 500, 102))

		perm1 := &types.UniversalPermission{
			TokenIds:        makeDisjointUintRanges(15, 1, 2),
			TransferTimes:   []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1000)}},
			OwnershipTimes:  []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1000)}},
			FromList:        &types.AddressList{Whitelist: true, Addresses: addrsA},
			ToList:          &types.AddressList{Whitelist: true, Addresses: addrsA},
			InitiatedByList: &types.AddressList{Whitelist: true, Addresses: addrsA},
			ApprovalIdList:  &types.AddressList{Whitelist: true, Addresses: addrsA},
			UsesTokenIds:    true, UsesTransferTimes: true, UsesOwnershipTimes: true,
			UsesFromList: true, UsesToList: true, UsesInitiatedByList: true, UsesApprovalId: true,
		}
		perm2 := &types.UniversalPermission{
			TokenIds:        makeDisjointUintRanges(15, 1, 2),
			TransferTimes:   []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1000)}},
			OwnershipTimes:  []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1000)}},
			FromList:        &types.AddressList{Whitelist: true, Addresses: addrsB},
			ToList:          &types.AddressList{Whitelist: true, Addresses: addrsB},
			InitiatedByList: &types.AddressList{Whitelist: true, Addresses: addrsB},
			ApprovalIdList:  &types.AddressList{Whitelist: true, Addresses: addrsB},
			UsesTokenIds:    true, UsesTransferTimes: true, UsesOwnershipTimes: true,
			UsesFromList: true, UsesToList: true, UsesInitiatedByList: true, UsesApprovalId: true,
		}

		gas, durNS, allocBytes := measureGasCPUAlloc(func() uint64 {
			ctx := baseCtx.WithGasMeter(storetypes.NewInfiniteGasMeter())
			_ = types.GetFirstMatchOnly(ctx, []*types.UniversalPermission{perm1, perm2})
			return ctx.GasMeter().GasConsumed()
		})
		// Each of the 15 overlapping range pairs compares 4 lists of 1000+1000 addresses
		// across overlap scan, removal, and remainder count — gas must scale proportionally.
		require.GreaterOrEqual(t, gas, uint64(1_000_000), "large AddressList universal overlap must charge linear gas per address entry")

		oog, pVal, _, bAlloc := runUnderBoundedGas(baseCtx, boundedGasLimit, func(ctx sdk.Context) {
			_ = types.GetFirstMatchOnly(ctx, []*types.UniversalPermission{perm1, perm2})
		})
		require.True(t, oog, "expected OOG on large AddressList universal overlap under 500k gas, got panic=%v", pVal)
		require.Less(t, bAlloc, uint64(4*1024*1024), "bounded 500k gas must OOG before allocating >=4MB")

		rep := makeReport("large_address_list_universal_overlap", gas, durNS, allocBytes, oog, bAlloc, "2 perms x 15 ranges x 4x1000 addr lists")
		require.Less(t, rep.BytesPerGas, 25.0, "bytes/gas must remain bounded for large AddressList overlaps")
		reports = append(reports, rep)
	})

	// =========================================================================
	// 3. Approval scan with inline colon-separated address lists x multi-recipient transfer
	// =========================================================================
	t.Run("approval_scan_colon_list_amplification", func(t *testing.T) {
		ctx, _ := baseCtx.CacheContext()
		ctx = ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
		wctx := sdk.WrapSDKContext(ctx)

		decoyAddrs := makeDeterministicBech32Addrs(t, 40, 201)
		colonList := strings.Join(decoyAddrs, ":")
		recipients := makeDeterministicBech32Addrs(t, 50, 202)

		approvals := make([]*types.CollectionApproval, 0, 81)
		for i := 0; i < 80; i++ {
			approvals = append(approvals, &types.CollectionApproval{
				ApprovalId:        fmt.Sprintf("decoy-%d", i),
				FromListId:        colonList,
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     GetFullUintRanges(),
				TokenIds:          GetOneUintRange(),
				OwnershipTimes:    GetFullUintRanges(),
			})
		}
		approvals = append(approvals, &types.CollectionApproval{
			ApprovalId:        "mint-allow",
			FromListId:        types.MintAddress,
			ToListId:          "AllWithoutMint",
			InitiatedByListId: "AllWithoutMint",
			TransferTimes:     GetFullUintRanges(),
			TokenIds:          GetOneUintRange(),
			OwnershipTimes:    GetFullUintRanges(),
			ApprovalCriteria:  &types.ApprovalCriteria{OverridesFromOutgoingApprovals: true, OverridesToIncomingApprovals: true},
		})

		res, err := msgServer.UniversalUpdateCollection(wctx, &types.MsgUniversalUpdateCollection{
			Creator:                   bob,
			CollectionId:              sdkmath.ZeroUint(),
			UpdateValidTokenIds:       true,
			ValidTokenIds:             GetOneUintRange(),
			UpdateManager:             true,
			Manager:                   bob,
			UpdateCollectionApprovals: true,
			CollectionApprovals:       approvals,
			DefaultBalances:           &types.UserBalanceStore{AutoApproveAllIncomingTransfers: true},
		})
		require.NoError(t, err)

		txMsg := &types.MsgTransferTokens{
			Creator:      bob,
			CollectionId: res.CollectionId,
			Transfers: []*types.Transfer{{
				From:        types.MintAddress,
				ToAddresses: recipients,
				Balances: []*types.Balance{{
					Amount:         sdkmath.NewUint(1),
					TokenIds:       GetOneUintRange(),
					OwnershipTimes: GetFullUintRanges(),
				}},
			}},
		}

		gas, durNS, allocBytes := measureGasCPUAlloc(func() uint64 {
			runCtx, _ := ctx.CacheContext()
			runCtx = runCtx.WithGasMeter(storetypes.NewInfiniteGasMeter())
			_, err := msgServer.TransferTokens(sdk.WrapSDKContext(runCtx), txMsg)
			require.NoError(t, err)
			return runCtx.GasMeter().GasConsumed()
		})
		// 50 recipients x 80 decoy approvals x 38 metered addresses x 250 gas = 38,000,000+ gas
		minExpectedColonGas := uint64(50) * uint64(80) * uint64(40-keeper.ColonAddressListFreeEntries) * keeper.ColonAddressListCheckGas
		require.GreaterOrEqual(t, gas, minExpectedColonGas, "inline colon-separated address checks must charge proportional gas")

		oog, pVal, _, bAlloc := runUnderBoundedGas(ctx, boundedGasLimit, func(bCtx sdk.Context) {
			_, _ = msgServer.TransferTokens(sdk.WrapSDKContext(bCtx), txMsg)
		})
		require.True(t, oog, "expected OOG on colon-list approval scan under 500k gas, got panic=%v", pVal)
		require.Less(t, bAlloc, uint64(4*1024*1024), "bounded 500k gas must OOG before allocating >=4MB")

		rep := makeReport("approval_scan_colon_list_amplification", gas, durNS, allocBytes, oog, bAlloc, "80 decoy approvals x 40-addr colon list x 50 recipients")
		require.Less(t, rep.BytesPerGas, 25.0)
		reports = append(reports, rep)
	})

	// =========================================================================
	// 4. Approval scan with fragmented TransferTimes x multi-recipient transfer
	// =========================================================================
	t.Run("approval_scan_fragmented_transfer_times", func(t *testing.T) {
		ctx, _ := baseCtx.CacheContext()
		ctx = ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())

		// All ranges are [1,1], [3,3], ..., [999,999] (all expired relative to block time)
		pastTimes := makeDisjointUintRanges(500, 1, 2)
		recipients := makeDeterministicBech32Addrs(t, 50, 203)

		approvals := make([]*types.CollectionApproval, 0, 41)
		for i := 0; i < 40; i++ {
			approvals = append(approvals, &types.CollectionApproval{
				ApprovalId:        fmt.Sprintf("time-decoy-%d", i),
				FromListId:        types.MintAddress,
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     pastTimes,
				TokenIds:          GetOneUintRange(),
				OwnershipTimes:    GetFullUintRanges(),
				ApprovalCriteria:  &types.ApprovalCriteria{OverridesFromOutgoingApprovals: true},
			})
		}
		approvals = append(approvals, &types.CollectionApproval{
			ApprovalId:        "mint-allow",
			FromListId:        types.MintAddress,
			ToListId:          "AllWithoutMint",
			InitiatedByListId: "AllWithoutMint",
			TransferTimes:     GetFullUintRanges(),
			TokenIds:          GetOneUintRange(),
			OwnershipTimes:    GetFullUintRanges(),
			ApprovalCriteria:  &types.ApprovalCriteria{OverridesFromOutgoingApprovals: true, OverridesToIncomingApprovals: true},
		})

		// Seed collection directly in KVStore to isolate TransferTokens scan metering without
		// spending setup time on 40*500 Cartesian permission expansion.
		colID := sdkmath.NewUint(777)
		col := &types.TokenCollection{
			CollectionId:          colID,
			ValidTokenIds:         GetOneUintRange(),
			Manager:               bob,
			CreatedBy:             bob,
			MintEscrowAddress:     sdk.AccAddress(bytes.Repeat([]byte{0x33}, 20)).String(),
			CollectionApprovals:   approvals,
			CollectionPermissions: &types.CollectionPermissions{},
			DefaultBalances:       &types.UserBalanceStore{AutoApproveAllIncomingTransfers: true},
		}
		require.NoError(t, k.SetCollectionInStore(ctx, col, true))

		txMsg := &types.MsgTransferTokens{
			Creator:      bob,
			CollectionId: colID,
			Transfers: []*types.Transfer{{
				From:        types.MintAddress,
				ToAddresses: recipients,
				Balances: []*types.Balance{{
					Amount:         sdkmath.NewUint(1),
					TokenIds:       GetOneUintRange(),
					OwnershipTimes: GetFullUintRanges(),
				}},
			}},
		}

		gas, durNS, allocBytes := measureGasCPUAlloc(func() uint64 {
			runCtx, _ := ctx.CacheContext()
			runCtx = runCtx.WithGasMeter(storetypes.NewInfiniteGasMeter())
			_, err := msgServer.TransferTokens(sdk.WrapSDKContext(runCtx), txMsg)
			require.NoError(t, err)
			return runCtx.GasMeter().GasConsumed()
		})
		// 50 recipients x 40 decoy approvals x 499 extra ranges x 10 gas = 9,980,000+ gas
		minExpectedRangeGas := uint64(50) * uint64(40) * uint64(500-1) * keeper.TransferTimeRangeScanGas
		require.GreaterOrEqual(t, gas, minExpectedRangeGas, "fragmented TransferTimes scan must charge proportional gas")

		oog, pVal, _, bAlloc := runUnderBoundedGas(ctx, boundedGasLimit, func(bCtx sdk.Context) {
			_, _ = msgServer.TransferTokens(sdk.WrapSDKContext(bCtx), txMsg)
		})
		require.True(t, oog, "expected OOG on fragmented TransferTimes scan under 500k gas, got panic=%v", pVal)
		require.Less(t, bAlloc, uint64(4*1024*1024), "bounded 500k gas must OOG before allocating >=4MB")

		rep := makeReport("approval_scan_fragmented_transfer_times", gas, durNS, allocBytes, oog, bAlloc, "40 decoy approvals x 500 transferTimes x 50 recipients")
		require.Less(t, rep.BytesPerGas, 25.0)
		reports = append(reports, rep)
	})

	// =========================================================================
	// 5. Approval update repeated criteria comparison (GetDetailsToCheck memoization)
	// =========================================================================
	t.Run("approval_update_repeated_criteria_marshal", func(t *testing.T) {
		ctx, _ := baseCtx.CacheContext()
		ctx = ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
		wctx := sdk.WrapSDKContext(ctx)

		coinTransfers := make([]*types.CoinTransfer, 30)
		for i := range coinTransfers {
			coinTransfers[i] = &types.CoinTransfer{
				To:    bob,
				Coins: []*sdk.Coin{{Denom: "ubadge", Amount: sdkmath.NewInt(int64(i + 1))}},
			}
		}
		tokRanges := makeDisjointUintRanges(60, 1, 2)
		mkApproval := func() *types.CollectionApproval {
			return &types.CollectionApproval{
				ApprovalId:        "heavy-criteria",
				FromListId:        types.MintAddress,
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     GetFullUintRanges(),
				TokenIds:          tokRanges,
				OwnershipTimes:    GetFullUintRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					MustPrioritize:                 true,
					CoinTransfers:                  coinTransfers,
				},
			}
		}

		res, err := msgServer.UniversalUpdateCollection(wctx, &types.MsgUniversalUpdateCollection{
			Creator:                   bob,
			CollectionId:              sdkmath.ZeroUint(),
			UpdateValidTokenIds:       true,
			ValidTokenIds:             []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(200)}},
			UpdateManager:             true,
			Manager:                   bob,
			UpdateCollectionApprovals: true,
			CollectionApprovals:       []*types.CollectionApproval{mkApproval()},
		})
		require.NoError(t, err)

		updateMsg := &types.MsgSetCollectionApprovals{
			Creator:             bob,
			CollectionId:        res.CollectionId,
			CollectionApprovals: []*types.CollectionApproval{mkApproval()},
		}

		gas, durNS, allocBytes := measureGasCPUAlloc(func() uint64 {
			runCtx, _ := ctx.CacheContext()
			runCtx = runCtx.WithGasMeter(storetypes.NewInfiniteGasMeter())
			_, err := msgServer.SetCollectionApprovals(sdk.WrapSDKContext(runCtx), updateMsg)
			require.NoError(t, err)
			return runCtx.GasMeter().GasConsumed()
		})

		rep := makeReport("approval_update_repeated_criteria_marshal", gas, durNS, allocBytes, false, 0, "60 token ranges x 30 coinTransfers (memoized criteria compare)")
		require.Less(t, rep.BytesPerGas, 25.0)
		reports = append(reports, rep)
	})

	// =========================================================================
	// 6. Worst-case Merkle challenge proof scan (MaxMerkleProofs x MaxMerkleProofLength)
	// =========================================================================
	t.Run("merkle_challenge_worst_case_proofs", func(t *testing.T) {
		aunts := make([]*types.MerklePathItem, types.MaxMerkleProofLength)
		for i := range aunts {
			aunts[i] = &types.MerklePathItem{Aunt: fmt.Sprintf("%064x", i+1), OnRight: i%2 == 0}
		}
		proofs := make([]*types.MerkleProof, types.MaxMerkleProofs)
		for i := range proofs {
			proofs[i] = &types.MerkleProof{Leaf: fmt.Sprintf("adversarial-leaf-%d", i), Aunts: aunts}
		}
		approval := &types.CollectionApproval{
			ApprovalId: "merkle-dos",
			ApprovalCriteria: &types.ApprovalCriteria{
				MerkleChallenges: []*types.MerkleChallenge{{
					Root:                strings.Repeat("ff", 32),
					ExpectedProofLength: sdkmath.NewUint(uint64(types.MaxMerkleProofLength)),
					MaxUsesPerLeaf:      sdkmath.NewUint(1),
					ChallengeTrackerId:  "c1",
				}},
			},
		}
		transfer := &types.Transfer{MerkleProofs: proofs}
		meta := keeper.TransferMetadata{InitiatedBy: bob, ApprovalLevel: "collection"}

		gas, durNS, allocBytes := measureGasCPUAlloc(func() uint64 {
			ctx := baseCtx.WithGasMeter(storetypes.NewInfiniteGasMeter())
			_, _, err := k.HandleMerkleChallenges(ctx, sdkmath.OneUint(), transfer, approval, meta, true)
			require.Error(t, err)
			return ctx.GasMeter().GasConsumed()
		})
		expectedMinGas := uint64(types.MaxMerkleProofs) * (types.MerklePathBaseGas + uint64(types.MaxMerkleProofLength)*types.MerklePathStepGas)
		require.GreaterOrEqual(t, gas, expectedMinGas)

		// Tight 50,000 gas meter must OOG cleanly mid-scan (100 proofs require 210,000 gas).
		oog, pVal, _, bAlloc := runUnderBoundedGas(baseCtx, 50_000, func(ctx sdk.Context) {
			_, _, _ = k.HandleMerkleChallenges(ctx, sdkmath.OneUint(), transfer, approval, meta, true)
		})
		require.True(t, oog, "expected OOG on 100-proof depth-20 Merkle scan with 50k gas, got panic=%v", pVal)
		require.Less(t, bAlloc, uint64(1024*1024))

		rep := makeReport("merkle_challenge_worst_case_proofs", gas, durNS, allocBytes, oog, bAlloc, "100 proofs x depth 20")
		require.Less(t, rep.BytesPerGas, 25.0)
		reports = append(reports, rep)
	})

	// =========================================================================
	// 7. Large AddressList creation & stored matching
	// =========================================================================
	t.Run("large_address_list_creation_and_matching", func(t *testing.T) {
		addrs := makeDeterministicBech32Addrs(t, 1000, 301)
		createMsg := &types.MsgCreateAddressLists{
			Creator: bob,
			AddressLists: []*types.AddressListInput{{
				ListId:    "largeauditlist1000",
				Addresses: addrs,
				Whitelist: true,
			}},
		}

		gas, durNS, allocBytes := measureGasCPUAlloc(func() uint64 {
			runCtx, _ := baseCtx.CacheContext()
			runCtx = runCtx.WithGasMeter(storetypes.NewInfiniteGasMeter())
			_, err := msgServer.CreateAddressLists(sdk.WrapSDKContext(runCtx), createMsg)
			require.NoError(t, err)
			found, err := k.CheckAddresses(runCtx, "largeauditlist1000", addrs[len(addrs)-1])
			require.NoError(t, err)
			require.True(t, found)
			return runCtx.GasMeter().GasConsumed()
		})
		require.GreaterOrEqual(t, gas, uint64(1_000_000))

		oog, pVal, _, bAlloc := runUnderBoundedGas(baseCtx, boundedGasLimit, func(bCtx sdk.Context) {
			_, _ = msgServer.CreateAddressLists(sdk.WrapSDKContext(bCtx), createMsg)
		})
		require.True(t, oog, "creating 1000-address list (~44KB KV write) must OOG on 500k gas, got panic=%v", pVal)
		require.Less(t, bAlloc, uint64(4*1024*1024))

		rep := makeReport("large_address_list_creation_and_matching", gas, durNS, allocBytes, oog, bAlloc, "create + lookup 1000-addr stored list")
		require.Less(t, rep.BytesPerGas, 25.0)
		reports = append(reports, rep)
	})

	// =========================================================================
	// 8. Precompile executeMultiple oversized batch (pre-unpack rejection) + getBalanceAmount
	// =========================================================================
	t.Run("precompile_execute_multiple_oversized_and_query", func(t *testing.T) {
		p := tokenizationprecompile.NewPrecompile(k, app.BankKeeper)
		caller := common.HexToAddress("0x1111111111111111111111111111111111111111")

		type batchTuple struct {
			MessageType string `abi:"messageType"`
			MsgJson     string `abi:"msgJson"`
		}
		oversized := make([]batchTuple, 2000)
		for i := range oversized {
			oversized[i] = batchTuple{MessageType: "transferTokens", MsgJson: `{}`}
		}
		oversizedInput, err := p.ABI.Pack(tokenizationprecompile.ExecuteMultipleMethod, oversized)
		require.NoError(t, err)

		reqGas := p.RequiredGas(oversizedInput)
		_, durNS, allocBytes := measureGasCPUAlloc(func() uint64 {
			ctx := baseCtx.WithGasMeter(storetypes.NewGasMeter(boundedGasLimit))
			contract := vm.NewContract(caller, p.ContractAddress, uint256.NewInt(0), boundedGasLimit, nil)
			contract.Input = oversizedInput
			_, execErr := p.Execute(ctx, contract, false)
			require.Error(t, execErr)
			require.Contains(t, execErr.Error(), "exceeds maximum batch size")
			return reqGas
		})
		// Must reject before SetupABI unpacks 2,000 tuples (previously allocated ~3.03 MB!).
		require.Less(t, allocBytes, uint64(64*1024), "oversized executeMultiple batch must be rejected before ABI unpack allocation")

		// Also verify huge uint256 length (> MaxUint64) in ABI length word is rejected without panic.
		m := p.ABI.Methods[tokenizationprecompile.ExecuteMultipleMethod]
		var hugeLenBuf bytes.Buffer
		hugeLenBuf.Write(m.ID)
		var offWord [32]byte
		binary.BigEndian.PutUint64(offWord[24:], 32)
		hugeLenBuf.Write(offWord[:])
		var lenWord [32]byte
		lenWord[0] = 0x01 // 2^248
		hugeLenBuf.Write(lenWord[:])
		require.NotPanics(t, func() {
			ctx := baseCtx.WithGasMeter(storetypes.NewGasMeter(boundedGasLimit))
			contract := vm.NewContract(caller, p.ContractAddress, uint256.NewInt(0), boundedGasLimit, nil)
			contract.Input = hugeLenBuf.Bytes()
			_, execErr := p.Execute(ctx, contract, false)
			require.Error(t, execErr)
			require.Contains(t, execErr.Error(), "exceeds maximum batch size")
		})

		// Delegated/callcode oversized executeMultiple must reject immediately with the
		// delegated-execution error before ABI unpacking allocates memory.
		proxyAddr := common.HexToAddress("0x9999999999999999999999999999999999999999")
		_, _, delegAlloc := measureGasCPUAlloc(func() uint64 {
			ctx := baseCtx.WithGasMeter(storetypes.NewGasMeter(boundedGasLimit))
			delegContract := vm.NewContract(caller, proxyAddr, uint256.NewInt(0), boundedGasLimit, nil)
			delegContract.Input = oversizedInput
			_, execErr := p.Execute(ctx, delegContract, false)
			require.Error(t, execErr)
			require.Contains(t, execErr.Error(), "does not support delegated or callcode execution")
			return reqGas
		})
		require.Less(t, delegAlloc, uint64(64*1024), "delegated oversized executeMultiple must be rejected before ABI unpack allocation")

		reports = append(reports, makeReport("precompile_execute_multiple_oversized_batch", reqGas, durNS, allocBytes, false, allocBytes, "2000 non-aliased tuples rejected pre-unpack"))

		// Verify getBalanceAmount read query under bounded gas on a fragmented balance store.
		qCtx, _ := baseCtx.CacheContext()
		qCtx = qCtx.WithGasMeter(storetypes.NewInfiniteGasMeter())
		qRes, err := msgServer.UniversalUpdateCollection(sdk.WrapSDKContext(qCtx), &types.MsgUniversalUpdateCollection{
			Creator:             bob,
			CollectionId:        sdkmath.ZeroUint(),
			UpdateValidTokenIds: true,
			ValidTokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(5000)}},
			UpdateManager:       true,
			Manager:             bob,
		})
		require.NoError(t, err)
		balKey := keeper.ConstructBalanceKey(alice, qRes.CollectionId)
		fragBals := make([]*types.Balance, 200)
		for i := range fragBals {
			id := uint64(i*2 + 1)
			fragBals[i] = &types.Balance{
				Amount:         sdkmath.NewUint(1),
				TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(id), End: sdkmath.NewUint(id)}},
				OwnershipTimes: GetFullUintRanges(),
			}
		}
		require.NoError(t, k.SetUserBalanceInStore(qCtx, balKey, &types.UserBalanceStore{Balances: fragBals}, true))

		queryJSON := fmt.Sprintf(`{"collectionId":"%s","address":"%s","tokenId":"399","ownershipTime":"100"}`, qRes.CollectionId.String(), alice)
		queryInput, err := p.ABI.Pack(tokenizationprecompile.GetBalanceAmountMethod, queryJSON)
		require.NoError(t, err)

		qGas, qDurNS, qAlloc := measureGasCPUAlloc(func() uint64 {
			runCtx, _ := qCtx.CacheContext()
			runCtx = runCtx.WithGasMeter(storetypes.NewGasMeter(boundedGasLimit))
			contract := vm.NewContract(caller, p.ContractAddress, uint256.NewInt(0), boundedGasLimit, nil)
			contract.Input = queryInput
			out, execErr := p.Execute(runCtx, contract, true)
			require.NoError(t, execErr)
			require.NotEmpty(t, out)
			return runCtx.GasMeter().GasConsumed()
		})
		repQ := makeReport("precompile_get_balance_amount_fragmented", qGas, qDurNS, qAlloc, false, 0, "200 fragmented balance entries")
		require.Less(t, repQ.BytesPerGas, 25.0)
		reports = append(reports, repQ)
	})

	// =========================================================================
	// 9. TransferDigest worst-case 2D slab canonicalization
	// =========================================================================
	t.Run("transfer_digest_worst_case_2d_slabs", func(t *testing.T) {
		bals := make([]*types.Balance, 40)
		for i := range bals {
			bals[i] = &types.Balance{
				Amount:         sdkmath.NewUint(1),
				TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(uint64(i*2 + 1)), End: sdkmath.NewUint(uint64(i*2 + 10))}},
				OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(uint64(i + 1)), End: sdkmath.NewUint(uint64(i + 30))}},
			}
		}

		gas, durNS, allocBytes := measureGasCPUAlloc(func() uint64 {
			ctx := baseCtx.WithGasMeter(storetypes.NewInfiniteGasMeter())
			_, err := types.ComputeTransferDigestWithCtx(ctx, bob, alice, bals)
			require.NoError(t, err)
			return ctx.GasMeter().GasConsumed()
		})

		oog, pVal, _, bAlloc := runUnderBoundedGas(baseCtx, 100_000, func(ctx sdk.Context) {
			_, _ = types.ComputeTransferDigestWithCtx(ctx, bob, alice, bals)
		})
		require.True(t, oog, "expected OOG on heavy 2D transfer digest under 100k gas, got panic=%v", pVal)
		require.Less(t, bAlloc, uint64(4*1024*1024))

		rep := makeReport("transfer_digest_worst_case_2d_slabs", gas, durNS, allocBytes, oog, bAlloc, "40 overlapping 2D balance entries")
		require.Less(t, rep.BytesPerGas, 25.0)
		reports = append(reports, rep)
	})

	// =========================================================================
	// 10. VerifyAllStandards worst-case collection
	// =========================================================================
	t.Run("verify_all_standards_worst_case_collection", func(t *testing.T) {
		ctx, _ := baseCtx.CacheContext()
		ctx = ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
		approvals := make([]*types.CollectionApproval, 100)
		for i := range approvals {
			approvals[i] = &types.CollectionApproval{
				ApprovalId:        fmt.Sprintf("std-app-%d", i),
				FromListId:        types.MintAddress,
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     makeDisjointUintRanges(10, 1, 2),
				TokenIds:          GetOneUintRange(),
				OwnershipTimes:    GetFullUintRanges(),
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					CoinTransfers: []*types.CoinTransfer{{
						To:    bob,
						Coins: []*sdk.Coin{{Denom: "ubadge", Amount: sdkmath.NewInt(100)}},
					}},
					MaxNumTransfers: &types.MaxNumTransfers{
						OverallMaxNumTransfers: sdkmath.NewUint(1),
						AmountTrackerId:        fmt.Sprintf("trk-%d", i),
					},
				},
			}
		}
		col := &types.TokenCollection{
			CollectionId:          sdkmath.NewUint(999),
			ValidTokenIds:         GetOneUintRange(),
			Manager:               bob,
			CreatedBy:             bob,
			MintEscrowAddress:     sdk.AccAddress(bytes.Repeat([]byte{0x22}, 20)).String(),
			CollectionApprovals:   approvals,
			CollectionPermissions: &types.CollectionPermissions{},
			DefaultBalances:       &types.UserBalanceStore{},
		}

		gas, durNS, allocBytes := measureGasCPUAlloc(func() uint64 {
			runCtx, _ := ctx.CacheContext()
			runCtx = runCtx.WithGasMeter(storetypes.NewInfiniteGasMeter())
			require.NoError(t, k.SetCollectionInStore(runCtx, col, true))
			return runCtx.GasMeter().GasConsumed()
		})

		rep := makeReport("verify_all_standards_worst_case_collection", gas, durNS, allocBytes, false, 0, "100 approvals SetCollectionInStore + VerifyAllStandards")
		require.Less(t, rep.BytesPerGas, 25.0)
		reports = append(reports, rep)
	})

	// =========================================================================
	// 11. IBC rate-limit high-cardinality unique senders (O(1) parity check)
	// =========================================================================
	t.Run("ibc_rate_limit_unique_senders_high_cardinality", func(t *testing.T) {
		ctx, _ := baseCtx.CacheContext()
		ctx = ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
		rlk := app.IBCRateLimitKeeper

		params := ibcratelimittypes.DefaultParams()
		params.RateLimits = []ibcratelimittypes.RateLimitConfig{{
			ChannelId: "channel-0",
			Denom:     "ubadge",
			UniqueSenderLimits: []ibcratelimittypes.UniqueSenderLimit{{
				MaxUniqueSenders:  10000,
				TimeframeType:     ibcratelimittypes.TimeframeType_TIMEFRAME_TYPE_HOUR,
				TimeframeDuration: 1,
			}},
		}}
		require.NoError(t, rlk.SetParams(ctx, params))

		senders := makeDeterministicBech32Addrs(t, 500, 401)
		for i := 0; i < 499; i++ {
			ack, snap := rlk.CheckRateLimitWithSnapshot(ctx, "channel-0", "ubadge", sdkmath.NewInt(1), true, senders[i])
			require.True(t, ack.Success())
			rlk.ApplyTransferTracking(ctx, "transfer", "channel-0", uint64(i+1), "ubadge", sdkmath.NewInt(1), true, senders[i], false, snap)
		}

		gas, durNS, allocBytes := measureGasCPUAlloc(func() uint64 {
			runCtx, _ := ctx.CacheContext()
			runCtx = runCtx.WithGasMeter(storetypes.NewInfiniteGasMeter())
			ack, snap := rlk.CheckRateLimitWithSnapshot(runCtx, "channel-0", "ubadge", sdkmath.NewInt(1), true, senders[499])
			require.True(t, ack.Success())
			rlk.ApplyTransferTracking(runCtx, "transfer", "channel-0", 500, "ubadge", sdkmath.NewInt(1), true, senders[499], false, snap)
			return runCtx.GasMeter().GasConsumed()
		})
		require.Less(t, gas, uint64(25_000), "500th unique sender must remain O(1) in gas")

		rep := makeReport("ibc_rate_limit_unique_senders_500th", gas, durNS, allocBytes, false, 0, "500th unique sender O(1) check+track")
		require.Less(t, rep.BytesPerGas, 25.0)
		reports = append(reports, rep)
	})

	// =========================================================================
	// 12. Proportional gas scaling & small-list zero-regression parity checks
	// =========================================================================
	t.Run("proportional_gas_scaling_and_small_list_parity", func(t *testing.T) {
		// (a) Small lists (total <= UniversalAddressListSmallThreshold = 8) charge exact flat 20 gas.
		smallAddrs := makeDeterministicBech32Addrs(t, 4, 501)
		dSmallA := &types.UniversalPermissionDetails{
			TokenId:  &types.UintRange{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)},
			FromList: &types.AddressList{Whitelist: true, Addresses: smallAddrs},
		}
		dSmallB := &types.UniversalPermissionDetails{
			TokenId:  &types.UintRange{Start: sdkmath.NewUint(5), End: sdkmath.NewUint(15)},
			FromList: &types.AddressList{Whitelist: true, Addresses: smallAddrs},
		}
		ctxU := baseCtx.WithGasMeter(storetypes.NewInfiniteGasMeter())
		_, _ = types.UniversalRemoveOverlaps(ctxU, dSmallA, dSmallB)
		require.Equal(t, uint64(20), ctxU.GasMeter().GasConsumed())

		ctxH := baseCtx.WithGasMeter(storetypes.NewInfiniteGasMeter())
		_ = types.HasUniversalOverlap(ctxH, dSmallA, dSmallB)
		require.Equal(t, uint64(20), ctxH.GasMeter().GasConsumed())

		// (b) Large lists scale strictly linearly and match between UniversalRemoveOverlaps and HasUniversalOverlap.
		for _, n := range []int{50, 200, 1000} {
			aList := makeDeterministicBech32Addrs(t, n, 502)
			bList := makeDeterministicBech32Addrs(t, n, 503)
			dA := &types.UniversalPermissionDetails{
				TokenId:  &types.UintRange{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)},
				FromList: &types.AddressList{Whitelist: true, Addresses: aList},
			}
			dB := &types.UniversalPermissionDetails{
				TokenId:  &types.UintRange{Start: sdkmath.NewUint(5), End: sdkmath.NewUint(15)},
				FromList: &types.AddressList{Whitelist: true, Addresses: bList},
			}
			expected := uint64(20) + uint64(2*n)*types.UniversalAddressListEntryGas

			c1 := baseCtx.WithGasMeter(storetypes.NewInfiniteGasMeter())
			_, _ = types.UniversalRemoveOverlaps(c1, dA, dB)
			require.Equal(t, expected, c1.GasMeter().GasConsumed(), "n=%d UniversalRemoveOverlaps", n)

			c2 := baseCtx.WithGasMeter(storetypes.NewInfiniteGasMeter())
			_ = types.HasUniversalOverlap(c2, dA, dB)
			require.Equal(t, expected, c2.GasMeter().GasConsumed(), "n=%d HasUniversalOverlap", n)
		}

		// (c) Inline colon-separated CheckAddresses: <=2 free, >2 charges exact (N-2)*ColonAddressListCheckGas.
		addrs2 := makeDeterministicBech32Addrs(t, 2, 504)
		cPair := baseCtx.WithGasMeter(storetypes.NewInfiniteGasMeter())
		found, err := k.CheckAddresses(cPair, strings.Join(addrs2, ":"), addrs2[1])
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, uint64(0), cPair.GasMeter().GasConsumed(), "2-address colon list must retain 0 extra gas")

		addrs20 := makeDeterministicBech32Addrs(t, 20, 505)
		c20 := baseCtx.WithGasMeter(storetypes.NewInfiniteGasMeter())
		found, err = k.CheckAddresses(c20, strings.Join(addrs20, ":"), addrs20[19])
		require.NoError(t, err)
		require.True(t, found)
		expectedColon := uint64(20-keeper.ColonAddressListFreeEntries) * keeper.ColonAddressListCheckGas
		require.Equal(t, expectedColon, c20.GasMeter().GasConsumed(), "20-address colon list must charge exact linear gas")

		// (d) Pre-split OOG protection in getReservedListById (GetAddressListById, AllWithout,
		// and GetTrackerListById with allowAliases == true): colon-dense payloads must OOG
		// strictly BEFORE strings.Split allocates a large []string slice.
		colonFlood := strings.Repeat(":", 5000)
		for name, call := range map[string]func(sdk.Context){
			"colon_list_GetAddressListById": func(c sdk.Context) {
				_, _ = k.GetAddressListById(c, colonFlood)
			},
			"allwithout_colon_GetAddressListById": func(c sdk.Context) {
				_, _ = k.GetAddressListById(c, "AllWithout"+colonFlood)
			},
			"tracker_list_GetTrackerListById": func(c sdk.Context) {
				_, _ = k.GetTrackerListById(c, colonFlood)
			},
		} {
			oog, pVal, _, bAlloc := runUnderBoundedGas(baseCtx, boundedGasLimit, call)
			require.True(t, oog, "%s must OOG before strings.Split allocates, got panic=%v", name, pVal)
			require.Less(t, bAlloc, uint64(32*1024), "%s must OOG before allocating []string slice (allocated %d bytes)", name, bAlloc)
		}

		// (e) Zero-context & nil-GasMeter safety: large AddressList operations must not panic
		// when ctx is zero or has a nil GasMeter.
		largeAddrs := makeDeterministicBech32Addrs(t, 20, 506)
		dLargeA := &types.UniversalPermissionDetails{
			TokenId:  &types.UintRange{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)},
			FromList: &types.AddressList{Whitelist: true, Addresses: largeAddrs},
		}
		dLargeB := &types.UniversalPermissionDetails{
			TokenId:  &types.UintRange{Start: sdkmath.NewUint(5), End: sdkmath.NewUint(15)},
			FromList: &types.AddressList{Whitelist: true, Addresses: largeAddrs},
		}
		nilGMCtx := baseCtx.WithGasMeter(nil)
		require.NotPanics(t, func() {
			_, _ = types.UniversalRemoveOverlaps(sdk.Context{}, dLargeA, dLargeB)
			_ = types.HasUniversalOverlap(sdk.Context{}, dLargeA, dLargeB)
			_, _ = k.CheckAddresses(nilGMCtx, strings.Join(largeAddrs, ":"), largeAddrs[0])
			_, _ = k.GetAddressListById(nilGMCtx, strings.Join(largeAddrs, ":"))
			_, _ = k.GetTrackerListById(nilGMCtx, strings.Join(largeAddrs, ":"))
		})
	})

	// Log structured JSON summary of worst-case scenario metrics.
	jsonBytes, err := json.MarshalIndent(reports, "", "  ")
	require.NoError(t, err)
	t.Logf("\n=== GAS_DOS_AUDIT_REPORT_JSON ===\n%s\n=== END_GAS_DOS_AUDIT_REPORT_JSON ===", string(jsonBytes))
}
