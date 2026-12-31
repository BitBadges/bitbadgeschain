package keeper

import (
	"context"
	"errors"
	"fmt"

	errorsmod "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	"github.com/cosmos/cosmos-sdk/codec"
	"github.com/cosmos/cosmos-sdk/store/v2/prefix"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	cmn "github.com/cosmos/evm/precompiles/common"
	erc20types "github.com/cosmos/evm/x/erc20/types"
	evmtypes "github.com/cosmos/evm/x/vm/types"

	"github.com/bitbadges/bitbadgeschain/x/evmbank/types"
)

// Compile-time interface assertions. Keeper deliberately does NOT embed
// bankkeeper.Keeper (or any concrete keeper) so any new BankKeeper method added
// in a future cosmos/evm release fails compilation loudly instead of silently
// forwarding extended-denom writes to raw x/bank.
var (
	_ evmtypes.BankKeeper   = Keeper{}
	_ evmtypes.BankKeeper   = (*Keeper)(nil)
	_ erc20types.BankKeeper = Keeper{}
	_ erc20types.BankKeeper = (*Keeper)(nil)
	_ cmn.BankKeeper        = Keeper{}
	_ cmn.BankKeeper        = (*Keeper)(nil)
	_ authtypes.BankKeeper  = Keeper{}
	_ authtypes.BankKeeper  = (*Keeper)(nil)
)

// Keeper bridges the 9-decimal Cosmos bank denom (ubadge) and the 18-decimal
// EVM extended denom (abadge) by storing sub-integer fractional balances in its
// own KVStore backed 1:1 by whole integer coins held in the "precisebank"
// module reserve account.
type Keeper struct {
	cdc      codec.BinaryCodec
	storeKey storetypes.StoreKey
	bk       types.BankKeeper
	ak       types.AccountKeeper
}

// NewKeeper creates a new EVM bank adapter keeper.
func NewKeeper(
	cdc codec.BinaryCodec,
	storeKey storetypes.StoreKey,
	bk types.BankKeeper,
	ak types.AccountKeeper,
) Keeper {
	return Keeper{
		cdc:      cdc,
		storeKey: storeKey,
		bk:       bk,
		ak:       ak,
	}
}

func (k Keeper) reserveAddress() sdk.AccAddress {
	return k.ak.GetModuleAddress(types.ModuleName)
}

func (k Keeper) isReserveAddress(addr sdk.AccAddress) bool {
	reserve := k.reserveAddress()
	return len(reserve) > 0 && addr.Equals(reserve)
}

// ----------------------------------------------------------------------------
// KVStore accessors (byte-for-byte compatible with x/precisebank state layout)
// ----------------------------------------------------------------------------

// GetFractionalBalance returns the stored sub-integer balance for addr, or 0
// when addr is empty or no entry is present.
func (k Keeper) GetFractionalBalance(ctx sdk.Context, addr sdk.AccAddress) sdkmath.Int {
	if addr.Empty() {
		return sdkmath.ZeroInt()
	}
	store := prefix.NewStore(ctx.KVStore(k.storeKey), types.FractionalBalancePrefix)
	bz := store.Get(types.FractionalBalanceKey(addr))
	if bz == nil {
		return sdkmath.ZeroInt()
	}
	var bal sdkmath.Int
	if err := bal.Unmarshal(bz); err != nil {
		panic(fmt.Errorf("unmarshal fractional balance: %w", err))
	}
	return bal
}

// SetFractionalBalance writes addr's fractional balance, deleting the key when
// amount is zero so zero-value zombie entries are never stored.
func (k Keeper) SetFractionalBalance(ctx sdk.Context, addr sdk.AccAddress, amount sdkmath.Int) {
	if addr.Empty() {
		panic(errors.New("address cannot be empty"))
	}
	if k.isReserveAddress(addr) {
		panic(fmt.Errorf("cannot set fractional balance for %s reserve module account", types.ModuleName))
	}
	if amount.IsNil() {
		panic(errors.New("fractional balance cannot be nil"))
	}
	if amount.IsZero() {
		k.DeleteFractionalBalance(ctx, addr)
		return
	}
	if err := types.ValidateFractionalAmount(amount); err != nil {
		panic(fmt.Errorf("invalid fractional balance: %w", err))
	}
	bz, err := amount.Marshal()
	if err != nil {
		panic(fmt.Errorf("marshal fractional balance: %w", err))
	}
	store := prefix.NewStore(ctx.KVStore(k.storeKey), types.FractionalBalancePrefix)
	store.Set(types.FractionalBalanceKey(addr), bz)
}

// DeleteFractionalBalance removes addr's fractional balance entry.
func (k Keeper) DeleteFractionalBalance(ctx sdk.Context, addr sdk.AccAddress) {
	if addr.Empty() {
		return
	}
	store := prefix.NewStore(ctx.KVStore(k.storeKey), types.FractionalBalancePrefix)
	store.Delete(types.FractionalBalanceKey(addr))
}

// IterateFractionalBalances visits every stored fractional balance in
// deterministic lexicographical address-byte order.
func (k Keeper) IterateFractionalBalances(
	ctx sdk.Context,
	cb func(address sdk.AccAddress, amount sdkmath.Int) (stop bool),
) {
	store := prefix.NewStore(ctx.KVStore(k.storeKey), types.FractionalBalancePrefix)
	iter := store.Iterator(nil, nil)
	defer iter.Close()

	for ; iter.Valid(); iter.Next() {
		addr := sdk.AccAddress(iter.Key())
		var amount sdkmath.Int
		if err := amount.Unmarshal(iter.Value()); err != nil {
			panic(fmt.Errorf("unmarshal fractional balance: %w", err))
		}
		if cb(addr, amount) {
			break
		}
	}
}

// GetTotalSumFractionalBalances returns the deterministic sum of all stored
// fractional balances.
func (k Keeper) GetTotalSumFractionalBalances(ctx sdk.Context) sdkmath.Int {
	sum := sdkmath.ZeroInt()
	k.IterateFractionalBalances(ctx, func(_ sdk.AccAddress, amount sdkmath.Int) bool {
		sum = sum.Add(amount)
		return false
	})
	return sum
}

// GetRemainderAmount returns the unassigned reserve remainder in [0, factor).
func (k Keeper) GetRemainderAmount(ctx sdk.Context) sdkmath.Int {
	bz := ctx.KVStore(k.storeKey).Get(types.RemainderBalanceKey)
	if bz == nil {
		return sdkmath.ZeroInt()
	}
	var rem sdkmath.Int
	if err := rem.Unmarshal(bz); err != nil {
		panic(fmt.Errorf("unmarshal remainder amount: %w", err))
	}
	return rem
}

// SetRemainderAmount writes the unassigned reserve remainder, deleting the key
// when amount is zero.
func (k Keeper) SetRemainderAmount(ctx sdk.Context, amount sdkmath.Int) {
	if amount.IsNil() {
		panic(errors.New("remainder amount cannot be nil"))
	}
	if amount.IsZero() {
		k.DeleteRemainderAmount(ctx)
		return
	}
	if err := types.ValidateFractionalAmount(amount); err != nil {
		panic(fmt.Errorf("invalid remainder amount: %w", err))
	}
	bz, err := amount.Marshal()
	if err != nil {
		panic(fmt.Errorf("marshal remainder amount: %w", err))
	}
	ctx.KVStore(k.storeKey).Set(types.RemainderBalanceKey, bz)
}

// DeleteRemainderAmount removes the stored remainder key.
func (k Keeper) DeleteRemainderAmount(ctx sdk.Context) {
	ctx.KVStore(k.storeKey).Delete(types.RemainderBalanceKey)
}

// ----------------------------------------------------------------------------
// Explicit BankKeeper interface methods (no struct embedding)
// ----------------------------------------------------------------------------

// BlockedAddr reports whether addr is forbidden from receiving transfers.
// The reserve module account is always treated as blocked even if x/bank's
// blocked map were ever misconfigured.
func (k Keeper) BlockedAddr(addr sdk.AccAddress) bool {
	if k.isReserveAddress(addr) {
		return true
	}
	return k.bk.BlockedAddr(addr)
}

func (k Keeper) GetDenomMetaData(ctx context.Context, denom string) (banktypes.Metadata, bool) {
	return k.bk.GetDenomMetaData(ctx, denom)
}

func (k Keeper) SetDenomMetaData(ctx context.Context, denomMetaData banktypes.Metadata) {
	k.bk.SetDenomMetaData(ctx, denomMetaData)
}

func (k Keeper) GetSupply(ctx context.Context, denom string) sdk.Coin {
	return k.bk.GetSupply(ctx, denom)
}

func (k Keeper) IterateTotalSupply(ctx context.Context, cb func(coin sdk.Coin) bool) {
	k.bk.IterateTotalSupply(ctx, cb)
}

func (k Keeper) IterateAccountBalances(ctx context.Context, account sdk.AccAddress, cb func(coin sdk.Coin) bool) {
	k.bk.IterateAccountBalances(ctx, account, cb)
}

// SendCoinsFromModuleToAccountVirtual guards against unbacked extended-denom
// virtual transfers on non-18-decimal chains and protects the reserve account.
func (k Keeper) SendCoinsFromModuleToAccountVirtual(
	ctx context.Context,
	senderModule string,
	recipientAddr sdk.AccAddress,
	amt sdk.Coins,
) error {
	if !amt.IsValid() {
		return errorsmod.Wrap(sdkerrors.ErrInvalidCoins, amt.String())
	}
	if senderModule == types.ModuleName || k.isReserveAddress(recipientAddr) {
		return errorsmod.Wrapf(sdkerrors.ErrUnauthorized, "module account %s cannot participate in virtual transfers", types.ModuleName)
	}
	if !types.IsExtendedDenomSameAsIntegerDenom() && amt.AmountOf(types.ExtendedCoinDenom()).IsPositive() {
		return errorsmod.Wrapf(sdkerrors.ErrInvalidCoins, "virtual transfer of extended denom %s is unsupported on non-18-decimal chains", types.ExtendedCoinDenom())
	}
	return k.bk.SendCoinsFromModuleToAccountVirtual(ctx, senderModule, recipientAddr, amt)
}

// SendCoinsFromAccountToModuleVirtual guards against unbacked extended-denom
// virtual transfers on non-18-decimal chains and protects the reserve account.
func (k Keeper) SendCoinsFromAccountToModuleVirtual(
	ctx context.Context,
	senderAddr sdk.AccAddress,
	recipientModule string,
	amt sdk.Coins,
) error {
	if !amt.IsValid() {
		return errorsmod.Wrap(sdkerrors.ErrInvalidCoins, amt.String())
	}
	if recipientModule == types.ModuleName || k.isReserveAddress(senderAddr) {
		return errorsmod.Wrapf(sdkerrors.ErrUnauthorized, "module account %s cannot participate in virtual transfers", types.ModuleName)
	}
	if !types.IsExtendedDenomSameAsIntegerDenom() && amt.AmountOf(types.ExtendedCoinDenom()).IsPositive() {
		return errorsmod.Wrapf(sdkerrors.ErrInvalidCoins, "virtual transfer of extended denom %s is unsupported on non-18-decimal chains", types.ExtendedCoinDenom())
	}
	return k.bk.SendCoinsFromAccountToModuleVirtual(ctx, senderAddr, recipientModule, amt)
}
