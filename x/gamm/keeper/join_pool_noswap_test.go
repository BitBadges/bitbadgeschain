package keeper_test

import (
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	"github.com/bitbadges/bitbadgeschain/x/gamm/poolmodels/balancer"
	"github.com/bitbadges/bitbadgeschain/x/gamm/poolmodels/stableswap"
	"github.com/bitbadges/bitbadgeschain/x/gamm/types"
)

func (s *KeeperTestSuite) TestJoinPoolNoSwapRejectsZeroShareRounding() {
	s.SetupTest()

	gammKeeper := s.App.GammKeeper
	poolmanagerKeeper := s.App.PoolManagerKeeper
	bankKeeper := s.App.BankKeeper

	creator := s.TestAccs[0]
	joiner := s.TestAccs[1]
	// Seed 3 * InitPoolSharesSupply of each asset so exiting InitPoolSharesSupply - 3 shares
	// organically leaves TotalShares = 3 and reserves = (300 bar, 300 foo).
	initialAssetAmt := types.InitPoolSharesSupply.MulRaw(3)
	s.FundAcc(creator, sdk.NewCoins(
		sdk.NewCoin("foo", initialAssetAmt),
		sdk.NewCoin("bar", initialAssetAmt),
	))
	s.FundAcc(joiner, defaultAcctFunds)

	// Create a balanced 2-asset pool with equal weights and zero fees.
	msg := balancer.NewMsgCreateBalancerPool(creator, balancer.PoolParams{
		SwapFee: osmomath.ZeroDec(),
		ExitFee: osmomath.ZeroDec(),
	}, []balancer.PoolAsset{
		{
			Weight: osmomath.NewInt(100),
			Token:  sdk.NewCoin("foo", initialAssetAmt),
		},
		{
			Weight: osmomath.NewInt(100),
			Token:  sdk.NewCoin("bar", initialAssetAmt),
		},
	})
	poolId, err := poolmanagerKeeper.CreatePool(s.Ctx, msg)
	s.Require().NoError(err)

	pool, err := gammKeeper.GetPoolAndPoke(s.Ctx, poolId)
	s.Require().NoError(err)

	// Exit all but 3 shares so TotalShares == 3 and pool reserves == (300 bar, 300 foo).
	exitShares := pool.GetTotalShares().SubRaw(3)
	_, err = gammKeeper.ExitPool(s.Ctx, creator, poolId, exitShares, sdk.Coins{})
	s.Require().NoError(err)

	pool, err = gammKeeper.GetPoolAndPoke(s.Ctx, poolId)
	s.Require().NoError(err)
	s.Require().Equal(osmomath.NewInt(3), pool.GetTotalShares())

	poolAddr := pool.GetAddress()
	poolBeforeLiq := pool.GetTotalPoolLiquidity(s.Ctx)
	poolBeforeBal := bankKeeper.GetAllBalances(s.Ctx, poolAddr)
	totalLiqBefore, err := gammKeeper.GetTotalLiquidity(s.Ctx)
	s.Require().NoError(err)
	s.Require().Equal(sdk.NewCoins(sdk.NewInt64Coin("bar", 300), sdk.NewInt64Coin("foo", 300)), poolBeforeLiq)
	s.Require().Equal(poolBeforeLiq, poolBeforeBal)
	s.Require().Equal(poolBeforeLiq, totalLiqBefore)

	joinerBalBefore := bankKeeper.GetAllBalances(s.Ctx, joiner)
	shareDenom := types.GetPoolShareDenom(poolId)

	// Attempt JoinPoolNoSwap with ShareOutAmount = 1 against TotalShares = 3.
	// shareRatio = 1/3 = 0.333333333333333333 -> needed = (100 bar, 100 foo) -> MaximalExactRatioJoin floors to 0 shares.
	tokensIn, sharesOut, err := gammKeeper.JoinPoolNoSwap(s.Ctx, joiner, poolId, osmomath.OneInt(), sdk.Coins{})
	s.Require().Error(err)
	s.Require().ErrorIs(err, types.ErrInvalidMathApprox)
	s.Require().True(tokensIn.IsZero())
	s.Require().True(sharesOut.IsZero())

	// Sender must lose zero coins and receive zero shares.
	s.Require().Equal(joinerBalBefore, bankKeeper.GetAllBalances(s.Ctx, joiner))
	s.Require().True(bankKeeper.GetBalance(s.Ctx, joiner, shareDenom).Amount.IsZero())

	// Pool assets, pool bank balance, total shares, and global TotalLiquidity must all be unchanged and equal.
	poolAfterFail, err := gammKeeper.GetPoolAndPoke(s.Ctx, poolId)
	s.Require().NoError(err)
	s.Require().Equal(osmomath.NewInt(3), poolAfterFail.GetTotalShares())
	s.Require().Equal(poolBeforeLiq, poolAfterFail.GetTotalPoolLiquidity(s.Ctx))
	s.Require().Equal(poolBeforeBal, bankKeeper.GetAllBalances(s.Ctx, poolAddr))
	totalLiqAfterFail, err := gammKeeper.GetTotalLiquidity(s.Ctx)
	s.Require().NoError(err)
	s.Require().Equal(totalLiqBefore, totalLiqAfterFail)

	// A positive join (ShareOutAmount = 3, doubling the pool) must succeed and preserve
	// PoolAssets == actualBalance == TotalLiquidity.
	tokensIn, sharesOut, err = gammKeeper.JoinPoolNoSwap(s.Ctx, joiner, poolId, osmomath.NewInt(3), sdk.Coins{})
	s.Require().NoError(err)
	s.Require().Equal(osmomath.NewInt(3), sharesOut)
	s.Require().Equal(sdk.NewCoins(sdk.NewInt64Coin("bar", 300), sdk.NewInt64Coin("foo", 300)), tokensIn)

	expectedAfter := sdk.NewCoins(sdk.NewInt64Coin("bar", 600), sdk.NewInt64Coin("foo", 600))
	poolAfterJoin, err := gammKeeper.GetPoolAndPoke(s.Ctx, poolId)
	s.Require().NoError(err)
	s.Require().Equal(osmomath.NewInt(6), poolAfterJoin.GetTotalShares())
	s.Require().Equal(expectedAfter, poolAfterJoin.GetTotalPoolLiquidity(s.Ctx))
	s.Require().Equal(expectedAfter, bankKeeper.GetAllBalances(s.Ctx, poolAddr))
	totalLiqAfterJoin, err := gammKeeper.GetTotalLiquidity(s.Ctx)
	s.Require().NoError(err)
	s.Require().Equal(expectedAfter, totalLiqAfterJoin)
	s.Require().Equal(osmomath.NewInt(3), bankKeeper.GetBalance(s.Ctx, joiner, shareDenom).Amount)
	s.Require().Equal(joinerBalBefore.Sub(tokensIn...).Add(sdk.NewCoin(shareDenom, sharesOut)), bankKeeper.GetAllBalances(s.Ctx, joiner))
}

func (s *KeeperTestSuite) TestPoolModelJoinPoolNoSwapRejectsZeroShares() {
	s.SetupTest()

	// Balancer pool with TotalShares = 3 and (3 bar, 3 foo): joining (1 bar, 1 foo) floors to 0 shares.
	bPool, err := balancer.NewBalancerPool(
		1,
		balancer.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
		[]balancer.PoolAsset{
			{Token: sdk.NewInt64Coin("bar", 3), Weight: osmomath.NewInt(100)},
			{Token: sdk.NewInt64Coin("foo", 3), Weight: osmomath.NewInt(100)},
		},
		s.Ctx.BlockTime(),
	)
	s.Require().NoError(err)
	bPool.TotalShares = sdk.NewCoin(bPool.TotalShares.Denom, osmomath.NewInt(3))

	beforeBalLiq := bPool.GetTotalPoolLiquidity(s.Ctx)
	_, err = bPool.JoinPoolNoSwap(s.Ctx, sdk.NewCoins(sdk.NewInt64Coin("bar", 1), sdk.NewInt64Coin("foo", 1)), osmomath.ZeroDec())
	s.Require().ErrorIs(err, types.ErrInvalidMathApprox)
	s.Require().Equal(osmomath.NewInt(3), bPool.GetTotalShares())
	s.Require().Equal(beforeBalLiq, bPool.GetTotalPoolLiquidity(s.Ctx))

	// Stableswap pool with TotalShares = 3 and (3000 bar, 3000 foo): joining (1000 bar, 1000 foo) floors to 0 shares.
	sPool, err := stableswap.NewStableswapPool(
		2,
		stableswap.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
		sdk.NewCoins(sdk.NewInt64Coin("bar", 3000), sdk.NewInt64Coin("foo", 3000)),
		[]uint64{1, 1},
		"",
		"",
	)
	s.Require().NoError(err)
	sPool.TotalShares = sdk.NewCoin(sPool.TotalShares.Denom, osmomath.NewInt(3))

	beforeStableLiq := sdk.NewCoins(sPool.GetTotalPoolLiquidity(s.Ctx)...)
	_, err = sPool.JoinPoolNoSwap(s.Ctx, sdk.NewCoins(sdk.NewInt64Coin("bar", 1000), sdk.NewInt64Coin("foo", 1000)), osmomath.ZeroDec())
	s.Require().ErrorIs(err, types.ErrInvalidMathApprox)
	s.Require().Equal(osmomath.NewInt(3), sPool.GetTotalShares())
	s.Require().Equal(beforeStableLiq, sPool.GetTotalPoolLiquidity(s.Ctx))
}

func (s *KeeperTestSuite) TestMintAndBurnPoolShareRejectsNonPositiveAmount() {
	s.SetupTest()

	poolId := s.PrepareBalancerPool()
	pool, err := s.App.GammKeeper.GetPoolAndPoke(s.Ctx, poolId)
	s.Require().NoError(err)

	addr := s.TestAccs[1]
	for _, badAmt := range []osmomath.Int{osmomath.Int{}, osmomath.ZeroInt(), osmomath.NewInt(-1)} {
		err = s.App.GammKeeper.MintPoolShareToAccount(s.Ctx, pool, addr, badAmt)
		s.Require().ErrorIs(err, types.ErrInvalidMathApprox)

		err = s.App.GammKeeper.BurnPoolShareFromAccount(s.Ctx, pool, addr, badAmt)
		s.Require().ErrorIs(err, types.ErrInvalidMathApprox)
	}
}
