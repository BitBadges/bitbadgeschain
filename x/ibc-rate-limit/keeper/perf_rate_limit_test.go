package keeper

import (
	"fmt"
	"math/rand"
	"testing"

	"cosmossdk.io/log/v2"
	sdkmath "cosmossdk.io/math"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	dbm "github.com/cosmos/cosmos-db"
	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/store/v2"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	ibcexported "github.com/lfdt-ibc/ibc-go/v11/modules/core/exported"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/x/ibc-rate-limit/types"
)

func setupPerfRateLimitKeeper(t testing.TB) (Keeper, sdk.Context) {
	t.Helper()
	storeKey := storetypes.NewKVStoreKey(types.StoreKey)
	db := dbm.NewMemDB()
	stateStore := store.NewCommitMultiStore(db, log.NewNopLogger())
	stateStore.MountStoreWithDB(storeKey, storetypes.StoreTypeIAVL, db)
	require.NoError(t, stateStore.LoadLatestVersion())

	cdc := codec.NewProtoCodec(codectypes.NewInterfaceRegistry())
	k := NewKeeper(cdc, storeKey, nil, "cosmos1w6t0l7z0yerj49ehnqwqaayxqpe3u7e23edgma")
	ctx := sdk.NewContext(stateStore, cmtproto.Header{Height: 100}, false, log.NewNopLogger())
	return k, ctx
}

// legacyCheckRateLimit is the exact pre-optimization reference implementation
// of Keeper.CheckRateLimit for differential and GasMeter parity testing.
func legacyCheckRateLimit(k Keeper, ctx sdk.Context, channelID string, denom string, amount sdkmath.Int, isInflow bool, senderAddr string) ibcexported.Acknowledgement {
	params := k.GetParams(ctx)
	configs := params.FindMatchingConfigs(channelID, denom)
	if len(configs) == 0 {
		return types.NewSuccessAcknowledgement()
	}

	for _, config := range configs {
		flowChannel := config.FlowChannelID(channelID)

		for _, limit := range config.SupplyShiftLimits {
			if limit.MaxAmount.IsZero() {
				continue
			}

			now, windowDuration := windowClock(ctx, limit.TimeframeType, limit.TimeframeDuration)
			window, found := k.GetChannelFlowWindowWithTimeframe(ctx, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration)

			currentNetFlow := sdkmath.ZeroInt()
			if found && !isWindowExpired(now, window.WindowStart, windowDuration) {
				flow, _ := k.GetChannelFlowWithTimeframe(ctx, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration)
				currentNetFlow = flow.NetFlow
			}

			newFlow := currentNetFlow
			if isInflow {
				newFlow = newFlow.Add(amount)
			} else {
				newFlow = newFlow.Sub(amount)
			}

			absNewFlow := newFlow.Abs()
			if absNewFlow.GT(limit.MaxAmount) {
				return types.NewCustomErrorAcknowledgement(
					fmt.Sprintf("rate limit exceeded: supply shift limit exceeded: channel=%s, denom=%s, amount=%s, limit=%s, new_flow=%s", flowChannel, denom, amount.String(), limit.MaxAmount.String(), absNewFlow.String()),
				)
			}
		}

		if isInflow && senderAddr != "" {
			for _, limit := range config.UniqueSenderLimits {
				if limit.MaxUniqueSenders == 0 {
					continue
				}

				now, windowDuration := windowClock(ctx, limit.TimeframeType, limit.TimeframeDuration)
				window, found := k.GetUniqueSendersWindow(ctx, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration)

				var currentSenders []string
				if found && !isWindowExpired(now, window.WindowStart, windowDuration) {
					bz := ctx.KVStore(k.storeKey).Get(types.UniqueSendersKey(flowChannel, denom, int32(limit.TimeframeType), limit.TimeframeDuration))
					if bz != nil {
						var senders types.UniqueSenders
						k.cdc.MustUnmarshal(bz, &senders)
						currentSenders = senders.Senders
					}
				}

				senderExists := false
				for _, addr := range currentSenders {
					if addr == senderAddr {
						senderExists = true
						break
					}
				}

				if !senderExists {
					if int64(len(currentSenders)) >= limit.MaxUniqueSenders {
						return types.NewCustomErrorAcknowledgement(
							fmt.Sprintf("rate limit exceeded: unique sender limit exceeded: channel=%s, denom=%s, sender=%s, current_unique_senders=%d, max_unique_senders=%d", flowChannel, denom, senderAddr, len(currentSenders), limit.MaxUniqueSenders),
						)
					}
				}
			}
		}

		if senderAddr != "" {
			for _, limit := range config.AddressLimits {
				now, windowDuration := windowClock(ctx, limit.TimeframeType, limit.TimeframeDuration)
				window, found := k.GetAddressTransferWindow(ctx, senderAddr, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration)

				currentCount := int64(0)
				currentAmount := sdkmath.ZeroInt()
				if found && !isWindowExpired(now, window.WindowStart, windowDuration) {
					data, _ := k.GetAddressTransferData(ctx, senderAddr, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration)
					currentCount = data.TransferCount
					currentAmount = data.TotalAmount
				}

				if limit.MaxTransfers > 0 {
					newCount := currentCount + 1
					if newCount > limit.MaxTransfers {
						return types.NewCustomErrorAcknowledgement(
							fmt.Sprintf("rate limit exceeded: address transfer count limit exceeded: channel=%s, denom=%s, sender=%s, current_count=%d, max_transfers=%d", flowChannel, denom, senderAddr, currentCount, limit.MaxTransfers),
						)
					}
				}

				if !limit.MaxAmount.IsZero() {
					newAmount := currentAmount.Add(amount)
					if newAmount.GT(limit.MaxAmount) {
						return types.NewCustomErrorAcknowledgement(
							fmt.Sprintf("rate limit exceeded: address amount limit exceeded: channel=%s, denom=%s, sender=%s, current_amount=%s, new_amount=%s, max_amount=%s", flowChannel, denom, senderAddr, currentAmount.String(), newAmount.String(), limit.MaxAmount.String()),
						)
					}
				}
			}
		}
	}

	return types.NewSuccessAcknowledgement()
}

func TestCheckRateLimit_UniqueSenders_DifferentialParity(t *testing.T) {
	k, baseCtx := setupPerfRateLimitKeeper(t)
	rng := rand.New(rand.NewSource(20260401))

	sizes := []int{0, 1, 2, 10, 100, 500}
	for _, n := range sizes {
		senders := make([]string, n)
		for i := 0; i < n; i++ {
			senders[i] = fmt.Sprintf("bb1sender%06d", i)
		}

		caps := []int64{0, int64(n), int64(n) + 1, int64(n) + 50}
		if n > 0 {
			caps = append(caps, int64(n)-1)
		}

		for _, maxCap := range caps {
			params := types.Params{
				RateLimits: []types.RateLimitConfig{
					{
						ChannelId: "channel-0",
						Denom:     "uatom",
						UniqueSenderLimits: []types.UniqueSenderLimit{
							{
								TimeframeType:     types.TimeframeType_TIMEFRAME_TYPE_BLOCK,
								TimeframeDuration: 1000,
								MaxUniqueSenders:  maxCap,
							},
						},
					},
					{
						ChannelId: "",
						Denom:     "uatom",
						UniqueSenderLimits: []types.UniqueSenderLimit{
							{
								TimeframeType:     types.TimeframeType_TIMEFRAME_TYPE_BLOCK,
								TimeframeDuration: 500,
								MaxUniqueSenders:  maxCap + 1,
							},
						},
					},
				},
			}
			require.NoError(t, k.SetParams(baseCtx, params))

			for _, expired := range []bool{false, true} {
				winStart := int64(90)
				if expired {
					winStart = 0
				}
				k.SetUniqueSendersWindow(baseCtx, "channel-0", "uatom", types.TimeframeType_TIMEFRAME_TYPE_BLOCK, 1000, types.ChannelFlowWindow{
					WindowStart:    winStart,
					WindowDuration: 1000,
				})
				k.SetUniqueSenders(baseCtx, "channel-0", "uatom", types.TimeframeType_TIMEFRAME_TYPE_BLOCK, 1000, types.UniqueSenders{
					Senders: senders,
				})
				k.SetUniqueSendersWindow(baseCtx, "", "uatom", types.TimeframeType_TIMEFRAME_TYPE_BLOCK, 500, types.ChannelFlowWindow{
					WindowStart:    winStart,
					WindowDuration: 500,
				})
				k.SetUniqueSenders(baseCtx, "", "uatom", types.TimeframeType_TIMEFRAME_TYPE_BLOCK, 500, types.UniqueSenders{
					Senders: senders,
				})

				probeSenders := []string{"", "bb1brandnewsender"}
				if n > 0 {
					probeSenders = append(probeSenders, senders[0], senders[n/2], senders[n-1], senders[rng.Intn(n)])
				}

				for _, sender := range probeSenders {
					for _, isInflow := range []bool{true, false} {
						ctxOpt := baseCtx.WithGasMeter(storetypes.NewInfiniteGasMeter())
						ctxRef := baseCtx.WithGasMeter(storetypes.NewInfiniteGasMeter())

						gotAck := k.CheckRateLimit(ctxOpt, "channel-0", "uatom", sdkmath.NewInt(100), isInflow, sender)
						wantAck := legacyCheckRateLimit(k, ctxRef, "channel-0", "uatom", sdkmath.NewInt(100), isInflow, sender)

						require.Equal(t, wantAck.Success(), gotAck.Success(), "n=%d cap=%d expired=%v sender=%q inflow=%v", n, maxCap, expired, sender, isInflow)
						require.Equal(t, wantAck.Acknowledgement(), gotAck.Acknowledgement(), "n=%d cap=%d expired=%v sender=%q inflow=%v", n, maxCap, expired, sender, isInflow)
					}
				}
			}
		}
	}
}

func legacyAddUniqueSender(k Keeper, ctx sdk.Context, channelID, denom, senderAddr string, timeframeType types.TimeframeType, timeframeDuration int64) {
	store := ctx.KVStore(k.storeKey)
	now, windowDuration := windowClock(ctx, timeframeType, timeframeDuration)
	window, found := k.GetUniqueSendersWindow(ctx, channelID, denom, timeframeType, timeframeDuration)
	if !found || isWindowExpired(now, window.WindowStart, windowDuration) {
		k.setUniqueSendersWindowRaw(store, channelID, denom, timeframeType, timeframeDuration, types.ChannelFlowWindow{
			WindowStart:    now,
			WindowDuration: windowDuration,
		})
		store.Set(types.UniqueSendersKey(channelID, denom, int32(timeframeType), timeframeDuration), k.cdc.MustMarshal(&types.UniqueSenders{Senders: []string{}}))
	}
	key := types.UniqueSendersKey(channelID, denom, int32(timeframeType), timeframeDuration)
	bz := store.Get(key)
	var senders types.UniqueSenders
	if bz != nil {
		k.cdc.MustUnmarshal(bz, &senders)
	}
	for _, addr := range senders.Senders {
		if addr == senderAddr {
			return
		}
	}
	senders.Senders = append(senders.Senders, senderAddr)
	store.Set(key, k.cdc.MustMarshal(&senders))
}

func TestAddUniqueSender_DifferentialParity(t *testing.T) {
	for _, n := range []int{0, 1, 2, 10, 100, 500} {
		senders := make([]string, n)
		for i := 0; i < n; i++ {
			senders[i] = fmt.Sprintf("bb1sender%06d", i)
		}
		// Include >127-byte sender to exercise multi-byte protobuf varint length decoding.
		longSender := "bb1" + fmt.Sprintf("%0140d", n)
		if n > 0 {
			senders[n/2] = longSender
		}

		probes := []string{"bb1brandnew", longSender}
		if n > 0 {
			probes = append(probes, senders[0], senders[n-1])
		}

		for _, probe := range probes {
			kOpt, ctxOptBase := setupPerfRateLimitKeeper(t)
			kRef, ctxRefBase := setupPerfRateLimitKeeper(t)

			for _, pair := range []struct {
				k   Keeper
				ctx sdk.Context
			}{{kOpt, ctxOptBase}, {kRef, ctxRefBase}} {
				pair.k.SetUniqueSendersWindow(pair.ctx, "channel-0", "uatom", types.TimeframeType_TIMEFRAME_TYPE_BLOCK, 1000, types.ChannelFlowWindow{
					WindowStart:    90,
					WindowDuration: 1000,
				})
				if n > 0 {
					pair.k.SetUniqueSenders(pair.ctx, "channel-0", "uatom", types.TimeframeType_TIMEFRAME_TYPE_BLOCK, 1000, types.UniqueSenders{Senders: append([]string(nil), senders...)})
				}
			}

			ctxOpt := ctxOptBase.WithGasMeter(storetypes.NewInfiniteGasMeter())
			ctxRef := ctxRefBase.WithGasMeter(storetypes.NewInfiniteGasMeter())

			kOpt.AddUniqueSender(ctxOpt, "channel-0", "uatom", probe, types.TimeframeType_TIMEFRAME_TYPE_BLOCK, 1000)
			legacyAddUniqueSender(kRef, ctxRef, "channel-0", "uatom", probe, types.TimeframeType_TIMEFRAME_TYPE_BLOCK, 1000)

			gotS, gotFound := kOpt.GetUniqueSenders(ctxOptBase, "channel-0", "uatom", types.TimeframeType_TIMEFRAME_TYPE_BLOCK, 1000)
			wantS, wantFound := kRef.GetUniqueSenders(ctxRefBase, "channel-0", "uatom", types.TimeframeType_TIMEFRAME_TYPE_BLOCK, 1000)
			require.Equal(t, wantFound, gotFound, "n=%d probe=%q", n, probe)
			require.ElementsMatch(t, wantS.Senders, gotS.Senders, "n=%d probe=%q", n, probe)

			gotCount, hasCount := kOpt.GetUniqueSenderCount(ctxOptBase, "channel-0", "uatom", types.TimeframeType_TIMEFRAME_TYPE_BLOCK, 1000)
			require.True(t, hasCount)
			require.Equal(t, uint64(len(wantS.Senders)), gotCount, "n=%d probe=%q", n, probe)
			require.True(t, kOpt.HasUniqueSender(ctxOptBase, "channel-0", "uatom", probe, types.TimeframeType_TIMEFRAME_TYPE_BLOCK, 1000))
		}
	}
}

func TestUniqueSendersWire_AdversarialParity(t *testing.T) {
	rawCases := []struct {
		name      string
		rawBytes  []byte
		probe     string
		maxCap    int64
		expectPnc bool
	}{
		{
			name:     "empty_non_nil_slice",
			rawBytes: []byte{},
			probe:    "bb1alice",
			maxCap:   1,
		},
		{
			name:     "empty_string_sender_and_duplicates",
			rawBytes: []byte{0x0a, 0x00, 0x0a, 0x03, 'a', 'b', 'c', 0x0a, 0x00, 0x0a, 0x03, 'a', 'b', 'c'},
			probe:    "abc",
			maxCap:   4,
		},
		{
			name:     "duplicate_senders_at_cap_miss",
			rawBytes: []byte{0x0a, 0x03, 'a', 'b', 'c', 0x0a, 0x03, 'a', 'b', 'c'},
			probe:    "xyz",
			maxCap:   2,
		},
		{
			name:     "overlong_varint_length_valid_proto",
			rawBytes: []byte{0x0a, 0x83, 0x00, 'a', 'b', 'c'},
			probe:    "abc",
			maxCap:   1,
		},
		{
			name:      "overflowing_varint_length_panics",
			rawBytes:  []byte{0x0a, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x01},
			probe:     "abc",
			maxCap:    1,
			expectPnc: true,
		},
		{
			name:     "unknown_field_tag_valid_proto",
			rawBytes: []byte{0x0a, 0x03, 'a', 'b', 'c', 0x12, 0x02, 'x', 'y'},
			probe:    "abc",
			maxCap:   1,
		},
		{
			name:      "wrong_wire_type_field1_panics",
			rawBytes:  []byte{0x08, 0x01},
			probe:     "abc",
			maxCap:    1,
			expectPnc: true,
		},
		{
			name:      "trailing_garbage_after_match_panics",
			rawBytes:  []byte{0x0a, 0x03, 'a', 'b', 'c', 0xff, 0xff},
			probe:     "abc",
			maxCap:    1,
			expectPnc: true,
		},
		{
			name:      "truncated_string_payload_panics",
			rawBytes:  []byte{0x0a, 0x05, 'a', 'b'},
			probe:     "ab",
			maxCap:    1,
			expectPnc: true,
		},
		{
			name:     "malformed_utf8_sender",
			rawBytes: []byte{0x0a, 0x03, 0xff, 0xfe, 0xfd, 0x0a, 0x03, 'a', 'b', 'c'},
			probe:    string([]byte{0xff, 0xfe, 0xfd}),
			maxCap:   2,
		},
		{
			name:     "malformed_utf8_miss_at_cap",
			rawBytes: []byte{0x0a, 0x03, 0xff, 0xfe, 0xfd},
			probe:    "bb1other",
			maxCap:   1,
		},
	}

	for _, tc := range rawCases {
		t.Run("CheckRateLimit/"+tc.name, func(t *testing.T) {
			k, baseCtx := setupPerfRateLimitKeeper(t)
			require.NoError(t, k.SetParams(baseCtx, types.Params{
				RateLimits: []types.RateLimitConfig{
					{
						ChannelId: "channel-0",
						Denom:     "uatom",
						UniqueSenderLimits: []types.UniqueSenderLimit{
							{
								TimeframeType:     types.TimeframeType_TIMEFRAME_TYPE_BLOCK,
								TimeframeDuration: 1000,
								MaxUniqueSenders:  tc.maxCap,
							},
						},
					},
				},
			}))
			k.SetUniqueSendersWindow(baseCtx, "channel-0", "uatom", types.TimeframeType_TIMEFRAME_TYPE_BLOCK, 1000, types.ChannelFlowWindow{
				WindowStart:    90,
				WindowDuration: 1000,
			})
			store := baseCtx.KVStore(k.storeKey)
			store.Set(types.UniqueSendersKey("channel-0", "uatom", int32(types.TimeframeType_TIMEFRAME_TYPE_BLOCK), 1000), tc.rawBytes)

			runCheck := func(fn func(sdk.Context) ibcexported.Acknowledgement) (ack ibcexported.Acknowledgement, panicked any, gas uint64) {
				ctx := baseCtx.WithGasMeter(storetypes.NewInfiniteGasMeter())
				defer func() {
					panicked = recover()
					gas = ctx.GasMeter().GasConsumed()
				}()
				ack = fn(ctx)
				return ack, nil, ctx.GasMeter().GasConsumed()
			}

			wantAck, wantP, _ := runCheck(func(ctx sdk.Context) ibcexported.Acknowledgement {
				return legacyCheckRateLimit(k, ctx, "channel-0", "uatom", sdkmath.NewInt(10), true, tc.probe)
			})
			gotAck, gotP, _ := runCheck(func(ctx sdk.Context) ibcexported.Acknowledgement {
				return k.CheckRateLimit(ctx, "channel-0", "uatom", sdkmath.NewInt(10), true, tc.probe)
			})

			if tc.expectPnc {
				require.NotNil(t, wantP)
				require.NotNil(t, gotP)
				require.Equal(t, fmt.Sprint(wantP), fmt.Sprint(gotP))
			} else {
				require.Nil(t, wantP)
				require.Nil(t, gotP)
				require.Equal(t, wantAck.Success(), gotAck.Success())
				require.Equal(t, wantAck.Acknowledgement(), gotAck.Acknowledgement())
			}
		})

		t.Run("AddUniqueSender/"+tc.name, func(t *testing.T) {
			setup := func() (Keeper, sdk.Context) {
				k, baseCtx := setupPerfRateLimitKeeper(t)
				k.SetUniqueSendersWindow(baseCtx, "channel-0", "uatom", types.TimeframeType_TIMEFRAME_TYPE_BLOCK, 1000, types.ChannelFlowWindow{
					WindowStart:    90,
					WindowDuration: 1000,
				})
				rawCopy := make([]byte, len(tc.rawBytes))
				copy(rawCopy, tc.rawBytes)
				baseCtx.KVStore(k.storeKey).Set(
					types.UniqueSendersKey("channel-0", "uatom", int32(types.TimeframeType_TIMEFRAME_TYPE_BLOCK), 1000),
					rawCopy,
				)
				return k, baseCtx
			}

			kOpt, baseOpt := setup()
			kRef, baseRef := setup()

			runAdd := func(base sdk.Context, fn func(sdk.Context)) (panicked any, gas uint64) {
				ctx := base.WithGasMeter(storetypes.NewInfiniteGasMeter())
				defer func() {
					panicked = recover()
					gas = ctx.GasMeter().GasConsumed()
				}()
				fn(ctx)
				return nil, ctx.GasMeter().GasConsumed()
			}

			wantP, _ := runAdd(baseRef, func(ctx sdk.Context) {
				legacyAddUniqueSender(kRef, ctx, "channel-0", "uatom", tc.probe, types.TimeframeType_TIMEFRAME_TYPE_BLOCK, 1000)
			})
			gotP, _ := runAdd(baseOpt, func(ctx sdk.Context) {
				kOpt.AddUniqueSender(ctx, "channel-0", "uatom", tc.probe, types.TimeframeType_TIMEFRAME_TYPE_BLOCK, 1000)
			})

			if tc.expectPnc {
				require.NotNil(t, wantP)
				require.NotNil(t, gotP)
				require.Equal(t, fmt.Sprint(wantP), fmt.Sprint(gotP))
			} else {
				require.Nil(t, wantP)
				require.Nil(t, gotP)
				require.True(t, kOpt.HasUniqueSender(baseOpt, "channel-0", "uatom", tc.probe, types.TimeframeType_TIMEFRAME_TYPE_BLOCK, 1000))
				wantS, _ := kRef.GetUniqueSenders(baseRef, "channel-0", "uatom", types.TimeframeType_TIMEFRAME_TYPE_BLOCK, 1000)
				gotS, _ := kOpt.GetUniqueSenders(baseOpt, "channel-0", "uatom", types.TimeframeType_TIMEFRAME_TYPE_BLOCK, 1000)
				// Deduplicated set membership must match identically.
				seenWant := make(map[string]struct{}, len(wantS.Senders))
				for _, s := range wantS.Senders {
					seenWant[s] = struct{}{}
				}
				seenGot := make(map[string]struct{}, len(gotS.Senders))
				for _, s := range gotS.Senders {
					seenGot[s] = struct{}{}
				}
				require.Equal(t, seenWant, seenGot)
			}
		})
	}
}

func BenchmarkAddUniqueSender_Existing5000(b *testing.B) {
	k, ctx := setupPerfRateLimitKeeper(b)
	senders := make([]string, 5000)
	for i := 0; i < 5000; i++ {
		senders[i] = fmt.Sprintf("bb1sender%06d", i)
	}
	k.SetUniqueSendersWindow(ctx, "channel-0", "uatom", types.TimeframeType_TIMEFRAME_TYPE_BLOCK, 1000, types.ChannelFlowWindow{
		WindowStart:    90,
		WindowDuration: 1000,
	})
	k.SetUniqueSenders(ctx, "channel-0", "uatom", types.TimeframeType_TIMEFRAME_TYPE_BLOCK, 1000, types.UniqueSenders{Senders: senders})
	target := senders[4999]

	b.Run("Legacy", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			legacyAddUniqueSender(k, ctx, "channel-0", "uatom", target, types.TimeframeType_TIMEFRAME_TYPE_BLOCK, 1000)
		}
	})
	b.Run("Optimized", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			k.AddUniqueSender(ctx, "channel-0", "uatom", target, types.TimeframeType_TIMEFRAME_TYPE_BLOCK, 1000)
		}
	})
}

func BenchmarkCheckRateLimit_UniqueSenders(b *testing.B) {
	for _, tc := range []struct {
		name   string
		n      int
		maxCap int64
		sender string
	}{
		{"BelowCap_1000", 1000, 10000, "bb1newsender"},
		{"BelowCap_5000", 5000, 10000, "bb1newsender"},
		{"AtCap_Miss_1000", 1000, 1000, "bb1newsender"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			k, ctx := setupPerfRateLimitKeeper(b)
			senders := make([]string, tc.n)
			for i := 0; i < tc.n; i++ {
				senders[i] = fmt.Sprintf("bb1sender%06d", i)
			}
			require.NoError(b, k.SetParams(ctx, types.Params{
				RateLimits: []types.RateLimitConfig{
					{
						ChannelId: "channel-0",
						Denom:     "uatom",
						UniqueSenderLimits: []types.UniqueSenderLimit{
							{
								TimeframeType:     types.TimeframeType_TIMEFRAME_TYPE_BLOCK,
								TimeframeDuration: 1000,
								MaxUniqueSenders:  tc.maxCap,
							},
						},
					},
				},
			}))
			k.SetUniqueSendersWindow(ctx, "channel-0", "uatom", types.TimeframeType_TIMEFRAME_TYPE_BLOCK, 1000, types.ChannelFlowWindow{
				WindowStart:    90,
				WindowDuration: 1000,
			})
			k.SetUniqueSenders(ctx, "channel-0", "uatom", types.TimeframeType_TIMEFRAME_TYPE_BLOCK, 1000, types.UniqueSenders{
				Senders: senders,
			})

			amt := sdkmath.NewInt(100)
			b.Run("Legacy", func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					_ = legacyCheckRateLimit(k, ctx, "channel-0", "uatom", amt, true, tc.sender)
				}
			})
			b.Run("Optimized", func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					_ = k.CheckRateLimit(ctx, "channel-0", "uatom", amt, true, tc.sender)
				}
			})
		})
	}
}
