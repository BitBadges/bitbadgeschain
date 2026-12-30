package keeper

import (
	"math"
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
)

func TestPoolWithdrawalAuth_ConsumeScopeAndSingleUse(t *testing.T) {
	ctx := sdk.Context{}
	colID := sdkmath.NewUint(7)
	full := []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.NewUint(math.MaxUint64)}}
	tok1 := []*types.UintRange{{Start: sdkmath.OneUint(), End: sdkmath.OneUint()}}

	makeAuth := func(amount uint64) *poolWithdrawalAuth {
		return &poolWithdrawalAuth{
			collectionId: colID,
			from:         "bb1pool",
			to:           "bb1user",
			initiatedBy:  "bb1user",
			remainingBalances: []*types.Balance{{
				Amount:         sdkmath.NewUint(amount),
				TokenIds:       tok1,
				OwnershipTimes: full,
			}},
		}
	}

	bal := func(amount uint64) []*types.Balance {
		return []*types.Balance{{
			Amount:         sdkmath.NewUint(amount),
			TokenIds:       tok1,
			OwnershipTimes: full,
		}}
	}

	// Nil auth fails closed.
	var nilAuth *poolWithdrawalAuth
	require.Error(t, nilAuth.consume(ctx, colID, "bb1pool", "bb1user", "bb1user", bal(1)))

	// Mismatched collectionId, from, to, initiatedBy all fail closed.
	auth := makeAuth(10)
	require.Error(t, auth.consume(ctx, sdkmath.NewUint(8), "bb1pool", "bb1user", "bb1user", bal(1)))
	require.Error(t, auth.consume(ctx, colID, "bb1otherpool", "bb1user", "bb1user", bal(1)))
	require.Error(t, auth.consume(ctx, colID, "bb1pool", "bb1attacker", "bb1user", bal(1)))
	require.Error(t, auth.consume(ctx, colID, "bb1pool", "bb1user", "bb1attacker", bal(1)))

	// Empty / zero balance fails closed.
	require.Error(t, auth.consume(ctx, colID, "bb1pool", "bb1user", "bb1user", nil))
	require.Error(t, auth.consume(ctx, colID, "bb1pool", "bb1user", "bb1user", bal(0)))

	// Over-withdrawal fails closed and leaves remainingBalances intact.
	require.Error(t, auth.consume(ctx, colID, "bb1pool", "bb1user", "bb1user", bal(11)))

	// Split consumption across two collection approvals summing to 10 succeeds.
	require.NoError(t, auth.consume(ctx, colID, "bb1pool", "bb1user", "bb1user", bal(4)))
	require.NoError(t, auth.consume(ctx, colID, "bb1pool", "bb1user", "bb1user", bal(6)))

	// Any subsequent replay / reuse fails closed.
	require.Error(t, auth.consume(ctx, colID, "bb1pool", "bb1user", "bb1user", bal(1)))
}

func TestGetDefaultBalanceStoreForCollection_DeepCopyIsolation(t *testing.T) {
	// Nil DefaultBalances returns an empty store.
	require.Equal(t, &types.UserBalanceStore{}, getDefaultBalanceStoreForCollection(&types.TokenCollection{}))

	origRange := func(s, e uint64) []*types.UintRange {
		return []*types.UintRange{{Start: sdkmath.NewUint(s), End: sdkmath.NewUint(e)}}
	}

	col := &types.TokenCollection{
		DefaultBalances: &types.UserBalanceStore{
			Balances: []*types.Balance{{
				Amount:         sdkmath.NewUint(5),
				TokenIds:       origRange(1, 10),
				OwnershipTimes: origRange(1, 100),
			}},
			AutoApproveSelfInitiatedOutgoingTransfers: true,
			AutoApproveSelfInitiatedIncomingTransfers: true,
			AutoApproveAllIncomingTransfers:           false,
			OutgoingApprovals: []*types.UserOutgoingApproval{{
				ToListId:          "All",
				InitiatedByListId: "All",
				TransferTimes:     origRange(1, 50),
				TokenIds:          origRange(1, 10),
				OwnershipTimes:    origRange(1, 100),
				ApprovalId:        "def-out",
				Version:           sdkmath.NewUint(1),
			}},
			IncomingApprovals: []*types.UserIncomingApproval{{
				FromListId:        "All",
				InitiatedByListId: "All",
				TransferTimes:     origRange(1, 50),
				TokenIds:          origRange(1, 10),
				OwnershipTimes:    origRange(1, 100),
				ApprovalId:        "def-in",
				Version:           sdkmath.NewUint(2),
			}},
			UserPermissions: &types.UserPermissions{
				CanUpdateOutgoingApprovals: []*types.UserOutgoingApprovalPermission{{
					ToListId:                  "All",
					InitiatedByListId:         "All",
					TransferTimes:             origRange(1, 10),
					TokenIds:                  origRange(1, 10),
					OwnershipTimes:            origRange(1, 10),
					ApprovalId:                "All",
					PermanentlyPermittedTimes: origRange(1, 5),
					PermanentlyForbiddenTimes: origRange(6, 10),
				}},
				CanUpdateIncomingApprovals: []*types.UserIncomingApprovalPermission{{
					FromListId:                "All",
					InitiatedByListId:         "All",
					TransferTimes:             origRange(1, 10),
					TokenIds:                  origRange(1, 10),
					OwnershipTimes:            origRange(1, 10),
					ApprovalId:                "All",
					PermanentlyPermittedTimes: origRange(1, 5),
					PermanentlyForbiddenTimes: origRange(6, 10),
				}},
				CanUpdateAutoApproveSelfInitiatedOutgoingTransfers: []*types.ActionPermission{{
					PermanentlyPermittedTimes: origRange(1, 5),
					PermanentlyForbiddenTimes: origRange(6, 10),
				}},
				CanUpdateAutoApproveSelfInitiatedIncomingTransfers: []*types.ActionPermission{{
					PermanentlyPermittedTimes: origRange(2, 6),
					PermanentlyForbiddenTimes: origRange(7, 11),
				}},
				CanUpdateAutoApproveAllIncomingTransfers: []*types.ActionPermission{{
					PermanentlyPermittedTimes: origRange(3, 7),
					PermanentlyForbiddenTimes: origRange(8, 12),
				}},
			},
		},
	}

	copied := getDefaultBalanceStoreForCollection(col)
	require.Equal(t, col.DefaultBalances, copied)

	// Mutate every field on the copy and confirm col.DefaultBalances is untouched.
	copied.AutoApproveAllIncomingTransfers = true
	copied.Balances[0].Amount = sdkmath.NewUint(999)
	copied.Balances[0].TokenIds[0].End = sdkmath.NewUint(999)
	copied.OutgoingApprovals[0].ApprovalId = "mutated-out"
	copied.OutgoingApprovals[0].TokenIds[0].End = sdkmath.NewUint(888)
	copied.IncomingApprovals[0].ApprovalId = "mutated-in"
	copied.IncomingApprovals[0].TokenIds[0].End = sdkmath.NewUint(777)
	copied.UserPermissions.CanUpdateOutgoingApprovals[0].PermanentlyPermittedTimes[0].End = sdkmath.NewUint(999)
	copied.UserPermissions.CanUpdateIncomingApprovals[0].PermanentlyForbiddenTimes[0].End = sdkmath.NewUint(999)
	copied.UserPermissions.CanUpdateAutoApproveSelfInitiatedOutgoingTransfers[0].PermanentlyPermittedTimes[0].End = sdkmath.NewUint(999)
	copied.UserPermissions.CanUpdateAutoApproveSelfInitiatedIncomingTransfers[0].PermanentlyForbiddenTimes[0].End = sdkmath.NewUint(999)
	copied.UserPermissions.CanUpdateAutoApproveAllIncomingTransfers[0].PermanentlyPermittedTimes[0].End = sdkmath.NewUint(999)

	require.False(t, col.DefaultBalances.AutoApproveAllIncomingTransfers)
	require.Equal(t, sdkmath.NewUint(5), col.DefaultBalances.Balances[0].Amount)
	require.Equal(t, sdkmath.NewUint(10), col.DefaultBalances.Balances[0].TokenIds[0].End)
	require.Equal(t, "def-out", col.DefaultBalances.OutgoingApprovals[0].ApprovalId)
	require.Equal(t, sdkmath.NewUint(10), col.DefaultBalances.OutgoingApprovals[0].TokenIds[0].End)
	require.Equal(t, "def-in", col.DefaultBalances.IncomingApprovals[0].ApprovalId)
	require.Equal(t, sdkmath.NewUint(10), col.DefaultBalances.IncomingApprovals[0].TokenIds[0].End)
	require.Equal(t, sdkmath.NewUint(5), col.DefaultBalances.UserPermissions.CanUpdateOutgoingApprovals[0].PermanentlyPermittedTimes[0].End)
	require.Equal(t, sdkmath.NewUint(10), col.DefaultBalances.UserPermissions.CanUpdateIncomingApprovals[0].PermanentlyForbiddenTimes[0].End)
	require.Equal(t, sdkmath.NewUint(5), col.DefaultBalances.UserPermissions.CanUpdateAutoApproveSelfInitiatedOutgoingTransfers[0].PermanentlyPermittedTimes[0].End)
	require.Equal(t, sdkmath.NewUint(11), col.DefaultBalances.UserPermissions.CanUpdateAutoApproveSelfInitiatedIncomingTransfers[0].PermanentlyForbiddenTimes[0].End)
	require.Equal(t, sdkmath.NewUint(7), col.DefaultBalances.UserPermissions.CanUpdateAutoApproveAllIncomingTransfers[0].PermanentlyPermittedTimes[0].End)
}
