package keeper_test

import (
	"math"
	"testing"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	approvalcriteria "github.com/bitbadges/bitbadgeschain/x/tokenization/approval_criteria"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

type mintStateObservation struct {
	recipient      string
	totalAmount    sdkmath.Uint
	statsAmount    sdkmath.Uint
	statsHolderCnt sdkmath.Uint
	approvalLevel  string
}

type mintObserverApprovalChecker struct {
	k            *keeper.Keeper
	observations *[]mintStateObservation
}

func (c *mintObserverApprovalChecker) Name() string { return "MintObserverApprovalChecker" }

func (c *mintObserverApprovalChecker) Check(
	ctx sdk.Context,
	approval *types.CollectionApproval,
	collection *types.TokenCollection,
	to string,
	from string,
	initiator string,
	approvalLevel string,
	approverAddress string,
	merkleProofs []*types.MerkleProof,
	ethSignatureProofs []*types.ETHSignatureProof,
	memo string,
	isPrioritized bool,
) (string, error) {
	totalBal, _, err := c.k.GetBalanceOrApplyDefault(ctx, collection, types.TotalAddress)
	if err != nil {
		return "failed to read TotalAddress", err
	}
	totalAmt := sdkmath.ZeroUint()
	if len(totalBal.Balances) > 0 {
		totalAmt = totalBal.Balances[0].Amount
	}
	stats, _ := c.k.GetCollectionStatsFromStore(ctx, collection.CollectionId)
	statsAmt := sdkmath.ZeroUint()
	if len(stats.Balances) > 0 {
		statsAmt = stats.Balances[0].Amount
	}
	*c.observations = append(*c.observations, mintStateObservation{
		recipient:      to,
		totalAmount:    totalAmt,
		statsAmount:    statsAmt,
		statsHolderCnt: stats.HolderCount,
		approvalLevel:  approvalLevel,
	})
	return "", nil
}

type mintObserverGlobalChecker struct {
	k            *keeper.Keeper
	observations *[]mintStateObservation
}

func (c *mintObserverGlobalChecker) Name() string { return "MintObserverGlobalChecker" }

func (c *mintObserverGlobalChecker) Check(
	ctx sdk.Context,
	from string,
	to string,
	initiatedBy string,
	collection *types.TokenCollection,
	transferBalances []*types.Balance,
	memo string,
) (string, error) {
	totalBal, _, err := c.k.GetBalanceOrApplyDefault(ctx, collection, types.TotalAddress)
	if err != nil {
		return "failed to read TotalAddress", err
	}
	totalAmt := sdkmath.ZeroUint()
	if len(totalBal.Balances) > 0 {
		totalAmt = totalBal.Balances[0].Amount
	}
	stats, _ := c.k.GetCollectionStatsFromStore(ctx, collection.CollectionId)
	statsAmt := sdkmath.ZeroUint()
	if len(stats.Balances) > 0 {
		statsAmt = stats.Balances[0].Amount
	}
	*c.observations = append(*c.observations, mintStateObservation{
		recipient:      to,
		totalAmount:    totalAmt,
		statsAmount:    statsAmt,
		statsHolderCnt: stats.HolderCount,
		approvalLevel:  "global",
	})
	return "", nil
}

func TestMultiRecipientMint_FlushesTotalAndStatsBeforeRecipientCheckers(t *testing.T) {
	fullRange := []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.NewUint(math.MaxUint64)}}
	oneRange := []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.OneUint()}}

	t.Run("incoming custom checker observes flushed prior recipient mint without double counting", func(t *testing.T) {
		suite := new(TestSuite)
		suite.SetT(t)
		suite.SetupTest()

		var observations []mintStateObservation
		suite.app.TokenizationKeeper.RegisterCustomApprovalCriteriaChecker(func(approval *types.CollectionApproval) []approvalcriteria.ApprovalCriteriaChecker {
			if approval != nil && approval.ApprovalId == "bob-incoming-observer" {
				return []approvalcriteria.ApprovalCriteriaChecker{
					&mintObserverApprovalChecker{
						k:            suite.app.TokenizationKeeper,
						observations: &observations,
					},
				}
			}
			return nil
		})

		wctx := sdk.WrapSDKContext(suite.ctx)
		tokMsg := keeper.NewMsgServerImpl(suite.app.TokenizationKeeper)

		resp, err := tokMsg.UniversalUpdateCollection(wctx, &types.MsgUniversalUpdateCollection{
			Creator:                   bob,
			CollectionId:              sdkmath.ZeroUint(),
			UpdateValidTokenIds:       true,
			ValidTokenIds:             oneRange,
			UpdateCollectionApprovals: true,
			CollectionApprovals: []*types.CollectionApproval{{
				ApprovalId:        "mint-all",
				FromListId:        types.MintAddress,
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRange,
				TokenIds:          oneRange,
				OwnershipTimes:    fullRange,
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					OverridesToIncomingApprovals:   false,
				},
			}},
			DefaultBalances: &types.UserBalanceStore{AutoApproveAllIncomingTransfers: true},
		})
		require.NoError(t, err)

		// Give bob a custom incoming approval (turning off auto-approve for bob so it runs).
		_, err = tokMsg.UpdateUserApprovals(wctx, &types.MsgUpdateUserApprovals{
			Creator:                               bob,
			CollectionId:                          resp.CollectionId,
			UpdateAutoApproveAllIncomingTransfers: true,
			AutoApproveAllIncomingTransfers:       false,
			UpdateAutoApproveSelfInitiatedIncomingTransfers: true,
			AutoApproveSelfInitiatedIncomingTransfers:       false,
			UpdateIncomingApprovals:                         true,
			IncomingApprovals: []*types.UserIncomingApproval{{
				ApprovalId:        "bob-incoming-observer",
				FromListId:        types.MintAddress,
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRange,
				TokenIds:          oneRange,
				OwnershipTimes:    fullRange,
				ApprovalCriteria:  &types.IncomingApprovalCriteria{},
			}},
		})
		require.NoError(t, err)

		// Mint 5 to alice (coalesced), 5 to bob (triggers pre-flush of alice + post-flush of bob), 5 to charlie (coalesced until end).
		_, err = tokMsg.TransferTokens(wctx, &types.MsgTransferTokens{
			Creator:      bob,
			CollectionId: resp.CollectionId,
			Transfers: []*types.Transfer{{
				From:        types.MintAddress,
				ToAddresses: []string{alice, bob, charlie},
				Balances: []*types.Balance{{
					Amount:         sdkmath.NewUint(5),
					TokenIds:       oneRange,
					OwnershipTimes: fullRange,
				}},
			}},
		})
		require.NoError(t, err)

		// Bob's incoming checker must have observed alice's flushed mint (5 tokens, 1 holder).
		require.Len(t, observations, 1)
		require.Equal(t, bob, observations[0].recipient)
		require.True(t, observations[0].totalAmount.Equal(sdkmath.NewUint(5)), "expected TotalAddress=5 before bob, got %s", observations[0].totalAmount)
		require.True(t, observations[0].statsAmount.Equal(sdkmath.NewUint(5)), "expected CollectionStats.Balances=5 before bob, got %s", observations[0].statsAmount)
		require.True(t, observations[0].statsHolderCnt.Equal(sdkmath.OneUint()), "expected HolderCount=1 before bob, got %s", observations[0].statsHolderCnt)

		// Final invariants: exact total of 15 and 3 holders, never double-counted.
		col, found := suite.app.TokenizationKeeper.GetCollectionFromStore(suite.ctx, resp.CollectionId)
		require.True(t, found)
		totalBal, _, err := suite.app.TokenizationKeeper.GetBalanceOrApplyDefault(suite.ctx, col, types.TotalAddress)
		require.NoError(t, err)
		require.Len(t, totalBal.Balances, 1)
		require.True(t, totalBal.Balances[0].Amount.Equal(sdkmath.NewUint(15)), "expected TotalAddress=15, got %s", totalBal.Balances[0].Amount)

		stats, statsFound := suite.app.TokenizationKeeper.GetCollectionStatsFromStore(suite.ctx, resp.CollectionId)
		require.True(t, statsFound)
		require.True(t, stats.HolderCount.Equal(sdkmath.NewUint(3)), "expected HolderCount=3, got %s", stats.HolderCount)
		require.Len(t, stats.Balances, 1)
		require.True(t, stats.Balances[0].Amount.Equal(sdkmath.NewUint(15)), "expected CollectionStats.Balances=15, got %s", stats.Balances[0].Amount)
	})

	t.Run("global transfer checker observes updated TotalAddress and CollectionStats for every recipient", func(t *testing.T) {
		suite := new(TestSuite)
		suite.SetT(t)
		suite.SetupTest()

		var observations []mintStateObservation
		suite.app.TokenizationKeeper.RegisterCustomGlobalTransferChecker(
			func(ctx sdk.Context, from string, to string, initiatedBy string, collection *types.TokenCollection, transferBalances []*types.Balance, memo string) []keeper.GlobalTransferChecker {
				return []keeper.GlobalTransferChecker{
					&mintObserverGlobalChecker{
						k:            suite.app.TokenizationKeeper,
						observations: &observations,
					},
				}
			},
		)

		wctx := sdk.WrapSDKContext(suite.ctx)
		tokMsg := keeper.NewMsgServerImpl(suite.app.TokenizationKeeper)

		resp, err := tokMsg.UniversalUpdateCollection(wctx, &types.MsgUniversalUpdateCollection{
			Creator:                   bob,
			CollectionId:              sdkmath.ZeroUint(),
			UpdateValidTokenIds:       true,
			ValidTokenIds:             oneRange,
			UpdateCollectionApprovals: true,
			CollectionApprovals: []*types.CollectionApproval{{
				ApprovalId:        "mint-all",
				FromListId:        types.MintAddress,
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRange,
				TokenIds:          oneRange,
				OwnershipTimes:    fullRange,
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					OverridesToIncomingApprovals:   true,
				},
			}},
			DefaultBalances: &types.UserBalanceStore{AutoApproveAllIncomingTransfers: true},
		})
		require.NoError(t, err)

		_, err = tokMsg.TransferTokens(wctx, &types.MsgTransferTokens{
			Creator:      bob,
			CollectionId: resp.CollectionId,
			Transfers: []*types.Transfer{{
				From:        types.MintAddress,
				ToAddresses: []string{alice, bob, charlie},
				Balances: []*types.Balance{{
					Amount:         sdkmath.NewUint(4),
					TokenIds:       oneRange,
					OwnershipTimes: fullRange,
				}},
			}},
		})
		require.NoError(t, err)

		require.Len(t, observations, 3)
		// Before alice: 0 minted, 0 holders.
		require.True(t, observations[0].totalAmount.Equal(sdkmath.ZeroUint()))
		require.True(t, observations[0].statsAmount.Equal(sdkmath.ZeroUint()))
		require.True(t, observations[0].statsHolderCnt.Equal(sdkmath.ZeroUint()))
		// Before bob: 4 minted, 1 holder.
		require.True(t, observations[1].totalAmount.Equal(sdkmath.NewUint(4)))
		require.True(t, observations[1].statsAmount.Equal(sdkmath.NewUint(4)))
		require.True(t, observations[1].statsHolderCnt.Equal(sdkmath.OneUint()))
		// Before charlie: 8 minted, 2 holders.
		require.True(t, observations[2].totalAmount.Equal(sdkmath.NewUint(8)))
		require.True(t, observations[2].statsAmount.Equal(sdkmath.NewUint(8)))
		require.True(t, observations[2].statsHolderCnt.Equal(sdkmath.NewUint(2)))

		// Final invariants: 12 minted, 3 holders.
		col, found := suite.app.TokenizationKeeper.GetCollectionFromStore(suite.ctx, resp.CollectionId)
		require.True(t, found)
		totalBal, _, err := suite.app.TokenizationKeeper.GetBalanceOrApplyDefault(suite.ctx, col, types.TotalAddress)
		require.NoError(t, err)
		require.True(t, totalBal.Balances[0].Amount.Equal(sdkmath.NewUint(12)))

		stats, statsFound := suite.app.TokenizationKeeper.GetCollectionStatsFromStore(suite.ctx, resp.CollectionId)
		require.True(t, statsFound)
		require.True(t, stats.HolderCount.Equal(sdkmath.NewUint(3)))
		require.True(t, stats.Balances[0].Amount.Equal(sdkmath.NewUint(12)))
	})
}

func TestAfterOneUseUserApproval_NotReusedAcrossSplitCollectionApprovalSlices(t *testing.T) {
	fullRange := []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.NewUint(math.MaxUint64)}}
	tok1 := []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.OneUint()}}
	tok2 := []*types.UintRange{{Start: sdkmath.NewUint(2), End: sdkmath.NewUint(2)}}
	tok12 := []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.NewUint(2)}}

	setupSplitCollection := func(t *testing.T) (*TestSuite, sdkmath.Uint) {
		suite := new(TestSuite)
		suite.SetT(t)
		suite.SetupTest()
		wctx := sdk.WrapSDKContext(suite.ctx)
		tokMsg := keeper.NewMsgServerImpl(suite.app.TokenizationKeeper)

		resp, err := tokMsg.UniversalUpdateCollection(wctx, &types.MsgUniversalUpdateCollection{
			Creator:                   bob,
			CollectionId:              sdkmath.ZeroUint(),
			UpdateValidTokenIds:       true,
			ValidTokenIds:             tok12,
			UpdateCollectionApprovals: true,
			CollectionApprovals: []*types.CollectionApproval{
				{
					ApprovalId:        "mint-init",
					FromListId:        types.MintAddress,
					ToListId:          "AllWithoutMint",
					InitiatedByListId: bob,
					TransferTimes:     fullRange,
					TokenIds:          tok12,
					OwnershipTimes:    fullRange,
					ApprovalCriteria: &types.ApprovalCriteria{
						OverridesFromOutgoingApprovals: true,
						OverridesToIncomingApprovals:   true,
					},
				},
				{
					ApprovalId:        "slice-1",
					FromListId:        "AllWithoutMint",
					ToListId:          "AllWithoutMint",
					InitiatedByListId: "AllWithoutMint",
					TransferTimes:     fullRange,
					TokenIds:          tok1,
					OwnershipTimes:    fullRange,
					ApprovalCriteria: &types.ApprovalCriteria{
						OverridesFromOutgoingApprovals: false,
						OverridesToIncomingApprovals:   false,
					},
				},
				{
					ApprovalId:        "slice-2",
					FromListId:        "AllWithoutMint",
					ToListId:          "AllWithoutMint",
					InitiatedByListId: "AllWithoutMint",
					TransferTimes:     fullRange,
					TokenIds:          tok2,
					OwnershipTimes:    fullRange,
					ApprovalCriteria: &types.ApprovalCriteria{
						OverridesFromOutgoingApprovals: false,
						OverridesToIncomingApprovals:   false,
					},
				},
			},
			DefaultBalances: &types.UserBalanceStore{AutoApproveAllIncomingTransfers: true},
		})
		require.NoError(t, err)

		// Mint tokens 1 and 2 to alice.
		_, err = tokMsg.TransferTokens(wctx, &types.MsgTransferTokens{
			Creator:      bob,
			CollectionId: resp.CollectionId,
			Transfers: []*types.Transfer{{
				From:        types.MintAddress,
				ToAddresses: []string{alice},
				Balances: []*types.Balance{{
					Amount:         sdkmath.NewUint(5),
					TokenIds:       tok12,
					OwnershipTimes: fullRange,
				}},
			}},
		})
		require.NoError(t, err)

		return suite, resp.CollectionId
	}

	t.Run("outgoing AfterOneUse approval cannot satisfy two split collection slices", func(t *testing.T) {
		suite, colId := setupSplitCollection(t)
		wctx := sdk.WrapSDKContext(suite.ctx)
		tokMsg := keeper.NewMsgServerImpl(suite.app.TokenizationKeeper)

		// Alice grants a single AfterOneUse outgoing approval covering [1-2] for charlie to initiate.
		_, err := tokMsg.UpdateUserApprovals(wctx, &types.MsgUpdateUserApprovals{
			Creator:                 alice,
			CollectionId:            colId,
			UpdateOutgoingApprovals: true,
			OutgoingApprovals: []*types.UserOutgoingApproval{{
				ApprovalId:        "out-once",
				ToListId:          bob,
				InitiatedByListId: charlie,
				TransferTimes:     fullRange,
				TokenIds:          tok12,
				OwnershipTimes:    fullRange,
				ApprovalCriteria: &types.OutgoingApprovalCriteria{
					AutoDeletionOptions: &types.AutoDeletionOptions{
						AfterOneUse: true,
					},
				},
			}},
		})
		require.NoError(t, err)

		// Charlie tries to transfer BOTH token 1 and token 2 in one transfer (split across slice-1 and slice-2).
		_, err = tokMsg.TransferTokens(wctx, &types.MsgTransferTokens{
			Creator:      charlie,
			CollectionId: colId,
			Transfers: []*types.Transfer{{
				From:        alice,
				ToAddresses: []string{bob},
				Balances: []*types.Balance{{
					Amount:         sdkmath.OneUint(),
					TokenIds:       tok12,
					OwnershipTimes: fullRange,
				}},
			}},
		})
		require.Error(t, err, "single-use outgoing approval must not be reused across split slices")

		// Adding a second AfterOneUse outgoing approval covering token 2 allows the split transfer to succeed,
		// and both single-use approvals are deleted afterward.
		_, err = tokMsg.UpdateUserApprovals(wctx, &types.MsgUpdateUserApprovals{
			Creator:                 alice,
			CollectionId:            colId,
			UpdateOutgoingApprovals: true,
			OutgoingApprovals: []*types.UserOutgoingApproval{
				{
					ApprovalId:        "out-once",
					ToListId:          bob,
					InitiatedByListId: charlie,
					TransferTimes:     fullRange,
					TokenIds:          tok12,
					OwnershipTimes:    fullRange,
					ApprovalCriteria: &types.OutgoingApprovalCriteria{
						AutoDeletionOptions: &types.AutoDeletionOptions{AfterOneUse: true},
					},
				},
				{
					ApprovalId:        "out-second",
					ToListId:          bob,
					InitiatedByListId: charlie,
					TransferTimes:     fullRange,
					TokenIds:          tok2,
					OwnershipTimes:    fullRange,
					ApprovalCriteria: &types.OutgoingApprovalCriteria{
						AutoDeletionOptions: &types.AutoDeletionOptions{AfterOneUse: true},
					},
				},
			},
		})
		require.NoError(t, err)

		_, err = tokMsg.TransferTokens(wctx, &types.MsgTransferTokens{
			Creator:      charlie,
			CollectionId: colId,
			Transfers: []*types.Transfer{{
				From:        alice,
				ToAddresses: []string{bob},
				Balances: []*types.Balance{{
					Amount:         sdkmath.OneUint(),
					TokenIds:       tok12,
					OwnershipTimes: fullRange,
				}},
			}},
		})
		require.NoError(t, err)

		aliceStore, found := suite.app.TokenizationKeeper.GetUserBalanceFromStore(suite.ctx, keeper.ConstructBalanceKey(alice, colId))
		require.True(t, found)
		require.Empty(t, aliceStore.OutgoingApprovals, "both single-use outgoing approvals must be deleted after use")
	})

	t.Run("incoming AfterOneUse approval cannot satisfy two split collection slices", func(t *testing.T) {
		suite, colId := setupSplitCollection(t)
		wctx := sdk.WrapSDKContext(suite.ctx)
		tokMsg := keeper.NewMsgServerImpl(suite.app.TokenizationKeeper)

		// Bob disables auto-approve incoming and grants a single AfterOneUse incoming approval covering [1-2].
		_, err := tokMsg.UpdateUserApprovals(wctx, &types.MsgUpdateUserApprovals{
			Creator:                               bob,
			CollectionId:                          colId,
			UpdateAutoApproveAllIncomingTransfers: true,
			AutoApproveAllIncomingTransfers:       false,
			UpdateAutoApproveSelfInitiatedIncomingTransfers: true,
			AutoApproveSelfInitiatedIncomingTransfers:       false,
			UpdateIncomingApprovals:                         true,
			IncomingApprovals: []*types.UserIncomingApproval{{
				ApprovalId:        "in-once",
				FromListId:        alice,
				InitiatedByListId: alice,
				TransferTimes:     fullRange,
				TokenIds:          tok12,
				OwnershipTimes:    fullRange,
				ApprovalCriteria: &types.IncomingApprovalCriteria{
					AutoDeletionOptions: &types.AutoDeletionOptions{
						AfterOneUse: true,
					},
				},
			}},
		})
		require.NoError(t, err)

		// Alice (self-initiated outgoing) tries to transfer BOTH token 1 and token 2 to bob in one transfer.
		_, err = tokMsg.TransferTokens(wctx, &types.MsgTransferTokens{
			Creator:      alice,
			CollectionId: colId,
			Transfers: []*types.Transfer{{
				From:        alice,
				ToAddresses: []string{bob},
				Balances: []*types.Balance{{
					Amount:         sdkmath.OneUint(),
					TokenIds:       tok12,
					OwnershipTimes: fullRange,
				}},
			}},
		})
		require.Error(t, err, "single-use incoming approval must not be reused across split slices")
	})
}
