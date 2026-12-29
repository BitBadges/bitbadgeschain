package keeper_test

import (
	"bytes"
	"math/big"
	"testing"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

func TestCalculateRoyaltySplit_SmallAmountsAndRates(t *testing.T) {
	testCases := []struct {
		name      string
		amount    string
		rateBps   uint64
		wantRoy   string
		wantRem   string
		expectErr bool
	}{
		// Zero amount and zero rate
		{name: "zero amount with zero rate", amount: "0", rateBps: 0, wantRoy: "0", wantRem: "0"},
		{name: "zero amount with positive rate", amount: "0", rateBps: 1000, wantRoy: "0", wantRem: "0"},
		{name: "positive amount with zero rate", amount: "1", rateBps: 0, wantRoy: "0", wantRem: "1"},
		{name: "large amount with zero rate", amount: "1000000", rateBps: 0, wantRoy: "0", wantRem: "1000000"},

		// 1-unit amounts with any non-zero rate round up to 1 and cap at gross (remaining = 0)
		{name: "1 unit at 1 bps (0.01%)", amount: "1", rateBps: 1, wantRoy: "1", wantRem: "0"},
		{name: "1 unit at 100 bps (1%)", amount: "1", rateBps: 100, wantRoy: "1", wantRem: "0"},
		{name: "1 unit at 1000 bps (10%)", amount: "1", rateBps: 1000, wantRoy: "1", wantRem: "0"},
		{name: "1 unit at 9999 bps (99.99%)", amount: "1", rateBps: 9999, wantRoy: "1", wantRem: "0"},
		{name: "1 unit at 10000 bps (100%)", amount: "1", rateBps: 10000, wantRoy: "1", wantRem: "0"},

		// Boundary values around exact multiples
		{name: "2 units at 1000 bps (10%) -> ceil(0.2)=1", amount: "2", rateBps: 1000, wantRoy: "1", wantRem: "1"},
		{name: "9 units at 1000 bps (10%) -> ceil(0.9)=1", amount: "9", rateBps: 1000, wantRoy: "1", wantRem: "8"},
		{name: "10 units at 1000 bps (10%) -> exact 1", amount: "10", rateBps: 1000, wantRoy: "1", wantRem: "9"},
		{name: "11 units at 1000 bps (10%) -> ceil(1.1)=2", amount: "11", rateBps: 1000, wantRoy: "2", wantRem: "9"},
		{name: "99 units at 100 bps (1%) -> ceil(0.99)=1", amount: "99", rateBps: 100, wantRoy: "1", wantRem: "98"},
		{name: "100 units at 100 bps (1%) -> exact 1", amount: "100", rateBps: 100, wantRoy: "1", wantRem: "99"},
		{name: "101 units at 100 bps (1%) -> ceil(1.01)=2", amount: "101", rateBps: 100, wantRoy: "2", wantRem: "99"},
		{name: "9999 units at 1 bps (0.01%) -> ceil(0.9999)=1", amount: "9999", rateBps: 1, wantRoy: "1", wantRem: "9998"},
		{name: "10000 units at 1 bps (0.01%) -> exact 1", amount: "10000", rateBps: 1, wantRoy: "1", wantRem: "9999"},
		{name: "10001 units at 1 bps (0.01%) -> ceil(1.0001)=2", amount: "10001", rateBps: 1, wantRoy: "2", wantRem: "9999"},

		// Full 100% rate
		{name: "500 units at 100% rate", amount: "500", rateBps: 10000, wantRoy: "500", wantRem: "0"},

		// Invalid inputs
		{name: "rate above 100%", amount: "100", rateBps: 10001, expectErr: true},
		{name: "negative amount", amount: "-1", rateBps: 100, expectErr: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			amt, ok := sdkmath.NewIntFromString(tc.amount)
			require.True(t, ok)

			roy, rem, err := keeper.CalculateRoyaltySplit(amt, sdkmath.NewUint(tc.rateBps))
			if tc.expectErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantRoy, roy.String())
			require.Equal(t, tc.wantRem, rem.String())
			require.False(t, roy.IsNegative(), "royalty must never be negative")
			require.False(t, rem.IsNegative(), "remaining must never be negative")
			require.True(t, roy.LTE(amt), "royalty must not exceed gross amount")
			require.True(t, roy.Add(rem).Equal(amt), "royalty + remaining must equal gross amount")
		})
	}
}

func TestCalculateRoyaltySplit_NilInputs(t *testing.T) {
	_, _, err := keeper.CalculateRoyaltySplit(sdkmath.Int{}, sdkmath.NewUint(100))
	require.Error(t, err)

	_, _, err = keeper.CalculateRoyaltySplit(sdkmath.NewInt(100), sdkmath.Uint{})
	require.ErrorIs(t, err, types.ErrUintUnititialized)
}

func TestCalculateRoyaltySplit_Large256BitAmounts(t *testing.T) {
	// 10^30
	ten30Big, ok := new(big.Int).SetString("1000000000000000000000000000000", 10)
	require.True(t, ok)
	// 2^255
	two255Big := new(big.Int).Lsh(big.NewInt(1), 255)
	// MaxUint256 = 2^256 - 1 (largest valid 256-bit sdkmath.Int)
	maxUint256Big := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1))

	amounts := []*big.Int{ten30Big, two255Big, maxUint256Big}
	rates := []uint64{0, 1, 100, 3333, 5000, 9999, 10000}

	for _, amtBig := range amounts {
		amt := sdkmath.NewIntFromBigInt(amtBig)
		for _, rate := range rates {
			require.NotPanics(t, func() {
				roy, rem, err := keeper.CalculateRoyaltySplit(amt, sdkmath.NewUint(rate))
				require.NoError(t, err)
				require.False(t, roy.IsNegative())
				require.False(t, rem.IsNegative())
				require.True(t, roy.LTE(amt))
				require.True(t, roy.Add(rem).Equal(amt), "exact conservation must hold for 256-bit values")

				if rate == 0 {
					require.True(t, roy.IsZero())
					require.True(t, rem.Equal(amt))
				} else if rate == keeper.RoyaltyDivisor {
					require.True(t, roy.Equal(amt))
					require.True(t, rem.IsZero())
				} else {
					require.True(t, roy.IsPositive())
					// Verify ceiling inequality: (roy - 1) * 10000 < amt * rate <= roy * 10000
					prod := new(big.Int).Mul(amtBig, big.NewInt(int64(rate)))
					upper := new(big.Int).Mul(roy.BigInt(), big.NewInt(keeper.RoyaltyDivisor))
					lower := new(big.Int).Mul(new(big.Int).Sub(roy.BigInt(), big.NewInt(1)), big.NewInt(keeper.RoyaltyDivisor))
					require.True(t, prod.Cmp(upper) <= 0, "ceil upper bound violated")
					require.True(t, lower.Cmp(prod) < 0, "ceil lower bound violated")
				}
			})
		}
	}
}

func TestCalculateProtocolFeeAmount_PrecisionAnd256BitSafety(t *testing.T) {
	testCases := []struct {
		name      string
		amount    *big.Int
		want      string
		expectErr bool
	}{
		{name: "zero", amount: big.NewInt(0), want: "0"},
		{name: "1 unit -> ceil(1/1000)=1", amount: big.NewInt(1), want: "1"},
		{name: "2 units -> ceil(2/1000)=1", amount: big.NewInt(2), want: "1"},
		{name: "500 units -> ceil(500/1000)=1", amount: big.NewInt(500), want: "1"},
		{name: "999 units -> ceil(999/1000)=1", amount: big.NewInt(999), want: "1"},
		{name: "1000 units -> exact 1", amount: big.NewInt(1000), want: "1"},
		{name: "1001 units -> ceil(1001/1000)=2", amount: big.NewInt(1001), want: "2"},
		{name: "1999 units -> ceil(1999/1000)=2", amount: big.NewInt(1999), want: "2"},
		{name: "2000 units -> exact 2", amount: big.NewInt(2000), want: "2"},
		{name: "2001 units -> ceil(2001/1000)=3", amount: big.NewInt(2001), want: "3"},
		{name: "nil amount", amount: nil, expectErr: true},
		{name: "negative amount", amount: big.NewInt(-1), expectErr: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			fee, err := keeper.CalculateProtocolFeeAmount(tc.amount)
			if tc.expectErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, fee.String())
			if tc.amount.Sign() > 0 {
				require.True(t, fee.IsPositive())
				require.True(t, fee.BigInt().Cmp(tc.amount) <= 0, "fee must never exceed gross amount")
			}
		})
	}

	// 10^30 -> exact 10^27
	ten30, ok := new(big.Int).SetString("1000000000000000000000000000000", 10)
	require.True(t, ok)
	fee1030, err := keeper.CalculateProtocolFeeAmount(ten30)
	require.NoError(t, err)
	require.Equal(t, "1000000000000000000000000000", fee1030.String())

	// MaxUint256 = 2^256 - 1 (not divisible by 1000 -> rounds up)
	maxUint256 := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1))
	require.NotPanics(t, func() {
		feeMax, err := keeper.CalculateProtocolFeeAmount(maxUint256)
		require.NoError(t, err)
		require.True(t, feeMax.IsPositive())
		prodUpper := new(big.Int).Mul(feeMax.BigInt(), big.NewInt(keeper.ProtocolFeeDenominator))
		prodLower := new(big.Int).Mul(new(big.Int).Sub(feeMax.BigInt(), big.NewInt(1)), big.NewInt(keeper.ProtocolFeeDenominator))
		require.True(t, maxUint256.Cmp(prodUpper) <= 0)
		require.True(t, prodLower.Cmp(maxUint256) < 0)
	})

	// Multi-transfer aggregate exceeding 2^256 - 1 (3 * MaxUint256) still yields a valid 256-bit fee
	threeMax := new(big.Int).Mul(maxUint256, big.NewInt(3))
	require.NotPanics(t, func() {
		feeThreeMax, err := keeper.CalculateProtocolFeeAmount(threeMax)
		require.NoError(t, err)
		require.True(t, feeThreeMax.IsPositive())
	})

	// Excessively huge input whose fee itself exceeds 256 bits returns ErrOverflow instead of panicking
	huge := new(big.Int).Lsh(big.NewInt(1), 270)
	require.NotPanics(t, func() {
		_, err := keeper.CalculateProtocolFeeAmount(huge)
		require.ErrorIs(t, err, types.ErrOverflow)
	})
}

func TestExecuteCoinTransfers_RoyaltyCeilingAndConservation(t *testing.T) {
	suite := new(TestSuite)
	suite.SetT(t)
	suite.SetupTest()

	col := &types.TokenCollection{
		CollectionId:      sdkmath.NewUint(1),
		MintEscrowAddress: sdk.AccAddress(bytes.Repeat([]byte{0x33}, 20)).String(),
	}
	dave := sdk.AccAddress(bytes.Repeat([]byte{0x44}, 20)).String()

	meta := keeper.TransferMetadata{
		From:            bob,
		To:              alice,
		InitiatedBy:     bob,
		ApproverAddress: bob,
		ApprovalLevel:   "outgoing",
	}

	t.Run("1-unit transfer with 1 bps royalty rounds up to 1 and caps at gross", func(t *testing.T) {
		bobBefore := suite.ubadgeBalance(bob)
		aliceBefore := suite.ubadgeBalance(alice)
		charlieBefore := suite.ubadgeBalance(charlie)

		used := []keeper.CoinTransfers{}
		_, err := suite.app.TokenizationKeeper.ExecuteCoinTransfers(
			suite.ctx,
			[]*types.CoinTransfer{
				{To: alice, Coins: []*sdk.Coin{{Amount: sdkmath.NewInt(1), Denom: "ubadge"}}},
			},
			meta,
			&used,
			col,
			&types.UserApprovalSettings{
				UserRoyalties: &types.UserRoyalties{
					Percentage:    sdkmath.NewUint(1), // 0.01%
					PayoutAddress: charlie,
				},
			},
		)
		require.NoError(t, err)

		// Royalty = ceil(1 * 1 / 10000) = 1, remaining = 0
		require.Equal(t, bobBefore.SubRaw(1), suite.ubadgeBalance(bob))
		require.Equal(t, aliceBefore, suite.ubadgeBalance(alice))
		require.Equal(t, charlieBefore.AddRaw(1), suite.ubadgeBalance(charlie))
		require.Len(t, used, 1)
		require.Equal(t, charlie, used[0].To)
		require.Equal(t, "1", used[0].Amount)
	})

	t.Run("zero royalty rate sends full gross to recipient", func(t *testing.T) {
		bobBefore := suite.ubadgeBalance(bob)
		aliceBefore := suite.ubadgeBalance(alice)
		charlieBefore := suite.ubadgeBalance(charlie)

		used := []keeper.CoinTransfers{}
		_, err := suite.app.TokenizationKeeper.ExecuteCoinTransfers(
			suite.ctx,
			[]*types.CoinTransfer{
				{To: alice, Coins: []*sdk.Coin{{Amount: sdkmath.NewInt(7), Denom: "ubadge"}}},
			},
			meta,
			&used,
			col,
			&types.UserApprovalSettings{
				UserRoyalties: &types.UserRoyalties{
					Percentage:    sdkmath.NewUint(0),
					PayoutAddress: charlie,
				},
			},
		)
		require.NoError(t, err)

		require.Equal(t, bobBefore.SubRaw(7), suite.ubadgeBalance(bob))
		require.Equal(t, aliceBefore.AddRaw(7), suite.ubadgeBalance(alice))
		require.Equal(t, charlieBefore, suite.ubadgeBalance(charlie))
		require.Len(t, used, 1)
		require.Equal(t, alice, used[0].To)
		require.Equal(t, "7", used[0].Amount)
	})

	t.Run("100% royalty rate routes full gross to payout address cleanly", func(t *testing.T) {
		bobBefore := suite.ubadgeBalance(bob)
		aliceBefore := suite.ubadgeBalance(alice)
		charlieBefore := suite.ubadgeBalance(charlie)

		used := []keeper.CoinTransfers{}
		_, err := suite.app.TokenizationKeeper.ExecuteCoinTransfers(
			suite.ctx,
			[]*types.CoinTransfer{
				{To: alice, Coins: []*sdk.Coin{{Amount: sdkmath.NewInt(25), Denom: "ubadge"}}},
			},
			meta,
			&used,
			col,
			&types.UserApprovalSettings{
				UserRoyalties: &types.UserRoyalties{
					Percentage:    sdkmath.NewUint(keeper.RoyaltyDivisor), // 100%
					PayoutAddress: charlie,
				},
			},
		)
		require.NoError(t, err)

		require.Equal(t, bobBefore.SubRaw(25), suite.ubadgeBalance(bob))
		require.Equal(t, aliceBefore, suite.ubadgeBalance(alice))
		require.Equal(t, charlieBefore.AddRaw(25), suite.ubadgeBalance(charlie))
		require.Len(t, used, 1)
		require.Equal(t, charlie, used[0].To)
		require.Equal(t, "25", used[0].Amount)
	})

	t.Run("multi-recipient coin transfers preserve exact conservation", func(t *testing.T) {
		bobBefore := suite.ubadgeBalance(bob)
		aliceBefore := suite.ubadgeBalance(alice)
		daveBefore := suite.ubadgeBalance(dave)
		charlieBefore := suite.ubadgeBalance(charlie)

		// 3 recipients with small amounts at 10% (1000 bps):
		//   5 -> royalty ceil(0.5)=1, net=4 (to alice)
		//   7 -> royalty ceil(0.7)=1, net=6 (to dave)
		//   1 -> royalty ceil(0.1)=1, net=0 (to alice)
		// Total gross = 13; total royalties = 3 (charlie); net alice = 4; net dave = 6; 3 + 4 + 6 = 13.
		used := []keeper.CoinTransfers{}
		_, err := suite.app.TokenizationKeeper.ExecuteCoinTransfers(
			suite.ctx,
			[]*types.CoinTransfer{
				{To: alice, Coins: []*sdk.Coin{{Amount: sdkmath.NewInt(5), Denom: "ubadge"}}},
				{To: dave, Coins: []*sdk.Coin{{Amount: sdkmath.NewInt(7), Denom: "ubadge"}}},
				{To: alice, Coins: []*sdk.Coin{{Amount: sdkmath.NewInt(1), Denom: "ubadge"}}},
			},
			meta,
			&used,
			col,
			&types.UserApprovalSettings{
				UserRoyalties: &types.UserRoyalties{
					Percentage:    sdkmath.NewUint(1000), // 10%
					PayoutAddress: charlie,
				},
			},
		)
		require.NoError(t, err)

		bobDelta := bobBefore.Sub(suite.ubadgeBalance(bob))
		aliceDelta := suite.ubadgeBalance(alice).Sub(aliceBefore)
		daveDelta := suite.ubadgeBalance(dave).Sub(daveBefore)
		charlieDelta := suite.ubadgeBalance(charlie).Sub(charlieBefore)

		require.Equal(t, sdkmath.NewInt(13), bobDelta)
		require.Equal(t, sdkmath.NewInt(4), aliceDelta)
		require.Equal(t, sdkmath.NewInt(6), daveDelta)
		require.Equal(t, sdkmath.NewInt(3), charlieDelta)
		require.Equal(t, bobDelta, aliceDelta.Add(daveDelta).Add(charlieDelta),
			"sum(royalties) + sum(net recipients) must exactly equal gross debited")
	})
}

func TestCalculateAndDistributeProtocolFees_MultiDenomDeterminismAndConservation(t *testing.T) {
	suite := new(TestSuite)
	suite.SetT(t)
	suite.SetupTest()

	// Mint a second denom ("uother") to bob so we can verify multi-denom deterministic ordering
	bobAddr := sdk.MustAccAddressFromBech32(bob)
	distrAddr := authtypes.NewModuleAddress(distrtypes.ModuleName)
	otherCoins := sdk.NewCoins(sdk.NewCoin("uother", sdkmath.NewInt(10000)))
	require.NoError(t, suite.app.BankKeeper.MintCoins(suite.ctx, "mint", otherCoins))
	require.NoError(t, suite.app.BankKeeper.SendCoinsFromModuleToAccount(suite.ctx, "mint", bobAddr, otherCoins))

	bobUbadgeBefore := suite.ubadgeBalance(bob)
	bobUotherBefore := suite.app.BankKeeper.GetBalance(suite.ctx, bobAddr, "uother").Amount
	poolUbadgeBefore := suite.communityPoolUbadge()
	poolUotherBefore := suite.app.BankKeeper.GetBalance(suite.ctx, distrAddr, "uother").Amount

	// Intentionally pass denoms in reverse alphabetical order with tiny & non-multiple amounts:
	//   uother: 1 + 1 = 2 -> ceil(2 / 1000) = 1
	//   ubadge: 500 + 501 = 1001 -> ceil(1001 / 1000) = 2
	feeTransfers, err := suite.app.TokenizationKeeper.CalculateAndDistributeProtocolFees(
		suite.ctx,
		[]keeper.CoinTransfers{
			{From: bob, To: alice, Amount: "1", Denom: "uother"},
			{From: bob, To: charlie, Amount: "500", Denom: "ubadge"},
			{From: bob, To: alice, Amount: "1", Denom: "uother"},
			{From: bob, To: alice, Amount: "501", Denom: "ubadge"},
		},
		bob,
	)
	require.NoError(t, err)
	require.Len(t, feeTransfers, 2)

	// Output order must be deterministic (sorted by denom: "ubadge" then "uother")
	require.Equal(t, "ubadge", feeTransfers[0].Denom)
	require.Equal(t, "2", feeTransfers[0].Amount)
	require.True(t, feeTransfers[0].IsProtocolFee)

	require.Equal(t, "uother", feeTransfers[1].Denom)
	require.Equal(t, "1", feeTransfers[1].Amount)
	require.True(t, feeTransfers[1].IsProtocolFee)

	// Verify exact bank conservation
	require.Equal(t, bobUbadgeBefore.SubRaw(2), suite.ubadgeBalance(bob))
	require.Equal(t, poolUbadgeBefore.AddRaw(2), suite.communityPoolUbadge())
	require.Equal(t, bobUotherBefore.SubRaw(1), suite.app.BankKeeper.GetBalance(suite.ctx, bobAddr, "uother").Amount)
	require.Equal(t, poolUotherBefore.AddRaw(1), suite.app.BankKeeper.GetBalance(suite.ctx, distrAddr, "uother").Amount)

	// Invalid amount string returns error cleanly without panicking
	require.NotPanics(t, func() {
		_, err := suite.app.TokenizationKeeper.CalculateAndDistributeProtocolFees(
			suite.ctx,
			[]keeper.CoinTransfers{{From: bob, To: alice, Amount: "not-a-number", Denom: "ubadge"}},
			bob,
		)
		require.Error(t, err)
	})

	// Zero-amount entry produces zero protocol fee
	zeroFeeTransfers, err := suite.app.TokenizationKeeper.CalculateAndDistributeProtocolFees(
		suite.ctx,
		[]keeper.CoinTransfers{{From: bob, To: alice, Amount: "0", Denom: "ubadge"}},
		bob,
	)
	require.NoError(t, err)
	require.Empty(t, zeroFeeTransfers)
}

func (suite *TestSuite) TestEndToEndRoyaltyAndProtocolFeeConservation() {
	collectionsToCreate := GetTransferableCollectionToCreateAllMintedToCreator(bob)

	wctx := sdk.WrapSDKContext(suite.ctx)
	collectionsToCreate[0].CollectionApprovals[1].ApprovalCriteria.UserApprovalSettings = &types.UserApprovalSettings{
		UserRoyalties: &types.UserRoyalties{
			Percentage:    sdkmath.NewUint(250), // 2.5%
			PayoutAddress: charlie,
		},
	}
	suite.Require().Nil(CreateCollections(suite, wctx, collectionsToCreate))

	dave := sdk.AccAddress(bytes.Repeat([]byte{0x55}, 20)).String()

	// Outgoing approval on bob triggers two small coin transfers initiated by alice (paid by bob via OverrideFromWithApproverAddress):
	//   10 ubadge -> alice: royalty = ceil(10 * 250 / 10000) = ceil(0.25) = 1 to charlie, 9 to alice
	//   1 ubadge  -> dave:  royalty = ceil(1 * 250 / 10000)  = ceil(0.025) = 1 to charlie, 0 to dave
	// Aggregate coinTransfers = 1 + 9 + 1 = 11 ubadge -> protocol fee = ceil(11 / 1000) = 1 ubadge paid by initiator (alice) to community pool.
	err := UpdateUserApprovals(suite, wctx, &types.MsgUpdateUserApprovals{
		Creator:                 bob,
		CollectionId:            sdkmath.NewUint(1),
		UpdateOutgoingApprovals: true,
		OutgoingApprovals: []*types.UserOutgoingApproval{
			{
				ToListId:          "AllWithoutMint",
				InitiatedByListId: alice,
				TransferTimes:     GetFullUintRanges(),
				OwnershipTimes:    GetFullUintRanges(),
				TokenIds:          []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}},
				ApprovalId:        "test",
				ApprovalCriteria: &types.OutgoingApprovalCriteria{
					MaxNumTransfers: &types.MaxNumTransfers{
						OverallMaxNumTransfers: sdkmath.NewUint(1000),
						AmountTrackerId:        "test-tracker",
					},
					ApprovalAmounts: &types.ApprovalAmounts{
						PerFromAddressApprovalAmount: sdkmath.NewUint(1),
						AmountTrackerId:              "test-tracker",
					},
					CoinTransfers: []*types.CoinTransfer{
						{
							To:                              alice,
							OverrideFromWithApproverAddress: true,
							Coins:                           []*sdk.Coin{{Amount: sdkmath.NewInt(10), Denom: "ubadge"}},
						},
						{
							To:                              dave,
							OverrideFromWithApproverAddress: true,
							Coins:                           []*sdk.Coin{{Amount: sdkmath.NewInt(1), Denom: "ubadge"}},
						},
					},
				},
			},
		},
	})
	suite.Require().Nil(err)

	bobBefore := suite.ubadgeBalance(bob)
	aliceBefore := suite.ubadgeBalance(alice)
	charlieBefore := suite.ubadgeBalance(charlie)
	daveBefore := suite.ubadgeBalance(dave)
	poolBefore := suite.communityPoolUbadge()

	err = TransferTokens(suite, wctx, &types.MsgTransferTokens{
		Creator:      alice,
		CollectionId: sdkmath.NewUint(1),
		Transfers: []*types.Transfer{
			{
				From:        bob,
				ToAddresses: []string{alice},
				Balances: []*types.Balance{
					{
						OwnershipTimes: GetFullUintRanges(),
						TokenIds:       GetOneUintRange(),
						Amount:         sdkmath.NewUint(1),
					},
				},
				PrioritizedApprovals: []*types.ApprovalIdentifierDetails{
					{
						ApprovalId:      "test",
						ApprovalLevel:   "collection",
						ApproverAddress: "",
						Version:         sdkmath.NewUint(0),
					},
					{
						ApprovalId:      "test",
						ApprovalLevel:   "outgoing",
						ApproverAddress: bob,
						Version:         sdkmath.NewUint(1),
					},
				},
			},
		},
	})
	suite.Require().Nil(err)

	bobAfter := suite.ubadgeBalance(bob)
	aliceAfter := suite.ubadgeBalance(alice)
	charlieAfter := suite.ubadgeBalance(charlie)
	daveAfter := suite.ubadgeBalance(dave)
	poolAfter := suite.communityPoolUbadge()

	suite.Require().Equal(bobBefore.SubRaw(11), bobAfter, "bob pays 10 + 1 = 11 ubadge gross")
	suite.Require().Equal(aliceBefore.AddRaw(9).SubRaw(1), aliceAfter, "alice receives 9 net and pays 1 protocol fee")
	suite.Require().Equal(charlieBefore.AddRaw(2), charlieAfter, "charlie receives 1 + 1 = 2 ubadge royalty")
	suite.Require().Equal(daveBefore, daveAfter, "dave receives 0 net on 1-unit transfer capped by royalty")
	suite.Require().Equal(poolBefore.AddRaw(1), poolAfter, "community pool receives 1 ubadge protocol fee")

	// Global coin conservation across all 5 accounts
	totalBefore := bobBefore.Add(aliceBefore).Add(charlieBefore).Add(daveBefore).Add(poolBefore)
	totalAfter := bobAfter.Add(aliceAfter).Add(charlieAfter).Add(daveAfter).Add(poolAfter)
	suite.Require().Equal(totalBefore, totalAfter, "total ubadge supply across all participants must be conserved")
}
