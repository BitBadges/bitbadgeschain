package evmbank

import (
	"fmt"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/bitbadges/bitbadgeschain/x/evmbank/keeper"
	"github.com/bitbadges/bitbadgeschain/x/evmbank/types"
)

// InitGenesis validates and loads fractional balances and remainder from gs.
func InitGenesis(
	ctx sdk.Context,
	k keeper.Keeper,
	ak types.AccountKeeper,
	bk types.BankKeeper,
	gs *types.GenesisState,
) {
	if err := gs.Validate(); err != nil {
		panic(fmt.Sprintf("invalid %s genesis state: %s", types.ModuleName, err))
	}

	if ak.GetModuleAccount(ctx, types.ModuleName) == nil {
		panic(fmt.Sprintf("%s module account has not been set", types.ModuleName))
	}

	totalExpected := gs.TotalAmountWithRemainder()
	reserveAddr := ak.GetModuleAddress(types.ModuleName)
	reserveCoin := bk.GetBalance(ctx, reserveAddr, types.IntegerCoinDenom())
	reserveExtended := reserveCoin.Amount.Mul(types.ConversionFactor())

	if !totalExpected.Equal(reserveExtended) {
		if len(gs.Balances) == 0 && gs.Remainder.IsZero() {
			ctx.Logger().Warn(
				"precisebank reserve balance differs from empty default genesis",
				"reserve", reserveCoin.String(),
				"expected", totalExpected.String(),
			)
		} else {
			panic(fmt.Sprintf(
				"%s reserve balance %s (%s %s) does not match genesis total %s %s",
				types.ModuleName,
				reserveCoin,
				reserveExtended, types.ExtendedCoinDenom(),
				totalExpected, types.ExtendedCoinDenom(),
			))
		}
	}

	for _, bal := range gs.Balances {
		addr := sdk.MustAccAddressFromBech32(bal.Address)
		k.SetFractionalBalance(ctx, addr, bal.Amount)
	}
	k.SetRemainderAmount(ctx, gs.Remainder)
}

// ExportGenesis deterministically exports all fractional balances and remainder.
func ExportGenesis(ctx sdk.Context, k keeper.Keeper) *types.GenesisState {
	balances := types.FractionalBalances{}
	k.IterateFractionalBalances(ctx, func(addr sdk.AccAddress, amount sdkmath.Int) bool {
		balances = append(balances, types.NewFractionalBalance(addr.String(), amount))
		return false
	})
	return types.NewGenesisState(balances, k.GetRemainderAmount(ctx))
}
