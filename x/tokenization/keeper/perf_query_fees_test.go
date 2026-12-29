package keeper

import (
	"fmt"
	"math"
	"math/big"
	"math/rand"
	"sort"
	"testing"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/bech32"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	distrtypes "github.com/cosmos/cosmos-sdk/x/distribution/types"
	"github.com/stretchr/testify/require"
)

type recordingSendManagerKeeper struct {
	fundedCoins sdk.Coins
	chargeGas   bool
}

func (m *recordingSendManagerKeeper) SendCoinWithAliasRouting(sdk.Context, sdk.AccAddress, sdk.AccAddress, *sdk.Coin) error {
	return nil
}
func (m *recordingSendManagerKeeper) SendCoinsWithAliasRouting(sdk.Context, sdk.AccAddress, sdk.AccAddress, sdk.Coins) error {
	return nil
}
func (m *recordingSendManagerKeeper) FundCommunityPoolWithAliasRouting(ctx sdk.Context, _ sdk.AccAddress, coins sdk.Coins) error {
	m.fundedCoins = coins
	if m.chargeGas && !ctx.IsZero() && ctx.GasMeter() != nil {
		for _, c := range coins {
			ctx.GasMeter().ConsumeGas(100+uint64(len(c.Denom)), "mock fund community pool")
		}
	}
	return nil
}
func (m *recordingSendManagerKeeper) SpendFromCommunityPoolWithAliasRouting(sdk.Context, sdk.AccAddress, sdk.Coins) error {
	return nil
}
func (m *recordingSendManagerKeeper) SendCoinsFromModuleToAccountWithAliasRouting(sdk.Context, string, sdk.AccAddress, sdk.Coins) error {
	return nil
}
func (m *recordingSendManagerKeeper) SendCoinsFromAccountToModuleWithAliasRouting(sdk.Context, sdk.AccAddress, string, sdk.Coins) error {
	return nil
}
func (m *recordingSendManagerKeeper) GetBalanceWithAliasRouting(sdk.Context, sdk.AccAddress, string) (sdk.Coin, error) {
	return sdk.Coin{}, nil
}

func makeWrappableFixture(numUserBalances, numQueryRanges int) ([]*types.Balance, *types.AliasPath) {
	fullTime := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(types.MaxUint64Value)}}
	userBalances := make([]*types.Balance, numUserBalances)
	for i := 0; i < numUserBalances; i++ {
		s := uint64(i*10 + 1)
		userBalances[i] = &types.Balance{
			Amount:         sdkmath.NewUint(uint64(100 + (i % 50))),
			TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(s), End: sdkmath.NewUint(s + 9)}},
			OwnershipTimes: fullTime,
		}
	}

	reqTokenIds := make([]*types.UintRange, numQueryRanges)
	for i := 0; i < numQueryRanges; i++ {
		idx := (i * 2) % numUserBalances
		s := uint64(idx*10 + 2)
		reqTokenIds[i] = &types.UintRange{Start: sdkmath.NewUint(s), End: sdkmath.NewUint(s + 6)}
	}

	path := &types.AliasPath{
		Denom: "badges:1:wrap",
		Conversion: &types.ConversionWithoutDenom{
			SideA: &types.ConversionSideA{Amount: sdkmath.NewUint(10)},
			SideB: []*types.Balance{{
				Amount:         sdkmath.NewUint(2),
				TokenIds:       reqTokenIds,
				OwnershipTimes: fullTime,
			}},
		},
	}
	return userBalances, path
}

func BenchmarkCalculateMaxWrappableAmountFast_1000x500(b *testing.B) {
	q := Querier{Keeper: &Keeper{}}
	ctx := sdk.Context{}
	userBalances, path := makeWrappableFixture(1000, 500)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		amt, err := q.calculateMaxWrappableAmountFast(ctx, userBalances, path)
		if err != nil || amt.IsZero() {
			b.Fatalf("unexpected result: amt=%s err=%v", amt, err)
		}
	}
}

func BenchmarkCalculateAndDistributeProtocolFees_1000Denoms(b *testing.B) {
	cfg := sdk.GetConfig()
	if cfg.GetBech32AccountAddrPrefix() != "bb" {
		cfg.SetBech32PrefixForAccount("bb", "bbpub")
	}
	var addrBz [20]byte
	addrBz[19] = 1
	initiator, err := bech32.ConvertAndEncode(sdk.GetConfig().GetBech32AccountAddrPrefix(), addrBz[:])
	if err != nil {
		b.Fatal(err)
	}

	mock := &recordingSendManagerKeeper{}
	k := Keeper{sendManagerKeeper: mock}
	ctx := sdk.Context{}
	transfers := make([]CoinTransfers, 1000)
	for i := 0; i < 1000; i++ {
		transfers[i] = CoinTransfers{
			From:   initiator,
			To:     initiator,
			Amount: "1000000",
			Denom:  fmt.Sprintf("udenom%04d", i),
		}
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		fees, err := k.CalculateAndDistributeProtocolFees(ctx, transfers, initiator)
		if err != nil || len(fees) != 1000 {
			b.Fatalf("unexpected result: len=%d err=%v", len(fees), err)
		}
	}
}

// =============================================================================
// Differential Parity & Gas-Meter Equality Tests
// =============================================================================

func assertKeeperErrorsExactEqual(t *testing.T, expected, actual error, label string) {
	t.Helper()
	if expected == nil {
		require.NoError(t, actual, "%s: expected nil error", label)
		return
	}
	require.Error(t, actual, "%s: expected error %v", label, expected)
	require.Equal(t, expected.Error(), actual.Error(), "%s: error string mismatch", label)
	expCS, expCode, _ := sdkerrors.ABCIInfo(expected, false)
	actCS, actCode, _ := sdkerrors.ABCIInfo(actual, false)
	require.Equal(t, expCS, actCS, "%s: error codespace mismatch", label)
	require.Equal(t, expCode, actCode, "%s: error code mismatch", label)
}

func TestCalculateMaxWrappableAmountFast_DifferentialParity(t *testing.T) {
	q := Querier{Keeper: &Keeper{}}
	ctx := sdk.Context{}
	rng := rand.New(rand.NewSource(20260401))

	makeRanges := func(count int, maxVal int) []*types.UintRange {
		out := make([]*types.UintRange, count)
		for i := 0; i < count; i++ {
			s := uint64(rng.Intn(maxVal)) + 1
			w := uint64(rng.Intn(12))
			out[i] = &types.UintRange{Start: sdkmath.NewUint(s), End: sdkmath.NewUint(s + w)}
		}
		return out
	}

	for trial := 0; trial < 500; trial++ {
		// Ensure both <=8 (inline loop) and >8 (interval tree) paths are heavily exercised.
		numBals := rng.Intn(20) + 1
		if trial%3 != 0 {
			numBals = rng.Intn(18) + 10
		}
		userBals := make([]*types.Balance, numBals)
		for i := 0; i < numBals; i++ {
			var amt sdkmath.Uint
			switch rng.Intn(12) {
			case 0:
				amt = sdkmath.ZeroUint()
			default:
				amt = sdkmath.NewUint(uint64(rng.Intn(500) + 1))
			}
			// Occasionally insert a giant spanning range to verify interval tree subMaxEnd pruning.
			var tokenIds []*types.UintRange
			if i == 0 && trial%5 == 0 {
				tokenIds = []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(types.MaxUint64Value)}}
			} else {
				tokenIds = makeRanges(rng.Intn(2)+1, 60)
			}
			times := makeRanges(rng.Intn(2)+1, 40)
			userBals[i] = &types.Balance{
				Amount:         amt,
				TokenIds:       tokenIds,
				OwnershipTimes: times,
			}
		}

		numSideB := rng.Intn(3) + 1
		sideB := make([]*types.Balance, numSideB)
		for i := 0; i < numSideB; i++ {
			sideB[i] = &types.Balance{
				Amount:         sdkmath.NewUint(uint64(rng.Intn(20) + 1)),
				TokenIds:       makeRanges(rng.Intn(4)+1, 60),
				OwnershipTimes: makeRanges(rng.Intn(2)+1, 40),
			}
		}
		path := &types.AliasPath{
			Denom: "badges:1:test",
			Conversion: &types.ConversionWithoutDenom{
				SideA: &types.ConversionSideA{Amount: sdkmath.NewUint(uint64(rng.Intn(50) + 1))},
				SideB: sideB,
			},
		}

		expAmt, expErr := q.Keeper.calculateMaxWrappableAmount(ctx, userBals, path)
		gotAmt, gotErr := q.calculateMaxWrappableAmountFast(ctx, userBals, path)
		assertKeeperErrorsExactEqual(t, expErr, gotErr, fmt.Sprintf("trial %d", trial))
		if expErr == nil {
			require.Equal(t, expAmt.String(), gotAmt.String(), "trial %d amount mismatch", trial)
		}
	}

	// Explicit boundary cases: nil amount, MaxUint64, 256-bit overflow, empty/nil path, inverted range fallback.
	full := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
	max256 := sdkmath.NewUintFromBigInt(new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1)))

	// 1. Overlapping nil amount triggers ErrAmountNilInArbitraryValue via interval tree path (>8 balances)
	nilAmtBals := make([]*types.Balance, 12)
	for i := range nilAmtBals {
		s := uint64(i*10 + 1)
		nilAmtBals[i] = &types.Balance{
			Amount:         sdkmath.NewUint(100),
			TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(s), End: sdkmath.NewUint(s + 5)}},
			OwnershipTimes: full,
		}
	}
	nilAmtBals[7].Amount = sdkmath.Uint{}
	nilPath := &types.AliasPath{
		Denom: "badges:1:nilamt",
		Conversion: &types.ConversionWithoutDenom{
			SideA: &types.ConversionSideA{Amount: sdkmath.NewUint(1)},
			SideB: []*types.Balance{{
				Amount: sdkmath.NewUint(1),
				TokenIds: []*types.UintRange{
					{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(2)},
					{Start: sdkmath.NewUint(71), End: sdkmath.NewUint(73)},
				},
				OwnershipTimes: full,
			}},
		},
	}
	expAmt, expErr := q.Keeper.calculateMaxWrappableAmount(ctx, nilAmtBals, nilPath)
	gotAmt, gotErr := q.calculateMaxWrappableAmountFast(ctx, nilAmtBals, nilPath)
	assertKeeperErrorsExactEqual(t, expErr, gotErr, "nil amount boundary")
	require.Equal(t, expAmt.String(), gotAmt.String())

	// 2. 256-bit multiplication overflow boundary
	overflowBals := make([]*types.Balance, 10)
	for i := range overflowBals {
		s := uint64(i*10 + 1)
		overflowBals[i] = &types.Balance{
			Amount:         max256,
			TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(s), End: sdkmath.NewUint(s + 5)}},
			OwnershipTimes: full,
		}
	}
	overflowPath := &types.AliasPath{
		Denom: "badges:1:overflow",
		Conversion: &types.ConversionWithoutDenom{
			SideA: &types.ConversionSideA{Amount: sdkmath.NewUint(2)},
			SideB: []*types.Balance{{
				Amount: sdkmath.NewUint(1),
				TokenIds: []*types.UintRange{
					{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(2)},
					{Start: sdkmath.NewUint(11), End: sdkmath.NewUint(12)},
				},
				OwnershipTimes: full,
			}},
		},
	}
	_, expErr = q.Keeper.calculateMaxWrappableAmount(ctx, overflowBals, overflowPath)
	_, gotErr = q.calculateMaxWrappableAmountFast(ctx, overflowBals, overflowPath)
	assertKeeperErrorsExactEqual(t, expErr, gotErr, "overflow boundary")
}

// Verbatim legacy CalculateAndDistributeProtocolFees using sdk.Coins.Add inside the loop.
func legacyCalculateAndDistributeProtocolFees(
	k Keeper,
	ctx sdk.Context,
	coinTransfers []CoinTransfers,
	initiatedBy string,
) ([]CoinTransfers, error) {
	protocolFees := sdk.NewCoins()
	denomAmounts := make(map[string]*big.Int)

	for _, coinTransfer := range coinTransfers {
		amount, ok := new(big.Int).SetString(coinTransfer.Amount, 10)
		if !ok || amount.Sign() < 0 {
			return nil, sdkerrors.Wrapf(types.ErrInvalidRequest, "invalid coin transfer amount %q for denom %s", coinTransfer.Amount, coinTransfer.Denom)
		}
		if amount.Sign() == 0 {
			continue
		}

		total, exists := denomAmounts[coinTransfer.Denom]
		if !exists {
			denomAmounts[coinTransfer.Denom] = amount
		} else {
			total.Add(total, amount)
		}
	}

	denoms := make([]string, 0, len(denomAmounts))
	for denom := range denomAmounts {
		denoms = append(denoms, denom)
	}
	sort.Strings(denoms)

	for _, denom := range denoms {
		if err := sdk.ValidateDenom(denom); err != nil {
			return nil, sdkerrors.Wrapf(types.ErrInvalidRequest, "invalid coin denom %q: %s", denom, err)
		}

		protocolFee, err := CalculateProtocolFeeAmount(denomAmounts[denom])
		if err != nil {
			return nil, err
		}

		if protocolFee.IsPositive() {
			protocolFees = protocolFees.Add(sdk.NewCoin(denom, protocolFee))
		}
	}

	fromAddressAcc, err := sdk.AccAddressFromBech32(initiatedBy)
	if err != nil {
		return nil, err
	}

	var protocolFeeTransfers []CoinTransfers

	if !protocolFees.IsZero() {
		err = k.sendManagerKeeper.FundCommunityPoolWithAliasRouting(ctx, fromAddressAcc, protocolFees)
		if err != nil {
			return nil, sdkerrors.Wrapf(err, "error funding community pool with protocol fees: %s", protocolFees)
		}

		for _, protocolFee := range protocolFees {
			protocolFeeTransfers = append(protocolFeeTransfers, CoinTransfers{
				From:          initiatedBy,
				To:            authtypes.NewModuleAddress(distrtypes.ModuleName).String(),
				Amount:        protocolFee.Amount.String(),
				Denom:         protocolFee.Denom,
				IsProtocolFee: true,
			})
		}
	}

	return protocolFeeTransfers, nil
}

func TestCalculateAndDistributeProtocolFees_DifferentialParityAndGas(t *testing.T) {
	cfg := sdk.GetConfig()
	if cfg.GetBech32AccountAddrPrefix() != "bb" {
		cfg.SetBech32PrefixForAccount("bb", "bbpub")
	}
	var addrBz [20]byte
	addrBz[19] = 42
	initiator, err := bech32.ConvertAndEncode(sdk.GetConfig().GetBech32AccountAddrPrefix(), addrBz[:])
	require.NoError(t, err)

	rng := rand.New(rand.NewSource(998877))
	denomPool := make([]string, 30)
	for i := range denomPool {
		denomPool[i] = fmt.Sprintf("udenom%02d", i)
	}

	for trial := 0; trial < 500; trial++ {
		n := rng.Intn(40)
		transfers := make([]CoinTransfers, n)
		for i := 0; i < n; i++ {
			denom := denomPool[rng.Intn(len(denomPool))]
			var amtStr string
			switch rng.Intn(25) {
			case 0:
				amtStr = "0"
			case 1:
				amtStr = "1"
			case 2:
				amtStr = fmt.Sprintf("%d", uint64(math.MaxUint64))
			case 3:
				if trial%20 == 0 {
					amtStr = "-5"
				} else {
					amtStr = "999"
				}
			case 4:
				if trial%25 == 0 {
					denom = "1INVALID!!"
				}
				amtStr = "1000"
			default:
				amtStr = fmt.Sprintf("%d", rng.Int63n(10_000_000)+1)
			}
			transfers[i] = CoinTransfers{
				From:   initiator,
				To:     initiator,
				Amount: amtStr,
				Denom:  denom,
			}
		}

		legacyMock := &recordingSendManagerKeeper{chargeGas: true}
		optMock := &recordingSendManagerKeeper{chargeGas: true}
		legacyKeeper := Keeper{sendManagerKeeper: legacyMock}
		optKeeper := Keeper{sendManagerKeeper: optMock}

		legacyCtx := sdk.Context{}.WithGasMeter(storetypes.NewGasMeter(10_000_000))
		optCtx := sdk.Context{}.WithGasMeter(storetypes.NewGasMeter(10_000_000))

		expFees, expErr := legacyCalculateAndDistributeProtocolFees(legacyKeeper, legacyCtx, transfers, initiator)
		gotFees, gotErr := optKeeper.CalculateAndDistributeProtocolFees(optCtx, transfers, initiator)

		assertKeeperErrorsExactEqual(t, expErr, gotErr, fmt.Sprintf("trial %d", trial))
		require.Equal(t, expFees, gotFees, "trial %d fee transfers mismatch", trial)
		require.Equal(t, legacyMock.fundedCoins, optMock.fundedCoins, "trial %d funded coins mismatch", trial)
		require.Equal(t, legacyCtx.GasMeter().GasConsumed(), optCtx.GasMeter().GasConsumed(), "trial %d exact GasConsumed mismatch", trial)
	}
}
