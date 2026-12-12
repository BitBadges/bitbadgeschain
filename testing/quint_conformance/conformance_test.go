//go:build test
// +build test

package quintconformance

import (
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/app"
	appparams "github.com/bitbadges/bitbadgeschain/app/params"
	"github.com/bitbadges/bitbadgeschain/testing/invariants"
	tokenizationkeeper "github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	tokenizationtypes "github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

const (
	baseUnixSec      = int64(1_700_000_000)
	baseUnixMs       = baseUnixSec * 1000 // maps to Quint CURR_TIME = 5
	logicalTimeStep  = int64(1_000_000)   // 1000s per discrete logical slot
	logicalCurrTime  = int64(5)
	mintNumTrackerID = "mint-num"
	mintAmtTrackerID = "mint-amt"
	wrapDenomSuffix  = "qwrap"
)

var (
	quintUsers   = []string{"alice", "bob", "carol"}
	quintTokenID = []int64{1, 2}
)

func fullRange() []*tokenizationtypes.UintRange {
	return []*tokenizationtypes.UintRange{
		{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)},
	}
}

func tokenRange(start, end uint64) []*tokenizationtypes.UintRange {
	return []*tokenizationtypes.UintRange{
		{Start: sdkmath.NewUint(start), End: sdkmath.NewUint(end)},
	}
}

// logicalRangeToUnixMsRange maps Quint's discrete inclusive interval [s, e] to
// millisecond timestamps such that:
//   - CURR_TIME = 5 maps to [baseUnixMs, baseUnixMs + 999_999] (containing exact block time baseUnixMs)
//   - Adjacent Quint ranges [a, b] and [b+1, c] map to exact adjacent Unix-ms ranges
//     (end + 1 == next.start), so Go's SortUintRangesAndMergeAdjacentAndIntersecting
//     merges identically to Quint's mergeRanges!
func logicalRangeToUnixMsRange(r RangeSnapshot) *tokenizationtypes.UintRange {
	startMs := uint64(baseUnixMs + (r.Start-logicalCurrTime)*logicalTimeStep)
	endMs := uint64(baseUnixMs + (r.End-logicalCurrTime)*logicalTimeStep + (logicalTimeStep - 1))
	return &tokenizationtypes.UintRange{
		Start: sdkmath.NewUint(startMs),
		End:   sdkmath.NewUint(endMs),
	}
}

func runAtomic(ctx sdk.Context, fn func(c sdk.Context) error) error {
	cacheCtx, write := ctx.CacheContext()
	if err := fn(cacheCtx); err != nil {
		return err
	}
	write()
	return nil
}

type conformanceHarness struct {
	bbApp        *app.App
	ctx          sdk.Context
	tokSrv       tokenizationtypes.MsgServer
	nameToAddr   map[string]sdk.AccAddress
	nameToStr    map[string]string
	wrapCollID   sdkmath.Uint
	wrapperAddr  string
	wrappedDenom string
	backedCollID sdkmath.Uint
	backedAddr   string
	burnAddr     sdk.AccAddress
}

func newConformanceHarness(t testing.TB) *conformanceHarness {
	t.Helper()

	bbApp := app.Setup(false)
	ctx := bbApp.NewContext(false).
		WithBlockTime(time.Unix(baseUnixSec, 0).UTC()).
		WithBlockHeight(10)

	nameToAddr := make(map[string]sdk.AccAddress, 4)
	nameToStr := make(map[string]string, 6)

	for i, name := range quintUsers {
		b := make([]byte, 20)
		b[0] = 0x71 // 'q'
		b[18] = 0x02
		b[19] = byte(i + 1)
		addr := sdk.AccAddress(b)
		nameToAddr[name] = addr
		nameToStr[name] = addr.String()

		acc := bbApp.AccountKeeper.NewAccountWithAddress(ctx, addr)
		bbApp.AccountKeeper.SetAccount(ctx, acc)

		// Exact 1000 ubadge per user matching composed_tokenization.qnt INIT_NATIVE_PER_USER = 1000.
		funds := sdk.NewCoins(sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(1000)))
		require.NoError(t, bbApp.BankKeeper.MintCoins(ctx, "mint", funds))
		require.NoError(t, bbApp.BankKeeper.SendCoinsFromModuleToAccount(ctx, "mint", addr, funds))
	}

	burnBytes := make([]byte, 20)
	burnBytes[0] = 0xDE
	burnBytes[1] = 0xAD
	burnBytes[19] = 0x71
	burnAddr := sdk.AccAddress(burnBytes)
	bbApp.AccountKeeper.SetAccount(ctx, bbApp.AccountKeeper.NewAccountWithAddress(ctx, burnAddr))
	nameToAddr["Burn"] = burnAddr
	nameToStr["Burn"] = burnAddr.String()

	tokSrv := tokenizationkeeper.NewMsgServerImpl(bbApp.TokenizationKeeper)
	manager := nameToStr["alice"]
	wrapperAddr := tokenizationkeeper.MustGenerateWrapperPathAddress(wrapDenomSuffix)
	nameToStr["WrapperEscrow"] = wrapperAddr

	// Collection 1: Standard + Wrapper + MaxSupplyPerId=100 + NoForcefulPostMintTransfers=true + DisablePoolCreation=true
	wrapResp, err := tokSrv.UniversalUpdateCollection(ctx, &tokenizationtypes.MsgUniversalUpdateCollection{
		Creator:                     manager,
		CollectionId:                sdkmath.ZeroUint(),
		UpdateValidTokenIds:         true,
		ValidTokenIds:               tokenRange(1, 2),
		UpdateManager:               true,
		Manager:                     manager,
		UpdateCollectionPermissions: true,
		CollectionPermissions:       &tokenizationtypes.CollectionPermissions{},
		UpdateCollectionMetadata:    true,
		CollectionMetadata:          &tokenizationtypes.CollectionMetadata{Uri: "ipfs://quint-wrap"},
		DefaultBalances: &tokenizationtypes.UserBalanceStore{
			Balances:                                  []*tokenizationtypes.Balance{},
			AutoApproveSelfInitiatedOutgoingTransfers: true,
			AutoApproveSelfInitiatedIncomingTransfers: true,
			AutoApproveAllIncomingTransfers:           true,
		},
		Invariants: &tokenizationtypes.InvariantsAddObject{
			MaxSupplyPerId:              sdkmath.NewUint(100),
			NoForcefulPostMintTransfers: true,
			DisablePoolCreation:         true,
		},
		UpdateCollectionApprovals: true,
		CollectionApprovals: []*tokenizationtypes.CollectionApproval{
			{
				ApprovalId:        "mint",
				FromListId:        tokenizationtypes.MintAddress,
				ToListId:          "All",
				InitiatedByListId: manager,
				TransferTimes:     fullRange(),
				TokenIds:          tokenRange(1, 2),
				OwnershipTimes:    fullRange(),
				ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					OverridesToIncomingApprovals:   true,
					MaxNumTransfers: &tokenizationtypes.MaxNumTransfers{
						OverallMaxNumTransfers:      sdkmath.NewUint(10),
						PerToAddressMaxNumTransfers: sdkmath.NewUint(5),
						AmountTrackerId:             mintNumTrackerID,
					},
					ApprovalAmounts: &tokenizationtypes.ApprovalAmounts{
						OverallApprovalAmount:      sdkmath.NewUint(80),
						PerToAddressApprovalAmount: sdkmath.NewUint(50),
						AmountTrackerId:            mintAmtTrackerID,
					},
				},
			},
			{
				ApprovalId:        "p2p",
				FromListId:        "AllWithoutMint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRange(),
				TokenIds:          tokenRange(1, 2),
				OwnershipTimes:    fullRange(),
			},
			{
				ApprovalId:        "wrap-1",
				FromListId:        "AllWithoutMint",
				ToListId:          wrapperAddr,
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRange(),
				TokenIds:          tokenRange(1, 1),
				OwnershipTimes:    fullRange(),
				ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{
					AllowSpecialWrapping: true,
					MustPrioritize:       true,
				},
			},
			{
				ApprovalId:        "unwrap-1",
				FromListId:        wrapperAddr,
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRange(),
				TokenIds:          tokenRange(1, 1),
				OwnershipTimes:    fullRange(),
				ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{
					AllowSpecialWrapping: true,
					MustPrioritize:       true,
				},
			},
		},
		CosmosCoinWrapperPathsToAdd: []*tokenizationtypes.CosmosCoinWrapperPathAddObject{
			{
				Denom: wrapDenomSuffix,
				Conversion: &tokenizationtypes.ConversionWithoutDenom{
					SideA: &tokenizationtypes.ConversionSideA{Amount: sdkmath.NewUint(10)},
					SideB: []*tokenizationtypes.Balance{
						{Amount: sdkmath.NewUint(1), TokenIds: tokenRange(1, 1), OwnershipTimes: fullRange()},
					},
				},
			},
		},
	})
	require.NoError(t, err, "create Collection 1 (standard + wrapper)")
	wrapCollID := wrapResp.CollectionId
	wrappedDenom := tokenizationkeeper.WrappedDenomPrefix + wrapCollID.String() + ":" + wrapDenomSuffix

	// Disable AutoApproveAllIncomingTransfers for alice, bob, carol so 3-layer incoming approval
	// checks are genuinely exercised (Burn & WrapperEscrow retain DefaultBalances=true).
	for _, u := range quintUsers {
		_, err := tokSrv.UpdateUserApprovals(ctx, &tokenizationtypes.MsgUpdateUserApprovals{
			Creator:                                         nameToStr[u],
			CollectionId:                                    wrapCollID,
			UpdateAutoApproveSelfInitiatedOutgoingTransfers: true,
			AutoApproveSelfInitiatedOutgoingTransfers:       true,
			UpdateAutoApproveSelfInitiatedIncomingTransfers: true,
			AutoApproveSelfInitiatedIncomingTransfers:       true,
			UpdateAutoApproveAllIncomingTransfers:           true,
			AutoApproveAllIncomingTransfers:                 false,
		})
		require.NoError(t, err, "configure user auto-approve flags for %s", u)
	}

	// Collection 2: Backed collection (100 ubadge <-> 1 token of ID 1)
	backedResp, err := tokSrv.UniversalUpdateCollection(ctx, &tokenizationtypes.MsgUniversalUpdateCollection{
		Creator:                     manager,
		CollectionId:                sdkmath.ZeroUint(),
		UpdateValidTokenIds:         true,
		ValidTokenIds:               tokenRange(1, 1),
		UpdateManager:               true,
		Manager:                     manager,
		UpdateCollectionPermissions: true,
		CollectionPermissions:       &tokenizationtypes.CollectionPermissions{},
		UpdateCollectionMetadata:    true,
		CollectionMetadata:          &tokenizationtypes.CollectionMetadata{Uri: "ipfs://quint-backed"},
		DefaultBalances: &tokenizationtypes.UserBalanceStore{
			Balances:                                  []*tokenizationtypes.Balance{},
			AutoApproveSelfInitiatedOutgoingTransfers: true,
			AutoApproveSelfInitiatedIncomingTransfers: true,
			AutoApproveAllIncomingTransfers:           true,
		},
		Invariants: &tokenizationtypes.InvariantsAddObject{
			CosmosCoinBackedPath: &tokenizationtypes.CosmosCoinBackedPathAddObject{
				Conversion: &tokenizationtypes.Conversion{
					SideA: &tokenizationtypes.ConversionSideAWithDenom{
						Amount: sdkmath.NewUint(100),
						Denom:  appparams.BaseCoinUnit,
					},
					SideB: []*tokenizationtypes.Balance{
						{Amount: sdkmath.NewUint(1), TokenIds: tokenRange(1, 1), OwnershipTimes: fullRange()},
					},
				},
			},
		},
	})
	require.NoError(t, err, "create Collection 2 (backed)")
	backedCollID := backedResp.CollectionId
	backedColl, found := bbApp.TokenizationKeeper.GetCollectionFromStore(ctx, backedCollID)
	require.True(t, found)
	backedAddr := backedColl.Invariants.CosmosCoinBackedPath.Address
	nameToStr["BackedEscrow"] = backedAddr

	_, err = tokSrv.UniversalUpdateCollection(ctx, &tokenizationtypes.MsgUniversalUpdateCollection{
		Creator:                   manager,
		CollectionId:              backedCollID,
		UpdateCollectionApprovals: true,
		CollectionApprovals: []*tokenizationtypes.CollectionApproval{
			{
				ApprovalId:        "unback",
				FromListId:        backedAddr,
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRange(),
				TokenIds:          tokenRange(1, 1),
				OwnershipTimes:    fullRange(),
				ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{
					AllowBackedMinting: true,
					MustPrioritize:     true,
				},
			},
			{
				ApprovalId:        "back",
				FromListId:        "AllWithoutMint",
				ToListId:          backedAddr,
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRange(),
				TokenIds:          tokenRange(1, 1),
				OwnershipTimes:    fullRange(),
				ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{
					AllowBackedMinting: true,
					MustPrioritize:     true,
				},
			},
			{
				ApprovalId:        "backed-p2p",
				FromListId:        "AllWithoutMint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRange(),
				TokenIds:          tokenRange(1, 1),
				OwnershipTimes:    fullRange(),
			},
		},
	})
	require.NoError(t, err, "configure Collection 2 approvals")

	return &conformanceHarness{
		bbApp:        bbApp,
		ctx:          ctx,
		tokSrv:       tokSrv,
		nameToAddr:   nameToAddr,
		nameToStr:    nameToStr,
		wrapCollID:   wrapCollID,
		wrapperAddr:  wrapperAddr,
		wrappedDenom: wrappedDenom,
		backedCollID: backedCollID,
		backedAddr:   backedAddr,
		burnAddr:     burnAddr,
	}
}

func (h *conformanceHarness) getTokenBalance(collID sdkmath.Uint, addr string, tokenID int64) int64 {
	balKey := tokenizationkeeper.ConstructBalanceKey(addr, collID)
	storeBal, found := h.bbApp.TokenizationKeeper.GetUserBalanceFromStore(h.ctx, balKey)
	if !found {
		return 0
	}
	return extractTokenIDAmount(storeBal.Balances, uint64(tokenID))
}

func extractTokenIDAmount(balances []*tokenizationtypes.Balance, tokenID uint64) int64 {
	tid := sdkmath.NewUint(tokenID)
	var sum int64
	for _, b := range balances {
		found, err := tokenizationtypes.SearchUintRangesForUint(tid, b.TokenIds)
		if err == nil && found {
			sum += int64(b.Amount.Uint64())
		}
	}
	return sum
}

func (h *conformanceHarness) executeStep(t testing.TB, prevState, nextState ComposedState) error {
	t.Helper()
	act := nextState.LastAction

	switch act.ActionTag {
	case "mint":
		return runAtomic(h.ctx, func(c sdk.Context) error {
			_, err := h.tokSrv.TransferTokens(c, &tokenizationtypes.MsgTransferTokens{
				Creator:      h.nameToStr[act.Initiator],
				CollectionId: h.wrapCollID,
				Transfers: []*tokenizationtypes.Transfer{{
					From:        tokenizationtypes.MintAddress,
					ToAddresses: []string{h.nameToStr[act.To]},
					Balances: []*tokenizationtypes.Balance{{
						Amount:         sdkmath.NewUint(uint64(act.Amount)),
						TokenIds:       tokenRange(uint64(act.TokenID), uint64(act.TokenID)),
						OwnershipTimes: fullRange(),
					}},
				}},
			})
			return err
		})

	case "set_outgoing_approval":
		// Build the exact desired OutgoingApprovals list from post-state (or toggled prev-state).
		owner := act.Initiator
		approvals := make([]*tokenizationtypes.UserOutgoingApproval, 0, len(quintUsers))
		for _, cp := range quintUsers {
			if cp == owner {
				continue
			}
			allow := prevState.UserOutgoing[owner][cp]
			if cp == act.To {
				allow = act.Approved
			}
			if allow {
				approvals = append(approvals, &tokenizationtypes.UserOutgoingApproval{
					ApprovalId:        "out-" + cp,
					ToListId:          h.nameToStr[cp],
					InitiatedByListId: "All",
					TransferTimes:     fullRange(),
					TokenIds:          tokenRange(1, 2),
					OwnershipTimes:    fullRange(),
				})
			}
		}
		return runAtomic(h.ctx, func(c sdk.Context) error {
			_, err := h.tokSrv.UpdateUserApprovals(c, &tokenizationtypes.MsgUpdateUserApprovals{
				Creator:                 h.nameToStr[owner],
				CollectionId:            h.wrapCollID,
				UpdateOutgoingApprovals: true,
				OutgoingApprovals:       approvals,
			})
			return err
		})

	case "set_incoming_approval":
		recip := act.Initiator
		approvals := make([]*tokenizationtypes.UserIncomingApproval, 0, len(quintUsers))
		for _, cp := range quintUsers {
			if cp == recip {
				continue
			}
			allow := prevState.UserIncoming[recip][cp]
			if cp == act.From {
				allow = act.Approved
			}
			if allow {
				approvals = append(approvals, &tokenizationtypes.UserIncomingApproval{
					ApprovalId:        "in-" + cp,
					FromListId:        h.nameToStr[cp],
					InitiatedByListId: "All",
					TransferTimes:     fullRange(),
					TokenIds:          tokenRange(1, 2),
					OwnershipTimes:    fullRange(),
				})
			}
		}
		return runAtomic(h.ctx, func(c sdk.Context) error {
			_, err := h.tokSrv.UpdateUserApprovals(c, &tokenizationtypes.MsgUpdateUserApprovals{
				Creator:                 h.nameToStr[recip],
				CollectionId:            h.wrapCollID,
				UpdateIncomingApprovals: true,
				IncomingApprovals:       approvals,
			})
			return err
		})

	case "transfer_std":
		return runAtomic(h.ctx, func(c sdk.Context) error {
			_, err := h.tokSrv.TransferTokens(c, &tokenizationtypes.MsgTransferTokens{
				Creator:      h.nameToStr[act.Initiator],
				CollectionId: h.wrapCollID,
				Transfers: []*tokenizationtypes.Transfer{{
					From:        h.nameToStr[act.From],
					ToAddresses: []string{h.nameToStr[act.To]},
					Balances: []*tokenizationtypes.Balance{{
						Amount:         sdkmath.NewUint(uint64(act.Amount)),
						TokenIds:       tokenRange(uint64(act.TokenID), uint64(act.TokenID)),
						OwnershipTimes: fullRange(),
					}},
				}},
			})
			return err
		})

	case "burn_std":
		return runAtomic(h.ctx, func(c sdk.Context) error {
			_, err := h.tokSrv.TransferTokens(c, &tokenizationtypes.MsgTransferTokens{
				Creator:      h.nameToStr[act.Initiator],
				CollectionId: h.wrapCollID,
				Transfers: []*tokenizationtypes.Transfer{{
					From:        h.nameToStr[act.From],
					ToAddresses: []string{h.burnAddr.String()},
					Balances: []*tokenizationtypes.Balance{{
						Amount:         sdkmath.NewUint(uint64(act.Amount)),
						TokenIds:       tokenRange(uint64(act.TokenID), uint64(act.TokenID)),
						OwnershipTimes: fullRange(),
					}},
				}},
			})
			return err
		})

	case "wrap":
		return runAtomic(h.ctx, func(c sdk.Context) error {
			_, err := h.tokSrv.TransferTokens(c, &tokenizationtypes.MsgTransferTokens{
				Creator:      h.nameToStr[act.Initiator],
				CollectionId: h.wrapCollID,
				Transfers: []*tokenizationtypes.Transfer{{
					From:        h.nameToStr[act.From],
					ToAddresses: []string{h.wrapperAddr},
					Balances: []*tokenizationtypes.Balance{{
						Amount:         sdkmath.NewUint(uint64(act.Amount)),
						TokenIds:       tokenRange(1, 1),
						OwnershipTimes: fullRange(),
					}},
					PrioritizedApprovals: []*tokenizationtypes.ApprovalIdentifierDetails{{
						ApprovalId:      "wrap-1",
						ApprovalLevel:   "collection",
						ApproverAddress: "",
						Version:         sdkmath.ZeroUint(),
					}},
				}},
			})
			return err
		})

	case "unwrap":
		return runAtomic(h.ctx, func(c sdk.Context) error {
			_, err := h.tokSrv.TransferTokens(c, &tokenizationtypes.MsgTransferTokens{
				Creator:      h.nameToStr[act.Initiator],
				CollectionId: h.wrapCollID,
				Transfers: []*tokenizationtypes.Transfer{{
					From:        h.wrapperAddr,
					ToAddresses: []string{h.nameToStr[act.To]},
					Balances: []*tokenizationtypes.Balance{{
						Amount:         sdkmath.NewUint(uint64(act.Amount)),
						TokenIds:       tokenRange(1, 1),
						OwnershipTimes: fullRange(),
					}},
					PrioritizedApprovals: []*tokenizationtypes.ApprovalIdentifierDetails{{
						ApprovalId:      "unwrap-1",
						ApprovalLevel:   "collection",
						ApproverAddress: "",
						Version:         sdkmath.ZeroUint(),
					}},
				}},
			})
			return err
		})

	case "unback":
		return runAtomic(h.ctx, func(c sdk.Context) error {
			_, err := h.tokSrv.TransferTokens(c, &tokenizationtypes.MsgTransferTokens{
				Creator:      h.nameToStr[act.Initiator],
				CollectionId: h.backedCollID,
				Transfers: []*tokenizationtypes.Transfer{{
					From:        h.backedAddr,
					ToAddresses: []string{h.nameToStr[act.To]},
					Balances: []*tokenizationtypes.Balance{{
						Amount:         sdkmath.NewUint(uint64(act.Amount)),
						TokenIds:       tokenRange(1, 1),
						OwnershipTimes: fullRange(),
					}},
					PrioritizedApprovals: []*tokenizationtypes.ApprovalIdentifierDetails{{
						ApprovalId:      "unback",
						ApprovalLevel:   "collection",
						ApproverAddress: "",
						Version:         sdkmath.ZeroUint(),
					}},
				}},
			})
			return err
		})

	case "back":
		return runAtomic(h.ctx, func(c sdk.Context) error {
			_, err := h.tokSrv.TransferTokens(c, &tokenizationtypes.MsgTransferTokens{
				Creator:      h.nameToStr[act.Initiator],
				CollectionId: h.backedCollID,
				Transfers: []*tokenizationtypes.Transfer{{
					From:        h.nameToStr[act.From],
					ToAddresses: []string{h.backedAddr},
					Balances: []*tokenizationtypes.Balance{{
						Amount:         sdkmath.NewUint(uint64(act.Amount)),
						TokenIds:       tokenRange(1, 1),
						OwnershipTimes: fullRange(),
					}},
					PrioritizedApprovals: []*tokenizationtypes.ApprovalIdentifierDetails{{
						ApprovalId:      "back",
						ApprovalLevel:   "collection",
						ApproverAddress: "",
						Version:         sdkmath.ZeroUint(),
					}},
				}},
			})
			return err
		})

	case "update_delete_perm":
		// Reconstruct exact candidate PermanentlyForbiddenTimes sent by actUpdateDeletePerm:
		//   expandMode (act.Approved == true)  => append [RangeStart..RangeEnd] to prevState.Perms.CanDeleteForbidden
		//   expandMode (act.Approved == false) => overwrite with [RangeStart..RangeEnd] (tests unfreeze rejection!)
		var rawRanges []*tokenizationtypes.UintRange
		if act.Approved {
			for _, r := range prevState.Perms.CanDeleteForbidden {
				rawRanges = append(rawRanges, logicalRangeToUnixMsRange(r))
			}
		}
		rawRanges = append(rawRanges, logicalRangeToUnixMsRange(RangeSnapshot{Start: act.RangeStart, End: act.RangeEnd}))
		mergedRanges := tokenizationtypes.SortUintRangesAndMergeAdjacentAndIntersecting(rawRanges)

		return runAtomic(h.ctx, func(c sdk.Context) error {
			_, err := h.tokSrv.UniversalUpdateCollection(c, &tokenizationtypes.MsgUniversalUpdateCollection{
				Creator:                     h.nameToStr[act.Initiator],
				CollectionId:                h.wrapCollID,
				UpdateCollectionPermissions: true,
				CollectionPermissions: &tokenizationtypes.CollectionPermissions{
					CanDeleteCollection: []*tokenizationtypes.ActionPermission{{
						PermanentlyForbiddenTimes: mergedRanges,
					}},
				},
			})
			return err
		})

	case "attempt_forceful_approval":
		return runAtomic(h.ctx, func(c sdk.Context) error {
			_, err := h.tokSrv.UniversalUpdateCollection(c, &tokenizationtypes.MsgUniversalUpdateCollection{
				Creator:                   h.nameToStr[act.Initiator],
				CollectionId:              h.wrapCollID,
				UpdateCollectionApprovals: true,
				CollectionApprovals: []*tokenizationtypes.CollectionApproval{{
					ApprovalId:        "evil-forceful",
					FromListId:        "AllWithoutMint",
					ToListId:          "AllWithoutMint",
					InitiatedByListId: "AllWithoutMint",
					TransferTimes:     fullRange(),
					TokenIds:          tokenRange(1, 2),
					OwnershipTimes:    fullRange(),
					ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{
						OverridesFromOutgoingApprovals: true,
					},
				}},
			})
			return err
		})

	case "delete_wrap_collection":
		return runAtomic(h.ctx, func(c sdk.Context) error {
			_, err := h.tokSrv.DeleteCollection(c, &tokenizationtypes.MsgDeleteCollection{
				Creator:      h.nameToStr[act.Initiator],
				CollectionId: h.wrapCollID,
			})
			return err
		})

	case "delete_backed_collection":
		return runAtomic(h.ctx, func(c sdk.Context) error {
			_, err := h.tokSrv.DeleteCollection(c, &tokenizationtypes.MsgDeleteCollection{
				Creator:      h.nameToStr[act.Initiator],
				CollectionId: h.backedCollID,
			})
			return err
		})

	default:
		return fmt.Errorf("unknown Quint actionTag %q", act.ActionTag)
	}
}

// assertStateEquivalence asserts exact 1-to-1 equality between the Quint formal
// state and the live Go AppKeeper state + global chain conservation invariants.
func (h *conformanceHarness) assertStateEquivalence(t testing.TB, stepIdx int, st ComposedState) {
	t.Helper()
	tag := fmt.Sprintf("step=%d (%s ok=%v)", stepIdx, st.LastAction.ActionTag, st.LastAction.Ok)

	// 1. Collection 1 existence + balances + TotalAddress + trackers + permissions
	coll1, found1 := h.bbApp.TokenizationKeeper.GetCollectionFromStore(h.ctx, h.wrapCollID)
	require.Equal(t, !st.Escrow.WrapDeleted, found1, "%s: Collection 1 existence mismatch", tag)

	if found1 {
		// Exact holder balances for every (holder, tokenId)
		holders := []string{"alice", "bob", "carol", "Burn", "WrapperEscrow"}
		for _, holder := range holders {
			for _, tid := range quintTokenID {
				want := st.Ledger.Holders[holder][tid]
				got := h.getTokenBalance(h.wrapCollID, h.nameToStr[holder], tid)
				require.Equal(t, want, got, "%s: Coll1 holder=%s tokenId=%d balance mismatch", tag, holder, tid)
			}
		}

		// Exact TotalAddress balances for every tokenId
		for _, tid := range quintTokenID {
			wantTotal := st.Ledger.Total[tid]
			gotTotal := h.getTokenBalance(h.wrapCollID, tokenizationtypes.TotalAddress, tid)
			require.Equal(t, wantTotal, gotTotal, "%s: Coll1 TotalAddress tokenId=%d mismatch", tag, tid)
		}

		// Exact Mint tracker counts & amounts (overall + per-recipient)
		overallNumTrk, foundNum := h.bbApp.TokenizationKeeper.GetApprovalTrackerFromStore(
			h.ctx, h.wrapCollID, "", "mint", mintNumTrackerID, "collection", "overall", "",
		)
		var gotOverallNum int64
		if foundNum {
			gotOverallNum = int64(overallNumTrk.NumTransfers.Uint64())
		}
		require.Equal(t, st.Tracker.MintOverallCount, gotOverallNum, "%s: mint overall NumTransfers mismatch", tag)

		overallAmtTrk, foundAmt := h.bbApp.TokenizationKeeper.GetApprovalTrackerFromStore(
			h.ctx, h.wrapCollID, "", "mint", mintAmtTrackerID, "collection", "overall", "",
		)
		for _, tid := range quintTokenID {
			var gotAmt int64
			if foundAmt {
				gotAmt = extractTokenIDAmount(overallAmtTrk.Amounts, uint64(tid))
			}
			require.Equal(t, st.Tracker.MintOverallAmount[tid], gotAmt, "%s: mint overall Amount tokenId=%d mismatch", tag, tid)
		}

		for _, u := range quintUsers {
			addrStr := h.nameToStr[u]
			uNumTrk, fUNum := h.bbApp.TokenizationKeeper.GetApprovalTrackerFromStore(
				h.ctx, h.wrapCollID, "", "mint", mintNumTrackerID, "collection", "to", addrStr,
			)
			var gotUNum int64
			if fUNum {
				gotUNum = int64(uNumTrk.NumTransfers.Uint64())
			}
			require.Equal(t, st.Tracker.MintPerToCount[u], gotUNum, "%s: mint per-to[%s] NumTransfers mismatch", tag, u)

			uAmtTrk, fUAmt := h.bbApp.TokenizationKeeper.GetApprovalTrackerFromStore(
				h.ctx, h.wrapCollID, "", "mint", mintAmtTrackerID, "collection", "to", addrStr,
			)
			for _, tid := range quintTokenID {
				var gotUAmt int64
				if fUAmt {
					gotUAmt = extractTokenIDAmount(uAmtTrk.Amounts, uint64(tid))
				}
				var wantUAmt int64
				if m := st.Tracker.MintPerToAmount[u]; m != nil {
					wantUAmt = m[tid]
				}
				require.Equal(t, wantUAmt, gotUAmt, "%s: mint per-to[%s] Amount tokenId=%d mismatch", tag, u, tid)
			}
		}

		// Exact CanDeleteCollection.PermanentlyForbiddenTimes canonical ranges
		var gotForb []*tokenizationtypes.UintRange
		if coll1.CollectionPermissions != nil && len(coll1.CollectionPermissions.CanDeleteCollection) > 0 {
			gotForb = coll1.CollectionPermissions.CanDeleteCollection[0].PermanentlyForbiddenTimes
		}
		require.Len(t, gotForb, len(st.Perms.CanDeleteForbidden), "%s: CanDeleteCollection forbidden range count mismatch", tag)
		for i, wantR := range st.Perms.CanDeleteForbidden {
			expectedGoR := logicalRangeToUnixMsRange(wantR)
			require.True(t, gotForb[i].Start.Equal(expectedGoR.Start) && gotForb[i].End.Equal(expectedGoR.End),
				"%s: CanDeleteCollection forbidden[%d] got=[%s..%s] want=[%s..%s]",
				tag, i, gotForb[i].Start, gotForb[i].End, expectedGoR.Start, expectedGoR.End)
		}

		// Global tokenization + escrow invariants for Collection 1
		invariants.AssertTokenizationSupplyConservation(t, h.bbApp, h.ctx, h.wrapCollID)
		invariants.AssertBackedAndWrapperEscrowSolvency(t, h.bbApp, h.ctx, h.wrapCollID)
	}

	// 2. Exact wrapped bank coin balances & supply
	var wantWrappedSupply int64
	for _, u := range quintUsers {
		wantWrapped := st.Escrow.WrappedBankBalances[u]
		wantWrappedSupply += wantWrapped
		gotWrapped := h.bbApp.BankKeeper.GetBalance(h.ctx, h.nameToAddr[u], h.wrappedDenom).Amount.Int64()
		require.Equal(t, wantWrapped, gotWrapped, "%s: user=%s wrapped bank balance mismatch", tag, u)
	}
	gotWrappedSupply := h.bbApp.BankKeeper.GetSupply(h.ctx, h.wrappedDenom).Amount.Int64()
	require.Equal(t, wantWrappedSupply, gotWrappedSupply, "%s: total wrapped bank supply mismatch", tag)

	// 3. Exact native ubadge balances (users + backed escrow address)
	for _, u := range quintUsers {
		wantNative := st.Escrow.NativeBank[u]
		gotNative := h.bbApp.BankKeeper.GetBalance(h.ctx, h.nameToAddr[u], appparams.BaseCoinUnit).Amount.Int64()
		require.Equal(t, wantNative, gotNative, "%s: user=%s native ubadge balance mismatch", tag, u)
	}
	backedAccAddr, err := sdk.AccAddressFromBech32(h.backedAddr)
	require.NoError(t, err)
	gotBackedEscrowBank := h.bbApp.BankKeeper.GetBalance(h.ctx, backedAccAddr, appparams.BaseCoinUnit).Amount.Int64()
	require.Equal(t, st.Escrow.BackedEscrowBank, gotBackedEscrowBank, "%s: backed escrow bank ubadge mismatch", tag)

	// 4. Collection 2 existence + backed token balances + circulating stats
	_, found2 := h.bbApp.TokenizationKeeper.GetCollectionFromStore(h.ctx, h.backedCollID)
	require.Equal(t, !st.Escrow.BackedDeleted, found2, "%s: Collection 2 existence mismatch", tag)
	if found2 {
		for _, u := range quintUsers {
			wantBacked := st.Escrow.BackedBalances[u]
			gotBacked := h.getTokenBalance(h.backedCollID, h.nameToStr[u], 1)
			require.Equal(t, wantBacked, gotBacked, "%s: Coll2 user=%s backed token balance mismatch", tag, u)
		}
		stats, _ := h.bbApp.TokenizationKeeper.GetCollectionStatsFromStore(h.ctx, h.backedCollID)
		var gotCirc int64
		if stats != nil {
			gotCirc = extractTokenIDAmount(stats.Balances, 1)
		}
		require.Equal(t, st.Escrow.BackedCirculating, gotCirc, "%s: Coll2 backedCirculating mismatch", tag)

		// Global tokenization + escrow invariants for Collection 2
		invariants.AssertTokenizationSupplyConservation(t, h.bbApp, h.ctx, h.backedCollID)
		invariants.AssertBackedAndWrapperEscrowSolvency(t, h.bbApp, h.ctx, h.backedCollID)
	}

	// 5. Global chain-wide x/bank supply conservation
	invariants.AssertBankSupplyConservation(t, h.bbApp, h.ctx)
}

func replayITFTraceFile(t *testing.T, path string) map[string]int {
	t.Helper()

	trace, states, err := LoadITFTrace(path)
	require.NoError(t, err, "load ITF trace %s", path)
	require.GreaterOrEqual(t, len(states), 2, "ITF trace must have init + >=1 transitions")

	h := newConformanceHarness(t)
	h.assertStateEquivalence(t, 0, states[0])

	counts := make(map[string]int)
	for i := 1; i < len(states); i++ {
		prev := states[i-1]
		curr := states[i]
		act := curr.LastAction

		execErr := h.executeStep(t, prev, curr)
		if act.Ok {
			require.NoError(t, execErr,
				"step %d: Quint allowed %s (init=%s from=%s to=%s tid=%d amt=%d approved=%v range=[%d..%d]) but Go rejected it",
				i, act.ActionTag, act.Initiator, act.From, act.To, act.TokenID, act.Amount, act.Approved, act.RangeStart, act.RangeEnd)
		} else {
			require.Error(t, execErr,
				"step %d: Quint rejected %s (init=%s from=%s to=%s tid=%d amt=%d approved=%v range=[%d..%d]) but Go ACCEPTED it!",
				i, act.ActionTag, act.Initiator, act.From, act.To, act.TokenID, act.Amount, act.Approved, act.RangeStart, act.RangeEnd)
		}

		h.assertStateEquivalence(t, i, curr)

		key := fmt.Sprintf("%s(ok=%v)", act.ActionTag, act.Ok)
		counts[key]++
	}

	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	t.Logf("ITF trace %s (source=%s): replayed %d transitions with 100%% Go<->Quint state equivalence",
		filepath.Base(path), trace.Meta.Source, len(states)-1)
	for _, k := range keys {
		t.Logf("  %-36s : %d", k, counts[k])
	}
	return counts
}

// TestQuintITFConformance_CommittedFixture replays the committed deterministic Quint
// ITF trace (`testdata/composed_trace.itf.json`) step-by-step against the REAL
// `app.Setup(false)` + `TokenizationKeeper` + `BankKeeper`, verifying exact outcome
// parity, exact balance/escrow/tracker/permission equivalence, and global invariants
// at every single state transition.
func TestQuintITFConformance_CommittedFixture(t *testing.T) {
	fixturePath := filepath.Join("testdata", "composed_trace.itf.json")
	counts := replayITFTraceFile(t, fixturePath)

	// Guard against accidentally committing a degenerate trace: ensure core primitives were exercised.
	require.Greater(t, counts["mint(ok=true)"], 0, "fixture must exercise succeeding mint")
	require.Greater(t, counts["transfer_std(ok=false)"], 0, "fixture must exercise rejected unauthorized/invalid transfer")
	require.Greater(t, counts["unback(ok=true)"], 0, "fixture must exercise succeeding unback")
	require.Greater(t, counts["back(ok=true)"], 0, "fixture must exercise succeeding back")
	require.Greater(t, counts["attempt_forceful_approval(ok=false)"], 0, "fixture must exercise noForcefulPostMint rejection")
	require.Greater(t, counts["update_delete_perm(ok=true)"], 0, "fixture must exercise monotonic permission freeze")
}

// TestQuintITFConformance_LiveRandomTraces invokes Quint on-the-fly when QUINT_LIVE=1
// to generate fresh random ITF traces from `composed_tokenization.qnt` and replay EVERY
// step against the real Go keeper.
func TestQuintITFConformance_LiveRandomTraces(t *testing.T) {
	if os.Getenv("QUINT_LIVE") != "1" {
		t.Log("QUINT_LIVE!=1: skipping on-the-fly random Quint trace generation (set QUINT_LIVE=1 to enable)")
		return
	}

	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)
	specPath := filepath.Join(repoRoot, "specs", "quint", "tokenization", "primitives", "composed_tokenization.qnt")

	quintBin, lookErr := exec.LookPath("quint")
	tmpDir := t.TempDir()

	for traceIdx := 0; traceIdx < 3; traceIdx++ {
		outITF := filepath.Join(tmpDir, fmt.Sprintf("live_trace_%d.itf.json", traceIdx))
		var cmd *exec.Cmd
		args := []string{
			"run", specPath,
			"--invariant=inv_composed_all",
			"--max-samples=1",
			"--max-steps=40",
			"--out-itf=" + outITF,
			"--verbosity=0",
		}
		if lookErr == nil {
			cmd = exec.Command(quintBin, args...)
		} else {
			npxArgs := append([]string{"-y", "@informalsystems/quint"}, args...)
			cmd = exec.Command("npx", npxArgs...)
		}
		cmd.Dir = repoRoot
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "quint live trace %d failed:\n%s", traceIdx, string(out))

		t.Run(fmt.Sprintf("live_trace_%d", traceIdx), func(t *testing.T) {
			replayITFTraceFile(t, outITF)
		})
	}
}
