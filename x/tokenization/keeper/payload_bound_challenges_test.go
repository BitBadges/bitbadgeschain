package keeper_test

import (
	"context"
	"encoding/hex"
	"fmt"
	"math"
	"strings"
	"time"

	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	tokenization "github.com/bitbadges/bitbadgeschain/x/tokenization/module"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	ethcrypto "github.com/ethereum/go-ethereum/crypto"
)

func signETHPersonalMessage(secretHex string, message string) (string, error) {
	key, err := ethcrypto.HexToECDSA(secretHex)
	if err != nil {
		return "", err
	}
	prefixed := fmt.Sprintf("\x19Ethereum Signed Message:\n%d%s", len(message), message)
	hash := ethcrypto.Keccak256([]byte(prefixed))
	sig, err := ethcrypto.Sign(hash, key)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(sig), nil
}

func castBoundVote(
	suite *TestSuite,
	ctx context.Context,
	creator string,
	collectionId sdkmath.Uint,
	approvalLevel string,
	approverAddress string,
	approvalId string,
	proposalId string,
	yesWeight sdkmath.Uint,
	transferDigest string,
) error {
	msg := &types.MsgCastVote{
		Creator:         creator,
		CollectionId:    collectionId,
		ApprovalLevel:   approvalLevel,
		ApproverAddress: approverAddress,
		ApprovalId:      approvalId,
		ProposalId:      proposalId,
		YesWeight:       yesWeight,
		TransferDigest:  transferDigest,
	}
	if err := msg.ValidateBasic(); err != nil {
		return err
	}
	_, err := suite.msgServer.CastVote(ctx, msg)
	return err
}

func makeBoundCollectionWithApprovals(approvals []*types.CollectionApproval) []*types.MsgNewCollection {
	cols := GetCollectionsToCreate()
	cols[0].CollectionApprovals = approvals
	cols[0].Transfers = []*types.Transfer{}
	return cols
}

func makeMintApproval() *types.CollectionApproval {
	return &types.CollectionApproval{
		ToListId:          "AllWithoutMint",
		FromListId:        "Mint",
		InitiatedByListId: "AllWithoutMint",
		TransferTimes:     GetFullUintRanges(),
		TokenIds:          GetFullUintRanges(),
		OwnershipTimes:    GetFullUintRanges(),
		ApprovalId:        "mint-open",
		ApprovalCriteria: &types.ApprovalCriteria{
			OverridesFromOutgoingApprovals: true,
			OverridesToIncomingApprovals:   true,
		},
	}
}

func makeSingleBalance(amount, tokenStart, tokenEnd, timeStart, timeEnd uint64) []*types.Balance {
	return []*types.Balance{
		{
			Amount:         sdkmath.NewUint(amount),
			TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(tokenStart), End: sdkmath.NewUint(tokenEnd)}},
			OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(timeStart), End: sdkmath.NewUint(timeEnd)}},
		},
	}
}

// Scenario 1: MsgCastVote validation (bound vs unbound, malformed hex, event attributes, key isolation).
func (suite *TestSuite) TestPayloadBound_CastVoteValidation() {
	wctx := sdk.WrapSDKContext(suite.ctx)
	boundChallenge := &types.VotingChallenge{
		ProposalId:          "bound-prop",
		QuorumThreshold:     sdkmath.NewUint(50),
		BindTransferPayload: true,
		Voters: []*types.Voter{
			{Address: alice, Weight: sdkmath.NewUint(100)},
		},
	}
	unboundChallenge := &types.VotingChallenge{
		ProposalId:          "unbound-prop",
		QuorumThreshold:     sdkmath.NewUint(50),
		BindTransferPayload: false,
		Voters: []*types.Voter{
			{Address: alice, Weight: sdkmath.NewUint(100)},
		},
	}

	approvals := []*types.CollectionApproval{
		{
			ToListId:          "AllWithoutMint",
			FromListId:        "Mint",
			InitiatedByListId: "AllWithoutMint",
			TransferTimes:     GetFullUintRanges(),
			TokenIds:          GetFullUintRanges(),
			OwnershipTimes:    GetFullUintRanges(),
			ApprovalId:        "voting-app",
			ApprovalCriteria: &types.ApprovalCriteria{
				VotingChallenges:               []*types.VotingChallenge{boundChallenge, unboundChallenge},
				OverridesFromOutgoingApprovals: true,
				OverridesToIncomingApprovals:   true,
			},
		},
	}
	suite.Require().NoError(CreateCollections(suite, wctx, makeBoundCollectionWithApprovals(approvals)))

	validDigest, err := types.ComputeTransferDigest("Mint", bob, makeSingleBalance(5, 1, 1, 1, math.MaxUint64))
	suite.Require().NoError(err)

	// 1. bindTransferPayload=true + empty digest -> rejected
	err = castBoundVote(suite, wctx, alice, sdkmath.NewUint(1), "collection", "", "voting-app", "bound-prop", sdkmath.NewUint(100), "")
	suite.Require().Error(err)
	suite.Require().ErrorContains(err, "transferDigest is required")

	// 2. bindTransferPayload=false + non-empty digest -> rejected
	err = castBoundVote(suite, wctx, alice, sdkmath.NewUint(1), "collection", "", "voting-app", "unbound-prop", sdkmath.NewUint(100), validDigest)
	suite.Require().Error(err)
	suite.Require().ErrorContains(err, "transferDigest must be empty")

	// 3. Malformed / uppercase hex rejected in ValidateBasic
	for _, bad := range []string{strings.ToUpper(validDigest), validDigest[:63], validDigest + "a", "0x" + validDigest[:62], strings.Repeat("z", 64)} {
		err = castBoundVote(suite, wctx, alice, sdkmath.NewUint(1), "collection", "", "voting-app", "bound-prop", sdkmath.NewUint(100), bad)
		suite.Require().Error(err, "malformed digest %q must be rejected", bad)
	}

	// 4. Valid bound vote stored under 6-field key with TransferDigest populated and event attribute emitted
	ctxWithEvents := suite.ctx.WithEventManager(sdk.NewEventManager())
	err = castBoundVote(suite, sdk.WrapSDKContext(ctxWithEvents), alice, sdkmath.NewUint(1), "collection", "", "voting-app", "bound-prop", sdkmath.NewUint(100), validDigest)
	suite.Require().NoError(err)

	boundKey := keeper.ConstructVotingTrackerKeyWithDigest(sdkmath.NewUint(1), "", "collection", "voting-app", "bound-prop", validDigest, alice)
	storedVote, found := suite.app.TokenizationKeeper.GetVoteFromStore(ctxWithEvents, boundKey)
	suite.Require().True(found)
	suite.Require().Equal(validDigest, storedVote.TransferDigest)
	suite.Require().Equal(sdkmath.NewUint(100), storedVote.YesWeight)

	// Unbound key for the same proposalId must NOT find the bound vote
	unboundKey := keeper.ConstructVotingTrackerKey(sdkmath.NewUint(1), "", "collection", "voting-app", "bound-prop", alice)
	_, foundUnbound := suite.app.TokenizationKeeper.GetVoteFromStore(ctxWithEvents, unboundKey)
	suite.Require().False(foundUnbound)

	// Verify transfer_digest event attribute was emitted
	foundAttr := false
	for _, ev := range ctxWithEvents.EventManager().Events() {
		for _, attr := range ev.Attributes {
			if attr.Key == "transfer_digest" && attr.Value == validDigest {
				foundAttr = true
			}
		}
	}
	suite.Require().True(foundAttr, "expected transfer_digest event attribute on CastVote")
}

// Scenario 2: Bound VotingChallenge execution, anti-substitution on every field,
// multi-recipient per-leg quorum, and collection/outgoing/incoming levels.
func (suite *TestSuite) TestPayloadBound_VotingAntiSubstitutionMultiRecipientAndLevels() {
	wctx := sdk.WrapSDKContext(suite.ctx)
	colVotingChallenge := &types.VotingChallenge{
		ProposalId:          "col-bound-prop",
		QuorumThreshold:     sdkmath.NewUint(60),
		BindTransferPayload: true,
		Voters: []*types.Voter{
			{Address: alice, Weight: sdkmath.NewUint(50)},
			{Address: bob, Weight: sdkmath.NewUint(50)},
		},
	}

	approvals := []*types.CollectionApproval{
		makeMintApproval(),
		{
			ToListId:          "AllWithoutMint",
			FromListId:        "AllWithoutMint",
			InitiatedByListId: "AllWithoutMint",
			TransferTimes:     GetFullUintRanges(),
			TokenIds:          GetFullUintRanges(),
			OwnershipTimes:    GetFullUintRanges(),
			ApprovalId:        "col-bound-app",
			ApprovalCriteria: &types.ApprovalCriteria{
				VotingChallenges:               []*types.VotingChallenge{colVotingChallenge},
				OverridesFromOutgoingApprovals: true,
				OverridesToIncomingApprovals:   true,
			},
		},
		{
			// Open collection approval that delegates to user outgoing/incoming approvals
			ToListId:          "AllWithoutMint",
			FromListId:        "AllWithoutMint",
			InitiatedByListId: "AllWithoutMint",
			TransferTimes:     GetFullUintRanges(),
			TokenIds:          GetFullUintRanges(),
			OwnershipTimes:    GetFullUintRanges(),
			ApprovalId:        "user-level-bridge",
			ApprovalCriteria: &types.ApprovalCriteria{
				MustPrioritize: true,
			},
		},
	}
	suite.Require().NoError(CreateCollections(suite, wctx, makeBoundCollectionWithApprovals(approvals)))

	// Mint tokens [1..10] x 100 to bob and charlie
	for _, holder := range []string{bob, charlie} {
		suite.Require().NoError(TransferTokens(suite, wctx, &types.MsgTransferTokens{
			Creator:      holder,
			CollectionId: sdkmath.NewUint(1),
			Transfers: []*types.Transfer{
				{
					From:        "Mint",
					ToAddresses: []string{holder},
					Balances:    makeSingleBalance(100, 1, 10, 1, math.MaxUint64),
					PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
						{ApprovalId: "mint-open", ApprovalLevel: "collection", Version: sdkmath.ZeroUint()},
					},
				},
			},
		}))
	}

	// Voters approve exact transfer: bob -> alice, amount=10, tokenIds=[1-2], ownershipTimes=[1-MaxUint64]
	approvedBalances := makeSingleBalance(10, 1, 2, 1, math.MaxUint64)
	digestBobToAlice, err := types.ComputeTransferDigest(bob, alice, approvedBalances)
	suite.Require().NoError(err)

	suite.Require().NoError(castBoundVote(suite, wctx, alice, sdkmath.NewUint(1), "collection", "", "col-bound-app", "col-bound-prop", sdkmath.NewUint(100), digestBobToAlice))
	suite.Require().NoError(castBoundVote(suite, wctx, bob, sdkmath.NewUint(1), "collection", "", "col-bound-app", "col-bound-prop", sdkmath.NewUint(100), digestBobToAlice))

	prioritizeColBound := []*types.ApprovalIdentifierDetails{
		{ApprovalId: "col-bound-app", ApprovalLevel: "collection", Version: sdkmath.ZeroUint()},
	}

	// Anti-substitution: tampered from (charlie instead of bob) -> rejected
	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From:                                    charlie,
			ToAddresses:                             []string{alice},
			Balances:                                approvedBalances,
			PrioritizedApprovals:                    prioritizeColBound,
			OnlyCheckPrioritizedCollectionApprovals: true,
		}},
	})
	suite.Require().Error(err, "tampered from must be rejected")

	// Anti-substitution: tampered to (charlie instead of alice) -> rejected
	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From:                                    bob,
			ToAddresses:                             []string{charlie},
			Balances:                                approvedBalances,
			PrioritizedApprovals:                    prioritizeColBound,
			OnlyCheckPrioritizedCollectionApprovals: true,
		}},
	})
	suite.Require().Error(err, "tampered to must be rejected")

	// Anti-substitution: tampered amount (11 instead of 10) -> rejected
	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From:                                    bob,
			ToAddresses:                             []string{alice},
			Balances:                                makeSingleBalance(11, 1, 2, 1, math.MaxUint64),
			PrioritizedApprovals:                    prioritizeColBound,
			OnlyCheckPrioritizedCollectionApprovals: true,
		}},
	})
	suite.Require().Error(err, "tampered amount must be rejected")

	// Anti-substitution: tampered tokenIds ([1-3] instead of [1-2]) -> rejected
	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From:                                    bob,
			ToAddresses:                             []string{alice},
			Balances:                                makeSingleBalance(10, 1, 3, 1, math.MaxUint64),
			PrioritizedApprovals:                    prioritizeColBound,
			OnlyCheckPrioritizedCollectionApprovals: true,
		}},
	})
	suite.Require().Error(err, "tampered tokenIds must be rejected")

	// Anti-substitution: tampered ownershipTimes ([1-1000] instead of [1-MaxUint64]) -> rejected
	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From:                                    bob,
			ToAddresses:                             []string{alice},
			Balances:                                makeSingleBalance(10, 1, 2, 1, 1000),
			PrioritizedApprovals:                    prioritizeColBound,
			OnlyCheckPrioritizedCollectionApprovals: true,
		}},
	})
	suite.Require().Error(err, "tampered ownershipTimes must be rejected")

	// Equivalent split representation ([1-1], [2-2]) matches canonical digest for [1-2] -> SUCCEEDS!
	splitEquivalent := []*types.Balance{
		{
			Amount:         sdkmath.NewUint(10),
			TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(2), End: sdkmath.NewUint(2)}},
			OwnershipTimes: GetFullUintRanges(),
		},
		{
			Amount:         sdkmath.NewUint(10),
			TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
			OwnershipTimes: GetFullUintRanges(),
		},
	}
	suite.Require().NoError(TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From:                                    bob,
			ToAddresses:                             []string{alice},
			Balances:                                splitEquivalent,
			PrioritizedApprovals:                    prioritizeColBound,
			OnlyCheckPrioritizedCollectionApprovals: true,
		}},
	}), "canonical split representation should match merged digest")

	// Multi-recipient [alice, charlie]: quorum exists ONLY for bob->alice, NOT bob->charlie -> REJECTED!
	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From:                                    bob,
			ToAddresses:                             []string{alice, charlie},
			Balances:                                approvedBalances,
			PrioritizedApprovals:                    prioritizeColBound,
			OnlyCheckPrioritizedCollectionApprovals: true,
		}},
	})
	suite.Require().Error(err, "multi-recipient transfer must require quorum for BOTH legs")

	// Now also reach quorum for bob->charlie -> multi-recipient [alice, charlie] SUCCEEDS!
	digestBobToCharlie, err := types.ComputeTransferDigest(bob, charlie, approvedBalances)
	suite.Require().NoError(err)
	suite.Require().NoError(castBoundVote(suite, wctx, alice, sdkmath.NewUint(1), "collection", "", "col-bound-app", "col-bound-prop", sdkmath.NewUint(100), digestBobToCharlie))
	suite.Require().NoError(castBoundVote(suite, wctx, bob, sdkmath.NewUint(1), "collection", "", "col-bound-app", "col-bound-prop", sdkmath.NewUint(100), digestBobToCharlie))

	suite.Require().NoError(TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From:                                    bob,
			ToAddresses:                             []string{alice, charlie},
			Balances:                                approvedBalances,
			PrioritizedApprovals:                    prioritizeColBound,
			OnlyCheckPrioritizedCollectionApprovals: true,
		}},
	}), "multi-recipient transfer should succeed once BOTH legs have quorum")

	// Outgoing and incoming user-level bound voting challenges!
	suite.Require().NoError(SetOutgoingApproval(suite, wctx, &types.MsgSetOutgoingApproval{
		Creator:      bob,
		CollectionId: sdkmath.NewUint(1),
		Approval: &types.UserOutgoingApproval{
			ToListId:          "AllWithoutMint",
			InitiatedByListId: "AllWithoutMint",
			TransferTimes:     GetFullUintRanges(),
			TokenIds:          GetFullUintRanges(),
			OwnershipTimes:    GetFullUintRanges(),
			ApprovalId:        "out-bound",
			ApprovalCriteria: &types.OutgoingApprovalCriteria{
				VotingChallenges: []*types.VotingChallenge{{
					ProposalId:          "out-prop",
					QuorumThreshold:     sdkmath.NewUint(100),
					BindTransferPayload: true,
					Voters:              []*types.Voter{{Address: bob, Weight: sdkmath.NewUint(100)}},
				}},
			},
		},
	}))
	suite.Require().NoError(SetIncomingApproval(suite, wctx, &types.MsgSetIncomingApproval{
		Creator:      charlie,
		CollectionId: sdkmath.NewUint(1),
		Approval: &types.UserIncomingApproval{
			FromListId:        "AllWithoutMint",
			InitiatedByListId: "AllWithoutMint",
			TransferTimes:     GetFullUintRanges(),
			TokenIds:          GetFullUintRanges(),
			OwnershipTimes:    GetFullUintRanges(),
			ApprovalId:        "in-bound",
			ApprovalCriteria: &types.IncomingApprovalCriteria{
				VotingChallenges: []*types.VotingChallenge{{
					ProposalId:          "in-prop",
					QuorumThreshold:     sdkmath.NewUint(100),
					BindTransferPayload: true,
					Voters:              []*types.Voter{{Address: charlie, Weight: sdkmath.NewUint(100)}},
				}},
			},
		},
	}))
	// Disable bob/charlie auto-approve so their explicit user approvals are exercised
	_, err = suite.msgServer.UpdateUserApprovals(wctx, &types.MsgUpdateUserApprovals{
		Creator:                               charlie,
		CollectionId:                          sdkmath.NewUint(1),
		UpdateAutoApproveAllIncomingTransfers: true,
		AutoApproveAllIncomingTransfers:       false,
		UpdateAutoApproveSelfInitiatedIncomingTransfers: true,
		AutoApproveSelfInitiatedIncomingTransfers:       false,
	})
	suite.Require().NoError(err)

	userLevelBalances := makeSingleBalance(5, 3, 3, 1, math.MaxUint64)
	userLevelDigest, err := types.ComputeTransferDigest(bob, charlie, userLevelBalances)
	suite.Require().NoError(err)

	userPrioritized := []*types.ApprovalIdentifierDetails{
		{ApprovalId: "user-level-bridge", ApprovalLevel: "collection", Version: sdkmath.ZeroUint()},
		{ApprovalId: "out-bound", ApprovalLevel: "outgoing", ApproverAddress: bob, Version: sdkmath.ZeroUint()},
		{ApprovalId: "in-bound", ApprovalLevel: "incoming", ApproverAddress: charlie, Version: sdkmath.ZeroUint()},
	}

	// Only outgoing vote cast -> incoming fails
	suite.Require().NoError(castBoundVote(suite, wctx, bob, sdkmath.NewUint(1), "outgoing", bob, "out-bound", "out-prop", sdkmath.NewUint(100), userLevelDigest))
	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From:                                    bob,
			ToAddresses:                             []string{charlie},
			Balances:                                userLevelBalances,
			PrioritizedApprovals:                    userPrioritized,
			OnlyCheckPrioritizedCollectionApprovals: true,
			OnlyCheckPrioritizedOutgoingApprovals:   true,
			OnlyCheckPrioritizedIncomingApprovals:   true,
		}},
	})
	suite.Require().Error(err, "missing incoming bound vote must fail")

	// Cast incoming vote -> both outgoing & incoming bound challenges pass!
	suite.Require().NoError(castBoundVote(suite, wctx, charlie, sdkmath.NewUint(1), "incoming", charlie, "in-bound", "in-prop", sdkmath.NewUint(100), userLevelDigest))
	suite.Require().NoError(TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From:                                    bob,
			ToAddresses:                             []string{charlie},
			Balances:                                userLevelBalances,
			PrioritizedApprovals:                    userPrioritized,
			OnlyCheckPrioritizedCollectionApprovals: true,
			OnlyCheckPrioritizedOutgoingApprovals:   true,
			OnlyCheckPrioritizedIncomingApprovals:   true,
		}},
	}), "both outgoing and incoming payload-bound voting challenges should pass")
}

// Scenario 3: Concurrency, delayAfterQuorum, and resetAfterExecution isolation
// between two digests A & B under the exact same proposalId.
func (suite *TestSuite) TestPayloadBound_ConcurrencyDelayAndResetIsolation() {
	baseTime := time.UnixMilli(1_700_000_000_000).UTC()
	ctxT0 := suite.ctx.WithBlockTime(baseTime)

	approvals := []*types.CollectionApproval{
		makeMintApproval(),
		{
			ToListId:          "AllWithoutMint",
			FromListId:        "AllWithoutMint",
			InitiatedByListId: "AllWithoutMint",
			TransferTimes:     GetFullUintRanges(),
			TokenIds:          GetFullUintRanges(),
			OwnershipTimes:    GetFullUintRanges(),
			ApprovalId:        "vault-app",
			ApprovalCriteria: &types.ApprovalCriteria{
				VotingChallenges: []*types.VotingChallenge{{
					ProposalId:          "shared-proposal",
					QuorumThreshold:     sdkmath.NewUint(100),
					DelayAfterQuorum:    sdkmath.NewUint(5000), // 5 seconds
					ResetAfterExecution: true,
					BindTransferPayload: true,
					Voters: []*types.Voter{
						{Address: alice, Weight: sdkmath.NewUint(50)},
						{Address: bob, Weight: sdkmath.NewUint(50)},
					},
				}},
				OverridesFromOutgoingApprovals: true,
				OverridesToIncomingApprovals:   true,
			},
		},
	}
	suite.Require().NoError(CreateCollections(suite, sdk.WrapSDKContext(ctxT0), makeBoundCollectionWithApprovals(approvals)))

	// Mint supply to bob
	suite.Require().NoError(TransferTokens(suite, sdk.WrapSDKContext(ctxT0), &types.MsgTransferTokens{
		Creator:      bob,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{bob},
			Balances:    makeSingleBalance(100, 1, 10, 1, math.MaxUint64),
			PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
				{ApprovalId: "mint-open", ApprovalLevel: "collection", Version: sdkmath.ZeroUint()},
			},
		}},
	}))

	balA := makeSingleBalance(10, 1, 1, 1, math.MaxUint64)
	balB := makeSingleBalance(20, 2, 2, 1, math.MaxUint64)
	digestA, err := types.ComputeTransferDigest(bob, alice, balA)
	suite.Require().NoError(err)
	digestB, err := types.ComputeTransferDigest(bob, charlie, balB)
	suite.Require().NoError(err)

	// At T0: quorum reached for Digest A
	suite.Require().NoError(castBoundVote(suite, sdk.WrapSDKContext(ctxT0), alice, sdkmath.NewUint(1), "collection", "", "vault-app", "shared-proposal", sdkmath.NewUint(100), digestA))
	suite.Require().NoError(castBoundVote(suite, sdk.WrapSDKContext(ctxT0), bob, sdkmath.NewUint(1), "collection", "", "vault-app", "shared-proposal", sdkmath.NewUint(100), digestA))

	// At T0 + 2000ms: quorum reached for Digest B
	ctxT2 := suite.ctx.WithBlockTime(baseTime.Add(2000 * time.Millisecond))
	suite.Require().NoError(castBoundVote(suite, sdk.WrapSDKContext(ctxT2), alice, sdkmath.NewUint(1), "collection", "", "vault-app", "shared-proposal", sdkmath.NewUint(100), digestB))
	suite.Require().NoError(castBoundVote(suite, sdk.WrapSDKContext(ctxT2), bob, sdkmath.NewUint(1), "collection", "", "vault-app", "shared-proposal", sdkmath.NewUint(100), digestB))

	prioritizeVault := []*types.ApprovalIdentifierDetails{
		{ApprovalId: "vault-app", ApprovalLevel: "collection", Version: sdkmath.ZeroUint()},
	}

	// At T0 + 3000ms: neither A nor B has elapsed 5000ms delay
	ctxT3 := suite.ctx.WithBlockTime(baseTime.Add(3000 * time.Millisecond))
	err = TransferTokens(suite, sdk.WrapSDKContext(ctxT3), &types.MsgTransferTokens{
		Creator: alice, CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{From: bob, ToAddresses: []string{alice}, Balances: balA, PrioritizedApprovals: prioritizeVault, OnlyCheckPrioritizedCollectionApprovals: true}},
	})
	suite.Require().ErrorContains(err, "delay not elapsed")

	// At T0 + 5000ms: A's delay elapsed, B still has 2000ms remaining
	ctxT5 := suite.ctx.WithBlockTime(baseTime.Add(5000 * time.Millisecond))
	err = TransferTokens(suite, sdk.WrapSDKContext(ctxT5), &types.MsgTransferTokens{
		Creator: charlie, CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{From: bob, ToAddresses: []string{charlie}, Balances: balB, PrioritizedApprovals: prioritizeVault, OnlyCheckPrioritizedCollectionApprovals: true}},
	})
	suite.Require().ErrorContains(err, "delay not elapsed")

	// Execute A at T0 + 5000ms -> succeeds and resets ONLY A's votes & tracker!
	suite.Require().NoError(TransferTokens(suite, sdk.WrapSDKContext(ctxT5), &types.MsgTransferTokens{
		Creator: alice, CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{From: bob, ToAddresses: []string{alice}, Balances: balA, PrioritizedApprovals: prioritizeVault, OnlyCheckPrioritizedCollectionApprovals: true}},
	}))

	// Re-executing A immediately must fail (resetAfterExecution wiped A)
	err = TransferTokens(suite, sdk.WrapSDKContext(ctxT5), &types.MsgTransferTokens{
		Creator: alice, CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{From: bob, ToAddresses: []string{alice}, Balances: balA, PrioritizedApprovals: prioritizeVault, OnlyCheckPrioritizedCollectionApprovals: true}},
	})
	suite.Require().Error(err, "digest A must be wiped after execution")

	// Verify A's tracker is gone while B's votes & tracker are 100% intact
	trackerKeyA := keeper.ConstructVotingChallengeTrackerKeyWithDigest(sdkmath.NewUint(1), "", "collection", "vault-app", "shared-proposal", digestA)
	_, foundA := suite.app.TokenizationKeeper.GetVotingChallengeTrackerFromStore(ctxT5, trackerKeyA)
	suite.Require().False(foundA)

	trackerKeyB := keeper.ConstructVotingChallengeTrackerKeyWithDigest(sdkmath.NewUint(1), "", "collection", "vault-app", "shared-proposal", digestB)
	trackerB, foundB := suite.app.TokenizationKeeper.GetVotingChallengeTrackerFromStore(ctxT5, trackerKeyB)
	suite.Require().True(foundB)
	suite.Require().Equal(sdkmath.NewUint(uint64(baseTime.Add(2000*time.Millisecond).UnixMilli())), trackerB.QuorumReachedTimestamp)

	// At T0 + 7000ms: B executes cleanly without re-voting!
	ctxT7 := suite.ctx.WithBlockTime(baseTime.Add(7000 * time.Millisecond))
	suite.Require().NoError(TransferTokens(suite, sdk.WrapSDKContext(ctxT7), &types.MsgTransferTokens{
		Creator: charlie, CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{From: bob, ToAddresses: []string{charlie}, Balances: balB, PrioritizedApprovals: prioritizeVault, OnlyCheckPrioritizedCollectionApprovals: true}},
	}))

	// Re-executing B must also fail after reset
	err = TransferTokens(suite, sdk.WrapSDKContext(ctxT7), &types.MsgTransferTokens{
		Creator: charlie, CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{From: bob, ToAddresses: []string{charlie}, Balances: balB, PrioritizedApprovals: prioritizeVault, OnlyCheckPrioritizedCollectionApprovals: true}},
	})
	suite.Require().Error(err, "digest B must be wiped after execution")
}

// Scenario 4: allowAmountScaling + PrecalculateBalancesFromApproval (post-scaling digest binding).
func (suite *TestSuite) TestPayloadBound_AllowAmountScalingAndPrecalculation() {
	wctx := sdk.WrapSDKContext(suite.ctx)
	baseBalances := makeSingleBalance(10, 1, 1, 1, math.MaxUint64)

	scalingApproval := &types.CollectionApproval{
		ToListId:          "AllWithoutMint",
		FromListId:        "Mint",
		InitiatedByListId: "AllWithoutMint",
		TransferTimes:     GetFullUintRanges(),
		TokenIds:          GetFullUintRanges(),
		OwnershipTimes:    GetFullUintRanges(),
		ApprovalId:        "scaled-mint",
		ApprovalCriteria: &types.ApprovalCriteria{
			OverridesFromOutgoingApprovals: true,
			OverridesToIncomingApprovals:   true,
			MaxNumTransfers: &types.MaxNumTransfers{
				OverallMaxNumTransfers: sdkmath.NewUint(100),
				AmountTrackerId:        "scaled-tracker",
			},
			PredeterminedBalances: &types.PredeterminedBalances{
				IncrementedBalances: &types.IncrementedBalances{
					StartBalances:             baseBalances,
					IncrementTokenIdsBy:       sdkmath.ZeroUint(),
					IncrementOwnershipTimesBy: sdkmath.ZeroUint(),
					DurationFromTimestamp:     sdkmath.ZeroUint(),
					AllowAmountScaling:        true,
					MaxScalingMultiplier:      sdkmath.NewUint(10),
				},
				OrderCalculationMethod: &types.PredeterminedOrderCalculationMethod{
					UseOverallNumTransfers: true,
				},
			},
			VotingChallenges: []*types.VotingChallenge{{
				ProposalId:          "scaled-prop",
				QuorumThreshold:     sdkmath.NewUint(100),
				BindTransferPayload: true,
				Voters:              []*types.Voter{{Address: alice, Weight: sdkmath.NewUint(100)}},
			}},
		},
	}
	suite.Require().NoError(CreateCollections(suite, wctx, makeBoundCollectionWithApprovals([]*types.CollectionApproval{scalingApproval})))

	// Compute post-scaling 3x digest (amount = 30)
	scaled3xBalances := makeSingleBalance(30, 1, 1, 1, math.MaxUint64)
	digest3x, err := types.ComputeTransferDigest("Mint", charlie, scaled3xBalances)
	suite.Require().NoError(err)

	suite.Require().NoError(castBoundVote(suite, wctx, alice, sdkmath.NewUint(1), "collection", "", "scaled-mint", "scaled-prop", sdkmath.NewUint(100), digest3x))

	prioritizeScaled := []*types.ApprovalIdentifierDetails{
		{ApprovalId: "scaled-mint", ApprovalLevel: "collection", Version: sdkmath.ZeroUint()},
	}

	// 1. PrecalculateBalancesFromApproval with scalingMultiplier=4 -> REJECTED!
	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      bob,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{charlie},
			PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
				ApprovalId:    "scaled-mint",
				ApprovalLevel: "collection",
				Version:       sdkmath.ZeroUint(),
				PrecalculationOptions: &types.PrecalculationOptions{
					ScalingMultiplier: sdkmath.NewUint(4),
				},
			},
			PrioritizedApprovals:                    prioritizeScaled,
			OnlyCheckPrioritizedCollectionApprovals: true,
		}},
	})
	suite.Require().Error(err, "scalingMultiplier=4 must be rejected when vote is bound to 3x")

	// 2. PrecalculateBalancesFromApproval with scalingMultiplier=3 -> SUCCEEDS!
	suite.Require().NoError(TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      bob,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From:        "Mint",
			ToAddresses: []string{charlie},
			PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
				ApprovalId:    "scaled-mint",
				ApprovalLevel: "collection",
				Version:       sdkmath.ZeroUint(),
				PrecalculationOptions: &types.PrecalculationOptions{
					ScalingMultiplier: sdkmath.NewUint(3),
				},
			},
			PrioritizedApprovals:                    prioritizeScaled,
			OnlyCheckPrioritizedCollectionApprovals: true,
		}},
	}), "precalculated scalingMultiplier=3 must match 3x post-scaling digest")

	// 3. Manual explicit scaled balances (amount=30) ALSO matches the exact same digest -> SUCCEEDS!
	suite.Require().NoError(TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      bob,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From:                                    "Mint",
			ToAddresses:                             []string{charlie},
			Balances:                                scaled3xBalances,
			PrioritizedApprovals:                    prioritizeScaled,
			OnlyCheckPrioritizedCollectionApprovals: true,
		}},
	}), "manual explicit 3x balances must match the same post-scaling digest")
}

// Scenario 5: Bound ETHSignatureChallenge (ETH secp256k1 v3 vs v2, tampering, replay,
// multi-recipient per-leg proofs, scalingMultiplier tampering, and ML-DSA-65 v3).
func (suite *TestSuite) TestPayloadBound_ETHSignatureChallenge() {
	ctx := suite.ctx.WithChainID("bitbadges-1")
	wctx := sdk.WrapSDKContext(ctx)

	secret, signerAddr, err := generateTestETHPrivateKey()
	suite.Require().NoError(err)

	mldsaPriv, mldsaPubHex := deterministicMLDSA65Key(77)

	baseBalances := makeSingleBalance(10, 1, 1, 1, math.MaxUint64)
	approvals := []*types.CollectionApproval{
		{
			ToListId:          "AllWithoutMint",
			FromListId:        "Mint",
			InitiatedByListId: "AllWithoutMint",
			TransferTimes:     GetFullUintRanges(),
			TokenIds:          GetFullUintRanges(),
			OwnershipTimes:    GetFullUintRanges(),
			ApprovalId:        "eth-bound-app",
			ApprovalCriteria: &types.ApprovalCriteria{
				OverridesFromOutgoingApprovals: true,
				OverridesToIncomingApprovals:   true,
				EthSignatureChallenges: []*types.ETHSignatureChallenge{{
					Signer:              signerAddr,
					ChallengeTrackerId:  "ch-bound",
					Algorithm:           types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ETH_SECP256K1,
					BindTransferPayload: true,
				}},
			},
		},
		{
			ToListId:          "AllWithoutMint",
			FromListId:        "Mint",
			InitiatedByListId: "AllWithoutMint",
			TransferTimes:     GetFullUintRanges(),
			TokenIds:          GetFullUintRanges(),
			OwnershipTimes:    GetFullUintRanges(),
			ApprovalId:        "eth-unbound-app",
			ApprovalCriteria: &types.ApprovalCriteria{
				OverridesFromOutgoingApprovals: true,
				OverridesToIncomingApprovals:   true,
				EthSignatureChallenges: []*types.ETHSignatureChallenge{{
					Signer:              signerAddr,
					ChallengeTrackerId:  "ch-unbound",
					Algorithm:           types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ETH_SECP256K1,
					BindTransferPayload: false,
				}},
			},
		},
		{
			ToListId:          "AllWithoutMint",
			FromListId:        "Mint",
			InitiatedByListId: "AllWithoutMint",
			TransferTimes:     GetFullUintRanges(),
			TokenIds:          GetFullUintRanges(),
			OwnershipTimes:    GetFullUintRanges(),
			ApprovalId:        "eth-bound-scaled",
			ApprovalCriteria: &types.ApprovalCriteria{
				OverridesFromOutgoingApprovals: true,
				OverridesToIncomingApprovals:   true,
				MaxNumTransfers: &types.MaxNumTransfers{
					OverallMaxNumTransfers: sdkmath.NewUint(100),
					AmountTrackerId:        "eth-scaled-tracker",
				},
				PredeterminedBalances: &types.PredeterminedBalances{
					IncrementedBalances: &types.IncrementedBalances{
						StartBalances:             baseBalances,
						IncrementTokenIdsBy:       sdkmath.ZeroUint(),
						IncrementOwnershipTimesBy: sdkmath.ZeroUint(),
						DurationFromTimestamp:     sdkmath.ZeroUint(),
						AllowAmountScaling:        true,
						MaxScalingMultiplier:      sdkmath.NewUint(10),
					},
					OrderCalculationMethod: &types.PredeterminedOrderCalculationMethod{
						UseOverallNumTransfers: true,
					},
				},
				EthSignatureChallenges: []*types.ETHSignatureChallenge{{
					Signer:              signerAddr,
					ChallengeTrackerId:  "ch-scaled",
					Algorithm:           types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ETH_SECP256K1,
					BindTransferPayload: true,
				}},
			},
		},
		{
			ToListId:          "AllWithoutMint",
			FromListId:        "Mint",
			InitiatedByListId: "AllWithoutMint",
			TransferTimes:     GetFullUintRanges(),
			TokenIds:          GetFullUintRanges(),
			OwnershipTimes:    GetFullUintRanges(),
			ApprovalId:        "mldsa-bound-app",
			ApprovalCriteria: &types.ApprovalCriteria{
				OverridesFromOutgoingApprovals: true,
				OverridesToIncomingApprovals:   true,
				EthSignatureChallenges: []*types.ETHSignatureChallenge{{
					Signer:              mldsaPubHex,
					ChallengeTrackerId:  "ch-mldsa",
					Algorithm:           types.SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65,
					BindTransferPayload: true,
				}},
			},
		},
	}
	suite.Require().NoError(CreateCollections(suite, wctx, makeBoundCollectionWithApprovals(approvals)))

	balAlice := makeSingleBalance(5, 1, 1, 1, math.MaxUint64)
	digestAlice, err := types.ComputeTransferDigest("Mint", alice, balAlice)
	suite.Require().NoError(err)
	digestBob, err := types.ComputeTransferDigest("Mint", bob, balAlice)
	suite.Require().NoError(err)

	prioritizeBound := []*types.ApprovalIdentifierDetails{
		{ApprovalId: "eth-bound-app", ApprovalLevel: "collection", Version: sdkmath.ZeroUint()},
	}
	prioritizeUnbound := []*types.ApprovalIdentifierDetails{
		{ApprovalId: "eth-unbound-app", ApprovalLevel: "collection", Version: sdkmath.ZeroUint()},
	}

	// 1. v2 signature on bound challenge -> REJECTED!
	v2Msg := types.ETHSignatureChallengeMessage("bitbadges-1", "n-v2-on-bound", alice, "1", "", "collection", "eth-bound-app", "ch-bound")
	v2Sig, err := signETHPersonalMessage(secret, v2Msg)
	suite.Require().NoError(err)
	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator: alice, CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From: "Mint", ToAddresses: []string{alice}, Balances: balAlice,
			EthSignatureProofs:                      []*types.ETHSignatureProof{{Nonce: "n-v2-on-bound", Signature: v2Sig}},
			PrioritizedApprovals:                    prioritizeBound,
			OnlyCheckPrioritizedCollectionApprovals: true,
		}},
	})
	suite.Require().Error(err, "v2 signature must be rejected on bound challenge")

	// 2. v3 signature on unbound challenge -> REJECTED!
	v3OnUnboundMsg := types.ETHSignatureChallengeMessageBound("bitbadges-1", "n-v3-on-unbound", alice, "1", "", "collection", "eth-unbound-app", "ch-unbound", digestAlice)
	v3OnUnboundSig, err := signETHPersonalMessage(secret, v3OnUnboundMsg)
	suite.Require().NoError(err)
	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator: alice, CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From: "Mint", ToAddresses: []string{alice}, Balances: balAlice,
			EthSignatureProofs:                      []*types.ETHSignatureProof{{Nonce: "n-v3-on-unbound", Signature: v3OnUnboundSig}},
			PrioritizedApprovals:                    prioritizeUnbound,
			OnlyCheckPrioritizedCollectionApprovals: true,
		}},
	})
	suite.Require().Error(err, "v3 signature must be rejected on unbound challenge")

	// 3. Valid v3 signature for Mint->alice: tampered to (bob) or tampered amount (6) -> REJECTED!
	v3MsgAlice := types.ETHSignatureChallengeMessageBound("bitbadges-1", "n-valid-1", alice, "1", "", "collection", "eth-bound-app", "ch-bound", digestAlice)
	v3SigAlice, err := signETHPersonalMessage(secret, v3MsgAlice)
	suite.Require().NoError(err)

	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator: alice, CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From: "Mint", ToAddresses: []string{bob}, Balances: balAlice,
			EthSignatureProofs:                      []*types.ETHSignatureProof{{Nonce: "n-valid-1", Signature: v3SigAlice}},
			PrioritizedApprovals:                    prioritizeBound,
			OnlyCheckPrioritizedCollectionApprovals: true,
		}},
	})
	suite.Require().Error(err, "tampered recipient must be rejected")

	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator: alice, CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From: "Mint", ToAddresses: []string{alice}, Balances: makeSingleBalance(6, 1, 1, 1, math.MaxUint64),
			EthSignatureProofs:                      []*types.ETHSignatureProof{{Nonce: "n-valid-1", Signature: v3SigAlice}},
			PrioritizedApprovals:                    prioritizeBound,
			OnlyCheckPrioritizedCollectionApprovals: true,
		}},
	})
	suite.Require().Error(err, "tampered amount must be rejected")

	// 4. Exact matching v3 signature succeeds, consumes nonce, emits transferDigest attribute!
	ctxEv := ctx.WithEventManager(sdk.NewEventManager())
	suite.Require().NoError(TransferTokens(suite, sdk.WrapSDKContext(ctxEv), &types.MsgTransferTokens{
		Creator: alice, CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From: "Mint", ToAddresses: []string{alice}, Balances: balAlice,
			EthSignatureProofs:                      []*types.ETHSignatureProof{{Nonce: "n-valid-1", Signature: v3SigAlice}},
			PrioritizedApprovals:                    prioritizeBound,
			OnlyCheckPrioritizedCollectionApprovals: true,
		}},
	}))

	foundDigestAttr := false
	for _, ev := range ctxEv.EventManager().Events() {
		for _, attr := range ev.Attributes {
			if attr.Key == "transferDigest" && attr.Value == digestAlice {
				foundDigestAttr = true
			}
		}
	}
	suite.Require().True(foundDigestAttr, "expected transferDigest event attribute on bound ETHSignatureChallenge")

	// 5. Nonce replay rejected even with exact same payload!
	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator: alice, CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From: "Mint", ToAddresses: []string{alice}, Balances: balAlice,
			EthSignatureProofs:                      []*types.ETHSignatureProof{{Nonce: "n-valid-1", Signature: v3SigAlice}},
			PrioritizedApprovals:                    prioritizeBound,
			OnlyCheckPrioritizedCollectionApprovals: true,
		}},
	})
	suite.Require().Error(err, "replayed nonce must be rejected")

	// 6. Multi-recipient [alice, bob] requires per-leg proofs!
	v3MsgLegA := types.ETHSignatureChallengeMessageBound("bitbadges-1", "n-multi-a", alice, "1", "", "collection", "eth-bound-app", "ch-bound", digestAlice)
	v3SigLegA, err := signETHPersonalMessage(secret, v3MsgLegA)
	suite.Require().NoError(err)
	v3MsgLegB := types.ETHSignatureChallengeMessageBound("bitbadges-1", "n-multi-b", alice, "1", "", "collection", "eth-bound-app", "ch-bound", digestBob)
	v3SigLegB, err := signETHPersonalMessage(secret, v3MsgLegB)
	suite.Require().NoError(err)

	// Only leg A proof attached -> fails on leg B (run on cacheCtx to mirror BaseApp tx atomicity)!
	cacheMultiCtx, _ := ctx.CacheContext()
	err = TransferTokens(suite, sdk.WrapSDKContext(cacheMultiCtx), &types.MsgTransferTokens{
		Creator: alice, CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From: "Mint", ToAddresses: []string{alice, bob}, Balances: balAlice,
			EthSignatureProofs:                      []*types.ETHSignatureProof{{Nonce: "n-multi-a", Signature: v3SigLegA}},
			PrioritizedApprovals:                    prioritizeBound,
			OnlyCheckPrioritizedCollectionApprovals: true,
		}},
	})
	suite.Require().Error(err, "multi-recipient transfer with only leg A proof must fail")

	// Both leg A and leg B proofs attached -> succeeds!
	suite.Require().NoError(TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator: alice, CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From: "Mint", ToAddresses: []string{alice, bob}, Balances: balAlice,
			EthSignatureProofs: []*types.ETHSignatureProof{
				{Nonce: "n-multi-a", Signature: v3SigLegA},
				{Nonce: "n-multi-b", Signature: v3SigLegB},
			},
			PrioritizedApprovals:                    prioritizeBound,
			OnlyCheckPrioritizedCollectionApprovals: true,
		}},
	}))

	// 7. Scaling multiplier tampering rejected on bound ETHSignatureChallenge
	digestScaled2x, err := types.ComputeTransferDigest("Mint", charlie, makeSingleBalance(20, 1, 1, 1, math.MaxUint64))
	suite.Require().NoError(err)
	v3ScaledMsg := types.ETHSignatureChallengeMessageBound("bitbadges-1", "n-scaled-2x", bob, "1", "", "collection", "eth-bound-scaled", "ch-scaled", digestScaled2x)
	v3ScaledSig, err := signETHPersonalMessage(secret, v3ScaledMsg)
	suite.Require().NoError(err)

	prioritizeEthScaled := []*types.ApprovalIdentifierDetails{
		{ApprovalId: "eth-bound-scaled", ApprovalLevel: "collection", Version: sdkmath.ZeroUint()},
	}
	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator: bob, CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From: "Mint", ToAddresses: []string{charlie},
			PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
				ApprovalId:            "eth-bound-scaled",
				ApprovalLevel:         "collection",
				Version:               sdkmath.ZeroUint(),
				PrecalculationOptions: &types.PrecalculationOptions{ScalingMultiplier: sdkmath.NewUint(3)},
			},
			EthSignatureProofs:                      []*types.ETHSignatureProof{{Nonce: "n-scaled-2x", Signature: v3ScaledSig}},
			PrioritizedApprovals:                    prioritizeEthScaled,
			OnlyCheckPrioritizedCollectionApprovals: true,
		}},
	})
	suite.Require().Error(err, "scalingMultiplier=3 must be rejected for signature bound to 2x")

	suite.Require().NoError(TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator: bob, CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From: "Mint", ToAddresses: []string{charlie},
			PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
				ApprovalId:            "eth-bound-scaled",
				ApprovalLevel:         "collection",
				Version:               sdkmath.ZeroUint(),
				PrecalculationOptions: &types.PrecalculationOptions{ScalingMultiplier: sdkmath.NewUint(2)},
			},
			EthSignatureProofs:                      []*types.ETHSignatureProof{{Nonce: "n-scaled-2x", Signature: v3ScaledSig}},
			PrioritizedApprovals:                    prioritizeEthScaled,
			OnlyCheckPrioritizedCollectionApprovals: true,
		}},
	}))

	// 8. Post-quantum ML-DSA-65 with bindTransferPayload=true
	prioritizeMLDSA := []*types.ApprovalIdentifierDetails{
		{ApprovalId: "mldsa-bound-app", ApprovalLevel: "collection", Version: sdkmath.ZeroUint()},
	}
	mldsaV2 := signMLDSA65Hex(mldsaPriv, types.ETHSignatureChallengeMessage("bitbadges-1", "n-pq-1", alice, "1", "", "collection", "mldsa-bound-app", "ch-mldsa"), true)
	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator: alice, CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From: "Mint", ToAddresses: []string{alice}, Balances: balAlice,
			EthSignatureProofs:                      []*types.ETHSignatureProof{{Nonce: "n-pq-1", Signature: mldsaV2}},
			PrioritizedApprovals:                    prioritizeMLDSA,
			OnlyCheckPrioritizedCollectionApprovals: true,
		}},
	})
	suite.Require().Error(err, "ML-DSA-65 v2 signature must be rejected on bound challenge")

	mldsaV3 := signMLDSA65Hex(mldsaPriv, types.ETHSignatureChallengeMessageBound("bitbadges-1", "n-pq-1", alice, "1", "", "collection", "mldsa-bound-app", "ch-mldsa", digestAlice), true)
	suite.Require().NoError(TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator: alice, CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From: "Mint", ToAddresses: []string{alice}, Balances: balAlice,
			EthSignatureProofs:                      []*types.ETHSignatureProof{{Nonce: "n-pq-1", Signature: mldsaV3}},
			PrioritizedApprovals:                    prioritizeMLDSA,
			OnlyCheckPrioritizedCollectionApprovals: true,
		}},
	}))
}

// Scenario 6: GetVote & GetVotes queries (filtered & unfiltered, no cross-leak),
// ExportGenesis / InitGenesis round-trip, and PurgeCollectionState cleanup.
func (suite *TestSuite) TestPayloadBound_QueriesGenesisAndCleanup() {
	baseTime := time.UnixMilli(1_700_000_000_000).UTC()
	ctx := suite.ctx.WithBlockTime(baseTime)
	wctx := sdk.WrapSDKContext(ctx)

	approvals := []*types.CollectionApproval{
		{
			ToListId:          "AllWithoutMint",
			FromListId:        "Mint",
			InitiatedByListId: "AllWithoutMint",
			TransferTimes:     GetFullUintRanges(),
			TokenIds:          GetFullUintRanges(),
			OwnershipTimes:    GetFullUintRanges(),
			ApprovalId:        "bound-q-app",
			ApprovalCriteria: &types.ApprovalCriteria{
				OverridesFromOutgoingApprovals: true,
				OverridesToIncomingApprovals:   true,
				VotingChallenges: []*types.VotingChallenge{{
					ProposalId:          "q-prop",
					QuorumThreshold:     sdkmath.NewUint(100),
					DelayAfterQuorum:    sdkmath.NewUint(1000),
					ResetAfterExecution: true,
					BindTransferPayload: true,
					Voters: []*types.Voter{
						{Address: alice, Weight: sdkmath.NewUint(50)},
						{Address: bob, Weight: sdkmath.NewUint(50)},
					},
				}},
			},
		},
		{
			ToListId:          "AllWithoutMint",
			FromListId:        "Mint",
			InitiatedByListId: "AllWithoutMint",
			TransferTimes:     GetFullUintRanges(),
			TokenIds:          GetFullUintRanges(),
			OwnershipTimes:    GetFullUintRanges(),
			ApprovalId:        "unbound-q-app",
			ApprovalCriteria: &types.ApprovalCriteria{
				OverridesFromOutgoingApprovals: true,
				OverridesToIncomingApprovals:   true,
				VotingChallenges: []*types.VotingChallenge{{
					ProposalId:          "q-prop",
					QuorumThreshold:     sdkmath.NewUint(100),
					BindTransferPayload: false,
					Voters: []*types.Voter{
						{Address: alice, Weight: sdkmath.NewUint(100)},
					},
				}},
			},
		},
	}
	suite.Require().NoError(CreateCollections(suite, wctx, makeBoundCollectionWithApprovals(approvals)))

	balA := makeSingleBalance(1, 1, 1, 1, math.MaxUint64)
	balB := makeSingleBalance(2, 2, 2, 1, math.MaxUint64)
	digestA, err := types.ComputeTransferDigest("Mint", alice, balA)
	suite.Require().NoError(err)
	digestB, err := types.ComputeTransferDigest("Mint", bob, balB)
	suite.Require().NoError(err)

	// Cast bound votes for digestA (alice + bob) and digestB (alice), plus unbound vote on unbound-q-app
	suite.Require().NoError(castBoundVote(suite, wctx, alice, sdkmath.NewUint(1), "collection", "", "bound-q-app", "q-prop", sdkmath.NewUint(100), digestA))
	suite.Require().NoError(castBoundVote(suite, wctx, bob, sdkmath.NewUint(1), "collection", "", "bound-q-app", "q-prop", sdkmath.NewUint(100), digestA))
	suite.Require().NoError(castBoundVote(suite, wctx, alice, sdkmath.NewUint(1), "collection", "", "bound-q-app", "q-prop", sdkmath.NewUint(75), digestB))
	suite.Require().NoError(castBoundVote(suite, wctx, alice, sdkmath.NewUint(1), "collection", "", "unbound-q-app", "q-prop", sdkmath.NewUint(100), ""))

	// GetVote: invalid digest rejected
	_, err = suite.app.TokenizationKeeper.GetVote(wctx, &types.QueryGetVoteRequest{
		CollectionId: "1", ApprovalLevel: "collection", ApprovalId: "bound-q-app", ProposalId: "q-prop", VoterAddress: alice, TransferDigest: "NOT_HEX",
	})
	suite.Require().Error(err)

	// GetVote: with digestA returns digestA vote
	resVoteA, err := suite.app.TokenizationKeeper.GetVote(wctx, &types.QueryGetVoteRequest{
		CollectionId: "1", ApprovalLevel: "collection", ApprovalId: "bound-q-app", ProposalId: "q-prop", VoterAddress: alice, TransferDigest: digestA,
	})
	suite.Require().NoError(err)
	suite.Require().Equal(digestA, resVoteA.Vote.TransferDigest)
	suite.Require().Equal(sdkmath.NewUint(100), resVoteA.Vote.YesWeight)

	// GetVote: with digestB returns digestB vote (different yesWeight)
	resVoteB, err := suite.app.TokenizationKeeper.GetVote(wctx, &types.QueryGetVoteRequest{
		CollectionId: "1", ApprovalLevel: "collection", ApprovalId: "bound-q-app", ProposalId: "q-prop", VoterAddress: alice, TransferDigest: digestB,
	})
	suite.Require().NoError(err)
	suite.Require().Equal(digestB, resVoteB.Vote.TransferDigest)
	suite.Require().Equal(sdkmath.NewUint(75), resVoteB.Vote.YesWeight)

	// GetVote: without transferDigest on bound-q-app does NOT leak bound votes
	_, err = suite.app.TokenizationKeeper.GetVote(wctx, &types.QueryGetVoteRequest{
		CollectionId: "1", ApprovalLevel: "collection", ApprovalId: "bound-q-app", ProposalId: "q-prop", VoterAddress: alice,
	})
	suite.Require().Error(err)

	// GetVote: with transferDigest on unbound-q-app does NOT leak unbound vote
	_, err = suite.app.TokenizationKeeper.GetVote(wctx, &types.QueryGetVoteRequest{
		CollectionId: "1", ApprovalLevel: "collection", ApprovalId: "unbound-q-app", ProposalId: "q-prop", VoterAddress: alice, TransferDigest: digestA,
	})
	suite.Require().Error(err)

	// GetVotes: filtered by digestA returns ONLY the 2 votes for digestA
	resVotesA, err := suite.app.TokenizationKeeper.GetVotes(wctx, &types.QueryGetVotesRequest{
		CollectionId: "1", ApprovalLevel: "collection", ApprovalId: "bound-q-app", ProposalId: "q-prop", TransferDigest: digestA,
	})
	suite.Require().NoError(err)
	suite.Require().Len(resVotesA.Votes, 2)
	for _, v := range resVotesA.Votes {
		suite.Require().Equal(digestA, v.TransferDigest)
	}

	// GetVotes: filtered by digestB returns ONLY 1 vote for digestB
	resVotesB, err := suite.app.TokenizationKeeper.GetVotes(wctx, &types.QueryGetVotesRequest{
		CollectionId: "1", ApprovalLevel: "collection", ApprovalId: "bound-q-app", ProposalId: "q-prop", TransferDigest: digestB,
	})
	suite.Require().NoError(err)
	suite.Require().Len(resVotesB.Votes, 1)
	suite.Require().Equal(digestB, resVotesB.Votes[0].TransferDigest)

	// GetVotes: invalid digest rejected
	_, err = suite.app.TokenizationKeeper.GetVotes(wctx, &types.QueryGetVotesRequest{
		CollectionId: "1", ApprovalLevel: "collection", ApprovalId: "bound-q-app", ProposalId: "q-prop", TransferDigest: "bad",
	})
	suite.Require().Error(err)

	// GetVotes: unfiltered (transferDigest == "") returns ALL 3 bound votes for bound-q-app with TransferDigest populated
	resVotesAllBound, err := suite.app.TokenizationKeeper.GetVotes(wctx, &types.QueryGetVotesRequest{
		CollectionId: "1", ApprovalLevel: "collection", ApprovalId: "bound-q-app", ProposalId: "q-prop",
	})
	suite.Require().NoError(err)
	suite.Require().Len(resVotesAllBound.Votes, 3)

	// Also inject an unbound vote under the same approvalId/proposalId to verify unfiltered returns BOTH unbound & bound
	unboundSameKey := keeper.ConstructVotingTrackerKey(sdkmath.NewUint(1), "", "collection", "bound-q-app", "q-prop", charlie)
	suite.Require().NoError(suite.app.TokenizationKeeper.SetVoteInStore(ctx, unboundSameKey, &types.VoteProof{
		ProposalId: "q-prop", Voter: charlie, YesWeight: sdkmath.NewUint(50), VotedAt: sdkmath.OneUint(),
	}))
	resVotesMixed, err := suite.app.TokenizationKeeper.GetVotes(wctx, &types.QueryGetVotesRequest{
		CollectionId: "1", ApprovalLevel: "collection", ApprovalId: "bound-q-app", ProposalId: "q-prop",
	})
	suite.Require().NoError(err)
	suite.Require().Len(resVotesMixed.Votes, 4, "unfiltered GetVotes must return both unbound and bound votes")

	// Filtered GetVotes with digestA still returns ONLY the 2 digestA votes (no cross-leak from unbound)
	resVotesA2, err := suite.app.TokenizationKeeper.GetVotes(wctx, &types.QueryGetVotesRequest{
		CollectionId: "1", ApprovalLevel: "collection", ApprovalId: "bound-q-app", ProposalId: "q-prop", TransferDigest: digestA,
	})
	suite.Require().NoError(err)
	suite.Require().Len(resVotesA2.Votes, 2)

	// ExportGenesis -> InitGenesis round-trip into a fresh suite preserves 6-field vote keys,
	// 5-field tracker keys, and VoteProof.TransferDigest!
	exported := tokenization.ExportGenesis(ctx, *suite.app.TokenizationKeeper)
	suite.Require().NoError(exported.Validate())

	suite2 := new(TestSuite)
	suite2.SetT(suite.T())
	suite2.SetupTest()
	ctx2 := suite2.ctx.WithBlockTime(baseTime.Add(2000 * time.Millisecond))
	tokenization.InitGenesis(ctx2, *suite2.app.TokenizationKeeper, *exported)

	// Verify bound vote and tracker survived genesis round-trip
	reVoteA, err := suite2.app.TokenizationKeeper.GetVote(sdk.WrapSDKContext(ctx2), &types.QueryGetVoteRequest{
		CollectionId: "1", ApprovalLevel: "collection", ApprovalId: "bound-q-app", ProposalId: "q-prop", VoterAddress: alice, TransferDigest: digestA,
	})
	suite.Require().NoError(err)
	suite.Require().Equal(digestA, reVoteA.Vote.TransferDigest)

	trackerKeyA := keeper.ConstructVotingChallengeTrackerKeyWithDigest(sdkmath.NewUint(1), "", "collection", "bound-q-app", "q-prop", digestA)
	reTrackerA, foundTrackerA := suite2.app.TokenizationKeeper.GetVotingChallengeTrackerFromStore(ctx2, trackerKeyA)
	suite.Require().True(foundTrackerA)
	suite.Require().Equal(sdkmath.NewUint(uint64(baseTime.UnixMilli())), reTrackerA.QuorumReachedTimestamp)

	// Bound transfer execution succeeds on re-imported state after delay elapsed!
	suite.Require().NoError(TransferTokens(suite2, sdk.WrapSDKContext(ctx2), &types.MsgTransferTokens{
		Creator: alice, CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{{
			From: "Mint", ToAddresses: []string{alice}, Balances: balA,
			PrioritizedApprovals:                    []*types.ApprovalIdentifierDetails{{ApprovalId: "bound-q-app", ApprovalLevel: "collection", Version: sdkmath.ZeroUint()}},
			OnlyCheckPrioritizedCollectionApprovals: true,
		}},
	}))

	// PurgeCollectionState removes remaining 6-field votes and 5-field trackers cleanly
	suite.Require().NoError(suite2.app.TokenizationKeeper.PurgeCollectionState(ctx2, sdkmath.NewUint(1)))
	remainingVotes, _ := suite2.app.TokenizationKeeper.GetVotesFromStore(ctx2)
	suite.Require().Empty(remainingVotes)
	remainingTrackers, _ := suite2.app.TokenizationKeeper.GetAllVotingChallengeTrackersFromStore(ctx2)
	suite.Require().Empty(remainingTrackers)
}
