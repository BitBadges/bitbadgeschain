//go:build test
// +build test

package invariants

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	transfertypes "github.com/lfdt-ibc/ibc-go/v11/modules/apps/transfer/types"
	clienttypes "github.com/lfdt-ibc/ibc-go/v11/modules/core/02-client/types"
	channeltypes "github.com/lfdt-ibc/ibc-go/v11/modules/core/04-channel/types"
	porttypes "github.com/lfdt-ibc/ibc-go/v11/modules/core/05-port/types"
	ibcexported "github.com/lfdt-ibc/ibc-go/v11/modules/core/exported"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/app"
	appparams "github.com/bitbadges/bitbadgeschain/app/params"
	gammkeeper "github.com/bitbadges/bitbadgeschain/x/gamm/keeper"
	"github.com/bitbadges/bitbadgeschain/x/gamm/poolmodels/balancer"
	gammtypes "github.com/bitbadges/bitbadgeschain/x/gamm/types"
	ibchooks "github.com/bitbadges/bitbadgeschain/x/ibc-hooks"
	ratelimithooks "github.com/bitbadges/bitbadgeschain/x/ibc-rate-limit/hooks"
	ratelimittypes "github.com/bitbadges/bitbadgeschain/x/ibc-rate-limit/types"
	poolmanagertypes "github.com/bitbadges/bitbadgeschain/x/poolmanager/types"
	tokenizationkeeper "github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	tokenizationtypes "github.com/bitbadges/bitbadgeschain/x/tokenization/types"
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

func makeDeterministicUsers(t testing.TB, bbApp *app.App, ctx sdk.Context, count int) []sdk.AccAddress {
	t.Helper()
	users := make([]sdk.AccAddress, count)
	for i := 0; i < count; i++ {
		b := make([]byte, 20)
		b[0] = 0x55
		b[18] = 0x01
		b[19] = byte(i + 1)
		addr := sdk.AccAddress(b)
		users[i] = addr
		acc := bbApp.AccountKeeper.NewAccountWithAddress(ctx, addr)
		bbApp.AccountKeeper.SetAccount(ctx, acc)
		funds := sdk.NewCoins(
			sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(500_000_000_000)),
			sdk.NewCoin("uatom", sdkmath.NewInt(500_000_000)),
			sdk.NewCoin("uusdc", sdkmath.NewInt(500_000_000)),
		)
		require.NoError(t, bbApp.BankKeeper.MintCoins(ctx, "mint", funds))
		require.NoError(t, bbApp.BankKeeper.SendCoinsFromModuleToAccount(ctx, "mint", addr, funds))
	}
	return users
}

type tokenizationHarness struct {
	bbApp        *app.App
	ctx          sdk.Context
	tokSrv       tokenizationtypes.MsgServer
	users        []sdk.AccAddress
	burnAddr     sdk.AccAddress
	wrapCollID   sdkmath.Uint
	wrapperAddr  string
	wrappedDenom string
	backedCollID sdkmath.Uint
	backedAddr   string
}

func newTokenizationHarness(t testing.TB) *tokenizationHarness {
	t.Helper()
	bbApp := app.Setup(false)
	ctx := bbApp.NewContext(false).WithBlockTime(time.Unix(1_700_000_000, 0).UTC()).WithBlockHeight(10)
	users := makeDeterministicUsers(t, bbApp, ctx, 4)

	burnBytes := make([]byte, 20)
	burnBytes[0] = 0xDE
	burnBytes[19] = 0xAD
	burnAddr := sdk.AccAddress(burnBytes)
	bbApp.AccountKeeper.SetAccount(ctx, bbApp.AccountKeeper.NewAccountWithAddress(ctx, burnAddr))

	tokSrv := tokenizationkeeper.NewMsgServerImpl(bbApp.TokenizationKeeper)
	manager := users[0]

	const wrapSuffix = "smwrap"
	wrapperAddr := tokenizationkeeper.MustGenerateWrapperPathAddress(wrapSuffix)

	// Collection 1: Standard + Wrapper collection with MaxSupplyPerId = 5000.
	wrapResp, err := tokSrv.UniversalUpdateCollection(ctx, &tokenizationtypes.MsgUniversalUpdateCollection{
		Creator:             manager.String(),
		CollectionId:        sdkmath.ZeroUint(),
		UpdateValidTokenIds: true,
		ValidTokenIds:       tokenRange(1, 10),
		UpdateManager:       true,
		Manager:             manager.String(),
		UpdateCollectionPermissions: true,
		CollectionPermissions:       &tokenizationtypes.CollectionPermissions{},
		UpdateCollectionMetadata:    true,
		CollectionMetadata:          &tokenizationtypes.CollectionMetadata{Uri: "ipfs://sm-wrap"},
		DefaultBalances: &tokenizationtypes.UserBalanceStore{
			Balances:                                  []*tokenizationtypes.Balance{},
			AutoApproveSelfInitiatedOutgoingTransfers: true,
			AutoApproveSelfInitiatedIncomingTransfers: true,
			AutoApproveAllIncomingTransfers:           true,
		},
		Invariants: &tokenizationtypes.InvariantsAddObject{
			MaxSupplyPerId: sdkmath.NewUint(5_000),
		},
		UpdateCollectionApprovals: true,
		CollectionApprovals: []*tokenizationtypes.CollectionApproval{
			{
				ApprovalId:        "mint",
				FromListId:        tokenizationtypes.MintAddress,
				ToListId:          "All",
				InitiatedByListId: "All",
				TransferTimes:     fullRange(),
				TokenIds:          tokenRange(1, 10),
				OwnershipTimes:    fullRange(),
				ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					OverridesToIncomingApprovals:   true,
				},
			},
			{
				ApprovalId:        "p2p",
				FromListId:        "AllWithoutMint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRange(),
				TokenIds:          tokenRange(1, 10),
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
				Denom: wrapSuffix,
				Conversion: &tokenizationtypes.ConversionWithoutDenom{
					SideA: &tokenizationtypes.ConversionSideA{Amount: sdkmath.NewUint(10)},
					SideB: []*tokenizationtypes.Balance{
						{Amount: sdkmath.NewUint(1), TokenIds: tokenRange(1, 1), OwnershipTimes: fullRange()},
					},
				},
			},
		},
	})
	require.NoError(t, err)
	wrapCollID := wrapResp.CollectionId
	wrappedDenom := tokenizationkeeper.WrappedDenomPrefix + wrapCollID.String() + ":" + wrapSuffix

	// Collection 2: Backed collection (100 ubadge <-> 1 token of ID 1).
	backedResp, err := tokSrv.UniversalUpdateCollection(ctx, &tokenizationtypes.MsgUniversalUpdateCollection{
		Creator:             manager.String(),
		CollectionId:        sdkmath.ZeroUint(),
		UpdateValidTokenIds: true,
		ValidTokenIds:       tokenRange(1, 1),
		UpdateManager:       true,
		Manager:             manager.String(),
		UpdateCollectionPermissions: true,
		CollectionPermissions:       &tokenizationtypes.CollectionPermissions{},
		UpdateCollectionMetadata:    true,
		CollectionMetadata:          &tokenizationtypes.CollectionMetadata{Uri: "ipfs://sm-backed"},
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
	require.NoError(t, err)
	backedCollID := backedResp.CollectionId
	backedColl, found := bbApp.TokenizationKeeper.GetCollectionFromStore(ctx, backedCollID)
	require.True(t, found)
	backedAddr := backedColl.Invariants.CosmosCoinBackedPath.Address

	_, err = tokSrv.UniversalUpdateCollection(ctx, &tokenizationtypes.MsgUniversalUpdateCollection{
		Creator:                   manager.String(),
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
	require.NoError(t, err)

	return &tokenizationHarness{
		bbApp:        bbApp,
		ctx:          ctx,
		tokSrv:       tokSrv,
		users:        users,
		burnAddr:     burnAddr,
		wrapCollID:   wrapCollID,
		wrapperAddr:  wrapperAddr,
		wrappedDenom: wrappedDenom,
		backedCollID: backedCollID,
		backedAddr:   backedAddr,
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

// TestStateMachineTokenizationInvariants executes 240 seeded deterministic
// randomized operations across 4 users (Mint, Transfer, multi-range Transfer,
// Burn, Approval updates, PurgeApprovals, Wrap/Unwrap, Back/Unback) asserting
// AssertTokenizationSupplyConservation, AssertBackedAndWrapperEscrowSolvency,
// and AssertBankSupplyConservation after EVERY single step.
func TestStateMachineTokenizationInvariants(t *testing.T) {
	h := newTokenizationHarness(t)
	rng := rand.New(rand.NewSource(42))

	// Seed initial tokens so early transfer/wrap/burn steps succeed immediately.
	for i, u := range h.users {
		_, err := h.tokSrv.TransferTokens(h.ctx, &tokenizationtypes.MsgTransferTokens{
			Creator:      u.String(),
			CollectionId: h.wrapCollID,
			Transfers: []*tokenizationtypes.Transfer{{
				From:        tokenizationtypes.MintAddress,
				ToAddresses: []string{u.String()},
				Balances: []*tokenizationtypes.Balance{
					{Amount: sdkmath.NewUint(uint64(100 + i*25)), TokenIds: tokenRange(1, 6), OwnershipTimes: fullRange()},
				},
			}},
		})
		require.NoError(t, err)
	}

	opCounts := make(map[string]int)
	const totalSteps = 240

	for step := 0; step < totalSteps; step++ {
		uIdx := rng.Intn(len(h.users))
		vIdx := (uIdx + 1 + rng.Intn(len(h.users)-1)) % len(h.users)
		fromUser := h.users[uIdx]
		toUser := h.users[vIdx]

		switch rng.Intn(10) {
		case 0: // Mint (single or range)
			startID := uint64(1 + rng.Intn(8))
			endID := startID + uint64(rng.Intn(3))
			if endID > 10 {
				endID = 10
			}
			amt := uint64(1 + rng.Intn(40))
			if step%37 == 0 {
				amt = 6_000 // deliberately probe MaxSupplyPerId rejection
			}
			err := runAtomic(h.ctx, func(c sdk.Context) error {
				_, e := h.tokSrv.TransferTokens(c, &tokenizationtypes.MsgTransferTokens{
					Creator:      fromUser.String(),
					CollectionId: h.wrapCollID,
					Transfers: []*tokenizationtypes.Transfer{{
						From:        tokenizationtypes.MintAddress,
						ToAddresses: []string{toUser.String()},
						Balances: []*tokenizationtypes.Balance{
							{Amount: sdkmath.NewUint(amt), TokenIds: tokenRange(startID, endID), OwnershipTimes: fullRange()},
						},
					}},
				})
				return e
			})
			if err == nil {
				opCounts["mint"]++
			}

		case 1: // Single-range user transfer
			tid := uint64(1 + rng.Intn(6))
			amt := uint64(1 + rng.Intn(20))
			err := runAtomic(h.ctx, func(c sdk.Context) error {
				_, e := h.tokSrv.TransferTokens(c, &tokenizationtypes.MsgTransferTokens{
					Creator:      fromUser.String(),
					CollectionId: h.wrapCollID,
					Transfers: []*tokenizationtypes.Transfer{{
						From:        fromUser.String(),
						ToAddresses: []string{toUser.String()},
						Balances: []*tokenizationtypes.Balance{
							{Amount: sdkmath.NewUint(amt), TokenIds: tokenRange(tid, tid), OwnershipTimes: fullRange()},
						},
					}},
				})
				return e
			})
			if err == nil {
				opCounts["transfer"]++
			}

		case 2: // Multi-range transfer (disjoint token ID ranges & split/merged ownership times)
			amt := uint64(1 + rng.Intn(10))
			timeWindows := [][2]uint64{
				{1, 1_000},
				{1_001, 2_000},
				{2_001, 5_000},
				{1, 2_000},
				{5_001, 10_000},
			}
			w := timeWindows[rng.Intn(len(timeWindows))]
			err := runAtomic(h.ctx, func(c sdk.Context) error {
				_, e := h.tokSrv.TransferTokens(c, &tokenizationtypes.MsgTransferTokens{
					Creator:      fromUser.String(),
					CollectionId: h.wrapCollID,
					Transfers: []*tokenizationtypes.Transfer{{
						From:        fromUser.String(),
						ToAddresses: []string{toUser.String()},
						Balances: []*tokenizationtypes.Balance{{
							Amount: sdkmath.NewUint(amt),
							TokenIds: []*tokenizationtypes.UintRange{
								{Start: sdkmath.NewUint(2), End: sdkmath.NewUint(3)},
								{Start: sdkmath.NewUint(5), End: sdkmath.NewUint(6)},
							},
							OwnershipTimes: []*tokenizationtypes.UintRange{
								{Start: sdkmath.NewUint(w[0]), End: sdkmath.NewUint(w[1])},
							},
						}},
					}},
				})
				return e
			})
			if err == nil {
				opCounts["multi_range_transfer"]++
			}

		case 3: // Burn (transfer to burnAddr)
			tid := uint64(2 + rng.Intn(5))
			amt := uint64(1 + rng.Intn(8))
			err := runAtomic(h.ctx, func(c sdk.Context) error {
				_, e := h.tokSrv.TransferTokens(c, &tokenizationtypes.MsgTransferTokens{
					Creator:      fromUser.String(),
					CollectionId: h.wrapCollID,
					Transfers: []*tokenizationtypes.Transfer{{
						From:        fromUser.String(),
						ToAddresses: []string{h.burnAddr.String()},
						Balances: []*tokenizationtypes.Balance{
							{Amount: sdkmath.NewUint(amt), TokenIds: tokenRange(tid, tid), OwnershipTimes: fullRange()},
						},
					}},
				})
				return e
			})
			if err == nil {
				opCounts["burn"]++
			}

		case 4: // Wrap token ID 1 -> bank coin
			amt := uint64(1 + rng.Intn(15))
			err := runAtomic(h.ctx, func(c sdk.Context) error {
				_, e := h.tokSrv.TransferTokens(c, &tokenizationtypes.MsgTransferTokens{
					Creator:      fromUser.String(),
					CollectionId: h.wrapCollID,
					Transfers: []*tokenizationtypes.Transfer{{
						From:        fromUser.String(),
						ToAddresses: []string{h.wrapperAddr},
						Balances: []*tokenizationtypes.Balance{
							{Amount: sdkmath.NewUint(amt), TokenIds: tokenRange(1, 1), OwnershipTimes: fullRange()},
						},
						PrioritizedApprovals: []*tokenizationtypes.ApprovalIdentifierDetails{
							{ApprovalId: "wrap-1", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.ZeroUint()},
						},
					}},
				})
				return e
			})
			if err == nil {
				opCounts["wrap"]++
			}

		case 5: // Unwrap wrapped bank coin -> token ID 1 (optionally transfer wrapped coins first)
			bal := h.bbApp.BankKeeper.GetBalance(h.ctx, fromUser, h.wrappedDenom).Amount
			if bal.GTE(sdkmath.NewInt(10)) {
				maxTokens := bal.Quo(sdkmath.NewInt(10)).Uint64()
				amt := uint64(1 + rng.Intn(int(math.Min(float64(maxTokens), 15))))
				err := runAtomic(h.ctx, func(c sdk.Context) error {
					_, e := h.tokSrv.TransferTokens(c, &tokenizationtypes.MsgTransferTokens{
						Creator:      fromUser.String(),
						CollectionId: h.wrapCollID,
						Transfers: []*tokenizationtypes.Transfer{{
							From:        h.wrapperAddr,
							ToAddresses: []string{fromUser.String()},
							Balances: []*tokenizationtypes.Balance{
								{Amount: sdkmath.NewUint(amt), TokenIds: tokenRange(1, 1), OwnershipTimes: fullRange()},
							},
							PrioritizedApprovals: []*tokenizationtypes.ApprovalIdentifierDetails{
								{ApprovalId: "unwrap-1", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.ZeroUint()},
							},
						}},
					})
					return e
				})
				if err == nil {
					opCounts["unwrap"]++
				}
			}

		case 6: // Unback ubadge -> backed tokens
			amt := uint64(1 + rng.Intn(25))
			err := runAtomic(h.ctx, func(c sdk.Context) error {
				_, e := h.tokSrv.TransferTokens(c, &tokenizationtypes.MsgTransferTokens{
					Creator:      fromUser.String(),
					CollectionId: h.backedCollID,
					Transfers: []*tokenizationtypes.Transfer{{
						From:        h.backedAddr,
						ToAddresses: []string{fromUser.String()},
						Balances: []*tokenizationtypes.Balance{
							{Amount: sdkmath.NewUint(amt), TokenIds: tokenRange(1, 1), OwnershipTimes: fullRange()},
						},
						PrioritizedApprovals: []*tokenizationtypes.ApprovalIdentifierDetails{
							{ApprovalId: "unback", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.ZeroUint()},
						},
					}},
				})
				return e
			})
			if err == nil {
				opCounts["unback"]++
			}

		case 7: // Back backed tokens -> redeem ubadge (or p2p transfer backed tokens)
			amt := uint64(1 + rng.Intn(15))
			if rng.Intn(2) == 0 {
				err := runAtomic(h.ctx, func(c sdk.Context) error {
					_, e := h.tokSrv.TransferTokens(c, &tokenizationtypes.MsgTransferTokens{
						Creator:      fromUser.String(),
						CollectionId: h.backedCollID,
						Transfers: []*tokenizationtypes.Transfer{{
							From:        fromUser.String(),
							ToAddresses: []string{h.backedAddr},
							Balances: []*tokenizationtypes.Balance{
								{Amount: sdkmath.NewUint(amt), TokenIds: tokenRange(1, 1), OwnershipTimes: fullRange()},
							},
							PrioritizedApprovals: []*tokenizationtypes.ApprovalIdentifierDetails{
								{ApprovalId: "back", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.ZeroUint()},
							},
						}},
					})
					return e
				})
				if err == nil {
					opCounts["back"]++
				}
			} else {
				err := runAtomic(h.ctx, func(c sdk.Context) error {
					_, e := h.tokSrv.TransferTokens(c, &tokenizationtypes.MsgTransferTokens{
						Creator:      fromUser.String(),
						CollectionId: h.backedCollID,
						Transfers: []*tokenizationtypes.Transfer{{
							From:        fromUser.String(),
							ToAddresses: []string{toUser.String()},
							Balances: []*tokenizationtypes.Balance{
								{Amount: sdkmath.NewUint(amt), TokenIds: tokenRange(1, 1), OwnershipTimes: fullRange()},
							},
						}},
					})
					return e
				})
				if err == nil {
					opCounts["backed_transfer"]++
				}
			}

		case 8: // Approval update (add an expired + active outgoing approval for fromUser)
			nowMs := uint64(h.ctx.BlockTime().UnixMilli())
			expiredEnd := nowMs - 10_000
			err := runAtomic(h.ctx, func(c sdk.Context) error {
				_, e := h.tokSrv.UpdateUserApprovals(c, &tokenizationtypes.MsgUpdateUserApprovals{
					Creator:                 fromUser.String(),
					CollectionId:            h.wrapCollID,
					UpdateOutgoingApprovals: true,
					OutgoingApprovals: []*tokenizationtypes.UserOutgoingApproval{
						{
							ApprovalId:        fmt.Sprintf("exp-%d", step),
							ToListId:          toUser.String(),
							InitiatedByListId: toUser.String(),
							TransferTimes:     []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(expiredEnd)}},
							TokenIds:          tokenRange(1, 10),
							OwnershipTimes:    fullRange(),
						},
					},
				})
				return e
			})
			if err == nil {
				opCounts["approval_update"]++
			}

		case 9: // PurgeApprovals (purge expired outgoing approvals of fromUser)
			balStore, found := h.bbApp.TokenizationKeeper.GetUserBalanceFromStore(
				h.ctx, tokenizationkeeper.ConstructBalanceKey(fromUser.String(), h.wrapCollID),
			)
			if found && len(balStore.OutgoingApprovals) > 0 {
				var toPurge []*tokenizationtypes.ApprovalIdentifierDetails
				for _, a := range balStore.OutgoingApprovals {
					toPurge = append(toPurge, &tokenizationtypes.ApprovalIdentifierDetails{
						ApprovalId:      a.ApprovalId,
						ApprovalLevel:   "outgoing",
						ApproverAddress: fromUser.String(),
						Version:         a.Version,
					})
				}
				var purged sdkmath.Uint
				err := runAtomic(h.ctx, func(c sdk.Context) error {
					resp, e := h.tokSrv.PurgeApprovals(c, &tokenizationtypes.MsgPurgeApprovals{
						Creator:          fromUser.String(),
						CollectionId:     h.wrapCollID,
						PurgeExpired:     true,
						ApproverAddress:  fromUser.String(),
						ApprovalsToPurge: toPurge,
					})
					if e == nil && resp != nil {
						purged = resp.NumPurged
					}
					return e
				})
				if err == nil && purged.GT(sdkmath.ZeroUint()) {
					opCounts["purge_approvals"]++
				}
			}
		}

		// Assert all invariants after EVERY single step!
		AssertTokenizationSupplyConservation(t, h.bbApp, h.ctx, h.wrapCollID)
		AssertBackedAndWrapperEscrowSolvency(t, h.bbApp, h.ctx, h.wrapCollID)
		AssertTokenizationSupplyConservation(t, h.bbApp, h.ctx, h.backedCollID)
		AssertBackedAndWrapperEscrowSolvency(t, h.bbApp, h.ctx, h.backedCollID)
		AssertBankSupplyConservation(t, h.bbApp, h.ctx)
	}

	// Ensure every operation class actually executed cleanly (no degenerate no-op run).
	for _, op := range []string{"mint", "transfer", "multi_range_transfer", "burn", "wrap", "unwrap", "unback", "back", "approval_update", "purge_approvals"} {
		require.Greater(t, opCounts[op], 0, "state machine never succeeded operation %q (counts=%v)", op, opCounts)
	}
	t.Logf("Tokenization state machine (%d steps) succeeded op counts: %v", totalSteps, opCounts)
}

type gammHarness struct {
	bbApp   *app.App
	ctx     sdk.Context
	gammSrv gammtypes.MsgServer
	users   []sdk.AccAddress
	pool1ID uint64
	pool2ID uint64
}

func newGammHarness(t testing.TB) *gammHarness {
	t.Helper()
	bbApp := app.Setup(false)
	ctx := bbApp.NewContext(false).WithBlockTime(time.Unix(1_700_000_000, 0).UTC()).WithBlockHeight(10)
	users := makeDeterministicUsers(t, bbApp, ctx, 3)
	gammSrv := gammkeeper.NewMsgServerImpl(&bbApp.GammKeeper)

	// Pool 1: 50/50 ubadge / uatom, 0.3% swap fee
	p1ID, err := bbApp.PoolManagerKeeper.CreatePool(ctx, balancer.NewMsgCreateBalancerPool(
		users[0],
		balancer.PoolParams{
			SwapFee: sdkmath.LegacyNewDecWithPrec(3, 3),
			ExitFee: sdkmath.LegacyZeroDec(),
		},
		[]balancer.PoolAsset{
			{Weight: sdkmath.NewInt(1), Token: sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(10_000_000_000))},
			{Weight: sdkmath.NewInt(1), Token: sdk.NewCoin("uatom", sdkmath.NewInt(10_000_000))},
		},
	))
	require.NoError(t, err)

	// Pool 2: 60/40 uatom / uusdc, 0.25% swap fee
	p2ID, err := bbApp.PoolManagerKeeper.CreatePool(ctx, balancer.NewMsgCreateBalancerPool(
		users[1],
		balancer.PoolParams{
			SwapFee: sdkmath.LegacyNewDecWithPrec(25, 4),
			ExitFee: sdkmath.LegacyZeroDec(),
		},
		[]balancer.PoolAsset{
			{Weight: sdkmath.NewInt(3), Token: sdk.NewCoin("uatom", sdkmath.NewInt(12_000_000))},
			{Weight: sdkmath.NewInt(2), Token: sdk.NewCoin("uusdc", sdkmath.NewInt(8_000_000))},
		},
	))
	require.NoError(t, err)

	return &gammHarness{
		bbApp:   bbApp,
		ctx:     ctx,
		gammSrv: gammSrv,
		users:   users,
		pool1ID: p1ID,
		pool2ID: p2ID,
	}
}

// TestStateMachineGammAndPoolManagerInvariants executes 180 seeded deterministic
// randomized operations across Balancer pools (SwapExactAmountIn, SwapExactAmountOut,
// JoinPool, ExitPool, JoinSwapExternAmountIn, ExitSwapShareAmountIn, and no-free-lunch
// join->exit round-trips), asserting GAMM invariants, constant-product non-decreasing
// across swaps, and bank supply conservation after EVERY step.
func TestStateMachineGammAndPoolManagerInvariants(t *testing.T) {
	h := newGammHarness(t)
	rng := rand.New(rand.NewSource(1337))
	opCounts := make(map[string]int)
	const totalSteps = 180

	for step := 0; step < totalSteps; step++ {
		user := h.users[rng.Intn(len(h.users))]
		poolID := h.pool1ID
		denomA, denomB := appparams.BaseCoinUnit, "uatom"
		if rng.Intn(2) == 1 {
			poolID = h.pool2ID
			denomA, denomB = "uatom", "uusdc"
		}

		switch rng.Intn(7) {
		case 0: // SwapExactAmountIn (1-hop or 2-hop)
			p1Before := SnapshotBalancerPool(t, h.bbApp, h.ctx, h.pool1ID)
			p2Before := SnapshotBalancerPool(t, h.bbApp, h.ctx, h.pool2ID)

			var msg *gammtypes.MsgSwapExactAmountIn
			if rng.Intn(3) == 0 {
				// 2-hop: ubadge -> uatom -> uusdc
				amtIn := sdkmath.NewInt(int64(100_000 + rng.Intn(5_000_000)))
				msg = &gammtypes.MsgSwapExactAmountIn{
					Sender: user.String(),
					Routes: []poolmanagertypes.SwapAmountInRoute{
						{PoolId: h.pool1ID, TokenOutDenom: "uatom"},
						{PoolId: h.pool2ID, TokenOutDenom: "uusdc"},
					},
					TokenIn:           sdk.NewCoin(appparams.BaseCoinUnit, amtIn),
					TokenOutMinAmount: sdkmath.NewInt(1),
				}
			} else {
				inD, outD := denomA, denomB
				if rng.Intn(2) == 1 {
					inD, outD = denomB, denomA
				}
				amtIn := sdkmath.NewInt(int64(5_000 + rng.Intn(200_000)))
				msg = &gammtypes.MsgSwapExactAmountIn{
					Sender:            user.String(),
					Routes:            []poolmanagertypes.SwapAmountInRoute{{PoolId: poolID, TokenOutDenom: outD}},
					TokenIn:           sdk.NewCoin(inD, amtIn),
					TokenOutMinAmount: sdkmath.NewInt(1),
				}
			}

			err := runAtomic(h.ctx, func(c sdk.Context) error {
				_, e := h.gammSrv.SwapExactAmountIn(c, msg)
				return e
			})
			if err == nil {
				opCounts["swap_in"]++
				AssertConstantProductNonDecreasing(t, p1Before, SnapshotBalancerPool(t, h.bbApp, h.ctx, h.pool1ID))
				AssertConstantProductNonDecreasing(t, p2Before, SnapshotBalancerPool(t, h.bbApp, h.ctx, h.pool2ID))
			}

		case 1: // SwapExactAmountOut
			pBefore := SnapshotBalancerPool(t, h.bbApp, h.ctx, poolID)
			inD, outD := denomA, denomB
			if rng.Intn(2) == 1 {
				inD, outD = denomB, denomA
			}
			amtOut := sdkmath.NewInt(int64(1_000 + rng.Intn(50_000)))
			err := runAtomic(h.ctx, func(c sdk.Context) error {
				_, e := h.gammSrv.SwapExactAmountOut(c, &gammtypes.MsgSwapExactAmountOut{
					Sender:           user.String(),
					Routes:           []poolmanagertypes.SwapAmountOutRoute{{PoolId: poolID, TokenInDenom: inD}},
					TokenInMaxAmount: sdkmath.NewInt(50_000_000_000),
					TokenOut:         sdk.NewCoin(outD, amtOut),
				})
				return e
			})
			if err == nil {
				opCounts["swap_out"]++
				AssertConstantProductNonDecreasing(t, pBefore, SnapshotBalancerPool(t, h.bbApp, h.ctx, poolID))
			}

		case 2: // JoinPool
			pool, err := h.bbApp.GammKeeper.GetPoolAndPoke(h.ctx, poolID)
			require.NoError(t, err)
			sharesOut := pool.GetTotalShares().Quo(sdkmath.NewInt(int64(50 + rng.Intn(150))))
			if sharesOut.IsPositive() {
				err = runAtomic(h.ctx, func(c sdk.Context) error {
					_, e := h.gammSrv.JoinPool(c, &gammtypes.MsgJoinPool{
						Sender:         user.String(),
						PoolId:         poolID,
						ShareOutAmount: sharesOut,
						TokenInMaxs: sdk.NewCoins(
							sdk.NewCoin(denomA, sdkmath.NewInt(50_000_000_000)),
							sdk.NewCoin(denomB, sdkmath.NewInt(50_000_000_000)),
						),
					})
					return e
				})
				if err == nil {
					opCounts["join_pool"]++
				}
			}

		case 3: // ExitPool
			lpDenom := gammtypes.GetPoolShareDenom(poolID)
			lpBal := h.bbApp.BankKeeper.GetBalance(h.ctx, user, lpDenom).Amount
			if lpBal.GT(sdkmath.NewInt(100)) {
				exitShares := lpBal.Quo(sdkmath.NewInt(int64(4 + rng.Intn(10))))
				if exitShares.IsPositive() {
					err := runAtomic(h.ctx, func(c sdk.Context) error {
						_, e := h.gammSrv.ExitPool(c, &gammtypes.MsgExitPool{
							Sender:        user.String(),
							PoolId:        poolID,
							ShareInAmount: exitShares,
							TokenOutMins:  sdk.NewCoins(),
						})
						return e
					})
					if err == nil {
						opCounts["exit_pool"]++
					}
				}
			}

		case 4: // JoinSwapExternAmountIn
			inD := denomA
			if rng.Intn(2) == 1 {
				inD = denomB
			}
			amtIn := sdkmath.NewInt(int64(10_000 + rng.Intn(100_000)))
			err := runAtomic(h.ctx, func(c sdk.Context) error {
				_, e := h.gammSrv.JoinSwapExternAmountIn(c, &gammtypes.MsgJoinSwapExternAmountIn{
					Sender:            user.String(),
					PoolId:            poolID,
					TokenIn:           sdk.NewCoin(inD, amtIn),
					ShareOutMinAmount: sdkmath.NewInt(1),
				})
				return e
			})
			if err == nil {
				opCounts["join_swap_in"]++
			}

		case 5: // ExitSwapShareAmountIn
			lpDenom := gammtypes.GetPoolShareDenom(poolID)
			lpBal := h.bbApp.BankKeeper.GetBalance(h.ctx, user, lpDenom).Amount
			if lpBal.GT(sdkmath.NewInt(1_000)) {
				exitShares := lpBal.Quo(sdkmath.NewInt(int64(10 + rng.Intn(20))))
				outD := denomA
				if rng.Intn(2) == 1 {
					outD = denomB
				}
				if exitShares.IsPositive() {
					err := runAtomic(h.ctx, func(c sdk.Context) error {
						_, e := h.gammSrv.ExitSwapShareAmountIn(c, &gammtypes.MsgExitSwapShareAmountIn{
							Sender:            user.String(),
							PoolId:            poolID,
							TokenOutDenom:     outD,
							ShareInAmount:     exitShares,
							TokenOutMinAmount: sdkmath.NewInt(1),
						})
						return e
					})
					if err == nil {
						opCounts["exit_swap_in"]++
					}
				}
			}

		case 6: // Explicit no-free-lunch round-trip: JoinPool -> immediate ExitPool
			balABefore := h.bbApp.BankKeeper.GetBalance(h.ctx, user, denomA).Amount
			balBBefore := h.bbApp.BankKeeper.GetBalance(h.ctx, user, denomB).Amount
			pool, err := h.bbApp.GammKeeper.GetPoolAndPoke(h.ctx, poolID)
			require.NoError(t, err)
			shares := pool.GetTotalShares().Quo(sdkmath.NewInt(100))
			if shares.IsPositive() {
				err = runAtomic(h.ctx, func(c sdk.Context) error {
					if _, e := h.gammSrv.JoinPool(c, &gammtypes.MsgJoinPool{
						Sender:         user.String(),
						PoolId:         poolID,
						ShareOutAmount: shares,
						TokenInMaxs: sdk.NewCoins(
							sdk.NewCoin(denomA, sdkmath.NewInt(50_000_000_000)),
							sdk.NewCoin(denomB, sdkmath.NewInt(50_000_000_000)),
						),
					}); e != nil {
						return e
					}
					_, e := h.gammSrv.ExitPool(c, &gammtypes.MsgExitPool{
						Sender:        user.String(),
						PoolId:        poolID,
						ShareInAmount: shares,
						TokenOutMins:  sdk.NewCoins(),
					})
					return e
				})
				if err == nil {
					opCounts["no_free_lunch_roundtrip"]++
					balAAfter := h.bbApp.BankKeeper.GetBalance(h.ctx, user, denomA).Amount
					balBAfter := h.bbApp.BankKeeper.GetBalance(h.ctx, user, denomB).Amount
					require.True(t, balAAfter.LTE(balABefore),
						"free lunch on %s join->exit: before=%s, after=%s", denomA, balABefore, balAAfter)
					require.True(t, balBAfter.LTE(balBBefore),
						"free lunch on %s join->exit: before=%s, after=%s", denomB, balBBefore, balBAfter)
				}
			}
		}

		// Assert all GAMM and Bank invariants after EVERY step!
		AssertGammPoolInvariants(t, h.bbApp, h.ctx, h.pool1ID)
		AssertGammPoolInvariants(t, h.bbApp, h.ctx, h.pool2ID)
		AssertBankSupplyConservation(t, h.bbApp, h.ctx)
	}

	for _, op := range []string{"swap_in", "swap_out", "join_pool", "exit_pool", "join_swap_in", "exit_swap_in", "no_free_lunch_roundtrip"} {
		require.Greater(t, opCounts[op], 0, "GAMM state machine never succeeded %q (counts=%v)", op, opCounts)
	}
	t.Logf("GAMM state machine (%d steps) succeeded op counts: %v", totalSteps, opCounts)
}

// --- IBC Rate Limit State Machine scaffolding ---

type stubICS4Wrapper struct{ seq uint64 }

func (s stubICS4Wrapper) SendPacket(sdk.Context, string, string, clienttypes.Height, uint64, []byte) (uint64, error) {
	return s.seq, nil
}
func (stubICS4Wrapper) WriteAcknowledgement(sdk.Context, ibcexported.PacketI, ibcexported.Acknowledgement) error {
	return nil
}
func (stubICS4Wrapper) GetAppVersion(sdk.Context, string, string) (string, bool) { return "", false }

type stubIBCModule struct {
	asyncRecv bool
}

func (stubIBCModule) SetICS4Wrapper(porttypes.ICS4Wrapper) {}
func (stubIBCModule) OnChanOpenInit(sdk.Context, channeltypes.Order, []string, string, string, channeltypes.Counterparty, string) (string, error) {
	return "", nil
}
func (stubIBCModule) OnChanOpenTry(sdk.Context, channeltypes.Order, []string, string, string, channeltypes.Counterparty, string) (string, error) {
	return "", nil
}
func (stubIBCModule) OnChanOpenAck(sdk.Context, string, string, string, string) error { return nil }
func (stubIBCModule) OnChanOpenConfirm(sdk.Context, string, string) error              { return nil }
func (stubIBCModule) OnChanCloseInit(sdk.Context, string, string) error                { return nil }
func (stubIBCModule) OnChanCloseConfirm(sdk.Context, string, string) error             { return nil }
func (m stubIBCModule) OnRecvPacket(sdk.Context, string, channeltypes.Packet, sdk.AccAddress) ibcexported.Acknowledgement {
	if m.asyncRecv {
		return nil
	}
	return channeltypes.NewResultAcknowledgement([]byte{1})
}
func (stubIBCModule) OnAcknowledgementPacket(sdk.Context, string, channeltypes.Packet, []byte, sdk.AccAddress) error {
	return nil
}
func (stubIBCModule) OnTimeoutPacket(sdk.Context, string, channeltypes.Packet, sdk.AccAddress) error {
	return nil
}

type ibcRLHarness struct {
	bbApp *app.App
	ctx   sdk.Context
	hooks *ratelimithooks.RateLimitOverrideHooks
}

func newIBCRateLimitHarness(t testing.TB) *ibcRLHarness {
	t.Helper()
	bbApp := app.Setup(false)
	ctx := bbApp.NewContext(false).WithBlockTime(time.Unix(1_700_000_000, 0).UTC()).WithBlockHeight(100)

	params := ratelimittypes.DefaultParams()
	params.RateLimits = []ratelimittypes.RateLimitConfig{
		{
			ChannelId: "channel-0",
			Denom:     appparams.BaseCoinUnit,
			SupplyShiftLimits: []ratelimittypes.TimeframeLimit{
				{
					MaxAmount:         sdkmath.NewInt(1_000_000),
					TimeframeType:     ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK,
					TimeframeDuration: 20,
				},
				{
					MaxAmount:         sdkmath.NewInt(2_500_000),
					TimeframeType:     ratelimittypes.TimeframeType_TIMEFRAME_TYPE_HOUR,
					TimeframeDuration: 1,
				},
			},
			AddressLimits: []ratelimittypes.AddressLimit{
				{
					MaxTransfers:      5,
					MaxAmount:         sdkmath.NewInt(800_000),
					TimeframeType:     ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK,
					TimeframeDuration: 20,
				},
			},
			UniqueSenderLimits: []ratelimittypes.UniqueSenderLimit{
				{
					MaxUniqueSenders:  3,
					TimeframeType:     ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK,
					TimeframeDuration: 20,
				},
			},
		},
	}
	require.NoError(t, bbApp.IBCRateLimitKeeper.SetParams(ctx, params))
	hooks := ratelimithooks.NewRateLimitOverrideHooks(bbApp.IBCRateLimitKeeper)

	return &ibcRLHarness{
		bbApp: bbApp,
		ctx:   ctx,
		hooks: hooks,
	}
}

func makeICS20Packet(t testing.TB, seq uint64, srcChan, dstChan, denom, sender string, amount int64) channeltypes.Packet {
	t.Helper()
	data := transfertypes.FungibleTokenPacketData{
		Denom:    denom,
		Amount:   fmt.Sprintf("%d", amount),
		Sender:   sender,
		Receiver: "bb1receiver000000000000000000000000000000",
	}
	bz, err := json.Marshal(data)
	require.NoError(t, err)
	return channeltypes.Packet{
		Sequence:           seq,
		SourcePort:         "transfer",
		SourceChannel:      srcChan,
		DestinationPort:    "transfer",
		DestinationChannel: dstChan,
		Data:               bz,
		TimeoutHeight:      clienttypes.Height{RevisionNumber: 0, RevisionHeight: 999_999},
	}
}

// TestStateMachineIBCRateLimitInvariants executes 180 seeded deterministic
// randomized steps across SendPacket, OnRecvPacket (sync & async),
// OnAcknowledgementPacket (success, error, duplicate replay), OnTimeoutPacket
// (valid & duplicate replay), and block/time window rollovers, asserting
// AssertIBCRateLimitInvariants and zero double-refunds after EVERY step.
func TestStateMachineIBCRateLimitInvariants(t *testing.T) {
	h := newIBCRateLimitHarness(t)
	rng := rand.New(rand.NewSource(9001))

	senders := []string{
		"bb1sender00000000000000000000000000000001",
		"bb1sender00000000000000000000000000000002",
		"bb1sender00000000000000000000000000000003",
		"bb1sender00000000000000000000000000000004",
	}

	type sentRec struct {
		pkt      channeltypes.Packet
		settled  bool
		sender   string
		amount   int64
	}
	var sentPackets []*sentRec
	var asyncRecvPackets []channeltypes.Packet
	var nextSeq uint64 = 1

	syncIM := ibchooks.IBCMiddleware{App: stubIBCModule{asyncRecv: false}, ICS4Middleware: &ibchooks.ICS4Middleware{}}
	asyncIM := ibchooks.IBCMiddleware{App: stubIBCModule{asyncRecv: true}, ICS4Middleware: &ibchooks.ICS4Middleware{}}
	relayer := sdk.AccAddress([]byte("relayer0000000000001"))

	errAckBz := transfertypes.ModuleCdc.MustMarshalJSON(&channeltypes.Acknowledgement{
		Response: &channeltypes.Acknowledgement_Error{Error: "counterparty rejected"},
	})
	okAckBz := transfertypes.ModuleCdc.MustMarshalJSON(&channeltypes.Acknowledgement{
		Response: &channeltypes.Acknowledgement_Result{Result: []byte{1}},
	})

	opCounts := make(map[string]int)
	const totalSteps = 180

	for step := 0; step < totalSteps; step++ {
		sender := senders[rng.Intn(len(senders))]
		amt := int64(50_000 + rng.Intn(350_000))

		switch rng.Intn(8) {
		case 0, 1: // Outbound SendPacket
			pkt := makeICS20Packet(t, nextSeq, "channel-0", "channel-99", appparams.BaseCoinUnit, sender, amt)
			ics4 := ibchooks.NewICS4Middleware(stubICS4Wrapper{seq: nextSeq}, nil)
			seq, err := h.hooks.SendPacketOverride(ics4, h.ctx, pkt.SourcePort, pkt.SourceChannel, pkt.TimeoutHeight, pkt.TimeoutTimestamp, pkt.Data)
			if err == nil {
				require.Equal(t, nextSeq, seq)
				sentPackets = append(sentPackets, &sentRec{pkt: pkt, sender: sender, amount: amt})
				nextSeq++
				opCounts["send_ok"]++
			} else {
				opCounts["send_rejected"]++
			}

		case 2: // Inbound OnRecvPacket (returning native abadge via receiver-is-source path transfer/channel-99/abadge)
			pkt := makeICS20Packet(t, nextSeq, "channel-99", "channel-0", "transfer/channel-99/"+appparams.BaseCoinUnit, sender, amt)
			nextSeq++
			useAsync := rng.Intn(2) == 0
			im := syncIM
			if useAsync {
				im = asyncIM
			}
			ack := h.hooks.OnRecvPacketOverride(im, h.ctx, "ics20-1", pkt, relayer)
			if ack == nil {
				asyncRecvPackets = append(asyncRecvPackets, pkt)
				opCounts["recv_async_ok"]++
			} else if ack.Success() {
				opCounts["recv_sync_ok"]++
			} else {
				opCounts["recv_rejected"]++
			}

		case 3: // OnAcknowledgementPacket (success or error)
			if len(sentPackets) > 0 {
				rec := sentPackets[rng.Intn(len(sentPackets))]
				flowBefore, _ := h.bbApp.IBCRateLimitKeeper.GetChannelFlowWithTimeframe(
					h.ctx, "channel-0", appparams.BaseCoinUnit, ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, 20,
				)
				addrBefore, _ := h.bbApp.IBCRateLimitKeeper.GetAddressTransferData(
					h.ctx, rec.sender, "channel-0", appparams.BaseCoinUnit, ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, 20,
				)

				isErr := rng.Intn(2) == 0
				ackBz := okAckBz
				if isErr {
					ackBz = errAckBz
				}
				err := h.hooks.OnAcknowledgementPacketOverride(syncIM, h.ctx, "channel-0", rec.pkt, ackBz, relayer)
				require.NoError(t, err)

				if rec.settled {
					// Duplicate ack MUST NOT refund again!
					flowAfter, _ := h.bbApp.IBCRateLimitKeeper.GetChannelFlowWithTimeframe(
						h.ctx, "channel-0", appparams.BaseCoinUnit, ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, 20,
					)
					addrAfter, _ := h.bbApp.IBCRateLimitKeeper.GetAddressTransferData(
						h.ctx, rec.sender, "channel-0", appparams.BaseCoinUnit, ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, 20,
					)
					require.Equal(t, flowBefore.NetFlow, flowAfter.NetFlow, "duplicate ack mutated NetFlow!")
					require.Equal(t, addrBefore.TransferCount, addrAfter.TransferCount, "duplicate ack mutated TransferCount!")
					require.Equal(t, addrBefore.TotalAmount, addrAfter.TotalAmount, "duplicate ack mutated TotalAmount!")
					opCounts["dup_ack_noop"]++
				} else {
					rec.settled = true
					if isErr {
						opCounts["ack_error"]++
					} else {
						opCounts["ack_success"]++
					}
				}
			}

		case 4: // OnTimeoutPacket (valid or duplicate replay)
			if len(sentPackets) > 0 {
				rec := sentPackets[rng.Intn(len(sentPackets))]
				flowBefore, _ := h.bbApp.IBCRateLimitKeeper.GetChannelFlowWithTimeframe(
					h.ctx, "channel-0", appparams.BaseCoinUnit, ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, 20,
				)
				addrBefore, _ := h.bbApp.IBCRateLimitKeeper.GetAddressTransferData(
					h.ctx, rec.sender, "channel-0", appparams.BaseCoinUnit, ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, 20,
				)

				err := h.hooks.OnTimeoutPacketOverride(syncIM, h.ctx, "channel-0", rec.pkt, relayer)
				require.NoError(t, err)

				if rec.settled {
					// Duplicate timeout MUST NOT double-refund!
					flowAfter, _ := h.bbApp.IBCRateLimitKeeper.GetChannelFlowWithTimeframe(
						h.ctx, "channel-0", appparams.BaseCoinUnit, ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, 20,
					)
					addrAfter, _ := h.bbApp.IBCRateLimitKeeper.GetAddressTransferData(
						h.ctx, rec.sender, "channel-0", appparams.BaseCoinUnit, ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, 20,
					)
					require.Equal(t, flowBefore.NetFlow, flowAfter.NetFlow, "duplicate timeout mutated NetFlow!")
					require.Equal(t, addrBefore.TransferCount, addrAfter.TransferCount, "duplicate timeout mutated TransferCount!")
					require.Equal(t, addrBefore.TotalAmount, addrAfter.TotalAmount, "duplicate timeout mutated TotalAmount!")
					opCounts["dup_timeout_noop"]++
				} else {
					rec.settled = true
					opCounts["timeout_ok"]++
				}
			}

		case 5: // Async receive WriteAcknowledgementAfterHook (success or error)
			if len(asyncRecvPackets) > 0 {
				idx := rng.Intn(len(asyncRecvPackets))
				pkt := asyncRecvPackets[idx]
				var ack ibcexported.Acknowledgement
				if rng.Intn(2) == 0 {
					ack = channeltypes.NewResultAcknowledgement([]byte{1})
				} else {
					ack = channeltypes.NewErrorAcknowledgement(fmt.Errorf("async wasm callback failed"))
				}
				h.hooks.WriteAcknowledgementAfterHook(h.ctx, pkt, ack, nil)
				opCounts["async_write_ack"]++
			}

		case 6, 7: // Advance block height and/or block time (causing window rollovers!)
			dHeight := int64(1 + rng.Intn(25))
			dSec := int64(60 + rng.Intn(4_000))
			h.ctx = h.ctx.
				WithBlockHeight(h.ctx.BlockHeight() + dHeight).
				WithBlockTime(h.ctx.BlockTime().Add(time.Duration(dSec) * time.Second))
			opCounts["advance_clock"]++
		}

		// Assert all IBC rate limit invariants after EVERY single step!
		AssertIBCRateLimitInvariants(t, h.bbApp, h.ctx)
	}

	for _, op := range []string{"send_ok", "recv_sync_ok", "ack_success", "ack_error", "timeout_ok", "dup_ack_noop", "dup_timeout_noop", "advance_clock"} {
		require.Greater(t, opCounts[op], 0, "IBC rate limit state machine never hit %q (counts=%v)", op, opCounts)
	}
	t.Logf("IBC rate limit state machine (%d steps) op counts: %v", totalSteps, opCounts)
}

// =============================================================================
// REAL GO NATIVE FUZZ TARGETS
// =============================================================================

// FuzzTokenizationTransfers fuzzes real x/tokenization keeper operations (Mint,
// single & multi-range Transfer, Wrap, Unwrap, Unback, Back) driven by fuzz
// bytecode, asserting full supply conservation, escrow solvency, and bank
// supply conservation after every action.
func FuzzTokenizationTransfers(f *testing.F) {
	// Rich deterministic seed corpus covering every operation path & edge case.
	f.Add([]byte{0, 0, 1, 1, 3, 25, 4, 1, 0, 1, 1, 10, 5, 1, 0, 1, 1, 5, 6, 2, 0, 1, 1, 20, 7, 2, 0, 1, 1, 10})
	f.Add([]byte{0, 0, 2, 1, 5, 100, 1, 2, 3, 1, 5, 40, 2, 3, 1, 2, 4, 15, 3, 1, 0, 2, 2, 10})
	f.Add([]byte{6, 0, 1, 1, 1, 50, 7, 0, 1, 1, 1, 50, 0, 0, 1, 1, 10, 255})
	f.Add([]byte{4, 0, 1, 1, 1, 200, 5, 0, 1, 1, 1, 200, 2, 0, 1, 1, 1, 0})

	h := newTokenizationHarness(f)
	// Seed base balance so transfers/wraps immediately have liquidity.
	_, err := h.tokSrv.TransferTokens(h.ctx, &tokenizationtypes.MsgTransferTokens{
		Creator:      h.users[0].String(),
		CollectionId: h.wrapCollID,
		Transfers: []*tokenizationtypes.Transfer{{
			From:        tokenizationtypes.MintAddress,
			ToAddresses: []string{h.users[0].String(), h.users[1].String()},
			Balances: []*tokenizationtypes.Balance{
				{Amount: sdkmath.NewUint(200), TokenIds: tokenRange(1, 5), OwnershipTimes: fullRange()},
			},
		}},
	})
	require.NoError(f, err)

	f.Fuzz(func(t *testing.T, ops []byte) {
		if len(ops) > 120 {
			ops = ops[:120]
		}
		ctx, _ := h.ctx.CacheContext()

		for i := 0; i+5 < len(ops); i += 6 {
			op := ops[i] % 8
			fromUser := h.users[int(ops[i+1])%len(h.users)]
			toUser := h.users[int(ops[i+2])%len(h.users)]
			startID := uint64(1 + int(ops[i+3])%10)
			endID := startID + uint64(int(ops[i+4])%3)
			if endID > 10 {
				endID = 10
			}
			amt := uint64(1 + int(ops[i+5])%60)

			_ = runAtomic(ctx, func(c sdk.Context) error {
				switch op {
				case 0: // Mint
					_, e := h.tokSrv.TransferTokens(c, &tokenizationtypes.MsgTransferTokens{
						Creator:      fromUser.String(),
						CollectionId: h.wrapCollID,
						Transfers: []*tokenizationtypes.Transfer{{
							From:        tokenizationtypes.MintAddress,
							ToAddresses: []string{toUser.String()},
							Balances:    []*tokenizationtypes.Balance{{Amount: sdkmath.NewUint(amt), TokenIds: tokenRange(startID, endID), OwnershipTimes: fullRange()}},
						}},
					})
					return e
				case 1: // Single-range transfer
					_, e := h.tokSrv.TransferTokens(c, &tokenizationtypes.MsgTransferTokens{
						Creator:      fromUser.String(),
						CollectionId: h.wrapCollID,
						Transfers: []*tokenizationtypes.Transfer{{
							From:        fromUser.String(),
							ToAddresses: []string{toUser.String()},
							Balances:    []*tokenizationtypes.Balance{{Amount: sdkmath.NewUint(amt), TokenIds: tokenRange(startID, endID), OwnershipTimes: fullRange()}},
						}},
					})
					return e
				case 2: // Multi-range split-time transfer
					tStart := uint64(1 + int(ops[i+3])*10)
					tEnd := tStart + uint64(100+int(ops[i+4])*50)
					_, e := h.tokSrv.TransferTokens(c, &tokenizationtypes.MsgTransferTokens{
						Creator:      fromUser.String(),
						CollectionId: h.wrapCollID,
						Transfers: []*tokenizationtypes.Transfer{{
							From:        fromUser.String(),
							ToAddresses: []string{toUser.String()},
							Balances: []*tokenizationtypes.Balance{{
								Amount:         sdkmath.NewUint(amt),
								TokenIds:       tokenRange(startID, endID),
								OwnershipTimes: []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(tStart), End: sdkmath.NewUint(tEnd)}},
							}},
						}},
					})
					return e
				case 3: // Burn to burnAddr
					_, e := h.tokSrv.TransferTokens(c, &tokenizationtypes.MsgTransferTokens{
						Creator:      fromUser.String(),
						CollectionId: h.wrapCollID,
						Transfers: []*tokenizationtypes.Transfer{{
							From:        fromUser.String(),
							ToAddresses: []string{h.burnAddr.String()},
							Balances:    []*tokenizationtypes.Balance{{Amount: sdkmath.NewUint(amt), TokenIds: tokenRange(startID, startID), OwnershipTimes: fullRange()}},
						}},
					})
					return e
				case 4: // Wrap ID 1
					_, e := h.tokSrv.TransferTokens(c, &tokenizationtypes.MsgTransferTokens{
						Creator:      fromUser.String(),
						CollectionId: h.wrapCollID,
						Transfers: []*tokenizationtypes.Transfer{{
							From:        fromUser.String(),
							ToAddresses: []string{h.wrapperAddr},
							Balances:    []*tokenizationtypes.Balance{{Amount: sdkmath.NewUint(amt), TokenIds: tokenRange(1, 1), OwnershipTimes: fullRange()}},
							PrioritizedApprovals: []*tokenizationtypes.ApprovalIdentifierDetails{
								{ApprovalId: "wrap-1", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.ZeroUint()},
							},
						}},
					})
					return e
				case 5: // Unwrap ID 1
					_, e := h.tokSrv.TransferTokens(c, &tokenizationtypes.MsgTransferTokens{
						Creator:      fromUser.String(),
						CollectionId: h.wrapCollID,
						Transfers: []*tokenizationtypes.Transfer{{
							From:        h.wrapperAddr,
							ToAddresses: []string{fromUser.String()},
							Balances:    []*tokenizationtypes.Balance{{Amount: sdkmath.NewUint(amt), TokenIds: tokenRange(1, 1), OwnershipTimes: fullRange()}},
							PrioritizedApprovals: []*tokenizationtypes.ApprovalIdentifierDetails{
								{ApprovalId: "unwrap-1", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.ZeroUint()},
							},
						}},
					})
					return e
				case 6: // Unback ubadge -> backed token
					_, e := h.tokSrv.TransferTokens(c, &tokenizationtypes.MsgTransferTokens{
						Creator:      fromUser.String(),
						CollectionId: h.backedCollID,
						Transfers: []*tokenizationtypes.Transfer{{
							From:        h.backedAddr,
							ToAddresses: []string{fromUser.String()},
							Balances:    []*tokenizationtypes.Balance{{Amount: sdkmath.NewUint(amt), TokenIds: tokenRange(1, 1), OwnershipTimes: fullRange()}},
							PrioritizedApprovals: []*tokenizationtypes.ApprovalIdentifierDetails{
								{ApprovalId: "unback", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.ZeroUint()},
							},
						}},
					})
					return e
				default: // Back backed token -> redeem ubadge
					_, e := h.tokSrv.TransferTokens(c, &tokenizationtypes.MsgTransferTokens{
						Creator:      fromUser.String(),
						CollectionId: h.backedCollID,
						Transfers: []*tokenizationtypes.Transfer{{
							From:        fromUser.String(),
							ToAddresses: []string{h.backedAddr},
							Balances:    []*tokenizationtypes.Balance{{Amount: sdkmath.NewUint(amt), TokenIds: tokenRange(1, 1), OwnershipTimes: fullRange()}},
							PrioritizedApprovals: []*tokenizationtypes.ApprovalIdentifierDetails{
								{ApprovalId: "back", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.ZeroUint()},
							},
						}},
					})
					return e
				}
			})
		}

		AssertTokenizationSupplyConservation(t, h.bbApp, ctx, h.wrapCollID)
		AssertBackedAndWrapperEscrowSolvency(t, h.bbApp, ctx, h.wrapCollID)
		AssertTokenizationSupplyConservation(t, h.bbApp, ctx, h.backedCollID)
		AssertBackedAndWrapperEscrowSolvency(t, h.bbApp, ctx, h.backedCollID)
		AssertBankSupplyConservation(t, h.bbApp, ctx)
	})
}

// FuzzGammSwaps fuzzes real x/gamm Balancer pool swaps, joins, and exits
// asserting pool account invariants, LP share supply parity, constant-product
// non-decreasing on swaps, and x/bank supply conservation.
func FuzzGammSwaps(f *testing.F) {
	f.Add(uint8(0), uint8(0), uint8(0), uint32(50_000), uint8(1), uint32(10_000))
	f.Add(uint8(1), uint8(1), uint8(1), uint32(25_000), uint8(2), uint32(15_000))
	f.Add(uint8(2), uint8(2), uint8(0), uint32(100_000), uint8(3), uint32(5_000))
	f.Add(uint8(4), uint8(0), uint8(1), uint32(1_000_000), uint8(5), uint32(20_000))
	f.Add(uint8(0), uint8(1), uint8(2), uint32(1), uint8(0), uint32(999_999))

	h := newGammHarness(f)

	f.Fuzz(func(t *testing.T, op1, userIdx, dir uint8, amt1 uint32, op2 uint8, amt2 uint32) {
		ctx, _ := h.ctx.CacheContext()
		user := h.users[int(userIdx)%len(h.users)]

		execOp := func(op uint8, rawAmt uint32) {
			amt := int64(rawAmt%2_000_000) + 1
			poolID := h.pool1ID
			inD, outD := appparams.BaseCoinUnit, "uatom"
			if dir%2 == 1 {
				poolID = h.pool2ID
				inD, outD = "uatom", "uusdc"
			}
			if (dir/2)%2 == 1 {
				inD, outD = outD, inD
			}

			switch op % 5 {
			case 0: // SwapExactAmountIn
				pBefore := SnapshotBalancerPool(t, h.bbApp, ctx, poolID)
				err := runAtomic(ctx, func(c sdk.Context) error {
					_, e := h.gammSrv.SwapExactAmountIn(c, &gammtypes.MsgSwapExactAmountIn{
						Sender:            user.String(),
						Routes:            []poolmanagertypes.SwapAmountInRoute{{PoolId: poolID, TokenOutDenom: outD}},
						TokenIn:           sdk.NewCoin(inD, sdkmath.NewInt(amt)),
						TokenOutMinAmount: sdkmath.NewInt(1),
					})
					return e
				})
				if err == nil {
					AssertConstantProductNonDecreasing(t, pBefore, SnapshotBalancerPool(t, h.bbApp, ctx, poolID))
				}

			case 1: // SwapExactAmountOut
				pBefore := SnapshotBalancerPool(t, h.bbApp, ctx, poolID)
				outAmt := amt%100_000 + 1
				err := runAtomic(ctx, func(c sdk.Context) error {
					_, e := h.gammSrv.SwapExactAmountOut(c, &gammtypes.MsgSwapExactAmountOut{
						Sender:           user.String(),
						Routes:           []poolmanagertypes.SwapAmountOutRoute{{PoolId: poolID, TokenInDenom: inD}},
						TokenInMaxAmount: sdkmath.NewInt(50_000_000_000),
						TokenOut:         sdk.NewCoin(outD, sdkmath.NewInt(outAmt)),
					})
					return e
				})
				if err == nil {
					AssertConstantProductNonDecreasing(t, pBefore, SnapshotBalancerPool(t, h.bbApp, ctx, poolID))
				}

			case 2: // JoinSwapExternAmountIn
				_ = runAtomic(ctx, func(c sdk.Context) error {
					_, e := h.gammSrv.JoinSwapExternAmountIn(c, &gammtypes.MsgJoinSwapExternAmountIn{
						Sender:            user.String(),
						PoolId:            poolID,
						TokenIn:           sdk.NewCoin(inD, sdkmath.NewInt(amt)),
						ShareOutMinAmount: sdkmath.NewInt(1),
					})
					return e
				})

			case 3: // JoinPool
				pool, err := h.bbApp.GammKeeper.GetPoolAndPoke(ctx, poolID)
				require.NoError(t, err)
				div := int64(20 + (amt % 500))
				shares := pool.GetTotalShares().Quo(sdkmath.NewInt(div))
				if shares.IsPositive() {
					_ = runAtomic(ctx, func(c sdk.Context) error {
						_, e := h.gammSrv.JoinPool(c, &gammtypes.MsgJoinPool{
							Sender:         user.String(),
							PoolId:         poolID,
							ShareOutAmount: shares,
							TokenInMaxs: sdk.NewCoins(
								sdk.NewCoin(inD, sdkmath.NewInt(50_000_000_000)),
								sdk.NewCoin(outD, sdkmath.NewInt(50_000_000_000)),
							),
						})
						return e
					})
				}

			case 4: // ExitPool
				lpDenom := gammtypes.GetPoolShareDenom(poolID)
				lpBal := h.bbApp.BankKeeper.GetBalance(ctx, user, lpDenom).Amount
				if lpBal.GT(sdkmath.NewInt(10)) {
					div := int64(2 + (amt % 20))
					exitShares := lpBal.Quo(sdkmath.NewInt(div))
					if exitShares.IsPositive() {
						_ = runAtomic(ctx, func(c sdk.Context) error {
							_, e := h.gammSrv.ExitPool(c, &gammtypes.MsgExitPool{
								Sender:        user.String(),
								PoolId:        poolID,
								ShareInAmount: exitShares,
								TokenOutMins:  sdk.NewCoins(),
							})
							return e
						})
					}
				}
			}
		}

		execOp(op1, amt1)
		execOp(op2, amt2)

		AssertGammPoolInvariants(t, h.bbApp, ctx, h.pool1ID)
		AssertGammPoolInvariants(t, h.bbApp, ctx, h.pool2ID)
		AssertBankSupplyConservation(t, h.bbApp, ctx)
	})
}

// FuzzIBCRateLimitFlows fuzzes real x/ibc-rate-limit middleware hook flows
// (SendPacketOverride, OnRecvPacketOverride, OnAcknowledgementPacketOverride
// including error & duplicate replays, OnTimeoutPacketOverride, and window
// rollovers), asserting AssertIBCRateLimitInvariants and no underflow/double-refund.
func FuzzIBCRateLimitFlows(f *testing.F) {
	f.Add([]byte{0, 0, 50, 2, 0, 0, 2, 0, 0, 5, 25, 0, 0, 1, 80, 3, 1, 0, 4, 1, 0})
	f.Add([]byte{1, 1, 100, 1, 2, 100, 1, 3, 100, 1, 0, 100, 5, 5, 10})
	f.Add([]byte{0, 2, 200, 0, 2, 200, 0, 2, 200, 4, 0, 0, 4, 0, 0})

	h := newIBCRateLimitHarness(f)
	senders := []string{
		"bb1fuzzsender0000000000000000000000000001",
		"bb1fuzzsender0000000000000000000000000002",
		"bb1fuzzsender0000000000000000000000000003",
		"bb1fuzzsender0000000000000000000000000004",
	}
	syncIM := ibchooks.IBCMiddleware{App: stubIBCModule{asyncRecv: false}, ICS4Middleware: &ibchooks.ICS4Middleware{}}
	relayer := sdk.AccAddress([]byte("fuzzrelayer000000001"))
	errAckBz := transfertypes.ModuleCdc.MustMarshalJSON(&channeltypes.Acknowledgement{
		Response: &channeltypes.Acknowledgement_Error{Error: "err"},
	})
	okAckBz := transfertypes.ModuleCdc.MustMarshalJSON(&channeltypes.Acknowledgement{
		Response: &channeltypes.Acknowledgement_Result{Result: []byte{1}},
	})

	f.Fuzz(func(t *testing.T, script []byte) {
		if len(script) > 90 {
			script = script[:90]
		}
		ctx, _ := h.ctx.CacheContext()

		var sent []channeltypes.Packet
		var settled []bool
		var seq uint64 = 1

		for i := 0; i+2 < len(script); i += 3 {
			op := script[i] % 6
			sender := senders[int(script[i+1])%len(senders)]
			amt := int64(1+int(script[i+2])) * 10_000

			switch op {
			case 0: // Outbound SendPacket
				pkt := makeICS20Packet(t, seq, "channel-0", "channel-99", appparams.BaseCoinUnit, sender, amt)
				ics4 := ibchooks.NewICS4Middleware(stubICS4Wrapper{seq: seq}, nil)
				if _, err := h.hooks.SendPacketOverride(ics4, ctx, pkt.SourcePort, pkt.SourceChannel, pkt.TimeoutHeight, pkt.TimeoutTimestamp, pkt.Data); err == nil {
					sent = append(sent, pkt)
					settled = append(settled, false)
					seq++
				}
			case 1: // Inbound OnRecvPacket
				pkt := makeICS20Packet(t, seq, "channel-99", "channel-0", "transfer/channel-99/"+appparams.BaseCoinUnit, sender, amt)
				seq++
				_ = h.hooks.OnRecvPacketOverride(syncIM, ctx, "ics20-1", pkt, relayer)
			case 2: // Error Ack (including duplicate replays)
				if len(sent) > 0 {
					idx := int(script[i+1]) % len(sent)
					flowBefore, _ := h.bbApp.IBCRateLimitKeeper.GetChannelFlowWithTimeframe(
						ctx, "channel-0", appparams.BaseCoinUnit, ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, 20,
					)
					require.NoError(t, h.hooks.OnAcknowledgementPacketOverride(syncIM, ctx, "channel-0", sent[idx], errAckBz, relayer))
					if settled[idx] {
						flowAfter, _ := h.bbApp.IBCRateLimitKeeper.GetChannelFlowWithTimeframe(
							ctx, "channel-0", appparams.BaseCoinUnit, ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, 20,
						)
						require.Equal(t, flowBefore.NetFlow, flowAfter.NetFlow, "duplicate error ack double-refunded NetFlow")
					}
					settled[idx] = true
				}
			case 3: // Success Ack
				if len(sent) > 0 {
					idx := int(script[i+1]) % len(sent)
					require.NoError(t, h.hooks.OnAcknowledgementPacketOverride(syncIM, ctx, "channel-0", sent[idx], okAckBz, relayer))
					settled[idx] = true
				}
			case 4: // Timeout (including duplicate replays)
				if len(sent) > 0 {
					idx := int(script[i+1]) % len(sent)
					flowBefore, _ := h.bbApp.IBCRateLimitKeeper.GetChannelFlowWithTimeframe(
						ctx, "channel-0", appparams.BaseCoinUnit, ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, 20,
					)
					require.NoError(t, h.hooks.OnTimeoutPacketOverride(syncIM, ctx, "channel-0", sent[idx], relayer))
					if settled[idx] {
						flowAfter, _ := h.bbApp.IBCRateLimitKeeper.GetChannelFlowWithTimeframe(
							ctx, "channel-0", appparams.BaseCoinUnit, ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK, 20,
						)
						require.Equal(t, flowBefore.NetFlow, flowAfter.NetFlow, "duplicate timeout double-refunded NetFlow")
					}
					settled[idx] = true
				}
			case 5: // Advance block height and time
				dH := int64(1 + int(script[i+1])%30)
				dS := int64(1 + int(script[i+2])*20)
				ctx = ctx.WithBlockHeight(ctx.BlockHeight() + dH).WithBlockTime(ctx.BlockTime().Add(time.Duration(dS) * time.Second))
			}

			AssertIBCRateLimitInvariants(t, h.bbApp, ctx)
		}
	})
}
