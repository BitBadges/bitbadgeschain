package keeper_test

import (
	"testing"

	sdkmath "cosmossdk.io/math"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	bitbadgesapp "github.com/bitbadges/bitbadgeschain/app"
	appparams "github.com/bitbadges/bitbadgeschain/app/params"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

func fundAccountCoins(t *testing.T, app *bitbadgesapp.App, ctx sdk.Context, addrStr string, amount int64) {
	t.Helper()
	addr := sdk.MustAccAddressFromBech32(addrStr)
	if app.AccountKeeper.GetAccount(ctx, addr) == nil {
		app.AccountKeeper.SetAccount(ctx, app.AccountKeeper.NewAccountWithAddress(ctx, addr))
	}
	coins := sdk.NewCoins(sdk.NewInt64Coin(appparams.BaseCoinUnit, amount))
	require.NoError(t, app.BankKeeper.MintCoins(ctx, "mint", coins))
	require.NoError(t, app.BankKeeper.SendCoinsFromModuleToAccount(ctx, "mint", addr, coins))
}

func TestPredeterminedBalances_TruncatedApprovalAmountsSkipsCleanly(t *testing.T) {
	t.Run("fallback_handles_full_transfer_without_coin_transfer", func(t *testing.T) {
		app := bitbadgesapp.Setup(false)
		ctx := app.BaseApp.NewContext(false).WithGasMeter(storetypes.NewInfiniteGasMeter())
		msgServer := keeper.NewMsgServerImpl(app.TokenizationKeeper)

		fundAccountCoins(t, app, ctx, bob, 1_000)
		fundAccountCoins(t, app, ctx, charlie, 100)
		aliceAcc := sdk.MustAccAddressFromBech32(alice)
		if app.AccountKeeper.GetAccount(ctx, aliceAcc) == nil {
			app.AccountKeeper.SetAccount(ctx, app.AccountKeeper.NewAccountWithAddress(ctx, aliceAcc))
		}

		bobAcc := sdk.MustAccAddressFromBech32(bob)
		charlieAcc := sdk.MustAccAddressFromBech32(charlie)
		bobBefore := app.BankKeeper.GetBalance(ctx, bobAcc, appparams.BaseCoinUnit).Amount
		charlieBefore := app.BankKeeper.GetBalance(ctx, charlieAcc, appparams.BaseCoinUnit).Amount

		tenTokens := []*types.Balance{
			{
				Amount:         sdkmath.NewUint(10),
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			},
		}

		createRes, err := msgServer.UniversalUpdateCollection(ctx, &types.MsgUniversalUpdateCollection{
			Creator:                   alice,
			CollectionId:              sdkmath.ZeroUint(),
			UpdateValidTokenIds:       true,
			ValidTokenIds:             GetFullUintRanges(),
			CollectionPermissions:     &types.CollectionPermissions{},
			UpdateCollectionApprovals: true,
			CollectionApprovals: []*types.CollectionApproval{
				{
					ApprovalId:        "capped-predetermined",
					FromListId:        "Mint",
					ToListId:          "AllWithoutMint",
					InitiatedByListId: "AllWithoutMint",
					TransferTimes:     GetFullUintRanges(),
					TokenIds:          GetOneUintRange(),
					OwnershipTimes:    GetFullUintRanges(),
					Version:           sdkmath.ZeroUint(),
					ApprovalCriteria: &types.ApprovalCriteria{
						OverridesFromOutgoingApprovals: true,
						OverridesToIncomingApprovals:   true,
						ApprovalAmounts: &types.ApprovalAmounts{
							OverallApprovalAmount: sdkmath.NewUint(4),
							AmountTrackerId:       "capped-tracker",
						},
						CoinTransfers: []*types.CoinTransfer{
							{
								To:    charlie,
								Coins: []*sdk.Coin{{Denom: appparams.BaseCoinUnit, Amount: sdkmath.NewInt(250)}},
							},
						},
						PredeterminedBalances: &types.PredeterminedBalances{
							OrderCalculationMethod: &types.PredeterminedOrderCalculationMethod{
								UseOverallNumTransfers: true,
							},
							ManualBalances: []*types.ManualBalances{
								{Balances: tenTokens},
							},
						},
					},
				},
				{
					ApprovalId:        "fallback-open",
					FromListId:        "Mint",
					ToListId:          "AllWithoutMint",
					InitiatedByListId: "AllWithoutMint",
					TransferTimes:     GetFullUintRanges(),
					TokenIds:          GetOneUintRange(),
					OwnershipTimes:    GetFullUintRanges(),
					Version:           sdkmath.ZeroUint(),
					ApprovalCriteria: &types.ApprovalCriteria{
						OverridesFromOutgoingApprovals: true,
						OverridesToIncomingApprovals:   true,
					},
				},
			},
		})
		require.NoError(t, err)

		_, err = msgServer.TransferTokens(ctx, &types.MsgTransferTokens{
			Creator:      bob,
			CollectionId: createRes.CollectionId,
			Transfers: []*types.Transfer{
				{
					From:        "Mint",
					ToAddresses: []string{bob},
					Balances:    tenTokens,
					PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
						{
							ApprovalId:      "capped-predetermined",
							ApprovalLevel:   "collection",
							ApproverAddress: "",
							Version:         sdkmath.ZeroUint(),
						},
					},
				},
			},
		})
		require.NoError(t, err)

		// Coin transfer from the skipped predetermined approval must have been rolled back.
		require.Equal(t, bobBefore.String(), app.BankKeeper.GetBalance(ctx, bobAcc, appparams.BaseCoinUnit).Amount.String())
		require.Equal(t, charlieBefore.String(), app.BankKeeper.GetBalance(ctx, charlieAcc, appparams.BaseCoinUnit).Amount.String())

		// The capped predetermined approval tracker must remain untouched.
		_, found := app.TokenizationKeeper.GetApprovalTrackerFromStore(
			ctx, createRes.CollectionId, "", "capped-predetermined", "capped-tracker", "collection", "overall", "",
		)
		require.False(t, found, "skipped predetermined approval must not record tracker usage")

		// Full 10 tokens must have been minted to bob via the fallback approval.
		bobTokenBal, balFound := app.TokenizationKeeper.GetUserBalanceFromStore(ctx, keeper.ConstructBalanceKey(bob, createRes.CollectionId))
		require.True(t, balFound)
		require.True(t, types.AreBalancesEqual(ctx, bobTokenBal.Balances, tenTokens, false))
	})

	t.Run("no_fallback_fails_cleanly_without_partial_state", func(t *testing.T) {
		app := bitbadgesapp.Setup(false)
		ctx := app.BaseApp.NewContext(false).WithGasMeter(storetypes.NewInfiniteGasMeter())
		msgServer := keeper.NewMsgServerImpl(app.TokenizationKeeper)

		fundAccountCoins(t, app, ctx, bob, 1_000)
		fundAccountCoins(t, app, ctx, charlie, 100)
		aliceAcc := sdk.MustAccAddressFromBech32(alice)
		if app.AccountKeeper.GetAccount(ctx, aliceAcc) == nil {
			app.AccountKeeper.SetAccount(ctx, app.AccountKeeper.NewAccountWithAddress(ctx, aliceAcc))
		}

		bobAcc := sdk.MustAccAddressFromBech32(bob)
		charlieAcc := sdk.MustAccAddressFromBech32(charlie)
		bobBefore := app.BankKeeper.GetBalance(ctx, bobAcc, appparams.BaseCoinUnit).Amount
		charlieBefore := app.BankKeeper.GetBalance(ctx, charlieAcc, appparams.BaseCoinUnit).Amount

		tenTokens := []*types.Balance{
			{
				Amount:         sdkmath.NewUint(10),
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			},
		}

		createRes, err := msgServer.UniversalUpdateCollection(ctx, &types.MsgUniversalUpdateCollection{
			Creator:                   alice,
			CollectionId:              sdkmath.ZeroUint(),
			UpdateValidTokenIds:       true,
			ValidTokenIds:             GetFullUintRanges(),
			CollectionPermissions:     &types.CollectionPermissions{},
			UpdateCollectionApprovals: true,
			CollectionApprovals: []*types.CollectionApproval{
				{
					ApprovalId:        "capped-predetermined-only",
					FromListId:        "Mint",
					ToListId:          "AllWithoutMint",
					InitiatedByListId: "AllWithoutMint",
					TransferTimes:     GetFullUintRanges(),
					TokenIds:          GetOneUintRange(),
					OwnershipTimes:    GetFullUintRanges(),
					Version:           sdkmath.ZeroUint(),
					ApprovalCriteria: &types.ApprovalCriteria{
						OverridesFromOutgoingApprovals: true,
						OverridesToIncomingApprovals:   true,
						ApprovalAmounts: &types.ApprovalAmounts{
							OverallApprovalAmount: sdkmath.NewUint(4),
							AmountTrackerId:       "capped-only-tracker",
						},
						CoinTransfers: []*types.CoinTransfer{
							{
								To:    charlie,
								Coins: []*sdk.Coin{{Denom: appparams.BaseCoinUnit, Amount: sdkmath.NewInt(250)}},
							},
						},
						PredeterminedBalances: &types.PredeterminedBalances{
							OrderCalculationMethod: &types.PredeterminedOrderCalculationMethod{
								UseOverallNumTransfers: true,
							},
							ManualBalances: []*types.ManualBalances{
								{Balances: tenTokens},
							},
						},
					},
				},
			},
		})
		require.NoError(t, err)

		_, err = msgServer.TransferTokens(ctx, &types.MsgTransferTokens{
			Creator:      bob,
			CollectionId: createRes.CollectionId,
			Transfers: []*types.Transfer{
				{
					From:        "Mint",
					ToAddresses: []string{bob},
					Balances:    tenTokens,
					PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
						{
							ApprovalId:      "capped-predetermined-only",
							ApprovalLevel:   "collection",
							ApproverAddress: "",
							Version:         sdkmath.ZeroUint(),
						},
					},
				},
			},
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "no splitting")

		// No coin transfers or token mints may persist.
		require.Equal(t, bobBefore.String(), app.BankKeeper.GetBalance(ctx, bobAcc, appparams.BaseCoinUnit).Amount.String())
		require.Equal(t, charlieBefore.String(), app.BankKeeper.GetBalance(ctx, charlieAcc, appparams.BaseCoinUnit).Amount.String())

		bobTokenBal, balFound := app.TokenizationKeeper.GetUserBalanceFromStore(ctx, keeper.ConstructBalanceKey(bob, createRes.CollectionId))
		require.False(t, balFound && len(bobTokenBal.Balances) > 0)
	})

	t.Run("scaled_predetermined_truncated_by_approval_amounts_rolls_back", func(t *testing.T) {
		app := bitbadgesapp.Setup(false)
		ctx := app.BaseApp.NewContext(false).WithGasMeter(storetypes.NewInfiniteGasMeter())
		msgServer := keeper.NewMsgServerImpl(app.TokenizationKeeper)

		fundAccountCoins(t, app, ctx, bob, 1_000)
		fundAccountCoins(t, app, ctx, charlie, 100)
		aliceAcc := sdk.MustAccAddressFromBech32(alice)
		if app.AccountKeeper.GetAccount(ctx, aliceAcc) == nil {
			app.AccountKeeper.SetAccount(ctx, app.AccountKeeper.NewAccountWithAddress(ctx, aliceAcc))
		}

		bobAcc := sdk.MustAccAddressFromBech32(bob)
		charlieAcc := sdk.MustAccAddressFromBech32(charlie)
		bobBefore := app.BankKeeper.GetBalance(ctx, bobAcc, appparams.BaseCoinUnit).Amount
		charlieBefore := app.BankKeeper.GetBalance(ctx, charlieAcc, appparams.BaseCoinUnit).Amount

		baseTwo := []*types.Balance{
			{
				Amount:         sdkmath.NewUint(2),
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			},
		}
		sixTokens := []*types.Balance{
			{
				Amount:         sdkmath.NewUint(6),
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			},
		}

		createRes, err := msgServer.UniversalUpdateCollection(ctx, &types.MsgUniversalUpdateCollection{
			Creator:                   alice,
			CollectionId:              sdkmath.ZeroUint(),
			UpdateValidTokenIds:       true,
			ValidTokenIds:             GetFullUintRanges(),
			CollectionPermissions:     &types.CollectionPermissions{},
			UpdateCollectionApprovals: true,
			CollectionApprovals: []*types.CollectionApproval{
				{
					ApprovalId:        "capped-scaled",
					FromListId:        "Mint",
					ToListId:          "AllWithoutMint",
					InitiatedByListId: "AllWithoutMint",
					TransferTimes:     GetFullUintRanges(),
					TokenIds:          GetOneUintRange(),
					OwnershipTimes:    GetFullUintRanges(),
					Version:           sdkmath.ZeroUint(),
					ApprovalCriteria: &types.ApprovalCriteria{
						OverridesFromOutgoingApprovals: true,
						OverridesToIncomingApprovals:   true,
						ApprovalAmounts: &types.ApprovalAmounts{
							OverallApprovalAmount: sdkmath.NewUint(5),
							AmountTrackerId:       "capped-scaled-tracker",
						},
						CoinTransfers: []*types.CoinTransfer{
							{
								To:    charlie,
								Coins: []*sdk.Coin{{Denom: appparams.BaseCoinUnit, Amount: sdkmath.NewInt(100)}},
							},
						},
						PredeterminedBalances: &types.PredeterminedBalances{
							OrderCalculationMethod: &types.PredeterminedOrderCalculationMethod{
								UseOverallNumTransfers: true,
							},
							IncrementedBalances: &types.IncrementedBalances{
								StartBalances:             baseTwo,
								IncrementTokenIdsBy:       sdkmath.ZeroUint(),
								IncrementOwnershipTimesBy: sdkmath.ZeroUint(),
								DurationFromTimestamp:     sdkmath.ZeroUint(),
								AllowAmountScaling:        true,
								MaxScalingMultiplier:      sdkmath.NewUint(5),
							},
						},
					},
				},
				{
					ApprovalId:        "fallback-open",
					FromListId:        "Mint",
					ToListId:          "AllWithoutMint",
					InitiatedByListId: "AllWithoutMint",
					TransferTimes:     GetFullUintRanges(),
					TokenIds:          GetOneUintRange(),
					OwnershipTimes:    GetFullUintRanges(),
					Version:           sdkmath.ZeroUint(),
					ApprovalCriteria: &types.ApprovalCriteria{
						OverridesFromOutgoingApprovals: true,
						OverridesToIncomingApprovals:   true,
					},
				},
			},
		})
		require.NoError(t, err)

		_, err = msgServer.TransferTokens(ctx, &types.MsgTransferTokens{
			Creator:      bob,
			CollectionId: createRes.CollectionId,
			Transfers: []*types.Transfer{
				{
					From:        "Mint",
					ToAddresses: []string{bob},
					Balances:    sixTokens,
					PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
						{
							ApprovalId:      "capped-scaled",
							ApprovalLevel:   "collection",
							ApproverAddress: "",
							Version:         sdkmath.ZeroUint(),
						},
					},
				},
			},
		})
		require.NoError(t, err)

		require.Equal(t, bobBefore.String(), app.BankKeeper.GetBalance(ctx, bobAcc, appparams.BaseCoinUnit).Amount.String())
		require.Equal(t, charlieBefore.String(), app.BankKeeper.GetBalance(ctx, charlieAcc, appparams.BaseCoinUnit).Amount.String())

		bobTokenBal, balFound := app.TokenizationKeeper.GetUserBalanceFromStore(ctx, keeper.ConstructBalanceKey(bob, createRes.CollectionId))
		require.True(t, balFound)
		require.True(t, types.AreBalancesEqual(ctx, bobTokenBal.Balances, sixTokens, false))
	})
}
