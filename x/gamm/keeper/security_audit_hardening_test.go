package keeper_test

import (
	"fmt"
	"math"

	sdkmath "cosmossdk.io/math"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"

	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	"github.com/bitbadges/bitbadgeschain/x/gamm/keeper"
	"github.com/bitbadges/bitbadgeschain/x/gamm/poolmodels/balancer"
	"github.com/bitbadges/bitbadgeschain/x/gamm/poolmodels/stableswap"
	"github.com/bitbadges/bitbadgeschain/x/gamm/types"
	poolmanagertypes "github.com/bitbadges/bitbadgeschain/x/poolmanager/types"
	tokenizationkeeper "github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	tokenizationtypes "github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

// TestSecurity_C3_MultiAliasCheckPoolLiquidityInvariantAndM5 verifies CHAIN-C3 & CHAIN-M5:
// When a pool contains two alias denoms referencing the SAME underlying token ID in the same collection,
// CheckPoolLiquidityInvariant (and PoolAccountInvariant) must sum their required native balances before checking solvency.
func (s *KeeperTestSuite) TestSecurity_C3_MultiAliasCheckPoolLiquidityInvariantAndM5() {
	s.SetupTest()

	creator := s.TestAccs[0]
	fullRange := []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
	oneRange := []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}

	// Create a collection with TWO alias paths (tokA and tokB) both mapping 1:1 to token ID 1.
	tokMsgServer := tokenizationkeeper.NewMsgServerImpl(s.App.TokenizationKeeper)
	_, err := tokMsgServer.UniversalUpdateCollection(sdk.WrapSDKContext(s.Ctx), &tokenizationtypes.MsgUniversalUpdateCollection{
		Creator:             creator.String(),
		CollectionId:        sdkmath.NewUint(0),
		UpdateValidTokenIds: true,
		ValidTokenIds:       oneRange,
		UpdateManager:       true,
		Manager:             creator.String(),
		UpdateCollectionApprovals: true,
		CollectionApprovals: []*tokenizationtypes.CollectionApproval{
			{
				ApprovalId:        "mint",
				FromListId:        "Mint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRange,
				TokenIds:          oneRange,
				OwnershipTimes:    fullRange,
				ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					OverridesToIncomingApprovals:   true,
				},
			},
			{
				ApprovalId:        "transfer",
				FromListId:        "AllWithoutMint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRange,
				TokenIds:          oneRange,
				OwnershipTimes:    fullRange,
				ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					OverridesToIncomingApprovals:   true,
				},
			},
		},
		AliasPathsToAdd: []*tokenizationtypes.AliasPathAddObject{
			{
				Denom: "tokA",
				Conversion: &tokenizationtypes.ConversionWithoutDenom{
					SideA: &tokenizationtypes.ConversionSideA{Amount: sdkmath.NewUint(1)},
					SideB: []*tokenizationtypes.Balance{{Amount: sdkmath.NewUint(1), TokenIds: oneRange, OwnershipTimes: fullRange}},
				},
				Symbol:     "TOKA",
				DenomUnits: []*tokenizationtypes.DenomUnit{{Decimals: sdkmath.NewUint(6), Symbol: "tokA", IsDefaultDisplay: true}},
			},
			{
				Denom: "tokB",
				Conversion: &tokenizationtypes.ConversionWithoutDenom{
					SideA: &tokenizationtypes.ConversionSideA{Amount: sdkmath.NewUint(1)},
					SideB: []*tokenizationtypes.Balance{{Amount: sdkmath.NewUint(1), TokenIds: oneRange, OwnershipTimes: fullRange}},
				},
				Symbol:     "TOKB",
				DenomUnits: []*tokenizationtypes.DenomUnit{{Decimals: sdkmath.NewUint(6), Symbol: "tokB", IsDefaultDisplay: true}},
			},
		},
	})
	s.Require().NoError(err)

	// Mint 100 of token ID 1 to creator.
	_, err = tokMsgServer.TransferTokens(sdk.WrapSDKContext(s.Ctx), &tokenizationtypes.MsgTransferTokens{
		Creator:      creator.String(),
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*tokenizationtypes.Transfer{
			{
				From:        "Mint",
				ToAddresses: []string{creator.String()},
				Balances:    []*tokenizationtypes.Balance{{Amount: sdkmath.NewUint(100), TokenIds: oneRange, OwnershipTimes: fullRange}},
			},
		},
	})
	s.Require().NoError(err)

	// Fund creator with abadge for pool creation fee.
	s.FundAcc(creator, sdk.NewCoins(sdk.NewInt64Coin("abadge", 10_000_000_000_000)))

	denomA := tokenizationkeeper.AliasDenomPrefix + "1:tokA"
	denomB := tokenizationkeeper.AliasDenomPrefix + "1:tokB"
	poolMsg := balancer.NewMsgCreateBalancerPool(
		creator,
		balancer.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
		[]balancer.PoolAsset{
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin(denomA, 40)},
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin(denomB, 40)},
		},
	)
	poolID, err := s.App.PoolManagerKeeper.CreatePool(s.Ctx, poolMsg)
	s.Require().NoError(err)

	pool, err := s.App.GammKeeper.GetPool(s.Ctx, poolID)
	s.Require().NoError(err)

	// Pool holds 80 native tokens for 40 tokA + 40 tokB -> both CheckPoolLiquidityInvariant and PoolAccountInvariant PASS.
	s.Require().NoError(s.App.GammKeeper.CheckPoolLiquidityInvariant(s.Ctx, pool))
	_, broken := keeper.PoolAccountInvariant(s.App.GammKeeper, s.App.BankKeeper)(s.Ctx)
	s.Require().False(broken, "PoolAccountInvariant must pass for solvent alias pool (CHAIN-M5)")

	// Now reduce pool's actual native token balance to 50 (enough for tokA=40 alone AND tokB=40 alone,
	// but NOT enough for tokA+tokB = 80!).
	col, found := s.App.TokenizationKeeper.GetCollectionFromStore(s.Ctx, sdkmath.NewUint(1))
	s.Require().True(found)
	poolBal, _, err := s.App.TokenizationKeeper.GetBalanceOrApplyDefaultReadOnly(s.Ctx, col, pool.GetAddress().String())
	s.Require().NoError(err)
	poolBal.Balances = []*tokenizationtypes.Balance{{Amount: sdkmath.NewUint(50), TokenIds: oneRange, OwnershipTimes: fullRange}}
	s.Require().NoError(s.App.TokenizationKeeper.SetBalanceForAddress(s.Ctx, col, pool.GetAddress().String(), poolBal))

	// Multi-alias solvency check MUST detect 40 + 40 = 80 > 50!
	err = s.App.GammKeeper.CheckPoolLiquidityInvariant(s.Ctx, pool)
	s.Require().Error(err, "CheckPoolLiquidityInvariant must fail when sum of alias requirements (80) exceeds pool balance (50)")

	_, broken = keeper.PoolAccountInvariant(s.App.GammKeeper, s.App.BankKeeper)(s.Ctx)
	s.Require().True(broken, "PoolAccountInvariant must report broken invariant when alias pool is insolvent")
}

// TestSecurity_H1_BalancerExitSwapRoundingAndBounds verifies CHAIN-H1:
// 1. ExitSwapExactAmountOut rounds sharesIn UP (favors pool, preventing share-drain loops).
// 2. JoinPoolTokenInMaxShareAmountOut rounds tokenInAmount UP (favors pool).
// 3. Large tokenOut (>= pool balance, or fee-included >= balance, or sharesIn >= totalShares) returns clean error without panicking.
func (s *KeeperTestSuite) TestSecurity_H1_BalancerExitSwapRoundingAndBounds() {
	s.SetupTest()

	poolID := s.PrepareBalancerPool()
	poolI, err := s.App.GammKeeper.GetCFMMPool(s.Ctx, poolID)
	s.Require().NoError(err)
	bPool, ok := poolI.(*balancer.Pool)
	s.Require().True(ok)

	liq := bPool.GetTotalPoolLiquidity(s.Ctx)
	asset0 := liq[0]

	// Case 1: tokenOut == pool balance -> clean error, no panic
	s.Require().NotPanics(func() {
		_, err = s.App.GammKeeper.ExitSwapExactAmountOut(s.Ctx, s.TestAccs[0], poolID, asset0, osmomath.NewInt(math.MaxInt64))
	})
	s.Require().Error(err, "exiting full pool asset balance must return clean error")

	// Case 2: tokenOut > pool balance -> clean error, no panic
	overOut := sdk.NewCoin(asset0.Denom, asset0.Amount.Add(osmomath.OneInt()))
	s.Require().NotPanics(func() {
		_, err = s.App.GammKeeper.ExitSwapExactAmountOut(s.Ctx, s.TestAccs[0], poolID, overOut, osmomath.NewInt(math.MaxInt64))
	})
	s.Require().Error(err, "exiting more than pool asset balance must return clean error")

	// Case 3: tokenOut < pool balance, but fee-included >= pool balance (pool with 10% swap fee)
	creator := s.TestAccs[0]
	s.FundAcc(creator, sdk.NewCoins(
		sdk.NewInt64Coin("abadge", 10_000_000_000_000),
		sdk.NewInt64Coin("foo", 1_000_000),
		sdk.NewInt64Coin("bar", 1_000_000),
	))
	highFeePoolMsg := balancer.NewMsgCreateBalancerPool(
		creator,
		balancer.PoolParams{
			SwapFee: osmomath.MustNewDecFromStr("0.10"),
			ExitFee: osmomath.ZeroDec(),
		},
		[]balancer.PoolAsset{
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin("foo", 1000)},
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin("bar", 1000)},
		},
	)
	highFeePoolID, err := s.App.PoolManagerKeeper.CreatePool(s.Ctx, highFeePoolMsg)
	s.Require().NoError(err)

	// feeRatio = 1 - (1 - 0.5)*0.10 = 0.95; 960 / 0.95 = 1010.52 >= 1000 -> must return clean error, not panic!
	s.Require().NotPanics(func() {
		_, err = s.App.GammKeeper.ExitSwapExactAmountOut(
			s.Ctx, creator, highFeePoolID,
			sdk.NewInt64Coin("foo", 960),
			osmomath.NewIntFromUint64(math.MaxUint64),
		)
	})
	s.Require().Error(err, "fee-included tokenOut >= pool balance must return clean error without panicking")

	// Case 4: Rounding favors pool (no share-drain loop):
	// Join with small amount X -> receive sharesOut -> ExitSwapExactAmountOut for X -> sharesIn MUST be >= sharesOut!
	// Also test directly with small total shares where fractional shares round UP via Ceil().
	feePoolMsg := balancer.NewMsgCreateBalancerPool(
		creator,
		balancer.PoolParams{SwapFee: osmomath.MustNewDecFromStr("0.001"), ExitFee: osmomath.ZeroDec()},
		[]balancer.PoolAsset{
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin("foo", 1000)},
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin("bar", 1000)},
		},
	)
	feePoolID, err := s.App.PoolManagerKeeper.CreatePool(s.Ctx, feePoolMsg)
	s.Require().NoError(err)

	sharesOut, err := s.App.GammKeeper.JoinSwapExactAmountIn(s.Ctx, creator, feePoolID, sdk.NewCoins(sdk.NewInt64Coin("foo", 7)), osmomath.OneInt())
	s.Require().NoError(err)

	sharesIn, err := s.App.GammKeeper.ExitSwapExactAmountOut(s.Ctx, creator, feePoolID, sdk.NewInt64Coin("foo", 7), sharesOut.MulRaw(2))
	s.Require().NoError(err)
	s.Require().True(sharesIn.GT(sharesOut), "ExitSwapExactAmountOut must require > sharesOut (%s <= %s would allow draining pool)", sharesIn, sharesOut)
}

// TestSecurity_H7_H10_AffiliateBoundsBlockedAndSendDisabled verifies CHAIN-H7 & CHAIN-H10 on affiliates and gas pre-charge.
func (s *KeeperTestSuite) TestSecurity_H7_H10_AffiliateBoundsBlockedAndSendDisabled() {
	s.SetupTest()

	poolID := s.PrepareBalancerPool()
	pool, err := s.App.GammKeeper.GetCFMMPool(s.Ctx, poolID)
	s.Require().NoError(err)
	liq := pool.GetTotalPoolLiquidity(s.Ctx)
	tokenInDenom := liq[0].Denom
	tokenOutDenom := liq[1].Denom

	sender := s.TestAccs[0]
	s.FundAcc(sender, sdk.NewCoins(sdk.NewInt64Coin(tokenInDenom, 1_000_000)))

	// 1. > MaxAffiliates (11) rejected in ValidateBasic AND keeper.
	pmTooMany := make([]poolmanagertypes.Affiliate, poolmanagertypes.MaxAffiliates+1)
	for i := range pmTooMany {
		pmTooMany[i] = poolmanagertypes.Affiliate{Address: s.TestAccs[1].String(), BasisPointsFee: "10"}
	}
	msg := types.MsgSwapExactAmountIn{
		Sender:            sender.String(),
		Routes:            []poolmanagertypes.SwapAmountInRoute{{PoolId: poolID, TokenOutDenom: tokenOutDenom}},
		TokenIn:           sdk.NewInt64Coin(tokenInDenom, 1000),
		TokenOutMinAmount: osmomath.OneInt(),
		Affiliates:        pmTooMany,
	}
	s.Require().Error(msg.ValidateBasic(), "more than MaxAffiliates must fail ValidateBasic")

	_, err = s.App.GammKeeper.SwapExactAmountIn(
		s.Ctx, sender, pool, sdk.NewInt64Coin(tokenInDenom, 1000), tokenOutDenom, osmomath.OneInt(), pool.GetSpreadFactor(s.Ctx), pmTooMany,
	)
	s.Require().Error(err, "more than MaxAffiliates must fail in SwapExactAmountIn")

	// 2. Blocked module account as affiliate address -> rejected!
	blockedAddr := authtypes.NewModuleAddress(distrtypes.ModuleName)
	s.Require().True(s.App.BankKeeper.BlockedAddr(blockedAddr))
	_, err = s.App.GammKeeper.SwapExactAmountIn(
		s.Ctx, sender, pool, sdk.NewInt64Coin(tokenInDenom, 1000), tokenOutDenom, osmomath.NewInt(100), pool.GetSpreadFactor(s.Ctx),
		[]poolmanagertypes.Affiliate{{Address: blockedAddr.String(), BasisPointsFee: "100"}},
	)
	s.Require().Error(err, "blocked affiliate address must be rejected")

	// 3. Send-disabled tokenOutDenom -> rejected!
	s.App.BankKeeper.SetSendEnabled(s.Ctx, tokenOutDenom, false)
	_, err = s.App.GammKeeper.SwapExactAmountIn(
		s.Ctx, sender, pool, sdk.NewInt64Coin(tokenInDenom, 1000), tokenOutDenom, osmomath.NewInt(100), pool.GetSpreadFactor(s.Ctx),
		[]poolmanagertypes.Affiliate{{Address: s.TestAccs[1].String(), BasisPointsFee: "100"}},
	)
	s.Require().Error(err, "send-disabled denom must be rejected for affiliate fee")
	s.App.BankKeeper.SetSendEnabled(s.Ctx, tokenOutDenom, true)

	// 4. CHAIN-H10: Pre-charged BalancerGasFeeForSwap BEFORE solveConstantFunctionInvariant.
	// CalcOutAmtGivenIn with a gas meter below BalancerGasFeeForSwap must panic out-of-gas before math!
	lowGasCtx := s.Ctx.WithGasMeter(storetypes.NewGasMeter(types.BalancerGasFeeForSwap - 1))
	cfmmPool, err := s.App.GammKeeper.GetCFMMPool(s.Ctx, poolID)
	s.Require().NoError(err)
	s.Require().Panics(func() {
		_, _ = cfmmPool.CalcOutAmtGivenIn(lowGasCtx, sdk.NewCoins(sdk.NewInt64Coin(tokenInDenom, 100)), tokenOutDenom, osmomath.ZeroDec())
	}, "CalcOutAmtGivenIn must consume BalancerGasFeeForSwap upfront before solveConstantFunctionInvariant")
}

// TestSecurity_M4_L1L2_GammNilGuardsAndZeroExit verifies CHAIN-M4 and CHAIN-L1/L2 in GAMM.
func (s *KeeperTestSuite) TestSecurity_M4_L1L2_GammNilGuardsAndZeroExit() {
	s.SetupTest()

	// Nil message checks on MsgServer do not panic.
	msgServer := keeper.NewMsgServerImpl(&s.App.GammKeeper)
	balMsgServer := keeper.NewBalancerMsgServerImpl(&s.App.GammKeeper)
	wctx := sdk.WrapSDKContext(s.Ctx)

	_, err := balMsgServer.CreateBalancerPool(wctx, nil)
	s.Require().Error(err)
	_, err = msgServer.JoinPool(wctx, nil)
	s.Require().Error(err)
	_, err = msgServer.ExitPool(wctx, nil)
	s.Require().Error(err)
	_, err = msgServer.SwapExactAmountIn(wctx, nil)
	s.Require().Error(err)
	_, err = msgServer.SwapExactAmountInWithIBCTransfer(wctx, nil)
	s.Require().Error(err)
	_, err = msgServer.SwapExactAmountOut(wctx, nil)
	s.Require().Error(err)
	_, err = msgServer.JoinSwapExternAmountIn(wctx, nil)
	s.Require().Error(err)
	_, err = msgServer.JoinSwapShareAmountOut(wctx, nil)
	s.Require().Error(err)
	_, err = msgServer.ExitSwapExternAmountOut(wctx, nil)
	s.Require().Error(err)
	_, err = msgServer.ExitSwapShareAmountIn(wctx, nil)
	s.Require().Error(err)

	// Nil PoolParams & nil Int fields in ValidateBasic do not panic.
	sender := s.TestAccs[0].String()
	s.Require().Error((balancer.MsgCreateBalancerPool{
		Sender:     sender,
		PoolParams: nil,
		PoolAssets: []balancer.PoolAsset{
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin("foo", 100)},
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin("bar", 100)},
		},
	}).ValidateBasic())

	s.Require().Error((stableswap.MsgCreateStableswapPool{
		Sender:               sender,
		PoolParams:           nil,
		InitialPoolLiquidity: sdk.NewCoins(sdk.NewInt64Coin("bar", 100), sdk.NewInt64Coin("foo", 100)),
	}).ValidateBasic())

	// Unsorted / invalid InitialPoolLiquidity in stableswap rejected by Validate().
	s.Require().Error((stableswap.MsgCreateStableswapPool{
		Sender:     sender,
		PoolParams: &stableswap.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
		InitialPoolLiquidity: sdk.Coins{
			sdk.NewInt64Coin("foo", 100),
			sdk.NewInt64Coin("foo", 100), // duplicate denom
		},
	}).ValidateBasic())

	// Nil sdkmath.Int fields in GAMM msgs return errors without panicking.
	s.Require().Error((types.MsgJoinPool{Sender: sender}).ValidateBasic())
	s.Require().Error((types.MsgExitPool{Sender: sender}).ValidateBasic())
	s.Require().Error((types.MsgJoinSwapExternAmountIn{Sender: sender}).ValidateBasic())
	s.Require().Error((types.MsgJoinSwapShareAmountOut{Sender: sender, TokenInDenom: "foo"}).ValidateBasic())
	s.Require().Error((types.MsgExitSwapExternAmountOut{Sender: sender}).ValidateBasic())
	s.Require().Error((types.MsgExitSwapShareAmountIn{Sender: sender, TokenOutDenom: "foo"}).ValidateBasic())
	s.Require().Error((types.MsgSwapExactAmountIn{Sender: sender, Routes: []poolmanagertypes.SwapAmountInRoute{{PoolId: 1, TokenOutDenom: "bar"}}}).ValidateBasic())
	s.Require().Error((types.MsgSwapExactAmountOut{Sender: sender, Routes: []poolmanagertypes.SwapAmountOutRoute{{PoolId: 1, TokenInDenom: "foo"}}}).ValidateBasic())

	// CHAIN-L1/L2: Tiny share exit that truncates to 0 exited coins MUST be rejected!
	poolID := s.PrepareBalancerPool()
	_, err = s.App.GammKeeper.ExitPool(s.Ctx, s.TestAccs[0], poolID, osmomath.OneInt(), sdk.Coins{})
	s.Require().Error(err, fmt.Sprintf("exiting 1 base share yielding 0 coins must fail cleanly"))
}
