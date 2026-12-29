package cli

import (
	"errors"
	"strconv"
	"strings"

	flag "github.com/spf13/pflag"

	"github.com/bitbadges/bitbadgeschain/x/poolmanager/types"
)

func SwapAmountInRoutes(fs *flag.FlagSet) ([]types.SwapAmountInRoute, error) {
	swapRoutePoolIds, err := fs.GetString(FlagSwapRoutePoolIds)
	if err != nil {
		return nil, err
	}
	swapRoutePoolIdsArray := strings.Split(swapRoutePoolIds, ",")

	swapRouteDenoms, err := fs.GetString(FlagSwapRouteDenoms)
	if err != nil {
		return nil, err
	}
	swapRouteDenomsArray := strings.Split(swapRouteDenoms, ",")

	if len(swapRoutePoolIdsArray) != len(swapRouteDenomsArray) {
		return nil, errors.New("swap route pool ids and denoms mismatch")
	}

	routes := make([]types.SwapAmountInRoute, 0, len(swapRoutePoolIdsArray))
	for index, poolIDStr := range swapRoutePoolIdsArray {
		pID, err := strconv.ParseUint(poolIDStr, 10, 64)
		if err != nil {
			return nil, err
		}
		routes = append(routes, types.SwapAmountInRoute{
			PoolId:        pID,
			TokenOutDenom: swapRouteDenomsArray[index],
		})
	}
	return routes, nil
}

func SwapAmountOutRoutes(fs *flag.FlagSet) ([]types.SwapAmountOutRoute, error) {
	swapRoutePoolIds, err := fs.GetString(FlagSwapRoutePoolIds)
	if err != nil {
		return nil, err
	}
	swapRoutePoolIdsArray := strings.Split(swapRoutePoolIds, ",")

	swapRouteDenoms, err := fs.GetString(FlagSwapRouteDenoms)
	if err != nil {
		return nil, err
	}
	swapRouteDenomsArray := strings.Split(swapRouteDenoms, ",")

	if len(swapRoutePoolIdsArray) != len(swapRouteDenomsArray) {
		return nil, errors.New("swap route pool ids and denoms mismatch")
	}

	routes := make([]types.SwapAmountOutRoute, 0, len(swapRoutePoolIdsArray))
	for index, poolIDStr := range swapRoutePoolIdsArray {
		pID, err := strconv.ParseUint(poolIDStr, 10, 64)
		if err != nil {
			return nil, err
		}
		routes = append(routes, types.SwapAmountOutRoute{
			PoolId:       pID,
			TokenInDenom: swapRouteDenomsArray[index],
		})
	}
	return routes, nil
}
