package keeper

import (
	"math/big"
	"math/rand"
	"testing"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

// TestScaleCoinTransfers_OverflowAndBoundaryInvariants verifies exact 256-bit overflow
// boundaries, zero/nil multiplier semantics, empty slices, invalid denoms, and randomized
// multiplicative exactness on scaleCoinTransfers.
func TestScaleCoinTransfers_OverflowAndBoundaryInvariants(t *testing.T) {
	maxInt256 := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1))
	pow2_255 := new(big.Int).Lsh(big.NewInt(1), 255)
	pow2_128 := new(big.Int).Lsh(big.NewInt(1), 128)
	pow2_128Minus1 := new(big.Int).Sub(pow2_128, big.NewInt(1))

	// Zero or nil multiplier returns empty slice cleanly.
	for _, mult := range []sdkmath.Uint{{}, sdkmath.ZeroUint()} {
		res, err := scaleCoinTransfers([]*types.CoinTransfer{{
			To:    "Mint",
			Coins: []*sdk.Coin{{Denom: "ubadge", Amount: sdkmath.NewInt(100)}},
		}}, mult)
		require.NoError(t, err)
		require.Empty(t, res)
	}

	// Exact 256-bit fit: (2^128 - 1) * (2^128) = 2^256 - 2^128 <= 2^256 - 1 (fits in 256 bits).
	res, err := scaleCoinTransfers([]*types.CoinTransfer{{
		To:    "Mint",
		Coins: []*sdk.Coin{{Denom: "ubadge", Amount: sdkmath.NewIntFromBigInt(pow2_128Minus1)}},
	}}, sdkmath.NewUintFromBigInt(pow2_128))
	require.NoError(t, err)
	require.Len(t, res, 1)
	expectedProd := new(big.Int).Mul(pow2_128Minus1, pow2_128)
	require.Equal(t, 0, res[0].Coins[0].Amount.BigInt().Cmp(expectedProd))

	// Exact 256-bit overflow: 2^255 * 2 = 2^256 (BitLen == 257 > 256) -> ErrOverflow, no panic.
	require.NotPanics(t, func() {
		_, err = scaleCoinTransfers([]*types.CoinTransfer{{
			To:    "Mint",
			Coins: []*sdk.Coin{{Denom: "ubadge", Amount: sdkmath.NewIntFromBigInt(pow2_255)}},
		}}, sdkmath.NewUint(2))
		require.Error(t, err)
		require.ErrorIs(t, err, types.ErrOverflow)
	})

	// maxInt256 * 1 succeeds; maxInt256 * 2 overflows.
	res, err = scaleCoinTransfers([]*types.CoinTransfer{{
		To:    "Mint",
		Coins: []*sdk.Coin{{Denom: "ubadge", Amount: sdkmath.NewIntFromBigInt(maxInt256)}},
	}}, sdkmath.OneUint())
	require.NoError(t, err)
	require.Equal(t, 0, res[0].Coins[0].Amount.BigInt().Cmp(maxInt256))

	_, err = scaleCoinTransfers([]*types.CoinTransfer{{
		To:    "Mint",
		Coins: []*sdk.Coin{{Denom: "ubadge", Amount: sdkmath.NewIntFromBigInt(maxInt256)}},
	}}, sdkmath.NewUint(2))
	require.ErrorIs(t, err, types.ErrOverflow)

	// Nil entries and empty slice edge cases.
	res, err = scaleCoinTransfers(nil, sdkmath.NewUint(5))
	require.NoError(t, err)
	require.Empty(t, res)
	_, err = scaleCoinTransfers([]*types.CoinTransfer{nil}, sdkmath.NewUint(5))
	require.Error(t, err)
	_, err = scaleCoinTransfers([]*types.CoinTransfer{{To: "Mint", Coins: []*sdk.Coin{nil}}}, sdkmath.NewUint(5))
	require.Error(t, err)

	// Randomized exactness across 300 (amount, multiplier) pairs.
	rng := rand.New(rand.NewSource(180409))
	for i := 0; i < 300; i++ {
		bitsAmt := rng.Intn(200) + 1
		bitsMult := rng.Intn(120) + 1
		amtBig := new(big.Int).Rand(rng, new(big.Int).Lsh(big.NewInt(1), uint(bitsAmt)))
		amtBig.Add(amtBig, big.NewInt(1))
		multBig := new(big.Int).Rand(rng, new(big.Int).Lsh(big.NewInt(1), uint(bitsMult)))
		multBig.Add(multBig, big.NewInt(1))

		scaled, err := scaleCoinTransfers([]*types.CoinTransfer{{
			To:                              "Mint",
			Coins:                           []*sdk.Coin{{Denom: "ubadge", Amount: sdkmath.NewIntFromBigInt(amtBig)}},
			OverrideFromWithApproverAddress: i%2 == 0,
			OverrideToWithInitiator:         i%3 == 0,
		}}, sdkmath.NewUintFromBigInt(multBig))

		want := new(big.Int).Mul(amtBig, multBig)
		if want.BitLen() > sdkmath.MaxBitLen {
			require.ErrorIs(t, err, types.ErrOverflow)
		} else {
			require.NoError(t, err)
			require.Len(t, scaled, 1)
			require.Equal(t, 0, scaled[0].Coins[0].Amount.BigInt().Cmp(want))
			require.Equal(t, i%2 == 0, scaled[0].OverrideFromWithApproverAddress)
			require.Equal(t, i%3 == 0, scaled[0].OverrideToWithInitiator)
		}
	}
}

// TestExecuteCoinTransfers_BoundaryAndValidationInvariants tests empty slices, nil entries,
// zero/negative/nil amounts, invalid denoms, invalid royalty percentages, and nil collection
// guards in ExecuteCoinTransfers without panicking.
func TestExecuteCoinTransfers_BoundaryAndValidationInvariants(t *testing.T) {
	k := Keeper{}
	ctx := sdk.Context{}
	addr := sdk.AccAddress(make([]byte, 20)).String()
	col := &types.TokenCollection{
		CollectionId:      sdkmath.NewUint(1),
		MintEscrowAddress: addr,
	}
	meta := TransferMetadata{
		InitiatedBy:   addr,
		ApprovalLevel: "collection",
	}

	// Empty / nil coinTransfers slice is a clean no-op.
	used := []CoinTransfers{}
	msg, err := k.ExecuteCoinTransfers(ctx, nil, meta, &used, col, nil)
	require.NoError(t, err)
	require.Empty(t, msg)
	msg, err = k.ExecuteCoinTransfers(ctx, []*types.CoinTransfer{}, meta, &used, col, nil)
	require.NoError(t, err)
	require.Empty(t, msg)

	// Nil CoinTransfer, empty Coins slice, nil Coin, nil/zero/negative amount, invalid denoms.
	badInputs := [][]*types.CoinTransfer{
		{nil},
		{{To: addr, Coins: nil}},
		{{To: addr, Coins: []*sdk.Coin{}}},
		{{To: addr, Coins: []*sdk.Coin{nil}}},
		{{To: addr, Coins: []*sdk.Coin{{Denom: "ubadge", Amount: sdkmath.Int{}}}}},
		{{To: addr, Coins: []*sdk.Coin{{Denom: "ubadge", Amount: sdkmath.ZeroInt()}}}},
		{{To: addr, Coins: []*sdk.Coin{{Denom: "ubadge", Amount: sdkmath.NewInt(-42)}}}},
		{{To: addr, Coins: []*sdk.Coin{{Denom: "", Amount: sdkmath.NewInt(1)}}}},
		{{To: addr, Coins: []*sdk.Coin{{Denom: "a", Amount: sdkmath.NewInt(1)}}}},
		{{To: addr, Coins: []*sdk.Coin{{Denom: "bad denom", Amount: sdkmath.NewInt(1)}}}},
	}
	for idx, cts := range badInputs {
		require.NotPanics(t, func() {
			_, err := k.ExecuteCoinTransfers(ctx, cts, meta, &used, col, nil)
			require.Error(t, err, "case %d must return error", idx)
		})
	}

	// Nil collection, uninitialized royalty, >100% royalty, >0% royalty with empty/invalid payout address.
	validCT := []*types.CoinTransfer{{
		To:    addr,
		Coins: []*sdk.Coin{{Denom: "ubadge", Amount: sdkmath.NewInt(1000)}},
	}}
	_, err = k.ExecuteCoinTransfers(ctx, validCT, meta, &used, nil, nil)
	require.Error(t, err)
	_, err = k.ExecuteCoinTransfers(ctx, validCT, meta, &used, col, &types.UserApprovalSettings{
		UserRoyalties: &types.UserRoyalties{Percentage: sdkmath.Uint{}},
	})
	require.ErrorIs(t, err, types.ErrUintUnititialized)
	_, err = k.ExecuteCoinTransfers(ctx, validCT, meta, &used, col, &types.UserApprovalSettings{
		UserRoyalties: &types.UserRoyalties{Percentage: sdkmath.NewUint(RoyaltyDivisor + 1), PayoutAddress: addr},
	})
	require.Error(t, err)
	_, err = k.ExecuteCoinTransfers(ctx, validCT, meta, &used, col, &types.UserApprovalSettings{
		UserRoyalties: &types.UserRoyalties{Percentage: sdkmath.NewUint(100), PayoutAddress: ""},
	})
	require.Error(t, err)
	_, err = k.ExecuteCoinTransfers(ctx, validCT, meta, &used, col, &types.UserApprovalSettings{
		UserRoyalties: &types.UserRoyalties{Percentage: sdkmath.NewUint(100), PayoutAddress: "not-a-bech32-addr"},
	})
	require.Error(t, err)

	// Cyclic alias denom referencing same collection must be rejected.
	_, err = k.ExecuteCoinTransfers(ctx, []*types.CoinTransfer{{
		To:    addr,
		Coins: []*sdk.Coin{{Denom: AliasDenomPrefix + "1:tok", Amount: sdkmath.NewInt(10)}},
	}}, meta, &used, col, nil)
	require.Error(t, err)
}
