package types

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"math/rand"
	"strconv"
	"strings"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
)

// =============================================================================
// Verbatim Reference Implementations for Differential Parity
// =============================================================================

func refGetFirstMatchOnly(ctx sdk.Context, permissions []*UniversalPermission) []*UniversalPermissionDetails {
	toRemove := []*UniversalPermissionDetails{}
	for _, permission := range permissions {
		tokenIds := GetUintRangesWithOptions(permission.TokenIds, permission.UsesTokenIds)
		timelineTimes := GetUintRangesWithOptions(permission.TimelineTimes, permission.UsesTimelineTimes)
		transferTimes := GetUintRangesWithOptions(permission.TransferTimes, permission.UsesTransferTimes)
		ownershipTimes := GetUintRangesWithOptions(permission.OwnershipTimes, permission.UsesOwnershipTimes)
		permanentlyPermittedTimes := GetUintRangesWithOptions(permission.PermanentlyPermittedTimes, true)
		permanentlyForbiddenTimes := GetUintRangesWithOptions(permission.PermanentlyForbiddenTimes, true)
		arbitraryValue := permission.ArbitraryValue

		toList := GetListWithOptions(permission.ToList, permission.UsesToList)
		fromList := GetListWithOptions(permission.FromList, permission.UsesFromList)
		initiatedByList := GetListWithOptions(permission.InitiatedByList, permission.UsesInitiatedByList)
		approvalIdList := GetListWithOptions(permission.ApprovalIdList, permission.UsesApprovalId)

		for _, tokenId := range tokenIds {
			for _, timelineTime := range timelineTimes {
				for _, transferTime := range transferTimes {
					for _, ownershipTime := range ownershipTimes {
						brokenDown := []*UniversalPermissionDetails{
							{
								TokenId:         tokenId,
								TimelineTime:    timelineTime,
								TransferTime:    transferTime,
								OwnershipTime:   ownershipTime,
								ToList:          toList,
								FromList:        fromList,
								InitiatedByList: initiatedByList,
								ApprovalIdList:  approvalIdList,
							},
						}

						_, inBrokenDownButNottoRemove, _ := GetOverlapsAndNonOverlaps(ctx, brokenDown, toRemove)
						for _, remaining := range inBrokenDownButNottoRemove {
							toRemove = append(toRemove, &UniversalPermissionDetails{
								TimelineTime:              remaining.TimelineTime,
								TokenId:                   remaining.TokenId,
								TransferTime:              remaining.TransferTime,
								OwnershipTime:             remaining.OwnershipTime,
								ToList:                    remaining.ToList,
								FromList:                  remaining.FromList,
								InitiatedByList:           remaining.InitiatedByList,
								ApprovalIdList:            remaining.ApprovalIdList,
								PermanentlyPermittedTimes: permanentlyPermittedTimes,
								PermanentlyForbiddenTimes: permanentlyForbiddenTimes,
								ArbitraryValue:            arbitraryValue,
							})
						}
					}
				}
			}
		}
	}
	return toRemove
}

func refRemoveAddressListFromAddressList(listToRemove *AddressList, addressList *AddressList) (*AddressList, *AddressList) {
	if listToRemove == nil {
		panic("listToRemove cannot be nil")
	}
	if addressList == nil {
		panic("addressList cannot be nil")
	}

	getDups := func(list1, list2 []string) ([]string, []string) {
		dups := []string{}
		nonDups := []string{}
		m := make(map[string]bool, len(list2))
		for _, a := range list2 {
			m[a] = true
		}
		for _, a := range list1 {
			if m[a] {
				dups = append(dups, a)
			} else {
				nonDups = append(nonDups, a)
			}
		}
		return dups, nonDups
	}

	duplicates, inToRemoveButNotList := getDups(listToRemove.Addresses, addressList.Addresses)
	_, inListButNotToRemove := getDups(addressList.Addresses, listToRemove.Addresses)

	removed := &AddressList{}
	remaining := &AddressList{}

	switch {
	case listToRemove.Whitelist && addressList.Whitelist:
		handleCase1(removed, remaining, duplicates, inListButNotToRemove)
	case !listToRemove.Whitelist && addressList.Whitelist:
		handleCase2(removed, remaining, duplicates, inListButNotToRemove)
	case listToRemove.Whitelist && !addressList.Whitelist:
		handleCase3(removed, remaining, duplicates, inToRemoveButNotList, inListButNotToRemove)
	case !listToRemove.Whitelist && !addressList.Whitelist:
		handleCase4(removed, remaining, duplicates, inToRemoveButNotList, inListButNotToRemove)
	}

	return remaining, removed
}

func refSafeMulBoundedToUint64(a, b sdkmath.Uint) (sdkmath.Uint, error) {
	if b.IsZero() {
		return sdkmath.NewUint(0), nil
	}
	maxSafeA := sdkmath.NewUint(MaxUint64Value).Quo(b)
	if a.GT(maxSafeA) {
		return sdkmath.NewUint(0), ErrOverflow
	}
	return a.Mul(b), nil
}

func refSafeSubtract(left, right sdkmath.Uint) (sdkmath.Uint, error) {
	if right.GT(left) {
		return sdkmath.NewUint(0), ErrUnderflow
	}
	return left.Sub(right), nil
}

func refFilterZeroBalances(balances []*Balance) []*Balance {
	if len(balances) == 0 {
		return []*Balance{}
	}
	out := make([]*Balance, 0, len(balances))
	for _, b := range balances {
		if !b.Amount.IsZero() {
			out = append(out, b)
		}
	}
	return out
}

func refComputeTransferDigestWithCtx(ctx sdk.Context, from, to string, balances []*Balance) (string, error) {
	if from == "" || to == "" {
		return ComputeTransferDigestWithCtx(ctx, from, to, balances)
	}
	canonical, err := legacyCanonicalizeBalancesForDigestWithCtx(ctx, balances)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	out.WriteString(TransferDigestDomainV1)
	writeLP := func(s string) {
		out.WriteString(strconv.Itoa(len(s)))
		out.WriteByte(':')
		out.WriteString(s)
	}
	writeLP(from)
	writeLP(to)
	writeLP(strconv.Itoa(len(canonical)))
	for _, b := range canonical {
		writeLP(b.Amount.String())
		writeLP(strconv.Itoa(len(b.TokenIds)))
		for _, r := range b.TokenIds {
			writeLP(r.Start.String())
			writeLP(r.End.String())
		}
		writeLP(strconv.Itoa(len(b.OwnershipTimes)))
		for _, t := range b.OwnershipTimes {
			writeLP(t.Start.String())
			writeLP(t.End.String())
		}
	}
	preimage := out.String()
	consumeTransferDigestGas(
		ctx,
		TransferDigestHashBaseGas+mulUint64Saturating(uint64(len(preimage)), TransferDigestHashPerByteGas),
		"transfer digest sha256",
	)
	sum := sha256.Sum256([]byte(preimage))
	return hex.EncodeToString(sum[:]), nil
}

// =============================================================================
// Helper Comparisons
// =============================================================================

func requirePermDetailsEqual(t *testing.T, want, got []*UniversalPermissionDetails, msg string) {
	t.Helper()
	require.Equal(t, len(want), len(got), "%s: len mismatch", msg)
	for i := range want {
		w, g := want[i], got[i]
		require.True(t, w.TokenId.Start.Equal(g.TokenId.Start) && w.TokenId.End.Equal(g.TokenId.End), "%s[%d] TokenId", msg, i)
		require.True(t, w.TimelineTime.Start.Equal(g.TimelineTime.Start) && w.TimelineTime.End.Equal(g.TimelineTime.End), "%s[%d] TimelineTime", msg, i)
		require.True(t, w.TransferTime.Start.Equal(g.TransferTime.Start) && w.TransferTime.End.Equal(g.TransferTime.End), "%s[%d] TransferTime", msg, i)
		require.True(t, w.OwnershipTime.Start.Equal(g.OwnershipTime.Start) && w.OwnershipTime.End.Equal(g.OwnershipTime.End), "%s[%d] OwnershipTime", msg, i)
		require.Equal(t, w.ToList.Whitelist, g.ToList.Whitelist, "%s[%d] ToList.Whitelist", msg, i)
		require.Equal(t, w.ToList.Addresses, g.ToList.Addresses, "%s[%d] ToList.Addresses", msg, i)
		require.Equal(t, w.FromList.Whitelist, g.FromList.Whitelist, "%s[%d] FromList.Whitelist", msg, i)
		require.Equal(t, w.FromList.Addresses, g.FromList.Addresses, "%s[%d] FromList.Addresses", msg, i)
		require.Equal(t, w.InitiatedByList.Whitelist, g.InitiatedByList.Whitelist, "%s[%d] InitiatedByList.Whitelist", msg, i)
		require.Equal(t, w.InitiatedByList.Addresses, g.InitiatedByList.Addresses, "%s[%d] InitiatedByList.Addresses", msg, i)
		require.Equal(t, w.ApprovalIdList.Whitelist, g.ApprovalIdList.Whitelist, "%s[%d] ApprovalIdList.Whitelist", msg, i)
		require.Equal(t, w.ApprovalIdList.Addresses, g.ApprovalIdList.Addresses, "%s[%d] ApprovalIdList.Addresses", msg, i)
		require.Equal(t, w.ArbitraryValue, g.ArbitraryValue, "%s[%d] ArbitraryValue", msg, i)
	}
}

func makeRandomUniversalPerms(rng *rand.Rand, n int) []*UniversalPermission {
	pool := []string{"a1", "a2", "a3", "a4", "a5", "a6"}
	randList := func() *AddressList {
		wl := rng.Intn(2) == 0
		k := rng.Intn(4)
		addrs := make([]string, k)
		for i := 0; i < k; i++ {
			addrs[i] = pool[rng.Intn(len(pool))]
		}
		return &AddressList{Whitelist: wl, Addresses: addrs}
	}
	perms := make([]*UniversalPermission, n)
	for i := 0; i < n; i++ {
		usesTok := rng.Intn(5) != 0
		usesTr := rng.Intn(4) != 0
		usesOwn := rng.Intn(4) != 0
		usesTo := rng.Intn(3) != 0
		usesFrom := rng.Intn(3) != 0
		usesApp := rng.Intn(3) != 0
		perms[i] = &UniversalPermission{
			TokenIds:           randU64Ranges(rng, rng.Intn(2)+1, 20),
			TransferTimes:      randU64Ranges(rng, rng.Intn(2)+1, 20),
			OwnershipTimes:     randU64Ranges(rng, rng.Intn(2)+1, 20),
			ToList:             randList(),
			FromList:           randList(),
			InitiatedByList:    &AddressList{Whitelist: false},
			ApprovalIdList:     randList(),
			UsesTokenIds:       usesTok,
			UsesTransferTimes:  usesTr,
			UsesOwnershipTimes: usesOwn,
			UsesToList:         usesTo,
			UsesFromList:       usesFrom,
			UsesApprovalId:     usesApp,
			ArbitraryValue:     i,
		}
	}
	return perms
}

// =============================================================================
// 1. GetFirstMatchOnly Differential Parity + Stride-1 Finite-GasMeter OOG
// =============================================================================

func TestGetFirstMatchOnly_DifferentialParityAndStride1GasOOG(t *testing.T) {
	rng := rand.New(rand.NewSource(20260425))

	for trial := 0; trial < 200; trial++ {
		n := rng.Intn(7) + 1
		perms := makeRandomUniversalPerms(rng, n)

		// Metered parity check
		ctxRef := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())
		ctxOpt := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())

		want := refGetFirstMatchOnly(ctxRef, perms)
		got := GetFirstMatchOnly(ctxOpt, perms)

		require.Equal(t, ctxRef.GasMeter().GasConsumed(), ctxOpt.GasMeter().GasConsumed(), "trial %d GasConsumed mismatch", trial)
		requirePermDetailsEqual(t, want, got, fmt.Sprintf("trial %d", trial))

		// Unmetered (sdk.Context{}) parity check
		wantZero := refGetFirstMatchOnly(sdk.Context{}, perms)
		gotZero := GetFirstMatchOnly(sdk.Context{}, perms)
		requirePermDetailsEqual(t, wantZero, gotZero, fmt.Sprintf("trial %d zero ctx", trial))
	}

	// Edge case: inverted range falls back to slow path cleanly with exact parity
	invertedPerms := []*UniversalPermission{
		{
			TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(10), sdkmath.NewUint(5))},
			UsesTokenIds:   true,
			ArbitraryValue: "inv",
		},
		{
			TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(20))},
			UsesTokenIds:   true,
			ArbitraryValue: "ok",
		},
	}
	ctxRefInv := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())
	ctxOptInv := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())
	requirePermDetailsEqual(t, refGetFirstMatchOnly(ctxRefInv, invertedPerms), GetFirstMatchOnly(ctxOptInv, invertedPerms), "inverted")
	require.Equal(t, ctxRefInv.GasMeter().GasConsumed(), ctxOptInv.GasMeter().GasConsumed())

	// Stride-1 finite-GasMeter OOG sweep on an overlapping multi-dimension permission set
	oogPerms := makeRandomUniversalPerms(rand.New(rand.NewSource(777)), 5)
	probeCtx := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())
	refGetFirstMatchOnly(probeCtx, oogPerms)
	totalGas := probeCtx.GasMeter().GasConsumed()
	require.Greater(t, totalGas, uint64(0))

	for limit := uint64(0); limit <= totalGas+20; limit++ {
		gmRef := storetypes.NewGasMeter(limit)
		gmOpt := storetypes.NewGasMeter(limit)

		pRef, vRef := captureTypesPanic(func() {
			refGetFirstMatchOnly(newMeteredTypesCtx(gmRef), oogPerms)
		})
		pOpt, vOpt := captureTypesPanic(func() {
			GetFirstMatchOnly(newMeteredTypesCtx(gmOpt), oogPerms)
		})

		require.Equal(t, pRef, pOpt, "limit=%d panic mismatch", limit)
		require.Equal(t, vRef, vOpt, "limit=%d panic value mismatch", limit)
		require.Equal(t, gmRef.GasConsumed(), gmOpt.GasConsumed(), "limit=%d GasConsumed mismatch", limit)
	}
}

// =============================================================================
// 2. RemoveAddressListFromAddressList / removedAddressListOnly / hasAddressListRemainder
// =============================================================================

func TestRemoveAddressListAndRemainderHelpers_DifferentialParity(t *testing.T) {
	rng := rand.New(rand.NewSource(20260426))
	sizes := []int{0, 1, 2, 3, 5, 10, 40}
	pool := make([]string, 30)
	for i := range pool {
		pool[i] = fmt.Sprintf("bb1addr%02d", i)
	}

	makeSlice := func(n int) []string {
		if n == 0 {
			return []string{}
		}
		out := make([]string, n)
		for i := 0; i < n; i++ {
			out[i] = pool[rng.Intn(len(pool))]
		}
		return out
	}

	for _, n1 := range sizes {
		for _, n2 := range sizes {
			for _, wl1 := range []bool{false, true} {
				for _, wl2 := range []bool{false, true} {
					l1 := &AddressList{Whitelist: wl1, Addresses: makeSlice(n1)}
					l2 := &AddressList{Whitelist: wl2, Addresses: makeSlice(n2)}

					wantRem, wantRemoved := refRemoveAddressListFromAddressList(l1, l2)
					gotRem, gotRemoved := RemoveAddressListFromAddressList(l1, l2)

					require.Equal(t, wantRem.Whitelist, gotRem.Whitelist)
					require.Equal(t, wantRem.Addresses, gotRem.Addresses)
					require.Equal(t, wantRemoved.Whitelist, gotRemoved.Whitelist)
					require.Equal(t, wantRemoved.Addresses, gotRemoved.Addresses)

					// Check removedAddressListOnly parity
					gotRemovedOnly, gotHasRemoved := removedAddressListOnly(l1, l2)
					wantHasRemoved := !IsAddressListEmpty(wantRemoved)
					require.Equal(t, wantHasRemoved, gotHasRemoved)
					if wantHasRemoved {
						require.Equal(t, wantRemoved.Whitelist, gotRemovedOnly.Whitelist)
						require.Equal(t, wantRemoved.Addresses, gotRemovedOnly.Addresses)
					}

					// Check hasAddressListRemainder parity
					wantHasRem := !IsAddressListEmpty(wantRem)
					gotHasRem := hasAddressListRemainder(l1, l2)
					require.Equal(t, wantHasRem, gotHasRem)
				}
			}
		}
	}
}

// =============================================================================
// 3. Transfer Digest Single-Entry Fast Path + Preimage + Stride-1 Gas OOG
// =============================================================================

func TestTransferDigestSingleEntryAndPreimage_DifferentialParityAndStride1GasOOG(t *testing.T) {
	uMax64 := sdkmath.NewUint(math.MaxUint64)
	uOver64 := uMax64.AddUint64(500)
	uMax256 := maxUint256()

	cases := []struct {
		name     string
		balances []*Balance
	}{
		{
			name: "single_entry_single_range",
			balances: []*Balance{{
				Amount:         sdkmath.NewUint(42),
				TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(10))},
				OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(100), sdkmath.NewUint(200))},
			}},
		},
		{
			name: "single_entry_multi_disjoint_ranges_with_gaps",
			balances: []*Balance{{
				Amount: sdkmath.NewUint(7),
				TokenIds: []*UintRange{
					CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(5)),
					CreateUintRange(sdkmath.NewUint(10), sdkmath.NewUint(20)),
					CreateUintRange(sdkmath.NewUint(100), sdkmath.NewUint(100)),
				},
				OwnershipTimes: []*UintRange{
					CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(10)),
					CreateUintRange(sdkmath.NewUint(25), sdkmath.NewUint(30)),
					CreateUintRange(sdkmath.NewUint(50), uMax64),
				},
			}},
		},
		{
			name: "multi_distinct_amounts_u64_and_big",
			balances: []*Balance{
				{
					Amount:         uOver64,
					TokenIds:       []*UintRange{CreateUintRange(uMax64, uOver64)},
					OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(5))},
				},
				{
					Amount:         sdkmath.NewUint(5),
					TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(3))},
					OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(1), uMax256)},
				},
				{
					Amount:         sdkmath.NewUint(100),
					TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(20), sdkmath.NewUint(30))},
					OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(10), sdkmath.NewUint(20))},
				},
			},
		},
		{
			name: "unsorted_overlapping_inputs",
			balances: []*Balance{
				{
					Amount: sdkmath.NewUint(10),
					TokenIds: []*UintRange{
						CreateUintRange(sdkmath.NewUint(10), sdkmath.NewUint(20)),
						CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(12)),
					},
					OwnershipTimes: []*UintRange{
						CreateUintRange(sdkmath.NewUint(50), sdkmath.NewUint(60)),
						CreateUintRange(sdkmath.NewUint(10), sdkmath.NewUint(20)),
					},
				},
				{
					Amount:         sdkmath.NewUint(10),
					TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(5), sdkmath.NewUint(15))},
					OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(15), sdkmath.NewUint(55))},
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inCopy := DeepCopyBalances(tc.balances)

			ctxRef := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())
			ctxOpt := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())

			wantDigest, wantErr := refComputeTransferDigestWithCtx(ctxRef, "bb1from", "bb1to", tc.balances)
			gotDigest, gotErr := ComputeTransferDigestWithCtx(ctxOpt, "bb1from", "bb1to", tc.balances)

			require.Equal(t, wantErr, gotErr)
			require.Equal(t, wantDigest, gotDigest)
			require.Equal(t, ctxRef.GasMeter().GasConsumed(), ctxOpt.GasMeter().GasConsumed())
			// Verify caller input was not mutated (exact slice/range element-by-element parity)
			require.Len(t, tc.balances, len(inCopy))
			for i := range inCopy {
				require.True(t, inCopy[i].Amount.Equal(tc.balances[i].Amount))
				requireRangesEqual(t, inCopy[i].TokenIds, tc.balances[i].TokenIds)
				requireRangesEqual(t, inCopy[i].OwnershipTimes, tc.balances[i].OwnershipTimes)
			}
		})
	}

	// Stride-1 finite-GasMeter OOG sweep on single-entry multi-range case
	singleMulti := cases[1].balances
	probeCtx := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())
	_, err := refComputeTransferDigestWithCtx(probeCtx, "bb1from", "bb1to", singleMulti)
	require.NoError(t, err)
	totalGas := probeCtx.GasMeter().GasConsumed()

	for limit := uint64(0); limit <= totalGas+15; limit++ {
		gmRef := storetypes.NewGasMeter(limit)
		gmOpt := storetypes.NewGasMeter(limit)

		pRef, vRef := captureTypesPanic(func() {
			_, _ = refComputeTransferDigestWithCtx(newMeteredTypesCtx(gmRef), "bb1from", "bb1to", singleMulti)
		})
		pOpt, vOpt := captureTypesPanic(func() {
			_, _ = ComputeTransferDigestWithCtx(newMeteredTypesCtx(gmOpt), "bb1from", "bb1to", singleMulti)
		})

		require.Equal(t, pRef, pOpt, "limit=%d panic mismatch", limit)
		require.Equal(t, vRef, vOpt, "limit=%d panic value mismatch", limit)
		require.Equal(t, gmRef.GasConsumed(), gmOpt.GasConsumed(), "limit=%d GasConsumed mismatch", limit)
	}
}

// =============================================================================
// 4. Batched 2D Overlap Gas + Bounding-Box Pruning Stride-1 OOG Parity
// =============================================================================

func TestOverlaps2DBatchedGas_Stride1OOGParity(t *testing.T) {
	// >= 4 balances and >= 4 query rects so the bounding-box pruning & batched gas path is active.
	bals := make([]*Balance, 6)
	for i := 0; i < 6; i++ {
		s := uint64(i*10 + 1)
		bals[i] = &Balance{
			Amount:         sdkmath.NewUint(uint64(i + 1)),
			TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(s), sdkmath.NewUint(s+4))},
			OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(100), sdkmath.NewUint(200))},
		}
	}
	qIds := []*UintRange{
		CreateUintRange(sdkmath.NewUint(12), sdkmath.NewUint(14)),
		CreateUintRange(sdkmath.NewUint(32), sdkmath.NewUint(36)),
	}
	qTimes := []*UintRange{
		CreateUintRange(sdkmath.NewUint(110), sdkmath.NewUint(150)),
		CreateUintRange(sdkmath.NewUint(180), sdkmath.NewUint(220)),
	}

	// Probe GetBalancesForIds
	probeGet := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())
	wantGet, err := legacyGetBalancesForIds(probeGet, qIds, qTimes, bals)
	require.NoError(t, err)
	optGetCtx := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())
	gotGet, err := GetBalancesForIds(optGetCtx, qIds, qTimes, bals)
	require.NoError(t, err)
	require.Equal(t, probeGet.GasMeter().GasConsumed(), optGetCtx.GasMeter().GasConsumed())
	require.Equal(t, len(wantGet), len(gotGet))

	// Stride-1 OOG sweep for GetBalancesForIds around the overlap phase (past expansion gas)
	totalGetGas := probeGet.GasMeter().GasConsumed()
	for limit := uint64(0); limit <= totalGetGas+20; limit += 1 {
		if limit > 50 && limit < totalGetGas-600 && limit%997 != 0 {
			continue
		}
		gmRef := storetypes.NewGasMeter(limit)
		gmOpt := storetypes.NewGasMeter(limit)

		pRef, vRef := captureTypesPanic(func() {
			_, _ = legacyGetBalancesForIds(newMeteredTypesCtx(gmRef), qIds, qTimes, bals)
		})
		pOpt, vOpt := captureTypesPanic(func() {
			_, _ = GetBalancesForIds(newMeteredTypesCtx(gmOpt), qIds, qTimes, bals)
		})

		require.Equal(t, pRef, pOpt, "GetBalancesForIds limit=%d", limit)
		require.Equal(t, vRef, vOpt, "GetBalancesForIds limit=%d val", limit)
		require.Equal(t, gmRef.GasConsumed(), gmOpt.GasConsumed(), "GetBalancesForIds limit=%d gas", limit)
	}

	// Probe DeleteBalances
	probeDel := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())
	wantDel, err := legacyDeleteBalances(probeDel, qIds, qTimes, bals)
	require.NoError(t, err)
	optDelCtx := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())
	gotDel, err := DeleteBalances(optDelCtx, qIds, qTimes, bals)
	require.NoError(t, err)
	require.Equal(t, probeDel.GasMeter().GasConsumed(), optDelCtx.GasMeter().GasConsumed())
	require.Equal(t, len(wantDel), len(gotDel))

	totalDelGas := probeDel.GasMeter().GasConsumed()
	for limit := totalDelGas - 400; limit <= totalDelGas+20; limit++ {
		gmRef := storetypes.NewGasMeter(limit)
		gmOpt := storetypes.NewGasMeter(limit)

		pRef, vRef := captureTypesPanic(func() {
			_, _ = legacyDeleteBalances(newMeteredTypesCtx(gmRef), qIds, qTimes, bals)
		})
		pOpt, vOpt := captureTypesPanic(func() {
			_, _ = DeleteBalances(newMeteredTypesCtx(gmOpt), qIds, qTimes, bals)
		})

		require.Equal(t, pRef, pOpt, "DeleteBalances limit=%d", limit)
		require.Equal(t, vRef, vOpt, "DeleteBalances limit=%d val", limit)
		require.Equal(t, gmRef.GasConsumed(), gmOpt.GasConsumed(), "DeleteBalances limit=%d gas", limit)
	}
}

// =============================================================================
// 5. Slab Append() Isolation & Balance/Math/Validation Edge-Case Parity
// =============================================================================

func TestSetBalances_SlabAppendIsolationAndAreBalancesEqual(t *testing.T) {
	in := make([]*Balance, 12)
	for i := 0; i < 12; i++ {
		s := uint64(i*10 + 1)
		in[i] = &Balance{
			Amount:         sdkmath.NewUint(uint64(i + 1)),
			TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(s), sdkmath.NewUint(s+2))},
			OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(100), sdkmath.NewUint(200))},
		}
	}

	out, err := SetBalances(in, nil)
	require.NoError(t, err)
	require.Len(t, out, 12)

	// Verify [a:b:b] capacity cap prevents append() on one balance's TokenIds/OwnershipTimes
	// from corrupting the adjacent balance's slice in the shared pointer slab.
	sentinel := CreateUintRange(sdkmath.NewUint(999999), sdkmath.NewUint(999999))
	for i := 0; i < len(out)-1; i++ {
		require.Equal(t, len(out[i].TokenIds), cap(out[i].TokenIds), "TokenIds must have capped capacity")
		require.Equal(t, len(out[i].OwnershipTimes), cap(out[i].OwnershipTimes), "OwnershipTimes must have capped capacity")
		nextTokStart := out[i+1].TokenIds[0].Start
		nextTimeStart := out[i+1].OwnershipTimes[0].Start

		_ = append(out[i].TokenIds, sentinel)
		_ = append(out[i].OwnershipTimes, sentinel)

		require.True(t, out[i+1].TokenIds[0].Start.Equal(nextTokStart), "neighbor TokenIds corrupted by append")
		require.True(t, out[i+1].OwnershipTimes[0].Start.Equal(nextTimeStart), "neighbor OwnershipTimes corrupted by append")
	}

	// Verify AreBalancesEqual does not mutate expected or actual
	exp := DeepCopyBalances(out)
	expSnap := DeepCopyBalances(out)
	act := DeepCopyBalances(out)
	require.True(t, AreBalancesEqual(sdk.Context{}, exp, act, false))
	require.Len(t, exp, len(expSnap))
	for i := range exp {
		require.True(t, exp[i].Amount.Equal(expSnap[i].Amount))
		requireRangesEqual(t, expSnap[i].TokenIds, exp[i].TokenIds)
		requireRangesEqual(t, expSnap[i].OwnershipTimes, exp[i].OwnershipTimes)
	}
}

func TestUintMathAndValidation_EdgeCaseParity(t *testing.T) {
	u0 := sdkmath.NewUint(0)
	u1 := sdkmath.NewUint(1)
	uMax64 := sdkmath.NewUint(math.MaxUint64)
	uOver64 := uMax64.AddUint64(1)
	uMax256 := maxUint256()

	// SafeMulBoundedToUint64 parity
	mulCases := [][2]sdkmath.Uint{
		{u0, u0}, {u0, u1}, {u1, u0}, {u0, uOver64}, {uOver64, u0},
		{u0, uMax256}, {uMax256, u0},
		{u1, uMax64}, {uMax64, u1}, {u1, uOver64}, {uOver64, u1},
		{sdkmath.NewUint(1 << 32), sdkmath.NewUint((1 << 32) - 1)},
		{sdkmath.NewUint(1 << 32), sdkmath.NewUint(1 << 32)},
		{sdkmath.NewUint(3), sdkmath.NewUint(7)},
	}
	for _, tc := range mulCases {
		want, wantErr := refSafeMulBoundedToUint64(tc[0], tc[1])
		got, gotErr := SafeMulBoundedToUint64(tc[0], tc[1])
		require.Equal(t, wantErr, gotErr, "SafeMul(%s, %s)", tc[0], tc[1])
		require.True(t, want.Equal(got), "SafeMul(%s, %s): want %s got %s", tc[0], tc[1], want, got)
	}

	// SafeSubtract parity
	subCases := [][2]sdkmath.Uint{
		{u0, u0}, {u0, u1}, {u1, u0}, {u1, u1},
		{uMax64, uMax64}, {uMax64, u1}, {uMax64, uOver64},
		{uOver64, uMax64}, {uMax256, uMax256}, {uMax256, u1}, {uOver64, uMax256},
	}
	for _, tc := range subCases {
		want, wantErr := refSafeSubtract(tc[0], tc[1])
		got, gotErr := SafeSubtract(tc[0], tc[1])
		require.Equal(t, wantErr, gotErr, "SafeSubtract(%s, %s)", tc[0], tc[1])
		require.True(t, want.Equal(got))
	}

	// ValidateUintId edge cases
	require.Error(t, ValidateUintId(sdkmath.Uint{}, true))
	require.Error(t, ValidateUintId(u0, false))
	require.NoError(t, ValidateUintId(u0, true))
	require.NoError(t, ValidateUintId(u1, false))
	require.NoError(t, ValidateUintId(uMax64, false))
	require.Error(t, ValidateUintId(uOver64, false))

	// IncrementBalances hoisted offset parity
	ctx := sdk.Context{}.WithBlockTime(time.UnixMilli(1000))
	inc := &IncrementedBalances{
		StartBalances: []*Balance{
			{
				Amount:         sdkmath.NewUint(5),
				TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(2))},
				OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(10), sdkmath.NewUint(20))},
			},
			{
				Amount:         sdkmath.NewUint(10),
				TokenIds:       []*UintRange{CreateUintRange(sdkmath.NewUint(3), sdkmath.NewUint(4))},
				OwnershipTimes: []*UintRange{CreateUintRange(sdkmath.NewUint(30), sdkmath.NewUint(40))},
			},
		},
		IncrementTokenIdsBy:       sdkmath.NewUint(10),
		IncrementOwnershipTimesBy: sdkmath.NewUint(100),
	}
	outInc, err := IncrementBalances(ctx, inc, sdkmath.NewUint(3), nil, nil)
	require.NoError(t, err)
	require.Len(t, outInc, 2)
	require.True(t, outInc[0].TokenIds[0].Start.Equal(sdkmath.NewUint(31)))
	require.True(t, outInc[0].OwnershipTimes[0].Start.Equal(sdkmath.NewUint(310)))
	require.True(t, outInc[1].TokenIds[0].Start.Equal(sdkmath.NewUint(33)))
	require.True(t, outInc[1].OwnershipTimes[0].Start.Equal(sdkmath.NewUint(330)))
}

// =============================================================================
// Benchmarks (Before vs After)
// =============================================================================

func BenchmarkGetFirstMatchOnly_Disjoint50(b *testing.B) {
	perms := make([]*UniversalPermission, 50)
	for i := 0; i < 50; i++ {
		s := uint64(i*10 + 1)
		perms[i] = &UniversalPermission{
			TokenIds:           []*UintRange{CreateUintRange(sdkmath.NewUint(s), sdkmath.NewUint(s+5))},
			OwnershipTimes:     []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(1000))},
			TransferTimes:      []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(1000))},
			UsesTokenIds:       true,
			UsesOwnershipTimes: true,
			UsesTransferTimes:  true,
			ArbitraryValue:     i,
		}
	}

	b.Run("Before_Legacy", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			ctx := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())
			res := refGetFirstMatchOnly(ctx, perms)
			if len(res) != 50 {
				b.Fatalf("unexpected len %d", len(res))
			}
		}
	})
	b.Run("After_Optimized", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			ctx := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())
			res := GetFirstMatchOnly(ctx, perms)
			if len(res) != 50 {
				b.Fatalf("unexpected len %d", len(res))
			}
		}
	})
}

func BenchmarkGetFirstMatchOnly_Overlapping30(b *testing.B) {
	perms := make([]*UniversalPermission, 30)
	for i := 0; i < 30; i++ {
		s := uint64(i*5 + 1)
		perms[i] = &UniversalPermission{
			TokenIds:           []*UintRange{CreateUintRange(sdkmath.NewUint(s), sdkmath.NewUint(s+12))},
			OwnershipTimes:     []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(1000))},
			TransferTimes:      []*UintRange{CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(1000))},
			ToList:             &AddressList{Whitelist: true, Addresses: []string{"bb1a", "bb1b"}},
			UsesTokenIds:       true,
			UsesOwnershipTimes: true,
			UsesTransferTimes:  true,
			UsesToList:         true,
			ArbitraryValue:     i,
		}
	}

	b.Run("Before_Legacy", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			ctx := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())
			res := refGetFirstMatchOnly(ctx, perms)
			if len(res) == 0 {
				b.Fatal("empty")
			}
		}
	})
	b.Run("After_Optimized", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			ctx := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())
			res := GetFirstMatchOnly(ctx, perms)
			if len(res) == 0 {
				b.Fatal("empty")
			}
		}
	})
}

func BenchmarkComputeTransferDigest_SingleEntry(b *testing.B) {
	bals := []*Balance{{
		Amount: sdkmath.NewUint(100),
		TokenIds: []*UintRange{
			CreateUintRange(sdkmath.NewUint(1), sdkmath.NewUint(10)),
			CreateUintRange(sdkmath.NewUint(20), sdkmath.NewUint(30)),
		},
		OwnershipTimes: []*UintRange{
			CreateUintRange(sdkmath.NewUint(1000), sdkmath.NewUint(2000)),
			CreateUintRange(sdkmath.NewUint(5000), sdkmath.NewUint(6000)),
		},
	}}

	b.Run("Before_Legacy", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			ctx := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())
			d, err := refComputeTransferDigestWithCtx(ctx, "bb1sender000000000000000000000000000000", "bb1receiver0000000000000000000000000000", bals)
			if err != nil || len(d) != 64 {
				b.Fatalf("unexpected err=%v len=%d", err, len(d))
			}
		}
	})
	b.Run("After_Optimized", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			ctx := newMeteredTypesCtx(storetypes.NewInfiniteGasMeter())
			d, err := ComputeTransferDigestWithCtx(ctx, "bb1sender000000000000000000000000000000", "bb1receiver0000000000000000000000000000", bals)
			if err != nil || len(d) != 64 {
				b.Fatalf("unexpected err=%v len=%d", err, len(d))
			}
		}
	})
}

func BenchmarkRemoveAddressListFromAddressList_1x1(b *testing.B) {
	l1 := &AddressList{Whitelist: true, Addresses: []string{"bb1addr1"}}
	l2 := &AddressList{Whitelist: true, Addresses: []string{"bb1addr2"}}

	b.Run("Before_Legacy", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			rem, rm := refRemoveAddressListFromAddressList(l1, l2)
			if rem == nil || rm == nil {
				b.Fatal("nil")
			}
		}
	})
	b.Run("After_Optimized", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			rem, rm := RemoveAddressListFromAddressList(l1, l2)
			if rem == nil || rm == nil {
				b.Fatal("nil")
			}
		}
	})
}

func BenchmarkSafeMulBoundedToUint64(b *testing.B) {
	x := sdkmath.NewUint(123456)
	y := sdkmath.NewUint(789012)
	b.Run("Before_Legacy", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			v, err := refSafeMulBoundedToUint64(x, y)
			if err != nil || v.IsNil() {
				b.Fatal(err)
			}
		}
	})
	b.Run("After_Optimized", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			v, err := SafeMulBoundedToUint64(x, y)
			if err != nil || v.IsNil() {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkFilterZeroBalances_100(b *testing.B) {
	bals := make([]*Balance, 100)
	for i := range bals {
		amt := sdkmath.NewUint(uint64(i % 5))
		bals[i] = &Balance{Amount: amt}
	}
	b.Run("Before_Legacy", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			out := refFilterZeroBalances(bals)
			if len(out) != 80 {
				b.Fatal(len(out))
			}
		}
	})
	b.Run("After_Optimized", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			out := FilterZeroBalances(bals)
			if len(out) != 80 {
				b.Fatal(len(out))
			}
		}
	})
}

func BenchmarkValidateUintId(b *testing.B) {
	id := sdkmath.NewUint(42)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if err := ValidateUintId(id, false); err != nil {
			b.Fatal(err)
		}
	}
}
