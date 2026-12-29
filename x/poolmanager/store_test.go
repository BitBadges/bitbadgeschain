package poolmanager_test

import (
	"math"

	"github.com/bitbadges/bitbadgeschain/third_party/apptesting"
	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	"github.com/bitbadges/bitbadgeschain/x/poolmanager"
	"github.com/bitbadges/bitbadgeschain/x/poolmanager/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

var (
	denomA           = apptesting.DefaultTransmuterDenomA
	denomB           = apptesting.DefaultTransmuterDenomB
	denomC           = apptesting.DefaultTransmuterDenomC
	OSMO             = "uosmo"
	ATOM             = "atom"
	secondaryDenomA  = "testA"
	secondaryDenomB  = "testB"
	nonExistentDenom = "nonExistentDenom"

	oneHundred   = osmomath.NewInt(100)
	twoHundred   = osmomath.NewInt(200)
	threeHundred = osmomath.NewInt(300)

	defaultTakerFeeShareAgreements = []types.TakerFeeShareAgreement{
		{
			Denom:       denomA,
			SkimPercent: osmomath.MustNewDecFromStr("0.01"),
			SkimAddress: "osmo1785depelc44z2ezt7vf30psa9609xt0y28lrtn",
		},
		{
			Denom:       denomB,
			SkimPercent: osmomath.MustNewDecFromStr("0.02"),
			SkimAddress: "osmo1jj6t7xrevz5fhvs5zg5jtpnht2mzv539008uc2",
		},
		{
			Denom:       denomC,
			SkimPercent: osmomath.MustNewDecFromStr("0.03"),
			SkimAddress: "osmo1jermpr9yust7cyhfjme3cr08kt6n8jv6p35l39",
		},
	}

	secondaryTakerFeeShareAgreements = []types.TakerFeeShareAgreement{
		{
			Denom:       secondaryDenomA,
			SkimPercent: osmomath.MustNewDecFromStr("0.03"),
			SkimAddress: "osmo1jj6t7xrevz5fhvs5zg5jtpnht2mzv539008uc2",
		},
		{
			Denom:       secondaryDenomB,
			SkimPercent: osmomath.MustNewDecFromStr("0.04"),
			SkimAddress: "osmo1jj6t7xrevz5fhvs5zg5jtpnht2mzv539008uc3",
		},
	}
)

func (s *KeeperTestSuite) TestGetAllTakerFeeShareAgreementsMap() {
	tests := map[string]struct {
		setupFunc                         func()
		expectedTakerFeeShareAgreementMap func() map[string]types.TakerFeeShareAgreement
	}{
		"single taker fee share agreement": {
			setupFunc: func() {
				numTakerFeeShareAgreements := 1
				for i, takerFeeShareAgreement := range defaultTakerFeeShareAgreements {
					if i >= numTakerFeeShareAgreements {
						break
					}
					s.App.PoolManagerKeeper.SetTakerFeeShareAgreementForDenom(s.Ctx, takerFeeShareAgreement)
				}
			},
			expectedTakerFeeShareAgreementMap: func() map[string]types.TakerFeeShareAgreement {
				numTakerFeeShareAgreements := 1
				expectedTakerFeeShareAgreementMap := make(map[string]types.TakerFeeShareAgreement)
				for i, takerFeeShareAgreement := range defaultTakerFeeShareAgreements {
					if i >= numTakerFeeShareAgreements {
						break
					}
					expectedTakerFeeShareAgreementMap[takerFeeShareAgreement.Denom] = takerFeeShareAgreement
				}
				return expectedTakerFeeShareAgreementMap
			},
		},
		"multiple taker fee share agreements": {
			setupFunc: func() {
				for _, takerFeeShareAgreement := range defaultTakerFeeShareAgreements {
					s.App.PoolManagerKeeper.SetTakerFeeShareAgreementForDenom(s.Ctx, takerFeeShareAgreement)
				}
			},
			expectedTakerFeeShareAgreementMap: func() map[string]types.TakerFeeShareAgreement {
				expectedTakerFeeShareAgreementMap := make(map[string]types.TakerFeeShareAgreement)
				for _, takerFeeShareAgreement := range defaultTakerFeeShareAgreements {
					expectedTakerFeeShareAgreementMap[takerFeeShareAgreement.Denom] = takerFeeShareAgreement
				}
				return expectedTakerFeeShareAgreementMap
			},
		},
		"no taker fee share agreements": {
			setupFunc: func() {},
			expectedTakerFeeShareAgreementMap: func() map[string]types.TakerFeeShareAgreement {
				return make(map[string]types.TakerFeeShareAgreement)
			},
		},
	}

	for name, tc := range tests {
		s.Run(name, func() {
			s.SetupTest()

			tc.setupFunc()
			expectedTakerFeeShareAgreementMap := tc.expectedTakerFeeShareAgreementMap()

			takerFeeShareAgreementMap, err := s.App.PoolManagerKeeper.GetAllTakerFeeShareAgreementsMap(s.Ctx)
			s.Require().NoError(err)
			s.Require().Equal(expectedTakerFeeShareAgreementMap, takerFeeShareAgreementMap, "GetAllTakerFeeShareAgreementsMap() = %v, want %v", takerFeeShareAgreementMap, tc.expectedTakerFeeShareAgreementMap)
		})
	}
}

func (s *KeeperTestSuite) TestGetAllTakerFeesShareAgreements() {
	tests := map[string]struct {
		setupFunc                       func()
		expectedTakerFeeShareAgreements func() []types.TakerFeeShareAgreement
	}{
		"single taker fee share agreement": {
			setupFunc: func() {
				numTakerFeeShareAgreements := 1
				for i, takerFeeShareAgreement := range defaultTakerFeeShareAgreements {
					if i >= numTakerFeeShareAgreements {
						break
					}
					s.App.PoolManagerKeeper.SetTakerFeeShareAgreementForDenom(s.Ctx, takerFeeShareAgreement)
				}
			},
			expectedTakerFeeShareAgreements: func() []types.TakerFeeShareAgreement {
				numTakerFeeShareAgreements := 1
				var expectedTakerFeeShareAgreements []types.TakerFeeShareAgreement
				for i, takerFeeShareAgreement := range defaultTakerFeeShareAgreements {
					if i >= numTakerFeeShareAgreements {
						break
					}
					expectedTakerFeeShareAgreements = append(expectedTakerFeeShareAgreements, takerFeeShareAgreement)
				}
				return expectedTakerFeeShareAgreements
			},
		},
		"multiple taker fee share agreements": {
			setupFunc: func() {
				for _, takerFeeShareAgreement := range defaultTakerFeeShareAgreements {
					s.App.PoolManagerKeeper.SetTakerFeeShareAgreementForDenom(s.Ctx, takerFeeShareAgreement)
				}
			},
			expectedTakerFeeShareAgreements: func() []types.TakerFeeShareAgreement {
				return defaultTakerFeeShareAgreements
			},
		},
		"no taker fee share agreements": {
			setupFunc: func() {},
			expectedTakerFeeShareAgreements: func() []types.TakerFeeShareAgreement {
				return []types.TakerFeeShareAgreement{}
			},
		},
	}

	for name, tc := range tests {
		s.Run(name, func() {
			s.SetupTest()

			tc.setupFunc()
			expectedTakerFeeShareAgreements := tc.expectedTakerFeeShareAgreements()

			takerFeeShareAgreements, err := s.App.PoolManagerKeeper.GetAllTakerFeesShareAgreements(s.Ctx)
			s.Require().NoError(err)
			s.Require().Equal(expectedTakerFeeShareAgreements, takerFeeShareAgreements, "GetAllTakerFeesShareAgreements() = %v, want %v", takerFeeShareAgreements, expectedTakerFeeShareAgreements)
		})
	}
}

func (s *KeeperTestSuite) TestSetTakerFeeShareAgreementForDenom() {
	tests := map[string]struct {
		setupFunc                      func()
		denomToRequest                 string
		expectedTakerFeeShareAgreement types.TakerFeeShareAgreement
		expectedFound                  bool
	}{
		"set one taker fee share agreement, get same taker fee share agreement": {
			setupFunc: func() {
				numTakerFeeShareAgreements := 1
				for i, takerFeeShareAgreement := range defaultTakerFeeShareAgreements {
					if i >= numTakerFeeShareAgreements {
						break
					}
					err := s.App.PoolManagerKeeper.SetTakerFeeShareAgreementForDenom(s.Ctx, takerFeeShareAgreement)
					s.Require().NoError(err)
				}
			},
			denomToRequest:                 denomA,
			expectedTakerFeeShareAgreement: defaultTakerFeeShareAgreements[0],
			expectedFound:                  true,
		},
		"set three taker fee share agreements, get one of the three taker fee share agreements": {
			setupFunc: func() {
				for _, takerFeeShareAgreement := range defaultTakerFeeShareAgreements {
					s.App.PoolManagerKeeper.SetTakerFeeShareAgreementForDenom(s.Ctx, takerFeeShareAgreement)
				}
			},
			denomToRequest:                 denomB,
			expectedTakerFeeShareAgreement: defaultTakerFeeShareAgreements[1],
			expectedFound:                  true,
		},
		"set three taker fee share agreements, attempt to get taker fee share agreement for denom that does not exist": {
			setupFunc: func() {
				for _, takerFeeShareAgreement := range defaultTakerFeeShareAgreements {
					s.App.PoolManagerKeeper.SetTakerFeeShareAgreementForDenom(s.Ctx, takerFeeShareAgreement)
				}
			},
			denomToRequest: nonExistentDenom,
			expectedFound:  false,
		},
	}

	for name, tc := range tests {
		s.Run(name, func() {
			s.SetupTest()
			tc.setupFunc()

			takerFeeShareAgreements, found := s.App.PoolManagerKeeper.GetTakerFeeShareAgreementFromDenom(s.Ctx, tc.denomToRequest)
			if tc.expectedFound {
				s.Require().True(found)
				s.Require().Equal(tc.expectedTakerFeeShareAgreement, takerFeeShareAgreements)
			} else {
				s.Require().False(found)
			}
		})
	}
}

func (s *KeeperTestSuite) TestGetTakerFeeShareDenomsToAccruedValue() {
	tests := map[string]struct {
		setupFunc            func()
		takerFeeShareDenom   string
		takerFeeChargedDenom string
		expectedValue        osmomath.Int
		expectedError        error
	}{
		"tier denom accrued denom value, retrieve denom value": {
			setupFunc: func() {
				err := s.App.PoolManagerKeeper.SetTakerFeeShareDenomsToAccruedValue(s.Ctx, denomA, denomB, oneHundred)
				s.Require().NoError(err)
			},
			takerFeeShareDenom:   denomA,
			takerFeeChargedDenom: denomB,
			expectedValue:        oneHundred,
		},
		"tier denom did not accrue value, nothing to retrieve, so not found": {
			setupFunc:            func() {},
			takerFeeShareDenom:   denomA,
			takerFeeChargedDenom: denomB,
			expectedError:        types.NoAccruedValueError{TakerFeeShareDenom: denomA, TakerFeeChargedDenom: denomB},
		},
		"tier denom accrued denom value, retrieve different denom value, so not found": {
			setupFunc: func() {
				err := s.App.PoolManagerKeeper.SetTakerFeeShareDenomsToAccruedValue(s.Ctx, denomA, denomB, oneHundred)
				s.Require().NoError(err)
			},
			takerFeeShareDenom:   denomA,
			takerFeeChargedDenom: nonExistentDenom,
			expectedError:        types.NoAccruedValueError{TakerFeeShareDenom: denomA, TakerFeeChargedDenom: nonExistentDenom},
		},
	}

	for name, tc := range tests {
		s.Run(name, func() {
			s.SetupTest()

			tc.setupFunc()

			value, err := s.App.PoolManagerKeeper.GetTakerFeeShareDenomsToAccruedValue(s.Ctx, tc.takerFeeShareDenom, tc.takerFeeChargedDenom)
			if tc.expectedError != nil {
				s.Require().Error(err)
				s.Require().Equal(tc.expectedError.Error(), err.Error())
			} else {
				s.Require().NoError(err)
				s.Require().Equal(tc.expectedValue, value)
			}
		})
	}
}

func (s *KeeperTestSuite) TestSetTakerFeeShareDenomsToAccruedValue() {
	tests := map[string]struct {
		setupFunc     func()
		tierDenom     string
		takerFeeDenom string
		accruedValue  osmomath.Int
		expectErr     bool
	}{
		"set value that was previously non existent": {
			setupFunc:     func() {},
			tierDenom:     denomA,
			takerFeeDenom: denomB,
			accruedValue:  oneHundred,
			expectErr:     false,
		},
		"set value lower than what it previously was, should override": {
			setupFunc: func() {
				err := s.App.PoolManagerKeeper.SetTakerFeeShareDenomsToAccruedValue(s.Ctx, denomA, denomB, twoHundred)
				s.Require().NoError(err)
			},
			tierDenom:     denomA,
			takerFeeDenom: denomB,
			accruedValue:  oneHundred,
			expectErr:     false,
		},
		"set value greater than what it previously was, should override": {
			setupFunc: func() {
				err := s.App.PoolManagerKeeper.SetTakerFeeShareDenomsToAccruedValue(s.Ctx, denomA, denomB, twoHundred)
				s.Require().NoError(err)
			},
			tierDenom:     denomA,
			takerFeeDenom: denomB,
			accruedValue:  threeHundred,
			expectErr:     false,
		},
	}

	for name, tc := range tests {
		s.Run(name, func() {
			s.SetupTest()

			tc.setupFunc()

			err := s.App.PoolManagerKeeper.SetTakerFeeShareDenomsToAccruedValue(s.Ctx, tc.tierDenom, tc.takerFeeDenom, tc.accruedValue)
			if tc.expectErr {
				s.Require().Error(err)
			} else {
				s.Require().NoError(err)

				value, err := s.App.PoolManagerKeeper.GetTakerFeeShareDenomsToAccruedValue(s.Ctx, tc.tierDenom, tc.takerFeeDenom)
				s.Require().NoError(err)
				s.Require().Equal(tc.accruedValue, value, "GetTakerFeeShareDenomsToAccruedValue() = %v, want %v", value, tc.accruedValue)
			}
		})
	}
}

func (s *KeeperTestSuite) TestIncreaseTakerFeeShareDenomsToAccruedValue() {
	tests := map[string]struct {
		setupFunc          func()
		takerFeeShareDenom string
		takerFeeDenom      string
		additiveValue      osmomath.Int
		expectedValue      osmomath.Int
		expectErr          bool
	}{
		"increase value that was previously non existent": {
			setupFunc:          func() {},
			takerFeeShareDenom: denomA,
			takerFeeDenom:      denomB,
			additiveValue:      oneHundred,
			expectedValue:      oneHundred,
			expectErr:          false,
		},
		"increase value that was previously set": {
			setupFunc: func() {
				err := s.App.PoolManagerKeeper.SetTakerFeeShareDenomsToAccruedValue(s.Ctx, denomA, denomB, twoHundred)
				s.Require().NoError(err)
			},
			takerFeeShareDenom: denomA,
			takerFeeDenom:      denomB,
			additiveValue:      oneHundred,
			expectedValue:      threeHundred,
			expectErr:          false,
		},
		"increase value with zero additive value": {
			setupFunc: func() {
				err := s.App.PoolManagerKeeper.SetTakerFeeShareDenomsToAccruedValue(s.Ctx, denomA, denomB, twoHundred)
				s.Require().NoError(err)
			},
			takerFeeShareDenom: denomA,
			takerFeeDenom:      denomB,
			additiveValue:      osmomath.ZeroInt(),
			expectedValue:      twoHundred,
			expectErr:          false,
		},
		"increase value with very large additive value": {
			setupFunc: func() {
				err := s.App.PoolManagerKeeper.SetTakerFeeShareDenomsToAccruedValue(s.Ctx, denomA, denomB, twoHundred)
				s.Require().NoError(err)
			},
			takerFeeShareDenom: denomA,
			takerFeeDenom:      denomB,
			additiveValue:      osmomath.NewIntFromUint64(math.MaxUint64),
			expectedValue:      osmomath.NewIntFromUint64(math.MaxUint64).Add(twoHundred),
			expectErr:          false,
		},
	}

	for name, tc := range tests {
		s.Run(name, func() {
			s.SetupTest()

			tc.setupFunc()

			err := s.App.PoolManagerKeeper.IncreaseTakerFeeShareDenomsToAccruedValue(s.Ctx, tc.takerFeeShareDenom, tc.takerFeeDenom, tc.additiveValue)
			if tc.expectErr {
				s.Require().Error(err)
			} else {
				s.Require().NoError(err)

				value, err := s.App.PoolManagerKeeper.GetTakerFeeShareDenomsToAccruedValue(s.Ctx, tc.takerFeeShareDenom, tc.takerFeeDenom)
				s.Require().NoError(err)
				s.Require().Equal(tc.expectedValue, value, "GetTakerFeeShareDenomsToAccruedValue() = %v, want %v", value, tc.expectedValue)
			}
		})
	}
}

func (s *KeeperTestSuite) TestGetAllTakerFeeShareAccumulators() {
	tests := map[string]struct {
		setupFunc            func()
		expectedAccumulators []types.TakerFeeSkimAccumulator
	}{
		"no accumulators": {
			setupFunc:            func() {},
			expectedAccumulators: []types.TakerFeeSkimAccumulator{},
		},
		"single accumulator": {
			setupFunc: func() {
				err := s.App.PoolManagerKeeper.SetTakerFeeShareDenomsToAccruedValue(s.Ctx, denomA, OSMO, oneHundred)
				s.Require().NoError(err)
			},
			expectedAccumulators: []types.TakerFeeSkimAccumulator{
				{
					Denom:            denomA,
					SkimmedTakerFees: sdk.NewCoins(sdk.NewCoin(OSMO, oneHundred)),
				},
			},
		},
		"multiple accumulators": {
			setupFunc: func() {
				err := s.App.PoolManagerKeeper.SetTakerFeeShareDenomsToAccruedValue(s.Ctx, denomA, OSMO, oneHundred)
				s.Require().NoError(err)
				err = s.App.PoolManagerKeeper.SetTakerFeeShareDenomsToAccruedValue(s.Ctx, denomA, ATOM, twoHundred)
				s.Require().NoError(err)
			},
			expectedAccumulators: []types.TakerFeeSkimAccumulator{
				{
					Denom:            denomA,
					SkimmedTakerFees: sdk.NewCoins(sdk.NewCoin(OSMO, oneHundred), sdk.NewCoin(ATOM, twoHundred)),
				},
			},
		},
	}

	for name, tc := range tests {
		s.Run(name, func() {
			s.SetupTest()

			tc.setupFunc()

			accumulators, err := s.App.PoolManagerKeeper.GetAllTakerFeeShareAccumulators(s.Ctx)
			s.Require().NoError(err)
			s.Require().Equal(tc.expectedAccumulators, accumulators, "GetAllTakerFeeShareAccumulators() = %v, want %v", accumulators, tc.expectedAccumulators)
		})
	}
}

func (s *KeeperTestSuite) TestDeleteAllTakerFeeShareAccumulatorsForTakerFeeShareDenom() {
	tests := map[string]struct {
		setupFunc                      func()
		takerFeeShareDenom             string
		expectedNumOfAccumsAfterDelete uint64
	}{
		"delete non-existent accumulators": {
			setupFunc:                      func() {},
			takerFeeShareDenom:             denomA,
			expectedNumOfAccumsAfterDelete: 0,
		},
		"delete existing accumulators": {
			setupFunc: func() {
				err := s.App.PoolManagerKeeper.SetTakerFeeShareDenomsToAccruedValue(s.Ctx, denomA, OSMO, oneHundred)
				s.Require().NoError(err)
				err = s.App.PoolManagerKeeper.SetTakerFeeShareDenomsToAccruedValue(s.Ctx, denomA, ATOM, twoHundred)
				s.Require().NoError(err)
			},
			takerFeeShareDenom:             denomA,
			expectedNumOfAccumsAfterDelete: 0,
		},
		"delete existing accumulators for non existent tier denom": {
			setupFunc: func() {
				err := s.App.PoolManagerKeeper.SetTakerFeeShareDenomsToAccruedValue(s.Ctx, denomA, OSMO, oneHundred)
				s.Require().NoError(err)
				err = s.App.PoolManagerKeeper.SetTakerFeeShareDenomsToAccruedValue(s.Ctx, denomA, ATOM, twoHundred)
				s.Require().NoError(err)
			},
			takerFeeShareDenom:             "nonExistentTierDenom",
			expectedNumOfAccumsAfterDelete: 1,
		},
		"delete existing accumulators for tier denom with accumulators": {
			setupFunc: func() {
				err := s.App.PoolManagerKeeper.SetTakerFeeShareDenomsToAccruedValue(s.Ctx, denomA, OSMO, oneHundred)
				s.Require().NoError(err)
				err = s.App.PoolManagerKeeper.SetTakerFeeShareDenomsToAccruedValue(s.Ctx, denomA, ATOM, twoHundred)
				s.Require().NoError(err)
				err = s.App.PoolManagerKeeper.SetTakerFeeShareDenomsToAccruedValue(s.Ctx, denomC, OSMO, oneHundred)
				s.Require().NoError(err)
				err = s.App.PoolManagerKeeper.SetTakerFeeShareDenomsToAccruedValue(s.Ctx, denomC, ATOM, twoHundred)
				s.Require().NoError(err)
			},
			takerFeeShareDenom:             denomC,
			expectedNumOfAccumsAfterDelete: 1,
		},
		"delete prefix denom does not delete longer prefix-matching denom (uusd vs uusdc)": {
			setupFunc: func() {
				err := s.App.PoolManagerKeeper.SetTakerFeeShareDenomsToAccruedValue(s.Ctx, "uusd", OSMO, oneHundred)
				s.Require().NoError(err)
				err = s.App.PoolManagerKeeper.SetTakerFeeShareDenomsToAccruedValue(s.Ctx, "uusdc", OSMO, twoHundred)
				s.Require().NoError(err)
			},
			takerFeeShareDenom:             "uusd",
			expectedNumOfAccumsAfterDelete: 1,
		},
		"delete prefix denom does not delete longer prefix-matching denom (badgeslp:1 vs badgeslp:10)": {
			setupFunc: func() {
				err := s.App.PoolManagerKeeper.SetTakerFeeShareDenomsToAccruedValue(s.Ctx, "badgeslp:1", OSMO, oneHundred)
				s.Require().NoError(err)
				err = s.App.PoolManagerKeeper.SetTakerFeeShareDenomsToAccruedValue(s.Ctx, "badgeslp:10", OSMO, twoHundred)
				s.Require().NoError(err)
			},
			takerFeeShareDenom:             "badgeslp:1",
			expectedNumOfAccumsAfterDelete: 1,
		},
	}

	for name, tc := range tests {
		s.Run(name, func() {
			s.SetupTest()

			tc.setupFunc()

			s.App.PoolManagerKeeper.DeleteAllTakerFeeShareAccumulatorsForTakerFeeShareDenom(s.Ctx, tc.takerFeeShareDenom)

			accumulators, err := s.App.PoolManagerKeeper.GetAllTakerFeeShareAccumulators(s.Ctx)
			s.Require().NoError(err)
			s.Require().Len(accumulators, int(tc.expectedNumOfAccumsAfterDelete))
		})
	}
}

func (s *KeeperTestSuite) TestCalculateTakerFeeShareAgreements() {
	tests := map[string]struct {
		totalPoolLiquidity   []sdk.Coin
		normalizationFactors map[string]osmomath.Dec
		setupFunc            func()
		expected             []types.TakerFeeShareAgreement
		expectedErr          error
	}{
		"successful calculation": {
			totalPoolLiquidity: []sdk.Coin{
				{Denom: denomA, Amount: oneHundred},
				{Denom: denomB, Amount: twoHundred},
			},
			normalizationFactors: map[string]osmomath.Dec{
				denomA: osmomath.OneDec(),
				denomB: osmomath.MustNewDecFromStr("10"),
			},
			setupFunc: func() {
				setTakerFeeShareAgreements(s.Ctx, &s.App.PoolManagerKeeper, defaultTakerFeeShareAgreements[:2])
			},
			expected: modifySkimPercent(defaultTakerFeeShareAgreements[:2], []osmomath.Dec{
				osmomath.MustNewDecFromStr("1000").Quo(osmomath.MustNewDecFromStr("1200")),
				osmomath.MustNewDecFromStr("200").Quo(osmomath.MustNewDecFromStr("1200")),
			}),
			expectedErr: nil,
		},
		"error: total alloyed liquidity is zero": {
			totalPoolLiquidity: []sdk.Coin{
				{Denom: denomA, Amount: osmomath.ZeroInt()},
				{Denom: denomB, Amount: osmomath.ZeroInt()},
			},
			normalizationFactors: map[string]osmomath.Dec{
				denomA: osmomath.OneDec(),
				denomB: osmomath.OneDec(),
			},
			setupFunc: func() {
				setTakerFeeShareAgreements(s.Ctx, &s.App.PoolManagerKeeper, defaultTakerFeeShareAgreements[:2])
			},
			expected:    nil,
			expectedErr: types.ErrTotalAlloyedLiquidityIsZero,
		},
	}

	for name, tc := range tests {
		s.Run(name, func() {
			s.SetupTest()
			tc.setupFunc()
			actual, err := s.App.PoolManagerKeeper.CalculateTakerFeeShareAgreements(s.Ctx, tc.totalPoolLiquidity, tc.normalizationFactors)
			if tc.expectedErr != nil {
				s.Require().Error(err)
				s.Require().Equal(tc.expectedErr.Error(), err.Error())
			} else {
				s.Require().NoError(err)
				s.Require().Equal(tc.expected, actual)
			}
		})
	}
}

func setTakerFeeShareAgreements(ctx sdk.Context, keeper *poolmanager.Keeper, agreements []types.TakerFeeShareAgreement) {
	for _, agreement := range agreements {
		err := keeper.SetTakerFeeShareAgreementForDenom(ctx, agreement)
		if err != nil {
			panic(err)
		}
	}
}

func modifySkimPercent(agreements []types.TakerFeeShareAgreement, factors []osmomath.Dec) []types.TakerFeeShareAgreement {
	if len(agreements) != len(factors) {
		panic("length of agreements and factors must match")
	}
	modified := make([]types.TakerFeeShareAgreement, len(agreements))
	for i, agreement := range agreements {
		modified[i] = agreement
		if factors[i].IsZero() {
			modified[i].SkimPercent = osmomath.ZeroDec()
		} else {
			modified[i].SkimPercent = agreement.SkimPercent.Mul(factors[i])
		}
	}
	return modified
}

func createExpectedTakerFeeShareAgreementsMap(agreements []types.TakerFeeShareAgreement) map[string]types.TakerFeeShareAgreement {
	expectedTakerFeeShareAgreements := make(map[string]types.TakerFeeShareAgreement)
	for _, agreement := range agreements {
		expectedTakerFeeShareAgreements[agreement.Denom] = agreement
	}
	return expectedTakerFeeShareAgreements
}
