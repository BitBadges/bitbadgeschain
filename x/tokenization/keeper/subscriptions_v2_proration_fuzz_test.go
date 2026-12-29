package keeper

import (
	"math/big"
	"math/rand"
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
)

func makeTestCoinTransfer(to string, denom string, amt *big.Int, mode types.TimeProrationMode, minAmt sdkmath.Uint) *types.CoinTransfer {
	c := sdk.NewCoin(denom, sdkmath.NewIntFromBigInt(amt))
	return &types.CoinTransfer{
		To:            to,
		Coins:         []*sdk.Coin{&c},
		ProrationMode: mode,
		MinCoinAmount: minAmt,
	}
}

// verifyProrationInvariants checks every mathematical conservation, anti-arbitrage,
// super-additivity, and monotonicity invariant for a 3-tier ladder (p1 < p2 < p3)
// across both LINEAR_CEIL and CEIL_PERIODS.
func verifyProrationInvariants(t testing.TB, p1, p2, p3, seats, remMs, refMs uint64) {
	t.Helper()
	if refMs == 0 || remMs == 0 || seats == 0 {
		return
	}
	if p1 == 0 {
		p1 = 1
	}
	if p2 <= p1 {
		p2 = p1 + 1
	}
	if p3 <= p2 {
		p3 = p2 + 1
	}

	d12 := new(big.Int).SetUint64(p2 - p1)
	d23 := new(big.Int).SetUint64(p3 - p2)
	d13 := new(big.Int).SetUint64(p3 - p1)
	rem := new(big.Int).SetUint64(remMs)
	ref := new(big.Int).SetUint64(refMs)
	mul := sdkmath.NewUint(seats)
	merchant := sdk.AccAddress(make([]byte, 20)).String()

	// 1. LINEAR_CEIL multi-hop super-additivity & bounded rounding dust:
	//    cost(1->2) + cost(2->3) >= cost(1->3)
	//    AND (cost(1->2) + cost(2->3)) - cost(1->3) <= 1 base unit!
	//    Proves ZERO value creation / merchant loss on multi-hop upgrades AND dust <= 1 base unit per hop.
	lin12, err := prorateAndScaleCoinTransfers([]*types.CoinTransfer{
		makeTestCoinTransfer(merchant, "uusdc", d12, types.TimeProrationMode_TIME_PRORATION_MODE_LINEAR_CEIL, sdkmath.ZeroUint()),
	}, mul, rem, ref)
	require.NoError(t, err)
	lin23, err := prorateAndScaleCoinTransfers([]*types.CoinTransfer{
		makeTestCoinTransfer(merchant, "uusdc", d23, types.TimeProrationMode_TIME_PRORATION_MODE_LINEAR_CEIL, sdkmath.ZeroUint()),
	}, mul, rem, ref)
	require.NoError(t, err)
	lin13, err := prorateAndScaleCoinTransfers([]*types.CoinTransfer{
		makeTestCoinTransfer(merchant, "uusdc", d13, types.TimeProrationMode_TIME_PRORATION_MODE_LINEAR_CEIL, sdkmath.ZeroUint()),
	}, mul, rem, ref)
	require.NoError(t, err)

	c12 := lin12[0].Coins[0].Amount.BigInt()
	c23 := lin23[0].Coins[0].Amount.BigInt()
	c13 := lin13[0].Coins[0].Amount.BigInt()

	twoHop := new(big.Int).Add(c12, c23)
	dust := new(big.Int).Sub(twoHop, c13)
	require.True(t, dust.Sign() >= 0, "LINEAR_CEIL violated super-additivity: c12(%s)+c23(%s) < c13(%s)", c12, c23, c13)
	require.True(t, dust.Cmp(big.NewInt(1)) <= 0, "LINEAR_CEIL rounding dust exceeded 1 base unit: dust=%s", dust)

	// 2. Anti-arbitrage round-trip invariant (upgrade -> floor-credit downgrade repeated N times):
	//    floor(d12 * seats * rem / ref) <= ceil(d12 * seats * rem / ref), difference in {0, 1}
	//    So repeated rapid upgrade<->downgrade cycles can NEVER extract >= 1 base unit!
	num := new(big.Int).Mul(new(big.Int).Mul(d12, new(big.Int).SetUint64(seats)), rem)
	floorCredit := new(big.Int).Quo(num, ref)
	roundTripDiff := new(big.Int).Sub(c12, floorCredit)
	require.True(t, roundTripDiff.Sign() >= 0 && roundTripDiff.Cmp(big.NewInt(1)) <= 0,
		"round-trip arbitrage invariant broken: ceil=%s floor=%s diff=%s", c12, floorCredit, roundTripDiff)

	// 3. CEIL_PERIODS exact linearity (zero dust across hops!) & always >= LINEAR_CEIL:
	ceil12, err := prorateAndScaleCoinTransfers([]*types.CoinTransfer{
		makeTestCoinTransfer(merchant, "uusdc", d12, types.TimeProrationMode_TIME_PRORATION_MODE_CEIL_PERIODS, sdkmath.ZeroUint()),
	}, mul, rem, ref)
	require.NoError(t, err)
	ceil23, err := prorateAndScaleCoinTransfers([]*types.CoinTransfer{
		makeTestCoinTransfer(merchant, "uusdc", d23, types.TimeProrationMode_TIME_PRORATION_MODE_CEIL_PERIODS, sdkmath.ZeroUint()),
	}, mul, rem, ref)
	require.NoError(t, err)
	ceil13, err := prorateAndScaleCoinTransfers([]*types.CoinTransfer{
		makeTestCoinTransfer(merchant, "uusdc", d13, types.TimeProrationMode_TIME_PRORATION_MODE_CEIL_PERIODS, sdkmath.ZeroUint()),
	}, mul, rem, ref)
	require.NoError(t, err)

	cp12 := ceil12[0].Coins[0].Amount.BigInt()
	cp23 := ceil23[0].Coins[0].Amount.BigInt()
	cp13 := ceil13[0].Coins[0].Amount.BigInt()
	require.Equal(t, 0, new(big.Int).Add(cp12, cp23).Cmp(cp13), "CEIL_PERIODS must be strictly additive across hops")
	require.True(t, cp13.Cmp(c13) >= 0, "CEIL_PERIODS (%s) must always dominate LINEAR_CEIL (%s)", cp13, c13)

	// 4. Multi-recipient revenue split conservation:
	//    For any split a + b = d12, ceil(a*s*R/L) + ceil(b*s*R/L) >= ceil((a+b)*s*R/L)
	//    and excess <= 1 base unit.
	if p2-p1 >= 2 {
		partA := new(big.Int).SetUint64((p2 - p1) * 7 / 10)
		if partA.Sign() == 0 {
			partA = big.NewInt(1)
		}
		partB := new(big.Int).Sub(d12, partA)
		if partB.Sign() > 0 {
			splitRes, err := prorateAndScaleCoinTransfers([]*types.CoinTransfer{
				makeTestCoinTransfer(merchant, "uusdc", partA, types.TimeProrationMode_TIME_PRORATION_MODE_LINEAR_CEIL, sdkmath.ZeroUint()),
				makeTestCoinTransfer(merchant, "uusdc", partB, types.TimeProrationMode_TIME_PRORATION_MODE_LINEAR_CEIL, sdkmath.ZeroUint()),
			}, mul, rem, ref)
			require.NoError(t, err)
			splitSum := new(big.Int).Add(splitRes[0].Coins[0].Amount.BigInt(), splitRes[1].Coins[0].Amount.BigInt())
			splitDust := new(big.Int).Sub(splitSum, c12)
			require.True(t, splitDust.Sign() >= 0 && splitDust.Cmp(big.NewInt(1)) <= 0,
				"split conservation violated: splitSum=%s single=%s dust=%s", splitSum, c12, splitDust)
		}
	}

	// 5. Monotonicity in remaining time: remMs + 1 never decreases price
	if remMs < ^uint64(0)-1 {
		remPlus := new(big.Int).SetUint64(remMs + 1)
		linNext, err := prorateAndScaleCoinTransfers([]*types.CoinTransfer{
			makeTestCoinTransfer(merchant, "uusdc", d13, types.TimeProrationMode_TIME_PRORATION_MODE_LINEAR_CEIL, sdkmath.ZeroUint()),
		}, mul, remPlus, ref)
		require.NoError(t, err)
		require.True(t, linNext[0].Coins[0].Amount.BigInt().Cmp(c13) >= 0, "LINEAR_CEIL must be monotonic in remainingMs")
	}
}

// TestSubV2_PropertySweepProrationConservation runs 2,000 deterministic randomized property cases
// plus extreme boundary seeds (1ms remaining, exact period multiples, 18-decimal-scale prices, 100 seats).
func TestSubV2_PropertySweepProrationConservation(t *testing.T) {
	const monthMs = uint64(30 * 86_400_000)

	// Extreme boundary seeds
	seeds := [][6]uint64{
		{10_000_000, 20_000_000, 60_000_000, 1, 1, monthMs},                     // 1ms remaining
		{10_000_000, 20_000_000, 60_000_000, 1, 10 * 86_400_000, monthMs},      // exact 1/3 period ($6.67 credit / $20 rem / $13.33 net)
		{10_000_000, 20_000_000, 60_000_000, 1, 10*86_400_000 + 1, monthMs},    // 1/3 period + 1ms
		{10_000_000, 25_000_000, 99_000_000, 25, monthMs - 1, monthMs},         // 1ms elapsed, 25 seats
		{10_000_000, 25_000_000, 99_000_000, 50, monthMs, monthMs},             // exact full period
		{10_000_000, 25_000_000, 99_000_000, 50, 2*monthMs + 7, monthMs},       // 2 prepaid periods + 7ms
		{1, 2, 3, 1, 1, 3},                                                     // minimal 1-unit dust case
		{1_000_000_000_000, 3_333_333_333_333, 9_999_999_999_999, 100, 17, 19}, // prime denominator + large prices
	}
	for _, s := range seeds {
		verifyProrationInvariants(t, s[0], s[1], s[2], s[3], s[4], s[5])
	}

	rng := rand.New(rand.NewSource(20261229))
	for i := 0; i < 2000; i++ {
		p1 := uint64(1 + rng.Int63n(500_000_000))
		p2 := p1 + uint64(1+rng.Int63n(500_000_000))
		p3 := p2 + uint64(1+rng.Int63n(500_000_000))
		seats := uint64(1 + rng.Intn(100))
		refMs := uint64(1 + rng.Int63n(int64(365*86_400_000)))
		remMs := uint64(1 + rng.Int63n(int64(3*refMs)))
		verifyProrationInvariants(t, p1, p2, p3, seats, remMs, refMs)
	}
}

// FuzzSubV2_ProrationConservationAndSuperAdditivity is a native Go fuzz target proving
// exact conservation, super-additivity, zero arbitrage, and monotonicity over arbitrary inputs.
func FuzzSubV2_ProrationConservationAndSuperAdditivity(f *testing.F) {
	f.Add(uint64(10_000_000), uint64(20_000_000), uint64(60_000_000), uint64(1), uint64(864_000_000), uint64(2_592_000_000))
	f.Add(uint64(1), uint64(2), uint64(3), uint64(1), uint64(1), uint64(3))
	f.Add(uint64(10_000_000), uint64(25_000_000), uint64(99_000_000), uint64(17), uint64(1), uint64(2_592_000_000))
	f.Add(uint64(100), uint64(333), uint64(999), uint64(5), uint64(5_184_000_001), uint64(2_592_000_000))

	f.Fuzz(func(t *testing.T, p1, p2, p3, seats, remMs, refMs uint64) {
		// Clamp into realistic uint64 ranges (preventing trivial uint64 addition wrap in test harness)
		p1 = (p1 % 1_000_000_000_000) + 1
		p2 = p1 + (p2 % 1_000_000_000_000) + 1
		p3 = p2 + (p3 % 1_000_000_000_000) + 1
		seats = (seats % 10_000) + 1
		refMs = (refMs % (365 * 86_400_000)) + 1
		remMs = (remMs % (5 * refMs)) + 1
		verifyProrationInvariants(t, p1, p2, p3, seats, remMs, refMs)
	})
}

// TestSubV2_CheckMaxCoinPaymentMultiDenomHardening directly verifies that checkMaxCoinPayment
// rejects unexpected denoms not present in maxCoinPayment and rejects duplicate cap entries.
func TestSubV2_CheckMaxCoinPaymentMultiDenomHardening(t *testing.T) {
	merchant := sdk.AccAddress(make([]byte, 20)).String()
	usdc := sdk.NewInt64Coin("uusdc", 15_000)
	badge := sdk.NewInt64Coin("ubadge", 500)
	cts := []*types.CoinTransfer{
		{To: merchant, Coins: []*sdk.Coin{&usdc, &badge}},
	}

	// Only capping uusdc MUST fail because ubadge is an unauthorized initiator-paid denom!
	capUsdcOnly := sdk.NewInt64Coin("uusdc", 20_000)
	err := checkMaxCoinPayment(cts, []*sdk.Coin{&capUsdcOnly})
	require.Error(t, err)
	require.ErrorIs(t, err, types.ErrSlippageExceeded)

	// Capping BOTH uusdc and ubadge within limits MUST pass
	capBadgeOk := sdk.NewInt64Coin("ubadge", 500)
	err = checkMaxCoinPayment(cts, []*sdk.Coin{&capUsdcOnly, &capBadgeOk})
	require.NoError(t, err)

	// Duplicate denom in maxCoinPayment MUST fail cleanly
	err = checkMaxCoinPayment(cts, []*sdk.Coin{&capUsdcOnly, &capUsdcOnly})
	require.Error(t, err)
	require.ErrorIs(t, err, types.ErrInvalidRequest)
}
