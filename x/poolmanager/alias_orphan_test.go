package poolmanager_test

import sdk "github.com/cosmos/cosmos-sdk/types"

// TestUnregisteredAliasDenomsRejectedInBank verifies that badgeslp: denoms cannot
// circulate via raw x/bank (even if unregistered) and are never marked ICS20-compatible.
func (s *KeeperTestSuite) TestUnregisteredAliasDenomsRejectedInBank() {
	coin := sdk.NewInt64Coin("badgeslp:99999:orphan", 1000)

	// SendRestrictionFn blocks raw x/bank transfers of any badgeslp: denom.
	err := s.App.BankKeeper.MintCoins(s.Ctx, "mint", sdk.NewCoins(coin))
	s.Require().NoError(err)
	err = s.App.BankKeeper.SendCoinsFromModuleToAccount(s.Ctx, "mint", s.TestAccs[0], sdk.NewCoins(coin))
	s.Require().Error(err)

	// SendmanagerKeeper also rejects unregistered alias denoms rather than sending via raw x/bank.
	err = s.App.SendmanagerKeeper.SendCoinWithAliasRouting(s.Ctx, s.TestAccs[0], s.TestAccs[1], &coin)
	s.Require().Error(err)
	s.Require().True(s.App.BankKeeper.GetBalance(s.Ctx, s.TestAccs[1], coin.Denom).IsZero())

	// Unregistered badgeslp: denoms are never ICS20-compatible.
	s.Require().False(s.App.SendmanagerKeeper.IsICS20Compatible(s.Ctx, coin.Denom))
}
