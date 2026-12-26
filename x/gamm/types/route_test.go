package types_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	"github.com/bitbadges/bitbadgeschain/x/gamm/types"
	poolmanagertypes "github.com/bitbadges/bitbadgeschain/x/poolmanager/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

func TestSwapRoutesValidateMaxRoutes(t *testing.T) {
	makeInRoutes := func(n int) types.SwapAmountInRoutes {
		routes := make(types.SwapAmountInRoutes, n)
		for i := range routes {
			routes[i] = poolmanagertypes.SwapAmountInRoute{
				PoolId:        uint64(i + 1),
				TokenOutDenom: "uatom",
			}
		}
		return routes
	}

	makeOutRoutes := func(n int) types.SwapAmountOutRoutes {
		routes := make(types.SwapAmountOutRoutes, n)
		for i := range routes {
			routes[i] = poolmanagertypes.SwapAmountOutRoute{
				PoolId:       uint64(i + 1),
				TokenInDenom: "uatom",
			}
		}
		return routes
	}

	require.ErrorIs(t, makeInRoutes(0).Validate(), types.ErrEmptyRoutes)
	require.NoError(t, makeInRoutes(1).Validate())
	require.NoError(t, makeInRoutes(poolmanagertypes.MaxRoutes).Validate())
	require.Error(t, makeInRoutes(poolmanagertypes.MaxRoutes+1).Validate())

	require.ErrorIs(t, makeOutRoutes(0).Validate(), types.ErrEmptyRoutes)
	require.NoError(t, makeOutRoutes(1).Validate())
	require.NoError(t, makeOutRoutes(poolmanagertypes.MaxRoutes).Validate())
	require.Error(t, makeOutRoutes(poolmanagertypes.MaxRoutes+1).Validate())

	sender := sdk.AccAddress([]byte("addr1---------------")).String()

	msgInValid := types.MsgSwapExactAmountIn{
		Sender:            sender,
		Routes:            makeInRoutes(poolmanagertypes.MaxRoutes),
		TokenIn:           sdk.NewInt64Coin("uosmo", 100),
		TokenOutMinAmount: osmomath.OneInt(),
	}
	require.NoError(t, msgInValid.ValidateBasic())

	msgInTooMany := msgInValid
	msgInTooMany.Routes = makeInRoutes(poolmanagertypes.MaxRoutes + 1)
	require.Error(t, msgInTooMany.ValidateBasic())

	msgInIBCValid := types.MsgSwapExactAmountInWithIBCTransfer{
		Sender:            sender,
		Routes:            makeInRoutes(poolmanagertypes.MaxRoutes),
		TokenIn:           sdk.NewInt64Coin("uosmo", 100),
		TokenOutMinAmount: osmomath.OneInt(),
	}
	require.NoError(t, msgInIBCValid.ValidateBasic())

	msgInIBCTooMany := msgInIBCValid
	msgInIBCTooMany.Routes = makeInRoutes(poolmanagertypes.MaxRoutes + 1)
	require.Error(t, msgInIBCTooMany.ValidateBasic())

	msgOutValid := types.MsgSwapExactAmountOut{
		Sender:           sender,
		Routes:           makeOutRoutes(poolmanagertypes.MaxRoutes),
		TokenOut:         sdk.NewInt64Coin("uosmo", 100),
		TokenInMaxAmount: osmomath.NewInt(1000),
	}
	require.NoError(t, msgOutValid.ValidateBasic())

	msgOutTooMany := msgOutValid
	msgOutTooMany.Routes = makeOutRoutes(poolmanagertypes.MaxRoutes + 1)
	require.Error(t, msgOutTooMany.ValidateBasic())
}
