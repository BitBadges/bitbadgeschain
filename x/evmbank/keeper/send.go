package keeper

import (
	"context"
	"errors"
	"fmt"

	errorsmod "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"

	"github.com/bitbadges/bitbadgeschain/x/evmbank/types"
)

// IsSendEnabledCoins checks send-enabled policy for every coin, mapping the
// extended denom to the underlying integer denom.
func (k Keeper) IsSendEnabledCoins(ctx context.Context, coins ...sdk.Coin) error {
	for _, coin := range coins {
		if !k.IsSendEnabledCoin(ctx, coin) {
			return banktypes.ErrSendDisabled.Wrapf("%s transfers are currently disabled", coin.Denom)
		}
	}
	return nil
}

// IsSendEnabledCoin checks x/bank's send-enabled policy, mapping the extended
// denom onto the base integer denom without reading coin.Amount (nil/negative safe).
func (k Keeper) IsSendEnabledCoin(ctx context.Context, coin sdk.Coin) bool {
	if !types.IsExtendedDenomSameAsIntegerDenom() && coin.Denom == types.ExtendedCoinDenom() {
		return k.bk.IsSendEnabledCoin(ctx, sdk.Coin{Denom: types.IntegerCoinDenom(), Amount: sdkmath.ZeroInt()})
	}
	return k.bk.IsSendEnabledCoin(ctx, coin)
}

// SendCoins transfers amt from fromAddr to toAddr. Any extended-denom component
// is routed through the fractional reserve layer; all other denoms pass through
// to x/bank. Mixed multi-denom sends execute inside a CacheContext branch so a
// failure in one component rolls back the other cleanly in O(1) snapshot depth.
func (k Keeper) SendCoins(goCtx context.Context, from, to sdk.AccAddress, amt sdk.Coins) error {
	if from.Empty() || to.Empty() {
		return errorsmod.Wrap(sdkerrors.ErrInvalidAddress, "sender and recipient addresses cannot be empty")
	}
	if !amt.IsValid() {
		return errorsmod.Wrap(sdkerrors.ErrInvalidCoins, amt.String())
	}
	if k.isReserveAddress(from) || k.isReserveAddress(to) {
		return errorsmod.Wrapf(sdkerrors.ErrUnauthorized, "module account %s is reserved and cannot participate in transfers", types.ModuleName)
	}
	if amt.Empty() {
		return nil
	}
	if types.IsExtendedDenomSameAsIntegerDenom() {
		return k.bk.SendCoins(goCtx, from, to, amt)
	}

	ctx := sdk.UnwrapSDKContext(goCtx)
	extDenom := types.ExtendedCoinDenom()
	extAmt := amt.AmountOf(extDenom)

	passthrough := amt
	if extAmt.IsPositive() {
		passthrough = amt.Sub(sdk.NewCoin(extDenom, extAmt))
	}

	if !passthrough.Empty() && extAmt.IsPositive() {
		cacheCtx, writeCache := ctx.CacheContext()

		if err := k.bk.SendCoins(cacheCtx, from, to, passthrough); err != nil {
			return err
		}
		if err := k.sendExtendedCoins(cacheCtx, from, to, extAmt); err != nil {
			return err
		}
		writeCache()
		return nil
	}

	if !passthrough.Empty() {
		return k.bk.SendCoins(ctx, from, to, passthrough)
	}
	return k.sendExtendedCoins(ctx, from, to, extAmt)
}

// sendExtendedCoins transfers amt extended units from `from` to `to`, keeping
// the reserve invariant sum(fractional) + remainder == reserve * factor intact.
func (k Keeper) sendExtendedCoins(ctx sdk.Context, from, to sdk.AccAddress, amt sdkmath.Int) error {
	if k.isReserveAddress(from) || k.isReserveAddress(to) {
		return errorsmod.Wrapf(sdkerrors.ErrUnauthorized, "module account %s is reserved and cannot participate in transfers", types.ModuleName)
	}

	// Self-transfer must verify spendable funds without mutating fractional
	// balances (otherwise writing from then to would clobber the subtraction).
	if from.Equals(to) {
		spendable := k.SpendableCoin(ctx, from, types.ExtendedCoinDenom())
		if spendable.Amount.LT(amt) {
			return k.insufficientFundsError(ctx, from, amt)
		}
		return nil
	}

	factor := types.ConversionFactor()
	intDenom := types.IntegerCoinDenom()

	senderFrac := k.GetFractionalBalance(ctx, from)
	recipientFrac := k.GetFractionalBalance(ctx, to)

	integerAmt := amt.Quo(factor)
	fractionalAmt := amt.Mod(factor)

	senderNewFrac, needsBorrow := subFractional(senderFrac, fractionalAmt, factor)
	recipientNewFrac, needsCarry := addFractional(recipientFrac, fractionalAmt, factor)

	// Upfront spendable integer check guarantees fail-before-mutate atomicity
	// and strictly enforces vesting/locked coin limits.
	neededInt := integerAmt
	if needsBorrow {
		neededInt = neededInt.AddRaw(1)
	}
	if k.bk.SpendableCoin(ctx, from, intDenom).Amount.LT(neededInt) {
		return k.insufficientFundsError(ctx, from, amt)
	}

	// Case 1: sender borrows 1 and recipient carries 1 -> net reserve delta is 0,
	// fold directly into the integer transfer from -> to.
	if needsBorrow && needsCarry {
		integerAmt = integerAmt.AddRaw(1)
	}

	needsTwoBankOps := integerAmt.IsPositive() && (needsBorrow != needsCarry)
	execCtx := ctx
	var writeCache func()
	if needsTwoBankOps {
		execCtx, writeCache = ctx.CacheContext()
	}

	if integerAmt.IsPositive() {
		transfer := sdk.NewCoins(sdk.NewCoin(intDenom, integerAmt))
		if err := k.bk.SendCoins(execCtx, from, to, transfer); err != nil {
			return k.rewriteInsufficientFunds(ctx, from, amt, err)
		}
	}

	// Case 2: sender borrows 1 without recipient carry -> sender deposits 1 integer
	// coin into the reserve to back the newly created fractional balance.
	if needsBorrow && !needsCarry {
		borrow := sdk.NewCoins(sdk.NewCoin(intDenom, sdkmath.OneInt()))
		if err := k.bk.SendCoinsFromAccountToModule(withInternalReserveOp(execCtx), from, types.ModuleName, borrow); err != nil {
			return k.rewriteInsufficientFunds(ctx, from, amt, err)
		}
	}

	// Case 3: recipient carries 1 without sender borrow -> reserve releases 1
	// integer coin to recipient. Use SendCoins directly so SendCoins semantics
	// do not apply BlockedAddr checks to legitimate module recipients.
	if !needsBorrow && needsCarry {
		carry := sdk.NewCoins(sdk.NewCoin(intDenom, sdkmath.OneInt()))
		if err := k.bk.SendCoins(withInternalReserveOp(execCtx), k.reserveAddress(), to, carry); err != nil {
			panic(fmt.Errorf("reserve insolvent while carrying fractional coin to %s: %w", to, err))
		}
	}

	if !senderNewFrac.Equal(senderFrac) {
		k.SetFractionalBalance(execCtx, from, senderNewFrac)
		types.EmitEventFractionalBalanceChange(execCtx, from, senderFrac, senderNewFrac)
	}
	if !recipientNewFrac.Equal(recipientFrac) {
		k.SetFractionalBalance(execCtx, to, recipientNewFrac)
		types.EmitEventFractionalBalanceChange(execCtx, to, recipientFrac, recipientNewFrac)
	}

	if writeCache != nil {
		writeCache()
	}
	return nil
}

// SendCoinsFromAccountToModule transfers coins from a regular account to a
// module account, forbidding transfers into the reserve module account.
func (k Keeper) SendCoinsFromAccountToModule(
	goCtx context.Context,
	senderAddr sdk.AccAddress,
	recipientModule string,
	amt sdk.Coins,
) error {
	ctx := sdk.UnwrapSDKContext(goCtx)
	recipientAcc := k.ak.GetModuleAccount(ctx, recipientModule)
	if recipientAcc == nil {
		panic(errorsmod.Wrapf(sdkerrors.ErrUnknownAddress, "module account %s does not exist", recipientModule))
	}
	if recipientModule == types.ModuleName {
		return errorsmod.Wrapf(sdkerrors.ErrUnauthorized, "module account %s is not allowed to receive funds", types.ModuleName)
	}
	return k.SendCoins(ctx, senderAddr, recipientAcc.GetAddress(), amt)
}

// SendCoinsFromModuleToAccount transfers coins from a module account to a
// regular account, enforcing BlockedAddr and protecting the reserve account.
func (k Keeper) SendCoinsFromModuleToAccount(
	goCtx context.Context,
	senderModule string,
	recipientAddr sdk.AccAddress,
	amt sdk.Coins,
) error {
	ctx := sdk.UnwrapSDKContext(goCtx)
	senderAddr := k.ak.GetModuleAddress(senderModule)
	if senderAddr == nil {
		panic(errorsmod.Wrapf(sdkerrors.ErrUnknownAddress, "module account %s does not exist", senderModule))
	}
	if senderModule == types.ModuleName {
		return errorsmod.Wrapf(sdkerrors.ErrUnauthorized, "module account %s is not allowed to send funds", types.ModuleName)
	}
	if k.BlockedAddr(recipientAddr) {
		return errorsmod.Wrapf(sdkerrors.ErrUnauthorized, "%s is not allowed to receive funds", recipientAddr)
	}
	return k.SendCoins(ctx, senderAddr, recipientAddr, amt)
}

// SendCoinsFromModuleToModule transfers coins between module accounts,
// forbidding either side from being the reserve module account.
func (k Keeper) SendCoinsFromModuleToModule(
	goCtx context.Context,
	senderModule, recipientModule string,
	amt sdk.Coins,
) error {
	ctx := sdk.UnwrapSDKContext(goCtx)
	senderAddr := k.ak.GetModuleAddress(senderModule)
	if senderAddr == nil {
		panic(errorsmod.Wrapf(sdkerrors.ErrUnknownAddress, "module account %s does not exist", senderModule))
	}
	recipientAcc := k.ak.GetModuleAccount(ctx, recipientModule)
	if recipientAcc == nil {
		panic(errorsmod.Wrapf(sdkerrors.ErrUnknownAddress, "module account %s does not exist", recipientModule))
	}
	if senderModule == types.ModuleName {
		return errorsmod.Wrapf(sdkerrors.ErrUnauthorized, "module account %s is not allowed to send funds", types.ModuleName)
	}
	if recipientModule == types.ModuleName {
		return errorsmod.Wrapf(sdkerrors.ErrUnauthorized, "module account %s is not allowed to receive funds", types.ModuleName)
	}
	return k.SendCoins(ctx, senderAddr, recipientAcc.GetAddress(), amt)
}

func subFractional(current, delta, factor sdkmath.Int) (sdkmath.Int, bool) {
	if current.IsNegative() || current.GTE(factor) {
		panic(fmt.Errorf("current fractional balance %s out of [0, %s)", current, factor))
	}
	if delta.IsNegative() || delta.GTE(factor) {
		panic(fmt.Errorf("fractional delta %s out of [0, %s)", delta, factor))
	}
	next := current.Sub(delta)
	if next.IsNegative() {
		return next.Add(factor), true
	}
	return next, false
}

func addFractional(current, delta, factor sdkmath.Int) (sdkmath.Int, bool) {
	if current.IsNegative() || current.GTE(factor) {
		panic(fmt.Errorf("current fractional balance %s out of [0, %s)", current, factor))
	}
	if delta.IsNegative() || delta.GTE(factor) {
		panic(fmt.Errorf("fractional delta %s out of [0, %s)", delta, factor))
	}
	next := current.Add(delta)
	if next.GTE(factor) {
		return next.Sub(factor), true
	}
	return next, false
}

func (k Keeper) insufficientFundsError(ctx sdk.Context, addr sdk.AccAddress, needed sdkmath.Int) error {
	extDenom := types.ExtendedCoinDenom()
	spendable := k.SpendableCoin(ctx, addr, extDenom)
	return errorsmod.Wrapf(
		sdkerrors.ErrInsufficientFunds,
		"spendable balance %s is smaller than %s",
		sdk.Coins{spendable},
		sdk.NewCoin(extDenom, needed),
	)
}

func (k Keeper) rewriteInsufficientFunds(ctx sdk.Context, addr sdk.AccAddress, needed sdkmath.Int, err error) error {
	if !errors.Is(err, sdkerrors.ErrInsufficientFunds) {
		return err
	}
	return k.insufficientFundsError(ctx, addr, needed)
}
