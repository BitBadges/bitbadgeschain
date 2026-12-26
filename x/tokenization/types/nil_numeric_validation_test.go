package types_test

import (
	"math"
	"math/big"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

func TestMsgUniversalUpdateCollectionNilBackedPathAmount(t *testing.T) {
	creator := sdk.AccAddress("creator1------------").String()
	msg := &types.MsgUniversalUpdateCollection{
		Creator:      creator,
		CollectionId: sdkmath.ZeroUint(),
		ValidTokenIds: []*types.UintRange{
			{Start: sdkmath.OneUint(), End: sdkmath.OneUint()},
		},
		UpdateValidTokenIds: true,
		Manager:             creator,
		UpdateManager:       true,
		Invariants: &types.InvariantsAddObject{
			NoCustomOwnershipTimes: true,
			CosmosCoinBackedPath: &types.CosmosCoinBackedPathAddObject{
				Conversion: &types.Conversion{
					SideA: &types.ConversionSideAWithDenom{
						Denom: "ubadge",
						// Amount intentionally omitted (nil big.Int)
					},
					SideB: []*types.Balance{
						{
							Amount:         sdkmath.OneUint(),
							TokenIds:       []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.OneUint()}},
							OwnershipTimes: []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.NewUint(math.MaxUint64)}},
						},
					},
				},
			},
		},
	}

	require.NotPanics(t, func() {
		err := msg.ValidateBasic()
		require.Error(t, err)
	})
}

func TestValidateTransferPrecalculationOptionsNilAndBounds(t *testing.T) {
	ctx := sdk.Context{}.WithBlockTime(time.UnixMilli(1_000_000))
	alice := sdk.AccAddress("alice1--------------").String()
	bob := sdk.AccAddress("bob1----------------").String()

	baseTransfer := func(opts *types.PrecalculationOptions) *types.Transfer {
		return &types.Transfer{
			From: alice,
			ToAddresses: []string{
				bob,
			},
			Balances: []*types.Balance{
				{
					Amount:         sdkmath.OneUint(),
					TokenIds:       []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.OneUint()}},
					OwnershipTimes: []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.NewUint(100)}},
				},
			},
			PrecalculateBalancesFromApproval: &types.PrecalculateBalancesFromApprovalDetails{
				ApprovalId:            "approval-1",
				ApprovalLevel:         "collection",
				Version:               sdkmath.ZeroUint(),
				PrecalculationOptions: opts,
			},
		}
	}

	// Nil Start/End in TokenIdsOverride
	require.NotPanics(t, func() {
		err := types.ValidateTransfer(ctx, baseTransfer(&types.PrecalculationOptions{
			TokenIdsOverride: []*types.UintRange{{}},
		}), false)
		require.Error(t, err)
	})

	// Nil element in TokenIdsOverride
	require.NotPanics(t, func() {
		err := types.ValidateTransfer(ctx, baseTransfer(&types.PrecalculationOptions{
			TokenIdsOverride: []*types.UintRange{nil},
		}), false)
		require.Error(t, err)
	})

	// OverrideTimestamp exceeding MaxUint64
	overMaxUint64 := sdkmath.NewUintFromBigInt(new(big.Int).Add(new(big.Int).SetUint64(math.MaxUint64), big.NewInt(1)))
	require.NotPanics(t, func() {
		err := types.ValidateTransfer(ctx, baseTransfer(&types.PrecalculationOptions{
			OverrideTimestamp: overMaxUint64,
		}), false)
		require.Error(t, err)
	})
}

func TestIncrementBalancesNilOverrideTokenIdsAndMaxUint64Bounds(t *testing.T) {
	ctx := sdk.Context{}.WithBlockTime(time.UnixMilli(1_000))
	collection := &types.TokenCollection{
		CollectionId:  sdkmath.OneUint(),
		ValidTokenIds: []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.NewUint(10)}},
	}

	newInc := func() *types.IncrementedBalances {
		return &types.IncrementedBalances{
			StartBalances: []*types.Balance{{
				Amount:         sdkmath.OneUint(),
				TokenIds:       []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.OneUint()}},
				OwnershipTimes: []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.NewUint(10)}},
			}},
			IncrementTokenIdsBy:            sdkmath.ZeroUint(),
			IncrementOwnershipTimesBy:      sdkmath.ZeroUint(),
			DurationFromTimestamp:          sdkmath.NewUint(100),
			AllowOverrideTimestamp:         true,
			AllowOverrideWithAnyValidToken: true,
		}
	}

	// Omitted Start/End on TokenIdsOverride must return error, not panic.
	require.NotPanics(t, func() {
		_, err := types.IncrementBalances(ctx, newInc(), sdkmath.ZeroUint(), &types.PrecalculationOptions{
			TokenIdsOverride: []*types.UintRange{{}},
		}, collection)
		require.Error(t, err)
	})

	// Nil range element on TokenIdsOverride must return error, not panic.
	require.NotPanics(t, func() {
		_, err := types.IncrementBalances(ctx, newInc(), sdkmath.ZeroUint(), &types.PrecalculationOptions{
			TokenIdsOverride: []*types.UintRange{nil},
		}, collection)
		require.Error(t, err)
	})

	// OverrideTimestamp > MaxUint64 must return error.
	overMaxUint64 := sdkmath.NewUintFromBigInt(new(big.Int).Add(new(big.Int).SetUint64(math.MaxUint64), big.NewInt(1)))
	require.NotPanics(t, func() {
		_, err := types.IncrementBalances(ctx, newInc(), sdkmath.ZeroUint(), &types.PrecalculationOptions{
			OverrideTimestamp: overMaxUint64,
			TokenIdsOverride:  []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.OneUint()}},
		}, collection)
		require.Error(t, err)
	})

	// OverrideTimestamp + durationFromTimestamp - 1 overflowing MaxUint64 must return error.
	require.NotPanics(t, func() {
		_, err := types.IncrementBalances(ctx, newInc(), sdkmath.ZeroUint(), &types.PrecalculationOptions{
			OverrideTimestamp: sdkmath.NewUint(math.MaxUint64),
			TokenIdsOverride:  []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.OneUint()}},
		}, collection)
		require.Error(t, err)
	})
}
