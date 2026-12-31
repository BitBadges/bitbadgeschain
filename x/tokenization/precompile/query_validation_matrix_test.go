package tokenization

import (
	"fmt"
	"math"
	"math/big"
	"testing"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	tokenizationkeeper "github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	tokenizationtypes "github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

// TestEdgeAddressQueryValidationMatrix verifies that edge-case addresses (empty,
// malformed hex/bech32, wrong-prefix bech32, and canonical zero addresses) are
// handled consistently across query methods on a collection with non-zero
// DefaultBalances and a dynamic store with DefaultValue == true.
func TestEdgeAddressQueryValidationMatrix(t *testing.T) {
	env := newDiffEnv(t)
	aliceEVM := common.HexToAddress("0x1111111111111111111111111111111111111111")
	bobEVM := common.HexToAddress("0x2222222222222222222222222222222222222222")
	charlieEVM := common.HexToAddress("0x3333333333333333333333333333333333333333")
	aliceBech32 := sdk.AccAddress(aliceEVM.Bytes()).String()
	bobBech32 := sdk.AccAddress(bobEVM.Bytes()).String()

	colID, storeID := seedRichState(t, env, aliceEVM, bobEVM)

	// Configure non-zero DefaultBalances on the collection so any address that
	// skips validation would otherwise return 9 instead of failing.
	col, found := env.keeper.GetCollectionFromStore(env.ctx, colID)
	require.True(t, found)
	col.DefaultBalances.Balances = []*tokenizationtypes.Balance{{
		Amount:         sdkmath.NewUint(9),
		TokenIds:       []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
		OwnershipTimes: []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}},
	}}
	require.NoError(t, env.keeper.SetCollectionInStore(env.ctx, col, false))

	// Configure DefaultValue == true on the dynamic store so malformed addresses
	// would otherwise receive true if validation did not reject them.
	store, found := env.keeper.GetDynamicStoreFromStore(env.ctx, storeID)
	require.True(t, found)
	store.DefaultValue = true
	require.NoError(t, env.keeper.SetDynamicStoreInStore(env.ctx, store))

	// Seed approval trackers and votes for positive level/tracker-aware query checks.
	tracker := tokenizationtypes.ApprovalTracker{NumTransfers: sdkmath.NewUint(3)}
	require.NoError(t, env.keeper.SetApprovalTrackerInStore(env.ctx, colID, "", "mint-all", "t-overall", tracker, "collection", "overall", ""))
	require.NoError(t, env.keeper.SetApprovalTrackerInStore(env.ctx, colID, "", "mint-all", "t-mint", tracker, "collection", "from", tokenizationtypes.MintAddress))
	require.NoError(t, env.keeper.SetApprovalTrackerInStore(env.ctx, colID, aliceBech32, "user-app", "t-to", tracker, "incoming", "to", bobBech32))

	voteKey := tokenizationkeeper.ConstructVotingTrackerKey(colID, "", "collection", "mint-all", "p1", bobBech32)
	require.NoError(t, env.keeper.SetVoteInStore(env.ctx, voteKey, &tokenizationtypes.VoteProof{
		ProposalId: "p1",
		Voter:      bobBech32,
		YesWeight:  sdkmath.NewUint(100),
		VotedAt:    sdkmath.NewUint(1),
	}))

	aliasDenom := fmt.Sprintf("badgeslp:%s:lpone", colID.String())
	zeroBech32 := sdk.AccAddress(make([]byte, 20)).String()

	malformedAddrs := []string{
		"",
		"not-a-valid-address",
		"0x1234",
		"0xzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz",
		"cosmos1qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqnrql8a",
	}
	zeroAddrs := []string{
		"0x0000000000000000000000000000000000000000",
		"0X0000000000000000000000000000000000000000",
		"0000000000000000000000000000000000000000",
		zeroBech32,
	}
	allRejectedAddrs := append(append([]string{}, malformedAddrs...), zeroAddrs...)

	beforeEntries, beforeHash := snapshotKVStore(env.ctx, env.storeKey)

	// 1. Queries that must reject malformed, empty, and zero addresses with ErrorCodeInvalidInput.
	type queryCase struct {
		method  string
		payload func(addr string) map[string]string
	}
	rejectCases := []queryCase{
		{
			method: GetBalanceMethod,
			payload: func(addr string) map[string]string {
				return map[string]string{"collectionId": colID.String(), "address": addr}
			},
		},
		{
			method: GetBalanceForTokenMethod,
			payload: func(addr string) map[string]string {
				return map[string]string{"collectionId": colID.String(), "address": addr, "tokenId": "1", "time": "10"}
			},
		},
		{
			method: GetWrappableBalancesMethod,
			payload: func(addr string) map[string]string {
				return map[string]string{"denom": aliasDenom, "address": addr}
			},
		},
		{
			method: GetDynamicStoreValueMethod,
			payload: func(addr string) map[string]string {
				return map[string]string{"storeId": storeID.String(), "address": addr}
			},
		},
		{
			method: GetApprovalTrackerMethod,
			payload: func(addr string) map[string]string {
				return map[string]string{
					"collectionId":    colID.String(),
					"approverAddress": addr,
					"approvalId":      "user-app",
					"amountTrackerId": "t-to",
					"approvalLevel":   "incoming",
					"trackerType":     "to",
					"approvedAddress": bobBech32,
				}
			},
		},
		{
			method: GetApprovalTrackerMethod,
			payload: func(addr string) map[string]string {
				return map[string]string{
					"collectionId":    colID.String(),
					"approverAddress": addr,
					"approvalId":      "user-app",
					"amountTrackerId": "t-overall",
					"approvalLevel":   "outgoing",
					"trackerType":     "overall",
					"approvedAddress": "",
				}
			},
		},
		{
			method: GetApprovalTrackerMethod,
			payload: func(addr string) map[string]string {
				return map[string]string{
					"collectionId":    colID.String(),
					"approverAddress": "",
					"approvalId":      "mint-all",
					"amountTrackerId": "t-to",
					"approvalLevel":   "collection",
					"trackerType":     "to",
					"approvedAddress": addr,
				}
			},
		},
		{
			method: GetApprovalTrackerMethod,
			payload: func(addr string) map[string]string {
				return map[string]string{
					"collectionId":    colID.String(),
					"approverAddress": "",
					"approvalId":      "mint-all",
					"amountTrackerId": "t-from",
					"approvalLevel":   "collection",
					"trackerType":     "from",
					"approvedAddress": addr,
				}
			},
		},
		{
			method: GetVoteMethod,
			payload: func(addr string) map[string]string {
				return map[string]string{
					"collectionId":    colID.String(),
					"approverAddress": addr,
					"approvalLevel":   "incoming",
					"approvalId":      "user-app",
					"proposalId":      "p1",
					"voterAddress":    aliceBech32,
				}
			},
		},
		{
			method: GetVoteMethod,
			payload: func(addr string) map[string]string {
				return map[string]string{
					"collectionId":    colID.String(),
					"approverAddress": "",
					"approvalLevel":   "collection",
					"approvalId":      "mint-all",
					"proposalId":      "p1",
					"voterAddress":    addr,
				}
			},
		},
		{
			method: GetVotesMethod,
			payload: func(addr string) map[string]string {
				return map[string]string{
					"collectionId":    colID.String(),
					"approverAddress": addr,
					"approvalLevel":   "outgoing",
					"approvalId":      "user-app",
					"proposalId":      "p1",
				}
			},
		},
	}

	assertInvalidInput := func(label, method string, payload map[string]string) {
		in, _ := packJSONCall(t, env.precompile, method, payload)
		_, err := env.precompile.Execute(env.ctx, newPrecompileContract(aliceEVM, in, 2_000_000), true)
		require.Error(t, err, "%s (%s) must error", label, method)
		precompileErr, ok := err.(*PrecompileError)
		require.True(t, ok, "%s (%s) should return *PrecompileError, got %T: %v", label, method, err, err)
		require.Equal(t, ErrorCodeInvalidInput, precompileErr.Code, "%s (%s) must return ErrorCodeInvalidInput", label, method)
	}

	for idx, qc := range rejectCases {
		for _, addr := range allRejectedAddrs {
			assertInvalidInput(fmt.Sprintf("case %d addr=%q", idx, addr), qc.method, qc.payload(addr))
		}
	}

	// 2. Level/tracker-aware structural rejections:
	//    - non-empty approverAddress under "collection"
	//    - non-empty approvedAddress under "overall"
	//    - unknown approvalLevel / trackerType
	assertInvalidInput("collection_non_empty_approver_tracker", GetApprovalTrackerMethod, map[string]string{
		"collectionId":    colID.String(),
		"approverAddress": aliceBech32,
		"approvalId":      "mint-all",
		"amountTrackerId": "t-overall",
		"approvalLevel":   "collection",
		"trackerType":     "overall",
		"approvedAddress": "",
	})
	assertInvalidInput("overall_non_empty_approved_tracker", GetApprovalTrackerMethod, map[string]string{
		"collectionId":    colID.String(),
		"approverAddress": "",
		"approvalId":      "mint-all",
		"amountTrackerId": "t-overall",
		"approvalLevel":   "collection",
		"trackerType":     "overall",
		"approvedAddress": bobBech32,
	})
	assertInvalidInput("invalid_approval_level_tracker", GetApprovalTrackerMethod, map[string]string{
		"collectionId":    colID.String(),
		"approverAddress": "",
		"approvalId":      "mint-all",
		"amountTrackerId": "t-overall",
		"approvalLevel":   "unknown",
		"trackerType":     "overall",
		"approvedAddress": "",
	})
	assertInvalidInput("invalid_tracker_type", GetApprovalTrackerMethod, map[string]string{
		"collectionId":    colID.String(),
		"approverAddress": "",
		"approvalId":      "mint-all",
		"amountTrackerId": "t-overall",
		"approvalLevel":   "collection",
		"trackerType":     "unknown",
		"approvedAddress": "",
	})
	assertInvalidInput("collection_non_empty_approver_vote", GetVoteMethod, map[string]string{
		"collectionId":    colID.String(),
		"approverAddress": aliceBech32,
		"approvalLevel":   "collection",
		"approvalId":      "mint-all",
		"proposalId":      "p1",
		"voterAddress":    bobBech32,
	})
	assertInvalidInput("collection_non_empty_approver_votes", GetVotesMethod, map[string]string{
		"collectionId":    colID.String(),
		"approverAddress": aliceBech32,
		"approvalLevel":   "collection",
		"approvalId":      "mint-all",
		"proposalId":      "p1",
	})

	// 3. Positive level/tracker-aware queries succeed cleanly:
	//    - collection + approverAddress="" + overall + approvedAddress=""
	//    - collection + approverAddress="" + from + approvedAddress="Mint"
	//    - incoming + approverAddress=alice + to + approvedAddress=bob
	//    - getVote / getVotes with collection + approverAddress=""
	positiveCases := []struct {
		name    string
		method  string
		payload map[string]string
	}{
		{
			name:   "tracker_collection_overall_empty_addrs",
			method: GetApprovalTrackerMethod,
			payload: map[string]string{
				"collectionId":    colID.String(),
				"approverAddress": "",
				"approvalId":      "mint-all",
				"amountTrackerId": "t-overall",
				"approvalLevel":   "collection",
				"trackerType":     "overall",
				"approvedAddress": "",
			},
		},
		{
			name:   "tracker_collection_from_mint",
			method: GetApprovalTrackerMethod,
			payload: map[string]string{
				"collectionId":    colID.String(),
				"approverAddress": "",
				"approvalId":      "mint-all",
				"amountTrackerId": "t-mint",
				"approvalLevel":   "collection",
				"trackerType":     "from",
				"approvedAddress": tokenizationtypes.MintAddress,
			},
		},
		{
			name:   "tracker_incoming_to_valid_addrs",
			method: GetApprovalTrackerMethod,
			payload: map[string]string{
				"collectionId":    colID.String(),
				"approverAddress": aliceEVM.Hex(),
				"approvalId":      "user-app",
				"amountTrackerId": "t-to",
				"approvalLevel":   "incoming",
				"trackerType":     "to",
				"approvedAddress": bobEVM.Hex(),
			},
		},
		{
			name:   "vote_collection_empty_approver",
			method: GetVoteMethod,
			payload: map[string]string{
				"collectionId":    colID.String(),
				"approverAddress": "",
				"approvalLevel":   "collection",
				"approvalId":      "mint-all",
				"proposalId":      "p1",
				"voterAddress":    bobEVM.Hex(),
			},
		},
		{
			name:   "votes_collection_empty_approver",
			method: GetVotesMethod,
			payload: map[string]string{
				"collectionId":    colID.String(),
				"approverAddress": "",
				"approvalLevel":   "collection",
				"approvalId":      "mint-all",
				"proposalId":      "p1",
			},
		},
	}
	for _, pc := range positiveCases {
		in, _ := packJSONCall(t, env.precompile, pc.method, pc.payload)
		out, err := env.precompile.Execute(env.ctx, newPrecompileContract(aliceEVM, in, 2_000_000), true)
		require.NoError(t, err, "positive case %s must succeed", pc.name)
		require.NotEmpty(t, out, "positive case %s must return output", pc.name)
	}

	// 4. Direct keeper GetWrappableBalances normalizes 0x addresses and rejects malformed/empty addresses.
	for _, bad := range malformedAddrs {
		_, err := env.keeper.GetWrappableBalances(env.ctx, &tokenizationtypes.QueryGetWrappableBalancesRequest{
			Denom:   aliasDenom,
			Address: bad,
		})
		require.Error(t, err, "keeper.GetWrappableBalances must reject malformed address %q", bad)
	}
	hexWrapResp, err := env.keeper.GetWrappableBalances(env.ctx, &tokenizationtypes.QueryGetWrappableBalancesRequest{
		Denom:   aliasDenom,
		Address: charlieEVM.Hex(),
	})
	require.NoError(t, err)
	require.Equal(t, sdkmath.NewUint(9), hexWrapResp.Amount, "keeper.GetWrappableBalances must normalize 0x address to bech32")

	// 5. Valid non-zero 0x address still works cleanly across getBalanceForToken and getWrappableBalances.
	inTok, mTok := packJSONCall(t, env.precompile, GetBalanceForTokenMethod, map[string]string{
		"collectionId": colID.String(),
		"address":      charlieEVM.Hex(),
		"tokenId":      "1",
		"time":         "10",
	})
	outTok, err := env.precompile.Execute(env.ctx, newPrecompileContract(aliceEVM, inTok, 2_000_000), true)
	require.NoError(t, err)
	unpackedTok, err := mTok.Outputs.Unpack(outTok)
	require.NoError(t, err)
	require.Equal(t, "9", unpackedTok[0].(*big.Int).String())

	inWrap, mWrap := packJSONCall(t, env.precompile, GetWrappableBalancesMethod, map[string]string{
		"denom":   aliasDenom,
		"address": charlieEVM.Hex(),
	})
	outWrap, err := env.precompile.Execute(env.ctx, newPrecompileContract(aliceEVM, inWrap, 2_000_000), true)
	require.NoError(t, err)
	unpackedWrap, err := mWrap.Outputs.Unpack(outWrap)
	require.NoError(t, err)
	require.Equal(t, "9", unpackedWrap[0].(*big.Int).String())

	// 6. Confirm zero KV mutations occurred across the entire read matrix.
	assertKVSnapshotUnchanged(t, "edge-address query matrix", beforeEntries, beforeHash, env.ctx, env.storeKey)
}

// TestHelperMethodsTokenIdsAndInvertedRanges verifies HandleGetBalanceForIdAndTime
// ("tokenIds" + legacy "badgeIds" + strict unsigned digits) and HandleRangesOverlap
// (inverted ranges return false).
func TestHelperMethodsTokenIdsAndInvertedRanges(t *testing.T) {
	env := newDiffEnv(t)
	aliceEVM := common.HexToAddress("0x1111111111111111111111111111111111111111")

	t.Run("getBalanceForIdAndTime_tokenIds_and_legacy_badgeIds", func(t *testing.T) {
		method := env.precompile.ABI.Methods[GetBalanceForIdAndTimeMethod]
		call := func(balancesJSON string, tokenID, tm int64) *big.Int {
			in, err := env.precompile.ABI.Pack(GetBalanceForIdAndTimeMethod, balancesJSON, big.NewInt(tokenID), big.NewInt(tm))
			require.NoError(t, err)
			out, err := env.precompile.Execute(env.ctx, newPrecompileContract(aliceEVM, in, 2_000_000), true)
			require.NoError(t, err)
			unpacked, err := method.Outputs.Unpack(out)
			require.NoError(t, err)
			return unpacked[0].(*big.Int)
		}

		// Canonical "tokenIds" field
		canonicalJSON := `[{"amount":"42","tokenIds":[{"start":"1","end":"10"}],"ownershipTimes":[{"start":"1","end":"100"}]}]`
		require.Equal(t, "42", call(canonicalJSON, 5, 50).String())

		// Legacy "badgeIds" field fallback
		legacyJSON := `[{"amount":"17","badgeIds":[{"start":"1","end":"10"}],"ownershipTimes":[{"start":"1","end":"100"}]}]`
		require.Equal(t, "17", call(legacyJSON, 5, 50).String())

		// When both are populated, "tokenIds" takes precedence over "badgeIds"
		bothJSON := `[{"amount":"33","tokenIds":[{"start":"20","end":"30"}],"badgeIds":[{"start":"1","end":"10"}],"ownershipTimes":[{"start":"1","end":"100"}]}]`
		require.Equal(t, "33", call(bothJSON, 25, 50).String())
		require.Equal(t, "0", call(bothJSON, 5, 50).String())

		// Signed/non-digit strings ("+42", "-5", "10_0", " 42") must be ignored by parseBoundedUint256String
		signedAmountJSON := `[{"amount":"+42","tokenIds":[{"start":"1","end":"10"}],"ownershipTimes":[{"start":"1","end":"100"}]}]`
		require.Equal(t, "0", call(signedAmountJSON, 5, 50).String())

		signedRangeJSON := `[{"amount":"42","tokenIds":[{"start":"+1","end":"10"}],"ownershipTimes":[{"start":"1","end":"100"}]}]`
		require.Equal(t, "0", call(signedRangeJSON, 5, 50).String())

		nonDigitJSON := `[{"amount":"4_2","tokenIds":[{"start":"1","end":"10"}],"ownershipTimes":[{"start":"1","end":"100"}]}]`
		require.Equal(t, "0", call(nonDigitJSON, 5, 50).String())
	})

	t.Run("parseBoundedUint256String_rejects_signs_and_non_digits", func(t *testing.T) {
		validCases := []string{"0", "1", "42", MaxUint256.String()}
		for _, s := range validCases {
			n, ok := parseBoundedUint256String(s)
			require.True(t, ok, "expected %q to parse", s)
			require.Equal(t, s, n.String())
		}

		invalidCases := []string{"", "+1", "-1", "+0", " 1", "1 ", "1_000", "0x10", "1e2", "1.5", new(big.Int).Add(MaxUint256, big.NewInt(1)).String()}
		for _, s := range invalidCases {
			_, ok := parseBoundedUint256String(s)
			require.False(t, ok, "expected %q to be rejected", s)
		}
	})

	t.Run("rangesOverlap_returns_false_for_inverted_ranges", func(t *testing.T) {
		method := env.precompile.ABI.Methods[RangesOverlapMethod]
		call := func(s1, e1, s2, e2 int64) bool {
			in, err := env.precompile.ABI.Pack(RangesOverlapMethod, big.NewInt(s1), big.NewInt(e1), big.NewInt(s2), big.NewInt(e2))
			require.NoError(t, err)
			out, err := env.precompile.Execute(env.ctx, newPrecompileContract(aliceEVM, in, 2_000_000), true)
			require.NoError(t, err)
			unpacked, err := method.Outputs.Unpack(out)
			require.NoError(t, err)
			return unpacked[0].(bool)
		}

		// Inverted first range
		require.False(t, call(20, 10, 5, 25))
		// Inverted second range
		require.False(t, call(1, 100, 50, 10))
		// Both inverted
		require.False(t, call(20, 10, 25, 5))
		// Valid overlapping and touching
		require.True(t, call(10, 20, 15, 25))
		require.True(t, call(10, 20, 20, 30))
		require.True(t, call(10, 10, 10, 10))
		// Valid disjoint
		require.False(t, call(10, 20, 21, 30))
	})
}
