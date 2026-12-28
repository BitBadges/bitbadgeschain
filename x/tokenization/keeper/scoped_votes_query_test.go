package keeper_test

import (
	"fmt"
	"strings"

	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

func (suite *TestSuite) TestGetVotes_PrefixScopedIsolationAndConstantGas() {
	k := suite.app.TokenizationKeeper
	ctx := suite.ctx

	digestA := strings.Repeat("a", 64)
	digestB := strings.Repeat("b", 64)
	digestC := strings.Repeat("c", 64)

	col1 := sdkmath.NewUint(1)
	col10 := sdkmath.NewUint(10)

	// Target proposal votes: collection=1, approver="", level="collection", approvalId="app", proposalId="proposal-1"
	// 1. v2 unbound vote (alice)
	suite.Require().NoError(k.SetVoteInStore(
		ctx,
		keeper.ConstructVotingTrackerKey(col1, "", "collection", "app", "proposal-1", alice),
		&types.VoteProof{ProposalId: "proposal-1", Voter: alice, YesWeight: sdkmath.NewUint(100), VotedAt: sdkmath.OneUint()},
	))
	// 2. legacy unbound vote (charlie)
	legacyTargetKey := "1--collection-app-proposal-1-" + charlie
	suite.Require().NoError(k.SetVoteInStore(
		ctx,
		legacyTargetKey,
		&types.VoteProof{ProposalId: "proposal-1", Voter: charlie, YesWeight: sdkmath.NewUint(60), VotedAt: sdkmath.OneUint()},
	))
	// 3. v2 bound votes for digestA (alice, bob) and digestB (bob)
	suite.Require().NoError(k.SetVoteInStore(
		ctx,
		keeper.ConstructVotingTrackerKeyWithDigest(col1, "", "collection", "app", "proposal-1", digestA, alice),
		&types.VoteProof{ProposalId: "proposal-1", Voter: alice, YesWeight: sdkmath.NewUint(100), VotedAt: sdkmath.OneUint(), TransferDigest: digestA},
	))
	suite.Require().NoError(k.SetVoteInStore(
		ctx,
		keeper.ConstructVotingTrackerKeyWithDigest(col1, "", "collection", "app", "proposal-1", digestA, bob),
		&types.VoteProof{ProposalId: "proposal-1", Voter: bob, YesWeight: sdkmath.NewUint(80), VotedAt: sdkmath.OneUint(), TransferDigest: digestA},
	))
	suite.Require().NoError(k.SetVoteInStore(
		ctx,
		keeper.ConstructVotingTrackerKeyWithDigest(col1, "", "collection", "app", "proposal-1", digestB, bob),
		&types.VoteProof{ProposalId: "proposal-1", Voter: bob, YesWeight: sdkmath.NewUint(50), VotedAt: sdkmath.OneUint(), TransferDigest: digestB},
	))

	// Prefix boundary neighbors that must NEVER match ("proposal-1" vs "proposal-10", "app" vs "app2", col 1 vs col 10)
	suite.Require().NoError(k.SetVoteInStore(
		ctx,
		keeper.ConstructVotingTrackerKey(col1, "", "collection", "app", "proposal-10", alice),
		&types.VoteProof{ProposalId: "proposal-10", Voter: alice, YesWeight: sdkmath.NewUint(100), VotedAt: sdkmath.OneUint()},
	))
	suite.Require().NoError(k.SetVoteInStore(
		ctx,
		keeper.ConstructVotingTrackerKeyWithDigest(col1, "", "collection", "app", "proposal-10", digestA, alice),
		&types.VoteProof{ProposalId: "proposal-10", Voter: alice, YesWeight: sdkmath.NewUint(100), VotedAt: sdkmath.OneUint(), TransferDigest: digestA},
	))
	suite.Require().NoError(k.SetVoteInStore(
		ctx,
		keeper.ConstructVotingTrackerKey(col1, "", "collection", "app2", "proposal-1", alice),
		&types.VoteProof{ProposalId: "proposal-1", Voter: alice, YesWeight: sdkmath.NewUint(100), VotedAt: sdkmath.OneUint()},
	))
	suite.Require().NoError(k.SetVoteInStore(
		ctx,
		"1--collection-app-proposal-1-extra-"+alice,
		&types.VoteProof{ProposalId: "proposal-1-extra", Voter: alice, YesWeight: sdkmath.NewUint(100), VotedAt: sdkmath.OneUint()},
	))
	suite.Require().NoError(k.SetVoteInStore(
		ctx,
		keeper.ConstructVotingTrackerKey(col10, "", "collection", "app", "proposal-1", alice),
		&types.VoteProof{ProposalId: "proposal-1", Voter: alice, YesWeight: sdkmath.NewUint(100), VotedAt: sdkmath.OneUint()},
	))
	suite.Require().NoError(k.SetVoteInStore(
		ctx,
		keeper.ConstructVotingTrackerKeyWithDigest(col10, "", "collection", "app", "proposal-1", digestA, alice),
		&types.VoteProof{ProposalId: "proposal-1", Voter: alice, YesWeight: sdkmath.NewUint(100), VotedAt: sdkmath.OneUint(), TransferDigest: digestA},
	))

	measureQuery := func(transferDigest string) (*types.QueryGetVotesResponse, uint64) {
		meteredCtx := ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
		res, err := k.GetVotes(sdk.WrapSDKContext(meteredCtx), &types.QueryGetVotesRequest{
			CollectionId:   "1",
			ApprovalLevel:  "collection",
			ApprovalId:     "app",
			ProposalId:     "proposal-1",
			TransferDigest: transferDigest,
		})
		suite.Require().NoError(err)
		return res, meteredCtx.GasMeter().GasConsumed()
	}

	resBoundBefore, gasBoundBefore := measureQuery(digestA)
	suite.Require().Len(resBoundBefore.Votes, 2, "bound query must return only digestA votes")
	for _, v := range resBoundBefore.Votes {
		suite.Require().Equal("proposal-1", v.ProposalId)
		suite.Require().Equal(digestA, v.TransferDigest)
	}

	resUnfilteredBefore, gasUnfilteredBefore := measureQuery("")
	suite.Require().Len(resUnfilteredBefore.Votes, 5, "unfiltered query must return 1 v2 unbound + 1 legacy unbound + 3 bound votes")

	// Insert 300 unrelated votes across collections 2..31 and 50 votes on unrelated proposals/digests in collection 1.
	for colNum := uint64(2); colNum <= 31; colNum++ {
		cID := sdkmath.NewUint(colNum)
		for vIdx := 0; vIdx < 10; vIdx++ {
			voter := fmt.Sprintf("bb1unrelatedvoter%02d%02d", colNum, vIdx)
			if vIdx%2 == 0 {
				suite.Require().NoError(k.SetVoteInStore(
					ctx,
					keeper.ConstructVotingTrackerKey(cID, "", "collection", "app", "proposal-1", voter),
					&types.VoteProof{ProposalId: "proposal-1", Voter: voter, YesWeight: sdkmath.NewUint(100), VotedAt: sdkmath.OneUint()},
				))
			} else {
				suite.Require().NoError(k.SetVoteInStore(
					ctx,
					keeper.ConstructVotingTrackerKeyWithDigest(cID, "", "collection", "app", "proposal-1", digestA, voter),
					&types.VoteProof{ProposalId: "proposal-1", Voter: voter, YesWeight: sdkmath.NewUint(100), VotedAt: sdkmath.OneUint(), TransferDigest: digestA},
				))
			}
		}
	}
	for vIdx := 0; vIdx < 50; vIdx++ {
		voter := fmt.Sprintf("bb1otherpropvoter%02d", vIdx)
		suite.Require().NoError(k.SetVoteInStore(
			ctx,
			keeper.ConstructVotingTrackerKeyWithDigest(col1, "", "collection", "app", "proposal-99", digestC, voter),
			&types.VoteProof{ProposalId: "proposal-99", Voter: voter, YesWeight: sdkmath.NewUint(100), VotedAt: sdkmath.OneUint(), TransferDigest: digestC},
		))
	}

	resBoundAfter, gasBoundAfter := measureQuery(digestA)
	suite.Require().Len(resBoundAfter.Votes, 2)
	suite.Require().Equal(gasBoundBefore, gasBoundAfter, "bound GetVotes gas must not grow with unrelated collections or proposals")

	resUnfilteredAfter, gasUnfilteredAfter := measureQuery("")
	suite.Require().Len(resUnfilteredAfter.Votes, 5)
	suite.Require().Equal(gasUnfilteredBefore, gasUnfilteredAfter, "unfiltered GetVotes gas must not grow with unrelated collections or proposals")
}
