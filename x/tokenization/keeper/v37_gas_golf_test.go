package keeper_test

import (
	"testing"

	sdkmath "cosmossdk.io/math"
	approvalcriteria "github.com/bitbadges/bitbadgeschain/x/tokenization/approval_criteria"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/suite"
)

type V37GasGolfTestSuite struct {
	BaseTestSuite
}

func TestV37GasGolfTestSuite(t *testing.T) {
	suite.Run(t, new(V37GasGolfTestSuite))
}

func (suite *V37GasGolfTestSuite) SetupTest() {
	suite.BaseTestSuite.SetupTest()
}

// TestPoolWithdrawal_NoApprovalVersionLeakAndSecurityBoundaries verifies that
// SendNativeTokensFromAddressWithPoolApprovals:
//   - creates ZERO ApprovalVersion keys in KVStore (plugs the unbounded state leak),
//   - leaves ZERO one-time outgoing approvals in the pool's UserBalanceStore,
//   - STILL enforces recipient incoming approvals (never bypasses user opt-out),
//   - STILL enforces collection-level approvals and archived collection restrictions.
func (suite *V37GasGolfTestSuite) TestPoolWithdrawal_NoApprovalVersionLeakAndSecurityBoundaries() {
	wctx := sdk.WrapSDKContext(suite.ctx)
	k := suite.app.TokenizationKeeper

	// Create collection with an alias path where collection approval does NOT override
	// outgoing or incoming user approvals, so both sides are actively enforced.
	collectionsToCreate := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	collectionsToCreate[0].AliasPathsToAdd = []*types.AliasPathAddObject{
		{
			Denom: "noleak",
			Conversion: &types.ConversionWithoutDenom{
				SideA: &types.ConversionSideA{Amount: sdkmath.NewUint(1)},
				SideB: []*types.Balance{
					{
						Amount:         sdkmath.NewUint(1),
						OwnershipTimes: GetFullUintRanges(),
						TokenIds:       GetOneUintRange(),
					},
				},
			},
			Symbol:     "NLK",
			DenomUnits: []*types.DenomUnit{{Decimals: sdkmath.NewUint(6), Symbol: "noleak", IsDefaultDisplay: true}},
		},
	}
	collectionsToCreate[0].CollectionApprovals = append(collectionsToCreate[0].CollectionApprovals, &types.CollectionApproval{
		ApprovalId:        "pool-transfer-no-override",
		TransferTimes:     GetFullUintRanges(),
		OwnershipTimes:    GetFullUintRanges(),
		TokenIds:          GetOneUintRange(),
		FromListId:        "AllWithoutMint",
		ToListId:          "AllWithoutMint",
		InitiatedByListId: "AllWithoutMint",
		ApprovalCriteria: &types.ApprovalCriteria{
			OverridesFromOutgoingApprovals: false,
			OverridesToIncomingApprovals:   false,
		},
	})

	err := CreateCollections(&suite.BaseTestSuite, wctx, collectionsToCreate)
	suite.Require().NoError(err)

	col, err := GetCollection(&suite.BaseTestSuite, wctx, sdkmath.NewUint(1))
	suite.Require().NoError(err)
	aliasDenom := keeper.AliasDenomPrefix + col.CollectionId.String() + ":noleak"

	// Mint 50 tokens to pool stand-in (charlie).
	poolAddr := charlie
	suite.Require().NoError(k.SetReservedProtocolAddressInStore(suite.ctx, poolAddr, true))
	err = TransferTokens(&suite.BaseTestSuite, wctx, &types.MsgTransferTokens{
		Creator:      bob,
		CollectionId: col.CollectionId,
		Transfers: []*types.Transfer{{
			From:        types.MintAddress,
			ToAddresses: []string{poolAddr},
			Balances: []*types.Balance{{
				Amount:         sdkmath.NewUint(50),
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			}},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
				ApprovalId:      "mint-test",
				ApprovalLevel:   "collection",
				ApproverAddress: "",
				Version:         sdkmath.NewUint(0),
			}},
		}},
	})
	suite.Require().NoError(err)

	// Opt alice OUT of all incoming approvals (both all-incoming and self-initiated-incoming).
	err = UpdateUserApprovals(&suite.BaseTestSuite, wctx, &types.MsgUpdateUserApprovals{
		Creator:                               alice,
		CollectionId:                          col.CollectionId,
		UpdateAutoApproveAllIncomingTransfers: true,
		AutoApproveAllIncomingTransfers:       false,
		UpdateAutoApproveSelfInitiatedIncomingTransfers: true,
		AutoApproveSelfInitiatedIncomingTransfers:       false,
	})
	suite.Require().NoError(err)

	// Snapshot ApprovalVersion keys before withdrawals.
	_, versionsBefore, err := k.GetApprovalTrackerVersionsFromStore(suite.ctx)
	suite.Require().NoError(err)

	// 1. Recipient opted out of incoming transfers -> pool withdrawal MUST fail!
	err = k.SendNativeTokensFromAddressWithPoolApprovals(suite.ctx, poolAddr, alice, aliasDenom, sdkmath.NewUint(5))
	suite.Require().Error(err, "pool withdrawal must NOT bypass recipient incoming approval opt-out")

	// 2. Opt alice back into AutoApproveAllIncomingTransfers -> pool withdrawal MUST succeed!
	err = UpdateUserApprovals(&suite.BaseTestSuite, wctx, &types.MsgUpdateUserApprovals{
		Creator:                               alice,
		CollectionId:                          col.CollectionId,
		UpdateAutoApproveAllIncomingTransfers: true,
		AutoApproveAllIncomingTransfers:       true,
	})
	suite.Require().NoError(err)

	for i := 0; i < 5; i++ {
		suite.ctx = suite.ctx.WithBlockHeight(suite.ctx.BlockHeight() + 1)
		err = k.SendNativeTokensFromAddressWithPoolApprovals(suite.ctx, poolAddr, alice, aliasDenom, sdkmath.NewUint(2))
		suite.Require().NoError(err)
	}

	// Verify ZERO new ApprovalVersion keys were leaked across all 5 withdrawals!
	_, versionsAfter, err := k.GetApprovalTrackerVersionsFromStore(suite.ctx)
	suite.Require().NoError(err)
	suite.Require().Equal(versionsBefore, versionsAfter, "pool withdrawals must NOT leak ApprovalVersion KVStore keys")

	// Verify pool balance store has ZERO outgoing approvals and exact deducted balance (50 - 10 = 40).
	poolBal, found := k.GetUserBalanceFromStore(suite.ctx, keeper.ConstructBalanceKey(poolAddr, col.CollectionId))
	suite.Require().True(found)
	suite.Require().Empty(poolBal.OutgoingApprovals)
	suite.Require().Len(poolBal.Balances, 1)
	suite.Require().Equal(sdkmath.NewUint(40), poolBal.Balances[0].Amount)

	// Verify alice received exact 10 tokens.
	aliceBal, found := k.GetUserBalanceFromStore(suite.ctx, keeper.ConstructBalanceKey(alice, col.CollectionId))
	suite.Require().True(found)
	suite.Require().Len(aliceBal.Balances, 1)
	suite.Require().Equal(sdkmath.NewUint(10), aliceBal.Balances[0].Amount)

	// 3. Archive collection (freeze all transfers) -> pool withdrawal MUST fail!
	col.IsArchived = true
	suite.Require().NoError(k.SetCollectionInStore(suite.ctx, col, false))

	err = k.SendNativeTokensFromAddressWithPoolApprovals(suite.ctx, poolAddr, alice, aliasDenom, sdkmath.NewUint(1))
	suite.Require().Error(err, "pool withdrawal must NOT bypass archived collection check")
}

// TestBatchTransfer_CoalescedFromWriteHolderCountAndMustOwnTokensFlush verifies that:
//   - A 10-recipient batch transfer coalesces fromUserBalance writes while preserving
//     exact balances and exact CollectionStats.HolderCount (both when sender retains
//     balance and when sender empties to zero on the final recipient).
//   - When a mid-batch recipient has an incoming approval with MustOwnTokens referencing
//     from's balance in the same collection, fromUserBalance is flushed BEFORE that
//     recipient's HandleTransfer runs so MustOwnTokens sees the exact post-deduction state.
func (suite *V37GasGolfTestSuite) TestBatchTransfer_CoalescedFromWriteHolderCountAndMustOwnTokensFlush() {
	wctx := sdk.WrapSDKContext(suite.ctx)
	k := suite.app.TokenizationKeeper

	collectionsToCreate := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	collectionsToCreate[0].Transfers = nil // don't pre-mint to bob during CreateCollections
	collectionsToCreate[0].CollectionApprovals = append(collectionsToCreate[0].CollectionApprovals, &types.CollectionApproval{
		ApprovalId:        "user-transfer",
		TransferTimes:     GetFullUintRanges(),
		OwnershipTimes:    GetFullUintRanges(),
		TokenIds:          GetOneUintRange(),
		FromListId:        "AllWithoutMint",
		ToListId:          "AllWithoutMint",
		InitiatedByListId: "AllWithoutMint",
		ApprovalCriteria: &types.ApprovalCriteria{
			OverridesFromOutgoingApprovals: false,
			OverridesToIncomingApprovals:   false,
		},
	})
	suite.Require().NoError(CreateCollections(&suite.BaseTestSuite, wctx, collectionsToCreate))

	colID := sdkmath.NewUint(1)
	col, found := k.GetCollectionFromStore(suite.ctx, colID)
	suite.Require().True(found)
	col.DefaultBalances.AutoApproveAllIncomingTransfers = true
	col.DefaultBalances.AutoApproveSelfInitiatedOutgoingTransfers = true
	suite.Require().NoError(k.SetCollectionInStore(suite.ctx, col, false))

	// Mint 10 tokens to bob (holder count becomes 1).
	suite.Require().NoError(TransferTokens(&suite.BaseTestSuite, wctx, &types.MsgTransferTokens{
		Creator:      bob,
		CollectionId: colID,
		Transfers: []*types.Transfer{{
			From:        types.MintAddress,
			ToAddresses: []string{bob},
			Balances: []*types.Balance{{
				Amount:         sdkmath.NewUint(10),
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			}},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
				ApprovalId:      "mint-test",
				ApprovalLevel:   "collection",
				ApproverAddress: "",
				Version:         sdkmath.NewUint(0),
			}},
		}},
	}))

	stats, found := k.GetCollectionStatsFromStore(suite.ctx, colID)
	suite.Require().True(found)
	suite.Require().Equal(sdkmath.NewUint(1), stats.HolderCount)

	// Build 10 distinct recipients and transfer 1 token to each, emptying bob from 10 -> 0.
	recipients := make([]string, 10)
	for i := 0; i < 10; i++ {
		addrBytes := make([]byte, 20)
		addrBytes[0] = 0x55
		addrBytes[19] = byte(i + 1)
		recipients[i] = sdk.AccAddress(addrBytes).String()
	}

	suite.Require().NoError(TransferTokens(&suite.BaseTestSuite, wctx, &types.MsgTransferTokens{
		Creator:      bob,
		CollectionId: colID,
		Transfers: []*types.Transfer{{
			From:        bob,
			ToAddresses: recipients,
			Balances: []*types.Balance{{
				Amount:         sdkmath.NewUint(1),
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			}},
		}},
	}))

	// Bob should now have 0 balance; all 10 recipients should have 1; HolderCount must be 10 (bob emptied, 10 new holders).
	bobBal, found := k.GetUserBalanceFromStore(suite.ctx, keeper.ConstructBalanceKey(bob, colID))
	suite.Require().True(found)
	suite.Require().Empty(types.FilterZeroBalances(bobBal.Balances))

	for _, r := range recipients {
		rBal, rFound := k.GetUserBalanceFromStore(suite.ctx, keeper.ConstructBalanceKey(r, colID))
		suite.Require().True(rFound)
		suite.Require().Len(rBal.Balances, 1)
		suite.Require().Equal(sdkmath.NewUint(1), rBal.Balances[0].Amount)
	}

	stats, found = k.GetCollectionStatsFromStore(suite.ctx, colID)
	suite.Require().True(found)
	suite.Require().Equal(sdkmath.NewUint(10), stats.HolderCount, "holder count must equal 10 after bob empties to 10 recipients")

	// Now test mid-batch flush when recipient #2 has a MustOwnTokens incoming approval
	// requiring the sender (alice) to still hold >= 10 tokens AFTER sending 6 to recipient #1.
	suite.Require().NoError(TransferTokens(&suite.BaseTestSuite, wctx, &types.MsgTransferTokens{
		Creator:      bob,
		CollectionId: colID,
		Transfers: []*types.Transfer{{
			From:        types.MintAddress,
			ToAddresses: []string{alice},
			Balances: []*types.Balance{{
				Amount:         sdkmath.NewUint(12),
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			}},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
				ApprovalId:      "mint-test",
				ApprovalLevel:   "collection",
				ApproverAddress: "",
				Version:         sdkmath.NewUint(0),
			}},
		}},
	}))

	// Configure charlie to opt out of auto-approve incoming and require sender (from) to own >= 10 tokens.
	suite.Require().NoError(UpdateUserApprovals(&suite.BaseTestSuite, wctx, &types.MsgUpdateUserApprovals{
		Creator:                               alice,
		CollectionId:                          colID,
		UpdateAutoApproveAllIncomingTransfers: true,
		AutoApproveAllIncomingTransfers:       true,
	}))
	suite.Require().NoError(UpdateUserApprovals(&suite.BaseTestSuite, wctx, &types.MsgUpdateUserApprovals{
		Creator:                               charlie,
		CollectionId:                          colID,
		UpdateAutoApproveAllIncomingTransfers: true,
		AutoApproveAllIncomingTransfers:       false,
		UpdateIncomingApprovals:               true,
		IncomingApprovals: []*types.UserIncomingApproval{{
			ApprovalId:        "require-sender-holds-10",
			FromListId:        "AllWithoutMint",
			InitiatedByListId: "AllWithoutMint",
			TransferTimes:     GetFullUintRanges(),
			TokenIds:          GetOneUintRange(),
			OwnershipTimes:    GetFullUintRanges(),
			ApprovalCriteria: &types.IncomingApprovalCriteria{
				MustOwnTokens: []*types.MustOwnTokens{{
					CollectionId:            colID,
					AmountRange:             &types.UintRange{Start: sdkmath.NewUint(10), End: sdkmath.NewUint(1000)},
					TokenIds:                GetOneUintRange(),
					OwnershipTimes:          GetFullUintRanges(),
					OverrideWithCurrentTime: false,
					MustSatisfyForAllAssets: true,
					OwnershipCheckParty:     "sender",
				}},
			},
		}},
	}))

	// Alice has 12 tokens. Sending 6 to [bob, charlie] leaves alice with 6 (< 10) when
	// charlie's MustOwnTokens runs. Because fromUserBalance is flushed before charlie's
	// HandleTransfer, MustOwnTokens MUST observe alice's updated balance (6) and REJECT!
	err := TransferTokens(&suite.BaseTestSuite, wctx, &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: colID,
		Transfers: []*types.Transfer{{
			From:        alice,
			ToAddresses: []string{bob, charlie},
			Balances: []*types.Balance{{
				Amount:         sdkmath.NewUint(6),
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			}},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
				ApprovalId:      "require-sender-holds-10",
				ApprovalLevel:   "incoming",
				ApproverAddress: charlie,
				Version:         sdkmath.NewUint(0),
			}},
		}},
	})
	suite.Require().Error(err, "mid-batch MustOwnTokens must see post-recipient-1 deducted balance of sender and fail")
}

type noopMatchedCustomChecker struct {
	calls *int
}

func (c *noopMatchedCustomChecker) Name() string { return "noopMatchedCustomChecker" }

func (c *noopMatchedCustomChecker) Check(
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
	if c.calls != nil {
		*c.calls++
	}
	return "", nil
}

// TestBatchTransfer_CustomIncomingApprovalCheckerNeverClobbersFromBalance reproduces
// the P0 supply-inflation counterexample: a custom approval criteria checker provider
// matches recipient #2's incoming approval ("charlie-custom-in") in a 2-recipient batch
// transfer [bob, charlie] from alice (10 minted, 5 each). Before the fix, fromDirty was
// not flushed before charlie's HandleTransfer and ranCustomApprovalChecker reloaded stale
// KVStore state (alice=10) over the in-memory balance (alice=5), leaving alice=5, bob=5,
// charlie=5 (total 15 instead of 10). After the fix, final balances must conserve supply:
// alice=0, bob=5, charlie=5.
func (suite *V37GasGolfTestSuite) TestBatchTransfer_CustomIncomingApprovalCheckerNeverClobbersFromBalance() {
	wctx := sdk.WrapSDKContext(suite.ctx)
	k := suite.app.TokenizationKeeper

	// Register a custom approval criteria checker provider that matches ONLY
	// recipient charlie's user-level incoming approval ("charlie-custom-in").
	active := true
	defer func() { active = false }()
	checkerCalls := 0
	k.RegisterCustomApprovalCriteriaChecker(func(approval *types.CollectionApproval) []approvalcriteria.ApprovalCriteriaChecker {
		if active && approval != nil && approval.ApprovalId == "charlie-custom-in" {
			return []approvalcriteria.ApprovalCriteriaChecker{&noopMatchedCustomChecker{calls: &checkerCalls}}
		}
		return nil
	})

	collectionsToCreate := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	collectionsToCreate[0].Transfers = nil
	collectionsToCreate[0].CollectionApprovals = append(collectionsToCreate[0].CollectionApprovals, &types.CollectionApproval{
		ApprovalId:        "user-transfer-no-override",
		TransferTimes:     GetFullUintRanges(),
		OwnershipTimes:    GetFullUintRanges(),
		TokenIds:          GetOneUintRange(),
		FromListId:        "AllWithoutMint",
		ToListId:          "AllWithoutMint",
		InitiatedByListId: "AllWithoutMint",
		ApprovalCriteria: &types.ApprovalCriteria{
			OverridesFromOutgoingApprovals: false,
			OverridesToIncomingApprovals:   false,
		},
	})
	suite.Require().NoError(CreateCollections(&suite.BaseTestSuite, wctx, collectionsToCreate))

	colID := sdkmath.NewUint(1)
	col, found := k.GetCollectionFromStore(suite.ctx, colID)
	suite.Require().True(found)
	col.DefaultBalances.AutoApproveAllIncomingTransfers = true
	col.DefaultBalances.AutoApproveSelfInitiatedOutgoingTransfers = true
	suite.Require().NoError(k.SetCollectionInStore(suite.ctx, col, false))

	// Mint 10 tokens to alice.
	suite.Require().NoError(TransferTokens(&suite.BaseTestSuite, wctx, &types.MsgTransferTokens{
		Creator:      bob,
		CollectionId: colID,
		Transfers: []*types.Transfer{{
			From:        types.MintAddress,
			ToAddresses: []string{alice},
			Balances: []*types.Balance{{
				Amount:         sdkmath.NewUint(10),
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			}},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
				ApprovalId:      "mint-test",
				ApprovalLevel:   "collection",
				ApproverAddress: "",
				Version:         sdkmath.NewUint(0),
			}},
		}},
	}))

	// Configure bob to auto-approve incoming, and charlie to opt out of auto-approve
	// incoming and require his explicit incoming approval "charlie-custom-in" (with
	// non-nil ApprovalCriteria so runApprovalCriteriaCheckers invokes the custom checker).
	suite.Require().NoError(UpdateUserApprovals(&suite.BaseTestSuite, wctx, &types.MsgUpdateUserApprovals{
		Creator:                               bob,
		CollectionId:                          colID,
		UpdateAutoApproveAllIncomingTransfers: true,
		AutoApproveAllIncomingTransfers:       true,
	}))
	suite.Require().NoError(UpdateUserApprovals(&suite.BaseTestSuite, wctx, &types.MsgUpdateUserApprovals{
		Creator:                               charlie,
		CollectionId:                          colID,
		UpdateAutoApproveAllIncomingTransfers: true,
		AutoApproveAllIncomingTransfers:       false,
		UpdateIncomingApprovals:               true,
		IncomingApprovals: []*types.UserIncomingApproval{{
			ApprovalId:        "charlie-custom-in",
			FromListId:        "AllWithoutMint",
			InitiatedByListId: "AllWithoutMint",
			TransferTimes:     GetFullUintRanges(),
			TokenIds:          GetOneUintRange(),
			OwnershipTimes:    GetFullUintRanges(),
			ApprovalCriteria:  &types.IncomingApprovalCriteria{},
		}},
	}))

	// Batch transfer 5 tokens each from alice to [bob, charlie].
	suite.Require().NoError(TransferTokens(&suite.BaseTestSuite, wctx, &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: colID,
		Transfers: []*types.Transfer{{
			From:        alice,
			ToAddresses: []string{bob, charlie},
			Balances: []*types.Balance{{
				Amount:         sdkmath.NewUint(5),
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			}},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
				ApprovalId:      "charlie-custom-in",
				ApprovalLevel:   "incoming",
				ApproverAddress: charlie,
				Version:         sdkmath.NewUint(0),
			}},
		}},
	}))

	suite.Require().GreaterOrEqual(checkerCalls, 1, "custom incoming approval checker must have executed")

	// Assert exact conservation of supply: alice=0, bob=5, charlie=5 (total 10).
	aliceBal, found := k.GetUserBalanceFromStore(suite.ctx, keeper.ConstructBalanceKey(alice, colID))
	suite.Require().True(found)
	suite.Require().Empty(types.FilterZeroBalances(aliceBal.Balances), "alice must have 0 balance after sending 5+5 of 10")

	bobBal, found := k.GetUserBalanceFromStore(suite.ctx, keeper.ConstructBalanceKey(bob, colID))
	suite.Require().True(found)
	suite.Require().Len(bobBal.Balances, 1)
	suite.Require().Equal(sdkmath.NewUint(5), bobBal.Balances[0].Amount)

	charlieBal, found := k.GetUserBalanceFromStore(suite.ctx, keeper.ConstructBalanceKey(charlie, colID))
	suite.Require().True(found)
	suite.Require().Len(charlieBal.Balances, 1)
	suite.Require().Equal(sdkmath.NewUint(5), charlieBal.Balances[0].Amount)
}

// TestFundCommunityPoolViaAliasDenom_MustOwnTokensOnNonEmptyDefaultBalances verifies
// that ensureCleanSystemRecipient persists an empty clean store for an uninitialized
// system recipient BEFORE MustOwnTokens runs, so a collection with non-empty
// DefaultBalances.Balances cannot erroneously satisfy MustOwnTokens(recipient, [1, 1000]).
func (suite *V37GasGolfTestSuite) TestFundCommunityPoolViaAliasDenom_MustOwnTokensOnNonEmptyDefaultBalances() {
	wctx := sdk.WrapSDKContext(suite.ctx)
	k := suite.app.TokenizationKeeper

	collectionsToCreate := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	collectionsToCreate[0].Transfers = nil
	collectionsToCreate[0].DefaultBalances = []*types.Balance{{
		Amount:         sdkmath.NewUint(100),
		TokenIds:       GetOneUintRange(),
		OwnershipTimes: GetFullUintRanges(),
	}}
	collectionsToCreate[0].AliasPathsToAdd = []*types.AliasPathAddObject{{
		Denom: "cpooltest",
		Conversion: &types.ConversionWithoutDenom{
			SideA: &types.ConversionSideA{Amount: sdkmath.NewUint(1)},
			SideB: []*types.Balance{{
				Amount:         sdkmath.NewUint(1),
				OwnershipTimes: GetFullUintRanges(),
				TokenIds:       GetOneUintRange(),
			}},
		},
		Symbol:     "CPL",
		DenomUnits: []*types.DenomUnit{{Decimals: sdkmath.NewUint(6), Symbol: "cpooltest", IsDefaultDisplay: true}},
	}}
	// Replace non-mint collection approvals with one requiring the recipient to own [1, 1000].
	collectionsToCreate[0].CollectionApprovals = []*types.CollectionApproval{
		collectionsToCreate[0].CollectionApprovals[0], // mint-test
		{
			ApprovalId:        "require-recipient-owns-token",
			TransferTimes:     GetFullUintRanges(),
			OwnershipTimes:    GetFullUintRanges(),
			TokenIds:          GetOneUintRange(),
			FromListId:        "AllWithoutMint",
			ToListId:          "AllWithoutMint",
			InitiatedByListId: "AllWithoutMint",
			ApprovalCriteria: &types.ApprovalCriteria{
				OverridesFromOutgoingApprovals: true,
				OverridesToIncomingApprovals:   false,
				MustOwnTokens: []*types.MustOwnTokens{{
					CollectionId:            sdkmath.NewUint(1),
					AmountRange:             &types.UintRange{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1000)},
					TokenIds:                GetOneUintRange(),
					OwnershipTimes:          GetFullUintRanges(),
					OverrideWithCurrentTime: false,
					MustSatisfyForAllAssets: true,
					OwnershipCheckParty:     "recipient",
				}},
			},
		},
	}

	suite.Require().NoError(CreateCollections(&suite.BaseTestSuite, wctx, collectionsToCreate))

	col, err := GetCollection(&suite.BaseTestSuite, wctx, sdkmath.NewUint(1))
	suite.Require().NoError(err)
	aliasDenom := keeper.AliasDenomPrefix + col.CollectionId.String() + ":cpooltest"

	// Mint 10 tokens to bob so bob has balance to send.
	suite.Require().NoError(TransferTokens(&suite.BaseTestSuite, wctx, &types.MsgTransferTokens{
		Creator:      bob,
		CollectionId: col.CollectionId,
		Transfers: []*types.Transfer{{
			From:        types.MintAddress,
			ToAddresses: []string{bob},
			Balances: []*types.Balance{{
				Amount:         sdkmath.NewUint(10),
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			}},
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
				ApprovalId:      "mint-test",
				ApprovalLevel:   "collection",
				ApproverAddress: "",
				Version:         sdkmath.NewUint(0),
			}},
		}},
	}))

	// Fresh unreserved system recipient address that has never held tokens.
	// Because ensureCleanSystemRecipient persists an empty store before MustOwnTokens runs,
	// MustOwnTokens(recipient, [1, 1000]) MUST see 0 balance (NOT DefaultBalances=100) and REJECT.
	freshAddrBytes := make([]byte, 20)
	freshAddrBytes[0] = 0x77
	freshAddrBytes[19] = 0x01
	freshCommunityPoolAddr := sdk.AccAddress(freshAddrBytes).String()

	err = k.FundCommunityPoolViaAliasDenom(suite.ctx, bob, freshCommunityPoolAddr, aliasDenom, sdkmath.NewUint(1))
	suite.Require().Error(err, "FundCommunityPoolViaAliasDenom must reject when MustOwnTokens(recipient) requires balance and recipient has no stored balance despite non-empty DefaultBalances")
}

// TestPoolWithdrawal_DirectLoadPreventsDefaultBalancesInheritanceOnUnreservedAddress
// verifies that SendNativeTokensFromAddressWithPoolApprovals loads the sender directly
// via GetUserBalanceFromStore, so an unreserved address with no stored balance neither
// inherits DefaultBalances.Balances nor writes ApprovalVersion keys for DefaultBalances approvals.
func (suite *V37GasGolfTestSuite) TestPoolWithdrawal_DirectLoadPreventsDefaultBalancesInheritanceOnUnreservedAddress() {
	wctx := sdk.WrapSDKContext(suite.ctx)
	k := suite.app.TokenizationKeeper

	collectionsToCreate := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	collectionsToCreate[0].Transfers = nil
	collectionsToCreate[0].DefaultBalances = []*types.Balance{{
		Amount:         sdkmath.NewUint(100),
		TokenIds:       GetOneUintRange(),
		OwnershipTimes: GetFullUintRanges(),
	}}
	collectionsToCreate[0].AliasPathsToAdd = []*types.AliasPathAddObject{{
		Denom: "directload",
		Conversion: &types.ConversionWithoutDenom{
			SideA: &types.ConversionSideA{Amount: sdkmath.NewUint(1)},
			SideB: []*types.Balance{{
				Amount:         sdkmath.NewUint(1),
				OwnershipTimes: GetFullUintRanges(),
				TokenIds:       GetOneUintRange(),
			}},
		},
		Symbol:     "DRL",
		DenomUnits: []*types.DenomUnit{{Decimals: sdkmath.NewUint(6), Symbol: "directload", IsDefaultDisplay: true}},
	}}
	collectionsToCreate[0].CollectionApprovals = append(collectionsToCreate[0].CollectionApprovals, &types.CollectionApproval{
		ApprovalId:        "open-transfer",
		TransferTimes:     GetFullUintRanges(),
		OwnershipTimes:    GetFullUintRanges(),
		TokenIds:          GetOneUintRange(),
		FromListId:        "AllWithoutMint",
		ToListId:          "AllWithoutMint",
		InitiatedByListId: "AllWithoutMint",
		ApprovalCriteria: &types.ApprovalCriteria{
			OverridesFromOutgoingApprovals: false,
			OverridesToIncomingApprovals:   true,
		},
	})
	suite.Require().NoError(CreateCollections(&suite.BaseTestSuite, wctx, collectionsToCreate))

	col, err := GetCollection(&suite.BaseTestSuite, wctx, sdkmath.NewUint(1))
	suite.Require().NoError(err)
	aliasDenom := keeper.AliasDenomPrefix + col.CollectionId.String() + ":directload"

	// Fresh unreserved address with NO stored UserBalanceStore.
	unreservedBytes := make([]byte, 20)
	unreservedBytes[0] = 0x88
	unreservedBytes[19] = 0x02
	unreservedPoolAddr := sdk.AccAddress(unreservedBytes).String()

	_, versionsBefore, err := k.GetApprovalTrackerVersionsFromStore(suite.ctx)
	suite.Require().NoError(err)

	// Must fail with inadequate balances (must NOT inherit DefaultBalances=100) and
	// must NOT write any ApprovalVersion keys for DefaultBalances' default approvals.
	err = k.SendNativeTokensFromAddressWithPoolApprovals(suite.ctx, unreservedPoolAddr, alice, aliasDenom, sdkmath.NewUint(1))
	suite.Require().Error(err, "unreserved pool sender with no stored balance must NOT inherit DefaultBalances")

	_, versionsAfter, err := k.GetApprovalTrackerVersionsFromStore(suite.ctx)
	suite.Require().NoError(err)
	suite.Require().Equal(versionsBefore, versionsAfter, "failed pool withdrawal on unreserved address must NOT write ApprovalVersion keys")
}
