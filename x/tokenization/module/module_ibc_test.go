package tokenization

import (
	"fmt"
	"testing"

	"cosmossdk.io/log/v2"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	dbm "github.com/cosmos/cosmos-db"
	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/runtime"
	"github.com/cosmos/cosmos-sdk/store/v2"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	channeltypes "github.com/lfdt-ibc/ibc-go/v11/modules/core/04-channel/types"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

func newTestIBCModule(t *testing.T) (IBCModule, sdk.Context) {
	t.Helper()
	storeKey := storetypes.NewKVStoreKey(types.StoreKey)
	db := dbm.NewMemDB()
	cms := store.NewCommitMultiStore(db, log.NewNopLogger())
	cms.MountStoreWithDB(storeKey, storetypes.StoreTypeIAVL, db)
	require.NoError(t, cms.LoadLatestVersion())

	ir := codectypes.NewInterfaceRegistry()
	types.RegisterInterfaces(ir)
	cdc := codec.NewProtoCodec(ir)

	authority := sdk.AccAddress(make([]byte, 20)).String()
	k := keeper.NewKeeper(
		cdc,
		runtime.NewKVStoreService(storeKey),
		log.NewNopLogger(),
		authority,
		nil, nil, nil, nil, nil,
	)
	ctx := sdk.NewContext(cms, cmtproto.Header{Height: 1}, false, log.NewNopLogger())
	return NewIBCModule(&k), ctx
}

func TestIBCModule_BulkOwnershipQueryRejectsOversizedBeforeEmittingEvents(t *testing.T) {
	im, baseCtx := newTestIBCModule(t)

	// Build a bulk packet exceeding MaxBulkQueries.
	queries := make([]*types.OwnershipQueryPacket, types.MaxBulkQueries+1)
	for i := range queries {
		queries[i] = types.NewOwnershipQueryPacket(
			fmt.Sprintf("q-%d", i),
			"bb1qypqxpq9qcrsszg2pvxq6rs0zqg3yyc5lzv7xu",
			"1",
			"1",
			"100",
		)
	}
	bulk := types.NewBulkOwnershipQueryPacket("bulk-oversized", queries)
	pkt := channeltypes.Packet{
		Data: bulk.GetBytes(),
	}

	ctx := baseCtx.WithEventManager(sdk.NewEventManager())
	require.NotPanics(t, func() {
		ack := im.OnRecvPacket(ctx, "channel-0", pkt, nil)
		require.NotNil(t, ack)
		require.False(t, ack.Success(), "oversized bulk query must return an error acknowledgement")
		require.Empty(t, ctx.EventManager().Events(), "invalid bulk query must emit zero events")
	})
}

func TestIBCModule_NilQueriesAndElementsEmitZeroEventsWithoutPanic(t *testing.T) {
	im, baseCtx := newTestIBCModule(t)
	pkt := channeltypes.Packet{}

	t.Run("nil bulk query", func(t *testing.T) {
		ctx := baseCtx.WithEventManager(sdk.NewEventManager())
		require.NotPanics(t, func() {
			ack := im.handleBulkOwnershipQuery(ctx, pkt, nil)
			require.False(t, ack.Success())
			require.Empty(t, ctx.EventManager().Events())
		})
	})

	t.Run("bulk query containing nil element", func(t *testing.T) {
		ctx := baseCtx.WithEventManager(sdk.NewEventManager())
		validQuery := types.NewOwnershipQueryPacket(
			"q-0",
			"bb1qypqxpq9qcrsszg2pvxq6rs0zqg3yyc5lzv7xu",
			"1",
			"1",
			"100",
		)
		bulk := types.NewBulkOwnershipQueryPacket("bulk-with-nil", []*types.OwnershipQueryPacket{
			validQuery,
			nil,
		})
		require.NotPanics(t, func() {
			ack := im.handleBulkOwnershipQuery(ctx, pkt, bulk)
			require.False(t, ack.Success())
			require.Empty(t, ctx.EventManager().Events(), "must not emit events for earlier elements when a later element is nil")
		})
	})

	t.Run("nil ownership query", func(t *testing.T) {
		ctx := baseCtx.WithEventManager(sdk.NewEventManager())
		require.NotPanics(t, func() {
			ack := im.handleOwnershipQuery(ctx, pkt, nil)
			require.False(t, ack.Success())
			require.Empty(t, ctx.EventManager().Events())
		})
	})

	t.Run("nil full balance query", func(t *testing.T) {
		ctx := baseCtx.WithEventManager(sdk.NewEventManager())
		require.NotPanics(t, func() {
			ack := im.handleFullBalanceQuery(ctx, pkt, nil)
			require.False(t, ack.Success())
			require.Empty(t, ctx.EventManager().Events())
		})
	})

	t.Run("invalid ownership query emits zero events", func(t *testing.T) {
		ctx := baseCtx.WithEventManager(sdk.NewEventManager())
		invalidQuery := types.NewOwnershipQueryPacket(
			"q-bad",
			"bb1qypqxpq9qcrsszg2pvxq6rs0zqg3yyc5lzv7xu",
			"not-a-uint",
			"1",
			"100",
		)
		recvPkt := channeltypes.Packet{Data: invalidQuery.GetBytes()}
		ack := im.OnRecvPacket(ctx, "channel-0", recvPkt, nil)
		require.False(t, ack.Success())
		require.Empty(t, ctx.EventManager().Events())
	})

	t.Run("invalid full balance query emits zero events", func(t *testing.T) {
		ctx := baseCtx.WithEventManager(sdk.NewEventManager())
		invalidQuery := types.NewFullBalanceQueryPacket(
			"fb-bad",
			"",
			"1",
		)
		recvPkt := channeltypes.Packet{Data: invalidQuery.GetBytes()}
		ack := im.OnRecvPacket(ctx, "channel-0", recvPkt, nil)
		require.False(t, ack.Success())
		require.Empty(t, ctx.EventManager().Events())
	})

	t.Run("valid bulk query still succeeds and emits events", func(t *testing.T) {
		ctx := baseCtx.WithEventManager(sdk.NewEventManager())
		validQuery := types.NewOwnershipQueryPacket(
			"q-ok",
			"bb1qypqxpq9qcrsszg2pvxq6rs0zqg3yyc5lzv7xu",
			"1",
			"1",
			"100",
		)
		bulk := types.NewBulkOwnershipQueryPacket("bulk-ok", []*types.OwnershipQueryPacket{validQuery})
		recvPkt := channeltypes.Packet{Data: bulk.GetBytes()}
		ack := im.OnRecvPacket(ctx, "channel-0", recvPkt, nil)
		require.True(t, ack.Success())
		require.NotEmpty(t, ctx.EventManager().Events())
	})
}
