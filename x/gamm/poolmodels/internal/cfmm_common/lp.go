package cfmm_common

import (
	"errors"
	"math/big"

	sdk "github.com/cosmos/cosmos-sdk/types"

	errorsmod "cosmossdk.io/errors"
	"cosmossdk.io/math"

	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	"github.com/bitbadges/bitbadgeschain/x/gamm/types"
)

const (
	errMsgFormatSharesLargerThanMax = "cannot exit all shares in a pool. Attempted to exit %s shares, max allowed is %s"
	legacyDecMaxBitLen              = 315
	sdkIntMaxBitLen                 = 256
)

var (
	legacyDecPrecision = new(big.Int).Exp(big.NewInt(10), big.NewInt(osmomath.DecPrecision), nil)
	bigOne             = big.NewInt(1)
)

// CalcExitPool returns how many tokens should come out, when exiting k LP shares against a "standard" CFMM
func CalcExitPool(ctx sdk.Context, pool types.CFMMPoolI, exitingShares osmomath.Int, exitFee osmomath.Dec) (sdk.Coins, error) {
	totalShares := pool.GetTotalShares()
	if exitingShares.GTE(totalShares) {
		return sdk.Coins{}, errorsmod.Wrapf(types.ErrLimitMaxAmount, errMsgFormatSharesLargerThanMax, exitingShares, totalShares.Sub(osmomath.OneInt()))
	}

	// refundedShares = exitingShares * (1 - exit fee)
	// with 0 exit fee optimization
	var refundedShares osmomath.Dec
	if !exitFee.IsZero() {
		// exitingShares * (1 - exit fee)
		oneSubExitFee := osmomath.OneDec().SubMut(exitFee)
		refundedShares = oneSubExitFee.MulIntMut(exitingShares)
	} else {
		refundedShares = exitingShares.ToLegacyDec()
	}

	shareOutRatio := refundedShares.QuoInt(totalShares)
	// exitedCoins = shareOutRatio * pool liquidity
	poolLiquidity := pool.GetTotalPoolLiquidity(ctx)
	exitedCoins := make(sdk.Coins, 0, len(poolLiquidity))

	for _, asset := range poolLiquidity {
		// round down here, due to not wanting to over-exit
		exitAmt := shareOutRatio.MulInt(asset.Amount).TruncateInt()
		if exitAmt.LTE(osmomath.ZeroInt()) {
			continue
		}
		if exitAmt.GTE(asset.Amount) {
			return sdk.Coins{}, errors.New("too many shares out")
		}
		exitedCoins = append(exitedCoins, sdk.Coin{Denom: asset.Denom, Amount: exitAmt})
	}

	if exitedCoins.IsZero() {
		return sdk.Coins{}, errorsmod.Wrapf(types.ErrInvalidMathApprox, "exited coins cannot be zero")
	}

	return exitedCoins, nil
}

// MaximalExactRatioJoin calculates the maximal amount of tokens that can be joined whilst maintaining pool asset's ratio
// returning the number of shares that'd be and how many coins would be left over.
//
//	e.g) suppose we have a pool of 10 foo tokens and 10 bar tokens, with the total amount of 100 shares.
//		 if `tokensIn` provided is 1 foo token and 2 bar tokens, `MaximalExactRatioJoin`
//		 would be returning (10 shares, 1 bar token, nil)
//
// This can be used when `tokensIn` are not guaranteed the same ratio as assets in the pool.
// Calculation for this is done in the following steps.
//  1. iterate through all the tokens provided as an argument, calculate how much ratio it accounts for the asset in the pool
//  2. get the minimal share ratio that would work as the benchmark for all tokens.
//  3. calculate the number of shares that could be joined (total share * min share ratio), return the remaining coins
func MaximalExactRatioJoin(p types.CFMMPoolI, ctx sdk.Context, tokensIn sdk.Coins) (numShares osmomath.Int, remCoins sdk.Coins, err error) {
	if len(tokensIn) == 0 {
		return osmomath.ZeroInt(), sdk.Coins{}, errors.New("unexpected error in MaximalExactRatioJoin")
	}

	poolLiquidity := p.GetTotalPoolLiquidity(ctx)
	totalShares := p.GetTotalShares()
	if totalShares.IsNil() || !totalShares.IsPositive() {
		return osmomath.ZeroInt(), sdk.Coins{}, types.ErrInvalidMathApprox
	}

	coinShareRatios := make([]osmomath.Dec, len(tokensIn))
	var minShareRatio osmomath.Dec
	maxShareRatio := osmomath.ZeroDec()

	for i, coin := range tokensIn {
		poolBal := poolLiquidity.AmountOfNoDenomValidation(coin.Denom)
		if coin.Amount.IsNil() || !coin.Amount.IsPositive() || poolBal.IsNil() || !poolBal.IsPositive() {
			return osmomath.ZeroInt(), sdk.Coins{}, types.ErrInvalidMathApprox
		}
		// Compute floor(coin.Amount * 10^18 / poolBal) using big.Int so large coin amounts
		// never panic on LegacyDec conversion, then enforce the 315-bit LegacyDec bound.
		shareRatioRaw := new(big.Int).Mul(coin.Amount.BigInt(), legacyDecPrecision)
		shareRatioRaw.Quo(shareRatioRaw, poolBal.BigInt())
		if shareRatioRaw.BitLen() > legacyDecMaxBitLen {
			return osmomath.ZeroInt(), sdk.Coins{}, types.ErrInvalidMathApprox
		}
		shareRatio := osmomath.NewDecFromBigIntWithPrec(shareRatioRaw, osmomath.DecPrecision)
		if i == 0 || shareRatio.LT(minShareRatio) {
			minShareRatio = shareRatio
		}
		if i == 0 || shareRatio.GT(maxShareRatio) {
			maxShareRatio = shareRatio
		}
		coinShareRatios[i] = shareRatio
	}

	if minShareRatio.GTE(math.LegacyMaxSortableDec) {
		return osmomath.ZeroInt(), sdk.Coins{}, types.ErrInvalidMathApprox
	}

	// If minShareRatio truncated to zero, no exact-ratio shares can be minted;
	// return all input coins as remCoins so no coin is dropped for 0 shares.
	if minShareRatio.IsZero() {
		return osmomath.ZeroInt(), sdk.NewCoins(tokensIn...), nil
	}

	// Guard minShareRatio * totalShares against 315-bit LegacyDec and 256-bit Int overflow.
	totalSharesProd := new(big.Int).Mul(minShareRatio.BigInt(), totalShares.BigInt())
	if totalSharesProd.BitLen() > legacyDecMaxBitLen {
		return osmomath.ZeroInt(), sdk.Coins{}, types.ErrInvalidMathApprox
	}
	// Critically round down (floor) so returned LP shares are always <= % liquidity added.
	numSharesBig := new(big.Int).Quo(totalSharesProd, legacyDecPrecision)
	if numSharesBig.BitLen() > sdkIntMaxBitLen || new(big.Int).Add(totalShares.BigInt(), numSharesBig).BitLen() > sdkIntMaxBitLen {
		return osmomath.ZeroInt(), sdk.Coins{}, types.ErrInvalidMathApprox
	}
	numShares = osmomath.NewIntFromBigInt(numSharesBig)
	if numShares.IsZero() {
		return osmomath.ZeroInt(), sdk.NewCoins(tokensIn...), nil
	}

	remCoins = sdk.Coins{}
	// if we have multiple share values, calculate remainingCoins
	if !minShareRatio.Equal(maxShareRatio) {
		remCoins = make(sdk.Coins, 0, len(tokensIn))
		// we have to calculate remCoins
		for i, coin := range tokensIn {
			// if coinShareRatios[i] == minShareRatio, no remainder
			if coinShareRatios[i].Equal(minShareRatio) {
				continue
			}

			poolBal := poolLiquidity.AmountOfNoDenomValidation(coin.Denom)
			usedProd := new(big.Int).Mul(minShareRatio.BigInt(), poolBal.BigInt())
			if usedProd.BitLen() > legacyDecMaxBitLen {
				return osmomath.ZeroInt(), sdk.Coins{}, types.ErrInvalidMathApprox
			}
			usedBig, usedRem := new(big.Int).QuoRem(usedProd, legacyDecPrecision, new(big.Int))
			if usedRem.Sign() > 0 {
				usedBig.Add(usedBig, bigOne)
			}
			if usedBig.BitLen() > sdkIntMaxBitLen || usedBig.Cmp(coin.Amount.BigInt()) > 0 {
				return osmomath.ZeroInt(), sdk.Coins{}, types.ErrInvalidMathApprox
			}
			usedAmount := osmomath.NewIntFromBigInt(usedBig)
			newAmt := coin.Amount.Sub(usedAmount)
			// if newAmt is non-zero, add to RemCoins. (It could be zero due to rounding)
			if !newAmt.IsZero() {
				if newAmt.IsPositive() && (len(remCoins) == 0 || remCoins[len(remCoins)-1].Denom < coin.Denom) {
					remCoins = append(remCoins, sdk.Coin{Denom: coin.Denom, Amount: newAmt})
				} else {
					remCoins = remCoins.Add(sdk.Coin{Denom: coin.Denom, Amount: newAmt})
				}
			}
		}
	}

	return numShares, remCoins, nil
}

// We binary search a number of LP shares, s.t. if we exited the pool with the updated liquidity,
// and swapped all the tokens back to the input denom, we'd get the same amount. (under 0 spread factor)
// Thanks to CFMM path-independence, we can estimate slippage with these swaps to be sure to get the right numbers here.
// (by path-independence, swap all of B -> A, and then swap all of C -> A will yield same amount of A, regardless
// of order and interleaving)
//
// This implementation requires each of pool.GetTotalPoolLiquidity, pool.ExitPool, and pool.SwapExactAmountIn
// to not update or read from state, and instead only do updates based upon the pool struct.
func BinarySearchSingleAssetJoin(
	pool types.CFMMPoolI,
	tokenIn sdk.Coin,
	poolWithAddedLiquidityAndShares func(newLiquidity sdk.Coin, newShares osmomath.Int) types.CFMMPoolI,
) (numLPShares osmomath.Int, err error) {
	// use dummy context
	ctx := sdk.Context{}
	// should be guaranteed to converge if above 256 since osmomath.Int has 256 bits
	maxIterations := 300
	// upperbound of number of LP shares = existingShares * tokenIn.Amount / pool.totalLiquidity.AmountOf(tokenIn.Denom)
	existingTokenLiquidity := pool.GetTotalPoolLiquidity(ctx).AmountOf(tokenIn.Denom)
	existingLPShares := pool.GetTotalShares()
	LPShareUpperBound := existingLPShares.Mul(tokenIn.Amount).ToLegacyDec().QuoInt(existingTokenLiquidity).Ceil().TruncateInt()
	LPShareLowerBound := osmomath.ZeroInt()

	// Creates a pool with tokenIn liquidity added, where it created `sharesIn` number of shares.
	// Returns how many tokens you'd get, if you then exited all of `sharesIn` for tokenIn.Denom
	estimateCoinOutGivenShares := func(sharesIn osmomath.Int) (tokenOut osmomath.Int, err error) {
		// new pool with added liquidity & LP shares, which we can mutate.
		poolWithUpdatedLiquidity := poolWithAddedLiquidityAndShares(tokenIn, sharesIn)
		swapToDenom := tokenIn.Denom
		// so now due to correctness of exitPool, we exitPool and swap all remaining assets to base asset
		exitFee := osmomath.ZeroDec()
		exitedCoins, err := poolWithUpdatedLiquidity.ExitPool(ctx, sharesIn, exitFee)
		if err != nil {
			return osmomath.Int{}, err
		}

		return SwapAllCoinsToSingleAsset(poolWithUpdatedLiquidity, ctx, exitedCoins, swapToDenom, osmomath.ZeroDec())
	}

	// We accept an additive tolerance of 1 LP share error and round down
	errTolerance := osmomath.ErrTolerance{AdditiveTolerance: osmomath.OneDec(), MultiplicativeTolerance: osmomath.Dec{}, RoundingDir: osmomath.RoundDown}

	numLPShares, err = osmomath.BinarySearch(
		estimateCoinOutGivenShares,
		LPShareLowerBound, LPShareUpperBound, tokenIn.Amount, errTolerance, maxIterations)
	if err != nil {
		return osmomath.Int{}, err
	}

	return numLPShares, nil
}

// SwapAllCoinsToSingleAsset iterates through each token in the input set and trades it against the same pool sequentially
func SwapAllCoinsToSingleAsset(pool types.CFMMPoolI, ctx sdk.Context, inTokens sdk.Coins, swapToDenom string,
	spreadFactor osmomath.Dec,
) (osmomath.Int, error) {
	tokenOutAmt := inTokens.AmountOfNoDenomValidation(swapToDenom)
	for _, coin := range inTokens {
		if coin.Denom == swapToDenom {
			continue
		}
		tokenOut, err := pool.SwapOutAmtGivenIn(ctx, sdk.NewCoins(coin), swapToDenom, spreadFactor)
		if err != nil {
			return osmomath.Int{}, err
		}
		tokenOutAmt = tokenOutAmt.Add(tokenOut.Amount)
	}
	return tokenOutAmt, nil
}
