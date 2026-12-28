package poolmanager_test

import (
	"github.com/bitbadges/bitbadgeschain/third_party/apptesting"
	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	"github.com/bitbadges/bitbadgeschain/x/poolmanager/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

// TestChargeTakerFee validates exactIn and exactOut taker fee computation,
// community pool funding, and insufficient-funds rejection against the active
// poolmanager behavior.
func (s *KeeperTestSuite) TestChargeTakerFee() {
	var (
		onePercent    = osmomath.MustNewDecFromStr("0.01")
		defaultAmount = osmomath.NewInt(10_000_000)
	)

	tests := map[string]struct {
		tokenIn            sdk.Coin
		tokenOutDenom      string
		exactIn            bool
		takerFee           osmomath.Dec
		fundAmount         osmomath.Int
		expectedResult     sdk.Coin
		expectedTakerFee   sdk.Coin
		expectErrorContain string
	}{
		"exactIn: 1% fee deducted from tokenIn and funded to community pool": {
			takerFee:         onePercent,
			tokenIn:          sdk.NewCoin(apptesting.ETH, defaultAmount),
			tokenOutDenom:    apptesting.USDC,
			exactIn:          true,
			fundAmount:       defaultAmount,
			expectedResult:   sdk.NewCoin(apptesting.ETH, osmomath.NewInt(9_900_000)),
			expectedTakerFee: sdk.NewCoin(apptesting.ETH, osmomath.NewInt(100_000)),
		},
		"exactOut: 1% fee grossed up on top of tokenIn and funded to community pool": {
			takerFee:         onePercent,
			tokenIn:          sdk.NewCoin(apptesting.ETH, defaultAmount),
			tokenOutDenom:    apptesting.USDC,
			exactIn:          false,
			fundAmount:       osmomath.NewInt(11_000_000),
			expectedResult:   sdk.NewCoin(apptesting.ETH, osmomath.NewInt(10_101_011)),
			expectedTakerFee: sdk.NewCoin(apptesting.ETH, osmomath.NewInt(101_011)),
		},
		"exactIn: zero taker fee leaves tokenIn untouched and does not fund community pool": {
			takerFee:         osmomath.ZeroDec(),
			tokenIn:          sdk.NewCoin(apptesting.ETH, defaultAmount),
			tokenOutDenom:    apptesting.USDC,
			exactIn:          true,
			fundAmount:       defaultAmount,
			expectedResult:   sdk.NewCoin(apptesting.ETH, defaultAmount),
			expectedTakerFee: sdk.NewCoin(apptesting.ETH, osmomath.ZeroInt()),
		},
		"exactOut: zero taker fee leaves tokenIn untouched and does not fund community pool": {
			takerFee:         osmomath.ZeroDec(),
			tokenIn:          sdk.NewCoin(apptesting.ETH, defaultAmount),
			tokenOutDenom:    apptesting.USDC,
			exactIn:          false,
			fundAmount:       defaultAmount,
			expectedResult:   sdk.NewCoin(apptesting.ETH, defaultAmount),
			expectedTakerFee: sdk.NewCoin(apptesting.ETH, osmomath.ZeroInt()),
		},
		"exactIn: sender without funds for taker fee fails": {
			takerFee:           onePercent,
			tokenIn:            sdk.NewCoin(apptesting.ETH, defaultAmount),
			tokenOutDenom:      apptesting.USDC,
			exactIn:            true,
			fundAmount:         osmomath.NewInt(50_000), // less than 100_000 taker fee
			expectErrorContain: "insufficient funds",
		},
		"exactOut: sender without funds for taker fee fails": {
			takerFee:           onePercent,
			tokenIn:            sdk.NewCoin(apptesting.ETH, defaultAmount),
			tokenOutDenom:      apptesting.USDC,
			exactIn:            false,
			fundAmount:         osmomath.NewInt(101_010), // 1 short of 101_011 taker fee
			expectErrorContain: "insufficient funds",
		},
	}

	for name, tc := range tests {
		s.Run(name, func() {
			s.SetupTest()
			poolManager := s.App.PoolManagerKeeper
			sender := s.TestAccs[0]

			poolManager.SetDenomPairTakerFee(s.Ctx, tc.tokenIn.Denom, tc.tokenOutDenom, tc.takerFee)

			if tc.fundAmount.IsPositive() {
				s.FundAcc(sender, sdk.NewCoins(sdk.NewCoin(tc.tokenIn.Denom, tc.fundAmount)))
			}

			distrAddr := s.App.DistrKeeper.GetDistributionAccount(s.Ctx).GetAddress()
			senderBalBefore := s.App.BankKeeper.GetBalance(s.Ctx, sender, tc.tokenIn.Denom)
			distrBalBefore := s.App.BankKeeper.GetBalance(s.Ctx, distrAddr, tc.tokenIn.Denom)
			feePoolBefore, err := s.App.DistrKeeper.FeePool.Get(s.Ctx)
			s.Require().NoError(err)
			commPoolBefore := feePoolBefore.CommunityPool.AmountOf(tc.tokenIn.Denom)

			tokenInAfterTakerFee, takerFeeCharged, err := poolManager.ChargeTakerFee(s.Ctx, tc.tokenIn, tc.tokenOutDenom, sender, tc.exactIn)
			if tc.expectErrorContain != "" {
				s.Require().Error(err)
				s.Require().ErrorContains(err, tc.expectErrorContain)
				return
			}
			s.Require().NoError(err)
			s.Require().True(tc.expectedResult.IsEqual(tokenInAfterTakerFee), "expected %s, got %s", tc.expectedResult, tokenInAfterTakerFee)
			s.Require().True(tc.expectedTakerFee.IsEqual(takerFeeCharged), "expected %s, got %s", tc.expectedTakerFee, takerFeeCharged)

			// Verify sender balance, distribution module account balance, and community pool accounting.
			senderBalAfter := s.App.BankKeeper.GetBalance(s.Ctx, sender, tc.tokenIn.Denom)
			distrBalAfter := s.App.BankKeeper.GetBalance(s.Ctx, distrAddr, tc.tokenIn.Denom)
			feePoolAfter, err := s.App.DistrKeeper.FeePool.Get(s.Ctx)
			s.Require().NoError(err)
			commPoolAfter := feePoolAfter.CommunityPool.AmountOf(tc.tokenIn.Denom)

			s.Require().True(senderBalBefore.Amount.Sub(tc.expectedTakerFee.Amount).Equal(senderBalAfter.Amount))
			s.Require().True(distrBalBefore.Amount.Add(tc.expectedTakerFee.Amount).Equal(distrBalAfter.Amount))
			s.Require().True(commPoolBefore.Add(osmomath.NewDecFromInt(tc.expectedTakerFee.Amount)).Equal(commPoolAfter))
		})
	}
}

func (s *KeeperTestSuite) TestGetAllTradingPairTakerFees() {
	s.SetupTest()
	k := s.App.PoolManagerKeeper

	// Empty state returns no custom pair taker fees.
	fees, err := k.GetAllTradingPairTakerFees(s.Ctx)
	s.Require().NoError(err)
	s.Require().Empty(fees)

	feeFooBar := osmomath.MustNewDecFromStr("0.0025")
	feeBarFoo := osmomath.MustNewDecFromStr("0.005")
	feeBarBaz := osmomath.MustNewDecFromStr("0.01")

	k.SetDenomPairTakerFee(s.Ctx, FOO, BAR, feeFooBar)
	k.SetDenomPairTakerFee(s.Ctx, BAR, FOO, feeBarFoo)
	k.SetDenomPairTakerFee(s.Ctx, BAR, BAZ, feeBarBaz)

	// Verify reverse-key ordering and exact decoded values.
	fees, err = k.GetAllTradingPairTakerFees(s.Ctx)
	s.Require().NoError(err)
	expected := []types.DenomPairTakerFee{
		{TokenInDenom: FOO, TokenOutDenom: BAR, TakerFee: feeFooBar},
		{TokenInDenom: BAR, TokenOutDenom: FOO, TakerFee: feeBarFoo},
		{TokenInDenom: BAR, TokenOutDenom: BAZ, TakerFee: feeBarBaz},
	}
	s.Require().Equal(expected, fees)

	// ExportGenesis reflects the exact same custom trading pair taker fees.
	exported := k.ExportGenesis(s.Ctx)
	s.Require().Equal(expected, exported.DenomPairTakerFeeStore)

	// Resetting a pair back to the default taker fee deletes it from state.
	k.SetDenomPairTakerFee(s.Ctx, BAR, FOO, k.GetDefaultTakerFee(s.Ctx))
	feesAfterDelete, err := k.GetAllTradingPairTakerFees(s.Ctx)
	s.Require().NoError(err)
	expectedAfterDelete := []types.DenomPairTakerFee{
		{TokenInDenom: FOO, TokenOutDenom: BAR, TakerFee: feeFooBar},
		{TokenInDenom: BAR, TokenOutDenom: BAZ, TakerFee: feeBarBaz},
	}
	s.Require().Equal(expectedAfterDelete, feesAfterDelete)
	s.Require().Equal(expectedAfterDelete, k.ExportGenesis(s.Ctx).DenomPairTakerFeeStore)
}

// func (s *KeeperTestSuite) TestTakerFeeSkim() {
// 	tests := map[string]struct {
// 		alloyedPoolSetup                 func() []string
// 		expectedTakerFeeSkimAccumulators []types.TakerFeeSkimAccumulator
// 		expectedError                    error
// 	}{
// 		"one denomShareAgreement denom, one alloyedAssetShareAgreement denom, should be skimmed to denomShareAgreement": {
// 			alloyedPoolSetup: func() []string {
// 				return []string{denomA, s.setupAndRegisterAlloyedPool([]string{denomA, denomB}, []uint16{1, 1})}
// 			},
// 			expectedTakerFeeSkimAccumulators: []types.TakerFeeSkimAccumulator{
// 				{
// 					Denom:            denomA,
// 					SkimmedTakerFees: sdk.NewCoins(sdk.NewCoin(denomA, osmomath.NewInt(10000000)), sdk.NewCoin(denomB, osmomath.NewInt(10000000)), sdk.NewCoin(denomC, osmomath.NewInt(10000000))),
// 				},
// 			},
// 		},
// 		"two denomShareAgreement denoms, one alloyedAssetShareAgreement denom, should be skimmed to both denomShareAgreements": {
// 			alloyedPoolSetup: func() []string {
// 				return []string{denomA, denomB, s.setupAndRegisterAlloyedPool([]string{denomA, denomB}, []uint16{1, 1})}
// 			},
// 			expectedTakerFeeSkimAccumulators: []types.TakerFeeSkimAccumulator{
// 				{
// 					Denom:            denomA,
// 					SkimmedTakerFees: sdk.NewCoins(sdk.NewCoin(denomA, osmomath.NewInt(10000000)), sdk.NewCoin(denomB, osmomath.NewInt(10000000)), sdk.NewCoin(denomC, osmomath.NewInt(10000000))),
// 				},
// 				{
// 					Denom:            denomB,
// 					SkimmedTakerFees: sdk.NewCoins(sdk.NewCoin(denomA, osmomath.NewInt(20000000)), sdk.NewCoin(denomB, osmomath.NewInt(20000000)), sdk.NewCoin(denomC, osmomath.NewInt(20000000))),
// 				},
// 			},
// 		},
// 		"zero denomShareAgreement denoms, one alloyedAssetShareAgreement denom, should be skimmed to alloyedAssetShareAgreement": {
// 			alloyedPoolSetup: func() []string {
// 				return []string{s.setupAndRegisterAlloyedPool([]string{denomA, denomC}, []uint16{1, 1})}
// 			},
// 			expectedTakerFeeSkimAccumulators: []types.TakerFeeSkimAccumulator{
// 				{
// 					Denom:            denomA,
// 					SkimmedTakerFees: sdk.NewCoins(sdk.NewCoin(denomA, osmomath.NewInt(5000000)), sdk.NewCoin(denomB, osmomath.NewInt(5000000)), sdk.NewCoin(denomC, osmomath.NewInt(5000000))),
// 				},
// 			},
// 		},
// 		"zero denomShareAgreement denoms, zero alloyedAssetShareAgreement denoms, should not be skimmed": {
// 			alloyedPoolSetup: func() []string {
// 				return []string{denomC, OSMO, ATOM}
// 			},
// 			expectedTakerFeeSkimAccumulators: []types.TakerFeeSkimAccumulator{},
// 		},
// 		"zero denomShareAgreement denoms, two alloyedAssetShareAgreement denoms, should be skimmed to both alloyedAssetShareAgreements": {
// 			alloyedPoolSetup: func() []string {
// 				alloyedDenom1 := s.setupAndRegisterAlloyedPool([]string{denomA, denomC}, []uint16{1, 1})
// 				alloyedDenom2 := s.setupAndRegisterAlloyedPool([]string{denomB, denomC}, []uint16{1, 1})
// 				return []string{alloyedDenom1, alloyedDenom2}
// 			},
// 			expectedTakerFeeSkimAccumulators: []types.TakerFeeSkimAccumulator{
// 				{
// 					Denom:            denomA,
// 					SkimmedTakerFees: sdk.NewCoins(sdk.NewCoin(denomA, osmomath.NewInt(5000000)), sdk.NewCoin(denomB, osmomath.NewInt(5000000)), sdk.NewCoin(denomC, osmomath.NewInt(5000000))),
// 				},
// 				{
// 					Denom:            denomB,
// 					SkimmedTakerFees: sdk.NewCoins(sdk.NewCoin(denomA, osmomath.NewInt(10000000)), sdk.NewCoin(denomB, osmomath.NewInt(10000000)), sdk.NewCoin(denomC, osmomath.NewInt(10000000))),
// 				},
// 			},
// 		},
// 		// "zero denomShareAgreement denoms, one alloyedAssetShareAgreement denom, but the alloyedAssetShareAgreement consists of no active denomShareAgreements, should not be skimmed": {
// 		// 	alloyedPoolSetup: func() []string {
// 		// 		cwPool := s.PrepareCustomTransmuterPoolV3(s.TestAccs[0], []string{denomC, OSMO, ATOM}, nil)
// 		// 		alloyedDenom := createAlloyedDenom(cwPool.GetAddress().String())
// 		// 		return []string{denomC, OSMO, ATOM, alloyedDenom}
// 		// 	},
// 		// 	expectedTakerFeeSkimAccumulators: []types.TakerFeeSkimAccumulator{},
// 		// },
// 	}

// 	for name, tc := range tests {
// 		s.Run(name, func() {
// 			s.SetupTest()
// 			denomsInvolvedInSwap := tc.alloyedPoolSetup()

// 			s.setupTakerFeeShareAgreement(denomA, "0.01", "osmo1785depelc44z2ezt7vf30psa9609xt0y28lrtn")
// 			s.setupTakerFeeShareAgreement(denomB, "0.02", "osmo1jj6t7xrevz5fhvs5zg5jtpnht2mzv539008uc2")

// 			takerFeeCoins := sdk.NewCoins(sdk.NewCoin(denomA, osmomath.NewInt(1000000000)), sdk.NewCoin(denomB, osmomath.NewInt(1000000000)), sdk.NewCoin(denomC, osmomath.NewInt(1000000000)))

// 			err := s.App.PoolManagerKeeper.TakerFeeSkim(s.Ctx, denomsInvolvedInSwap, takerFeeCoins)
// 			if tc.expectedError != nil {
// 				s.Require().Error(err)
// 				return
// 			}
// 			s.Require().NoError(err)

// 			takerFeeShareAccumulators, err := s.App.PoolManagerKeeper.GetAllTakerFeeShareAccumulators(s.Ctx)
// 			s.Require().NoError(err)
// 			s.Require().Equal(tc.expectedTakerFeeSkimAccumulators, takerFeeShareAccumulators)
// 		})
// 	}
// }

func (s *KeeperTestSuite) TestGetTakerFeeShareAgreements() {
	tests := map[string]struct {
		setupFunc             func() []string
		expectedDenomShares   []types.TakerFeeShareAgreement
		expectedAlloyedShares []types.TakerFeeShareAgreement
	}{
		"one denomShareAgreement denom": {
			setupFunc: func() []string {
				setTakerFeeShareAgreements(s.Ctx, &s.App.PoolManagerKeeper, defaultTakerFeeShareAgreements)
				return []string{denomA}
			},
			expectedDenomShares:   []types.TakerFeeShareAgreement{defaultTakerFeeShareAgreements[0]},
			expectedAlloyedShares: []types.TakerFeeShareAgreement{},
		},
		// "one alloyedAssetShareAgreement denom": {
		// 	setupFunc: func() []string {
		// 		setTakerFeeShareAgreements(s.Ctx, &s.App.PoolManagerKeeper, defaultTakerFeeShareAgreements[:2])
		// 		alloyedDenom := s.setupAndRegisterAlloyedPool([]string{denomA, denomB}, []uint16{1, 1})
		// 		return []string{alloyedDenom}
		// 	},
		// 	expectedDenomShares:   []types.TakerFeeShareAgreement{},
		// 	expectedAlloyedShares: modifySkimPercent(defaultTakerFeeShareAgreements[:2], []osmomath.Dec{osmomath.MustNewDecFromStr("0.5"), osmomath.MustNewDecFromStr("0.5")}),
		// },
		"multiple denomShareAgreement denoms": {
			setupFunc: func() []string {
				setTakerFeeShareAgreements(s.Ctx, &s.App.PoolManagerKeeper, defaultTakerFeeShareAgreements[:2])
				return []string{denomA, denomB}
			},
			expectedDenomShares:   defaultTakerFeeShareAgreements[:2],
			expectedAlloyedShares: []types.TakerFeeShareAgreement{},
		},
		// "multiple alloyedAssetShareAgreement denoms": {
		// 	setupFunc: func() []string {
		// 		setTakerFeeShareAgreements(s.Ctx, &s.App.PoolManagerKeeper, defaultTakerFeeShareAgreements)
		// 		alloyedDenom1 := s.setupAndRegisterAlloyedPool([]string{denomA, denomC}, []uint16{1, 1})
		// 		alloyedDenom2 := s.setupAndRegisterAlloyedPool([]string{denomB, denomC}, []uint16{1, 1})
		// 		return []string{alloyedDenom1, alloyedDenom2}
		// 	},
		// 	expectedDenomShares: []types.TakerFeeShareAgreement{},
		// 	expectedAlloyedShares: modifySkimPercent([]types.TakerFeeShareAgreement{
		// 		defaultTakerFeeShareAgreements[0], defaultTakerFeeShareAgreements[2], defaultTakerFeeShareAgreements[1], defaultTakerFeeShareAgreements[2],
		// 	}, []osmomath.Dec{
		// 		osmomath.MustNewDecFromStr("0.5"),
		// 		osmomath.MustNewDecFromStr("0.5"),
		// 		osmomath.MustNewDecFromStr("0.5"),
		// 		osmomath.MustNewDecFromStr("0.5"),
		// 	}),
		// },
		// "multiple denomShareAgreement denoms and multiple alloyedAssetShareAgreements": {
		// 	setupFunc: func() []string {
		// 		setTakerFeeShareAgreements(s.Ctx, &s.App.PoolManagerKeeper, defaultTakerFeeShareAgreements[:2])
		// 		alloyedDenom1 := s.setupAndRegisterAlloyedPool([]string{denomA, denomC}, []uint16{1, 1})
		// 		alloyedDenom2 := s.setupAndRegisterAlloyedPool([]string{denomB, denomC}, []uint16{1, 1})
		// 		return []string{denomA, denomB, alloyedDenom1, alloyedDenom2}
		// 	},
		// 	expectedDenomShares:   defaultTakerFeeShareAgreements[:2],
		// 	expectedAlloyedShares: modifySkimPercent(defaultTakerFeeShareAgreements[:2], []osmomath.Dec{osmomath.MustNewDecFromStr("0.5"), osmomath.MustNewDecFromStr("0.5")}),
		// },
		// "multiple denomShareAgreement denoms and multiple alloyedAssetShareAgreements, alloyed denoms first": {
		// 	setupFunc: func() []string {
		// 		setTakerFeeShareAgreements(s.Ctx, &s.App.PoolManagerKeeper, defaultTakerFeeShareAgreements[:2])
		// 		alloyedDenom1 := s.setupAndRegisterAlloyedPool([]string{denomA, denomC}, []uint16{1, 1})
		// 		alloyedDenom2 := s.setupAndRegisterAlloyedPool([]string{denomB, denomC}, []uint16{1, 1})
		// 		return []string{alloyedDenom1, alloyedDenom2, denomA, denomB}
		// 	},
		// 	expectedDenomShares:   defaultTakerFeeShareAgreements[:2],
		// 	expectedAlloyedShares: modifySkimPercent(defaultTakerFeeShareAgreements[:2], []osmomath.Dec{osmomath.MustNewDecFromStr("0.5"), osmomath.MustNewDecFromStr("0.5")}),
		// },
		"no agreements": {
			setupFunc: func() []string {
				return []string{denomA, denomB}
			},
			expectedDenomShares:   []types.TakerFeeShareAgreement{},
			expectedAlloyedShares: []types.TakerFeeShareAgreement{},
		},
	}

	for name, tc := range tests {
		s.Run(name, func() {
			s.SetupTest()
			denomsInvolvedInRoute := tc.setupFunc()

			denomShares, alloyedShares := s.App.PoolManagerKeeper.GetTakerFeeShareAgreements(s.Ctx, denomsInvolvedInRoute)
			s.Require().Equal(tc.expectedDenomShares, denomShares)
			s.Require().Equal(tc.expectedAlloyedShares, alloyedShares)
		})
	}
}

func (s *KeeperTestSuite) TestProcessDenomShareAgreements() {
	tests := map[string]struct {
		denomShareAgreements []types.TakerFeeShareAgreement
		totalTakerFees       sdk.Coins
		expectedAccumulators []types.TakerFeeSkimAccumulator
		expectedError        error
	}{
		"valid denomShareAgreements": {
			denomShareAgreements: []types.TakerFeeShareAgreement{
				{Denom: denomA, SkimPercent: osmomath.MustNewDecFromStr("0.01")},
			},
			totalTakerFees: sdk.NewCoins(sdk.NewCoin(denomA, osmomath.NewInt(1000000000))),
			expectedAccumulators: []types.TakerFeeSkimAccumulator{
				{
					Denom:            denomA,
					SkimmedTakerFees: sdk.NewCoins(sdk.NewCoin(denomA, osmomath.NewInt(10000000))),
				},
			},
			expectedError: nil,
		},
		"invalid denomShareAgreements with percentage > 1": {
			denomShareAgreements: []types.TakerFeeShareAgreement{
				{Denom: denomA, SkimPercent: osmomath.MustNewDecFromStr("1.01")},
			},
			totalTakerFees:       sdk.NewCoins(sdk.NewCoin(denomA, osmomath.NewInt(1000000000))),
			expectedAccumulators: []types.TakerFeeSkimAccumulator{},
			expectedError:        types.InvalidTakerFeeSharePercentageError{Percentage: osmomath.MustNewDecFromStr("1.01")},
		},
	}

	for name, tc := range tests {
		s.Run(name, func() {
			s.SetupTest()
			err := s.App.PoolManagerKeeper.ProcessShareAgreements(s.Ctx, tc.denomShareAgreements, tc.totalTakerFees)
			if tc.expectedError != nil {
				s.Require().Error(err)
				s.Require().Equal(tc.expectedError, err)
				return
			}
			s.Require().NoError(err)

			takerFeeShareAccumulators, err := s.App.PoolManagerKeeper.GetAllTakerFeeShareAccumulators(s.Ctx)
			s.Require().NoError(err)
			s.Require().Equal(tc.expectedAccumulators, takerFeeShareAccumulators)
		})
	}
}

func (s *KeeperTestSuite) TestProcessAlloyedAssetShareAgreements() {
	tests := map[string]struct {
		alloyedAssetShareAgreements []types.TakerFeeShareAgreement
		totalTakerFees              sdk.Coins
		expectedAccumulators        []types.TakerFeeSkimAccumulator
		expectedError               error
	}{
		"valid alloyedAssetShareAgreements": {
			alloyedAssetShareAgreements: []types.TakerFeeShareAgreement{
				{Denom: denomA, SkimPercent: osmomath.MustNewDecFromStr("0.01")},
			},
			totalTakerFees: sdk.NewCoins(sdk.NewCoin(denomA, osmomath.NewInt(1000000000))),
			expectedAccumulators: []types.TakerFeeSkimAccumulator{
				{
					Denom:            denomA,
					SkimmedTakerFees: sdk.NewCoins(sdk.NewCoin(denomA, osmomath.NewInt(10000000))),
				},
			},
			expectedError: nil,
		},
		"invalid alloyedAssetShareAgreements with percentage > 1": {
			alloyedAssetShareAgreements: []types.TakerFeeShareAgreement{
				{Denom: denomA, SkimPercent: osmomath.MustNewDecFromStr("1.01")},
			},
			totalTakerFees:       sdk.NewCoins(sdk.NewCoin(denomA, osmomath.NewInt(1000000000))),
			expectedAccumulators: []types.TakerFeeSkimAccumulator{},
			expectedError:        types.InvalidTakerFeeSharePercentageError{Percentage: osmomath.MustNewDecFromStr("1.01")},
		},
	}

	for name, tc := range tests {
		s.Run(name, func() {
			s.SetupTest()
			err := s.App.PoolManagerKeeper.ProcessShareAgreements(s.Ctx, tc.alloyedAssetShareAgreements, tc.totalTakerFees)
			if tc.expectedError != nil {
				s.Require().Error(err)
				s.Require().Equal(tc.expectedError, err)
				return
			}
			s.Require().NoError(err)

			takerFeeShareAccumulators, err := s.App.PoolManagerKeeper.GetAllTakerFeeShareAccumulators(s.Ctx)
			s.Require().NoError(err)
			s.Require().Equal(tc.expectedAccumulators, takerFeeShareAccumulators)
		})
	}
}

func (s *KeeperTestSuite) TestValidatePercentage() {
	tests := map[string]struct {
		percentage    osmomath.Dec
		expectedError error
	}{
		"valid percentage": {
			percentage:    osmomath.MustNewDecFromStr("0.5"),
			expectedError: nil,
		},
		"percentage greater than 1": {
			percentage:    osmomath.MustNewDecFromStr("1.01"),
			expectedError: types.InvalidTakerFeeSharePercentageError{Percentage: osmomath.MustNewDecFromStr("1.01")},
		},
		"negative percentage": {
			percentage:    osmomath.MustNewDecFromStr("-0.01"),
			expectedError: types.InvalidTakerFeeSharePercentageError{Percentage: osmomath.MustNewDecFromStr("-0.01")},
		},
	}

	for name, tc := range tests {
		s.Run(name, func() {
			s.SetupTest()
			err := s.App.PoolManagerKeeper.ValidatePercentage(tc.percentage)
			if tc.expectedError != nil {
				s.Require().Error(err)
				s.Require().Equal(tc.expectedError, err)
				return
			}
			s.Require().NoError(err)
		})
	}
}

func (s *KeeperTestSuite) setupTakerFeeShareAgreement(denom string, skimPercent string, skimAddress string) {
	s.App.PoolManagerKeeper.SetTakerFeeShareAgreementForDenom(s.Ctx, types.TakerFeeShareAgreement{
		Denom:       denom,
		SkimPercent: osmomath.MustNewDecFromStr(skimPercent),
		SkimAddress: skimAddress,
	})
}

// Taker fees are only charged in denoms the community pool can actually spend. Alias
// (badgeslp:) denoms are routed as tokenization transfers and have no spend path, so no
// taker fee is taken on them.
func (s *KeeperTestSuite) TestChargeTakerFeeSkipsAliasDenoms() {
	s.SetupTest()
	k := s.App.PoolManagerKeeper
	aliasDenom := "badgeslp:1:foo"
	fee := osmomath.MustNewDecFromStr("0.01")
	k.SetDenomPairTakerFee(s.Ctx, aliasDenom, FOO, fee)
	k.SetDenomPairTakerFee(s.Ctx, BAR, FOO, fee)
	s.FundAcc(s.TestAccs[0], sdk.NewCoins(sdk.NewCoin(BAR, osmomath.NewInt(1_000_000))))

	tokenIn := sdk.NewCoin(aliasDenom, osmomath.NewInt(1000))
	after, charged, err := k.ChargeTakerFee(s.Ctx, tokenIn, FOO, s.TestAccs[0], true)
	s.Require().NoError(err)
	s.Require().Equal(tokenIn.String(), after.String(), "alias denom input must be untouched")
	s.Require().True(charged.Amount.IsZero(), "no taker fee is taken in an alias denom")

	// Control: a bank denom pair with the same fee is still charged
	bankIn := sdk.NewCoin(BAR, osmomath.NewInt(1000))
	afterBank, chargedBank, err := k.ChargeTakerFee(s.Ctx, bankIn, FOO, s.TestAccs[0], true)
	s.Require().NoError(err)
	s.Require().Equal(osmomath.NewInt(990), afterBank.Amount)
	s.Require().Equal(osmomath.NewInt(10), chargedBank.Amount)
}
