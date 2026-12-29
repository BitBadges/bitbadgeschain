package balancer

import (
	"fmt"
	"math/big"

	sdk "github.com/cosmos/cosmos-sdk/types"

	errorsmod "cosmossdk.io/errors"

	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	"github.com/bitbadges/bitbadgeschain/x/gamm/types"
)

// subPoolAssetWeights subtracts the weights of two different pool asset slices.
// It assumes that both pool assets have the same token denominations,
// with the denominations in the same order.
// Returned weights can (and probably will have some) be negative.
func subPoolAssetWeights(base []PoolAsset, other []PoolAsset) []PoolAsset {
	weightDifference := make([]PoolAsset, len(base))
	// TODO: Consider deleting these panics for performance
	if len(base) != len(other) {
		panic("subPoolAssetWeights called with invalid input, len(base) != len(other)")
	}
	for i, asset := range base {
		if asset.Token.Denom != other[i].Token.Denom {
			panic(fmt.Sprintf("subPoolAssetWeights called with invalid input, "+
				"expected other's %vth asset to be %v, got %v",
				i, asset.Token.Denom, other[i].Token.Denom))
		}
		curWeightDiff := asset.Weight.Sub(other[i].Weight)
		weightDifference[i] = PoolAsset{Token: asset.Token, Weight: curWeightDiff}
	}
	return weightDifference
}

// addPoolAssetWeights adds the weights of two different pool asset slices.
// It assumes that both pool assets have the same token denominations,
// with the denominations in the same order.
// Returned weights can be negative.
func addPoolAssetWeights(base []PoolAsset, other []PoolAsset) []PoolAsset {
	weightSum := make([]PoolAsset, len(base))
	// TODO: Consider deleting these panics for performance
	if len(base) != len(other) {
		panic("addPoolAssetWeights called with invalid input, len(base) != len(other)")
	}
	for i, asset := range base {
		if asset.Token.Denom != other[i].Token.Denom {
			panic(fmt.Sprintf("addPoolAssetWeights called with invalid input, "+
				"expected other's %vth asset to be %v, got %v",
				i, asset.Token.Denom, other[i].Token.Denom))
		}
		curWeightSum := asset.Weight.Add(other[i].Weight)
		weightSum[i] = PoolAsset{Token: asset.Token, Weight: curWeightSum}
	}
	return weightSum
}

// ValidateUserSpecifiedWeight ensures that a weight that is provided from user-input anywhere
// for creating a pool obeys the expected guarantees.
// Namely, that the weight is in the range [1, MaxUserSpecifiedWeight)
func ValidateUserSpecifiedWeight(weight osmomath.Int) error {
	if weight.IsNil() {
		return errorsmod.Wrap(types.ErrNotPositiveWeight, "weight cannot be nil")
	}

	if !weight.IsPositive() {
		return errorsmod.Wrap(types.ErrNotPositiveWeight, weight.String())
	}

	if weight.GTE(MaxUserSpecifiedWeight) {
		return errorsmod.Wrap(types.ErrWeightTooLarge, weight.String())
	}
	return nil
}

const maxBigDecBitLen = 1024 + osmomath.BigDecimalPrecisionBits

var (
	oneBigDec             = osmomath.OneBigDec()
	twoBigDec             = osmomath.NewBigDec(2)
	bigDecPrecisionFactor = new(big.Int).Exp(big.NewInt(10), big.NewInt(osmomath.BigDecPrecision), nil)
	bigOneInt             = big.NewInt(1)
)

// mulBigDecChecked multiplies two non-negative BigDec values with directional rounding
// directly in big.Int arithmetic, returning ErrInvalidMathApprox instead of panicking on overflow.
func mulBigDecChecked(a, b osmomath.BigDec, round osmomath.RoundingDirection) (osmomath.BigDec, error) {
	if a.IsNil() || b.IsNil() || a.IsNegative() || b.IsNegative() {
		return osmomath.ZeroBigDec(), errorsmod.Wrap(types.ErrInvalidMathApprox, "multiplication inputs must be non-negative")
	}
	prod := new(big.Int).Mul(a.BigInt(), b.BigInt())
	quo, rem := new(big.Int).QuoRem(prod, bigDecPrecisionFactor, new(big.Int))
	if round == osmomath.RoundUp && rem.Sign() > 0 {
		quo.Add(quo, bigOneInt)
	}
	if quo.BitLen() > maxBigDecBitLen {
		return osmomath.ZeroBigDec(), errorsmod.Wrap(types.ErrInvalidMathApprox, "bigdec multiplication overflow")
	}
	return osmomath.NewBigDecFromBigIntWithPrec(quo, osmomath.BigDecPrecision), nil
}

// quoBigDecChecked divides a by b (a >= 0, b > 0) with directional rounding directly in
// big.Int arithmetic, returning ErrInvalidMathApprox instead of panicking on overflow.
func quoBigDecChecked(a, b osmomath.BigDec, round osmomath.RoundingDirection) (osmomath.BigDec, error) {
	if a.IsNil() || b.IsNil() || a.IsNegative() || !b.IsPositive() {
		return osmomath.ZeroBigDec(), errorsmod.Wrap(types.ErrInvalidMathApprox, "invalid quotient inputs")
	}
	num := new(big.Int).Mul(a.BigInt(), bigDecPrecisionFactor)
	quo, rem := new(big.Int).QuoRem(num, b.BigInt(), new(big.Int))
	if round == osmomath.RoundUp && rem.Sign() > 0 {
		quo.Add(quo, bigOneInt)
	}
	if quo.BitLen() > maxBigDecBitLen {
		return osmomath.ZeroBigDec(), errorsmod.Wrap(types.ErrInvalidMathApprox, "bigdec quotient overflow")
	}
	return osmomath.NewBigDecFromBigIntWithPrec(quo, osmomath.BigDecPrecision), nil
}

func quoBigDecRoundUpChecked(a, b osmomath.BigDec) (osmomath.BigDec, error) {
	return quoBigDecChecked(a, b, osmomath.RoundUp)
}

// solveConstantFunctionInvariantDirected computes the non-negative constant-function
// invariant delta in 36-decimal BigDec arithmetic with directional rounding:
//   - when tokenBalanceFixedBefore <= tokenBalanceFixedAfter (y <= 1):
//     tokenBalanceUnknownBefore * (1 - (tokenBalanceFixedBefore / tokenBalanceFixedAfter)^(tokenWeightFixed / tokenWeightUnknown))
//   - when tokenBalanceFixedBefore > tokenBalanceFixedAfter (y > 1):
//     tokenBalanceUnknownBefore * ((tokenBalanceFixedBefore / tokenBalanceFixedAfter)^(tokenWeightFixed / tokenWeightUnknown) - 1)
//
// Rounding direction applies to the returned non-negative magnitude:
//   - osmomath.RoundDown: underestimates (<= exact), used for pool outputs.
//   - osmomath.RoundUp:   overestimates (>= exact), used for required pool inputs.
func solveConstantFunctionInvariantDirected(
	tokenBalanceFixedBefore,
	tokenBalanceFixedAfter,
	tokenWeightFixed,
	tokenBalanceUnknownBefore,
	tokenWeightUnknown osmomath.BigDec,
	round osmomath.RoundingDirection,
) (osmomath.BigDec, error) {
	if !tokenBalanceFixedBefore.IsPositive() || !tokenBalanceFixedAfter.IsPositive() ||
		!tokenWeightFixed.IsPositive() || !tokenBalanceUnknownBefore.IsPositive() ||
		!tokenWeightUnknown.IsPositive() {
		return osmomath.ZeroBigDec(), errorsmod.Wrap(types.ErrInvalidMathApprox, "non-positive invariant input")
	}

	if tokenBalanceFixedBefore.Equal(tokenBalanceFixedAfter) {
		return osmomath.ZeroBigDec(), nil
	}

	// Equal-weight algebraic identity (w == 1): avoids cancellation and power approximation
	// completely across arbitrarily large reserves.
	if tokenWeightFixed.Equal(tokenWeightUnknown) {
		var delta osmomath.BigDec
		if tokenBalanceFixedBefore.LT(tokenBalanceFixedAfter) {
			delta = tokenBalanceFixedAfter.Sub(tokenBalanceFixedBefore)
		} else {
			delta = tokenBalanceFixedBefore.Sub(tokenBalanceFixedAfter)
		}
		prod, err := mulBigDecChecked(tokenBalanceUnknownBefore, delta, round)
		if err != nil {
			return osmomath.ZeroBigDec(), err
		}
		return quoBigDecChecked(prod, tokenBalanceFixedAfter, round)
	}

	if tokenBalanceFixedBefore.LT(tokenBalanceFixedAfter) {
		// y = balFixedBefore / balFixedAfter in (0, 1); target = balUnknown * (1 - y^w).
		if round == osmomath.RoundDown {
			// Minimize (1 - y^w) => maximize y^w => round y UP, round w DOWN, round Pow UP.
			y := tokenBalanceFixedBefore.QuoRoundUp(tokenBalanceFixedAfter)
			if y.GTE(oneBigDec) {
				return osmomath.ZeroBigDec(), nil
			}
			w := tokenWeightFixed.QuoTruncate(tokenWeightUnknown)
			yPowW, err := osmomath.PowBigDecChecked(y, w, osmomath.RoundUp)
			if err != nil {
				return osmomath.ZeroBigDec(), errorsmod.Wrap(types.ErrInvalidMathApprox, err.Error())
			}
			if yPowW.GTE(oneBigDec) {
				return osmomath.ZeroBigDec(), nil
			}
			return mulBigDecChecked(oneBigDec.Sub(yPowW), tokenBalanceUnknownBefore, osmomath.RoundDown)
		}

		// RoundUp: maximize (1 - y^w) => minimize y^w => round y DOWN, round w UP, round Pow DOWN.
		y := tokenBalanceFixedBefore.QuoTruncate(tokenBalanceFixedAfter)
		if y.IsZero() {
			// Since exact y^w > 0, 1 is a strict upper bound on (1 - y^w).
			return tokenBalanceUnknownBefore.Clone(), nil
		}
		w := tokenWeightFixed.QuoRoundUp(tokenWeightUnknown)
		yPowW, err := osmomath.PowBigDecChecked(y, w, osmomath.RoundDown)
		if err != nil {
			return osmomath.ZeroBigDec(), errorsmod.Wrap(types.ErrInvalidMathApprox, err.Error())
		}
		return mulBigDecChecked(oneBigDec.Sub(yPowW), tokenBalanceUnknownBefore, osmomath.RoundUp)
	}

	// tokenBalanceFixedBefore > tokenBalanceFixedAfter => y > 1; target = balUnknown * (y^w - 1).
	if round == osmomath.RoundDown {
		// Minimize (y^w - 1) => minimize y^w => round y DOWN, round w DOWN, round Pow DOWN.
		y := tokenBalanceFixedBefore.QuoTruncate(tokenBalanceFixedAfter)
		if y.GTE(twoBigDec) {
			return osmomath.ZeroBigDec(), errorsmod.Wrap(types.ErrInvalidMathApprox, "ratio exceeds power domain bound")
		}
		if y.LTE(oneBigDec) {
			return osmomath.ZeroBigDec(), nil
		}
		w := tokenWeightFixed.QuoTruncate(tokenWeightUnknown)
		yPowW, err := osmomath.PowBigDecChecked(y, w, osmomath.RoundDown)
		if err != nil {
			return osmomath.ZeroBigDec(), errorsmod.Wrap(types.ErrInvalidMathApprox, err.Error())
		}
		if yPowW.LTE(oneBigDec) {
			return osmomath.ZeroBigDec(), nil
		}
		return mulBigDecChecked(yPowW.Sub(oneBigDec), tokenBalanceUnknownBefore, osmomath.RoundDown)
	}

	// RoundUp: maximize (y^w - 1) => maximize y^w => round y UP, round w UP, round Pow UP.
	y := tokenBalanceFixedBefore.QuoRoundUp(tokenBalanceFixedAfter)
	if y.GTE(twoBigDec) {
		return osmomath.ZeroBigDec(), errorsmod.Wrap(types.ErrInvalidMathApprox, "ratio exceeds power domain bound")
	}
	w := tokenWeightFixed.QuoRoundUp(tokenWeightUnknown)
	yPowW, err := osmomath.PowBigDecChecked(y, w, osmomath.RoundUp)
	if err != nil {
		return osmomath.ZeroBigDec(), errorsmod.Wrap(types.ErrInvalidMathApprox, err.Error())
	}
	return mulBigDecChecked(yPowW.Sub(oneBigDec), tokenBalanceUnknownBefore, osmomath.RoundUp)
}

// feeRatioBigDecMin returns a lower bound on 1 - (1 - weight/totalWeight) * spreadFactor
// in 36-decimal BigDec precision so that multiplying input amounts by it rounds down and
// dividing output/required amounts by it rounds up (always conserving pool invariant).
func feeRatioBigDecMin(tokenWeight, totalWeight osmomath.BigDec, spreadFactor osmomath.Dec) osmomath.BigDec {
	if spreadFactor.IsZero() {
		return oneBigDec.Clone()
	}
	// normWeightDown <= w / W => oneMinusNormWeightUp >= 1 - w / W => feeDeductionUp >= (1 - w/W)*fee
	normWeightDown := tokenWeight.QuoTruncate(totalWeight)
	oneMinusNormWeightUp := oneBigDec.Sub(normWeightDown)
	feeDeductionUp := oneMinusNormWeightUp.MulRoundUpDec(spreadFactor)
	return oneBigDec.Sub(feeDeductionUp)
}

// calcPoolSharesOutGivenSingleAssetInBigDec computes single-asset join shares out
// in 36-decimal BigDec precision, rounding strictly DOWN in favor of the pool.
func calcPoolSharesOutGivenSingleAssetInBigDec(
	tokenBalanceIn,
	tokenWeightIn,
	totalWeight,
	poolShares,
	tokenAmountIn osmomath.BigDec,
	spreadFactor osmomath.Dec,
) (osmomath.BigDec, error) {
	feeRatioMin := feeRatioBigDecMin(tokenWeightIn, totalWeight, spreadFactor)
	tokenAmountInAfterFee := tokenAmountIn.MulTruncate(feeRatioMin)
	if tokenAmountInAfterFee.GTE(tokenBalanceIn) {
		return osmomath.ZeroBigDec(), errorsmod.Wrap(types.ErrInvalidMathApprox, "single-asset join amount exceeds pool balance bound")
	}
	return solveConstantFunctionInvariantDirected(
		tokenBalanceIn.Add(tokenAmountInAfterFee),
		tokenBalanceIn,
		tokenWeightIn,
		poolShares,
		totalWeight,
		osmomath.RoundDown,
	)
}

// balancer notation: pAo - pool shares amount out, given single asset in
// the second argument requires the tokenWeightIn / total token weight.
func calcPoolSharesOutGivenSingleAssetIn(
	tokenBalanceIn,
	normalizedTokenWeightIn,
	poolShares,
	tokenAmountIn,
	spreadFactor osmomath.Dec,
) osmomath.Dec {
	res, err := calcPoolSharesOutGivenSingleAssetInBigDec(
		osmomath.BigDecFromDec(tokenBalanceIn),
		osmomath.BigDecFromDec(normalizedTokenWeightIn),
		oneBigDec,
		osmomath.BigDecFromDec(poolShares),
		osmomath.BigDecFromDec(tokenAmountIn),
		spreadFactor,
	)
	if err != nil {
		panic(err)
	}
	return res.Dec()
}

// getPoolAssetsByDenom return a mapping from pool asset
// denom to the pool asset itself. There must be no duplicates.
// Returns error, if any found.
func getPoolAssetsByDenom(poolAssets []PoolAsset) (map[string]PoolAsset, error) {
	poolAssetsByDenom := make(map[string]PoolAsset)
	for _, poolAsset := range poolAssets {
		_, ok := poolAssetsByDenom[poolAsset.Token.Denom]
		if ok {
			return nil, fmt.Errorf(formatRepeatingPoolAssetsNotAllowedErrFormat, poolAsset.Token.Denom)
		}

		poolAssetsByDenom[poolAsset.Token.Denom] = poolAsset
	}
	return poolAssetsByDenom, nil
}

// updateIntermediaryPoolAssetsLiquidity updates poolAssetsByDenom with liquidity.
//
// all liquidity coins must exist in poolAssetsByDenom. Returns error, if not.
//
// This is a helper function that is useful for updating the pool asset amounts
// as an intermediary step in a multi-join methods such as CalcJoinPoolShares.
// In CalcJoinPoolShares with multi-asset joins, we first attempt to do
// a MaximalExactRatioJoin that might leave out some tokens in.
// Then, for every remaining tokens in, we attempt to do a single asset join.
// Since the first step (MaximalExactRatioJoin) affects the pool liqudity due to slippage,
// we would like to account for that in the subsequent steps of single asset join.
func updateIntermediaryPoolAssetsLiquidity(liquidity sdk.Coins, poolAssetsByDenom map[string]PoolAsset) error {
	for _, coin := range liquidity {
		poolAsset, ok := poolAssetsByDenom[coin.Denom]
		if !ok {
			return fmt.Errorf(failedInterimLiquidityUpdateErrFormat, coin.Denom)
		}

		poolAsset.Token.Amount = poolAssetsByDenom[coin.Denom].Token.Amount.Add(coin.Amount)
		poolAssetsByDenom[coin.Denom] = poolAsset
	}
	return nil
}

// feeRatio returns the fee ratio that is defined as follows:
// 1 - ((1 - normalizedTokenWeightOut) * spreadFactor)
func feeRatio(normalizedWeight, spreadFactor osmomath.Dec) osmomath.Dec {
	return osmomath.OneDec().Sub((osmomath.OneDec().Sub(normalizedWeight)).Mul(spreadFactor))
}

// calcSingleAssetInGivenPoolSharesOutBigDec computes token amount in with fee included
// given desired shares out in 36-decimal BigDec precision, rounding strictly UP in favor of the pool.
func calcSingleAssetInGivenPoolSharesOutBigDec(
	tokenBalanceIn,
	tokenWeightIn,
	totalWeight,
	totalPoolSharesSupply,
	sharesAmountOut osmomath.BigDec,
	spreadFactor osmomath.Dec,
) (osmomath.BigDec, error) {
	tokenAmountIn, err := solveConstantFunctionInvariantDirected(
		totalPoolSharesSupply.Add(sharesAmountOut),
		totalPoolSharesSupply,
		totalWeight,
		tokenBalanceIn,
		tokenWeightIn,
		osmomath.RoundUp,
	)
	if err != nil {
		return osmomath.ZeroBigDec(), err
	}
	feeRatioMin := feeRatioBigDecMin(tokenWeightIn, totalWeight, spreadFactor)
	if !feeRatioMin.IsPositive() {
		return osmomath.ZeroBigDec(), errorsmod.Wrap(types.ErrInvalidMathApprox, "fee ratio must be positive")
	}
	return quoBigDecRoundUpChecked(tokenAmountIn, feeRatioMin)
}

// calcSingleAssetInGivenPoolSharesOut returns token amount in with fee included
// given the swapped out shares amount, using directional 36-decimal BigDec math.
func calcSingleAssetInGivenPoolSharesOut(
	tokenBalanceIn,
	normalizedTokenWeightIn,
	totalPoolSharesSupply,
	sharesAmountOut,
	spreadFactor osmomath.Dec,
) osmomath.Dec {
	res, err := calcSingleAssetInGivenPoolSharesOutBigDec(
		osmomath.BigDecFromDec(tokenBalanceIn),
		osmomath.BigDecFromDec(normalizedTokenWeightIn),
		oneBigDec,
		osmomath.BigDecFromDec(totalPoolSharesSupply),
		osmomath.BigDecFromDec(sharesAmountOut),
		spreadFactor,
	)
	if err != nil {
		panic(err)
	}
	return res.DecRoundUp()
}

// calcPoolSharesInGivenSingleAssetOutBigDec computes pool shares in with swap and exit fees
// included in 36-decimal BigDec precision, rounding strictly UP in favor of the pool.
func calcPoolSharesInGivenSingleAssetOutBigDec(
	tokenBalanceOut,
	tokenWeightOut,
	totalWeight,
	totalPoolSharesSupply,
	tokenAmountOut osmomath.BigDec,
	spreadFactor,
	exitFee osmomath.Dec,
) (osmomath.BigDec, error) {
	feeRatioMin := feeRatioBigDecMin(tokenWeightOut, totalWeight, spreadFactor)
	if !feeRatioMin.IsPositive() {
		return osmomath.ZeroBigDec(), errorsmod.Wrap(types.ErrInvalidMathApprox, "fee ratio must be positive")
	}
	tokenAmountOutFeeIncluded, err := quoBigDecRoundUpChecked(tokenAmountOut, feeRatioMin)
	if err != nil {
		return osmomath.ZeroBigDec(), err
	}
	if tokenAmountOutFeeIncluded.GTE(tokenBalanceOut) {
		return osmomath.ZeroBigDec(), errorsmod.Wrapf(types.ErrTooManyTokensOut, "fee-included token out %s >= pool balance %s", tokenAmountOutFeeIncluded, tokenBalanceOut)
	}

	sharesIn, err := solveConstantFunctionInvariantDirected(
		tokenBalanceOut.Sub(tokenAmountOutFeeIncluded),
		tokenBalanceOut,
		tokenWeightOut,
		totalPoolSharesSupply,
		totalWeight,
		osmomath.RoundUp,
	)
	if err != nil {
		return osmomath.ZeroBigDec(), err
	}

	oneSubExitFee := osmomath.BigDecFromDec(oneDec.Sub(exitFee))
	if !oneSubExitFee.IsPositive() {
		return osmomath.ZeroBigDec(), errorsmod.Wrap(types.ErrInvalidMathApprox, "exit fee must be less than 1")
	}
	return quoBigDecRoundUpChecked(sharesIn, oneSubExitFee)
}

// calcPoolSharesInGivenSingleAssetOut returns pool shares amount in, given single asset out.
// the returned shares in have the fee included in them.
// the second argument requires the tokenWeightOut / total token weight.
func calcPoolSharesInGivenSingleAssetOut(
	tokenBalanceOut,
	normalizedTokenWeightOut,
	totalPoolSharesSupply,
	tokenAmountOut,
	spreadFactor,
	exitFee osmomath.Dec,
) osmomath.Dec {
	res, err := calcPoolSharesInGivenSingleAssetOutBigDec(
		osmomath.BigDecFromDec(tokenBalanceOut),
		osmomath.BigDecFromDec(normalizedTokenWeightOut),
		oneBigDec,
		osmomath.BigDecFromDec(totalPoolSharesSupply),
		osmomath.BigDecFromDec(tokenAmountOut),
		spreadFactor,
		exitFee,
	)
	if err != nil {
		panic(err)
	}
	return res.DecRoundUp()
}

// bigDecToSDKIntChecked converts a non-negative BigDec to a 256-bit osmomath.Int directly
// in big.Int arithmetic (rounding up when roundUp is true, truncating down otherwise),
// returning ErrInvalidMathApprox cleanly instead of panicking on >256-bit values.
func bigDecToSDKIntChecked(d osmomath.BigDec, roundUp bool) (osmomath.Int, error) {
	if d.IsNil() || d.IsNegative() {
		return osmomath.ZeroInt(), errorsmod.Wrap(types.ErrInvalidMathApprox, "calculated amount must be non-negative")
	}
	quo, rem := new(big.Int).QuoRem(d.BigInt(), bigDecPrecisionFactor, new(big.Int))
	if roundUp && rem.Sign() > 0 {
		quo.Add(quo, bigOneInt)
	}
	if quo.BitLen() > 256 {
		return osmomath.ZeroInt(), errorsmod.Wrap(types.ErrInvalidMathApprox, "calculated amount overflows 256-bit integer")
	}
	return osmomath.NewIntFromBigInt(quo), nil
}

// ensureDenomInPool check to make sure the input denoms exist in the provided pool asset map
func ensureDenomInPool(poolAssetsByDenom map[string]PoolAsset, tokensIn sdk.Coins) error {
	for _, coin := range tokensIn {
		_, ok := poolAssetsByDenom[coin.Denom]
		if !ok {
			return errorsmod.Wrapf(types.ErrDenomNotFoundInPool, invalidInputDenomsErrFormat, coin.Denom)
		}
	}

	return nil
}
