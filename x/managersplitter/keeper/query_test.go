package keeper_test

import (
	"fmt"
	"math"
	"testing"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/query"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	bitbadgesapp "github.com/bitbadges/bitbadgeschain/app"
	"github.com/bitbadges/bitbadgeschain/x/managersplitter/types"
)

func TestAllManagerSplitters_Pagination(t *testing.T) {
	app := bitbadgesapp.Setup(false)
	ctx := app.BaseApp.NewContext(false)
	wctx := sdk.WrapSDKContext(ctx)
	k := app.ManagerSplitterKeeper

	// Seed 5 manager splitters with distinct canonical addresses.
	for i := 1; i <= 5; i++ {
		bz := make([]byte, 20)
		bz[19] = byte(i)
		addr := sdk.AccAddress(bz).String()
		require.NoError(t, k.SetManagerSplitterInStore(ctx, &types.ManagerSplitter{
			Address: addr,
			Admin:   addr,
		}))
	}

	// Nil request rejected.
	_, err := k.AllManagerSplitters(wctx, nil)
	require.Error(t, err)

	// Paginate with Limit=2 and CountTotal=true across all pages.
	var collected []string
	var nextKey []byte
	pages := 0
	for {
		res, err := k.AllManagerSplitters(wctx, &types.QueryAllManagerSplittersRequest{
			Pagination: &query.PageRequest{
				Key:        nextKey,
				Limit:      2,
				CountTotal: pages == 0,
			},
		})
		require.NoError(t, err)
		if pages == 0 {
			require.Equal(t, uint64(5), res.Pagination.Total)
		}
		require.LessOrEqual(t, len(res.ManagerSplitters), 2)
		for _, ms := range res.ManagerSplitters {
			collected = append(collected, ms.Address)
		}
		pages++
		if len(res.Pagination.NextKey) == 0 {
			break
		}
		nextKey = res.Pagination.NextKey
	}

	require.Equal(t, 3, pages)
	require.Len(t, collected, 5)
	seen := make(map[string]bool, 5)
	for _, addr := range collected {
		require.False(t, seen[addr], fmt.Sprintf("duplicate address %s across pages", addr))
		seen[addr] = true
	}

	// Offset + Limit returns the exact slice.
	offsetRes, err := k.AllManagerSplitters(wctx, &types.QueryAllManagerSplittersRequest{
		Pagination: &query.PageRequest{
			Offset: 2,
			Limit:  2,
		},
	})
	require.NoError(t, err)
	require.Len(t, offsetRes.ManagerSplitters, 2)
	require.Equal(t, collected[2], offsetRes.ManagerSplitters[0].Address)
	require.Equal(t, collected[3], offsetRes.ManagerSplitters[1].Address)

	// Nil pagination returns all seeded entries cleanly.
	allRes, err := k.AllManagerSplitters(wctx, &types.QueryAllManagerSplittersRequest{})
	require.NoError(t, err)
	require.Len(t, allRes.ManagerSplitters, 5)
}

func TestAllManagerSplitters_PaginationCap(t *testing.T) {
	app := bitbadgesapp.Setup(false)
	ctx := app.BaseApp.NewContext(false)
	wctx := sdk.WrapSDKContext(ctx)
	k := app.ManagerSplitterKeeper

	// Seed 105 manager splitters with distinct canonical addresses.
	for i := 1; i <= 105; i++ {
		bz := make([]byte, 20)
		bz[18] = byte(i >> 8)
		bz[19] = byte(i & 0xff)
		addr := sdk.AccAddress(bz).String()
		require.NoError(t, k.SetManagerSplitterInStore(ctx, &types.ManagerSplitter{
			Address: addr,
			Admin:   addr,
		}))
	}

	// Nil pagination caps at 100 and avoids CountTotal=true by default.
	nilRes, err := k.AllManagerSplitters(wctx, &types.QueryAllManagerSplittersRequest{})
	require.NoError(t, err)
	require.Len(t, nilRes.ManagerSplitters, 100)
	require.Equal(t, uint64(0), nilRes.Pagination.Total)
	require.NotEmpty(t, nilRes.Pagination.NextKey)

	// Limit=0 and Limit>100 are capped to 100 without mutating caller PageRequest.
	for _, limit := range []uint64{0, 500, math.MaxUint64} {
		pageReq := &query.PageRequest{Limit: limit}
		res, err := k.AllManagerSplitters(wctx, &types.QueryAllManagerSplittersRequest{
			Pagination: pageReq,
		})
		require.NoError(t, err)
		require.Len(t, res.ManagerSplitters, 100)
		require.NotEmpty(t, res.Pagination.NextKey)
		require.Equal(t, limit, pageReq.Limit, "caller PageRequest must not be mutated")
	}

	// Remaining 5 items are reachable via NextKey.
	page2, err := k.AllManagerSplitters(wctx, &types.QueryAllManagerSplittersRequest{
		Pagination: &query.PageRequest{
			Key:   nilRes.Pagination.NextKey,
			Limit: 500,
		},
	})
	require.NoError(t, err)
	require.Len(t, page2.ManagerSplitters, 5)
	require.Empty(t, page2.Pagination.NextKey)

	// Offset > 1000 rejected with InvalidArgument while small offset succeeds.
	for _, offset := range []uint64{1001, math.MaxUint64} {
		_, err := k.AllManagerSplitters(wctx, &types.QueryAllManagerSplittersRequest{
			Pagination: &query.PageRequest{Offset: offset, Limit: 10},
		})
		require.Equal(t, codes.InvalidArgument, status.Code(err))
	}
	smallOffsetRes, err := k.AllManagerSplitters(wctx, &types.QueryAllManagerSplittersRequest{
		Pagination: &query.PageRequest{Offset: 2, Limit: 5},
	})
	require.NoError(t, err)
	require.Len(t, smallOffsetRes.ManagerSplitters, 5)
}
