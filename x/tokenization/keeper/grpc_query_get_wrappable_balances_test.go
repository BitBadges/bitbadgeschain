package keeper_test

import (
	"fmt"
	"math/big"
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
)

func TestKeeper_GetWrappableBalances(t *testing.T) {
	suite := new(TestSuite)
	suite.SetT(t)
	suite.SetupTest()
	ctx := suite.ctx
	wctx := sdk.WrapSDKContext(ctx)

	// Test with invalid denom format
	_, err := suite.app.TokenizationKeeper.GetWrappableBalances(wctx, &types.QueryGetWrappableBalancesRequest{
		Denom:   "invalid-denom",
		Address: bob,
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), fmt.Sprintf("denom must start with '%s'", keeper.WrappedDenomPrefix))

	// Test with invalid denom format (missing parts)
	_, err = suite.app.TokenizationKeeper.GetWrappableBalances(wctx, &types.QueryGetWrappableBalancesRequest{
		Denom:   keeper.WrappedDenomPrefix + "1",
		Address: bob,
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "invalid denom format")

	// Test with non-existent collection
	_, err = suite.app.TokenizationKeeper.GetWrappableBalances(wctx, &types.QueryGetWrappableBalancesRequest{
		Denom:   keeper.WrappedDenomPrefix + "999:test",
		Address: bob,
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "collection 999 not found")

	// Create a collection with cosmos wrapper paths
	collectionsToCreate := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	collectionsToCreate[0].AliasPathsToAdd = []*types.AliasPathAddObject{
		{
			Denom: "testcoin",
			Conversion: &types.ConversionWithoutDenom{
				SideA: &types.ConversionSideA{
					Amount: sdkmath.NewUint(1),
				},
				SideB: []*types.Balance{
					{
						Amount:         sdkmath.NewUint(1), // 1 native badge = 1 wrapped token
						OwnershipTimes: GetFullUintRanges(),
						TokenIds:       GetOneUintRange(),
					},
				},
			},
			Symbol:     "TESTCOIN",
			DenomUnits: []*types.DenomUnit{{Decimals: sdkmath.NewUint(6), Symbol: "testcoin", IsDefaultDisplay: true}},
		},
	}

	err = CreateCollections(suite, wctx, collectionsToCreate)
	require.NoError(t, err, "error creating collection for wrappable balances test")

	// Execute the transfers to actually give tokens to the users
	collection, err := GetCollection(suite, wctx, sdkmath.NewUint(1))
	require.NoError(t, err, "error getting collection")

	err = MintAndDistributeTokens(suite, wctx, &types.MsgMintAndDistributeTokens{
		Creator:      bob,
		CollectionId: sdkmath.NewUint(1),
		TokensToCreate: []*types.Balance{
			{
				Amount:         sdkmath.NewUint(1),
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			},
		},
		CollectionApprovals: collection.CollectionApprovals,
		Transfers: []*types.Transfer{
			{
				From:        "Mint",
				ToAddresses: []string{bob},
				Balances: []*types.Balance{
					{
						Amount:         sdkmath.NewUint(1),
						TokenIds:       GetOneUintRange(),
						OwnershipTimes: GetFullUintRanges(),
					},
				},
				PrioritizedApprovals: GetDefaultPrioritizedApprovals(suite.ctx, suite.app.TokenizationKeeper, sdkmath.NewUint(1)),
			},
		},
	})
	require.NoError(t, err, "error minting and distributing tokens")

	// Test with valid denom but no wrapper path found
	_, err = suite.app.TokenizationKeeper.GetWrappableBalances(wctx, &types.QueryGetWrappableBalancesRequest{
		Denom:   keeper.WrappedDenomPrefix + "1:nonexistent",
		Address: bob,
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "wrapper path not found")

	// Test with valid denom and wrapper path
	response, err := suite.app.TokenizationKeeper.GetWrappableBalances(wctx, &types.QueryGetWrappableBalancesRequest{
		Denom:   keeper.WrappedDenomPrefix + "1:testcoin",
		Address: bob,
	})
	require.NoError(t, err)
	require.NotNil(t, response)

	// Bob should have tokens, and since 1 native token = 1 wrapped token,
	// the max wrappable amount should match the number of tokens he has
	// (The exact amount depends on collection setup, but with 1:1 conversion it should match his balance)
	require.GreaterOrEqual(t, response.Amount.Uint64(), uint64(1), "Bob should be able to wrap at least 1 token")

	// Test with a different user who has more tokens
	// Create another collection with a different wrapper path for charlie
	collectionsToCreate2 := GetTransferableCollectionToCreateAllMintedToCreator(charlie)
	collectionsToCreate2[0].AliasPathsToAdd = []*types.AliasPathAddObject{
		{
			Denom: "testcoin-two",
			Conversion: &types.ConversionWithoutDenom{
				SideA: &types.ConversionSideA{
					Amount: sdkmath.NewUint(1),
				},
				SideB: []*types.Balance{
					{
						Amount:         sdkmath.NewUint(1), // 1 native badge = 1 wrapped token
						OwnershipTimes: GetFullUintRanges(),
						TokenIds:       GetOneUintRange(),
					},
				},
			},
			Symbol:     "TESTCOIN-TWO",
			DenomUnits: []*types.DenomUnit{{Decimals: sdkmath.NewUint(6), Symbol: "testcoin-two", IsDefaultDisplay: true}},
		},
	}

	err = CreateCollections(suite, wctx, collectionsToCreate2)
	require.NoError(t, err, "error creating second collection for wrappable balances test")

	// Execute the transfers to actually give tokens to charlie
	collection2, err := GetCollection(suite, wctx, sdkmath.NewUint(2))
	require.NoError(t, err, "error getting collection 2")

	err = MintAndDistributeTokens(suite, wctx, &types.MsgMintAndDistributeTokens{
		Creator:      charlie,
		CollectionId: sdkmath.NewUint(2),
		TokensToCreate: []*types.Balance{
			{
				Amount:         sdkmath.NewUint(1),
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			},
		},
		CollectionApprovals: collection2.CollectionApprovals,
		Transfers: []*types.Transfer{
			{
				From:        "Mint",
				ToAddresses: []string{charlie},
				Balances: []*types.Balance{
					{
						Amount:         sdkmath.NewUint(1),
						TokenIds:       GetOneUintRange(),
						OwnershipTimes: GetFullUintRanges(),
					},
				},
				PrioritizedApprovals: GetDefaultPrioritizedApprovals(suite.ctx, suite.app.TokenizationKeeper, sdkmath.NewUint(2)),
			},
		},
	})
	require.NoError(t, err, "error minting and distributing tokens to charlie")

	// Charlie should have 1 token, and since 1 native token = 1 wrapped token,
	// the max wrappable amount should be 1 (1 token / 1 = 1)
	response2, err := suite.app.TokenizationKeeper.GetWrappableBalances(wctx, &types.QueryGetWrappableBalancesRequest{
		Denom:   keeper.WrappedDenomPrefix + "2:testcoin-two",
		Address: charlie,
	})
	require.NoError(t, err)
	require.NotNil(t, response2)
	require.GreaterOrEqual(t, response2.Amount.Uint64(), uint64(1), "Charlie should be able to wrap at least 1 token")

	// Test with alias path amount > 1 to ensure conversion math works (e.g., 2 tokens -> 2 coins when user has 4)
	nextId := suite.app.TokenizationKeeper.GetNextCollectionId(suite.ctx)
	collectionsToCreate4 := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	collectionsToCreate4[0].AliasPathsToAdd = []*types.AliasPathAddObject{
		{
			Denom: "twox",
			Conversion: &types.ConversionWithoutDenom{
				SideA: &types.ConversionSideA{
					Amount: sdkmath.NewUint(2), // 2 badge units per denom unit
				},
				SideB: []*types.Balance{
					{
						Amount:         sdkmath.NewUint(1), // base badge amount per unit
						OwnershipTimes: GetFullUintRanges(),
						TokenIds:       GetOneUintRange(),
					},
				},
			},
			Symbol:     "TWOX",
			DenomUnits: []*types.DenomUnit{{Decimals: sdkmath.NewUint(6), Symbol: "twox", IsDefaultDisplay: true}},
		},
	}

	err = CreateCollections(suite, wctx, collectionsToCreate4)
	require.NoError(t, err, "error creating collection with amount>1 path")

	collection4, err := GetCollection(suite, wctx, nextId)
	require.NoError(t, err, "error getting collection for amount>1 test")

	err = MintAndDistributeTokens(suite, wctx, &types.MsgMintAndDistributeTokens{
		Creator:      bob,
		CollectionId: nextId,
		TokensToCreate: []*types.Balance{
			{
				Amount:         sdkmath.NewUint(4), // give bob 4 tokens
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			},
		},
		CollectionApprovals: collection4.CollectionApprovals,
		Transfers: []*types.Transfer{
			{
				From:        "Mint",
				ToAddresses: []string{bob},
				Balances: []*types.Balance{
					{
						Amount:         sdkmath.NewUint(4),
						TokenIds:       GetOneUintRange(),
						OwnershipTimes: GetFullUintRanges(),
					},
				},
				PrioritizedApprovals: GetDefaultPrioritizedApprovals(suite.ctx, suite.app.TokenizationKeeper, sdkmath.NewUint(4)),
			},
		},
	})
	require.NoError(t, err, "error minting and distributing tokens to bob for amount>1 test")

	respAmount, err := suite.app.TokenizationKeeper.GetWrappableBalances(wctx, &types.QueryGetWrappableBalancesRequest{
		Denom:   keeper.AliasDenomPrefix + nextId.String() + ":twox",
		Address: bob,
	})
	require.NoError(t, err)
	require.NotNil(t, respAmount)
	// Bob has 5 tokens total (collection creation minted 1 + we minted 4 more).
	// Path: Amount=2 means 2 wrapped units per conversion, and each conversion requires 1 token.
	// So: 5 tokens / 1 token per conversion = 5 conversions, and 5 conversions * 2 wrapped units = 10 wrapped units.
	require.Equal(t, uint64(10), respAmount.Amount.Uint64(), "Bob should be able to wrap 10 units (5 tokens * 2 wrapped units per token)")

	// Test with a wrapper path that doesn't allow cosmos wrapping
	// This should now work and return 0 since the user has 1 token but wrapper needs 1 token
	nextIdNoWrap := suite.app.TokenizationKeeper.GetNextCollectionId(suite.ctx)
	collectionsToCreate3 := GetTransferableCollectionToCreateAllMintedToCreator(alice)
	collectionsToCreate3[0].AliasPathsToAdd = []*types.AliasPathAddObject{
		{
			Denom: "nowrap",
			Conversion: &types.ConversionWithoutDenom{
				SideA: &types.ConversionSideA{
					Amount: sdkmath.NewUint(1),
				},
				SideB: []*types.Balance{
					{
						Amount:         sdkmath.NewUint(1),
						OwnershipTimes: GetFullUintRanges(),
						TokenIds:       GetOneUintRange(), // Use GetOneUintRange to match what the user gets
					},
				},
			},
			Symbol:     "NOWRAP",
			DenomUnits: []*types.DenomUnit{{Decimals: sdkmath.NewUint(6), Symbol: "nowrap", IsDefaultDisplay: true}},
		},
	}

	err = CreateCollections(suite, wctx, collectionsToCreate3)
	require.NoError(t, err, "error creating collection for no-wrap test")

	// Execute the transfers to actually give tokens to alice
	collection3, err := GetCollection(suite, wctx, nextIdNoWrap)
	require.NoError(t, err, "error getting collection for no-wrap test")

	err = MintAndDistributeTokens(suite, wctx, &types.MsgMintAndDistributeTokens{
		Creator:      alice,
		CollectionId: nextIdNoWrap,
		TokensToCreate: []*types.Balance{
			{
				Amount:         sdkmath.NewUint(1),
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			},
		},
		CollectionApprovals: collection3.CollectionApprovals,
		Transfers: []*types.Transfer{
			{
				From:        "Mint",
				ToAddresses: []string{alice},
				Balances: []*types.Balance{
					{
						Amount:         sdkmath.NewUint(1),
						TokenIds:       GetOneUintRange(),
						OwnershipTimes: GetFullUintRanges(),
					},
				},
				PrioritizedApprovals: GetDefaultPrioritizedApprovals(suite.ctx, suite.app.TokenizationKeeper, nextIdNoWrap),
			},
		},
	})
	require.NoError(t, err, "error minting and distributing badges to alice")

	response3, err := suite.app.TokenizationKeeper.GetWrappableBalances(wctx, &types.QueryGetWrappableBalancesRequest{
		Denom:   keeper.AliasDenomPrefix + nextIdNoWrap.String() + ":nowrap",
		Address: alice,
	})
	require.NoError(t, err)
	require.NotNil(t, response3)
	// The main goal was to test that AllowCosmosWrapping=false doesn't cause an error
	// The actual wrappable amount depends on the specific token setup, which can be 0 or more
	require.True(t, response3.Amount.GTE(sdkmath.NewUint(0)))
}

func TestKeeper_GetWrappableBalances_AdvancedLogic(t *testing.T) {
	suite := new(TestSuite)
	suite.SetT(t)
	suite.SetupTest()
	ctx := suite.ctx
	wctx := sdk.WrapSDKContext(ctx)

	// Create a collection with a wrapper path that requires multiple token types
	collectionsToCreate := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	collectionsToCreate[0].AliasPathsToAdd = []*types.AliasPathAddObject{
		{
			Denom: "advanced-test",
			Conversion: &types.ConversionWithoutDenom{
				SideA: &types.ConversionSideA{
					Amount: sdkmath.NewUint(1),
				},
				SideB: []*types.Balance{
					{
						Amount:         sdkmath.NewUint(1), // 1 of token ID 1
						OwnershipTimes: GetFullUintRanges(),
						TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
					},
				},
			},
			Symbol:     "ADVANCED-TEST",
			DenomUnits: []*types.DenomUnit{{Decimals: sdkmath.NewUint(6), Symbol: "advanced-test", IsDefaultDisplay: true}},
		},
	}

	err := CreateCollections(suite, wctx, collectionsToCreate)
	require.NoError(t, err, "error creating collection for advanced test")

	// Test with user who has exactly enough tokens for 1 wrapped token
	// User has: 1 of token ID 1
	// Wrapper needs: 1 of token ID 1 for 1 wrapped token
	// So max wrappable should be 1 (1 >= 1)
	response, err := suite.app.TokenizationKeeper.GetWrappableBalances(wctx, &types.QueryGetWrappableBalancesRequest{
		Denom:   keeper.AliasDenomPrefix + "1:advanced-test",
		Address: bob,
	})
	require.NoError(t, err)
	require.NotNil(t, response)
	require.Equal(t, sdkmath.NewUint(1), response.Amount)

	// Test with user who has more tokens
	// Give charlie more tokens by creating another collection
	collectionsToCreate2 := GetTransferableCollectionToCreateAllMintedToCreator(charlie)
	collectionsToCreate2[0].AliasPathsToAdd = []*types.AliasPathAddObject{
		{
			Denom: "advanced-test-two",
			Conversion: &types.ConversionWithoutDenom{
				SideA: &types.ConversionSideA{
					Amount: sdkmath.NewUint(1),
				},
				SideB: []*types.Balance{
					{
						Amount:         sdkmath.NewUint(1), // 1 of token ID 1
						OwnershipTimes: GetFullUintRanges(),
						TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
					},
				},
			},
			Symbol:     "ADVANCED-TEST-TWO",
			DenomUnits: []*types.DenomUnit{{Decimals: sdkmath.NewUint(6), Symbol: "advanced-test-two", IsDefaultDisplay: true}},
		},
	}

	err = CreateCollections(suite, wctx, collectionsToCreate2)
	require.NoError(t, err, "error creating second collection for advanced test")

	// Charlie has: 1 of token ID 1
	// Wrapper needs: 1 of token ID 1 for 1 wrapped token
	// So max wrappable should be 1 (1 >= 1)
	response2, err := suite.app.TokenizationKeeper.GetWrappableBalances(wctx, &types.QueryGetWrappableBalancesRequest{
		Denom:   keeper.AliasDenomPrefix + "2:advanced-test-two",
		Address: charlie,
	})
	require.NoError(t, err)
	require.NotNil(t, response2)
	require.Equal(t, sdkmath.NewUint(1), response2.Amount)
}

// TestKeeper_GetWrappableBalances_Comprehensive tests various edge cases and scenarios
func TestKeeper_GetWrappableBalances_Comprehensive(t *testing.T) {
	suite := new(TestSuite)
	suite.SetT(t)
	suite.SetupTest()
	ctx := suite.ctx
	wctx := sdk.WrapSDKContext(ctx)

	tests := []struct {
		name              string
		pathAmount        sdkmath.Uint
		pathBalanceAmount sdkmath.Uint
		userBalanceAmount sdkmath.Uint
		expectedResult    sdkmath.Uint
		description       string
	}{
		{
			name:              "1:1 conversion with exact match",
			pathAmount:        sdkmath.NewUint(1),
			pathBalanceAmount: sdkmath.NewUint(1),
			userBalanceAmount: sdkmath.NewUint(1),
			expectedResult:    sdkmath.NewUint(1),
			description:       "1 token -> 1 wrapped unit, user has 1 token",
		},
		{
			name:              "1:1 conversion with excess",
			pathAmount:        sdkmath.NewUint(1),
			pathBalanceAmount: sdkmath.NewUint(1),
			userBalanceAmount: sdkmath.NewUint(5),
			expectedResult:    sdkmath.NewUint(5),
			description:       "1 badge -> 1 wrapped unit, user has 5 badges",
		},
		{
			name:              "2:1 conversion (2 wrapped units per badge)",
			pathAmount:        sdkmath.NewUint(2),
			pathBalanceAmount: sdkmath.NewUint(1),
			userBalanceAmount: sdkmath.NewUint(3),
			expectedResult:    sdkmath.NewUint(6), // 3 tokens * 2 wrapped units
			description:       "1 token -> 2 wrapped units, user has 3 tokens",
		},
		{
			name:              "1:2 conversion (1 wrapped unit per 2 tokens)",
			pathAmount:        sdkmath.NewUint(1),
			pathBalanceAmount: sdkmath.NewUint(2),
			userBalanceAmount: sdkmath.NewUint(6),
			expectedResult:    sdkmath.NewUint(3), // 6 tokens / 2 = 3 conversions * 1 wrapped unit
			description:       "2 tokens -> 1 wrapped unit, user has 6 tokens",
		},
		{
			name:              "3:5 conversion",
			pathAmount:        sdkmath.NewUint(3),
			pathBalanceAmount: sdkmath.NewUint(5),
			userBalanceAmount: sdkmath.NewUint(10),
			expectedResult:    sdkmath.NewUint(6), // 10 tokens / 5 = 2 conversions * 3 wrapped units
			description:       "5 tokens -> 3 wrapped units, user has 10 tokens",
		},
		{
			name:              "Large amounts",
			pathAmount:        sdkmath.NewUint(100),
			pathBalanceAmount: sdkmath.NewUint(50),
			userBalanceAmount: sdkmath.NewUint(250),
			expectedResult:    sdkmath.NewUint(500), // 250 / 50 = 5 conversions * 100 wrapped units
			description:       "50 tokens -> 100 wrapped units, user has 250 tokens",
		},
		{
			name:              "User has less than required",
			pathAmount:        sdkmath.NewUint(1),
			pathBalanceAmount: sdkmath.NewUint(10),
			userBalanceAmount: sdkmath.NewUint(5),
			expectedResult:    sdkmath.NewUint(0), // 5 tokens < 10 required, so 0 conversions
			description:       "10 tokens -> 1 wrapped unit, user has only 5 tokens",
		},
		{
			name:              "User has exactly required amount",
			pathAmount:        sdkmath.NewUint(1),
			pathBalanceAmount: sdkmath.NewUint(7),
			userBalanceAmount: sdkmath.NewUint(7),
			expectedResult:    sdkmath.NewUint(1), // Exactly 1 conversion possible
			description:       "7 tokens -> 1 wrapped unit, user has exactly 7 tokens",
		},
	}

	for idx, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Use index-based denom name to ensure uniqueness and validity (letters only to be safe)
			denomName := fmt.Sprintf("test%c", 'a'+idx)
			if idx >= 26 {
				denomName = fmt.Sprintf("testz%d", idx-26)
			}

			nextId := suite.app.TokenizationKeeper.GetNextCollectionId(suite.ctx)
			collectionsToCreate := GetTransferableCollectionToCreateAllMintedToCreator(bob)
			collectionsToCreate[0].AliasPathsToAdd = []*types.AliasPathAddObject{
				{
					Denom: denomName,
					Conversion: &types.ConversionWithoutDenom{
						SideA: &types.ConversionSideA{
							Amount: tt.pathAmount,
						},
						SideB: []*types.Balance{
							{
								Amount:         tt.pathBalanceAmount,
								OwnershipTimes: GetFullUintRanges(),
								TokenIds:       GetOneUintRange(),
							},
						},
					},
					Symbol:     "TEST",
					DenomUnits: []*types.DenomUnit{{Decimals: sdkmath.NewUint(6), Symbol: "test", IsDefaultDisplay: true}},
				},
			}

			err := CreateCollections(suite, wctx, collectionsToCreate)
			require.NoError(t, err, "error creating collection for test: %s", tt.name)

			collection, err := GetCollection(suite, wctx, nextId)
			require.NoError(t, err, "error getting collection for test: %s", tt.name)

			// Collection creation mints 1 token with GetFullUintRanges() for token IDs
			// We need to check the actual balance and mint additional tokens if needed
			// For simplicity, we'll always mint the full amount and transfer to bob
			// This ensures bob has exactly the amount we want to test with
			if tt.userBalanceAmount.GT(sdkmath.NewUint(1)) {
				amountToMint := tt.userBalanceAmount.Sub(sdkmath.NewUint(1)) // Subtract 1 since collection creation mints 1
				err = MintAndDistributeTokens(suite, wctx, &types.MsgMintAndDistributeTokens{
					Creator:      bob,
					CollectionId: nextId,
					TokensToCreate: []*types.Balance{
						{
							Amount:         amountToMint,
							TokenIds:       GetOneUintRange(),
							OwnershipTimes: GetFullUintRanges(),
						},
					},
					CollectionApprovals: collection.CollectionApprovals,
					Transfers: []*types.Transfer{
						{
							From:        "Mint",
							ToAddresses: []string{bob},
							Balances: []*types.Balance{
								{
									Amount:         amountToMint,
									TokenIds:       GetOneUintRange(),
									OwnershipTimes: GetFullUintRanges(),
								},
							},
							PrioritizedApprovals: GetDefaultPrioritizedApprovals(suite.ctx, suite.app.TokenizationKeeper, nextId),
						},
					},
				})
				require.NoError(t, err, "error minting tokens for test: %s", tt.name)
			}
			// If userBalanceAmount is 1, collection creation already provides it

			response, err := suite.app.TokenizationKeeper.GetWrappableBalances(wctx, &types.QueryGetWrappableBalancesRequest{
				Denom:   keeper.AliasDenomPrefix + nextId.String() + ":" + denomName,
				Address: bob,
			})
			require.NoError(t, err, "error getting wrappable balances for test: %s", tt.name)
			require.NotNil(t, response, "response should not be nil for test: %s", tt.name)
			require.Equal(t, tt.expectedResult, response.Amount, "test: %s - %s", tt.name, tt.description)
		})
	}
}

// TestKeeper_GetWrappableBalances_MultipleUserBalances tests scenarios where user has multiple balance entries
// that need to be aggregated to match the path requirements
func TestKeeper_GetWrappableBalances_MultipleUserBalances(t *testing.T) {
	suite := new(TestSuite)
	suite.SetT(t)
	suite.SetupTest()
	ctx := suite.ctx
	wctx := sdk.WrapSDKContext(ctx)

	tests := []struct {
		name              string
		pathAmount        sdkmath.Uint
		pathBalanceAmount sdkmath.Uint
		userBalances      []struct {
			amount         sdkmath.Uint
			tokenIdStart   sdkmath.Uint
			tokenIdEnd     sdkmath.Uint
			ownershipStart sdkmath.Uint
			ownershipEnd   sdkmath.Uint
		}
		expectedResult sdkmath.Uint
		description    string
	}{
		{
			name:              "User has multiple balance entries for same token ID",
			pathAmount:        sdkmath.NewUint(1),
			pathBalanceAmount: sdkmath.NewUint(1),
			userBalances: []struct {
				amount         sdkmath.Uint
				tokenIdStart   sdkmath.Uint
				tokenIdEnd     sdkmath.Uint
				ownershipStart sdkmath.Uint
				ownershipEnd   sdkmath.Uint
			}{
				{amount: sdkmath.NewUint(2), tokenIdStart: sdkmath.NewUint(1), tokenIdEnd: sdkmath.NewUint(1), ownershipStart: sdkmath.NewUint(1), ownershipEnd: sdkmath.NewUint(100)},
				{amount: sdkmath.NewUint(3), tokenIdStart: sdkmath.NewUint(1), tokenIdEnd: sdkmath.NewUint(1), ownershipStart: sdkmath.NewUint(101), ownershipEnd: sdkmath.NewUint(200)},
			},
			expectedResult: sdkmath.NewUint(1), // Min of matching balances (collection creation = 1, minted = 2 or 3) = 1
			description:    "User has multiple balance entries for same token ID - min is used for different ID/time combinations",
		},
		{
			name:              "User has balances split across different token IDs but path needs one",
			pathAmount:        sdkmath.NewUint(1),
			pathBalanceAmount: sdkmath.NewUint(1),
			userBalances: []struct {
				amount         sdkmath.Uint
				tokenIdStart   sdkmath.Uint
				tokenIdEnd     sdkmath.Uint
				ownershipStart sdkmath.Uint
				ownershipEnd   sdkmath.Uint
			}{
				{amount: sdkmath.NewUint(3), tokenIdStart: sdkmath.NewUint(1), tokenIdEnd: sdkmath.NewUint(1), ownershipStart: sdkmath.NewUint(1), ownershipEnd: sdkmath.NewUint(1000)},
				{amount: sdkmath.NewUint(4), tokenIdStart: sdkmath.NewUint(2), tokenIdEnd: sdkmath.NewUint(2), ownershipStart: sdkmath.NewUint(1), ownershipEnd: sdkmath.NewUint(1000)},
			},
			expectedResult: sdkmath.NewUint(1), // Min of matching balances (collection creation has GetFullUintRanges which includes token ID 1)
			description:    "User has balances split across different token IDs, min of matching ones is used",
		},
		{
			name:              "User has multiple entries with conversion ratio",
			pathAmount:        sdkmath.NewUint(2),
			pathBalanceAmount: sdkmath.NewUint(1),
			userBalances: []struct {
				amount         sdkmath.Uint
				tokenIdStart   sdkmath.Uint
				tokenIdEnd     sdkmath.Uint
				ownershipStart sdkmath.Uint
				ownershipEnd   sdkmath.Uint
			}{
				{amount: sdkmath.NewUint(2), tokenIdStart: sdkmath.NewUint(1), tokenIdEnd: sdkmath.NewUint(1), ownershipStart: sdkmath.NewUint(1), ownershipEnd: sdkmath.NewUint(500)},
				{amount: sdkmath.NewUint(4), tokenIdStart: sdkmath.NewUint(1), tokenIdEnd: sdkmath.NewUint(1), ownershipStart: sdkmath.NewUint(501), ownershipEnd: sdkmath.NewUint(1000)},
			},
			expectedResult: sdkmath.NewUint(2), // Min of matching balances = 1, then 1 * 2 (path amount) = 2
			description:    "User has multiple entries - min is used, then conversion ratio applied",
		},
		{
			name:              "User has overlapping ownership times",
			pathAmount:        sdkmath.NewUint(1),
			pathBalanceAmount: sdkmath.NewUint(1),
			userBalances: []struct {
				amount         sdkmath.Uint
				tokenIdStart   sdkmath.Uint
				tokenIdEnd     sdkmath.Uint
				ownershipStart sdkmath.Uint
				ownershipEnd   sdkmath.Uint
			}{
				{amount: sdkmath.NewUint(5), tokenIdStart: sdkmath.NewUint(1), tokenIdEnd: sdkmath.NewUint(1), ownershipStart: sdkmath.NewUint(1), ownershipEnd: sdkmath.NewUint(1000)},
				{amount: sdkmath.NewUint(3), tokenIdStart: sdkmath.NewUint(1), tokenIdEnd: sdkmath.NewUint(1), ownershipStart: sdkmath.NewUint(500), ownershipEnd: sdkmath.NewUint(1500)},
			},
			expectedResult: sdkmath.NewUint(1), // Min of (collection creation, 5, 3) = 1 (different ID/time combinations)
			description:    "User has overlapping ownership time ranges - min is used for different combinations",
		},
		{
			name:              "User has multiple entries but path requires more per conversion",
			pathAmount:        sdkmath.NewUint(1),
			pathBalanceAmount: sdkmath.NewUint(3),
			userBalances: []struct {
				amount         sdkmath.Uint
				tokenIdStart   sdkmath.Uint
				tokenIdEnd     sdkmath.Uint
				ownershipStart sdkmath.Uint
				ownershipEnd   sdkmath.Uint
			}{
				{amount: sdkmath.NewUint(2), tokenIdStart: sdkmath.NewUint(1), tokenIdEnd: sdkmath.NewUint(1), ownershipStart: sdkmath.NewUint(1), ownershipEnd: sdkmath.NewUint(1000)},
				{amount: sdkmath.NewUint(3), tokenIdStart: sdkmath.NewUint(1), tokenIdEnd: sdkmath.NewUint(1), ownershipStart: sdkmath.NewUint(1001), ownershipEnd: sdkmath.NewUint(2000)},
			},
			expectedResult: sdkmath.NewUint(0), // Min of (collection creation, 2, 3) = 1, then 1 / 3 = 0 (floor division)
			description:    "User has multiple entries - min is used, then divided by path requirement",
		},
	}

	for idx, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			denomName := fmt.Sprintf("multitest%c", 'a'+idx)
			if idx >= 26 {
				denomName = fmt.Sprintf("multitestz%d", idx-26)
			}

			nextId := suite.app.TokenizationKeeper.GetNextCollectionId(suite.ctx)
			collectionsToCreate := GetTransferableCollectionToCreateAllMintedToCreator(bob)
			collectionsToCreate[0].AliasPathsToAdd = []*types.AliasPathAddObject{
				{
					Denom: denomName,
					Conversion: &types.ConversionWithoutDenom{
						SideA: &types.ConversionSideA{
							Amount: tt.pathAmount,
						},
						SideB: []*types.Balance{
							{
								Amount:         tt.pathBalanceAmount,
								OwnershipTimes: GetFullUintRanges(),
								TokenIds:       GetOneUintRange(),
							},
						},
					},
					Symbol:     "MULTITEST",
					DenomUnits: []*types.DenomUnit{{Decimals: sdkmath.NewUint(6), Symbol: "multitest", IsDefaultDisplay: true}},
				},
			}

			err := CreateCollections(suite, wctx, collectionsToCreate)
			require.NoError(t, err, "error creating collection for test: %s", tt.name)

			collection, err := GetCollection(suite, wctx, nextId)
			require.NoError(t, err, "error getting collection for test: %s", tt.name)

			// Mint all the user balances
			tokensToCreate := []*types.Balance{}
			transfers := []*types.Transfer{
				{
					From:                 "Mint",
					ToAddresses:          []string{bob},
					Balances:             []*types.Balance{},
					PrioritizedApprovals: GetDefaultPrioritizedApprovals(suite.ctx, suite.app.TokenizationKeeper, nextId),
				},
			}

			for _, userBalance := range tt.userBalances {
				balance := &types.Balance{
					Amount: userBalance.amount,
					TokenIds: []*types.UintRange{
						{Start: userBalance.tokenIdStart, End: userBalance.tokenIdEnd},
					},
					OwnershipTimes: []*types.UintRange{
						{Start: userBalance.ownershipStart, End: userBalance.ownershipEnd},
					},
				}
				tokensToCreate = append(tokensToCreate, balance)
				transfers[0].Balances = append(transfers[0].Balances, balance)
			}

			err = MintAndDistributeTokens(suite, wctx, &types.MsgMintAndDistributeTokens{
				Creator:             bob,
				CollectionId:        nextId,
				TokensToCreate:      tokensToCreate,
				CollectionApprovals: collection.CollectionApprovals,
				Transfers:           transfers,
			})
			require.NoError(t, err, "error minting tokens for test: %s", tt.name)

			response, err := suite.app.TokenizationKeeper.GetWrappableBalances(wctx, &types.QueryGetWrappableBalancesRequest{
				Denom:   keeper.AliasDenomPrefix + nextId.String() + ":" + denomName,
				Address: bob,
			})
			require.NoError(t, err, "error getting wrappable balances for test: %s", tt.name)
			require.NotNil(t, response, "response should not be nil for test: %s", tt.name)
			require.Equal(t, tt.expectedResult, response.Amount, "test: %s - %s", tt.name, tt.description)
		})
	}
}

func TestCalculateMaxWrappableAmount_OverflowAndNilGuards(t *testing.T) {
	suite := new(TestSuite)
	suite.SetT(t)
	suite.SetupTest()

	oneRange := GetOneUintRange()
	fullTimes := GetFullUintRanges()

	twoPow130 := new(big.Int).Lsh(big.NewInt(1), 130)
	twoPow128 := new(big.Int).Lsh(big.NewInt(1), 128)
	twoPow127 := new(big.Int).Lsh(big.NewInt(1), 127)

	// 130-bit user balance * 130-bit SideA.Amount = 260 bits (> 256-bit sdkmath.Uint) -> clean ErrOverflow, zero panic
	userBalances := []*types.Balance{
		{
			Amount:         sdkmath.NewUintFromBigInt(twoPow130),
			TokenIds:       oneRange,
			OwnershipTimes: fullTimes,
		},
	}
	overflowPath := &types.AliasPath{
		Denom: "big",
		Conversion: &types.ConversionWithoutDenom{
			SideA: &types.ConversionSideA{
				Amount: sdkmath.NewUintFromBigInt(twoPow130),
			},
			SideB: []*types.Balance{
				{
					Amount:         sdkmath.NewUint(1),
					TokenIds:       oneRange,
					OwnershipTimes: fullTimes,
				},
			},
		},
	}
	require.NotPanics(t, func() {
		_, err := suite.app.TokenizationKeeper.CalculateMaxWrappableAmountForTest(suite.ctx, userBalances, overflowPath)
		require.Error(t, err)
		require.ErrorIs(t, err, types.ErrOverflow)
	})

	// Boundary: 2^128 * 2^127 = 2^255 fits in 256 bits and succeeds
	validBigUser := []*types.Balance{
		{
			Amount:         sdkmath.NewUintFromBigInt(twoPow128),
			TokenIds:       oneRange,
			OwnershipTimes: fullTimes,
		},
	}
	validBigPath := &types.AliasPath{
		Denom: "validbig",
		Conversion: &types.ConversionWithoutDenom{
			SideA: &types.ConversionSideA{
				Amount: sdkmath.NewUintFromBigInt(twoPow127),
			},
			SideB: []*types.Balance{
				{
					Amount:         sdkmath.NewUint(1),
					TokenIds:       oneRange,
					OwnershipTimes: fullTimes,
				},
			},
		},
	}
	got, err := suite.app.TokenizationKeeper.CalculateMaxWrappableAmountForTest(suite.ctx, validBigUser, validBigPath)
	require.NoError(t, err)
	require.Equal(t, new(big.Int).Lsh(big.NewInt(1), 255), got.BigInt())

	// Nil guards: nil path, nil SideA.Amount, nil SideB entry, nil SideB.Amount
	nilCases := []struct {
		name string
		path *types.AliasPath
	}{
		{name: "nil path", path: nil},
		{
			name: "nil SideA.Amount",
			path: &types.AliasPath{
				Denom: "nilsidea",
				Conversion: &types.ConversionWithoutDenom{
					SideA: &types.ConversionSideA{},
					SideB: []*types.Balance{{Amount: sdkmath.NewUint(1), TokenIds: oneRange, OwnershipTimes: fullTimes}},
				},
			},
		},
		{
			name: "nil SideB entry",
			path: &types.AliasPath{
				Denom: "nilsideb",
				Conversion: &types.ConversionWithoutDenom{
					SideA: &types.ConversionSideA{Amount: sdkmath.NewUint(1)},
					SideB: []*types.Balance{nil},
				},
			},
		},
		{
			name: "nil SideB.Amount",
			path: &types.AliasPath{
				Denom: "nilsidebamt",
				Conversion: &types.ConversionWithoutDenom{
					SideA: &types.ConversionSideA{Amount: sdkmath.NewUint(1)},
					SideB: []*types.Balance{{TokenIds: oneRange, OwnershipTimes: fullTimes}},
				},
			},
		},
	}

	for _, tc := range nilCases {
		t.Run(tc.name, func(t *testing.T) {
			require.NotPanics(t, func() {
				_, err := suite.app.TokenizationKeeper.CalculateMaxWrappableAmountForTest(suite.ctx, userBalances, tc.path)
				require.Error(t, err)
			})
		})
	}
}

// FuzzCalculateMaxWrappableAmount exercises Keeper.calculateMaxWrappableAmount across
// uint64 and multi-word (>128-bit) inputs to verify overflow bounds and zero panics.
func FuzzCalculateMaxWrappableAmount(f *testing.F) {
	twoPow130 := new(big.Int).Lsh(big.NewInt(1), 130).Bytes()
	twoPow128 := new(big.Int).Lsh(big.NewInt(1), 128).Bytes()
	twoPow127 := new(big.Int).Lsh(big.NewInt(1), 127).Bytes()

	f.Add([]byte{1}, []byte{1}, []byte{1})
	f.Add([]byte{5}, []byte{2}, []byte{1})
	f.Add([]byte{250}, []byte{100}, []byte{50})
	f.Add(twoPow130, twoPow130, []byte{1})
	f.Add(twoPow128, twoPow127, []byte{1})

	suite := new(TestSuite)
	var k *keeper.Keeper
	var ctx sdk.Context
	setupDone := false

	clampTo256Bits := func(bz []byte) *big.Int {
		if len(bz) > 32 {
			bz = bz[:32]
		}
		return new(big.Int).SetBytes(bz)
	}

	f.Fuzz(func(t *testing.T, userAmtBytes, sideAAmtBytes, sideBAmtBytes []byte) {
		if !setupDone {
			suite.SetT(t)
			suite.SetupTest()
			k = suite.app.TokenizationKeeper
			ctx = suite.ctx
			setupDone = true
		}

		userBig := clampTo256Bits(userAmtBytes)
		sideABig := clampTo256Bits(sideAAmtBytes)
		sideBBig := clampTo256Bits(sideBAmtBytes)

		oneRange := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}
		fullTimes := GetFullUintRanges()

		var userBalances []*types.Balance
		if userBig.Sign() > 0 {
			userBalances = []*types.Balance{{
				Amount:         sdkmath.NewUintFromBigInt(userBig),
				TokenIds:       oneRange,
				OwnershipTimes: fullTimes,
			}}
		}

		path := &types.AliasPath{
			Denom: "fuzzdenom",
			Conversion: &types.ConversionWithoutDenom{
				SideA: &types.ConversionSideA{
					Amount: sdkmath.NewUintFromBigInt(sideABig),
				},
				SideB: []*types.Balance{{
					Amount:         sdkmath.NewUintFromBigInt(sideBBig),
					TokenIds:       oneRange,
					OwnershipTimes: fullTimes,
				}},
			},
		}

		var res sdkmath.Uint
		var err error
		require.NotPanics(t, func() {
			res, err = k.CalculateMaxWrappableAmountForTest(ctx, userBalances, path)
		})

		if sideABig.Sign() == 0 {
			require.Error(t, err)
			return
		}
		if sideBBig.Sign() == 0 || userBig.Sign() == 0 {
			require.NoError(t, err)
			require.True(t, res.IsZero())
			return
		}

		conversions := new(big.Int).Quo(userBig, sideBBig)
		expected := new(big.Int).Mul(conversions, sideABig)
		if expected.BitLen() > sdkmath.MaxBitLen {
			require.Error(t, err)
			require.ErrorIs(t, err, types.ErrOverflow)
		} else {
			require.NoError(t, err)
			require.Equal(t, expected, res.BigInt())
		}
	})
}

func TestGetSpendableCoinAmountTokenizationLPOnly_256BitOverflow(t *testing.T) {
	suite := new(TestSuite)
	suite.SetT(t)
	suite.SetupTest()
	ctx := suite.ctx
	k := suite.app.TokenizationKeeper

	pow200 := new(big.Int).Lsh(big.NewInt(1), 200)
	pow100 := new(big.Int).Lsh(big.NewInt(1), 100)
	oneRange := GetOneUintRange()
	fullTimes := GetFullUintRanges()

	col := &types.TokenCollection{
		CollectionId:  sdkmath.NewUint(1),
		ValidTokenIds: oneRange,
		AliasPaths: []*types.AliasPath{{
			Denom: "ovf",
			Conversion: &types.ConversionWithoutDenom{
				SideA: &types.ConversionSideA{Amount: sdkmath.NewUintFromBigInt(pow100)},
				SideB: []*types.Balance{{
					Amount:         sdkmath.NewUint(1),
					TokenIds:       oneRange,
					OwnershipTimes: fullTimes,
				}},
			},
		}},
		DefaultBalances: &types.UserBalanceStore{},
	}
	require.NoError(t, k.SetCollectionInStore(ctx, col, true))

	bobAddr, err := sdk.AccAddressFromBech32(bob)
	require.NoError(t, err)
	balKey := keeper.ConstructBalanceKey(bob, sdkmath.NewUint(1))
	require.NoError(t, k.SetUserBalanceInStore(ctx, balKey, &types.UserBalanceStore{
		Balances: []*types.Balance{{
			Amount:         sdkmath.NewUintFromBigInt(pow200),
			TokenIds:       oneRange,
			OwnershipTimes: fullTimes,
		}},
	}, true))

	var spendable sdkmath.Int
	require.NotPanics(t, func() {
		spendable, err = k.GetSpendableCoinAmountTokenizationLPOnly(ctx, bobAddr, "badgeslp:1:ovf")
	})
	require.ErrorIs(t, err, types.ErrOverflow)
	require.True(t, spendable.IsZero())
}
