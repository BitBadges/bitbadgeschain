package keeper

import (
	"context"
	"fmt"

	errorsmod "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"

	"github.com/bitbadges/bitbadgeschain/x/evmbank/types"
)

// MintCoins mints new coins into moduleName, handling any extended-denom
// component through the fractional reserve so raw x/bank never holds abadge.
func (k Keeper) MintCoins(goCtx context.Context, moduleName string, amt sdk.Coins) error {
	ctx := sdk.UnwrapSDKContext(goCtx)
	if moduleName == types.ModuleName {
		panic(errorsmod.Wrapf(sdkerrors.ErrUnauthorized, "module account %s cannot be minted to", moduleName))
	}
	acc := k.ak.GetModuleAccount(ctx, moduleName)
	if acc == nil {
		panic(errorsmod.Wrapf(sdkerrors.ErrUnknownAddress, "module account %s does not exist", moduleName))
	}
	if !acc.HasPermission(authtypes.Minter) {
		panic(errorsmod.Wrapf(sdkerrors.ErrUnauthorized, "module account %s does not have permissions to mint tokens", moduleName))
	}
	if !amt.IsValid() {
		return errorsmod.Wrap(sdkerrors.ErrInvalidCoins, amt.String())
	}
	if amt.Empty() {
		return nil
	}
	if types.IsExtendedDenomSameAsIntegerDenom() {
		return k.bk.MintCoins(ctx, moduleName, amt)
	}

	extDenom := types.ExtendedCoinDenom()
	extAmt := amt.AmountOf(extDenom)
	passthrough := amt
	if extAmt.IsPositive() {
		passthrough = amt.Sub(sdk.NewCoin(extDenom, extAmt))
	}

	if !passthrough.Empty() && extAmt.IsPositive() {
		cacheCtx, writeCache := ctx.CacheContext()

		if err := k.bk.MintCoins(cacheCtx, moduleName, passthrough); err != nil {
			return err
		}
		if err := k.mintExtendedCoin(cacheCtx, moduleName, extAmt); err != nil {
			return err
		}
		writeCache()
		return nil
	}

	if !passthrough.Empty() {
		return k.bk.MintCoins(ctx, moduleName, passthrough)
	}
	return k.mintExtendedCoin(ctx, moduleName, extAmt)
}

func (k Keeper) mintExtendedCoin(ctx sdk.Context, moduleName string, amt sdkmath.Int) error {
	factor := types.ConversionFactor()
	intDenom := types.IntegerCoinDenom()
	moduleAddr := k.ak.GetModuleAddress(moduleName)

	prevFrac := k.GetFractionalBalance(ctx, moduleAddr)
	prevRem := k.GetRemainderAmount(ctx)

	intMint := amt.Quo(factor)
	fracMint := amt.Mod(factor)

	newFrac, carry := addFractional(prevFrac, fracMint, factor)
	newRem, needReserveTopup := subFractional(prevRem, fracMint, factor)

	// Case 4 (carry && needReserveTopup): net reserve delta is 0, mint +1 integer
	// directly to moduleName instead of transferring from reserve and topping up.
	if carry && needReserveTopup {
		intMint = intMint.AddRaw(1)
	}

	needsTwoBankOps := intMint.IsPositive() && (carry != needReserveTopup)
	execCtx := ctx
	var writeCache func()
	if needsTwoBankOps {
		execCtx, writeCache = ctx.CacheContext()
	}

	// Case 3 (carry && !needReserveTopup): remainder covers fracMint; release 1
	// integer coin from reserve -> moduleName. Reserve must always cover this.
	if carry && !needReserveTopup {
		carryCoin := sdk.NewCoins(sdk.NewCoin(intDenom, sdkmath.OneInt()))
		if err := k.bk.SendCoinsFromModuleToModule(withInternalReserveOp(execCtx), types.ModuleName, moduleName, carryCoin); err != nil {
			panic(fmt.Errorf("reserve insolvent while transferring carry to %s: %w", moduleName, err))
		}
	}

	if intMint.IsPositive() {
		if err := k.bk.MintCoins(execCtx, moduleName, sdk.NewCoins(sdk.NewCoin(intDenom, intMint))); err != nil {
			return err
		}
	}

	// Case 2 (!carry && needReserveTopup): mint 1 integer coin into reserve to
	// back the additional fractional balance.
	if !carry && needReserveTopup {
		reserveCoin := sdk.NewCoins(sdk.NewCoin(intDenom, sdkmath.OneInt()))
		if err := k.bk.MintCoins(execCtx, types.ModuleName, reserveCoin); err != nil {
			return fmt.Errorf("mint %s for reserve: %w", reserveCoin, err)
		}
	}

	if !newFrac.Equal(prevFrac) {
		k.SetFractionalBalance(execCtx, moduleAddr, newFrac)
		types.EmitEventFractionalBalanceChange(execCtx, moduleAddr, prevFrac, newFrac)
	}
	if !newRem.Equal(prevRem) {
		k.SetRemainderAmount(execCtx, newRem)
	}
	if writeCache != nil {
		writeCache()
	}
	return nil
}

// BurnCoins burns coins from moduleName, handling any extended-denom component
// through the fractional reserve so raw x/bank never holds abadge.
func (k Keeper) BurnCoins(goCtx context.Context, moduleName string, amt sdk.Coins) error {
	ctx := sdk.UnwrapSDKContext(goCtx)
	if moduleName == types.ModuleName {
		panic(errorsmod.Wrapf(sdkerrors.ErrUnauthorized, "module account %s cannot be burned from", moduleName))
	}
	acc := k.ak.GetModuleAccount(ctx, moduleName)
	if acc == nil {
		panic(errorsmod.Wrapf(sdkerrors.ErrUnknownAddress, "module account %s does not exist", moduleName))
	}
	if !acc.HasPermission(authtypes.Burner) {
		panic(errorsmod.Wrapf(sdkerrors.ErrUnauthorized, "module account %s does not have permissions to burn tokens", moduleName))
	}
	if !amt.IsValid() {
		return errorsmod.Wrap(sdkerrors.ErrInvalidCoins, amt.String())
	}
	if amt.Empty() {
		return nil
	}
	if types.IsExtendedDenomSameAsIntegerDenom() {
		return k.bk.BurnCoins(ctx, moduleName, amt)
	}

	extDenom := types.ExtendedCoinDenom()
	extAmt := amt.AmountOf(extDenom)
	passthrough := amt
	if extAmt.IsPositive() {
		passthrough = amt.Sub(sdk.NewCoin(extDenom, extAmt))
	}

	if !passthrough.Empty() && extAmt.IsPositive() {
		cacheCtx, writeCache := ctx.CacheContext()

		if err := k.bk.BurnCoins(cacheCtx, moduleName, passthrough); err != nil {
			return err
		}
		if err := k.burnExtendedCoin(cacheCtx, moduleName, extAmt); err != nil {
			return err
		}
		writeCache()
		return nil
	}

	if !passthrough.Empty() {
		return k.bk.BurnCoins(ctx, moduleName, passthrough)
	}
	return k.burnExtendedCoin(ctx, moduleName, extAmt)
}

func (k Keeper) burnExtendedCoin(ctx sdk.Context, moduleName string, amt sdkmath.Int) error {
	factor := types.ConversionFactor()
	intDenom := types.IntegerCoinDenom()
	moduleAddr := k.ak.GetModuleAddress(moduleName)

	prevFrac := k.GetFractionalBalance(ctx, moduleAddr)
	prevRem := k.GetRemainderAmount(ctx)

	intBurn := amt.Quo(factor)
	fracBurn := amt.Mod(factor)

	newFrac, needsBorrow := subFractional(prevFrac, fracBurn, factor)
	newRem, overflowingRem := addFractional(prevRem, fracBurn, factor)

	// Upfront spendable integer check guarantees fail-before-mutate atomicity.
	neededInt := intBurn
	if needsBorrow {
		neededInt = neededInt.AddRaw(1)
	}
	if k.bk.SpendableCoin(ctx, moduleAddr, intDenom).Amount.LT(neededInt) {
		return k.insufficientFundsError(ctx, moduleAddr, amt)
	}

	// Case 1 (needsBorrow && overflowingRem): net reserve delta is 0, burn +1
	// integer directly from moduleName.
	if needsBorrow && overflowingRem {
		intBurn = intBurn.AddRaw(1)
	}

	needsTwoBankOps := intBurn.IsPositive() && (needsBorrow != overflowingRem)
	execCtx := ctx
	var writeCache func()
	if needsTwoBankOps {
		execCtx, writeCache = ctx.CacheContext()
	}

	// Burn module's integer coins first so any error aborts before touching reserve.
	if intBurn.IsPositive() {
		if err := k.bk.BurnCoins(execCtx, moduleName, sdk.NewCoins(sdk.NewCoin(intDenom, intBurn))); err != nil {
			return k.rewriteInsufficientFunds(ctx, moduleAddr, amt, err)
		}
	}

	// Case 2 (needsBorrow && !overflowingRem): transfer 1 integer coin from
	// moduleName -> reserve to back the borrowed fractional balance.
	if needsBorrow && !overflowingRem {
		borrow := sdk.NewCoins(sdk.NewCoin(intDenom, sdkmath.OneInt()))
		if err := k.bk.SendCoinsFromModuleToModule(withInternalReserveOp(execCtx), moduleName, types.ModuleName, borrow); err != nil {
			return k.rewriteInsufficientFunds(ctx, moduleAddr, amt, err)
		}
	}

	// Case 3 (!needsBorrow && overflowingRem): remainder reached 1 integer coin,
	// burn 1 integer coin from reserve. Reserve must always cover this.
	if !needsBorrow && overflowingRem {
		reserveBurn := sdk.NewCoins(sdk.NewCoin(intDenom, sdkmath.OneInt()))
		if err := k.bk.BurnCoins(execCtx, types.ModuleName, reserveBurn); err != nil {
			panic(fmt.Errorf("reserve insolvent while burning %s from reserve: %w", reserveBurn, err))
		}
	}

	if !newFrac.Equal(prevFrac) {
		k.SetFractionalBalance(execCtx, moduleAddr, newFrac)
		types.EmitEventFractionalBalanceChange(execCtx, moduleAddr, prevFrac, newFrac)
	}
	if !newRem.Equal(prevRem) {
		k.SetRemainderAmount(execCtx, newRem)
	}
	if writeCache != nil {
		writeCache()
	}
	return nil
}
