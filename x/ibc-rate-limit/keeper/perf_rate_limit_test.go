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
					senders, _ := k.GetUniqueSenders(ctx, flowChannel, denom, limit.TimeframeType, limit.TimeframeDuration)
					currentSenders = senders.Senders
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

func TestCheckRateLimit_UniqueSenders_DifferentialAndGasParity(t *testing.T) {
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
						require.Equal(t, ctxRef.GasMeter().GasConsumed(), ctxOpt.GasMeter().GasConsumed(), "GasConsumed mismatch: n=%d cap=%d expired=%v sender=%q inflow=%v", n, maxCap, expired, sender, isInflow)
					}
				}
			}
		}
	}
}

func legacyAddUniqueSender(k Keeper, ctx sdk.Context, channelID, denom, senderAddr string, timeframeType types.TimeframeType, timeframeDuration int64) {
	k.ResetUniqueSendersWindow(ctx, channelID, denom, timeframeType, timeframeDuration)
	senders, _ := k.GetUniqueSenders(ctx, channelID, denom, timeframeType, timeframeDuration)
	for _, addr := range senders.Senders {
		if addr == senderAddr {
			return
		}
	}
	senders.Senders = append(senders.Senders, senderAddr)
	k.SetUniqueSenders(ctx, channelID, denom, timeframeType, timeframeDuration, senders)
}

func TestAddUniqueSender_DifferentialAndGasParity(t *testing.T) {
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
			require.Equal(t, wantS.Senders, gotS.Senders, "n=%d probe=%q", n, probe)
			require.Equal(t, ctxRef.GasMeter().GasConsumed(), ctxOpt.GasMeter().GasConsumed(), "n=%d probe=%q GasConsumed mismatch", n, probe)
		}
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
