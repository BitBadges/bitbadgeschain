package keeper

import (
	"fmt"
	"strings"

	"cosmossdk.io/core/store"
	sdkerrors "cosmossdk.io/errors"
	"cosmossdk.io/log/v2"
	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/x/sendmanager/types"
	"github.com/cosmos/cosmos-sdk/codec"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
)

// AliasDenomPrefix is the hardcoded prefix for tokenization alias denoms.
// Any denom starting with this prefix is routed through the alias router
// instead of x/bank. This is a compile-time constant — no dynamic registration needed.
const AliasDenomPrefix = "badgeslp:"

// MaxAliasRoutingDepth caps nested alias-routing calls to prevent unbounded mutual recursion.
const MaxAliasRoutingDepth = 4

type aliasRoutingDepthKey struct{}

func enterAliasRouting(ctx sdk.Context) (sdk.Context, error) {
	depth := 0
	if v := ctx.Value(aliasRoutingDepthKey{}); v != nil {
		if d, ok := v.(int); ok {
			depth = d
		}
	}
	nextDepth := depth + 1
	if nextDepth > MaxAliasRoutingDepth {
		return ctx, sdkerrors.Wrapf(types.ErrInvalidRequest, "alias routing recursion depth %d exceeds maximum allowed depth %d", nextDepth, MaxAliasRoutingDepth)
	}
	return ctx.WithValue(aliasRoutingDepthKey{}, nextDepth), nil
}

type (
	Keeper struct {
		cdc          codec.BinaryCodec
		storeService store.KVStoreService
		logger       log.Logger
		authority    []byte
		addressCodec interface{} // address.Codec - stored for msg server

		bankKeeper         types.BankKeeper
		distributionKeeper types.DistributionKeeper

		// aliasRouter is the router for badgeslp: prefixed denoms.
		// Set once via SetAliasRouter after both keepers are created.
		// Uses a pointer so value-copies of the Keeper (e.g., via depinject interface
		// satisfaction) share the same router reference.
		aliasRouter *types.AliasDenomRouter
	}
)

func NewKeeper(
	cdc codec.BinaryCodec,
	storeService store.KVStoreService,
	addressCodec interface{}, // address.Codec
	authority []byte,
	bankKeeper types.BankKeeper,
	distributionKeeper types.DistributionKeeper,
) Keeper {
	return Keeper{
		cdc:                cdc,
		storeService:       storeService,
		logger:             log.NewNopLogger(),
		authority:          authority,
		addressCodec:       addressCodec,
		bankKeeper:         bankKeeper,
		distributionKeeper: distributionKeeper,
		aliasRouter:        new(types.AliasDenomRouter), // allocate pointer, nil value inside
	}
}

// SetLogger configures the logger used by the keeper.
func (k *Keeper) SetLogger(logger log.Logger) {
	if logger != nil {
		k.logger = logger
	}
}

// GetAuthority returns the module's authority.
func (k Keeper) GetAuthority() []byte {
	return k.authority
}

// SetAliasRouter sets the alias denom router. Must be called after both keepers are created.
// Uses the shared pointer so all value-copies of the Keeper see the same router.
func (k *Keeper) SetAliasRouter(router types.AliasDenomRouter) {
	*k.aliasRouter = router
}

// RegisterRouter is kept for backward compatibility with existing app.go code.
// It ignores the prefix parameter (hardcoded to badgeslp:) and delegates to SetAliasRouter.
func (k *Keeper) RegisterRouter(prefix string, router types.AliasDenomRouter) error {
	if prefix != AliasDenomPrefix {
		return sdkerrors.Wrapf(types.ErrInvalidRequest, "only prefix %q is supported, got %q", AliasDenomPrefix, prefix)
	}
	k.SetAliasRouter(router)
	return nil
}

// GetRegisteredPrefixes returns the supported prefixes (for backward compatibility).
func (k Keeper) GetRegisteredPrefixes() []string {
	if k.aliasRouter != nil && *k.aliasRouter != nil {
		return []string{AliasDenomPrefix}
	}
	return []string{}
}

// getRouterForDenom checks if the denom starts with the alias prefix and returns the router.
// Resolve against the current context so orphaned bank coins remain spendable.
func (k Keeper) getRouterForDenom(ctx sdk.Context, denom string) (types.AliasDenomRouter, bool) {
	if denom == "" {
		return nil, false
	}
	if strings.HasPrefix(denom, AliasDenomPrefix) && k.aliasRouter != nil && *k.aliasRouter != nil {
		if (*k.aliasRouter).CheckIsAliasDenom(ctx, denom) {
			return *k.aliasRouter, true
		}
	}
	return nil, false
}

// Logger returns a module-specific logger.
func (k Keeper) Logger() log.Logger {
	logger := k.logger
	if logger == nil {
		logger = log.NewNopLogger()
	}
	return logger.With("module", fmt.Sprintf("x/%s", types.ModuleName))
}

// SendCoinWithAliasRouting sends a coin using the appropriate routing (alias denom or bank)
func (k Keeper) SendCoinWithAliasRouting(
	ctx sdk.Context,
	fromAddressAcc sdk.AccAddress,
	toAddressAcc sdk.AccAddress,
	coin *sdk.Coin,
) error {
	return k.sendCoinWithAliasRouting(ctx, fromAddressAcc, toAddressAcc, coin, false)
}

func (k Keeper) sendCoinWithAliasRouting(
	ctx sdk.Context,
	fromAddressAcc sdk.AccAddress,
	toAddressAcc sdk.AccAddress,
	coin *sdk.Coin,
	checkedRecipientAndSendEnabled bool,
) error {
	if coin == nil {
		return sdkerrors.Wrap(types.ErrInvalidRequest, "coin cannot be nil")
	}
	if coin.Denom == "" {
		return sdkerrors.Wrapf(types.ErrInvalidRequest, "coin denom cannot be empty")
	}
	if coin.Amount.IsNil() {
		return sdkerrors.Wrapf(types.ErrInvalidRequest, "coin amount cannot be nil: %s", coin.Denom)
	}
	if err := coin.Validate(); err != nil {
		return sdkerrors.Wrapf(types.ErrInvalidRequest, "invalid coin: %s", err)
	}
	if !coin.Amount.IsPositive() {
		return sdkerrors.Wrapf(types.ErrInvalidRequest, "coin amount must be positive: %s", coin.Denom)
	}

	if !checkedRecipientAndSendEnabled {
		if k.bankKeeper.BlockedAddr(toAddressAcc) {
			return sdkerrors.Wrap(types.ErrInvalidRequest, "recipient is a blocked module account")
		}
		if err := k.bankKeeper.IsSendEnabledCoins(ctx, *coin); err != nil {
			return err
		}
	}

	router, found := k.getRouterForDenom(ctx, coin.Denom)
	if found {
		nextCtx, err := enterAliasRouting(ctx)
		if err != nil {
			return err
		}
		amountUint := sdkmath.NewUintFromBigInt(coin.Amount.BigInt())
		return router.SendNativeTokensViaAliasDenom(nextCtx, fromAddressAcc.String(), toAddressAcc.String(), coin.Denom, amountUint)
	}

	// coin has already passed coin.Validate() and coin.Amount.IsPositive(), so sdk.Coins{*coin}
	// is already canonical without paying sdk.NewCoins's sort + re-validation overhead.
	return k.bankKeeper.SendCoins(ctx, fromAddressAcc, toAddressAcc, sdk.Coins{*coin})
}

// SendCoinsWithAliasRouting sends coins using the appropriate routing (alias denom or bank)
func (k Keeper) SendCoinsWithAliasRouting(
	ctx sdk.Context,
	fromAddressAcc sdk.AccAddress,
	toAddressAcc sdk.AccAddress,
	coins sdk.Coins,
) error {
	if k.bankKeeper.BlockedAddr(toAddressAcc) {
		return sdkerrors.Wrap(types.ErrInvalidRequest, "recipient is a blocked module account")
	}
	if err := k.bankKeeper.IsSendEnabledCoins(ctx, coins...); err != nil {
		return err
	}
	for _, coin := range coins {
		if err := k.sendCoinWithAliasRouting(ctx, fromAddressAcc, toAddressAcc, &coin, true); err != nil {
			return err
		}
	}

	return nil
}

// FundCommunityPoolWithAliasRouting funds the community pool, using alias denom routing if needed
func (k Keeper) FundCommunityPoolWithAliasRouting(
	ctx sdk.Context,
	fromAddressAcc sdk.AccAddress,
	coins sdk.Coins,
) error {
	var moduleAddress string

	for _, coin := range coins {
		if coin.Denom == "" {
			return sdkerrors.Wrapf(types.ErrInvalidRequest, "coin denom cannot be empty")
		}
		if coin.Amount.IsNil() {
			return sdkerrors.Wrapf(types.ErrInvalidRequest, "coin amount cannot be nil: %s", coin.Denom)
		}
		if err := coin.Validate(); err != nil {
			return sdkerrors.Wrapf(types.ErrInvalidRequest, "invalid coin: %s", err)
		}

		router, found := k.getRouterForDenom(ctx, coin.Denom)
		if found {
			if coin.Amount.IsNil() || !coin.Amount.IsPositive() {
				return sdkerrors.Wrapf(types.ErrInvalidRequest, "coin amount must be positive: %s", coin.Denom)
			}
			nextCtx, err := enterAliasRouting(ctx)
			if err != nil {
				return err
			}
			if moduleAddress == "" {
				moduleAddress = authtypes.NewModuleAddress(distrtypes.ModuleName).String()
			}
			amountUint := sdkmath.NewUintFromBigInt(coin.Amount.BigInt())
			err = router.FundCommunityPoolViaAliasDenom(nextCtx, fromAddressAcc.String(), moduleAddress, coin.Denom, amountUint)
			if err != nil {
				return err
			}
			continue
		}

		var singleCoin sdk.Coins
		if !coin.IsZero() {
			singleCoin = sdk.Coins{coin}
		}
		err := k.distributionKeeper.FundCommunityPool(ctx, singleCoin, fromAddressAcc)
		if err != nil {
			return err
		}
	}

	return nil
}

// SpendFromCommunityPoolWithAliasRouting spends from the community pool, using alias denom routing if needed
func (k Keeper) SpendFromCommunityPoolWithAliasRouting(
	ctx sdk.Context,
	toAddressAcc sdk.AccAddress,
	coins sdk.Coins,
) error {
	if k.bankKeeper.BlockedAddr(toAddressAcc) {
		return sdkerrors.Wrap(types.ErrInvalidRequest, "recipient is a blocked module account")
	}

	moduleName := distrtypes.ModuleName
	moduleAddress := authtypes.NewModuleAddress(moduleName)

	for _, coin := range coins {
		if coin.Denom == "" {
			return sdkerrors.Wrapf(types.ErrInvalidRequest, "coin denom cannot be empty")
		}
		if coin.Amount.IsNil() {
			return sdkerrors.Wrapf(types.ErrInvalidRequest, "coin amount cannot be nil: %s", coin.Denom)
		}
		if err := coin.Validate(); err != nil {
			return sdkerrors.Wrapf(types.ErrInvalidRequest, "invalid coin: %s", err)
		}

		router, found := k.getRouterForDenom(ctx, coin.Denom)
		if found {
			if coin.Amount.IsNil() || !coin.Amount.IsPositive() {
				return sdkerrors.Wrapf(types.ErrInvalidRequest, "coin amount must be positive: %s", coin.Denom)
			}
			nextCtx, err := enterAliasRouting(ctx)
			if err != nil {
				return err
			}
			amountUint := sdkmath.NewUintFromBigInt(coin.Amount.BigInt())
			err = router.SpendFromCommunityPoolViaAliasDenom(nextCtx, moduleAddress.String(), toAddressAcc.String(), coin.Denom, amountUint)
			if err != nil {
				return err
			}
			continue
		}

		err := k.distributionKeeper.DistributeFromFeePool(ctx, sdk.NewCoins(coin), toAddressAcc)
		if err != nil {
			return err
		}
	}

	return nil
}

// GetBalanceWithAliasRouting gets the balance for a specific denom, handling alias denom routing
func (k Keeper) GetBalanceWithAliasRouting(ctx sdk.Context, address sdk.AccAddress, denom string) (sdk.Coin, error) {
	if denom == "" {
		return sdk.Coin{}, sdkerrors.Wrapf(types.ErrInvalidRequest, "denom cannot be empty")
	}

	router, found := k.getRouterForDenom(ctx, denom)
	if found {
		return router.GetBalanceWithAliasRouting(ctx, address, denom)
	}

	if err := sdk.ValidateDenom(denom); err != nil {
		return sdk.Coin{}, sdkerrors.Wrapf(types.ErrInvalidRequest, "invalid denom %q: %s", denom, err)
	}

	return k.bankKeeper.GetBalance(ctx, address, denom), nil
}

// IsICS20Compatible checks if a denom is ICS20 compatible (not an alias denom).
// Any badgeslp: prefixed denom is never ICS20 compatible, even if unregistered.
func (k Keeper) IsICS20Compatible(ctx sdk.Context, denom string) bool {
	if denom == "" {
		return true
	}
	if strings.HasPrefix(denom, AliasDenomPrefix) {
		return false
	}
	_, found := k.getRouterForDenom(ctx, denom)
	return !found
}

// StandardName returns the standard name for a denom type
func (k Keeper) StandardName(ctx sdk.Context, denom string) string {
	if denom == "" {
		return "x/bank"
	}
	_, found := k.getRouterForDenom(ctx, denom)
	if found {
		return "x/tokenization"
	}
	return "x/bank"
}

// SendCoinsFromModuleToAccountWithAliasRouting sends coins from a module account to an account
func (k Keeper) SendCoinsFromModuleToAccountWithAliasRouting(
	ctx sdk.Context,
	moduleName string,
	toAddressAcc sdk.AccAddress,
	coins sdk.Coins,
) error {
	if k.bankKeeper.BlockedAddr(toAddressAcc) {
		return sdkerrors.Wrap(types.ErrInvalidRequest, "recipient is a blocked module account")
	}

	moduleAddress := authtypes.NewModuleAddress(moduleName)

	for _, coin := range coins {
		if coin.Denom == "" {
			return sdkerrors.Wrapf(types.ErrInvalidRequest, "coin denom cannot be empty")
		}
		if coin.Amount.IsNil() {
			return sdkerrors.Wrapf(types.ErrInvalidRequest, "coin amount cannot be nil: %s", coin.Denom)
		}
		if err := coin.Validate(); err != nil {
			return sdkerrors.Wrapf(types.ErrInvalidRequest, "invalid coin: %s", err)
		}

		router, found := k.getRouterForDenom(ctx, coin.Denom)
		if found {
			if coin.Amount.IsNil() || !coin.Amount.IsPositive() {
				return sdkerrors.Wrapf(types.ErrInvalidRequest, "coin amount must be positive: %s", coin.Denom)
			}
			nextCtx, err := enterAliasRouting(ctx)
			if err != nil {
				return err
			}
			amountUint := sdkmath.NewUintFromBigInt(coin.Amount.BigInt())
			err = router.SendFromModuleToAccountViaAliasDenom(nextCtx, moduleAddress.String(), toAddressAcc.String(), coin.Denom, amountUint)
			if err != nil {
				return err
			}
			continue
		}

		err := k.bankKeeper.SendCoinsFromModuleToAccount(ctx, moduleName, toAddressAcc, sdk.NewCoins(coin))
		if err != nil {
			return err
		}
	}

	return nil
}

// SendCoinsFromAccountToModuleWithAliasRouting sends coins from an account to a module account
func (k Keeper) SendCoinsFromAccountToModuleWithAliasRouting(
	ctx sdk.Context,
	fromAddressAcc sdk.AccAddress,
	moduleName string,
	coins sdk.Coins,
) error {
	moduleAddress := authtypes.NewModuleAddress(moduleName)

	for _, coin := range coins {
		if coin.Denom == "" {
			return sdkerrors.Wrapf(types.ErrInvalidRequest, "coin denom cannot be empty")
		}
		if coin.Amount.IsNil() {
			return sdkerrors.Wrapf(types.ErrInvalidRequest, "coin amount cannot be nil: %s", coin.Denom)
		}
		if err := coin.Validate(); err != nil {
			return sdkerrors.Wrapf(types.ErrInvalidRequest, "invalid coin: %s", err)
		}

		router, found := k.getRouterForDenom(ctx, coin.Denom)
		if found {
			if coin.Amount.IsNil() || !coin.Amount.IsPositive() {
				return sdkerrors.Wrapf(types.ErrInvalidRequest, "coin amount must be positive: %s", coin.Denom)
			}
			nextCtx, err := enterAliasRouting(ctx)
			if err != nil {
				return err
			}
			amountUint := sdkmath.NewUintFromBigInt(coin.Amount.BigInt())
			err = router.SendFromAccountToModuleViaAliasDenom(nextCtx, fromAddressAcc.String(), moduleAddress.String(), coin.Denom, amountUint)
			if err != nil {
				return err
			}
			continue
		}

		err := k.bankKeeper.SendCoinsFromAccountToModule(ctx, fromAddressAcc, moduleName, sdk.NewCoins(coin))
		if err != nil {
			return err
		}
	}

	return nil
}
