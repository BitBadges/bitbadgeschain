//go:build test
// +build test

// Package invariants provides composable, global state invariant verifiers for
// BitBadgesChain. Every helper inspects live store state on an *app.App +
// sdk.Context using an infinite-gas read context so invariant checks never
// perturb transaction gas accounting.
package invariants

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/cosmos/cosmos-sdk/codec"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	precisebanktypes "github.com/bitbadges/bitbadgeschain/x/evmbank/types"
	evmtypes "github.com/cosmos/evm/x/vm/types"
	ethcommon "github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/app"
	appparams "github.com/bitbadges/bitbadgeschain/app/params"
	gammkeeper "github.com/bitbadges/bitbadgeschain/x/gamm/keeper"
	"github.com/bitbadges/bitbadgeschain/x/gamm/poolmodels/balancer"
	gammtypes "github.com/bitbadges/bitbadgeschain/x/gamm/types"
	ratelimittypes "github.com/bitbadges/bitbadgeschain/x/ibc-rate-limit/types"
	tokenizationkeeper "github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	tokenizationtypes "github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

// InvariantOptions configures which global invariants AssertAllCoreInvariants checks.
type InvariantOptions struct {
	// CollectionIDs specifies explicit tokenization collection IDs to verify.
	CollectionIDs []sdkmath.Uint
	// CheckAllCollections verifies every collection currently stored in x/tokenization.
	CheckAllCollections bool
	// PoolIDs specifies explicit GAMM pool IDs to verify.
	PoolIDs []uint64
	// CheckAllPools verifies every GAMM pool currently stored in x/gamm.
	CheckAllPools bool
	// EVMParityAddrs specifies addresses whose EVM <-> Bank + PreciseBank parity is verified.
	EVMParityAddrs []sdk.AccAddress
	// SkipEVMParity disables the EVM + precisebank check when true.
	SkipEVMParity bool
	// SkipIBCRateLimit disables the x/ibc-rate-limit store check when true.
	SkipIBCRateLimit bool
	// SkipBankSupply disables the x/bank global supply conservation check when true.
	SkipBankSupply bool
}

// DefaultInvariantOptions returns an option set that checks every collection,
// every GAMM pool, bank supply conservation, precisebank/EVM parity, and IBC rate limits.
func DefaultInvariantOptions(evmAddrs ...sdk.AccAddress) InvariantOptions {
	return InvariantOptions{
		CheckAllCollections: true,
		CheckAllPools:       true,
		EVMParityAddrs:      evmAddrs,
	}
}

func readCtx(ctx sdk.Context) sdk.Context {
	return ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
}

// assertUintRangesCanonical checks that ranges are non-empty, each range satisfies
// Start <= End, and ranges are strictly sorted and non-overlapping.
func assertUintRangesCanonical(t testing.TB, ranges []*tokenizationtypes.UintRange, label string) {
	t.Helper()
	require.NotEmpty(t, ranges, "%s: UintRange slice must not be empty", label)
	for i, r := range ranges {
		require.NotNil(t, r, "%s: nil UintRange at index %d", label, i)
		require.True(t, r.Start.LTE(r.End),
			"%s: UintRange[%d] has Start(%s) > End(%s)", label, i, r.Start, r.End)
		if i > 0 {
			prev := ranges[i-1]
			require.True(t, r.Start.GT(prev.End),
				"%s: UintRange[%d] (%s..%s) overlaps or is unsorted relative to [%d] (%s..%s)",
				label, i, r.Start, r.End, i-1, prev.Start, prev.End)
		}
	}
}

// assertBalancesCanonical checks that every balance has strictly positive Amount
// and canonical (strictly sorted, non-overlapping) TokenIds & OwnershipTimes.
func assertBalancesCanonical(t testing.TB, balances []*tokenizationtypes.Balance, label string) {
	t.Helper()
	for i, bal := range balances {
		require.NotNil(t, bal, "%s: nil balance entry at index %d", label, i)
		require.True(t, bal.Amount.GT(sdkmath.ZeroUint()),
			"%s: zero-amount balance stored at index %d", label, i)
		assertUintRangesCanonical(t, bal.TokenIds, fmt.Sprintf("%s.Balances[%d].TokenIds", label, i))
		assertUintRangesCanonical(t, bal.OwnershipTimes, fmt.Sprintf("%s.Balances[%d].OwnershipTimes", label, i))
	}
}

// AssertTokenizationSupplyConservation verifies across ALL stored balances in
// x/tokenization for collectionID that:
//   - No Mint address balance is ever persisted.
//   - Zero stored zero-amount balances exist for any address.
//   - All stored TokenIds and OwnershipTimes UintRanges are strictly sorted and non-overlapping.
//   - For standard/wrapper collections, the sum of all non-protocol holder balances
//     for every (tokenId, ownershipTime) equals TotalAddress's balance.
//   - For CosmosCoinBackedPath collections, the sum of all non-protocol holder balances
//     equals CollectionStats.Balances and the backing address stores no token balance.
//   - MaxSupplyPerId (if configured) is never exceeded.
func AssertTokenizationSupplyConservation(t testing.TB, bbApp *app.App, ctx sdk.Context, collectionID sdkmath.Uint) {
	t.Helper()
	rctx := readCtx(ctx)

	collection, found := bbApp.TokenizationKeeper.GetCollectionFromStore(rctx, collectionID)
	require.True(t, found, "collection %s not found in store", collectionID)

	isBacked := collection.Invariants != nil && collection.Invariants.CosmosCoinBackedPath != nil
	backedAddr := ""
	if isBacked {
		backedAddr = collection.Invariants.CosmosCoinBackedPath.Address
	}

	allBalances, allAddrs, allIDs, err := bbApp.TokenizationKeeper.GetUserBalancesFromStore(rctx)
	require.NoError(t, err, "failed to iterate user balances for collection %s", collectionID)
	require.Equal(t, len(allBalances), len(allAddrs), "user balance slice length mismatch")
	require.Equal(t, len(allBalances), len(allIDs), "user balance ID slice length mismatch")

	var totalAddrBalances []*tokenizationtypes.Balance
	var holderSum []*tokenizationtypes.Balance

	for i := range allBalances {
		if !allIDs[i].Equal(collectionID) {
			continue
		}
		addr := allAddrs[i]
		storeBal := allBalances[i]
		label := fmt.Sprintf("collection[%s].addr[%s]", collectionID, addr)

		require.False(t, tokenizationtypes.IsMintAddress(addr),
			"%s: Mint address must never be persisted in user balance store", label)

		assertBalancesCanonical(t, storeBal.Balances, label)

		if tokenizationtypes.IsTotalAddress(addr) {
			totalAddrBalances = tokenizationtypes.DeepCopyBalances(storeBal.Balances)
			continue
		}

		if isBacked && addr == backedAddr {
			require.Empty(t, storeBal.Balances,
				"%s: backed path address should not hold stored balances (unlimited virtual balance)", label)
			continue
		}

		holderSum, err = tokenizationtypes.AddBalances(rctx, tokenizationtypes.DeepCopyBalances(storeBal.Balances), holderSum)
		require.NoError(t, err, "%s: failed summing holder balances", label)
	}

	stats, _ := bbApp.TokenizationKeeper.GetCollectionStatsFromStore(rctx, collectionID)
	if stats != nil {
		assertBalancesCanonical(t, stats.Balances, fmt.Sprintf("collection[%s].stats", collectionID))
	}

	if isBacked {
		require.Empty(t, totalAddrBalances,
			"collection %s: backed collection must not accumulate TotalAddress balances (Mint is forbidden)", collectionID)
		var expectedCirculating []*tokenizationtypes.Balance
		if stats != nil {
			expectedCirculating = stats.Balances
		}
		require.True(t, tokenizationtypes.AreBalancesEqual(rctx, expectedCirculating, holderSum, false),
			"collection %s: backed holder sum (%v) != CollectionStats.Balances (%v)",
			collectionID, holderSum, expectedCirculating)
	} else {
		require.True(t, tokenizationtypes.AreBalancesEqual(rctx, totalAddrBalances, holderSum, false),
			"collection %s: sum of non-protocol holder balances (%v) != TotalAddress balances (%v)",
			collectionID, holderSum, totalAddrBalances)
	}

	// Enforce MaxSupplyPerId if configured.
	if collection.Invariants != nil && !collection.Invariants.MaxSupplyPerId.IsNil() && !collection.Invariants.MaxSupplyPerId.IsZero() {
		maxSupply := collection.Invariants.MaxSupplyPerId
		for _, bal := range holderSum {
			require.True(t, bal.Amount.LTE(maxSupply),
				"collection %s: holder sum amount %s exceeds MaxSupplyPerId %s",
				collectionID, bal.Amount, maxSupply)
		}
		for _, bal := range totalAddrBalances {
			require.True(t, bal.Amount.LTE(maxSupply),
				"collection %s: TotalAddress amount %s exceeds MaxSupplyPerId %s",
				collectionID, bal.Amount, maxSupply)
		}
		if stats != nil {
			for _, bal := range stats.Balances {
				require.True(t, bal.Amount.LTE(maxSupply),
					"collection %s: CollectionStats amount %s exceeds MaxSupplyPerId %s",
					collectionID, bal.Amount, maxSupply)
			}
		}
	}
}

// calcExactConversionMultiplier verifies that targetBalances is an exact integer
// multiple of unitBalances (matching x/tokenization's evenly-divisible conversion rule)
// and returns that multiplier.
func calcExactConversionMultiplier(
	t testing.TB,
	ctx sdk.Context,
	targetBalances []*tokenizationtypes.Balance,
	unitBalances []*tokenizationtypes.Balance,
	label string,
) sdkmath.Uint {
	t.Helper()
	if len(targetBalances) == 0 {
		return sdkmath.ZeroUint()
	}
	require.NotEmpty(t, unitBalances, "%s: conversion SideB cannot be empty when target balances are non-empty", label)

	first := targetBalances[0]
	require.NotEmpty(t, first.TokenIds, "%s: empty TokenIds in target balance", label)
	require.NotEmpty(t, first.OwnershipTimes, "%s: empty OwnershipTimes in target balance", label)

	firstTokenID := first.TokenIds[0].Start
	firstTime := first.OwnershipTimes[0].Start
	firstAmt := first.Amount

	multiplier := sdkmath.ZeroUint()
	for _, ub := range unitBalances {
		foundID, err := tokenizationtypes.SearchUintRangesForUint(firstTokenID, ub.TokenIds)
		require.NoError(t, err, "%s: searching TokenIds", label)
		foundTime, err := tokenizationtypes.SearchUintRangesForUint(firstTime, ub.OwnershipTimes)
		require.NoError(t, err, "%s: searching OwnershipTimes", label)
		if foundID && foundTime {
			require.True(t, ub.Amount.GT(sdkmath.ZeroUint()), "%s: zero SideB unit amount", label)
			multiplier = firstAmt.Quo(ub.Amount)
			break
		}
	}

	require.True(t, multiplier.GT(sdkmath.ZeroUint()),
		"%s: target balances %v are not evenly divisible by SideB %v", label, targetBalances, unitBalances)

	scaled := tokenizationtypes.DeepCopyBalances(unitBalances)
	for _, b := range scaled {
		b.Amount = b.Amount.Mul(multiplier)
	}
	remaining, err := tokenizationtypes.SubtractBalances(ctx, scaled, tokenizationtypes.DeepCopyBalances(targetBalances))
	require.NoError(t, err, "%s: scaled SideB exceeds target balances (multiplier=%s)", label, multiplier)
	require.Empty(t, remaining, "%s: non-zero remainder after dividing target balances by SideB: %v", label, remaining)

	return multiplier
}

// AssertBackedAndWrapperEscrowSolvency verifies:
//   - For CosmosCoinBackedPath: the backing address's x/bank balance of SideA.Denom is >=
//     the exact backing required for circulating supply (CollectionStats.Balances).
//   - For every CosmosCoinWrapperPath: the tokens escrowed at path.Address in x/tokenization
//     convert via the path's SideA/SideB rate to EXACTLY BankKeeper.GetSupply(wrappedDenom).
func AssertBackedAndWrapperEscrowSolvency(t testing.TB, bbApp *app.App, ctx sdk.Context, collectionID sdkmath.Uint) {
	t.Helper()
	rctx := readCtx(ctx)

	collection, found := bbApp.TokenizationKeeper.GetCollectionFromStore(rctx, collectionID)
	require.True(t, found, "collection %s not found in store", collectionID)

	// 1. Backed path solvency.
	if collection.Invariants != nil && collection.Invariants.CosmosCoinBackedPath != nil {
		path := collection.Invariants.CosmosCoinBackedPath
		require.NotNil(t, path.Conversion, "collection %s: backed path has nil conversion", collectionID)
		require.NotNil(t, path.Conversion.SideA, "collection %s: backed path has nil SideA", collectionID)

		escrowAddr, err := sdk.AccAddressFromBech32(path.Address)
		require.NoError(t, err, "collection %s: invalid backed path address %q", collectionID, path.Address)

		stats, _ := bbApp.TokenizationKeeper.GetCollectionStatsFromStore(rctx, collectionID)
		var circulating []*tokenizationtypes.Balance
		if stats != nil {
			circulating = stats.Balances
		}

		requiredBacking := sdkmath.ZeroInt()
		if len(circulating) > 0 {
			mult := calcExactConversionMultiplier(
				t, rctx, circulating, path.Conversion.SideB,
				fmt.Sprintf("collection[%s].backedPath", collectionID),
			)
			reqBig := new(big.Int).Mul(mult.BigInt(), path.Conversion.SideA.Amount.BigInt())
			requiredBacking = sdkmath.NewIntFromBigInt(reqBig)
		}

		actualBacking := bbApp.BankKeeper.GetBalance(rctx, escrowAddr, path.Conversion.SideA.Denom).Amount
		require.True(t, actualBacking.GTE(requiredBacking),
			"collection %s: backed escrow insolvent for denom %s: bank balance %s < required backing %s",
			collectionID, path.Conversion.SideA.Denom, actualBacking, requiredBacking)
	}

	// 2. Wrapper path solvency.
	for idx, path := range collection.CosmosCoinWrapperPaths {
		require.NotNil(t, path, "collection %s: nil wrapper path at index %d", collectionID, idx)
		require.NotNil(t, path.Conversion, "collection %s: wrapper path %s has nil conversion", collectionID, path.Denom)
		require.NotNil(t, path.Conversion.SideA, "collection %s: wrapper path %s has nil SideA", collectionID, path.Denom)

		balKey := tokenizationkeeper.ConstructBalanceKey(path.Address, collectionID)
		escrowStore, _ := bbApp.TokenizationKeeper.GetUserBalanceFromStore(rctx, balKey)
		var escrowed []*tokenizationtypes.Balance
		if escrowStore != nil {
			escrowed = escrowStore.Balances
		}

		if !strings.Contains(path.Denom, "{id}") {
			fullDenom := tokenizationkeeper.WrappedDenomPrefix + collectionID.String() + ":" + path.Denom
			bankSupply := bbApp.BankKeeper.GetSupply(rctx, fullDenom).Amount

			expectedSupply := sdkmath.ZeroInt()
			if len(escrowed) > 0 {
				mult := calcExactConversionMultiplier(
					t, rctx, escrowed, path.Conversion.SideB,
					fmt.Sprintf("collection[%s].wrapperPath[%s]", collectionID, path.Denom),
				)
				expBig := new(big.Int).Mul(mult.BigInt(), path.Conversion.SideA.Amount.BigInt())
				expectedSupply = sdkmath.NewIntFromBigInt(expBig)
			}

			require.True(t, bankSupply.Equal(expectedSupply),
				"collection %s: wrapper escrow mismatch for %s: BankKeeper.GetSupply=%s != escrowed-equivalent=%s",
				collectionID, fullDenom, bankSupply, expectedSupply)
		} else {
			// Dynamic {id} placeholder path: verify every escrowed token ID matches its wrapped denom supply
			// and no wrapped denom has supply without matching escrow.
			expectedByDenom := make(map[string]sdkmath.Int)
			for _, bal := range escrowed {
				for _, idRange := range bal.TokenIds {
					require.True(t, idRange.Start.BigInt().IsUint64() && idRange.End.BigInt().IsUint64(),
						"collection %s: {id} wrapper token range exceeds uint64", collectionID)
					for tid := idRange.Start.Uint64(); tid <= idRange.End.Uint64(); tid++ {
						tidUint := sdkmath.NewUint(tid)
						singleBal := []*tokenizationtypes.Balance{{
							Amount:         bal.Amount,
							TokenIds:       []*tokenizationtypes.UintRange{{Start: tidUint, End: tidUint}},
							OwnershipTimes: bal.OwnershipTimes,
						}}
						unitCopy := tokenizationtypes.DeepCopyBalances(path.Conversion.SideB)
						for _, ub := range unitCopy {
							ub.TokenIds = []*tokenizationtypes.UintRange{{Start: tidUint, End: tidUint}}
						}
						mult := calcExactConversionMultiplier(
							t, rctx, singleBal, unitCopy,
							fmt.Sprintf("collection[%s].wrapperPath[%s].id[%d]", collectionID, path.Denom, tid),
						)
						denomName := tokenizationkeeper.WrappedDenomPrefix + collectionID.String() + ":" +
							strings.ReplaceAll(path.Denom, "{id}", strconv.FormatUint(tid, 10))
						addAmt := sdkmath.NewIntFromBigInt(new(big.Int).Mul(mult.BigInt(), path.Conversion.SideA.Amount.BigInt()))
						if prev, ok := expectedByDenom[denomName]; ok {
							expectedByDenom[denomName] = prev.Add(addAmt)
						} else {
							expectedByDenom[denomName] = addAmt
						}
					}
				}
			}

			prefixStr := tokenizationkeeper.WrappedDenomPrefix + collectionID.String() + ":"
			parts := strings.SplitN(path.Denom, "{id}", 2)
			seen := make(map[string]bool)
			bbApp.BankKeeper.IterateTotalSupply(rctx, func(coin sdk.Coin) bool {
				if !strings.HasPrefix(coin.Denom, prefixStr) {
					return false
				}
				suffix := strings.TrimPrefix(coin.Denom, prefixStr)
				if strings.HasPrefix(suffix, parts[0]) && strings.HasSuffix(suffix, parts[1]) {
					seen[coin.Denom] = true
					exp, ok := expectedByDenom[coin.Denom]
					if !ok {
						exp = sdkmath.ZeroInt()
					}
					require.True(t, coin.Amount.Equal(exp),
						"collection %s: {id} wrapper denom %s bank supply=%s != escrowed-equivalent=%s",
						collectionID, coin.Denom, coin.Amount, exp)
				}
				return false
			})
			for denomName, exp := range expectedByDenom {
				if !seen[denomName] {
					actual := bbApp.BankKeeper.GetSupply(rctx, denomName).Amount
					require.True(t, actual.Equal(exp),
						"collection %s: {id} wrapper denom %s bank supply=%s != escrowed-equivalent=%s",
						collectionID, denomName, actual, exp)
				}
			}
		}
	}
}

// AssertApprovalTrackerMonotonicity verifies that an ApprovalTracker never
// decreases within a version (NumTransfers, LastUpdatedAt, and every tracked
// balance amount are monotonically non-decreasing) and, if optional
// ApprovalCriteria are supplied, never exceeds configured MaxNumTransfers or
// ApprovalAmounts limits.
func AssertApprovalTrackerMonotonicity(
	t testing.TB,
	before, after *tokenizationtypes.ApprovalTracker,
	criteria ...*tokenizationtypes.ApprovalCriteria,
) {
	t.Helper()
	require.NotNil(t, before, "before ApprovalTracker must not be nil")
	require.NotNil(t, after, "after ApprovalTracker must not be nil")

	require.True(t, after.NumTransfers.GTE(before.NumTransfers),
		"approval tracker NumTransfers decreased: before=%s, after=%s",
		before.NumTransfers, after.NumTransfers)

	require.True(t, after.LastUpdatedAt.GTE(before.LastUpdatedAt),
		"approval tracker LastUpdatedAt decreased: before=%s, after=%s",
		before.LastUpdatedAt, after.LastUpdatedAt)

	assertBalancesCanonical(t, after.Amounts, "approvalTracker.after")

	// SubtractBalances(ctx, before.Amounts, after.Amounts) computes (after - before).
	// It returns an error if any (tokenId, ownershipTime) in after has less than before.
	if len(before.Amounts) > 0 {
		noGasCtx := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
		_, err := tokenizationtypes.SubtractBalances(
			noGasCtx,
			tokenizationtypes.DeepCopyBalances(before.Amounts),
			tokenizationtypes.DeepCopyBalances(after.Amounts),
		)
		require.NoError(t, err,
			"approval tracker Amounts decreased: before=%v, after=%v", before.Amounts, after.Amounts)
	}

	for _, c := range criteria {
		if c == nil {
			continue
		}
		if c.MaxNumTransfers != nil && !c.MaxNumTransfers.OverallMaxNumTransfers.IsNil() && !c.MaxNumTransfers.OverallMaxNumTransfers.IsZero() {
			require.True(t, after.NumTransfers.LTE(c.MaxNumTransfers.OverallMaxNumTransfers),
				"approval tracker NumTransfers (%s) exceeds OverallMaxNumTransfers (%s)",
				after.NumTransfers, c.MaxNumTransfers.OverallMaxNumTransfers)
		}
		if c.ApprovalAmounts != nil && !c.ApprovalAmounts.OverallApprovalAmount.IsNil() && !c.ApprovalAmounts.OverallApprovalAmount.IsZero() {
			totalAmt := sdkmath.ZeroUint()
			for _, bal := range after.Amounts {
				totalAmt = totalAmt.Add(bal.Amount)
			}
			require.True(t, totalAmt.LTE(c.ApprovalAmounts.OverallApprovalAmount),
				"approval tracker cumulative Amounts (%s) exceeds OverallApprovalAmount (%s)",
				totalAmt, c.ApprovalAmounts.OverallApprovalAmount)
		}
	}
}

// SnapshotBalancerPool deep-copies a Balancer pool's state for before/after
// invariant comparisons (such as AssertConstantProductNonDecreasing).
func SnapshotBalancerPool(t testing.TB, bbApp *app.App, ctx sdk.Context, poolID uint64) *balancer.Pool {
	t.Helper()
	rctx := readCtx(ctx)
	pool, err := bbApp.GammKeeper.GetPoolAndPoke(rctx, poolID)
	require.NoError(t, err, "failed to get GAMM pool %d", poolID)
	bp, ok := pool.(*balancer.Pool)
	require.True(t, ok, "pool %d is %T, expected *balancer.Pool", poolID, pool)

	assets := bp.GetAllPoolAssets()
	copiedAssets := make([]balancer.PoolAsset, len(assets))
	for i, a := range assets {
		copiedAssets[i] = balancer.PoolAsset{
			Token:  sdk.NewCoin(a.Token.Denom, a.Token.Amount),
			Weight: a.Weight,
		}
	}
	return &balancer.Pool{
		Address:     bp.Address,
		Id:          bp.Id,
		PoolParams:  bp.PoolParams,
		TotalShares: sdk.NewCoin(bp.TotalShares.Denom, bp.TotalShares.Amount),
		PoolAssets:  copiedAssets,
		TotalWeight: bp.TotalWeight,
	}
}

// AssertGammPoolInvariants verifies:
//   - gammkeeper.PoolAccountInvariant passes globally (pool bank account >= pool liquidity).
//   - BankKeeper.GetSupply("gamm/pool/{id}") == pool.GetTotalShares().
//   - Pool total shares > 0 and every pool asset has positive liquidity and positive weight.
//   - For Balancer pools, sum of asset weights equals pool.GetTotalWeight().
func AssertGammPoolInvariants(t testing.TB, bbApp *app.App, ctx sdk.Context, poolID uint64) {
	t.Helper()
	rctx := readCtx(ctx)

	msg, broken := gammkeeper.PoolAccountInvariant(bbApp.GammKeeper, bbApp.BankKeeper)(rctx)
	require.False(t, broken, "gamm PoolAccountInvariant broken: %s", msg)

	pool, err := bbApp.GammKeeper.GetPoolAndPoke(rctx, poolID)
	require.NoError(t, err, "GAMM pool %d not found", poolID)

	totalShares := pool.GetTotalShares()
	require.True(t, totalShares.IsPositive(),
		"GAMM pool %d total shares must be positive, got %s", poolID, totalShares)

	shareDenom := gammtypes.GetPoolShareDenom(poolID)
	shareSupply := bbApp.BankKeeper.GetSupply(rctx, shareDenom).Amount
	require.True(t, shareSupply.Equal(totalShares),
		"GAMM pool %d share supply mismatch: bank supply(%s)=%s != pool.GetTotalShares()=%s",
		poolID, shareDenom, shareSupply, totalShares)

	liquidity := pool.GetTotalPoolLiquidity(rctx)
	require.NotEmpty(t, liquidity, "GAMM pool %d must have non-empty liquidity", poolID)
	for _, coin := range liquidity {
		require.True(t, coin.Amount.IsPositive(),
			"GAMM pool %d asset %s liquidity must be positive, got %s", poolID, coin.Denom, coin.Amount)
	}

	if bp, ok := pool.(*balancer.Pool); ok {
		require.True(t, bp.GetTotalWeight().IsPositive(),
			"GAMM Balancer pool %d total weight must be positive, got %s", poolID, bp.GetTotalWeight())
		assets := bp.GetAllPoolAssets()
		require.GreaterOrEqual(t, len(assets), 2,
			"GAMM Balancer pool %d must have at least 2 assets, got %d", poolID, len(assets))
		weightSum := sdkmath.ZeroInt()
		for _, a := range assets {
			require.True(t, a.Weight.IsPositive(),
				"GAMM Balancer pool %d asset %s weight must be positive, got %s", poolID, a.Token.Denom, a.Weight)
			require.True(t, a.Token.Amount.IsPositive(),
				"GAMM Balancer pool %d asset %s balance must be positive, got %s", poolID, a.Token.Denom, a.Token.Amount)
			weightSum = weightSum.Add(a.Weight)
		}
		require.True(t, weightSum.Equal(bp.GetTotalWeight()),
			"GAMM Balancer pool %d sum(asset weights)=%s != TotalWeight=%s",
			poolID, weightSum, bp.GetTotalWeight())
	}
}

// AssertConstantProductNonDecreasing verifies that a Balancer pool's weighted
// invariant prod(balance_i ^ w_i) did not decrease across a swap.
// Uses exact big.Int exponentiation after GCD-reducing asset weights whenever
// the reduced weights fit comfortably (e.g. 50/50, 80/20, 60/40 pools), and
// high-precision log-sum fallback for arbitrary large coprime weights.
func AssertConstantProductNonDecreasing(t testing.TB, before, after *balancer.Pool) {
	t.Helper()
	require.NotNil(t, before, "before pool snapshot must not be nil")
	require.NotNil(t, after, "after pool snapshot must not be nil")

	beforeAssets := before.GetAllPoolAssets()
	afterAssets := after.GetAllPoolAssets()
	require.Equal(t, len(beforeAssets), len(afterAssets),
		"pool %d asset count changed across swap: %d -> %d", before.Id, len(beforeAssets), len(afterAssets))

	// Compute GCD of all weights so scaled weights (e.g. w * 2^30) reduce to small exact integers.
	g := new(big.Int).Set(beforeAssets[0].Weight.BigInt())
	for i := 1; i < len(beforeAssets); i++ {
		g.GCD(nil, nil, g, beforeAssets[i].Weight.BigInt())
	}
	require.Positive(t, g.Sign(), "pool %d weights GCD must be positive", before.Id)

	canUseExact := true
	reducedWeights := make([]*big.Int, len(beforeAssets))
	for i := range beforeAssets {
		require.Equal(t, beforeAssets[i].Token.Denom, afterAssets[i].Token.Denom,
			"pool %d asset %d denom mismatch: %s vs %s", before.Id, i, beforeAssets[i].Token.Denom, afterAssets[i].Token.Denom)
		require.True(t, beforeAssets[i].Weight.Equal(afterAssets[i].Weight),
			"pool %d asset %s weight changed across swap", before.Id, beforeAssets[i].Token.Denom)
		rw := new(big.Int).Div(beforeAssets[i].Weight.BigInt(), g)
		reducedWeights[i] = rw
		if !rw.IsInt64() || rw.Int64() > 32 {
			canUseExact = false
		}
	}

	if canUseExact {
		prodBefore := big.NewInt(1)
		prodAfter := big.NewInt(1)
		for i := range beforeAssets {
			exp := reducedWeights[i]
			termBefore := new(big.Int).Exp(beforeAssets[i].Token.Amount.BigInt(), exp, nil)
			termAfter := new(big.Int).Exp(afterAssets[i].Token.Amount.BigInt(), exp, nil)
			prodBefore.Mul(prodBefore, termBefore)
			prodAfter.Mul(prodAfter, termAfter)
		}
		require.GreaterOrEqual(t, prodAfter.Cmp(prodBefore), 0,
			"pool %d constant product invariant decreased across swap: before=%s, after=%s (assets before=%v, after=%v)",
			before.Id, prodBefore.String(), prodAfter.String(), beforeAssets, afterAssets)
		return
	}

	// Fallback for large coprime weights: compare sum(w_i * ln(amount_i)).
	var logBefore, logAfter float64
	for i := range beforeAssets {
		w, _ := new(big.Float).SetInt(reducedWeights[i]).Float64()
		bVal, _ := new(big.Float).SetInt(beforeAssets[i].Token.Amount.BigInt()).Float64()
		aVal, _ := new(big.Float).SetInt(afterAssets[i].Token.Amount.BigInt()).Float64()
		logBefore += w * math.Log(bVal)
		logAfter += w * math.Log(aVal)
	}
	require.GreaterOrEqual(t, logAfter, logBefore-1e-9,
		"pool %d weighted log-product invariant decreased: before=%.12f, after=%.12f",
		before.Id, logBefore, logAfter)
}

// AssertBankSupplyConservation verifies that across EVERY account and EVERY
// denomination in x/bank, the sum of all account balances equals BankKeeper.GetSupply(denom),
// and no zero or negative balances exist in storage.
func AssertBankSupplyConservation(t testing.TB, bbApp *app.App, ctx sdk.Context) {
	t.Helper()
	rctx := readCtx(ctx)

	sumByDenom := make(map[string]sdkmath.Int)
	bbApp.BankKeeper.IterateAllBalances(rctx, func(addr sdk.AccAddress, coin sdk.Coin) bool {
		require.True(t, coin.Amount.IsPositive(),
			"x/bank stored non-positive balance for addr %s denom %s: %s", addr, coin.Denom, coin.Amount)
		if prev, ok := sumByDenom[coin.Denom]; ok {
			sumByDenom[coin.Denom] = prev.Add(coin.Amount)
		} else {
			sumByDenom[coin.Denom] = coin.Amount
		}
		return false
	})

	supplyByDenom := make(map[string]sdkmath.Int)
	bbApp.BankKeeper.IterateTotalSupply(rctx, func(coin sdk.Coin) bool {
		require.True(t, coin.Amount.IsPositive(),
			"x/bank stored non-positive total supply for denom %s: %s", coin.Denom, coin.Amount)
		supplyByDenom[coin.Denom] = coin.Amount
		return false
	})

	for denom, supply := range supplyByDenom {
		sum, ok := sumByDenom[denom]
		if !ok {
			sum = sdkmath.ZeroInt()
		}
		require.True(t, supply.Equal(sum),
			"x/bank supply conservation violated for denom %s: GetSupply=%s != sum(account balances)=%s",
			denom, supply, sum)
	}
	for denom, sum := range sumByDenom {
		supply, ok := supplyByDenom[denom]
		if !ok {
			supply = sdkmath.ZeroInt()
		}
		require.True(t, sum.Equal(supply),
			"x/bank supply conservation violated for denom %s: sum(account balances)=%s != GetSupply=%s",
			denom, sum, supply)
	}
}

// AssertEVMCosmosBalanceParity verifies:
//  1. 9-decimal ubadge <-> 18-decimal abadge conversion factor is 1e9.
//  2. x/precisebank reserve solvency: sum(all fractional balances) + remainder ==
//     precisebank_module_account_ubadge * 1e9, with every fractional balance in (0, 1e9)
//     and remainder in [0, 1e9).
//  3. For every address in addrs, EVMKeeper.Balance(addr) ==
//     BankKeeper.GetBalance(addr, ubadge) * 1e9 + PreciseBankKeeper.GetFractionalBalance(addr).
func AssertEVMCosmosBalanceParity(t testing.TB, bbApp *app.App, ctx sdk.Context, addrs ...sdk.AccAddress) {
	t.Helper()
	rctx := readCtx(ctx)

	factor := precisebanktypes.ConversionFactor()
	require.Equal(t, sdkmath.NewInt(1_000_000_000), factor,
		"expected 9-decimal ubadge -> 18-decimal abadge conversion factor 1e9, got %s", factor)

	sumFrac := sdkmath.ZeroInt()
	bbApp.PreciseBankKeeper.IterateFractionalBalances(rctx, func(addr sdk.AccAddress, amount sdkmath.Int) bool {
		require.True(t, amount.IsPositive() && amount.LT(factor),
			"x/precisebank invalid fractional balance for %s: %s (must be in (0, %s))", addr, amount, factor)
		sumFrac = sumFrac.Add(amount)
		return false
	})

	keeperSum := bbApp.PreciseBankKeeper.GetTotalSumFractionalBalances(rctx)
	require.True(t, sumFrac.Equal(keeperSum),
		"x/precisebank fractional sum mismatch: iterated=%s != GetTotalSumFractionalBalances=%s", sumFrac, keeperSum)

	remainder := bbApp.PreciseBankKeeper.GetRemainderAmount(rctx)
	require.True(t, !remainder.IsNegative() && remainder.LT(factor),
		"x/precisebank invalid remainder amount: %s (must be in [0, %s))", remainder, factor)

	reserveAddr := authtypes.NewModuleAddress(precisebanktypes.ModuleName)
	reserveInt := bbApp.BankKeeper.GetBalance(rctx, reserveAddr, precisebanktypes.IntegerCoinDenom()).Amount
	expectedBacked := reserveInt.Mul(factor)
	require.True(t, sumFrac.Add(remainder).Equal(expectedBacked),
		"x/precisebank reserve insolvent: sumFractional(%s) + remainder(%s) != reserveInt(%s) * factor(%s) (%s)",
		sumFrac, remainder, reserveInt, factor, expectedBacked)

	for _, addr := range addrs {
		bankUbadge := bbApp.BankKeeper.GetBalance(rctx, addr, appparams.BaseCoinUnit).Amount
		frac := bbApp.PreciseBankKeeper.GetFractionalBalance(rctx, addr)
		require.True(t, !frac.IsNegative() && frac.LT(factor),
			"address %s fractional balance out of bounds: %s", addr, frac)

		expectedWei := bankUbadge.Mul(factor).Add(frac)
		evmAddr := ethcommon.BytesToAddress(addr.Bytes())
		evmRes, err := bbApp.EVMKeeper.Balance(rctx, &evmtypes.QueryBalanceRequest{Address: evmAddr.Hex()})
		require.NoError(t, err, "EVMKeeper.Balance failed for %s (%s)", addr, evmAddr.Hex())
		require.Equal(t, expectedWei.String(), evmRes.Balance,
			"EVM <-> Cosmos balance parity violated for %s (%s): EVM=%s != bank(%s)*1e9 + frac(%s) = %s",
			addr, evmAddr.Hex(), evmRes.Balance, bankUbadge, frac, expectedWei)
	}
}

// AssertIBCRateLimitInvariants verifies x/ibc-rate-limit state invariants on bbApp.
func AssertIBCRateLimitInvariants(t testing.TB, bbApp *app.App, ctx sdk.Context) {
	t.Helper()
	rctx := readCtx(ctx)
	storeKey := bbApp.GetKey(ratelimittypes.StoreKey)
	require.NotNil(t, storeKey, "ibc-rate-limit store key not found on app")
	params := bbApp.IBCRateLimitKeeper.GetParams(rctx)
	AssertIBCRateLimitInvariantsOnStore(t, bbApp.AppCodec(), rctx.KVStore(storeKey), rctx, params)
}

// AssertIBCRateLimitInvariantsOnStore verifies all x/ibc-rate-limit invariants
// directly on any KVStore (usable both on full *app.App and standalone keeper tests):
//   - No nil/underflowed flows or negative address transfer counts/amounts.
//   - No future-dated window starts; all window durations positive.
//   - For every active (non-expired) window matching a configured RateLimitConfig:
//   - |NetFlow| <= SupplyShiftLimit.MaxAmount
//   - TransferCount <= AddressLimit.MaxTransfers and TotalAmount <= AddressLimit.MaxAmount
//   - len(UniqueSenders) <= UniqueSenderLimit.MaxUniqueSenders (and zero duplicates)
//   - Every pending-send and pending-receive record is well-formed (8 bytes, non-negative,
//     not future-dated relative to the block clock).
func AssertIBCRateLimitInvariantsOnStore(
	t testing.TB,
	cdc codec.BinaryCodec,
	store storetypes.KVStore,
	ctx sdk.Context,
	params ratelimittypes.Params,
) {
	t.Helper()

	clockNow := func(tf ratelimittypes.TimeframeType) int64 {
		if tf == ratelimittypes.TimeframeType_TIMEFRAME_TYPE_BLOCK {
			return ctx.BlockHeight()
		}
		return ctx.BlockTime().Unix()
	}

	// 1. Validate all ChannelFlowWindow records (prefix 0x02).
	flowWindows := make(map[string]ratelimittypes.ChannelFlowWindow)
	{
		it := storetypes.KVStorePrefixIterator(store, ratelimittypes.KeyPrefixChannelFlowWindow)
		defer it.Close()
		for ; it.Valid(); it.Next() {
			var w ratelimittypes.ChannelFlowWindow
			cdc.MustUnmarshal(it.Value(), &w)
			suffix := string(it.Key()[len(ratelimittypes.KeyPrefixChannelFlowWindow):])
			require.Greater(t, w.WindowDuration, int64(0),
				"ibc-rate-limit flow window %q has non-positive duration %d", suffix, w.WindowDuration)
			require.GreaterOrEqual(t, w.WindowStart, int64(0),
				"ibc-rate-limit flow window %q has negative WindowStart %d", suffix, w.WindowStart)
			flowWindows[suffix] = w

			if parts := strings.Split(suffix, "|"); len(parts) == 4 {
				if tfInt, err := strconv.Atoi(parts[2]); err == nil {
					now := clockNow(ratelimittypes.TimeframeType(tfInt))
					require.LessOrEqual(t, w.WindowStart, now,
						"ibc-rate-limit flow window %q starts in the future (%d > %d)", suffix, w.WindowStart, now)
				}
			}
		}
	}

	// 2. Validate all ChannelFlow records (prefix 0x01) and cap compliance on active windows.
	{
		it := storetypes.KVStorePrefixIterator(store, ratelimittypes.KeyPrefixChannelFlow)
		defer it.Close()
		for ; it.Valid(); it.Next() {
			var flow ratelimittypes.ChannelFlow
			cdc.MustUnmarshal(it.Value(), &flow)
			suffix := string(it.Key()[len(ratelimittypes.KeyPrefixChannelFlow):])
			require.False(t, flow.NetFlow.IsNil(),
				"ibc-rate-limit ChannelFlow %q has nil NetFlow", suffix)

			parts := strings.Split(suffix, "|")
			if len(parts) != 4 {
				continue
			}
			channelID, denom := parts[0], parts[1]
			tfInt, err1 := strconv.Atoi(parts[2])
			dur, err2 := strconv.ParseInt(parts[3], 10, 64)
			if err1 != nil || err2 != nil {
				continue
			}
			tfType := ratelimittypes.TimeframeType(tfInt)

			// Check active window cap against matching config.
			w, hasWindow := flowWindows[suffix]
			if hasWindow && clockNow(tfType) < w.WindowStart+w.WindowDuration {
				cfg := params.FindMatchingConfig(channelID, denom)
				if cfg != nil {
					for _, limit := range cfg.SupplyShiftLimits {
						if limit.TimeframeType == tfType && limit.TimeframeDuration == dur && !limit.MaxAmount.IsZero() {
							require.True(t, flow.NetFlow.Abs().LTE(limit.MaxAmount),
								"ibc-rate-limit supply shift cap violated for %q: |NetFlow|=%s > MaxAmount=%s",
								suffix, flow.NetFlow.Abs(), limit.MaxAmount)
						}
					}
				}
			}
		}
	}

	// 3. Validate UniqueSenders windows (0x04), legacy records (0x03), and v37 keyed count/member records (0x09, 0x0a).
	uniqueWindows := make(map[string]ratelimittypes.ChannelFlowWindow)
	{
		it := storetypes.KVStorePrefixIterator(store, ratelimittypes.KeyPrefixUniqueSendersWindow)
		defer it.Close()
		for ; it.Valid(); it.Next() {
			var w ratelimittypes.ChannelFlowWindow
			cdc.MustUnmarshal(it.Value(), &w)
			suffix := string(it.Key()[len(ratelimittypes.KeyPrefixUniqueSendersWindow):])
			require.Greater(t, w.WindowDuration, int64(0),
				"ibc-rate-limit unique senders window %q has non-positive duration", suffix)
			uniqueWindows[suffix] = w
		}
	}
	{
		it := storetypes.KVStorePrefixIterator(store, ratelimittypes.KeyPrefixUniqueSenders)
		defer it.Close()
		for ; it.Valid(); it.Next() {
			var us ratelimittypes.UniqueSenders
			cdc.MustUnmarshal(it.Value(), &us)
			suffix := string(it.Key()[len(ratelimittypes.KeyPrefixUniqueSenders):])
			seen := make(map[string]bool, len(us.Senders))
			for _, s := range us.Senders {
				require.False(t, seen[s], "ibc-rate-limit duplicate unique sender %q in %q", s, suffix)
				seen[s] = true
			}

			parts := strings.Split(suffix, "|")
			if len(parts) == 4 {
				channelID, denom := parts[0], parts[1]
				tfInt, err1 := strconv.Atoi(parts[2])
				dur, err2 := strconv.ParseInt(parts[3], 10, 64)
				if err1 == nil && err2 == nil {
					tfType := ratelimittypes.TimeframeType(tfInt)
					w, hasWindow := uniqueWindows[suffix]
					if hasWindow && clockNow(tfType) < w.WindowStart+w.WindowDuration {
						if cfg := params.FindMatchingConfig(channelID, denom); cfg != nil {
							for _, limit := range cfg.UniqueSenderLimits {
								if limit.TimeframeType == tfType && limit.TimeframeDuration == dur && limit.MaxUniqueSenders > 0 {
									require.LessOrEqual(t, int64(len(us.Senders)), limit.MaxUniqueSenders,
										"ibc-rate-limit unique senders cap violated for %q: %d > %d",
										suffix, len(us.Senders), limit.MaxUniqueSenders)
								}
							}
						}
					}
				}
			}
		}
	}
	{
		it := storetypes.KVStorePrefixIterator(store, ratelimittypes.KeyPrefixUniqueSenderCount)
		defer it.Close()
		for ; it.Valid(); it.Next() {
			suffix := string(it.Key()[len(ratelimittypes.KeyPrefixUniqueSenderCount):])
			winStart, winDur, count, ok := ratelimittypes.DecodeUniqueSenderMeta(it.Value())
			require.True(t, ok, "ibc-rate-limit UniqueSenderCount %q has malformed metadata", suffix)
			require.Greater(t, winDur, int64(0),
				"ibc-rate-limit UniqueSenderCount %q has non-positive duration %d", suffix, winDur)
			require.GreaterOrEqual(t, winStart, int64(0),
				"ibc-rate-limit UniqueSenderCount %q has negative windowStart %d", suffix, winStart)

			if w, hasWindow := uniqueWindows[suffix]; hasWindow {
				require.Equal(t, w.WindowStart, winStart,
					"ibc-rate-limit UniqueSenderCount %q windowStart mismatch with 0x04", suffix)
				require.Equal(t, w.WindowDuration, winDur,
					"ibc-rate-limit UniqueSenderCount %q windowDuration mismatch with 0x04", suffix)
			}

			parts := strings.Split(suffix, "|")
			if len(parts) == 4 {
				channelID, denom := parts[0], parts[1]
				tfInt, err1 := strconv.Atoi(parts[2])
				dur, err2 := strconv.ParseInt(parts[3], 10, 64)
				if err1 == nil && err2 == nil {
					tfType := ratelimittypes.TimeframeType(tfInt)
					memberPrefix := ratelimittypes.UniqueSenderMemberWindowPrefix(channelID, denom, int32(tfType), dur, winStart)
					var actualCount uint64
					mit := storetypes.KVStorePrefixIterator(store, memberPrefix)
					for ; mit.Valid(); mit.Next() {
						actualCount++
					}
					mit.Close()
					require.Equal(t, count, actualCount,
						"ibc-rate-limit UniqueSenderCount %q count=%d does not match active member markers=%d",
						suffix, count, actualCount)

					if clockNow(tfType) < winStart+winDur {
						if cfg := params.FindMatchingConfig(channelID, denom); cfg != nil {
							for _, limit := range cfg.UniqueSenderLimits {
								if limit.TimeframeType == tfType && limit.TimeframeDuration == dur && limit.MaxUniqueSenders > 0 {
									require.LessOrEqual(t, int64(count), limit.MaxUniqueSenders,
										"ibc-rate-limit unique senders cap violated for %q: %d > %d",
										suffix, count, limit.MaxUniqueSenders)
								}
							}
						}
					}
				}
			}
		}
	}

	// 4. Validate AddressTransferWindow (0x06) and AddressTransferData (0x05).
	addrWindows := make(map[string]ratelimittypes.ChannelFlowWindow)
	{
		it := storetypes.KVStorePrefixIterator(store, ratelimittypes.KeyPrefixAddressTransferWindow)
		defer it.Close()
		for ; it.Valid(); it.Next() {
			var w ratelimittypes.ChannelFlowWindow
			cdc.MustUnmarshal(it.Value(), &w)
			suffix := string(it.Key()[len(ratelimittypes.KeyPrefixAddressTransferWindow):])
			require.Greater(t, w.WindowDuration, int64(0),
				"ibc-rate-limit address window %q has non-positive duration", suffix)
			require.GreaterOrEqual(t, w.WindowStart, int64(0),
				"ibc-rate-limit address window %q has negative WindowStart", suffix)
			addrWindows[suffix] = w
		}
	}
	{
		it := storetypes.KVStorePrefixIterator(store, ratelimittypes.KeyPrefixAddressTransferData)
		defer it.Close()
		for ; it.Valid(); it.Next() {
			var data ratelimittypes.AddressTransferData
			cdc.MustUnmarshal(it.Value(), &data)
			suffix := string(it.Key()[len(ratelimittypes.KeyPrefixAddressTransferData):])

			require.GreaterOrEqual(t, data.TransferCount, int64(0),
				"ibc-rate-limit AddressTransferData %q underflowed TransferCount: %d", suffix, data.TransferCount)
			require.False(t, data.TotalAmount.IsNil(),
				"ibc-rate-limit AddressTransferData %q has nil TotalAmount", suffix)
			require.False(t, data.TotalAmount.IsNegative(),
				"ibc-rate-limit AddressTransferData %q underflowed TotalAmount: %s", suffix, data.TotalAmount)
			if data.TransferCount == 0 {
				require.True(t, data.TotalAmount.IsZero(),
					"ibc-rate-limit AddressTransferData %q has TransferCount=0 but non-zero TotalAmount=%s",
					suffix, data.TotalAmount)
			}

			parts := strings.Split(suffix, "|")
			if len(parts) == 5 {
				channelID, denom := parts[1], parts[2]
				tfInt, err1 := strconv.Atoi(parts[3])
				dur, err2 := strconv.ParseInt(parts[4], 10, 64)
				if err1 == nil && err2 == nil {
					tfType := ratelimittypes.TimeframeType(tfInt)
					w, hasWindow := addrWindows[suffix]
					if hasWindow && clockNow(tfType) < w.WindowStart+w.WindowDuration {
						if cfg := params.FindMatchingConfig(channelID, denom); cfg != nil {
							for _, limit := range cfg.AddressLimits {
								if limit.TimeframeType == tfType && limit.TimeframeDuration == dur {
									if limit.MaxTransfers > 0 {
										require.LessOrEqual(t, data.TransferCount, limit.MaxTransfers,
											"ibc-rate-limit address transfer count cap violated for %q: %d > %d",
											suffix, data.TransferCount, limit.MaxTransfers)
									}
									if !limit.MaxAmount.IsZero() {
										require.True(t, data.TotalAmount.LTE(limit.MaxAmount),
											"ibc-rate-limit address amount cap violated for %q: %s > %s",
											suffix, data.TotalAmount, limit.MaxAmount)
									}
								}
							}
						}
					}
				}
			}
		}
	}

	// 5. Validate PendingSend (0x07) and PendingReceive (0x08) records.
	for _, pendingPrefix := range []struct {
		name   string
		prefix []byte
	}{
		{"pending-send", ratelimittypes.KeyPrefixPendingSend},
		{"pending-receive", ratelimittypes.KeyPrefixPendingReceive},
	} {
		it := storetypes.KVStorePrefixIterator(store, pendingPrefix.prefix)
		for ; it.Valid(); it.Next() {
			val := it.Value()
			keySuffix := string(it.Key()[len(pendingPrefix.prefix):])
			require.Len(t, val, 8,
				"ibc-rate-limit %s record %q has invalid value length %d (expected 8)",
				pendingPrefix.name, keySuffix, len(val))
			ws := int64(sdk.BigEndianToUint64(val))
			require.GreaterOrEqual(t, ws, int64(0),
				"ibc-rate-limit %s record %q has negative windowStart %d", pendingPrefix.name, keySuffix, ws)
			// Key format: port|channel|seq|scope|timeframeType|timeframeDuration
			parts := strings.Split(keySuffix, "|")
			if len(parts) == 6 {
				if tfInt, err := strconv.Atoi(parts[4]); err == nil {
					now := clockNow(ratelimittypes.TimeframeType(tfInt))
					require.LessOrEqual(t, ws, now,
						"ibc-rate-limit %s record %q has future windowStart %d > now %d",
						pendingPrefix.name, keySuffix, ws, now)
				}
			}
		}
		it.Close()
	}
}

// AssertAllCoreInvariants is a one-call meta-invariant checker verifying all
// enabled core invariants across x/tokenization, x/gamm, x/bank, x/evm +
// x/precisebank, and x/ibc-rate-limit.
func AssertAllCoreInvariants(t testing.TB, bbApp *app.App, ctx sdk.Context, opts InvariantOptions) {
	t.Helper()
	rctx := readCtx(ctx)

	// 1. Tokenization invariants (supply conservation + backed/wrapper escrow solvency).
	checkedCollections := make(map[string]bool)
	for _, cid := range opts.CollectionIDs {
		key := cid.String()
		if checkedCollections[key] {
			continue
		}
		checkedCollections[key] = true
		AssertTokenizationSupplyConservation(t, bbApp, rctx, cid)
		AssertBackedAndWrapperEscrowSolvency(t, bbApp, rctx, cid)
	}
	if opts.CheckAllCollections {
		for _, coll := range bbApp.TokenizationKeeper.GetCollectionsFromStore(rctx) {
			key := coll.CollectionId.String()
			if checkedCollections[key] {
				continue
			}
			checkedCollections[key] = true
			AssertTokenizationSupplyConservation(t, bbApp, rctx, coll.CollectionId)
			AssertBackedAndWrapperEscrowSolvency(t, bbApp, rctx, coll.CollectionId)
		}
	}

	// 2. GAMM pool invariants.
	checkedPools := make(map[uint64]bool)
	for _, pid := range opts.PoolIDs {
		if checkedPools[pid] {
			continue
		}
		checkedPools[pid] = true
		AssertGammPoolInvariants(t, bbApp, rctx, pid)
	}
	if opts.CheckAllPools {
		pools, err := bbApp.GammKeeper.GetPoolsAndPoke(rctx)
		require.NoError(t, err, "failed to enumerate GAMM pools")
		for _, p := range pools {
			pid := p.GetId()
			if checkedPools[pid] {
				continue
			}
			checkedPools[pid] = true
			AssertGammPoolInvariants(t, bbApp, rctx, pid)
		}
	}

	// 3. Bank supply conservation.
	if !opts.SkipBankSupply {
		AssertBankSupplyConservation(t, bbApp, rctx)
	}

	// 4. EVM <-> Cosmos + precisebank parity.
	if !opts.SkipEVMParity {
		AssertEVMCosmosBalanceParity(t, bbApp, rctx, opts.EVMParityAddrs...)
	}

	// 5. IBC rate limit invariants.
	if !opts.SkipIBCRateLimit {
		AssertIBCRateLimitInvariants(t, bbApp, rctx)
	}
}
