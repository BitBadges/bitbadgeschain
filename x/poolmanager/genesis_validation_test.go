package poolmanager_test

import (
	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	"github.com/bitbadges/bitbadgeschain/x/poolmanager/types"
)

func (s *KeeperTestSuite) TestGenesisValidationAndNilTakerFeesTracker() {
	// InitGenesis with nil TakerFeesTracker must not panic.
	gs := types.DefaultGenesis()
	gs.TakerFeesTracker = nil
	s.Require().NotPanics(func() {
		s.App.PoolManagerKeeper.InitGenesis(s.Ctx, gs)
	})

	// InitGenesis with nil GenesisState panics with clear error.
	s.Require().Panics(func() {
		s.App.PoolManagerKeeper.InitGenesis(s.Ctx, nil)
	})

	// Validate rejects denom pair taker fees exceeding MaxDenomPairTakerFee (5%).
	overCap := types.DefaultGenesis()
	overCap.DenomPairTakerFeeStore = []types.DenomPairTakerFee{
		{
			TokenInDenom:  "uatom",
			TokenOutDenom: "ubadge",
			TakerFee:      osmomath.MustNewDecFromStr("0.06"),
		},
	}
	s.Require().Error(overCap.Validate())

	// Validate rejects identical denoms in pair taker fee store.
	sameDenom := types.DefaultGenesis()
	sameDenom.DenomPairTakerFeeStore = []types.DenomPairTakerFee{
		{
			TokenInDenom:  "ubadge",
			TokenOutDenom: "ubadge",
			TakerFee:      osmomath.MustNewDecFromStr("0.01"),
		},
	}
	s.Require().Error(sameDenom.Validate())

	// Validate accepts denom pair taker fee equal to MaxDenomPairTakerFee (5%).
	atCap := types.DefaultGenesis()
	atCap.DenomPairTakerFeeStore = []types.DenomPairTakerFee{
		{
			TokenInDenom:  "uatom",
			TokenOutDenom: "ubadge",
			TakerFee:      types.MaxDenomPairTakerFee,
		},
	}
	s.Require().NoError(atCap.Validate())
}
