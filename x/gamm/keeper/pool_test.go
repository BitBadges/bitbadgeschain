package keeper_test

import (
	"fmt"
	"time"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/golang/mock/gomock"

	"github.com/bitbadges/bitbadgeschain/third_party/mocks"
	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	"github.com/bitbadges/bitbadgeschain/x/gamm/keeper"
	"github.com/bitbadges/bitbadgeschain/x/gamm/poolmodels/balancer"
	"github.com/bitbadges/bitbadgeschain/x/gamm/poolmodels/stableswap"
	"github.com/bitbadges/bitbadgeschain/x/gamm/types"
	poolmanagertypes "github.com/bitbadges/bitbadgeschain/x/poolmanager/types"
)

var (
	defaultPoolParamsStableSwap = stableswap.PoolParams{
		SwapFee: osmomath.NewDecWithPrec(1, 2),
		ExitFee: osmomath.ZeroDec(),
	}
	defaultPoolId = uint64(1)
)

// TestGetPoolAndPoke tests that the right pools is returned from GetPoolAndPoke.
// For the pools implementing the weighted extension, asserts that PokePool is called.
func (s *KeeperTestSuite) TestGetPoolAndPoke() {
	const (
		startTime = 1000
		blockTime = startTime + 100
	)

	// N.B.: We make a copy because SmoothWeightChangeParams get mutated.
	// We would like to avoid mutating global pool assets that are used in other tests.
	defaultPoolAssetsCopy := make([]balancer.PoolAsset, 2)
	copy(defaultPoolAssetsCopy, defaultPoolAssets)

	startPoolWeightAssets := []balancer.PoolAsset{
		{
			Weight: defaultPoolAssets[0].Weight.Quo(osmomath.NewInt(2)),
			Token:  defaultPoolAssets[0].Token,
		},
		{
			Weight: defaultPoolAssets[1].Weight.Mul(osmomath.NewInt(3)),
			Token:  defaultPoolAssets[1].Token,
		},
	}

	tests := map[string]struct {
		isPokePool bool
		poolId     uint64
	}{
		"non weighted pool": {
			poolId: s.prepareCustomStableswapPool(
				defaultAcctFunds,
				stableswap.PoolParams{
					SwapFee: defaultSpreadFactor,
					ExitFee: defaultZeroExitFee,
				},
				sdk.NewCoins(sdk.NewCoin(defaultAcctFunds[0].Denom, defaultAcctFunds[0].Amount.QuoRaw(2)), sdk.NewCoin(defaultAcctFunds[1].Denom, defaultAcctFunds[1].Amount.QuoRaw(2))),
				[]uint64{1, 1},
			),
		},
	}

	for name, tc := range tests {
		s.Run(name, func() {
			k := s.App.GammKeeper
			ctx := s.Ctx.WithBlockTime(time.Unix(blockTime, 0))

			pool, err := k.GetPoolAndPoke(ctx, tc.poolId)

			s.Require().NoError(err)
			s.Require().Equal(tc.poolId, pool.GetId())

			if tc.isPokePool {
				pokePool, ok := pool.(types.WeightedPoolExtension)
				s.Require().True(ok)

				poolAssetWeight0, err := pokePool.GetTokenWeight(startPoolWeightAssets[0].Token.Denom)
				s.Require().NoError(err)

				poolAssetWeight1, err := pokePool.GetTokenWeight(startPoolWeightAssets[1].Token.Denom)
				s.Require().NoError(err)

				s.Require().NotEqual(startPoolWeightAssets[0].Weight, poolAssetWeight0)
				s.Require().NotEqual(startPoolWeightAssets[1].Weight, poolAssetWeight1)
				return
			}

			_, ok := pool.(types.WeightedPoolExtension)
			s.Require().False(ok)
		})
	}
}

func (s *KeeperTestSuite) TestAsCFMMPool() {
	ctrl := gomock.NewController(s.T())

	tests := map[string]struct {
		pool        poolmanagertypes.PoolI
		expectError bool
	}{
		"cfmm pool": {
			pool: mocks.NewMockCFMMPoolI(ctrl),
		},
		"non cfmm pool": {
			pool:        mocks.NewMockConcentratedPoolExtension(ctrl),
			expectError: true,
		},
	}

	for name, tc := range tests {
		s.Run(name, func() {
			s.SetupTest()

			pool, err := keeper.AsCFMMPool(tc.pool)

			if tc.expectError {
				s.Require().Error(err)
				s.Require().Nil(pool)
				return
			}

			s.Require().NoError(err)
			s.Require().NotNil(pool)
			s.Require().Equal(tc.pool, pool)
		})
	}
}

// TestMarshalUnmarshalPool tests that by changing the interfaces
// that we marshal to and unmarshal from store, we do not
// change the underlying bytes. This shows that migrations are
// not necessary.
func (s *KeeperTestSuite) TestMarshalUnmarshalPool() {
	s.SetupTest()
	k := s.App.GammKeeper

	balancerPoolId := s.PrepareBalancerPool()
	balancerPool, err := k.GetPoolAndPoke(s.Ctx, balancerPoolId)
	s.Require().NoError(err)

	stableswapPoolId := s.PrepareBasicStableswapPool()
	stableswapPool, err := k.GetPoolAndPoke(s.Ctx, stableswapPoolId)
	s.Require().NoError(err)

	tests := []struct {
		name string
		pool types.CFMMPoolI
	}{
		{
			name: "balancer",
			pool: balancerPool,
		},
		{
			name: "stableswap",
			pool: stableswapPool,
		},
	}

	for _, tc := range tests {
		tc := tc
		s.Run(tc.name, func() {
			s.SetupTest()

			var poolI poolmanagertypes.PoolI = tc.pool
			var cfmmPoolI types.CFMMPoolI = tc.pool

			// Marshal poolI as PoolI
			bzPoolI, err := k.MarshalPool(poolI)
			s.Require().NoError(err)

			// Marshal cfmmPoolI as PoolI
			bzCfmmPoolI, err := k.MarshalPool(cfmmPoolI)
			s.Require().NoError(err)

			s.Require().Equal(bzPoolI, bzCfmmPoolI)

			// Unmarshal bzPoolI as CFMMPoolI
			unmarshalBzPoolIAsCfmmPoolI, err := k.UnmarshalPool(bzPoolI)
			s.Require().NoError(err)

			// Unmarshal bzPoolI as PoolI
			unmarshalBzPoolIAsPoolI, err := k.UnmarshalPoolLegacy(bzPoolI)
			s.Require().NoError(err)

			s.Require().Equal(unmarshalBzPoolIAsCfmmPoolI, unmarshalBzPoolIAsPoolI)

			// Unmarshal bzCfmmPoolI as CFMMPoolI
			unmarshalBzCfmmPoolIAsCfmmPoolI, err := k.UnmarshalPool(bzCfmmPoolI)
			s.Require().NoError(err)

			// Unmarshal bzCfmmPoolI as PoolI
			unmarshalBzCfmmPoolIAsPoolI, err := k.UnmarshalPoolLegacy(bzCfmmPoolI)
			s.Require().NoError(err)

			// bzCfmmPoolI as CFMMPoolI equals bzCfmmPoolI as PoolI
			s.Require().Equal(unmarshalBzCfmmPoolIAsCfmmPoolI, unmarshalBzCfmmPoolIAsPoolI)

			// All unmarshalled combinations are equal.
			s.Require().Equal(unmarshalBzPoolIAsCfmmPoolI, unmarshalBzCfmmPoolIAsCfmmPoolI)
		})
	}
}

func (suite *KeeperTestSuite) TestGetMaximalNoSwapLPAmount() {
	tests := map[string]struct {
		poolId              uint64
		shareOutAmount      osmomath.Int
		expectedLpLiquidity sdk.Coins
		err                 error
	}{
		"Balancer pool: Share ratio is zero": {
			poolId: suite.prepareCustomBalancerPool(defaultAcctFunds, defaultPoolAssets, balancer.PoolParams{
				SwapFee: defaultSpreadFactor,
				ExitFee: defaultZeroExitFee,
			}),
			shareOutAmount: osmomath.ZeroInt(),
			err:            types.ErrInvalidMathApprox,
		},

		"Balancer pool: Share ratio is negative": {
			poolId: suite.prepareCustomBalancerPool(defaultAcctFunds, defaultPoolAssets, balancer.PoolParams{
				SwapFee: defaultSpreadFactor,
				ExitFee: defaultZeroExitFee,
			}),
			shareOutAmount: osmomath.NewInt(-1),
			err:            types.ErrInvalidMathApprox,
		},

		"Balancer pool: Pass": {
			poolId: suite.prepareCustomBalancerPool(defaultAcctFunds, defaultPoolAssets, balancer.PoolParams{
				SwapFee: defaultSpreadFactor,
				ExitFee: defaultZeroExitFee,
			}),

			// totalShare:   100_000_000_000_000_000_000
			// shareOutAmount: 8_000_000_000_000_000_000
			// shareRatio = shareOutAmount/totalShare = 0.08
			// Amount of tokens in poolAssets:
			// 		- defaultPoolAssets[1].Token.Amount: 10000
			//  	- defaultPoolAssets[0].Token.Amount: 10000
			shareOutAmount: osmomath.NewInt(8_000_000_000_000_000_000),
			expectedLpLiquidity: sdk.Coins{
				sdk.NewInt64Coin(defaultPoolAssets[1].Token.Denom, 800),
				sdk.NewInt64Coin(defaultPoolAssets[0].Token.Denom, 800),
			},
		},

		"Balancer pool: Pass with ceiling result": {
			poolId: suite.prepareCustomBalancerPool(defaultAcctFunds, defaultPoolAssets, balancer.PoolParams{
				SwapFee: defaultSpreadFactor,
				ExitFee: defaultZeroExitFee,
			}),

			// totalShare:   100_000_000_000_000_000_000
			// shareOutAmount: 8_888_000_000_000_000_000
			// shareRatio = shareOutAmount/totalShare = 0.08888
			// Amount of tokens in poolAssets:
			// 		- defaultPoolAssets[1].Token.Amount: 10000
			//  	- defaultPoolAssets[0].Token.Amount: 10000
			shareOutAmount: osmomath.NewInt(8_888_000_000_000_000_000),
			expectedLpLiquidity: sdk.Coins{
				sdk.NewInt64Coin(defaultPoolAssets[1].Token.Denom, 889),
				sdk.NewInt64Coin(defaultPoolAssets[0].Token.Denom, 889),
			},
		},

		"Stableswap pool: Share ratio is zero with even two-asset": {
			poolId: suite.prepareCustomStableswapPool(
				defaultAcctFunds,
				stableswap.PoolParams{
					SwapFee: defaultSpreadFactor,
					ExitFee: defaultZeroExitFee,
				},
				sdk.NewCoins(sdk.NewCoin(defaultAcctFunds[1].Denom, defaultAcctFunds[1].Amount), sdk.NewCoin(defaultAcctFunds[2].Denom, defaultAcctFunds[2].Amount)),
				[]uint64{1, 1},
			),
			shareOutAmount: osmomath.ZeroInt(),
			err:            types.ErrInvalidMathApprox,
		},

		"Stableswap pool: Share ratio is zero with uneven two-asset": {
			poolId: suite.prepareCustomStableswapPool(
				defaultAcctFunds,
				stableswap.PoolParams{
					SwapFee: defaultSpreadFactor,
					ExitFee: defaultZeroExitFee,
				},
				sdk.NewCoins(sdk.NewCoin(defaultAcctFunds[1].Denom, defaultAcctFunds[1].Amount.QuoRaw(2)), sdk.NewCoin(defaultAcctFunds[2].Denom, defaultAcctFunds[2].Amount)),
				[]uint64{1, 1},
			),
			shareOutAmount: osmomath.ZeroInt(),
			err:            types.ErrInvalidMathApprox,
		},

		"Stableswap pool: Share ratio is negative with even two-asset": {
			poolId: suite.prepareCustomStableswapPool(
				defaultAcctFunds,
				stableswap.PoolParams{
					SwapFee: defaultSpreadFactor,
					ExitFee: defaultZeroExitFee,
				},
				sdk.NewCoins(sdk.NewCoin(defaultAcctFunds[1].Denom, defaultAcctFunds[1].Amount), sdk.NewCoin(defaultAcctFunds[2].Denom, defaultAcctFunds[2].Amount)),
				[]uint64{1, 1},
			),
			shareOutAmount: osmomath.NewInt(-1),
			err:            types.ErrInvalidMathApprox,
		},

		"Stableswap pool: Share ratio is negative with uneven two-asset": {
			poolId: suite.prepareCustomStableswapPool(
				defaultAcctFunds,
				stableswap.PoolParams{
					SwapFee: defaultSpreadFactor,
					ExitFee: defaultZeroExitFee,
				},
				sdk.NewCoins(sdk.NewCoin(defaultAcctFunds[1].Denom, defaultAcctFunds[1].Amount.QuoRaw(2)), sdk.NewCoin(defaultAcctFunds[2].Denom, defaultAcctFunds[2].Amount)),
				[]uint64{1, 1},
			),
			shareOutAmount: osmomath.NewInt(-1),
			err:            types.ErrInvalidMathApprox,
		},

		"Stableswap pool: Pass with even two-asset": {
			poolId: suite.prepareCustomStableswapPool(
				defaultAcctFunds,
				stableswap.PoolParams{
					SwapFee: defaultSpreadFactor,
					ExitFee: defaultZeroExitFee,
				},
				sdk.NewCoins(sdk.NewCoin(defaultAcctFunds[1].Denom, defaultAcctFunds[1].Amount), sdk.NewCoin(defaultAcctFunds[2].Denom, defaultAcctFunds[2].Amount)),
				[]uint64{1, 1},
			),
			shareOutAmount: osmomath.NewInt(8_000_000_000_000_000_000),
			expectedLpLiquidity: sdk.Coins{
				sdk.NewInt64Coin(defaultAcctFunds[1].Denom, 800000),
				sdk.NewInt64Coin(defaultAcctFunds[2].Denom, 800000),
			},
		},

		"Stableswap pool: Pass with even two-asset, ceiling result": {
			poolId: suite.prepareCustomStableswapPool(
				defaultAcctFunds,
				stableswap.PoolParams{
					SwapFee: defaultSpreadFactor,
					ExitFee: defaultZeroExitFee,
				},
				sdk.NewCoins(sdk.NewCoin(defaultAcctFunds[1].Denom, defaultAcctFunds[1].Amount), sdk.NewCoin(defaultAcctFunds[2].Denom, defaultAcctFunds[2].Amount)),
				[]uint64{1, 1},
			),
			// totalShare:   100_000_000_000_000_000_000
			// shareOutAmount: 8_888_888_000_000_000_000
			// shareRatio = shareOutAmount/totalShare = 0.08888888
			// Amount of tokens in liquidity:
			// 		- defaultAcctFunds[1].Amount: 10000000
			//  	- defaultAcctFunds[2].Amount: 10000000
			shareOutAmount: osmomath.NewInt(8_888_888_000_000_000_000),
			expectedLpLiquidity: sdk.Coins{
				sdk.NewInt64Coin(defaultAcctFunds[1].Denom, 888889),
				sdk.NewInt64Coin(defaultAcctFunds[2].Denom, 888889),
			},
		},

		"Stableswap pool: Pass with uneven two-asset": {
			poolId: suite.prepareCustomStableswapPool(
				defaultAcctFunds,
				stableswap.PoolParams{
					SwapFee: defaultSpreadFactor,
					ExitFee: defaultZeroExitFee,
				},
				sdk.NewCoins(sdk.NewCoin(defaultAcctFunds[1].Denom, defaultAcctFunds[1].Amount.QuoRaw(2)), sdk.NewCoin(defaultAcctFunds[2].Denom, defaultAcctFunds[2].Amount)),
				[]uint64{1, 1},
			),
			shareOutAmount: osmomath.NewInt(8_000_000_000_000_000_000),
			expectedLpLiquidity: sdk.Coins{
				sdk.NewInt64Coin(defaultAcctFunds[1].Denom, 400000),
				sdk.NewInt64Coin(defaultAcctFunds[2].Denom, 800000),
			},
		},

		"Stableswap pool: Pass with uneven two-asset, ceiling result": {
			poolId: suite.prepareCustomStableswapPool(
				defaultAcctFunds,
				stableswap.PoolParams{
					SwapFee: defaultSpreadFactor,
					ExitFee: defaultZeroExitFee,
				},
				sdk.NewCoins(sdk.NewCoin(defaultAcctFunds[1].Denom, defaultAcctFunds[1].Amount.QuoRaw(2)), sdk.NewCoin(defaultAcctFunds[2].Denom, defaultAcctFunds[2].Amount)),
				[]uint64{1, 1},
			),
			// totalShare:   100_000_000_000_000_000_000
			// shareOutAmount: 8_888_888_000_000_000_000
			// shareRatio = shareOutAmount/totalShare = 0.08888888
			// Amount of tokens in liquidity:
			// 		- defaultAcctFunds[1].Amount: 10000000
			//  	- defaultAcctFunds[2].Amount: 5000000
			shareOutAmount: osmomath.NewInt(8_888_888_000_000_000_000),
			expectedLpLiquidity: sdk.Coins{
				sdk.NewInt64Coin(defaultAcctFunds[1].Denom, 444445),
				sdk.NewInt64Coin(defaultAcctFunds[2].Denom, 888889),
			},
		},
	}
	for name, tc := range tests {
		suite.Run(name, func() {
			k := suite.App.GammKeeper

			pool, err := k.GetPoolAndPoke(suite.Ctx, tc.poolId)
			suite.Require().NoError(err)
			suite.Require().Equal(tc.poolId, pool.GetId())

			neededLpLiquidity, err := keeper.GetMaximalNoSwapLPAmount(suite.Ctx, pool, tc.shareOutAmount)
			if tc.err != nil {
				suite.Require().Error(err)
				msgError := fmt.Sprintf("Too few shares out wanted. (debug: getMaximalNoSwapLPAmount share ratio is zero or negative): %s", tc.err)
				suite.Require().EqualError(err, msgError)
			} else {
				suite.Require().NoError(err)
				suite.Require().Equal(neededLpLiquidity, tc.expectedLpLiquidity)
			}

		})
	}
}

func (suite *KeeperTestSuite) TestGetTotalPoolShares() {
	tests := map[string]struct {
		sharesJoined   osmomath.Int
		poolNotCreated bool

		expectedError error
	}{
		"happy path: default balancer pool": {
			sharesJoined: osmomath.ZeroInt(),
		},
		"Multiple LPs with shares exist": {
			sharesJoined: types.OneShare,
		},
		"error: pool does not exist": {
			sharesJoined:   osmomath.ZeroInt(),
			poolNotCreated: true,
			expectedError:  types.PoolDoesNotExistError{PoolId: uint64(0)},
		},
	}

	for name, tc := range tests {
		suite.Run(name, func() {
			suite.SetupTest()
			gammKeeper := suite.App.GammKeeper
			testAccount := suite.TestAccs[0]

			// --- Setup ---

			// Mint some assets to the accounts.
			balancerPoolId := uint64(0)
			if !tc.poolNotCreated {
				balancerPoolId = suite.PrepareBalancerPool()
			}

			sharesJoined := osmomath.ZeroInt()
			if !tc.sharesJoined.Equal(osmomath.ZeroInt()) {
				suite.FundAcc(testAccount, defaultAcctFunds)
				_, sharesActualJoined, err := gammKeeper.JoinPoolNoSwap(suite.Ctx, testAccount, balancerPoolId, tc.sharesJoined, sdk.Coins{})
				suite.Require().NoError(err)
				sharesJoined = sharesActualJoined
			}

			// --- System under test ---

			totalShares, err := gammKeeper.GetTotalPoolShares(suite.Ctx, balancerPoolId)

			// --- Assertions ---

			if tc.expectedError != nil {
				suite.Require().Error(err)
				suite.Require().ErrorContains(err, tc.expectedError.Error())
				return
			}

			suite.Require().NoError(err)
			suite.Require().Equal(types.InitPoolSharesSupply.Add(sharesJoined), totalShares)
		})
	}
}
