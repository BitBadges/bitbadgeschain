package keeper_test

import (
	"fmt"
	"math"
	"math/big"
	"math/rand"
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	"github.com/cosmos/cosmos-sdk/baseapp"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
)

func setupQueryPerfFixture(b *testing.B) (*TestSuite, sdk.Context, sdkmath.Uint, string) {
	b.Helper()
	suite := new(TestSuite)
	suite.SetT(&testing.T{})
	suite.SetupTest()
	ctx := suite.ctx
	wctx := sdk.WrapSDKContext(ctx)

	collectionsToCreate := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	collectionsToCreate[0].AliasPathsToAdd = []*types.AliasPathAddObject{
		{
			Denom: "perfcoin",
			Conversion: &types.ConversionWithoutDenom{
				SideA: &types.ConversionSideA{Amount: sdkmath.NewUint(10)},
				SideB: []*types.Balance{
					{
						Amount:         sdkmath.NewUint(2),
						TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(3)}},
						OwnershipTimes: GetFullUintRanges(),
					},
				},
			},
			Symbol:     "PERFCOIN",
			DenomUnits: []*types.DenomUnit{{Decimals: sdkmath.NewUint(6), Symbol: "perfcoin", IsDefaultDisplay: true}},
		},
	}
	if err := CreateCollections(suite, wctx, collectionsToCreate); err != nil {
		b.Fatal(err)
	}

	collectionId := sdkmath.NewUint(1)
	col, found := suite.app.TokenizationKeeper.GetCollectionFromStore(ctx, collectionId)
	if !found {
		b.Fatal("collection not found")
	}

	defaultOut := make([]*types.UserOutgoingApproval, 20)
	defaultIn := make([]*types.UserIncomingApproval, 20)
	for i := 0; i < 20; i++ {
		defaultOut[i] = &types.UserOutgoingApproval{
			ToListId:          "All",
			InitiatedByListId: "All",
			TransferTimes:     GetFullUintRanges(),
			TokenIds:          GetFullUintRanges(),
			OwnershipTimes:    GetFullUintRanges(),
			ApprovalId:        fmt.Sprintf("default-out-%d", i),
			ApprovalCriteria:  &types.OutgoingApprovalCriteria{},
		}
		defaultIn[i] = &types.UserIncomingApproval{
			FromListId:        "All",
			InitiatedByListId: "All",
			TransferTimes:     GetFullUintRanges(),
			TokenIds:          GetFullUintRanges(),
			OwnershipTimes:    GetFullUintRanges(),
			ApprovalId:        fmt.Sprintf("default-in-%d", i),
			ApprovalCriteria:  &types.IncomingApprovalCriteria{},
		}
	}
	col.DefaultBalances = &types.UserBalanceStore{
		Balances: []*types.Balance{
			{
				Amount:         sdkmath.NewUint(50),
				TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
				OwnershipTimes: GetFullUintRanges(),
			},
		},
		OutgoingApprovals: defaultOut,
		IncomingApprovals: defaultIn,
	}
	if err := suite.app.TokenizationKeeper.SetCollectionInStore(ctx, col, true); err != nil {
		b.Fatal(err)
	}

	storedBalances := make([]*types.Balance, 0, 64)
	for i := 0; i < 64; i++ {
		tid := uint64(i + 1)
		storedBalances = append(storedBalances, &types.Balance{
			Amount:         sdkmath.NewUint(uint64(100 + i)),
			TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(tid), End: sdkmath.NewUint(tid)}},
			OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}},
		})
	}
	if err := suite.app.TokenizationKeeper.SetBalanceForAddress(ctx, col, bob, &types.UserBalanceStore{
		Balances: storedBalances,
	}); err != nil {
		b.Fatal(err)
	}

	return suite, ctx, collectionId, keeper.AliasDenomPrefix + "1:perfcoin"
}

func BenchmarkKeeperGetBalanceForToken(b *testing.B) {
	suite, ctx, _, _ := setupQueryPerfFixture(b)
	wctx := sdk.WrapSDKContext(ctx)

	b.Run("Stored64Balances", func(b *testing.B) {
		req := &types.QueryGetBalanceForTokenRequest{
			CollectionId: "1",
			Address:      bob,
			TokenId:      "32",
			Time:         "1000",
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := suite.app.TokenizationKeeper.GetBalanceForToken(wctx, req); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("DefaultBalance20Approvals", func(b *testing.B) {
		freshUser := sdk.AccAddress([]byte("fresh-default-user-1")).String()
		req := &types.QueryGetBalanceForTokenRequest{
			CollectionId: "1",
			Address:      freshUser,
			TokenId:      "5",
			Time:         "1000",
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := suite.app.TokenizationKeeper.GetBalanceForToken(wctx, req); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkQuerierGetBalanceForToken(b *testing.B) {
	suite, ctx, _, _ := setupQueryPerfFixture(b)
	wctx := sdk.WrapSDKContext(ctx)
	querier := keeper.NewQuerier(suite.app.TokenizationKeeper)

	b.Run("Stored64Balances", func(b *testing.B) {
		req := &types.QueryGetBalanceForTokenRequest{
			CollectionId: "1",
			Address:      bob,
			TokenId:      "32",
			Time:         "1000",
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := querier.GetBalanceForToken(wctx, req); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("DefaultBalance20Approvals", func(b *testing.B) {
		freshUser := sdk.AccAddress([]byte("fresh-default-user-1")).String()
		req := &types.QueryGetBalanceForTokenRequest{
			CollectionId: "1",
			Address:      freshUser,
			TokenId:      "5",
			Time:         "1000",
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := querier.GetBalanceForToken(wctx, req); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkKeeperGetWrappableBalances(b *testing.B) {
	suite, ctx, _, denom := setupQueryPerfFixture(b)
	wctx := sdk.WrapSDKContext(ctx)

	b.Run("Stored64Balances_3SideB", func(b *testing.B) {
		req := &types.QueryGetWrappableBalancesRequest{
			Denom:   denom,
			Address: bob,
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := suite.app.TokenizationKeeper.GetWrappableBalances(wctx, req); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("DefaultBalance20Approvals_3SideB", func(b *testing.B) {
		freshUser := sdk.AccAddress([]byte("fresh-default-user-1")).String()
		req := &types.QueryGetWrappableBalancesRequest{
			Denom:   denom,
			Address: freshUser,
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := suite.app.TokenizationKeeper.GetWrappableBalances(wctx, req); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkQuerierGetWrappableBalances(b *testing.B) {
	suite, ctx, _, denom := setupQueryPerfFixture(b)
	wctx := sdk.WrapSDKContext(ctx)
	querier := keeper.NewQuerier(suite.app.TokenizationKeeper)

	b.Run("Stored64Balances_3SideB", func(b *testing.B) {
		req := &types.QueryGetWrappableBalancesRequest{
			Denom:   denom,
			Address: bob,
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := querier.GetWrappableBalances(wctx, req); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("DefaultBalance20Approvals_3SideB", func(b *testing.B) {
		freshUser := sdk.AccAddress([]byte("fresh-default-user-1")).String()
		req := &types.QueryGetWrappableBalancesRequest{
			Denom:   denom,
			Address: freshUser,
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := querier.GetWrappableBalances(wctx, req); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkUpdateUserApprovals_ChangedOnlyJSON(b *testing.B) {
	suite := new(TestSuite)
	suite.SetT(&testing.T{})
	suite.SetupTest()
	ctx := suite.ctx
	wctx := sdk.WrapSDKContext(ctx)

	collectionsToCreate := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	if err := CreateCollections(suite, wctx, collectionsToCreate); err != nil {
		b.Fatal(err)
	}

	const numApprovals = 50
	makeOutgoing := func(editLastEnd uint64) []*types.UserOutgoingApproval {
		out := make([]*types.UserOutgoingApproval, numApprovals)
		for i := 0; i < numApprovals; i++ {
			endId := uint64(i + 1)
			if i == numApprovals-1 {
				endId = editLastEnd
			}
			out[i] = &types.UserOutgoingApproval{
				ToListId:          "All",
				InitiatedByListId: "All",
				TransferTimes:     GetFullUintRanges(),
				TokenIds:          []*types.UintRange{{Start: sdkmath.NewUint(uint64(i + 1)), End: sdkmath.NewUint(endId)}},
				OwnershipTimes:    GetFullUintRanges(),
				ApprovalId:        fmt.Sprintf("out-approval-%d", i),
				ApprovalCriteria:  &types.OutgoingApprovalCriteria{},
			}
		}
		return out
	}
	makeIncoming := func(editLastEnd uint64) []*types.UserIncomingApproval {
		in := make([]*types.UserIncomingApproval, numApprovals)
		for i := 0; i < numApprovals; i++ {
			endId := uint64(i + 1)
			if i == numApprovals-1 {
				endId = editLastEnd
			}
			in[i] = &types.UserIncomingApproval{
				FromListId:        "All",
				InitiatedByListId: "All",
				TransferTimes:     GetFullUintRanges(),
				TokenIds:          []*types.UintRange{{Start: sdkmath.NewUint(uint64(i + 1)), End: sdkmath.NewUint(endId)}},
				OwnershipTimes:    GetFullUintRanges(),
				ApprovalId:        fmt.Sprintf("in-approval-%d", i),
				ApprovalCriteria:  &types.IncomingApprovalCriteria{},
			}
		}
		return in
	}

	_, err := suite.msgServer.UpdateUserApprovals(wctx, &types.MsgUpdateUserApprovals{
		Creator:                 bob,
		CollectionId:            sdkmath.NewUint(1),
		UpdateOutgoingApprovals: true,
		OutgoingApprovals:       makeOutgoing(numApprovals),
		UpdateIncomingApprovals: true,
		IncomingApprovals:       makeIncoming(numApprovals),
	})
	if err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		iterCtx, _ := ctx.CacheContext()
		iterCtx = iterCtx.WithEventManager(sdk.NewEventManager())
		_, err := suite.msgServer.UpdateUserApprovals(sdk.WrapSDKContext(iterCtx), &types.MsgUpdateUserApprovals{
			Creator:                 bob,
			CollectionId:            sdkmath.NewUint(1),
			UpdateOutgoingApprovals: true,
			OutgoingApprovals:       makeOutgoing(numApprovals + 10),
			UpdateIncomingApprovals: true,
			IncomingApprovals:       makeIncoming(numApprovals + 10),
		})
		if err != nil {
			b.Fatal(err)
		}
	}
}

// =============================================================================
// Differential Parity Tests: Querier vs Keeper (Target #2) & UpdateUserApprovals (Target #6)
// =============================================================================

func assertQueryParity[Resp any](t *testing.T, name string, wantResp Resp, wantErr error, gotResp Resp, gotErr error) {
	t.Helper()
	if wantErr != nil {
		require.Error(t, gotErr, "%s: expected error %v", name, wantErr)
		require.Equal(t, wantErr.Error(), gotErr.Error(), "%s: error text mismatch", name)
		return
	}
	require.NoError(t, gotErr, "%s: unexpected error", name)
	require.Equal(t, wantResp, gotResp, "%s: response mismatch", name)
}

func TestQuerierVsKeeper_GetBalanceForToken_DifferentialParity(t *testing.T) {
	suite := new(TestSuite)
	suite.SetT(t)
	suite.SetupTest()
	ctx := suite.ctx
	wctx := sdk.WrapSDKContext(ctx)
	k := suite.app.TokenizationKeeper
	q := keeper.NewQuerier(k)

	collectionsToCreate := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	collectionsToCreate[0].AliasPathsToAdd = []*types.AliasPathAddObject{
		{
			Denom: "paritycoin",
			Conversion: &types.ConversionWithoutDenom{
				SideA: &types.ConversionSideA{Amount: sdkmath.NewUint(1)},
				SideB: []*types.Balance{
					{
						Amount:         sdkmath.NewUint(1),
						TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
						OwnershipTimes: GetFullUintRanges(),
					},
				},
			},
			Symbol:     "PARITY",
			DenomUnits: []*types.DenomUnit{{Decimals: sdkmath.NewUint(6), Symbol: "paritycoin", IsDefaultDisplay: true}},
		},
	}
	require.NoError(t, CreateCollections(suite, wctx, collectionsToCreate))

	col, found := k.GetCollectionFromStore(ctx, sdkmath.NewUint(1))
	require.True(t, found)

	// Configure DefaultBalances with default approvals and default balance ranges.
	col.DefaultBalances = &types.UserBalanceStore{
		Balances: []*types.Balance{
			{
				Amount:         sdkmath.NewUint(42),
				TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(10), End: sdkmath.NewUint(20)}, {Start: sdkmath.NewUint(math.MaxUint64), End: sdkmath.NewUint(math.MaxUint64)}},
				OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(100), End: sdkmath.NewUint(500)}, {Start: sdkmath.NewUint(1000), End: sdkmath.NewUint(math.MaxUint64)}},
			},
		},
		OutgoingApprovals: []*types.UserOutgoingApproval{
			{
				ToListId:          "All",
				InitiatedByListId: "All",
				TransferTimes:     GetFullUintRanges(),
				TokenIds:          GetFullUintRanges(),
				OwnershipTimes:    GetFullUintRanges(),
				ApprovalId:        "def-out-1",
				ApprovalCriteria:  &types.OutgoingApprovalCriteria{},
			},
		},
		IncomingApprovals: []*types.UserIncomingApproval{
			{
				FromListId:        "All",
				InitiatedByListId: "All",
				TransferTimes:     GetFullUintRanges(),
				TokenIds:          GetFullUintRanges(),
				OwnershipTimes:    GetFullUintRanges(),
				ApprovalId:        "def-in-1",
				ApprovalCriteria:  &types.IncomingApprovalCriteria{},
			},
		},
	}
	require.NoError(t, k.SetCollectionInStore(ctx, col, true))

	// Give bob multi-range stored balances including boundary timestamps.
	require.NoError(t, k.SetBalanceForAddress(ctx, col, bob, &types.UserBalanceStore{
		Balances: []*types.Balance{
			{
				Amount:         sdkmath.NewUint(7),
				TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(5)}},
				OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1000)}},
			},
			{
				Amount:         sdkmath.NewUint(99),
				TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(5)}},
				OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(1001), End: sdkmath.NewUint(math.MaxUint64)}},
			},
		},
	}))

	// Give signer an intentionally corrupt overlapping balance to verify identical error parity.
	require.NoError(t, k.SetBalanceForAddress(ctx, col, signer, &types.UserBalanceStore{
		Balances: []*types.Balance{
			{
				Amount:         sdkmath.NewUint(5),
				TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(5)}},
				OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(100)}},
			},
			{
				Amount:         sdkmath.NewUint(8),
				TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(3), End: sdkmath.NewUint(7)}},
				OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(50), End: sdkmath.NewUint(150)}},
			},
		},
	}))

	// Add a cosmos wrapper path address so we verify reserved/wrapping addresses do not inherit defaults.
	wrapperAddr := sdk.AccAddress([]byte("wrapper-path-address")).String()
	col.CosmosCoinWrapperPaths = append(col.CosmosCoinWrapperPaths, &types.CosmosCoinWrapperPath{
		Denom:   "paritywrap",
		Address: wrapperAddr,
	})
	require.NoError(t, k.SetCollectionInStore(ctx, col, true))
	aliasPathAddr := wrapperAddr

	freshDefaultUser := sdk.AccAddress([]byte("fresh-default-bal-01")).String()
	_, hasStored := k.GetUserBalanceFromStore(ctx, keeper.ConstructBalanceKey(freshDefaultUser, col.CollectionId))
	require.False(t, hasStored, "freshDefaultUser must hit the DefaultBalances fallback path")

	requests := []struct {
		name string
		req  *types.QueryGetBalanceForTokenRequest
	}{
		{"nil_req", nil},
		{"bad_collection_id", &types.QueryGetBalanceForTokenRequest{CollectionId: "abc", Address: bob, TokenId: "1"}},
		{"bad_token_id", &types.QueryGetBalanceForTokenRequest{CollectionId: "1", Address: bob, TokenId: "-5"}},
		{"bad_time", &types.QueryGetBalanceForTokenRequest{CollectionId: "1", Address: bob, TokenId: "1", Time: "notnum"}},
		{"missing_collection", &types.QueryGetBalanceForTokenRequest{CollectionId: "999", Address: bob, TokenId: "1"}},
		{"bad_address", &types.QueryGetBalanceForTokenRequest{CollectionId: "1", Address: "not-an-address", TokenId: "1"}},
		{"stored_hit_time1", &types.QueryGetBalanceForTokenRequest{CollectionId: "1", Address: bob, TokenId: "3", Time: "500"}},
		{"stored_hit_time2", &types.QueryGetBalanceForTokenRequest{CollectionId: "1", Address: bob, TokenId: "3", Time: "1001"}},
		{"stored_hit_default_time_empty", &types.QueryGetBalanceForTokenRequest{CollectionId: "1", Address: bob, TokenId: "3", Time: ""}},
		{"stored_hit_default_time_zero", &types.QueryGetBalanceForTokenRequest{CollectionId: "1", Address: bob, TokenId: "3", Time: "0"}},
		{"stored_miss_token", &types.QueryGetBalanceForTokenRequest{CollectionId: "1", Address: bob, TokenId: "99", Time: "500"}},
		{"default_hit", &types.QueryGetBalanceForTokenRequest{CollectionId: "1", Address: freshDefaultUser, TokenId: "15", Time: "250"}},
		{"default_hit_maxuint64", &types.QueryGetBalanceForTokenRequest{CollectionId: "1", Address: freshDefaultUser, TokenId: fmt.Sprintf("%d", uint64(math.MaxUint64)), Time: fmt.Sprintf("%d", uint64(math.MaxUint64))}},
		{"default_miss_time_gap", &types.QueryGetBalanceForTokenRequest{CollectionId: "1", Address: freshDefaultUser, TokenId: "15", Time: "750"}},
		{"mint_address", &types.QueryGetBalanceForTokenRequest{CollectionId: "1", Address: "Mint", TokenId: "10", Time: "250"}},
		{"total_address", &types.QueryGetBalanceForTokenRequest{CollectionId: "1", Address: "Total", TokenId: "1", Time: "250"}},
		{"alias_path_address_no_defaults", &types.QueryGetBalanceForTokenRequest{CollectionId: "1", Address: aliasPathAddr, TokenId: "15", Time: "250"}},
		{"corrupt_overlap_error_parity", &types.QueryGetBalanceForTokenRequest{CollectionId: "1", Address: signer, TokenId: "4", Time: "75"}},
		{"corrupt_non_overlap_ok", &types.QueryGetBalanceForTokenRequest{CollectionId: "1", Address: signer, TokenId: "1", Time: "10"}},
	}

	for _, tc := range requests {
		wantResp, wantErr := k.GetBalanceForToken(wctx, tc.req)
		gotResp, gotErr := q.GetBalanceForToken(wctx, tc.req)
		assertQueryParity(t, tc.name, wantResp, wantErr, gotResp, gotErr)
	}

	// Verify Keeper.GetBalanceForToken (called by EVM precompile) still consumes gas on finite gas meter.
	finiteCtx := ctx.WithGasMeter(storetypes.NewGasMeter(10_000_000))
	resp, err := k.GetBalanceForToken(sdk.WrapSDKContext(finiteCtx), &types.QueryGetBalanceForTokenRequest{
		CollectionId: "1", Address: bob, TokenId: "3", Time: "500",
	})
	require.NoError(t, err)
	require.Equal(t, "7", resp.Balance)
	require.Greater(t, finiteCtx.GasMeter().GasConsumed(), storetypes.Gas(0))

	// Verify end-to-end gRPC QueryServer registration and delegation via QueryClient.
	queryHelper := baseapp.NewQueryServerTestHelper(ctx, suite.app.AppCodec().InterfaceRegistry())
	types.RegisterQueryServer(queryHelper, q)
	qc := types.NewQueryClient(queryHelper)

	grpcBalResp, err := qc.GetBalanceForToken(wctx, &types.QueryGetBalanceForTokenRequest{
		CollectionId: "1", Address: freshDefaultUser, TokenId: "15", Time: "250",
	})
	require.NoError(t, err)
	require.Equal(t, "42", grpcBalResp.Balance)

	// Delegated RPC (GetCollection) routes transparently to embedded *Keeper.
	grpcColResp, err := qc.GetCollection(wctx, &types.QueryGetCollectionRequest{CollectionId: "1"})
	require.NoError(t, err)
	require.Equal(t, sdkmath.NewUint(1), grpcColResp.Collection.CollectionId)
}

func TestQuerierVsKeeper_GetWrappableBalances_DifferentialParity(t *testing.T) {
	suite := new(TestSuite)
	suite.SetT(t)
	suite.SetupTest()
	ctx := suite.ctx
	wctx := sdk.WrapSDKContext(ctx)
	k := suite.app.TokenizationKeeper
	q := keeper.NewQuerier(k)

	collectionsToCreate := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	collectionsToCreate[0].AliasPathsToAdd = []*types.AliasPathAddObject{
		{
			Denom: "wraptest",
			Conversion: &types.ConversionWithoutDenom{
				SideA: &types.ConversionSideA{Amount: sdkmath.NewUint(3)},
				SideB: []*types.Balance{
					{
						Amount:         sdkmath.NewUint(2),
						TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(4)}},
						OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(100)}},
					},
				},
			},
			Symbol:     "WRAPTEST",
			DenomUnits: []*types.DenomUnit{{Decimals: sdkmath.NewUint(6), Symbol: "wraptest", IsDefaultDisplay: true}},
		},
	}
	require.NoError(t, CreateCollections(suite, wctx, collectionsToCreate))

	col, found := k.GetCollectionFromStore(ctx, sdkmath.NewUint(1))
	require.True(t, found)

	// Add synthetic multi-SideB, overflow, zero-amount, and empty-range alias paths directly in store
	// to test every branch of calculateMaxWrappableAmount vs calculateMaxWrappableAmountFast.
	twoPow130 := sdkmath.NewUintFromBigInt(new(big.Int).Lsh(big.NewInt(1), 130))
	col.AliasPaths = append(col.AliasPaths,
		&types.AliasPath{
			Denom: "multisideb",
			Conversion: &types.ConversionWithoutDenom{
				SideA: &types.ConversionSideA{Amount: sdkmath.NewUint(5)},
				SideB: []*types.Balance{
					{
						Amount:         sdkmath.NewUint(2),
						TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(2)}},
						OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(200)}},
					},
					{
						Amount:         sdkmath.NewUint(3),
						TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(3), End: sdkmath.NewUint(5)}},
						OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(200)}},
					},
				},
			},
		},
		&types.AliasPath{
			Denom: "overflowpath",
			Conversion: &types.ConversionWithoutDenom{
				SideA: &types.ConversionSideA{Amount: twoPow130},
				SideB: []*types.Balance{
					{
						Amount:         sdkmath.NewUint(1),
						TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(10), End: sdkmath.NewUint(10)}},
						OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
					},
				},
			},
		},
		&types.AliasPath{
			Denom: "emptysideb",
			Conversion: &types.ConversionWithoutDenom{
				SideA: &types.ConversionSideA{Amount: sdkmath.NewUint(1)},
				SideB: []*types.Balance{},
			},
		},
		&types.AliasPath{
			Denom: "zerosidebamt",
			Conversion: &types.ConversionWithoutDenom{
				SideA: &types.ConversionSideA{Amount: sdkmath.NewUint(1)},
				SideB: []*types.Balance{
					{
						Amount:         sdkmath.NewUint(0),
						TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
						OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
					},
				},
			},
		},
		&types.AliasPath{
			Denom: "emptyrange",
			Conversion: &types.ConversionWithoutDenom{
				SideA: &types.ConversionSideA{Amount: sdkmath.NewUint(1)},
				SideB: []*types.Balance{
					{
						Amount:         sdkmath.NewUint(1),
						TokenIds:       []*types.UintRange{},
						OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
					},
				},
			},
		},
		&types.AliasPath{
			Denom: "maxuint64path",
			Conversion: &types.ConversionWithoutDenom{
				SideA: &types.ConversionSideA{Amount: sdkmath.NewUint(2)},
				SideB: []*types.Balance{
					{
						Amount:         sdkmath.NewUint(1),
						TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(2)}},
						OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(0), End: sdkmath.NewUint(math.MaxUint64)}},
					},
				},
			},
		},
	)
	col.DefaultBalances = &types.UserBalanceStore{
		Balances: []*types.Balance{
			{
				Amount:         sdkmath.NewUint(12),
				TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(5)}},
				OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(200)}},
			},
		},
	}
	require.NoError(t, k.SetCollectionInStore(ctx, col, true))

	// Set bob's balances as a 2D partition covering [1..4] x [1..100] and [1..5] x [1..200] AND overflow token 10 AND maxuint64 partition.
	require.NoError(t, k.SetBalanceForAddress(ctx, col, bob, &types.UserBalanceStore{
		Balances: []*types.Balance{
			{
				Amount:         sdkmath.NewUint(10),
				TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(2)}},
				OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(0), End: sdkmath.NewUint(50)}},
			},
			{
				Amount:         sdkmath.NewUint(6),
				TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(2)}},
				OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(51), End: sdkmath.NewUint(math.MaxUint64)}},
			},
			{
				Amount:         sdkmath.NewUint(9),
				TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(3), End: sdkmath.NewUint(5)}},
				OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(200)}},
			},
			{
				Amount:         twoPow130,
				TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(10), End: sdkmath.NewUint(10)}},
				OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
			},
		},
	}))

	// Set signer's balances with a partial uncovered gap (missing tokenId 3 for time [51..100]).
	require.NoError(t, k.SetBalanceForAddress(ctx, col, signer, &types.UserBalanceStore{
		Balances: []*types.Balance{
			{
				Amount:         sdkmath.NewUint(20),
				TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(2)}},
				OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(100)}},
			},
			{
				Amount:         sdkmath.NewUint(20),
				TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(3), End: sdkmath.NewUint(4)}},
				OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(50)}},
			},
		},
	}))

	freshDefaultUser := sdk.AccAddress([]byte("fresh-default-wrap-1")).String()
	_, hasStored := k.GetUserBalanceFromStore(ctx, keeper.ConstructBalanceKey(freshDefaultUser, col.CollectionId))
	require.False(t, hasStored, "freshDefaultUser must hit the DefaultBalances fallback path")

	reqs := []struct {
		name string
		req  *types.QueryGetWrappableBalancesRequest
	}{
		{"nil_req", nil},
		{"bad_prefix", &types.QueryGetWrappableBalancesRequest{Denom: "ubadge", Address: bob}},
		{"missing_parts", &types.QueryGetWrappableBalancesRequest{Denom: keeper.AliasDenomPrefix + "1", Address: bob}},
		{"bad_coll_id", &types.QueryGetWrappableBalancesRequest{Denom: keeper.AliasDenomPrefix + "xyz:wraptest", Address: bob}},
		{"missing_coll", &types.QueryGetWrappableBalancesRequest{Denom: keeper.AliasDenomPrefix + "999:wraptest", Address: bob}},
		{"missing_path", &types.QueryGetWrappableBalancesRequest{Denom: keeper.AliasDenomPrefix + "1:nope", Address: bob}},
		{"partition_covered_bob", &types.QueryGetWrappableBalancesRequest{Denom: keeper.AliasDenomPrefix + "1:wraptest", Address: bob}},
		{"partial_gap_signer", &types.QueryGetWrappableBalancesRequest{Denom: keeper.AliasDenomPrefix + "1:wraptest", Address: signer}},
		{"default_balance_fresh", &types.QueryGetWrappableBalancesRequest{Denom: keeper.AliasDenomPrefix + "1:wraptest", Address: freshDefaultUser}},
		{"multi_sideb_bob", &types.QueryGetWrappableBalancesRequest{Denom: keeper.AliasDenomPrefix + "1:multisideb", Address: bob}},
		{"multi_sideb_fresh", &types.QueryGetWrappableBalancesRequest{Denom: keeper.AliasDenomPrefix + "1:multisideb", Address: freshDefaultUser}},
		{"overflow_bob", &types.QueryGetWrappableBalancesRequest{Denom: keeper.AliasDenomPrefix + "1:overflowpath", Address: bob}},
		{"empty_sideb", &types.QueryGetWrappableBalancesRequest{Denom: keeper.AliasDenomPrefix + "1:emptysideb", Address: bob}},
		{"zero_sideb_amt", &types.QueryGetWrappableBalancesRequest{Denom: keeper.AliasDenomPrefix + "1:zerosidebamt", Address: bob}},
		{"empty_range_sideb", &types.QueryGetWrappableBalancesRequest{Denom: keeper.AliasDenomPrefix + "1:emptyrange", Address: bob}},
		{"maxuint64_partition_bob", &types.QueryGetWrappableBalancesRequest{Denom: keeper.AliasDenomPrefix + "1:maxuint64path", Address: bob}},
		{"mint_address", &types.QueryGetWrappableBalancesRequest{Denom: keeper.AliasDenomPrefix + "1:wraptest", Address: "Mint"}},
		{"total_address", &types.QueryGetWrappableBalancesRequest{Denom: keeper.AliasDenomPrefix + "1:wraptest", Address: "Total"}},
	}

	for _, tc := range reqs {
		wantResp, wantErr := k.GetWrappableBalances(wctx, tc.req)
		gotResp, gotErr := q.GetWrappableBalances(wctx, tc.req)
		assertQueryParity(t, tc.name, wantResp, wantErr, gotResp, gotErr)
	}

	// 200 randomized 2D balance/path configurations testing exact parity across
	// partial coverage, multi-rect tiling, overlapping user balances, and multi-SideB paths.
	rng := rand.New(rand.NewSource(61002))
	randRange := func(maxV int) *types.UintRange {
		a := uint64(rng.Intn(maxV) + 1)
		b := a + uint64(rng.Intn(maxV-int(a)+1))
		return &types.UintRange{Start: sdkmath.NewUint(a), End: sdkmath.NewUint(b)}
	}
	for iter := 0; iter < 200; iter++ {
		iterCtx, _ := ctx.CacheContext()
		iterWctx := sdk.WrapSDKContext(iterCtx)

		numUser := rng.Intn(6)
		userBals := make([]*types.Balance, numUser)
		for i := 0; i < numUser; i++ {
			userBals[i] = &types.Balance{
				Amount:         sdkmath.NewUint(uint64(rng.Intn(20))),
				TokenIds:       []*types.UintRange{randRange(8)},
				OwnershipTimes: []*types.UintRange{randRange(8)},
			}
		}

		numSideB := rng.Intn(3) + 1
		sideB := make([]*types.Balance, numSideB)
		for i := 0; i < numSideB; i++ {
			sideB[i] = &types.Balance{
				Amount:         sdkmath.NewUint(uint64(rng.Intn(5) + 1)),
				TokenIds:       []*types.UintRange{randRange(6)},
				OwnershipTimes: []*types.UintRange{randRange(6)},
			}
		}

		colCopy, _ := k.GetCollectionFromStore(iterCtx, sdkmath.NewUint(1))
		colCopy.AliasPaths = []*types.AliasPath{
			{
				Denom: "randpath",
				Conversion: &types.ConversionWithoutDenom{
					SideA: &types.ConversionSideA{Amount: sdkmath.NewUint(uint64(rng.Intn(7) + 1))},
					SideB: sideB,
				},
			},
		}
		require.NoError(t, k.SetCollectionInStore(iterCtx, colCopy, true))
		require.NoError(t, k.SetBalanceForAddress(iterCtx, colCopy, bob, &types.UserBalanceStore{Balances: userBals}))

		req := &types.QueryGetWrappableBalancesRequest{
			Denom:   keeper.AliasDenomPrefix + "1:randpath",
			Address: bob,
		}
		wantResp, wantErr := k.GetWrappableBalances(iterWctx, req)
		gotResp, gotErr := q.GetWrappableBalances(iterWctx, req)
		assertQueryParity(t, fmt.Sprintf("rand_%d", iter), wantResp, wantErr, gotResp, gotErr)
	}
}

func TestUpdateUserApprovals_ChangedOnlyJSON_EventAndGasParity(t *testing.T) {
	suite := new(TestSuite)
	suite.SetT(t)
	suite.SetupTest()
	ctx := suite.ctx
	wctx := sdk.WrapSDKContext(ctx)

	collectionsToCreate := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	require.NoError(t, CreateCollections(suite, wctx, collectionsToCreate))

	mkOut := func(id string, endId uint64) *types.UserOutgoingApproval {
		return &types.UserOutgoingApproval{
			ToListId:          "All",
			InitiatedByListId: "All",
			TransferTimes:     GetFullUintRanges(),
			TokenIds:          []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(endId)}},
			OwnershipTimes:    GetFullUintRanges(),
			ApprovalId:        id,
			ApprovalCriteria:  &types.OutgoingApprovalCriteria{},
		}
	}
	mkIn := func(id string, endId uint64) *types.UserIncomingApproval {
		return &types.UserIncomingApproval{
			FromListId:        "All",
			InitiatedByListId: "All",
			TransferTimes:     GetFullUintRanges(),
			TokenIds:          []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(endId)}},
			OwnershipTimes:    GetFullUintRanges(),
			ApprovalId:        id,
			ApprovalCriteria:  &types.IncomingApprovalCriteria{},
		}
	}

	// Seed initial approvals (unchanged, to-edit, to-delete).
	_, err := suite.msgServer.UpdateUserApprovals(wctx, &types.MsgUpdateUserApprovals{
		Creator:                 bob,
		CollectionId:            sdkmath.NewUint(1),
		UpdateOutgoingApprovals: true,
		OutgoingApprovals:       []*types.UserOutgoingApproval{mkOut("out-keep", 1), mkOut("out-edit", 2), mkOut("out-del", 3)},
		UpdateIncomingApprovals: true,
		IncomingApprovals:       []*types.UserIncomingApproval{mkIn("in-keep", 1), mkIn("in-edit", 2), mkIn("in-del", 3)},
	})
	require.NoError(t, err)

	// Snapshot stored existing approvals before the update.
	col, _ := suite.app.TokenizationKeeper.GetCollectionFromStore(ctx, sdkmath.NewUint(1))
	balBefore, _, err := suite.app.TokenizationKeeper.GetBalanceOrApplyDefaultReadOnly(ctx, col, bob)
	require.NoError(t, err)

	// Perform mixed update: keep 1, edit 1, delete 1, create 1 for both outgoing and incoming.
	updateCtx, _ := ctx.CacheContext()
	updateCtx = updateCtx.WithEventManager(sdk.NewEventManager())
	resp, err := suite.msgServer.UpdateUserApprovals(sdk.WrapSDKContext(updateCtx), &types.MsgUpdateUserApprovals{
		Creator:                 bob,
		CollectionId:            sdkmath.NewUint(1),
		UpdateOutgoingApprovals: true,
		OutgoingApprovals:       []*types.UserOutgoingApproval{mkOut("out-keep", 1), mkOut("out-edit", 20), mkOut("out-new", 4)},
		UpdateIncomingApprovals: true,
		IncomingApprovals:       []*types.UserIncomingApproval{mkIn("in-keep", 1), mkIn("in-edit", 20), mkIn("in-new", 4)},
	})
	require.NoError(t, err)
	require.Len(t, resp.OutgoingChanges, 3)
	require.Len(t, resp.IncomingChanges, 3)

	// Compute reference approvalChange events using full BuildOutgoing/IncomingApprovalJSONMap merge.
	balAfter, _, err := suite.app.TokenizationKeeper.GetBalanceOrApplyDefaultReadOnly(updateCtx, col, bob)
	require.NoError(t, err)

	refCtx, _ := ctx.CacheContext()
	refCtx = refCtx.WithEventManager(sdk.NewEventManager())

	refOutJSON := keeper.BuildOutgoingApprovalJSONMap(balAfter.OutgoingApprovals)
	for k, v := range keeper.BuildOutgoingApprovalJSONMap(balBefore.OutgoingApprovals) {
		if _, ok := refOutJSON[k]; !ok {
			refOutJSON[k] = v
		}
	}
	keeper.EmitApprovalChangeEventsWithJSON(refCtx, sdkmath.NewUint(1), bob, resp.OutgoingChanges, refOutJSON)

	refInJSON := keeper.BuildIncomingApprovalJSONMap(balAfter.IncomingApprovals)
	for k, v := range keeper.BuildIncomingApprovalJSONMap(balBefore.IncomingApprovals) {
		if _, ok := refInJSON[k]; !ok {
			refInJSON[k] = v
		}
	}
	keeper.EmitApprovalChangeEventsWithJSON(refCtx, sdkmath.NewUint(1), bob, resp.IncomingChanges, refInJSON)

	// Extract approvalChange events emitted by UpdateUserApprovals and assert byte-for-byte parity.
	var gotChangeEvents sdk.Events
	for _, ev := range updateCtx.EventManager().Events() {
		if ev.Type == "approvalChange" {
			gotChangeEvents = append(gotChangeEvents, ev)
		}
	}
	require.Equal(t, refCtx.EventManager().Events(), gotChangeEvents, "approvalChange events must be byte-for-byte identical")

	// Also verify no-op update emits zero approvalChange events.
	noopCtx, _ := ctx.CacheContext()
	noopCtx = noopCtx.WithEventManager(sdk.NewEventManager())
	noopResp, err := suite.msgServer.UpdateUserApprovals(sdk.WrapSDKContext(noopCtx), &types.MsgUpdateUserApprovals{
		Creator:                 bob,
		CollectionId:            sdkmath.NewUint(1),
		UpdateOutgoingApprovals: true,
		OutgoingApprovals:       []*types.UserOutgoingApproval{mkOut("out-keep", 1), mkOut("out-edit", 2), mkOut("out-del", 3)},
		UpdateIncomingApprovals: true,
		IncomingApprovals:       []*types.UserIncomingApproval{mkIn("in-keep", 1), mkIn("in-edit", 2), mkIn("in-del", 3)},
	})
	require.NoError(t, err)
	require.Empty(t, noopResp.OutgoingChanges)
	require.Empty(t, noopResp.IncomingChanges)
	for _, ev := range noopCtx.EventManager().Events() {
		require.NotEqual(t, "approvalChange", ev.Type)
	}
}
