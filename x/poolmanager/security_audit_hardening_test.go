package poolmanager_test

import (
	"fmt"
	"math"
	"strings"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	poolmanagerKeeper "github.com/bitbadges/bitbadgeschain/x/poolmanager"
	"github.com/bitbadges/bitbadgeschain/x/poolmanager/client"
	"github.com/bitbadges/bitbadgeschain/x/poolmanager/types"
)

// TestSecurity_H10_RouteAndSplitRouteBoundsAndCanonicalDedup verifies CHAIN-H10 & CHAIN-M4 in poolmanager.
func (s *KeeperTestSuite) TestSecurity_H10_RouteAndSplitRouteBoundsAndCanonicalDedup() {
	// 1. MaxRoutes = 10 enforced on SwapAmountInRoutes and SwapAmountOutRoutes.
	tooManyIn := make(types.SwapAmountInRoutes, types.MaxRoutes+1)
	tooManyOut := make(types.SwapAmountOutRoutes, types.MaxRoutes+1)
	for i := range tooManyIn {
		tooManyIn[i] = types.SwapAmountInRoute{PoolId: uint64(i + 1), TokenOutDenom: "uatom"}
		tooManyOut[i] = types.SwapAmountOutRoute{PoolId: uint64(i + 1), TokenInDenom: "uatom"}
	}
	s.Require().Error(tooManyIn.Validate(), "more than MaxRoutes must fail SwapAmountInRoutes.Validate()")
	s.Require().Error(tooManyOut.Validate(), "more than MaxRoutes must fail SwapAmountOutRoutes.Validate()")

	// Exactly MaxRoutes passes.
	s.Require().NoError(tooManyIn[:types.MaxRoutes].Validate())
	s.Require().NoError(tooManyOut[:types.MaxRoutes].Validate())

	// 2. MaxSplitRoutes = 16 enforced on SwapAmountInSplitRoute and SwapAmountOutSplitRoute.
	tooManySplitIn := make([]types.SwapAmountInSplitRoute, types.MaxSplitRoutes+1)
	tooManySplitOut := make([]types.SwapAmountOutSplitRoute, types.MaxSplitRoutes+1)
	for i := range tooManySplitIn {
		tooManySplitIn[i] = types.SwapAmountInSplitRoute{
			Pools:         []types.SwapAmountInRoute{{PoolId: uint64(i + 1), TokenOutDenom: "uatom"}},
			TokenInAmount: osmomath.NewInt(100),
		}
		tooManySplitOut[i] = types.SwapAmountOutSplitRoute{
			Pools:          []types.SwapAmountOutRoute{{PoolId: uint64(i + 1), TokenInDenom: "uatom"}},
			TokenOutAmount: osmomath.NewInt(100),
		}
	}
	s.Require().Error(types.ValidateSwapAmountInSplitRoute(tooManySplitIn))
	s.Require().Error(types.ValidateSwapAmountOutSplitRoute(tooManySplitOut))
	s.Require().NoError(types.ValidateSwapAmountInSplitRoute(tooManySplitIn[:types.MaxSplitRoutes]))
	s.Require().NoError(types.ValidateSwapAmountOutSplitRoute(tooManySplitOut[:types.MaxSplitRoutes]))

	// 3. CHAIN-M4: SplitRoute TokenInAmount / TokenOutAmount must be > 0 (not nil, 0, or negative).
	for _, badAmt := range []osmomath.Int{{}, osmomath.ZeroInt(), osmomath.NewInt(-5)} {
		s.Require().Error(types.ValidateSwapAmountInSplitRoute([]types.SwapAmountInSplitRoute{
			{
				Pools:         []types.SwapAmountInRoute{{PoolId: 1, TokenOutDenom: "uatom"}},
				TokenInAmount: badAmt,
			},
		}), "non-positive/nil TokenInAmount must be rejected")
		s.Require().Error(types.ValidateSwapAmountOutSplitRoute([]types.SwapAmountOutSplitRoute{
			{
				Pools:          []types.SwapAmountOutRoute{{PoolId: 1, TokenInDenom: "uatom"}},
				TokenOutAmount: badAmt,
			},
		}), "non-positive/nil TokenOutAmount must be rejected")
	}

	// 4. O(N) canonical duplicate detection catches duplicates and does not collide distinct routes.
	dupSplit := []types.SwapAmountInSplitRoute{
		{Pools: []types.SwapAmountInRoute{{PoolId: 1, TokenOutDenom: "bar"}, {PoolId: 2, TokenOutDenom: "baz"}}, TokenInAmount: osmomath.NewInt(10)},
		{Pools: []types.SwapAmountInRoute{{PoolId: 1, TokenOutDenom: "bar"}, {PoolId: 2, TokenOutDenom: "baz"}}, TokenInAmount: osmomath.NewInt(20)},
	}
	s.Require().ErrorIs(types.ValidateSwapAmountInSplitRoute(dupSplit), types.ErrDuplicateRoutesNotAllowed)
}

// TestSecurity_M2_M3_TakerFeeKeyPrefixAndZeroShortCircuit verifies CHAIN-M2 and CHAIN-M3.
func (s *KeeperTestSuite) TestSecurity_M2_M3_TakerFeeKeyPrefixAndZeroShortCircuit() {
	s.SetupTest()

	// CHAIN-M2: KeyTakerFeeShareDenomAccrualForAllDenoms must include trailing KeySeparator
	// so prefix iteration for "uatom" never matches "uatom2".
	keyAtom := string(types.KeyTakerFeeShareDenomAccrualForAllDenoms("uatom"))
	keyAtom2Charged := string(types.KeyTakerFeeShareDenomAccrualForTakerFeeChargedDenom("uatom2", "abadge"))
	s.Require().True(strings.HasSuffix(keyAtom, types.KeySeparator), "all-denoms prefix key must end with KeySeparator")
	s.Require().False(strings.HasPrefix(keyAtom2Charged, keyAtom), "prefix for uatom must not match uatom2")

	// CHAIN-M3: TakerFeeSkim / processShareAgreements short-circuits when totalTakerFees is zero
	// even if share agreements exist (no unnecessary validation/writes).
	s.Require().NoError(s.App.PoolManagerKeeper.SetTakerFeeShareAgreementForDenom(s.Ctx, types.TakerFeeShareAgreement{
		Denom:       "foo",
		SkimPercent: osmomath.MustNewDecFromStr("0.6"),
		SkimAddress: s.TestAccs[0].String(),
	}))
	s.Require().NoError(s.App.PoolManagerKeeper.SetTakerFeeShareAgreementForDenom(s.Ctx, types.TakerFeeShareAgreement{
		Denom:       "bar",
		SkimPercent: osmomath.MustNewDecFromStr("0.6"),
		SkimAddress: s.TestAccs[1].String(),
	}))
	// Sum of skim percents = 1.2 > 1.0, but totalTakerFees is zero -> short-circuits cleanly!
	err := s.App.PoolManagerKeeper.TakerFeeSkim(s.Ctx, []string{"foo", "bar"}, sdk.Coins{})
	s.Require().NoError(err, "TakerFeeSkim with zero totalTakerFees must short-circuit cleanly")

	// With non-zero taker fees, sum > 1.0 still errors as expected.
	err = s.App.PoolManagerKeeper.TakerFeeSkim(s.Ctx, []string{"foo", "bar"}, sdk.NewCoins(sdk.NewInt64Coin("abadge", 100)))
	s.Require().Error(err, "TakerFeeSkim with non-zero fees and skim > 1.0 must fail")
}

// TestSecurity_M4_EstimateTradeBasedOnPriceImpactLargeInt verifies CHAIN-M4:
// Amounts exceeding math.MaxInt64 must not panic inside calculatePriceDeviation (NewDecFromInt vs Int64).
func (s *KeeperTestSuite) TestSecurity_M4_EstimateTradeBasedOnPriceImpactLargeInt() {
	s.SetupTest()

	creator := s.TestAccs[0]
	// Create a pool with liquidity > math.MaxInt64 so binary search tests amounts > math.MaxInt64.
	hugeAmt := osmomath.NewIntFromUint64(math.MaxUint64).MulRaw(100)
	s.FundAcc(creator, sdk.NewCoins(
		sdk.NewInt64Coin("abadge", 10_000_000_000_000),
		sdk.NewCoin("hugeA", hugeAmt.MulRaw(2)),
		sdk.NewCoin("hugeB", hugeAmt.MulRaw(2)),
	))
	poolID := s.PrepareBalancerPoolWithCoins(
		sdk.NewCoin("hugeA", hugeAmt),
		sdk.NewCoin("hugeB", hugeAmt),
	)

	querier := client.NewQuerier(&s.App.PoolManagerKeeper)
	s.Require().NotPanics(func() {
		_, err := querier.EstimateTradeBasedOnPriceImpact(s.Ctx, types.EstimateTradeBasedOnPriceImpactRequest{
			PoolId:         poolID,
			FromCoin:       sdk.NewCoin("hugeA", hugeAmt.QuoRaw(10)),
			ToCoinDenom:    "hugeB",
			MaxPriceImpact: osmomath.MustNewDecFromStr("0.05"),
			ExternalPrice:  osmomath.ZeroDec(),
		})
		s.Require().NoError(err, fmt.Sprintf("EstimateTradeBasedOnPriceImpact must handle amounts > MaxInt64 without panicking"))
	})
}

// TestCalculatePriceDeviationLargeAmount directly verifies calculatePriceDeviation with
// 18-decimal token amounts exceeding math.MaxInt64 (>= 1e19).
func (s *KeeperTestSuite) TestCalculatePriceDeviationLargeAmount() {
	fromAmt, ok := osmomath.NewIntFromString("10000000000000000000") // 1e19 > math.MaxInt64
	s.Require().True(ok)
	outAmt, ok := osmomath.NewIntFromString("4000000000000000000") // 4e18
	s.Require().True(ok)
	spotPrice := osmomath.NewDec(2)

	var deviation osmomath.Dec
	s.Require().NotPanics(func() {
		deviation = poolmanagerKeeper.CalculatePriceDeviation(
			sdk.NewCoin("hugeA", fromAmt),
			sdk.NewCoin("hugeB", outAmt),
			spotPrice,
		)
	})
	// currTradePrice = 1e19 / 4e18 = 2.5; |2.5 - 2| / 2 = 0.25
	s.Require().Equal(osmomath.MustNewDecFromStr("0.25"), deviation)
}
