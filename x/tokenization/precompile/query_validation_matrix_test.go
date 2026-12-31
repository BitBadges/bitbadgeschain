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

	colID, storeID := seedRichState(t, env, aliceEVM, bobEVM)

	// Configure non-zero DefaultBalances on the collection so any address that
	// bypasses validation would otherwise return 9 instead of failing.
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

	// 1. Queries that must reject both malformed and zero addresses with ErrorCodeInvalidInput.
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
					"approvalId":      "mint-all",
					"amountTrackerId": "t1",
					"approvalLevel":   "collection",
					"trackerType":     "overall",
					"approvedAddress": aliceBech32,
				}
			},
		},
		{
			method: GetApprovalTrackerMethod,
			payload: func(addr string) map[string]string {
				return map[string]string{
					"collectionId":    colID.String(),
					"approverAddress": aliceBech32,
					"approvalId":      "mint-all",
					"amountTrackerId": "t1",
					"approvalLevel":   "collection",
					"trackerType":     "overall",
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
					"approvalLevel":   "collection",
					"approvalId":      "mint-all",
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
					"approverAddress": aliceBech32,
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
					"approvalLevel":   "collection",
					"approvalId":      "mint-all",
					"proposalId":      "p1",
				}
			},
		},
	}

	for idx, qc := range rejectCases {
		for _, addr := range allRejectedAddrs {
			in, _ := packJSONCall(t, env.precompile, qc.method, qc.payload(addr))
			_, err := env.precompile.Execute(env.ctx, newPrecompileContract(aliceEVM, in, 2_000_000), true)
			require.Error(t, err, "case %d (%s) must reject edge address %q", idx, qc.method, addr)
			precompileErr, ok := err.(*PrecompileError)
			require.True(t, ok, "case %d (%s) address %q should return *PrecompileError, got %T: %v", idx, qc.method, addr, err, err)
			require.Equal(t, ErrorCodeInvalidInput, precompileErr.Code, "case %d (%s) address %q must return ErrorCodeInvalidInput", idx, qc.method, addr)
		}
	}

	// 2. Direct keeper GetWrappableBalances normalizes 0x addresses and rejects malformed/empty addresses.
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

	// 3. Valid non-zero 0x address still works cleanly across getBalanceForToken, getWrappableBalances, and getDynamicStoreValue.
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

	// 4. Confirm zero KV mutations occurred across the entire read matrix.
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
