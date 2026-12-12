package types

import (
	"fmt"
	"strconv"
	"strings"

	sdk "github.com/cosmos/cosmos-sdk/types"
)

const (
	MaxRoutes      = 10
	MaxSplitRoutes = 16
	MaxAffiliates  = 10
)

type SwapAmountInRoutes []SwapAmountInRoute

func (routes SwapAmountInRoutes) Validate() error {
	if len(routes) == 0 {
		return ErrEmptyRoutes
	}
	if len(routes) > MaxRoutes {
		return fmt.Errorf("too many routes: %d exceeds maximum %d", len(routes), MaxRoutes)
	}

	for _, route := range routes {
		err := sdk.ValidateDenom(route.TokenOutDenom)
		if err != nil {
			return err
		}
	}

	return nil
}

func (routes SwapAmountInRoutes) IntermediateDenoms() []string {
	if len(routes) < 2 {
		return nil
	}
	intermediateDenoms := make([]string, 0, len(routes)-1)
	for _, route := range routes[:len(routes)-1] {
		intermediateDenoms = append(intermediateDenoms, route.TokenOutDenom)
	}

	return intermediateDenoms
}

func (routes SwapAmountInRoutes) PoolIds() []uint64 {
	poolIds := make([]uint64, 0, len(routes))
	for _, route := range routes {
		poolIds = append(poolIds, route.PoolId)
	}
	return poolIds
}

func (routes SwapAmountInRoutes) Length() int {
	return len(routes)
}

type SwapAmountOutRoutes []SwapAmountOutRoute

func (routes SwapAmountOutRoutes) Validate() error {
	if len(routes) == 0 {
		return ErrEmptyRoutes
	}
	if len(routes) > MaxRoutes {
		return fmt.Errorf("too many routes: %d exceeds maximum %d", len(routes), MaxRoutes)
	}

	for _, route := range routes {
		err := sdk.ValidateDenom(route.TokenInDenom)
		if err != nil {
			return err
		}
	}

	return nil
}

func (routes SwapAmountOutRoutes) IntermediateDenoms() []string {
	if len(routes) < 2 {
		return nil
	}
	intermediateDenoms := make([]string, 0, len(routes)-1)
	for _, route := range routes[1:] {
		intermediateDenoms = append(intermediateDenoms, route.TokenInDenom)
	}

	return intermediateDenoms
}

func (routes SwapAmountOutRoutes) PoolIds() []uint64 {
	poolIds := make([]uint64, 0, len(routes))
	for _, route := range routes {
		poolIds = append(poolIds, route.PoolId)
	}
	return poolIds
}

func (routes SwapAmountOutRoutes) Length() int {
	return len(routes)
}

func canonicalSwapInRouteKey(route SwapAmountInRoutes) string {
	var sb strings.Builder
	for _, hop := range route {
		sb.WriteString(strconv.FormatUint(hop.PoolId, 10))
		sb.WriteByte(':')
		sb.WriteString(strconv.Itoa(len(hop.TokenOutDenom)))
		sb.WriteByte(':')
		sb.WriteString(hop.TokenOutDenom)
		sb.WriteByte('|')
	}
	return sb.String()
}

func canonicalSwapOutRouteKey(route SwapAmountOutRoutes) string {
	var sb strings.Builder
	for _, hop := range route {
		sb.WriteString(strconv.FormatUint(hop.PoolId, 10))
		sb.WriteByte(':')
		sb.WriteString(strconv.Itoa(len(hop.TokenInDenom)))
		sb.WriteByte(':')
		sb.WriteString(hop.TokenInDenom)
		sb.WriteByte('|')
	}
	return sb.String()
}

// ValidateSwapAmountInSplitRoute validates a slice of SwapAmountInSplitRoute.
//
// returns an error if any of the following are true:
// - the slice is empty or exceeds MaxSplitRoutes
// - any splitRoute.TokenInAmount is nil or non-positive
// - any SwapAmountInRoute in the slice is invalid
// - the last TokenOutDenom of any SwapAmountInRoute in the slice does not match the TokenOutDenom of the previous SwapAmountInRoute in the slice
// - there are duplicate SwapAmountInRoutes in the slice
func ValidateSwapAmountInSplitRoute(splitRoutes []SwapAmountInSplitRoute) error {
	if len(splitRoutes) == 0 {
		return ErrEmptyRoutes
	}
	if len(splitRoutes) > MaxSplitRoutes {
		return fmt.Errorf("too many split routes: %d exceeds maximum %d", len(splitRoutes), MaxSplitRoutes)
	}

	// validate every multihop path
	previousLastDenomOut := ""
	seen := make(map[string]struct{}, len(splitRoutes))
	for _, splitRoute := range splitRoutes {
		if splitRoute.TokenInAmount.IsNil() || !splitRoute.TokenInAmount.IsPositive() {
			return nonPositiveAmountError{splitRoute.TokenInAmount.String()}
		}

		multihopRoute := splitRoute.Pools

		err := SwapAmountInRoutes(multihopRoute).Validate()
		if err != nil {
			return err
		}

		lastDenomOut := multihopRoute[len(multihopRoute)-1].TokenOutDenom

		if previousLastDenomOut != "" && lastDenomOut != previousLastDenomOut {
			return InvalidFinalTokenOutError{TokenOutGivenA: previousLastDenomOut, TokenOutGivenB: lastDenomOut}
		}

		previousLastDenomOut = lastDenomOut

		key := canonicalSwapInRouteKey(multihopRoute)
		if _, exists := seen[key]; exists {
			return ErrDuplicateRoutesNotAllowed
		}
		seen[key] = struct{}{}
	}

	return nil
}

// ValidateSwapAmountOutSplitRoute validates a slice of SwapAmountOutSplitRoute and returns an error if any of the following are true:
// - the slice is empty or exceeds MaxSplitRoutes
// - any splitRoute.TokenOutAmount is nil or non-positive
// - any SwapAmountOutRoute in the slice is invalid
// - the first TokenInDenom of any SwapAmountOutRoute in the slice does not match the TokenInDenom of the previous SwapAmountOutRoute in the slice
// - there are duplicate SwapAmountOutRoutes in the slice
func ValidateSwapAmountOutSplitRoute(splitRoutes []SwapAmountOutSplitRoute) error {
	if len(splitRoutes) == 0 {
		return ErrEmptyRoutes
	}
	if len(splitRoutes) > MaxSplitRoutes {
		return fmt.Errorf("too many split routes: %d exceeds maximum %d", len(splitRoutes), MaxSplitRoutes)
	}

	// validate every multihop path
	previousFirstDenomIn := ""
	seen := make(map[string]struct{}, len(splitRoutes))
	for _, splitRoute := range splitRoutes {
		if splitRoute.TokenOutAmount.IsNil() || !splitRoute.TokenOutAmount.IsPositive() {
			return nonPositiveAmountError{splitRoute.TokenOutAmount.String()}
		}

		multihopRoute := splitRoute.Pools

		err := SwapAmountOutRoutes(multihopRoute).Validate()
		if err != nil {
			return err
		}

		firstDenomIn := multihopRoute[0].TokenInDenom

		if previousFirstDenomIn != "" && firstDenomIn != previousFirstDenomIn {
			return InvalidFinalTokenOutError{TokenOutGivenA: previousFirstDenomIn, TokenOutGivenB: firstDenomIn}
		}

		previousFirstDenomIn = firstDenomIn

		key := canonicalSwapOutRouteKey(multihopRoute)
		if _, exists := seen[key]; exists {
			return ErrDuplicateRoutesNotAllowed
		}
		seen[key] = struct{}{}
	}

	return nil
}
