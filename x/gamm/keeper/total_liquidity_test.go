package keeper_test

import (
	"fmt"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
)

func (s *KeeperTestSuite) TestGetTotalLiquidity_MatchesCanonicalCoins() {
	s.SetupTest()
	k := s.App.GammKeeper

	// Empty store yields an empty, valid canonical Coins slice.
	empty, err := k.GetTotalLiquidity(s.Ctx)
	s.Require().NoError(err)
	s.Require().NotNil(empty)
	s.Require().Empty(empty)
	s.Require().True(empty.IsValid())

	// Seed out-of-order denoms (more than the initial pre-allocated capacity)
	// including entries that will be zeroed out in state.
	initial := sdk.Coins{
		sdk.NewInt64Coin("zebra", 900),
		sdk.NewInt64Coin("alpha", 150),
		sdk.NewInt64Coin("ubadge", 5000),
		sdk.NewInt64Coin("uatom", 3200),
		sdk.NewInt64Coin("drained", 750),
		sdk.NewInt64Coin("zeroinit", 0),
	}
	for i := 0; i < 20; i++ {
		initial = append(initial, sdk.NewInt64Coin(fmt.Sprintf("denom%02d", 19-i), int64((i+1)*10)))
	}
	k.RecordTotalLiquidityIncrease(s.Ctx, initial)

	// Drain "drained" back to 0 so a zero-amount record remains stored in the KVStore.
	k.RecordTotalLiquidityDecrease(s.Ctx, sdk.Coins{sdk.NewInt64Coin("drained", 750)})
	s.Require().Equal(osmomath.ZeroInt(), k.GetDenomLiquidity(s.Ctx, "drained"))
	s.Require().Equal(osmomath.ZeroInt(), k.GetDenomLiquidity(s.Ctx, "zeroinit"))

	// Reference canonical Coins constructed via IterateDenomLiquidity + Coins.Add.
	reference := sdk.Coins{}
	k.IterateDenomLiquidity(s.Ctx, func(coin sdk.Coin) bool {
		reference = reference.Add(coin)
		return false
	})

	actual, err := k.GetTotalLiquidity(s.Ctx)
	s.Require().NoError(err)
	s.Require().True(actual.IsValid(), "GetTotalLiquidity must return canonical sorted positive Coins")
	s.Require().True(actual.IsAllPositive(), "GetTotalLiquidity must filter out zero-balance denoms")
	s.Require().Equal(osmomath.ZeroInt(), actual.AmountOf("drained"))
	s.Require().Equal(osmomath.ZeroInt(), actual.AmountOf("zeroinit"))
	s.Require().Equal(reference, actual)

	// Verify explicit sorted order and exact amounts for key denoms.
	for i := 1; i < len(actual); i++ {
		s.Require().Less(actual[i-1].Denom, actual[i].Denom)
	}
	s.Require().Equal(osmomath.NewInt(150), actual.AmountOf("alpha"))
	s.Require().Equal(osmomath.NewInt(3200), actual.AmountOf("uatom"))
	s.Require().Equal(osmomath.NewInt(5000), actual.AmountOf("ubadge"))
	s.Require().Equal(osmomath.NewInt(900), actual.AmountOf("zebra"))
}
