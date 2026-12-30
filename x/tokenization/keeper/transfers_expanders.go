package keeper

import (
	"math"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"

	sdkmath "cosmossdk.io/math"
)

var (
	expanderUintOne       = sdkmath.NewUint(1)
	expanderUintMaxUint64 = sdkmath.NewUint(math.MaxUint64)
)

func newFullRangeTriplet() (transferTimes, ownershipTimes, tokenIds []*types.UintRange) {
	slab := [3]types.UintRange{
		{Start: expanderUintOne, End: expanderUintMaxUint64},
		{Start: expanderUintOne, End: expanderUintMaxUint64},
		{Start: expanderUintOne, End: expanderUintMaxUint64},
	}
	ptrs := [3]*types.UintRange{&slab[0], &slab[1], &slab[2]}
	return ptrs[0:1:1], ptrs[1:2:2], ptrs[2:3:3]
}

func AppendAllIncomingApproval(currApprovals []*types.UserIncomingApproval) []*types.UserIncomingApproval {
	transferTimes, ownershipTimes, tokenIds := newFullRangeTriplet()
	res := make([]*types.UserIncomingApproval, len(currApprovals)+1)
	res[0] = &types.UserIncomingApproval{
		FromListId:        "AllWithMint",
		InitiatedByListId: "AllWithMint",
		TransferTimes:     transferTimes,
		OwnershipTimes:    ownershipTimes,
		TokenIds:          tokenIds,
		ApprovalId:        "all-incoming",
		Version:           zeroUint,
	}
	copy(res[1:], currApprovals)
	return res
}

func AppendSelfInitiatedIncomingApproval(currApprovals []*types.UserIncomingApproval, userAddress string) []*types.UserIncomingApproval {
	transferTimes, ownershipTimes, tokenIds := newFullRangeTriplet()
	res := make([]*types.UserIncomingApproval, len(currApprovals)+1)
	res[0] = &types.UserIncomingApproval{
		FromListId:        "AllWithMint", // everyone
		InitiatedByListId: userAddress,
		TransferTimes:     transferTimes,
		OwnershipTimes:    ownershipTimes,
		TokenIds:          tokenIds,
		ApprovalId:        "self-initiated-incoming",
		Version:           zeroUint,
	}
	copy(res[1:], currApprovals)
	return res
}

// By default, we approve all transfers if from === initiatedBy
func AppendSelfInitiatedOutgoingApproval(currApprovals []*types.UserOutgoingApproval, userAddress string) []*types.UserOutgoingApproval {
	transferTimes, ownershipTimes, tokenIds := newFullRangeTriplet()
	res := make([]*types.UserOutgoingApproval, len(currApprovals)+1)
	res[0] = &types.UserOutgoingApproval{
		ToListId:          "AllWithMint", // everyone
		InitiatedByListId: userAddress,
		TransferTimes:     transferTimes,
		OwnershipTimes:    ownershipTimes,
		TokenIds:          tokenIds,
		ApprovalId:        "self-initiated-outgoing",
		Version:           zeroUint,
	}
	copy(res[1:], currApprovals)
	return res
}
