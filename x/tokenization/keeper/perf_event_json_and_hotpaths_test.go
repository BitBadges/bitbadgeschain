package keeper

import (
	"encoding/json"
	"fmt"
	"math"
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
)

func TestEventJSONEncoders_ByteForByteParityWithStdlib(t *testing.T) {
	bigUint, ok := sdkmath.ParseUint("99999999999999999999999999999999999999")
	require.NoError(t, ok)

	t.Run("marshalUintJSON", func(t *testing.T) {
		inputs := []sdkmath.Uint{
			sdkmath.Uint{},
			sdkmath.NewUint(0),
			sdkmath.NewUint(1),
			sdkmath.NewUint(42),
			sdkmath.NewUint(math.MaxUint64),
			bigUint,
		}
		for _, u := range inputs {
			want, err := json.Marshal(u)
			require.NoError(t, err)
			got, err := marshalUintJSON(u)
			require.NoError(t, err)
			require.Equal(t, string(want), got)
		}
	})

	t.Run("marshalBalancesJSON", func(t *testing.T) {
		cases := [][]*types.Balance{
			nil,
			{},
			{nil},
			{
				{
					Amount:         sdkmath.NewUint(100),
					TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
					OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}},
				},
			},
			{
				{
					Amount:         bigUint,
					TokenIds:       []*types.UintRange{},
					OwnershipTimes: nil,
				},
				{
					Amount:         sdkmath.Uint{},
					TokenIds:       []*types.UintRange{nil, {Start: sdkmath.NewUint(0), End: bigUint}},
					OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(5), End: sdkmath.NewUint(9)}},
				},
			},
		}
		for i, balances := range cases {
			want, err := json.Marshal(balances)
			require.NoError(t, err, "case %d", i)
			got, err := marshalBalancesJSON(balances)
			require.NoError(t, err, "case %d", i)
			require.Equal(t, string(want), got, "case %d", i)
		}
	})

	t.Run("marshalCoinTransfersJSON", func(t *testing.T) {
		cases := [][]CoinTransfers{
			nil,
			{},
			{
				{From: "bb1sender", To: "bb1recv", Amount: "1000", Denom: "ubadge", IsProtocolFee: false},
				{From: "bb1sender", To: "bb1pool", Amount: "1", Denom: "badgeslp:1:foo", IsProtocolFee: true},
				{From: "a\"b\\c<d>e&f\n\t\x00", To: "emoji-🚀-\u2028-\u2029", Amount: "0", Denom: "", IsProtocolFee: false},
			},
		}
		for i, cts := range cases {
			want, err := json.Marshal(cts)
			require.NoError(t, err, "case %d", i)
			got := marshalCoinTransfersJSON(cts)
			require.Equal(t, string(want), got, "case %d", i)
		}
	})

	t.Run("marshalApprovalsUsedJSON", func(t *testing.T) {
		cases := [][]ApprovalsUsed{
			nil,
			{},
			{
				{ApprovalId: "approval-1", ApprovalLevel: "collection", ApproverAddress: "", Version: "0"},
				{ApprovalId: "self-initiated-outgoing", ApprovalLevel: "outgoing", ApproverAddress: "bb1abc", Version: "12"},
				{ApprovalId: "weird\"<>&\n", ApprovalLevel: "incoming", ApproverAddress: "üñîçødé", Version: "99"},
			},
		}
		for i, aus := range cases {
			want, err := json.Marshal(aus)
			require.NoError(t, err, "case %d", i)
			got := marshalApprovalsUsedJSON(aus)
			require.Equal(t, string(want), got, "case %d", i)
		}
	})

	t.Run("MarshalMessageForEvent_MsgTransferTokens", func(t *testing.T) {
		msgs := []*types.MsgTransferTokens{
			nil,
			{},
			{
				Creator:      "bb1creator",
				CollectionId: sdkmath.NewUint(1),
				Transfers: []*types.Transfer{
					{
						From:        "bb1from",
						ToAddresses: []string{"bb1to1", "bb1to2"},
						Balances: []*types.Balance{
							{
								Amount:         sdkmath.NewUint(5),
								TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
								OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}},
							},
						},
						Memo: "hello <world> & \"quotes\"\n🚀",
						PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
							{ApprovalId: "a1", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.NewUint(2)},
							nil,
						},
						OnlyCheckPrioritizedCollectionApprovals: true,
						OnlyCheckPrioritizedIncomingApprovals:   false,
						OnlyCheckPrioritizedOutgoingApprovals:   true,
					},
					nil,
					{},
				},
			},
			// Complex fallback path (MerkleProofs populated)
			{
				Creator:      "bb1creator",
				CollectionId: bigUint,
				Transfers: []*types.Transfer{
					{
						From:         "Mint",
						ToAddresses:  []string{"bb1to"},
						MerkleProofs: []*types.MerkleProof{{Leaf: "aa"}},
					},
				},
			},
		}
		for i, msg := range msgs {
			want, err := json.Marshal(msg)
			require.NoError(t, err, "case %d", i)
			got, err := MarshalMessageForEvent(msg)
			require.NoError(t, err, "case %d", i)
			require.Equal(t, string(want), got, "case %d", i)
		}
	})
}

func TestEmitApprovalAndUsedDetailsEvents_Parity(t *testing.T) {
	em := sdk.NewEventManager()
	ctx := sdk.Context{}.WithEventManager(em)

	colId := sdkmath.NewUint(42)
	lastUpdated := sdkmath.NewUint(1700000000000)
	EmitApprovalEvent(ctx, colId, "bb1approver", "app-1", "trk-1", "collection", "overall", "bb1addr", `[]`, `"1"`, lastUpdated)

	events := em.Events()
	require.Len(t, events, 1)
	require.Equal(t, "approval42bb1approverapp-1trk-1collectionoverallbb1addr", events[0].Type)

	attrs := make(map[string]string, len(events[0].Attributes))
	for _, a := range events[0].Attributes {
		attrs[a.Key] = a.Value
	}
	require.Equal(t, "42", attrs["collectionId"])
	require.Equal(t, "app-1", attrs["approvalId"])
	require.Equal(t, "bb1approver", attrs["approverAddress"])
	require.Equal(t, "trk-1", attrs["amountTrackerId"])
	require.Equal(t, "collection", attrs["approvalLevel"])
	require.Equal(t, "overall", attrs["trackerType"])
	require.Equal(t, "bb1addr", attrs["approvedAddress"])
	require.Equal(t, "1700000000000", attrs["lastUpdatedAt"])

	// TransferReviewItems parity
	aus := []ApprovalsUsed{
		{ApprovalId: "a1", ApprovalLevel: "collection", ApproverAddress: "", Version: "0"},
		{ApprovalId: "self-initiated-outgoing", ApprovalLevel: "outgoing", ApproverAddress: "bb1x", Version: "3"},
	}
	gotItems := TransferReviewItems(aus)
	require.Equal(t, []string{
		"Transfer used approval 'a1' (level: collection, version: 0)",
		"Transfer used approval 'self-initiated-outgoing' (level: outgoing, version: 3)",
	}, gotItems)
	require.Empty(t, TransferReviewItems(nil))

	// ConstructETHSignatureTrackerKey parity with legacy fmt.Sprintf format
	kGot := ConstructETHSignatureTrackerKey(colId, "bb1addr", "collection", "app-1", "ch-1", "nonce-9")
	require.Contains(t, kGot, "42-bb1addr-collection-v2-")
	require.Len(t, kGot, len("42-bb1addr-collection-v2-")+64)
}

func TestApprovalCriteriaNeedsAtomicContext(t *testing.T) {
	require.False(t, approvalCriteriaNeedsAtomicContext(nil, false))
	require.False(t, approvalCriteriaNeedsAtomicContext(&types.ApprovalCriteria{
		OverridesFromOutgoingApprovals: true,
		OverridesToIncomingApprovals:   true,
		RequireToEqualsInitiatedBy:     true,
		MustPrioritize:                 true,
		AllowBackedMinting:             true,
		AllowSpecialWrapping:           true,
	}, false))
	require.True(t, approvalCriteriaNeedsAtomicContext(&types.ApprovalCriteria{}, true))
	require.True(t, approvalCriteriaNeedsAtomicContext(&types.ApprovalCriteria{
		CoinTransfers: []*types.CoinTransfer{{To: "bb1x"}},
	}, false))
	require.True(t, approvalCriteriaNeedsAtomicContext(&types.ApprovalCriteria{
		MerkleChallenges: []*types.MerkleChallenge{{Root: "abc"}},
	}, false))
	require.True(t, approvalCriteriaNeedsAtomicContext(&types.ApprovalCriteria{
		EthSignatureChallenges: []*types.ETHSignatureChallenge{{ChallengeTrackerId: "c1"}},
	}, false))
	require.True(t, approvalCriteriaNeedsAtomicContext(&types.ApprovalCriteria{
		VotingChallenges: []*types.VotingChallenge{{ProposalId: "p1"}},
	}, false))
	require.True(t, approvalCriteriaNeedsAtomicContext(&types.ApprovalCriteria{
		EvmQueryChallenges: []*types.EVMQueryChallenge{{ContractAddress: "bb1x"}},
	}, false))
	require.True(t, approvalCriteriaNeedsAtomicContext(&types.ApprovalCriteria{
		SenderChecks: &types.AddressChecks{},
	}, false))
	require.True(t, approvalCriteriaNeedsAtomicContext(&types.ApprovalCriteria{
		ApprovalAmounts: &types.ApprovalAmounts{OverallApprovalAmount: sdkmath.NewUint(10)},
	}, false))
	require.False(t, approvalCriteriaNeedsAtomicContext(&types.ApprovalCriteria{
		ApprovalAmounts: &types.ApprovalAmounts{OverallApprovalAmount: sdkmath.NewUint(0)},
	}, false))
	require.True(t, approvalCriteriaNeedsAtomicContext(&types.ApprovalCriteria{
		MaxNumTransfers: &types.MaxNumTransfers{PerToAddressMaxNumTransfers: sdkmath.NewUint(1)},
	}, false))
	require.True(t, approvalCriteriaNeedsAtomicContext(&types.ApprovalCriteria{
		PredeterminedBalances: &types.PredeterminedBalances{
			OrderCalculationMethod: &types.PredeterminedOrderCalculationMethod{UseOverallNumTransfers: true},
		},
	}, false))
}

func BenchmarkEventJSON_BalancesAndApprovals(b *testing.B) {
	balances := []*types.Balance{
		{
			Amount:         sdkmath.NewUint(10),
			TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
			OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}},
		},
	}
	aus := []ApprovalsUsed{
		{ApprovalId: "approval-1", ApprovalLevel: "collection", ApproverAddress: "", Version: "0"},
		{ApprovalId: "self-initiated-outgoing", ApprovalLevel: "outgoing", ApproverAddress: "bb1sender00000000000000000000000000000000", Version: "0"},
		{ApprovalId: "all-incoming", ApprovalLevel: "incoming", ApproverAddress: "bb1recip000000000000000000000000000000000", Version: "0"},
	}
	cts := []CoinTransfers{
		{From: "bb1sender00000000000000000000000000000000", To: "bb1recip000000000000000000000000000000000", Amount: "1000", Denom: "ubadge", IsProtocolFee: false},
	}

	b.Run("Legacy_StdlibJSON", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			b1, err := json.Marshal(cts)
			if err != nil {
				b.Fatal(err)
			}
			b2, err := json.Marshal(aus)
			if err != nil {
				b.Fatal(err)
			}
			b3, err := json.Marshal(balances)
			if err != nil {
				b.Fatal(err)
			}
			_ = string(b1) + string(b2) + string(b3)
		}
	})

	b.Run("Optimized_DirectJSON", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			s1 := marshalCoinTransfersJSON(cts)
			s2 := marshalApprovalsUsedJSON(aus)
			s3, err := marshalBalancesJSON(balances)
			if err != nil {
				b.Fatal(err)
			}
			_ = len(s1) + len(s2) + len(s3)
		}
	})
}

func BenchmarkMarshalMessageForEvent_TransferTokens(b *testing.B) {
	msg := &types.MsgTransferTokens{
		Creator:      "bb1sender00000000000000000000000000000000",
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{
			{
				From:        "bb1sender00000000000000000000000000000000",
				ToAddresses: []string{"bb1recip000000000000000000000000000000000"},
				Balances: []*types.Balance{
					{
						Amount:         sdkmath.NewUint(10),
						TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}},
						OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}},
					},
				},
			},
		},
	}

	b.Run("Legacy_StdlibJSON", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			bz, err := json.Marshal(msg)
			if err != nil {
				b.Fatal(err)
			}
			_ = string(bz)
		}
	})

	b.Run("Optimized_TypedJSON", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			s, err := MarshalMessageForEvent(msg)
			if err != nil {
				b.Fatal(err)
			}
			_ = s
		}
	})
}

func BenchmarkEmitApprovalEvent_Direct(b *testing.B) {
	colId := sdkmath.NewUint(7)
	lastUpd := sdkmath.NewUint(1700000000000)

	b.Run("Legacy_FmtSprint", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			em := sdk.NewEventManager()
			em.EmitEvent(sdk.NewEvent(
				"approval"+fmt.Sprint(colId)+fmt.Sprint("bb1approver")+fmt.Sprint("app-1")+fmt.Sprint("trk-1")+fmt.Sprint("collection")+fmt.Sprint("overall")+fmt.Sprint("bb1addr"),
				sdk.NewAttribute(sdk.AttributeKeyModule, "tokenization"),
				sdk.NewAttribute("collectionId", fmt.Sprint(colId)),
				sdk.NewAttribute("approvalId", fmt.Sprint("app-1")),
				sdk.NewAttribute("approverAddress", fmt.Sprint("bb1approver")),
				sdk.NewAttribute("amountTrackerId", fmt.Sprint("trk-1")),
				sdk.NewAttribute("approvalLevel", fmt.Sprint("collection")),
				sdk.NewAttribute("trackerType", fmt.Sprint("overall")),
				sdk.NewAttribute("approvedAddress", fmt.Sprint("bb1addr")),
				sdk.NewAttribute("amounts", "[]"),
				sdk.NewAttribute("numTransfers", `"1"`),
				sdk.NewAttribute("lastUpdatedAt", fmt.Sprint(lastUpd)),
			))
		}
	})

	b.Run("Optimized_ZeroFmt", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			ctx := sdk.Context{}.WithEventManager(sdk.NewEventManager())
			EmitApprovalEvent(ctx, colId, "bb1approver", "app-1", "trk-1", "collection", "overall", "bb1addr", "[]", `"1"`, lastUpd)
		}
	})
}

func BenchmarkFilterApprovals_UnprioritizedAutoScannable(b *testing.B) {
	approvals := make([]*types.CollectionApproval, 8)
	for i := range approvals {
		approvals[i] = &types.CollectionApproval{
			ApprovalId: fmt.Sprintf("app-%d", i),
			Version:    sdkmath.NewUint(0),
		}
	}
	transfer := &types.Transfer{}

	var emptyPrioritized prioritizedApprovalLookup
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, err := filterApprovalsWithPrioritizedLookup(approvals, transfer, "collection", "", &emptyPrioritized)
		if err != nil || len(out) != 8 {
			b.Fatal(err)
		}
	}
}
