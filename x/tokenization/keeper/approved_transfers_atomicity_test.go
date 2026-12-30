package keeper_test

import (
	"errors"

	sdkmath "cosmossdk.io/math"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	evmstoretypes "github.com/cosmos/evm/x/vm/store/types"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

type recordingSnapshotMultiStore struct {
	storetypes.MultiStore
	snapshots []int
	reverted  []int
}

var _ evmstoretypes.Snapshotter = (*recordingSnapshotMultiStore)(nil)

func (r *recordingSnapshotMultiStore) Snapshot() int {
	id := len(r.snapshots)
	r.snapshots = append(r.snapshots, id)
	return id
}

func (r *recordingSnapshotMultiStore) RevertToSnapshot(id int) {
	r.reverted = append(r.reverted, id)
}

func (suite *TestSuite) TestDeductAndGetUserApprovals_RollbackOnGetBalancesForIdsError() {
	k := suite.app.TokenizationKeeper
	wctx := sdk.WrapSDKContext(suite.ctx)

	collectionsToCreate := GetTransferableCollectionToCreateAllMintedToCreator(bob)
	collectionsToCreate[0].Transfers = nil
	suite.Require().NoError(CreateCollections(suite, wctx, collectionsToCreate))

	collection, err := GetCollection(suite, wctx, sdkmath.OneUint())
	suite.Require().NoError(err)

	approval := &types.CollectionApproval{
		ApprovalId:        "rollback-on-get-balances-err",
		FromListId:        "Mint",
		ToListId:          "All",
		InitiatedByListId: "All",
		TransferTimes:     GetFullUintRanges(),
		TokenIds:          GetOneUintRange(),
		OwnershipTimes:    GetFullUintRanges(),
		Version:           sdkmath.ZeroUint(),
		ApprovalCriteria: &types.ApprovalCriteria{
			OverridesFromOutgoingApprovals: true,
			OverridesToIncomingApprovals:   true,
			// Include a stateful criterion so DeductAndGetUserApprovals allocates an AtomicContext
			// and this test genuinely exercises snapshot rollback on GetBalancesForIds error.
			MaxNumTransfers: &types.MaxNumTransfers{
				OverallMaxNumTransfers: sdkmath.NewUint(10),
			},
		},
	}
	transfer := &types.Transfer{
		From:        "Mint",
		ToAddresses: []string{alice},
		Balances: []*types.Balance{{
			Amount:         sdkmath.OneUint(),
			TokenIds:       GetOneUintRange(),
			OwnershipTimes: GetFullUintRanges(),
		}},
		PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
			ApprovalId:      approval.ApprovalId,
			ApprovalLevel:   "collection",
			ApproverAddress: "",
			Version:         sdkmath.ZeroUint(),
		}},
	}

	snapStore := &recordingSnapshotMultiStore{MultiStore: suite.ctx.MultiStore()}
	snapCtx := suite.ctx.WithMultiStore(snapStore)

	restore := keeper.WithGetBalancesForIdsHook(func(ctx sdk.Context, idRanges []*types.UintRange, times []*types.UintRange, balances []*types.Balance) ([]*types.Balance, error) {
		return nil, errors.New("synthetic get balances error")
	})
	defer restore()

	eventTracking := &keeper.EventTracking{
		ApprovalsUsed: &[]keeper.ApprovalsUsed{},
		CoinTransfers: &[]keeper.CoinTransfers{},
	}
	_, err = k.DeductAndGetUserApprovals(
		snapCtx,
		collection,
		transfer.Balances,
		transfer,
		[]*types.CollectionApproval{approval},
		keeper.TransferMetadata{
			From:            "Mint",
			To:              alice,
			InitiatedBy:     bob,
			ApprovalLevel:   "collection",
			ApproverAddress: "",
		},
		eventTracking,
		"collection",
		nil,
	)
	suite.Require().Error(err)
	suite.Require().ErrorContains(err, "synthetic get balances error")
	suite.Require().Equal([]int{0}, snapStore.snapshots, "expected AtomicContext to take one snapshot")
	suite.Require().Equal([]int{0}, snapStore.reverted, "expected rollbackOnFailure to revert the snapshot on GetBalancesForIds error")
}

func (suite *TestSuite) TestDeductAndGetUserApprovals_VoteResetAtomicOnCachedCtx() {
	for _, bindPayload := range []bool{false, true} {
		name := "unbound"
		if bindPayload {
			name = "digest_bound"
		}
		suite.Run(name, func() {
			suite.SetupTest()
			k := suite.app.TokenizationKeeper
			wctx := sdk.WrapSDKContext(suite.ctx)

			proposalId := "atomic-reset-" + name
			challenge := &types.VotingChallenge{
				ProposalId:          proposalId,
				QuorumThreshold:     sdkmath.NewUint(100),
				Voters:              []*types.Voter{{Address: bob, Weight: sdkmath.OneUint()}},
				ResetAfterExecution: true,
				BindTransferPayload: bindPayload,
			}
			criteria := &types.ApprovalCriteria{
				VotingChallenges:               []*types.VotingChallenge{challenge},
				OverridesFromOutgoingApprovals: true,
				OverridesToIncomingApprovals:   true,
				ApprovalAmounts: &types.ApprovalAmounts{
					OverallApprovalAmount: sdkmath.NewUint(10),
					AmountTrackerId:       "tracker-" + name,
				},
			}
			suite.Require().NoError(CreateCollections(suite, wctx, []*types.MsgNewCollection{
				v35MintCollection(criteria, GetFullUintRanges()),
			}))

			collection, err := GetCollection(suite, wctx, sdkmath.OneUint())
			suite.Require().NoError(err)
			approval := collection.CollectionApprovals[0]

			transferBalances := []*types.Balance{{
				Amount:         sdkmath.OneUint(),
				TokenIds:       GetOneUintRange(),
				OwnershipTimes: GetFullUintRanges(),
			}}
			transferDigest := ""
			if bindPayload {
				transferDigest, err = types.ComputeTransferDigestWithCtx(suite.ctx, "Mint", alice, transferBalances)
				suite.Require().NoError(err)
			}

			server := keeper.NewMsgServerImpl(k)
			_, err = server.CastVote(wctx, &types.MsgCastVote{
				Creator:        bob,
				CollectionId:   collection.CollectionId,
				ApprovalLevel:  "collection",
				ApprovalId:     approval.ApprovalId,
				ProposalId:     proposalId,
				YesWeight:      sdkmath.NewUint(100),
				TransferDigest: transferDigest,
			})
			suite.Require().NoError(err)

			var voteKey, trackerKey string
			if bindPayload {
				voteKey = keeper.ConstructVotingTrackerKeyWithDigest(collection.CollectionId, "", "collection", approval.ApprovalId, proposalId, transferDigest, bob)
				trackerKey = keeper.ConstructVotingChallengeTrackerKeyWithDigest(collection.CollectionId, "", "collection", approval.ApprovalId, proposalId, transferDigest)
			} else {
				voteKey = keeper.ConstructVotingTrackerKey(collection.CollectionId, "", "collection", approval.ApprovalId, proposalId, bob)
				trackerKey = keeper.ConstructVotingChallengeTrackerKey(collection.CollectionId, "", "collection", approval.ApprovalId, proposalId)
			}

			hookCalled := false
			restore := keeper.WithDeleteAllVotesHook(func(orig keeper.DeleteAllVotesHookFunc) keeper.DeleteAllVotesHookFunc {
				return func(
					k keeper.Keeper,
					hookCtx sdk.Context,
					collectionId sdkmath.Uint,
					approverAddress string,
					approvalLevel string,
					approvalId string,
					pId string,
					digest string,
					voters []*types.Voter,
				) error {
					hookCalled = true
					// Approval tracker update must already be present on hookCtx (cachedCtx)
					// while NOT yet committed to the parent suite.ctx.
					_, foundInCached := k.GetApprovalTrackerFromStore(hookCtx, collectionId, approverAddress, approvalId, criteria.ApprovalAmounts.AmountTrackerId, approvalLevel, "overall", "")
					suite.Require().True(foundInCached, "approval tracker update must exist on cachedCtx during vote reset")
					_, foundInParent := k.GetApprovalTrackerFromStore(suite.ctx, collectionId, approverAddress, approvalId, criteria.ApprovalAmounts.AmountTrackerId, approvalLevel, "overall", "")
					suite.Require().False(foundInParent, "approval tracker update must not yet be committed to parent ctx before writeCache()")

					return orig(k, hookCtx, collectionId, approverAddress, approvalLevel, approvalId, pId, digest, voters)
				}
			})
			defer restore()

			transfer := &types.Transfer{
				From:        "Mint",
				ToAddresses: []string{alice},
				Balances:    transferBalances,
				PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
					ApprovalId:      approval.ApprovalId,
					ApprovalLevel:   "collection",
					ApproverAddress: "",
					Version:         approval.Version,
				}},
			}
			eventTracking := &keeper.EventTracking{
				ApprovalsUsed: &[]keeper.ApprovalsUsed{},
				CoinTransfers: &[]keeper.CoinTransfers{},
			}
			_, err = k.DeductAndGetUserApprovals(
				suite.ctx,
				collection,
				transfer.Balances,
				transfer,
				collection.CollectionApprovals,
				keeper.TransferMetadata{
					From:            "Mint",
					To:              alice,
					InitiatedBy:     bob,
					ApprovalLevel:   "collection",
					ApproverAddress: "",
				},
				eventTracking,
				"collection",
				nil,
			)
			suite.Require().NoError(err)
			suite.Require().True(hookCalled, "expected vote reset hook to be invoked")

			// After commit, both tracker increment and vote/challenge-tracker deletion are visible on parent ctx.
			_, trackerFound := k.GetApprovalTrackerFromStore(suite.ctx, collection.CollectionId, "", approval.ApprovalId, criteria.ApprovalAmounts.AmountTrackerId, "collection", "overall", "")
			suite.Require().True(trackerFound, "approval tracker should be committed on parent ctx")
			_, voteFound := k.GetVoteFromStore(suite.ctx, voteKey)
			suite.Require().False(voteFound, "vote should be deleted after commit")
			_, vTrackerFound := k.GetVotingChallengeTrackerFromStore(suite.ctx, trackerKey)
			suite.Require().False(vTrackerFound, "voting challenge tracker should be deleted after commit")
		})
	}
}

func (suite *TestSuite) TestDeductAndGetUserApprovals_VoteResetFailureRollsBackApprovalAtomically() {
	k := suite.app.TokenizationKeeper
	wctx := sdk.WrapSDKContext(suite.ctx)

	proposal1 := "proposal-reset-1"
	proposal2 := "proposal-reset-2"
	criteria := &types.ApprovalCriteria{
		VotingChallenges: []*types.VotingChallenge{
			{
				ProposalId:          proposal1,
				QuorumThreshold:     sdkmath.NewUint(100),
				Voters:              []*types.Voter{{Address: bob, Weight: sdkmath.OneUint()}},
				ResetAfterExecution: true,
			},
			{
				ProposalId:          proposal2,
				QuorumThreshold:     sdkmath.NewUint(100),
				Voters:              []*types.Voter{{Address: bob, Weight: sdkmath.OneUint()}},
				ResetAfterExecution: true,
			},
		},
		CoinTransfers: []*types.CoinTransfer{{
			To:    alice,
			Coins: []*sdk.Coin{{Denom: "ubadge", Amount: sdkmath.NewInt(50)}},
		}},
		ApprovalAmounts: &types.ApprovalAmounts{
			OverallApprovalAmount: sdkmath.NewUint(10),
			AmountTrackerId:       "atomic-rollback-tracker",
		},
		OverridesFromOutgoingApprovals: true,
		OverridesToIncomingApprovals:   true,
	}
	suite.Require().NoError(CreateCollections(suite, wctx, []*types.MsgNewCollection{
		v35MintCollection(criteria, GetFullUintRanges()),
	}))

	collection, err := GetCollection(suite, wctx, sdkmath.OneUint())
	suite.Require().NoError(err)
	approval := collection.CollectionApprovals[0]

	// Fund bob so the approval's CoinTransfer executes on cachedCtx.
	bobAcc := sdk.MustAccAddressFromBech32(bob)
	aliceAcc := sdk.MustAccAddressFromBech32(alice)
	fundCoins := sdk.NewCoins(sdk.NewInt64Coin("ubadge", 100))
	suite.Require().NoError(suite.app.BankKeeper.MintCoins(suite.ctx, "mint", fundCoins))
	suite.Require().NoError(suite.app.BankKeeper.SendCoinsFromModuleToAccount(suite.ctx, "mint", bobAcc, fundCoins))
	bobBefore := suite.app.BankKeeper.GetBalance(suite.ctx, bobAcc, "ubadge").Amount
	aliceBefore := suite.app.BankKeeper.GetBalance(suite.ctx, aliceAcc, "ubadge").Amount

	server := keeper.NewMsgServerImpl(k)
	for _, pId := range []string{proposal1, proposal2} {
		_, err = server.CastVote(wctx, &types.MsgCastVote{
			Creator:       bob,
			CollectionId:  collection.CollectionId,
			ApprovalLevel: "collection",
			ApprovalId:    approval.ApprovalId,
			ProposalId:    pId,
			YesWeight:     sdkmath.NewUint(100),
		})
		suite.Require().NoError(err)
	}

	// Let proposal1 reset succeed on cachedCtx, then fail proposal2 reset.
	restore := keeper.WithDeleteAllVotesHook(func(orig keeper.DeleteAllVotesHookFunc) keeper.DeleteAllVotesHookFunc {
		return func(
			k keeper.Keeper,
			hookCtx sdk.Context,
			collectionId sdkmath.Uint,
			approverAddress string,
			approvalLevel string,
			approvalId string,
			pId string,
			digest string,
			voters []*types.Voter,
		) error {
			if pId == proposal2 {
				return errors.New("synthetic vote reset failure")
			}
			return orig(k, hookCtx, collectionId, approverAddress, approvalLevel, approvalId, pId, digest, voters)
		}
	})
	defer restore()

	transfer := &types.Transfer{
		From:        "Mint",
		ToAddresses: []string{alice},
		Balances: []*types.Balance{{
			Amount:         sdkmath.OneUint(),
			TokenIds:       GetOneUintRange(),
			OwnershipTimes: GetFullUintRanges(),
		}},
		PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
			ApprovalId:      approval.ApprovalId,
			ApprovalLevel:   "collection",
			ApproverAddress: "",
			Version:         approval.Version,
		}},
	}
	eventTracking := &keeper.EventTracking{
		ApprovalsUsed: &[]keeper.ApprovalsUsed{},
		CoinTransfers: &[]keeper.CoinTransfers{},
	}
	_, err = k.DeductAndGetUserApprovals(
		suite.ctx,
		collection,
		transfer.Balances,
		transfer,
		collection.CollectionApprovals,
		keeper.TransferMetadata{
			From:            "Mint",
			To:              alice,
			InitiatedBy:     bob,
			ApprovalLevel:   "collection",
			ApproverAddress: "",
		},
		eventTracking,
		"collection",
		nil,
	)
	suite.Require().Error(err)
	suite.Require().ErrorContains(err, "synthetic vote reset failure")

	// All per-approval side effects must have been rolled back atomically:
	// 1. Coin transfer reverted
	suite.Require().Equal(bobBefore, suite.app.BankKeeper.GetBalance(suite.ctx, bobAcc, "ubadge").Amount)
	suite.Require().Equal(aliceBefore, suite.app.BankKeeper.GetBalance(suite.ctx, aliceAcc, "ubadge").Amount)
	suite.Require().Empty(*eventTracking.CoinTransfers, "eventTracking.CoinTransfers must be rolled back")

	// 2. Approval tracker reverted
	_, trackerFound := k.GetApprovalTrackerFromStore(suite.ctx, collection.CollectionId, "", approval.ApprovalId, criteria.ApprovalAmounts.AmountTrackerId, "collection", "overall", "")
	suite.Require().False(trackerFound, "approval tracker must not be committed on vote reset failure")

	// 3. First proposal's vote and challenge tracker are preserved (their deletion on cachedCtx rolled back)
	voteKey1 := keeper.ConstructVotingTrackerKey(collection.CollectionId, "", "collection", approval.ApprovalId, proposal1, bob)
	_, vote1Found := k.GetVoteFromStore(suite.ctx, voteKey1)
	suite.Require().True(vote1Found, "proposal1 vote deletion must roll back when proposal2 reset fails")
	trackerKey1 := keeper.ConstructVotingChallengeTrackerKey(collection.CollectionId, "", "collection", approval.ApprovalId, proposal1)
	_, vTracker1Found := k.GetVotingChallengeTrackerFromStore(suite.ctx, trackerKey1)
	suite.Require().True(vTracker1Found, "proposal1 voting challenge tracker deletion must roll back when proposal2 reset fails")
}
