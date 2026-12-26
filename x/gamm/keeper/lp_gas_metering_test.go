package keeper_test

import (
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	"github.com/bitbadges/bitbadgeschain/x/gamm/poolmodels/balancer"
	"github.com/bitbadges/bitbadgeschain/x/gamm/types"
)

func (s *KeeperTestSuite) TestSingleAssetLPKeeperGasMetering() {
	s.SetupTest()

	poolAssets := []balancer.PoolAsset{
		{Token: sdk.NewInt64Coin("foo", 1_000_000), Weight: osmomath.NewInt(1)},
		{Token: sdk.NewInt64Coin("bar", 1_000_000), Weight: osmomath.NewInt(1)},
	}
	poolParams := balancer.PoolParams{
		SwapFee: osmomath.MustNewDecFromStr("0.003"),
		ExitFee: osmomath.ZeroDec(),
	}
	fundCoins := sdk.NewCoins(
		sdk.NewInt64Coin("foo", 10_000_000),
		sdk.NewInt64Coin("bar", 10_000_000),
	)
	poolID := s.prepareCustomBalancerPool(fundCoins, poolAssets, poolParams)
	sender := s.TestAccs[0]

	measureGas := func(fn func(ctx sdk.Context)) uint64 {
		meter := storetypes.NewGasMeter(10_000_000)
		ctx := s.Ctx.WithGasMeter(meter)
		fn(ctx)
		return meter.GasConsumed()
	}

	// JoinSwapExactAmountIn (backing MsgJoinSwapExternAmountIn)
	joinInGas := measureGas(func(ctx sdk.Context) {
		sharesOut, err := s.App.GammKeeper.JoinSwapExactAmountIn(
			ctx, sender, poolID, sdk.NewCoins(sdk.NewInt64Coin("foo", 10_000)), osmomath.OneInt(),
		)
		s.Require().NoError(err)
		s.Require().True(sharesOut.IsPositive())
	})
	s.Require().GreaterOrEqual(joinInGas, uint64(types.BalancerGasFeeForSingleAssetLP))

	// JoinSwapShareAmountOut
	joinShareOutGas := measureGas(func(ctx sdk.Context) {
		tokenInAmt, err := s.App.GammKeeper.JoinSwapShareAmountOut(
			ctx, sender, poolID, "foo", types.OneShare, osmomath.NewInt(1_000_000),
		)
		s.Require().NoError(err)
		s.Require().True(tokenInAmt.IsPositive())
	})
	s.Require().GreaterOrEqual(joinShareOutGas, uint64(types.BalancerGasFeeForSingleAssetLP))

	// ExitSwapExactAmountOut (backing MsgExitSwapExternAmountOut)
	exitOutGas := measureGas(func(ctx sdk.Context) {
		sharesIn, err := s.App.GammKeeper.ExitSwapExactAmountOut(
			ctx, sender, poolID, sdk.NewInt64Coin("foo", 5_000), types.InitPoolSharesSupply,
		)
		s.Require().NoError(err)
		s.Require().True(sharesIn.IsPositive())
	})
	s.Require().GreaterOrEqual(exitOutGas, uint64(types.BalancerGasFeeForSingleAssetLP))

	// ExitSwapShareAmountIn
	exitShareInGas := measureGas(func(ctx sdk.Context) {
		tokenOutAmt, err := s.App.GammKeeper.ExitSwapShareAmountIn(
			ctx, sender, poolID, "foo", types.OneShare, osmomath.OneInt(),
		)
		s.Require().NoError(err)
		s.Require().True(tokenOutAmt.IsPositive())
	})
	s.Require().GreaterOrEqual(exitShareInGas, uint64(types.BalancerGasFeeForSwap))
}
