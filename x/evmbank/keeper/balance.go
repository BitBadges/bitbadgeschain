package keeper

import (
	"context"
	"fmt"

	errorsmod "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	evmtypes "github.com/cosmos/evm/x/vm/types"

	"github.com/bitbadges/bitbadgeschain/x/evmbank/types"
)

// GetBalance returns the total balance (including locked funds) for addr.
// For the extended denom on a non-18-decimal chain, it returns
// bank(integerDenom) * ConversionFactor + fractional(addr).
// For the reserve module account itself, extended balance is always 0 so
// backing coins are never double-counted.
func (k Keeper) GetBalance(goCtx context.Context, addr sdk.AccAddress, denom string) sdk.Coin {
	if types.IsExtendedDenomSameAsIntegerDenom() || denom != types.ExtendedCoinDenom() {
		return k.bk.GetBalance(goCtx, addr, denom)
	}
	if k.isReserveAddress(addr) {
		return sdk.NewCoin(denom, sdkmath.ZeroInt())
	}

	ctx := sdk.UnwrapSDKContext(goCtx)
	intBal := k.bk.GetBalance(ctx, addr, types.IntegerCoinDenom()).Amount
	fracBal := k.GetFractionalBalance(ctx, addr)
	return sdk.NewCoin(denom, intBal.Mul(types.ConversionFactor()).Add(fracBal))
}

// SpendableCoin returns the spendable (unlocked) balance for addr.
// Vesting-locked integer coins remain excluded when projecting to extended units.
func (k Keeper) SpendableCoin(goCtx context.Context, addr sdk.AccAddress, denom string) sdk.Coin {
	if types.IsExtendedDenomSameAsIntegerDenom() || denom != types.ExtendedCoinDenom() {
		return k.bk.SpendableCoin(goCtx, addr, denom)
	}
	if k.isReserveAddress(addr) {
		return sdk.NewCoin(denom, sdkmath.ZeroInt())
	}

	ctx := sdk.UnwrapSDKContext(goCtx)
	intSpendable := k.bk.SpendableCoin(ctx, addr, types.IntegerCoinDenom()).Amount
	fracBal := k.GetFractionalBalance(ctx, addr)
	return sdk.NewCoin(denom, intSpendable.Mul(types.ConversionFactor()).Add(fracBal))
}

// LockedCoins returns the account's locked coins with the EVM integer denom
// scaled into extended units. x/vm adds LockedCoins(addr).AmountOf(evmDenom)
// directly to the 18-decimal spendable balance without scaling it, so on a
// non-18-decimal chain it must be scaled here.
func (k Keeper) LockedCoins(goCtx context.Context, addr sdk.AccAddress) sdk.Coins {
	locked := k.bk.LockedCoins(goCtx, addr)
	if types.IsExtendedDenomSameAsIntegerDenom() {
		return locked
	}
	integerDenom := types.IntegerCoinDenom()
	amt := locked.AmountOf(integerDenom)
	if amt.IsZero() {
		return locked
	}
	return locked.
		Sub(sdk.NewCoin(integerDenom, amt)).
		Add(sdk.NewCoin(integerDenom, amt.Mul(types.ConversionFactor())))
}

// UncheckedSetBalance sets addr's balance to amt.
//
// x/vm v0.7 commits dirty StateDB accounts via UncheckedSetBalance in the
// extended denom. Forwarding that directly to x/bank would create unbacked
// extended-denom entries that nothing reads. Instead, extended-denom writes are
// applied atomically as a delta minted or burned through evmtypes.ModuleName so
// x/bank integer coins plus the fractional store stay the sole source of truth.
func (k Keeper) UncheckedSetBalance(goCtx context.Context, addr sdk.AccAddress, amt sdk.Coin) error {
	if addr.Empty() {
		return errorsmod.Wrap(sdkerrors.ErrInvalidAddress, "address cannot be empty")
	}
	if amt.Amount.IsNil() || amt.Amount.IsNegative() {
		return fmt.Errorf("cannot set nil or negative balance %s for %s", amt, addr)
	}
	if k.isReserveAddress(addr) {
		return errorsmod.Wrapf(sdkerrors.ErrUnauthorized, "module account %s balance cannot be set directly", types.ModuleName)
	}
	if types.IsExtendedDenomSameAsIntegerDenom() || amt.Denom != types.ExtendedCoinDenom() {
		return k.bk.UncheckedSetBalance(goCtx, addr, amt)
	}

	ctx := sdk.UnwrapSDKContext(goCtx)
	current := k.GetBalance(ctx, addr, amt.Denom).Amount
	delta := amt.Amount.Sub(current)
	if delta.IsZero() {
		return nil
	}

	// Branch with CacheContext so failures discard cleanly without leaking
	// minted coins into evm, while commits write directly into the current
	// snapshotmulti layer in O(1) depth (still revertible by outer EVM snapshots).
	cacheCtx, writeCache := ctx.CacheContext()

	evmAddr := k.ak.GetModuleAddress(evmtypes.ModuleName)
	isEVMModule := len(evmAddr) > 0 && addr.Equals(evmAddr)

	switch delta.Sign() {
	case 1:
		coins := sdk.NewCoins(sdk.NewCoin(amt.Denom, delta))
		if err := k.MintCoins(cacheCtx, evmtypes.ModuleName, coins); err != nil {
			return err
		}
		if !isEVMModule {
			if err := k.SendCoinsFromModuleToAccount(cacheCtx, evmtypes.ModuleName, addr, coins); err != nil {
				return err
			}
		}
	case -1:
		coins := sdk.NewCoins(sdk.NewCoin(amt.Denom, delta.Neg()))
		if !isEVMModule {
			if err := k.SendCoinsFromAccountToModule(cacheCtx, addr, evmtypes.ModuleName, coins); err != nil {
				return err
			}
		}
		if err := k.BurnCoins(cacheCtx, evmtypes.ModuleName, coins); err != nil {
			return err
		}
	}

	writeCache()
	return nil
}
