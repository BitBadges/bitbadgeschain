package keeper

import (
	"math/big"
	"testing"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

func TestScaleCoinTransfers_NegativeAmountAndInvalidDenom(t *testing.T) {
	t.Run("negative_amount_returns_error_without_panic", func(t *testing.T) {
		base := []*types.CoinTransfer{{
			To:    "Mint",
			Coins: []*sdk.Coin{{Denom: "ubadge", Amount: sdkmath.NewInt(-5)}},
		}}
		var scaled []*types.CoinTransfer
		var err error
		require.NotPanics(t, func() {
			scaled, err = scaleCoinTransfers(base, sdkmath.NewUint(3))
		})
		require.Error(t, err)
		require.Nil(t, scaled)
		require.Contains(t, err.Error(), "must be positive")
	})

	t.Run("zero_amount_returns_error_without_panic", func(t *testing.T) {
		base := []*types.CoinTransfer{{
			To:    "Mint",
			Coins: []*sdk.Coin{{Denom: "ubadge", Amount: sdkmath.ZeroInt()}},
		}}
		var err error
		require.NotPanics(t, func() {
			_, err = scaleCoinTransfers(base, sdkmath.NewUint(2))
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "must be positive")
	})

	t.Run("invalid_denoms_return_error_without_panic", func(t *testing.T) {
		for _, denom := range []string{"x", "bad denom"} {
			base := []*types.CoinTransfer{{
				To:    "Mint",
				Coins: []*sdk.Coin{{Denom: denom, Amount: sdkmath.NewInt(10)}},
			}}
			var err error
			require.NotPanics(t, func() {
				_, err = scaleCoinTransfers(base, sdkmath.NewUint(2))
			})
			require.Error(t, err, "denom %q should fail cleanly", denom)
			require.Contains(t, err.Error(), "invalid coin denom")
		}
	})
}

func TestExecuteCoinTransfers_NegativeAmountAndInvalidDenom(t *testing.T) {
	k := Keeper{}
	ctx := sdk.Context{}
	addr := sdk.AccAddress(make([]byte, 20)).String()
	col := &types.TokenCollection{
		CollectionId:      sdkmath.NewUint(1),
		MintEscrowAddress: addr,
	}
	meta := TransferMetadata{
		InitiatedBy:   addr,
		ApprovalLevel: "collection",
	}

	t.Run("negative_amount_returns_error_without_panic", func(t *testing.T) {
		used := []CoinTransfers{}
		var err error
		require.NotPanics(t, func() {
			_, err = k.ExecuteCoinTransfers(ctx, []*types.CoinTransfer{{
				To:    addr,
				Coins: []*sdk.Coin{{Denom: "ubadge", Amount: sdkmath.NewInt(-1)}},
			}}, meta, &used, col, nil)
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "must be positive")
	})

	t.Run("invalid_denoms_return_error_without_panic", func(t *testing.T) {
		for _, denom := range []string{"x", "bad denom"} {
			used := []CoinTransfers{}
			var err error
			require.NotPanics(t, func() {
				_, err = k.ExecuteCoinTransfers(ctx, []*types.CoinTransfer{{
					To:    addr,
					Coins: []*sdk.Coin{{Denom: denom, Amount: sdkmath.NewInt(10)}},
				}}, meta, &used, col, nil)
			})
			require.Error(t, err, "denom %q should fail cleanly", denom)
			require.Contains(t, err.Error(), "invalid coin denom")
		}
	})
}

func TestFilterApprovalsToPurge_NilVersionSafe(t *testing.T) {
	ms := msgServer{}
	ctx := sdk.Context{}
	target := sdk.AccAddress(make([]byte, 20)).String()
	msg := &types.MsgPurgeApprovals{
		Creator:      target,
		PurgeExpired: true,
	}
	expiredRange := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}}

	t.Run("nil_request_version_does_not_panic", func(t *testing.T) {
		incoming := []*types.UserIncomingApproval{{
			ApprovalId:    "inc-1",
			Version:       sdkmath.NewUint(1),
			TransferTimes: expiredRange,
		}}
		outgoing := []*types.UserOutgoingApproval{{
			ApprovalId:    "out-1",
			Version:       sdkmath.NewUint(1),
			TransferTimes: expiredRange,
		}}
		reqDetails := []*types.ApprovalIdentifierDetails{
			{ApprovalId: "inc-1", ApprovalLevel: "incoming", ApproverAddress: target}, // nil Version
			{ApprovalId: "out-1", ApprovalLevel: "outgoing", ApproverAddress: target}, // nil Version
		}
		numPurged := sdkmath.NewUint(0)
		require.NotPanics(t, func() {
			gotIn := ms.filterApprovalsToPurge(ctx, incoming, reqDetails, msg, target, sdkmath.NewUint(100), &numPurged)
			require.Len(t, gotIn.([]*types.UserIncomingApproval), 1)
			gotOut := ms.filterApprovalsToPurge(ctx, outgoing, reqDetails, msg, target, sdkmath.NewUint(100), &numPurged)
			require.Len(t, gotOut.([]*types.UserOutgoingApproval), 1)
		})
		require.True(t, numPurged.IsZero())
	})

	t.Run("nil_stored_version_does_not_panic", func(t *testing.T) {
		incoming := []*types.UserIncomingApproval{{
			ApprovalId:    "inc-nil",
			TransferTimes: expiredRange, // nil Version
		}}
		outgoing := []*types.UserOutgoingApproval{{
			ApprovalId:    "out-nil",
			TransferTimes: expiredRange, // nil Version
		}}
		reqDetails := []*types.ApprovalIdentifierDetails{
			{ApprovalId: "inc-nil", ApprovalLevel: "incoming", ApproverAddress: target, Version: sdkmath.NewUint(0)},
			{ApprovalId: "out-nil", ApprovalLevel: "outgoing", ApproverAddress: target, Version: sdkmath.NewUint(0)},
		}
		numPurged := sdkmath.NewUint(0)
		require.NotPanics(t, func() {
			gotIn := ms.filterApprovalsToPurge(ctx, incoming, reqDetails, msg, target, sdkmath.NewUint(100), &numPurged)
			require.Len(t, gotIn.([]*types.UserIncomingApproval), 1)
			gotOut := ms.filterApprovalsToPurge(ctx, outgoing, reqDetails, msg, target, sdkmath.NewUint(100), &numPurged)
			require.Len(t, gotOut.([]*types.UserOutgoingApproval), 1)
		})
		require.True(t, numPurged.IsZero())
	})
}

func TestCalculateMaxWrappableAmount_256BitOverflow(t *testing.T) {
	k := Keeper{}
	ctx := sdk.Context{}

	// 2^200 * 2^100 = 2^300 > 2^256-1
	pow200 := new(big.Int).Lsh(big.NewInt(1), 200)
	pow100 := new(big.Int).Lsh(big.NewInt(1), 100)

	userBalances := []*types.Balance{{
		Amount:         sdkmath.NewUintFromBigInt(pow200),
		TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
		OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(100)}},
	}}
	path := &types.AliasPath{
		Denom: "overflowdenom",
		Conversion: &types.ConversionWithoutDenom{
			SideA: &types.ConversionSideA{Amount: sdkmath.NewUintFromBigInt(pow100)},
			SideB: []*types.Balance{{
				Amount:         sdkmath.NewUint(1),
				TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
				OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(100)}},
			}},
		},
	}

	var amount sdkmath.Uint
	var err error
	require.NotPanics(t, func() {
		amount, err = k.calculateMaxWrappableAmount(ctx, userBalances, path)
	})
	require.ErrorIs(t, err, types.ErrOverflow)
	require.True(t, amount.IsZero())
}

func TestBuildChangedCollectionApprovalJSONMap(t *testing.T) {
	unchanged := &types.CollectionApproval{
		ApprovalId: "unchanged",
		FromListId: "Mint",
		ToListId:   "All",
		Version:    sdkmath.NewUint(0),
	}
	editedOld := &types.CollectionApproval{
		ApprovalId: "edited",
		FromListId: "Mint",
		ToListId:   "All",
		Uri:        "old",
		Version:    sdkmath.NewUint(0),
	}
	editedNew := &types.CollectionApproval{
		ApprovalId: "edited",
		FromListId: "Mint",
		ToListId:   "All",
		Uri:        "new",
		Version:    sdkmath.NewUint(1),
	}
	deleted := &types.CollectionApproval{
		ApprovalId: "deleted",
		FromListId: "Mint",
		ToListId:   "All",
		Version:    sdkmath.NewUint(0),
	}
	created := &types.CollectionApproval{
		ApprovalId: "created",
		FromListId: "Mint",
		ToListId:   "All",
		Version:    sdkmath.NewUint(0),
	}

	existing := []*types.CollectionApproval{unchanged, editedOld, deleted}
	updated := []*types.CollectionApproval{unchanged, editedNew, created}

	changes := ComputeCollectionApprovalChanges(existing, updated)
	got := buildChangedCollectionApprovalJSONMap(changes, existing, updated)

	// Unchanged approval must be omitted.
	require.NotContains(t, got, "unchanged")
	require.Len(t, got, 3)

	// Created and edited use the updated approvals; deleted uses the existing approval.
	fullNew := BuildCollectionApprovalJSONMap(updated)
	fullOld := BuildCollectionApprovalJSONMap(existing)
	require.Equal(t, fullNew["created"], got["created"])
	require.Equal(t, fullNew["edited"], got["edited"])
	require.Equal(t, fullOld["deleted"], got["deleted"])

	// Empty changes returns nil without marshaling.
	require.Nil(t, buildChangedCollectionApprovalJSONMap(nil, existing, updated))
}
