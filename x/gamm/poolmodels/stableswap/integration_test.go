// This file contains integration tests exercising stableswap pool creation and
// scaling-factor adjustments against the active keeper state.
package stableswap_test

import (
	"testing"

	"github.com/cometbft/cometbft/crypto/ed25519"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/suite"

	"github.com/bitbadges/bitbadgeschain/third_party/apptesting"
	"github.com/bitbadges/bitbadgeschain/x/gamm/poolmodels/stableswap"
	"github.com/bitbadges/bitbadgeschain/x/gamm/types"
)

type TestSuite struct {
	apptesting.KeeperTestHelper
}

func TestTestSuite(t *testing.T) {
	suite.Run(t, new(TestSuite))
}

func (suite *TestSuite) SetupTest() {
	suite.Setup()
}

// TestSetScalingFactors verifies stableswap pool creation via PoolManagerKeeper,
// MsgStableSwapAdjustScalingFactors validation, controller authorization,
// distinct updated scaling factors, and post-adjustment pool state persistence.
// Note: stableswap.MsgServer is intentionally not registered in x/gamm/module.go
// on this chain, so the test exercises PoolManagerKeeper.CreatePool, GammKeeper
// state/codec round-tripping, and Pool.SetScalingFactors directly.
func (s *TestSuite) TestSetScalingFactors() {
	pk1 := ed25519.GenPrivKey().PubKey()
	controllerAddr := sdk.AccAddress(pk1.Address())
	pk2 := ed25519.GenPrivKey().PubKey()
	unauthorizedAddr := sdk.AccAddress(pk2.Address())

	initialScalingFactors := []uint64{1, 1}
	updatedScalingFactors := []uint64{2, 3}

	tests := map[string]struct {
		sender                 sdk.AccAddress
		updatedFactors         []uint64
		expectedScalingFactors []uint64
		expectedErr            error
	}{
		"authorized controller updates scaling factors to distinct values": {
			sender:                 controllerAddr,
			updatedFactors:         updatedScalingFactors,
			expectedScalingFactors: updatedScalingFactors,
		},
		"unauthorized sender rejected and pool scaling factors remain unchanged": {
			sender:                 unauthorizedAddr,
			updatedFactors:         updatedScalingFactors,
			expectedScalingFactors: initialScalingFactors,
			expectedErr:            types.ErrNotScalingFactorGovernor,
		},
		"invalid scaling factor length rejected and pool scaling factors remain unchanged": {
			sender:                 controllerAddr,
			updatedFactors:         []uint64{2, 3, 4},
			expectedScalingFactors: initialScalingFactors,
			expectedErr:            types.ErrInvalidScalingFactorLength,
		},
	}

	for name, tc := range tests {
		s.Run(name, func() {
			s.SetupTest()

			createMsg := *baseCreatePoolMsgGen(controllerAddr)
			createMsg.ScalingFactorController = controllerAddr.String()
			s.Require().NoError(createMsg.ValidateBasic())

			s.FundAcc(controllerAddr, createMsg.InitialPoolLiquidity.Sort())
			poolID, err := s.App.PoolManagerKeeper.CreatePool(s.Ctx, &createMsg)
			s.Require().NoError(err)

			// Verify initial on-chain pool state.
			poolI, err := s.App.GammKeeper.GetPoolAndPoke(s.Ctx, poolID)
			s.Require().NoError(err)
			stablePool, ok := poolI.(*stableswap.Pool)
			s.Require().True(ok)
			s.Require().Equal(initialScalingFactors, stablePool.GetScalingFactors())
			s.Require().Equal(controllerAddr.String(), stablePool.ScalingFactorController)

			// Construct and validate MsgStableSwapAdjustScalingFactors.
			adjustMsg := stableswap.NewMsgStableSwapAdjustScalingFactors(tc.sender.String(), poolID, tc.updatedFactors)
			s.Require().NoError(adjustMsg.ValidateBasic())
			s.Require().Nil(s.App.BaseApp.MsgServiceRouter().Handler(&adjustMsg), "stableswap MsgServer is intentionally unregistered on this chain")

			err = stablePool.SetScalingFactors(s.Ctx, adjustMsg.ScalingFactors, adjustMsg.Sender)
			if tc.expectedErr != nil {
				s.Require().ErrorIs(err, tc.expectedErr)
				s.Require().Equal(tc.expectedScalingFactors, stablePool.GetScalingFactors())

				// Confirm persisted on-chain pool state is untouched.
				reloadedI, reloadErr := s.App.GammKeeper.GetPoolAndPoke(s.Ctx, poolID)
				s.Require().NoError(reloadErr)
				reloadedPool, ok := reloadedI.(*stableswap.Pool)
				s.Require().True(ok)
				s.Require().Equal(initialScalingFactors, reloadedPool.GetScalingFactors())
				return
			}

			s.Require().NoError(err)
			s.Require().Equal(tc.expectedScalingFactors, stablePool.GetScalingFactors())

			// Persist updated pool state and assert post-update on-chain state after reload.
			s.Require().NoError(s.App.GammKeeper.OverwritePoolV15MigrationUnsafe(s.Ctx, stablePool))
			reloadedI, err := s.App.GammKeeper.GetPoolAndPoke(s.Ctx, poolID)
			s.Require().NoError(err)
			reloadedPool, ok := reloadedI.(*stableswap.Pool)
			s.Require().True(ok)
			s.Require().Equal(tc.expectedScalingFactors, reloadedPool.GetScalingFactors())
			s.Require().Equal(controllerAddr.String(), reloadedPool.ScalingFactorController)
			s.Require().Equal(createMsg.InitialPoolLiquidity.Sort(), reloadedPool.GetTotalPoolLiquidity(s.Ctx))
		})
	}
}
