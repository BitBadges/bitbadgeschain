package keeper

import (
	"fmt"
	"math"
	"math/big"
	"math/rand"
	"slices"
	"strconv"
	"strings"
	"testing"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/runtime"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	"github.com/cosmos/cosmos-sdk/testutil"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/bech32"
	"github.com/stretchr/testify/require"
)

// =============================================================================
// Verbatim Pre-Optimization Legacy References
// =============================================================================

func legacyCalculateRoyaltySplit(amount sdkmath.Int, royaltyBasisPoints sdkmath.Uint) (sdkmath.Int, sdkmath.Int, error) {
	if amount.IsNil() {
		return sdkmath.ZeroInt(), sdkmath.ZeroInt(), sdkerrors.Wrap(types.ErrInvalidRequest, "coin transfer amount is uninitialized")
	}
	if amount.IsNegative() {
		return sdkmath.ZeroInt(), sdkmath.ZeroInt(), sdkerrors.Wrap(types.ErrInvalidRequest, "coin transfer amount cannot be negative")
	}
	if royaltyBasisPoints.IsNil() {
		return sdkmath.ZeroInt(), sdkmath.ZeroInt(), sdkerrors.Wrap(types.ErrUintUnititialized, "royalty percentage is uninitialized")
	}
	if royaltyBasisPoints.GT(sdkmath.NewUint(RoyaltyDivisor)) {
		return sdkmath.ZeroInt(), sdkmath.ZeroInt(), sdkerrors.Wrapf(
			types.ErrInvalidRequest,
			"royalty percentage cannot exceed %d (100%%), got %s",
			RoyaltyDivisor,
			royaltyBasisPoints.String(),
		)
	}
	if amount.IsZero() || royaltyBasisPoints.IsZero() {
		return sdkmath.ZeroInt(), amount, nil
	}
	amountBig := amount.BigInt()
	numerator := new(big.Int).Mul(amountBig, royaltyBasisPoints.BigInt())
	divisor := big.NewInt(RoyaltyDivisor)
	royaltyBig, rem := new(big.Int).QuoRem(numerator, divisor, new(big.Int))
	if rem.Sign() > 0 {
		royaltyBig.Add(royaltyBig, big.NewInt(1))
	}
	if royaltyBig.Cmp(amountBig) > 0 {
		royaltyBig.Set(amountBig)
	}
	royaltyInt := sdkmath.NewIntFromBigInt(royaltyBig)
	remainingInt := amount.Sub(royaltyInt)
	return royaltyInt, remainingInt, nil
}

func legacyExecuteCoinTransfers(
	k Keeper,
	ctx sdk.Context,
	coinTransfers []*types.CoinTransfer,
	transferMetadata TransferMetadata,
	coinTransfersUsed *[]CoinTransfers,
	collection *types.TokenCollection,
	userApprovalSettings *types.UserApprovalSettings,
) (string, error) {
	initiatedBy := transferMetadata.InitiatedBy
	approverAddress := transferMetadata.ApproverAddress
	approvalLevel := transferMetadata.ApprovalLevel
	if len(coinTransfers) == 0 {
		return "", nil
	}

	if userApprovalSettings != nil && (approvalLevel == "incoming" || approvalLevel == "outgoing") {
		if userApprovalSettings.DisableUserCoinTransfers {
			detErrMsg := "user-level coin transfers are disabled by collection approval settings"
			return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
		}
	}

	for _, coinTransfer := range coinTransfers {
		if coinTransfer == nil {
			detErrMsg := "coin transfer is nil"
			return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
		}
		if len(coinTransfer.Coins) == 0 {
			detErrMsg := "coin transfer cannot have empty coins slice"
			return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
		}
		for _, coin := range coinTransfer.Coins {
			if coin == nil {
				detErrMsg := "coin in coin transfer is nil"
				return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
			}
			if coin.Amount.IsNil() || !coin.Amount.IsPositive() {
				detErrMsg := "coin transfer amount must be positive"
				return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
			}
			if err := sdk.ValidateDenom(coin.Denom); err != nil {
				detErrMsg := fmt.Sprintf("invalid coin denom: %s", coin.Denom)
				return detErrMsg, sdkerrors.Wrapf(types.ErrInvalidRequest, "invalid coin denom: %s", err)
			}
		}
	}

	if userApprovalSettings != nil && (approvalLevel == "incoming" || approvalLevel == "outgoing") {
		if len(userApprovalSettings.AllowedDenoms) > 0 {
			for _, ct := range coinTransfers {
				for _, coin := range ct.Coins {
					allowed := false
					for _, denom := range userApprovalSettings.AllowedDenoms {
						if coin.Denom == denom {
							allowed = true
							break
						}
					}
					if !allowed {
						detErrMsg := fmt.Sprintf("denom %s is not allowed by collection approval settings (allowed: %v)", coin.Denom, userApprovalSettings.AllowedDenoms)
						return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
					}
				}
			}
		}
	}

	royalties := &types.UserRoyalties{
		Percentage:    sdkmath.NewUint(0),
		PayoutAddress: "",
	}
	if userApprovalSettings != nil && userApprovalSettings.UserRoyalties != nil {
		royalties = userApprovalSettings.UserRoyalties
	}

	if collection == nil {
		detErrMsg := "collection is nil"
		return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
	}

	royaltyPercentage := royalties.Percentage
	royaltyPayoutAddress := royalties.PayoutAddress

	if royaltyPercentage.IsNil() {
		detErrMsg := "royalty percentage is uninitialized"
		return detErrMsg, sdkerrors.Wrap(types.ErrUintUnititialized, detErrMsg)
	}

	if royaltyPercentage.GT(sdkmath.NewUint(RoyaltyDivisor)) {
		detErrMsg := fmt.Sprintf("royalty percentage cannot exceed %d (100%%), got %s", RoyaltyDivisor, royaltyPercentage.String())
		return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
	}

	if royaltyPercentage.GT(sdkmath.NewUint(0)) {
		if royaltyPayoutAddress == "" {
			detErrMsg := "payout address is required when royalty percentage is greater than 0"
			return detErrMsg, sdkerrors.Wrap(types.ErrInvalidAddress, detErrMsg)
		}
		_, err := sdk.AccAddressFromBech32(royaltyPayoutAddress)
		if err != nil {
			return "", sdkerrors.Wrapf(err, "invalid payout address %s", royaltyPayoutAddress)
		}
	}

	for _, coinTransfer := range coinTransfers {
		for _, coin := range coinTransfer.Coins {
			if coin != nil && CheckStartsWithAliasDenom(coin.Denom) {
				denomCollectionId, err := legacyParseDenomCollectionId(coin.Denom)
				if err == nil {
					targetColId := sdkmath.NewUint(denomCollectionId)
					if targetColId.Equal(collection.CollectionId) {
						detErrMsg := fmt.Sprintf("coinTransfer denom %s references the same collection %s — cyclic alias transfers are not allowed", coin.Denom, targetColId.String())
						return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
					}
					if isCollectionActiveInTransferStack(ctx, targetColId) {
						detErrMsg := fmt.Sprintf("coinTransfer denom %s re-enters active collection %s — cyclic alias transfers are not allowed", coin.Denom, targetColId.String())
						return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
					}
					if getTransferRecursionDepth(ctx) >= MaxTransferRecursionDepth {
						detErrMsg := fmt.Sprintf("coinTransfer denom %s would exceed maximum transfer recursion depth %d", coin.Denom, MaxTransferRecursionDepth)
						return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
					}
				}
			}
		}
	}

	allowedDenoms := k.GetAllowedDenoms(ctx)
	if len(allowedDenoms) > 0 {
		allowedSet := make(map[string]bool, len(allowedDenoms))
		for _, d := range allowedDenoms {
			allowedSet[d] = true
		}
		for _, coinTransfer := range coinTransfers {
			for _, coin := range coinTransfer.Coins {
				if !allowedSet[coin.Denom] && !CheckStartsWithAliasDenom(coin.Denom) {
					detErrMsg := fmt.Sprintf("denom %s is not in the allowed denoms list for coin transfers", coin.Denom)
					return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
				}
			}
		}
	}

	for _, coinTransfer := range coinTransfers {
		coinsToTransfer := coinTransfer.Coins
		to := coinTransfer.To
		if coinTransfer.OverrideToWithInitiator {
			to = initiatedBy
		} else if types.IsMintAddress(to) {
			to = collection.MintEscrowAddress
		}

		toAddressAcc, err := sdk.AccAddressFromBech32(to)
		if err != nil {
			detErrMsg := fmt.Sprintf("invalid to address: %s", to)
			return detErrMsg, sdkerrors.Wrapf(err, "invalid to address: %s", to)
		}
		fromAddressAcc, err := sdk.AccAddressFromBech32(initiatedBy)
		if err != nil {
			detErrMsg := fmt.Sprintf("invalid initiatedBy address: %s", initiatedBy)
			return detErrMsg, sdkerrors.Wrapf(err, "invalid initiatedBy address: %s", initiatedBy)
		}
		if coinTransfer.OverrideFromWithApproverAddress {
			if approverAddress == "" && approvalLevel == "collection" {
				approverAddress = collection.MintEscrowAddress
			}
			if approverAddress == "" {
				detErrMsg := "approver address is required when overrideFromWithApproverAddress is true"
				return detErrMsg, sdkerrors.Wrap(types.ErrInvalidAddress, detErrMsg)
			}
			fromAddressAcc, err = sdk.AccAddressFromBech32(approverAddress)
			if err != nil {
				detErrMsg := fmt.Sprintf("invalid approver address: %s", approverAddress)
				return detErrMsg, sdkerrors.Wrapf(err, "invalid approver address: %s", approverAddress)
			}
		}

		for _, coin := range coinsToTransfer {
			if coin == nil || coin.Amount.IsNil() || !coin.Amount.IsPositive() {
				detErrMsg := "coin transfer amount must be positive"
				return detErrMsg, sdkerrors.Wrap(types.ErrInvalidRequest, detErrMsg)
			}
			if err := sdk.ValidateDenom(coin.Denom); err != nil {
				detErrMsg := fmt.Sprintf("invalid coin denom: %s", coin.Denom)
				return detErrMsg, sdkerrors.Wrapf(types.ErrInvalidRequest, "invalid coin denom: %s", err)
			}
			royaltyAmountInt, remainingAmount, err := legacyCalculateRoyaltySplit(coin.Amount, royaltyPercentage)
			if err != nil {
				detErrMsg := err.Error()
				return detErrMsg, err
			}
			err = k.sendCoinWithRoyalty(
				ctx,
				collection.CollectionId,
				coin,
				royaltyAmountInt,
				remainingAmount,
				fromAddressAcc,
				toAddressAcc,
				royaltyPayoutAddress,
				coinTransfersUsed,
			)
			if err != nil {
				detErrMsg := fmt.Sprintf("insufficient %s balance to complete transfer", formatDenomForDisplay(coin.Denom))
				if err.Error() != "" {
					return detErrMsg, sdkerrors.Wrap(types.ErrUnderflow, err.Error())
				}
				return detErrMsg, sdkerrors.Wrap(types.ErrUnderflow, detErrMsg)
			}
		}
	}

	return "", nil
}

func legacyScaleCoinTransfers(base []*types.CoinTransfer, multiplier sdkmath.Uint) ([]*types.CoinTransfer, error) {
	if multiplier.IsNil() || multiplier.IsZero() {
		return []*types.CoinTransfer{}, nil
	}
	multiplierBig := multiplier.BigInt()
	scaled := make([]*types.CoinTransfer, len(base))
	for i, ct := range base {
		if ct == nil {
			return nil, sdkerrors.Wrap(types.ErrInvalidRequest, "coin transfer is nil")
		}
		scaledCoins := make([]*sdk.Coin, len(ct.Coins))
		for j, coin := range ct.Coins {
			if coin == nil || coin.Amount.IsNil() || !coin.Amount.IsPositive() {
				return nil, sdkerrors.Wrap(types.ErrInvalidRequest, "coin amount must be positive")
			}
			if err := sdk.ValidateDenom(coin.Denom); err != nil {
				return nil, sdkerrors.Wrapf(types.ErrInvalidRequest, "invalid coin denom: %s", err)
			}
			scaledAmt := new(big.Int).Mul(coin.Amount.BigInt(), multiplierBig)
			if scaledAmt.BitLen() > sdkmath.MaxBitLen {
				return nil, sdkerrors.Wrap(types.ErrOverflow, "scaled coin transfer amount exceeds 256-bit maximum")
			}
			scaledCoin := sdk.NewCoin(coin.Denom, sdkmath.NewIntFromBigInt(scaledAmt))
			scaledCoins[j] = &scaledCoin
		}
		scaled[i] = &types.CoinTransfer{
			To:                              ct.To,
			Coins:                           scaledCoins,
			OverrideFromWithApproverAddress: ct.OverrideFromWithApproverAddress,
			OverrideToWithInitiator:         ct.OverrideToWithInitiator,
		}
	}
	return scaled, nil
}

func legacyCalculateProtocolFeeAmount(totalAmount *big.Int) (sdkmath.Int, error) {
	if totalAmount == nil || totalAmount.Sign() < 0 {
		return sdkmath.ZeroInt(), sdkerrors.Wrapf(types.ErrInvalidRequest, "protocol fee base amount must be non-negative")
	}
	if totalAmount.Sign() == 0 {
		return sdkmath.ZeroInt(), nil
	}
	if ProtocolFeeDenominator == 0 {
		return sdkmath.ZeroInt(), sdkerrors.Wrapf(types.ErrInvalidRequest, "protocol fee denominator cannot be zero")
	}
	divisor := big.NewInt(ProtocolFeeDenominator)
	feeBig, rem := new(big.Int).QuoRem(totalAmount, divisor, new(big.Int))
	if rem.Sign() > 0 {
		feeBig.Add(feeBig, big.NewInt(1))
	}
	if feeBig.Cmp(totalAmount) > 0 {
		feeBig.Set(totalAmount)
	}
	if feeBig.BitLen() > sdkmath.MaxBitLen {
		return sdkmath.ZeroInt(), sdkerrors.Wrapf(types.ErrOverflow, "protocol fee amount exceeds 256-bit maximum")
	}
	return sdkmath.NewIntFromBigInt(feeBig), nil
}

func legacyParseDenomCollectionId(denom string) (uint64, error) {
	parts, err := GetPartsFromDenom(denom)
	if err != nil {
		return 0, err
	}
	return strconv.ParseUint(parts[1], 10, 64)
}

func legacyParseDenomPath(denom string) (string, error) {
	parts, err := GetPartsFromDenom(denom)
	if err != nil {
		return "", err
	}
	return strings.Join(parts[2:], ":"), nil
}

func legacyQueryBalanceForIdAndTime(tokenId, timeVal sdkmath.Uint, balances []*types.Balance) (sdkmath.Uint, error) {
	var matchedAmount sdkmath.Uint
	matched := false
	for _, b := range balances {
		if b == nil {
			continue
		}
		tokenMatches := 0
		for _, tr := range b.TokenIds {
			if tr != nil && tr.Start.LTE(tokenId) && tr.End.GTE(tokenId) {
				tokenMatches++
			}
		}
		if tokenMatches == 0 {
			continue
		}
		timeMatches := 0
		for _, tmr := range b.OwnershipTimes {
			if tmr != nil && tmr.Start.LTE(timeVal) && tmr.End.GTE(timeVal) {
				timeMatches++
			}
		}
		if timeMatches == 0 {
			continue
		}
		if b.Amount.IsNil() {
			return sdkmath.ZeroUint(), sdkerrors.Wrap(types.ErrAmountNilInArbitraryValue, "")
		}
		if matched || tokenMatches > 1 || timeMatches > 1 {
			return sdkmath.ZeroUint(), fmt.Errorf("unexpected duplicate")
		}
		matchedAmount = b.Amount
		matched = true
	}
	if !matched {
		return sdkmath.NewUint(0), nil
	}
	return matchedAmount, nil
}

// Pre-optimization calculateMaxWrappableAmountFast (big.Int-based interval tree & alloc-per-step subtractRect)
func legacyCalculateMaxWrappableAmountFastBig(q Querier, ctx sdk.Context, userBalances []*types.Balance, path *types.AliasPath) (sdkmath.Uint, error) {
	if path == nil || path.Conversion == nil || path.Conversion.SideA == nil {
		return sdkmath.NewUint(0), sdkerrors.Wrapf(types.ErrInvalidRequest, "conversion or sideA is nil")
	}
	if len(path.Conversion.SideB) == 0 {
		return sdkmath.NewUint(0), nil
	}
	if path.Conversion.SideA.Amount.IsNil() || path.Conversion.SideA.Amount.IsZero() {
		return sdkmath.NewUint(0), sdkerrors.Wrapf(types.ErrInvalidRequest, "path amount is zero")
	}
	totalUserRects := 0
	for _, b := range userBalances {
		if b == nil {
			return q.Keeper.calculateMaxWrappableAmount(ctx, userBalances, path)
		}
		for _, tr := range b.TokenIds {
			if !isValidRange(tr) {
				return q.Keeper.calculateMaxWrappableAmount(ctx, userBalances, path)
			}
		}
		for _, tmr := range b.OwnershipTimes {
			if !isValidRange(tmr) {
				return q.Keeper.calculateMaxWrappableAmount(ctx, userBalances, path)
			}
		}
		totalUserRects += len(b.TokenIds) * len(b.OwnershipTimes)
	}
	var (
		rectIndex     userBalanceIdIndex
		rectIndexInit bool
	)
	var minConversions *sdkmath.Uint
	for _, pathBalance := range path.Conversion.SideB {
		if pathBalance == nil || pathBalance.Amount.IsNil() {
			return sdkmath.NewUint(0), sdkerrors.Wrapf(types.ErrInvalidRequest, "path balance or amount is nil")
		}
		if pathBalance.Amount.IsZero() {
			return sdkmath.NewUint(0), nil
		}
		if len(pathBalance.TokenIds) == 0 || len(pathBalance.OwnershipTimes) == 0 {
			return sdkmath.NewUint(0), nil
		}
		useIndex := totalUserRects > 8 && (len(path.Conversion.SideB) > 1 || len(pathBalance.TokenIds)*len(pathBalance.OwnershipTimes) > 1)
		if useIndex && !rectIndexInit {
			rectIndex = buildUserBalanceIdIndex(userBalances, totalUserRects)
			rectIndexInit = true
		}
		hasMinUserAmount := false
		var minUserAmount sdkmath.Uint
		for _, reqIdRange := range pathBalance.TokenIds {
			for _, reqTimeRange := range pathBalance.OwnershipTimes {
				qRect := rect2D{idStart: reqIdRange.Start, idEnd: reqIdRange.End, timeStart: reqTimeRange.Start, timeEnd: reqTimeRange.End}
				fullyCovered := false
				matchedAny := false
				var rem []rect2D
				visitRect := func(r userBalanceRect) error {
					if r.timeEnd.LT(qRect.timeStart) || r.timeStart.GT(qRect.timeEnd) {
						return nil
					}
					if r.amount.IsNil() {
						return sdkerrors.Wrap(types.ErrAmountNilInArbitraryValue, "")
					}
					if !hasMinUserAmount || r.amount.LT(minUserAmount) {
						minUserAmount = r.amount
						hasMinUserAmount = true
					}
					if !fullyCovered {
						if r.idStart.LTE(qRect.idStart) && r.idEnd.GTE(qRect.idEnd) &&
							r.timeStart.LTE(qRect.timeStart) && r.timeEnd.GTE(qRect.timeEnd) {
							fullyCovered = true
							rem = nil
						} else {
							if !matchedAny {
								rem = []rect2D{qRect}
							}
							rem = subtractRectInto(rem, rect2D{idStart: r.idStart, idEnd: r.idEnd, timeStart: r.timeStart, timeEnd: r.timeEnd}, make([]rect2D, 0, len(rem)))
							if len(rem) == 0 {
								fullyCovered = true
							}
						}
					}
					matchedAny = true
					return nil
				}
				if useIndex {
					if err := rectIndex.queryOverlapping(0, len(rectIndex.rects)-1, qRect.idStart, qRect.idEnd, visitRect); err != nil {
						return sdkmath.NewUint(0), err
					}
				} else {
					for _, b := range userBalances {
						for _, bIdRange := range b.TokenIds {
							if bIdRange.End.LT(qRect.idStart) || bIdRange.Start.GT(qRect.idEnd) {
								continue
							}
							for _, bTimeRange := range b.OwnershipTimes {
								if err := visitRect(userBalanceRect{idStart: bIdRange.Start, idEnd: bIdRange.End, timeStart: bTimeRange.Start, timeEnd: bTimeRange.End, amount: b.Amount}); err != nil {
									return sdkmath.NewUint(0), err
								}
							}
						}
					}
				}
				if !fullyCovered {
					minUserAmount = sdkmath.ZeroUint()
					hasMinUserAmount = true
				}
			}
		}
		if !hasMinUserAmount {
			return sdkmath.NewUint(0), nil
		}
		conversionsForThisBalance := minUserAmount.Quo(pathBalance.Amount)
		if minConversions == nil || conversionsForThisBalance.LT(*minConversions) {
			c := conversionsForThisBalance
			minConversions = &c
		}
	}
	if minConversions == nil {
		return sdkmath.NewUint(0), nil
	}
	prod := new(big.Int).Mul(minConversions.BigInt(), path.Conversion.SideA.Amount.BigInt())
	if prod.BitLen() > sdkmath.MaxBitLen {
		return sdkmath.NewUint(0), sdkerrors.Wrapf(types.ErrOverflow, "max wrappable amount exceeds 256-bit maximum")
	}
	return sdkmath.NewUintFromBigInt(prod), nil
}

// =============================================================================
// Helpers
// =============================================================================

type sendRecord struct {
	from  string
	to    string
	denom string
	amt   string
}

type trackingSendManagerKeeper struct {
	sends     []sendRecord
	failOnIdx int // -1 for never fail
	chargeGas bool
}

func (m *trackingSendManagerKeeper) SendCoinWithAliasRouting(ctx sdk.Context, from, to sdk.AccAddress, coin *sdk.Coin) error {
	if m.chargeGas && !ctx.IsZero() && ctx.GasMeter() != nil {
		ctx.GasMeter().ConsumeGas(150+uint64(len(coin.Denom)), "mock send coin")
	}
	if m.failOnIdx >= 0 && len(m.sends) == m.failOnIdx {
		return fmt.Errorf("mock insufficient funds")
	}
	m.sends = append(m.sends, sendRecord{
		from:  from.String(),
		to:    to.String(),
		denom: coin.Denom,
		amt:   coin.Amount.String(),
	})
	return nil
}
func (m *trackingSendManagerKeeper) SendCoinsWithAliasRouting(sdk.Context, sdk.AccAddress, sdk.AccAddress, sdk.Coins) error {
	return nil
}
func (m *trackingSendManagerKeeper) FundCommunityPoolWithAliasRouting(sdk.Context, sdk.AccAddress, sdk.Coins) error {
	return nil
}
func (m *trackingSendManagerKeeper) SpendFromCommunityPoolWithAliasRouting(sdk.Context, sdk.AccAddress, sdk.Coins) error {
	return nil
}
func (m *trackingSendManagerKeeper) SendCoinsFromModuleToAccountWithAliasRouting(sdk.Context, string, sdk.AccAddress, sdk.Coins) error {
	return nil
}
func (m *trackingSendManagerKeeper) SendCoinsFromAccountToModuleWithAliasRouting(sdk.Context, sdk.AccAddress, string, sdk.Coins) error {
	return nil
}
func (m *trackingSendManagerKeeper) GetBalanceWithAliasRouting(sdk.Context, sdk.AccAddress, string) (sdk.Coin, error) {
	return sdk.Coin{}, nil
}

func makeBech32Addr(tb testing.TB, seed byte) string {
	tb.Helper()
	cfg := sdk.GetConfig()
	if cfg.GetBech32AccountAddrPrefix() != "bb" {
		cfg.SetBech32PrefixForAccount("bb", "bbpub")
	}
	var bz [20]byte
	bz[19] = seed
	bz[0] = seed ^ 0x5A
	addr, err := bech32.ConvertAndEncode(sdk.GetConfig().GetBech32AccountAddrPrefix(), bz[:])
	require.NoError(tb, err)
	return addr
}

func newCoinTransferTestKeeper(tb testing.TB, sm *trackingSendManagerKeeper, allowedDenoms []string) (Keeper, sdk.Context) {
	tb.Helper()
	key := storetypes.NewKVStoreKey(types.StoreKey)
	tkey := storetypes.NewTransientStoreKey("transient_" + types.StoreKey)

	// Use testutil.DefaultContext (rootmulti + real gaskv KVStore gas metering) so
	// GetAllowedDenoms KVStore reads charge realistic SDK gas and participate in stride-1 OOG tests.
	storeService := runtime.NewKVStoreService(key)
	reg := codectypes.NewInterfaceRegistry()
	cdc := codec.NewProtoCodec(reg)
	k := Keeper{
		cdc:               cdc,
		storeService:      storeService,
		sendManagerKeeper: sm,
	}

	ctx := testutil.DefaultContext(key, tkey).WithGasMeter(storetypes.NewInfiniteGasMeter())
	if len(allowedDenoms) > 0 {
		require.NoError(tb, k.SetParams(ctx, types.Params{AllowedDenoms: allowedDenoms}))
	}
	return k, ctx
}

type singleKeyMemMultiStore struct {
	storetypes.MultiStore
}

func newMeteredKeeperCtx(gm storetypes.GasMeter) sdk.Context {
	return sdk.NewContext(&singleKeyMemMultiStore{}, sdk.Context{}.BlockHeader(), false, nil).WithGasMeter(gm)
}

func captureKeeperPanic(fn func()) (panicked bool, val interface{}) {
	defer func() {
		if r := recover(); r != nil {
			panicked = true
			val = r
		}
	}()
	fn()
	return false, nil
}

// =============================================================================
// Differential Parity & Stride-1 GasMeter OOG Tests
// =============================================================================

func TestCalculateRoyaltySplit_DifferentialAndBoundaryParity(t *testing.T) {
	maxInt256 := sdkmath.NewIntFromBigInt(new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 255), big.NewInt(1)))
	pow64 := sdkmath.NewIntFromBigInt(new(big.Int).Lsh(big.NewInt(1), 64))

	amounts := []sdkmath.Int{
		{},
		sdkmath.NewInt(-1),
		sdkmath.NewInt(0),
		sdkmath.NewInt(1),
		sdkmath.NewInt(99),
		sdkmath.NewInt(100),
		sdkmath.NewInt(9999),
		sdkmath.NewInt(10000),
		sdkmath.NewInt(10001),
		sdkmath.NewInt(math.MaxInt64),
		sdkmath.NewIntFromUint64(math.MaxUint64),
		pow64,
		maxInt256,
	}
	bpsList := []sdkmath.Uint{
		{},
		sdkmath.NewUint(0),
		sdkmath.NewUint(1),
		sdkmath.NewUint(250),
		sdkmath.NewUint(5000),
		sdkmath.NewUint(9999),
		sdkmath.NewUint(10000),
		sdkmath.NewUint(10001),
	}

	for _, amt := range amounts {
		for _, bps := range bpsList {
			wR, wRem, wErr := legacyCalculateRoyaltySplit(amt, bps)
			gR, gRem, gErr := CalculateRoyaltySplit(amt, bps)
			assertKeeperErrorsExactEqual(t, wErr, gErr, fmt.Sprintf("amt=%v bps=%v", amt, bps))
			if wErr == nil {
				require.True(t, wR.Equal(gR), "royalty mismatch: want=%s got=%s", wR, gR)
				require.True(t, wRem.Equal(gRem), "remaining mismatch: want=%s got=%s", wRem, gRem)
				require.True(t, amt.Equal(gR.Add(gRem)), "conservation violated")
			}
		}
	}

	rng := rand.New(rand.NewSource(20260425))
	for trial := 0; trial < 1000; trial++ {
		var amt sdkmath.Int
		if trial%4 == 0 {
			var b [16]byte
			for i := range b {
				b[i] = byte(rng.Intn(256))
			}
			amt = sdkmath.NewIntFromBigInt(new(big.Int).SetBytes(b[:]))
		} else {
			amt = sdkmath.NewIntFromUint64(rng.Uint64())
		}
		bps := sdkmath.NewUint(uint64(rng.Intn(10005)))
		wR, wRem, wErr := legacyCalculateRoyaltySplit(amt, bps)
		gR, gRem, gErr := CalculateRoyaltySplit(amt, bps)
		assertKeeperErrorsExactEqual(t, wErr, gErr, fmt.Sprintf("trial %d", trial))
		if wErr == nil {
			require.True(t, wR.Equal(gR), "trial %d royalty", trial)
			require.True(t, wRem.Equal(gRem), "trial %d remaining", trial)
			require.True(t, amt.Equal(gR.Add(gRem)), "trial %d conservation", trial)
		}
	}
}

func TestExecuteCoinTransfers_DifferentialParityAndStride1GasOOG(t *testing.T) {
	addrA := makeBech32Addr(t, 1)
	addrB := makeBech32Addr(t, 2)
	addrC := makeBech32Addr(t, 3)
	addrPayout := makeBech32Addr(t, 4)
	addrEscrow := makeBech32Addr(t, 5)
	rng := rand.New(rand.NewSource(20260426))

	denomPool := []string{"ubadge", "uatom", "uosmo", "uusdc", "udenom4", "udenom5", "udenom6", "udenom7", "udenom8", "udenom9", "badgeslp:99:wrap"}

	for trial := 0; trial < 300; trial++ {
		var paramsAllowed []string
		switch trial % 5 {
		case 0:
			paramsAllowed = nil
		case 1:
			paramsAllowed = []string{"ubadge"}
		case 2:
			paramsAllowed = denomPool[:5]
		default:
			paramsAllowed = denomPool[:10]
		}

		nCT := rng.Intn(6)
		cts := make([]*types.CoinTransfer, nCT)
		for i := 0; i < nCT; i++ {
			nCoins := 1 + rng.Intn(4)
			coins := make([]*sdk.Coin, nCoins)
			for j := 0; j < nCoins; j++ {
				d := denomPool[rng.Intn(len(denomPool))]
				if trial%37 == 0 && i == 0 && j == 0 {
					d = "badgeslp:42:self" // cyclic self-collection
				}
				c := sdk.NewCoin(d, sdkmath.NewInt(1+rng.Int63n(100000)))
				coins[j] = &c
			}
			to := addrB
			switch rng.Intn(5) {
			case 0:
				to = types.MintAddress
			case 1:
				to = addrA
			case 2:
				if trial%29 == 0 {
					to = "invalid_bech32_to"
				}
			}
			cts[i] = &types.CoinTransfer{
				To:                              to,
				Coins:                           coins,
				OverrideToWithInitiator:         rng.Intn(4) == 0,
				OverrideFromWithApproverAddress: rng.Intn(3) == 0,
			}
		}

		level := "collection"
		if trial%3 == 1 {
			level = "outgoing"
		} else if trial%3 == 2 {
			level = "incoming"
		}
		approver := addrC
		if trial%11 == 0 {
			approver = ""
		}
		meta := TransferMetadata{
			InitiatedBy:     addrA,
			ApproverAddress: approver,
			ApprovalLevel:   level,
		}
		if trial%41 == 0 {
			meta.InitiatedBy = "invalid_init"
		}

		var settings *types.UserApprovalSettings
		if rng.Intn(2) == 0 {
			var userAllowed []string
			switch rng.Intn(4) {
			case 1:
				userAllowed = []string{"ubadge"}
			case 2:
				userAllowed = denomPool[:4]
			case 3:
				userAllowed = append([]string{}, denomPool...)
			}
			var royalties *types.UserRoyalties
			if rng.Intn(2) == 0 {
				bps := uint64(rng.Intn(3000))
				if rng.Intn(5) == 0 {
					bps = 10000
				}
				royalties = &types.UserRoyalties{
					Percentage:    sdkmath.NewUint(bps),
					PayoutAddress: addrPayout,
				}
			}
			settings = &types.UserApprovalSettings{
				AllowedDenoms:            userAllowed,
				UserRoyalties:            royalties,
				DisableUserCoinTransfers: rng.Intn(15) == 0,
			}
		}

		col := &types.TokenCollection{
			CollectionId:      sdkmath.NewUint(42),
			MintEscrowAddress: addrEscrow,
		}

		failIdx := -1
		if trial%19 == 0 {
			failIdx = rng.Intn(3)
		}
		legSM := &trackingSendManagerKeeper{failOnIdx: failIdx, chargeGas: true}
		optSM := &trackingSendManagerKeeper{failOnIdx: failIdx, chargeGas: true}
		legK, legCtx := newCoinTransferTestKeeper(t, legSM, paramsAllowed)
		optK, optCtx := newCoinTransferTestKeeper(t, optSM, paramsAllowed)

		// Reset gas meters after SetParams setup
		legCtx = legCtx.WithGasMeter(storetypes.NewInfiniteGasMeter())
		optCtx = optCtx.WithGasMeter(storetypes.NewInfiniteGasMeter())

		legUsed := []CoinTransfers{}
		optUsed := []CoinTransfers{}

		wMsg, wErr := legacyExecuteCoinTransfers(legK, legCtx, cts, meta, &legUsed, col, settings)
		gMsg, gErr := optK.ExecuteCoinTransfers(optCtx, cts, meta, &optUsed, col, settings)

		require.Equal(t, wMsg, gMsg, "trial %d detErrMsg mismatch", trial)
		assertKeeperErrorsExactEqual(t, wErr, gErr, fmt.Sprintf("trial %d", trial))
		require.Equal(t, legUsed, optUsed, "trial %d coinTransfersUsed mismatch", trial)
		require.Equal(t, legSM.sends, optSM.sends, "trial %d send calls mismatch", trial)
		require.Equal(t, legCtx.GasMeter().GasConsumed(), optCtx.GasMeter().GasConsumed(), "trial %d exact gas mismatch", trial)
	}

	// Stride-1 finite-GasMeter OOG parity
	c1 := sdk.NewCoin("ubadge", sdkmath.NewInt(10000))
	c2 := sdk.NewCoin("uatom", sdkmath.NewInt(5000))
	oogCTs := []*types.CoinTransfer{
		{To: addrB, Coins: []*sdk.Coin{&c1, &c2}},
		{To: types.MintAddress, Coins: []*sdk.Coin{&c1}, OverrideFromWithApproverAddress: true},
	}
	oogMeta := TransferMetadata{InitiatedBy: addrA, ApproverAddress: addrC, ApprovalLevel: "outgoing"}
	oogSettings := &types.UserApprovalSettings{
		AllowedDenoms: []string{"ubadge", "uatom"},
		UserRoyalties: &types.UserRoyalties{Percentage: sdkmath.NewUint(500), PayoutAddress: addrPayout},
	}
	oogCol := &types.TokenCollection{CollectionId: sdkmath.NewUint(7), MintEscrowAddress: addrEscrow}

	probeSM := &trackingSendManagerKeeper{failOnIdx: -1, chargeGas: true}
	probeK, probeCtx := newCoinTransferTestKeeper(t, probeSM, []string{"ubadge", "uatom"})
	probeCtx = probeCtx.WithGasMeter(storetypes.NewInfiniteGasMeter())
	probeUsed := []CoinTransfers{}
	_, err := legacyExecuteCoinTransfers(probeK, probeCtx, oogCTs, oogMeta, &probeUsed, oogCol, oogSettings)
	require.NoError(t, err)
	totalGas := probeCtx.GasMeter().GasConsumed()
	// Verify real gaskv KVStore read gas for GetAllowedDenoms (>1000 ReadCostFlat) is included.
	require.Greater(t, totalGas, uint64(1000))

	legSM := &trackingSendManagerKeeper{failOnIdx: -1, chargeGas: true}
	optSM := &trackingSendManagerKeeper{failOnIdx: -1, chargeGas: true}
	legK, baseLegCtx := newCoinTransferTestKeeper(t, legSM, []string{"ubadge", "uatom"})
	optK, baseOptCtx := newCoinTransferTestKeeper(t, optSM, []string{"ubadge", "uatom"})

	for limit := uint64(0); limit <= totalGas+50; limit++ {
		legSM.sends = legSM.sends[:0]
		optSM.sends = optSM.sends[:0]
		legGM := storetypes.NewGasMeter(limit)
		optGM := storetypes.NewGasMeter(limit)
		legCtx := baseLegCtx.WithGasMeter(legGM)
		optCtx := baseOptCtx.WithGasMeter(optGM)

		legUsed, optUsed := []CoinTransfers{}, []CoinTransfers{}
		var wMsg, gMsg string
		var wErr, gErr error
		legPan, legVal := captureKeeperPanic(func() {
			wMsg, wErr = legacyExecuteCoinTransfers(legK, legCtx, oogCTs, oogMeta, &legUsed, oogCol, oogSettings)
		})
		optPan, optVal := captureKeeperPanic(func() {
			gMsg, gErr = optK.ExecuteCoinTransfers(optCtx, oogCTs, oogMeta, &optUsed, oogCol, oogSettings)
		})
		require.Equal(t, legPan, optPan, "limit %d", limit)
		if legPan {
			require.Equal(t, fmt.Sprintf("%T:%v", legVal, legVal), fmt.Sprintf("%T:%v", optVal, optVal), "limit %d", limit)
		} else {
			require.Equal(t, wMsg, gMsg, "limit %d", limit)
			assertKeeperErrorsExactEqual(t, wErr, gErr, fmt.Sprintf("limit %d", limit))
			require.Equal(t, legUsed, optUsed, "limit %d", limit)
		}
		require.Equal(t, legGM.GasConsumed(), optGM.GasConsumed(), "limit %d", limit)
	}
}

func TestScaleCoinTransfers_ProtocolFee_AndParseDenom_DifferentialParity(t *testing.T) {
	// 1. scaleCoinTransfers
	rng := rand.New(rand.NewSource(20260427))
	muls := []sdkmath.Uint{
		{},
		sdkmath.NewUint(0),
		sdkmath.NewUint(1),
		sdkmath.NewUint(7),
		sdkmath.NewUint(math.MaxUint64),
		sdkmath.NewUintFromBigInt(new(big.Int).Lsh(big.NewInt(1), 200)),
	}
	for _, mul := range muls {
		c1 := sdk.NewCoin("ubadge", sdkmath.NewInt(12345))
		c2 := sdk.NewCoin("uatom", sdkmath.NewIntFromUint64(math.MaxUint64))
		base := []*types.CoinTransfer{{To: "bb1dest", Coins: []*sdk.Coin{&c1, &c2}}}
		w, wErr := legacyScaleCoinTransfers(base, mul)
		g, gErr := scaleCoinTransfers(base, mul)
		assertKeeperErrorsExactEqual(t, wErr, gErr, fmt.Sprintf("mul=%v", mul))
		if wErr == nil {
			require.Equal(t, w, g)
		}
	}

	// 2. CalculateProtocolFeeAmount boundaries + randomized
	bigVals := []*big.Int{
		nil,
		big.NewInt(-1),
		big.NewInt(0),
		big.NewInt(1),
		big.NewInt(999),
		big.NewInt(1000),
		big.NewInt(1001),
		new(big.Int).SetUint64(math.MaxUint64),
		new(big.Int).Lsh(big.NewInt(1), 128),
		new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1)),
		new(big.Int).Lsh(big.NewInt(1), 270), // overflow
	}
	for _, v := range bigVals {
		w, wErr := legacyCalculateProtocolFeeAmount(v)
		g, gErr := CalculateProtocolFeeAmount(v)
		assertKeeperErrorsExactEqual(t, wErr, gErr, fmt.Sprintf("v=%v", v))
		if wErr == nil {
			require.Equal(t, w, g)
		}
	}

	// Empty coinTransfers with valid & invalid initiator Bech32 parity
	validInit := makeBech32Addr(t, 9)
	for _, initAddr := range []string{validInit, "not_valid_bech32", ""} {
		legK := Keeper{sendManagerKeeper: &recordingSendManagerKeeper{}}
		optK := Keeper{sendManagerKeeper: &recordingSendManagerKeeper{}}
		w, wErr := legacyCalculateAndDistributeProtocolFees(legK, sdk.Context{}, nil, initAddr)
		g, gErr := optK.CalculateAndDistributeProtocolFees(sdk.Context{}, nil, initAddr)
		assertKeeperErrorsExactEqual(t, wErr, gErr, "empty "+initAddr)
		require.Equal(t, w, g)
	}

	// 3. ParseDenomCollectionId & ParseDenomPath parity
	denomCases := []string{
		"",
		"ubadge",
		"badges:1",
		"badges:1:",
		"badges:1:wrap",
		"badges:42:a:b:c",
		"badgeslp:18446744073709551615:path:with:colons",
		"badgeslp:notanumber:path",
		"badgeslp::emptyid",
		"other:1:path",
	}
	for i := 0; i < 200; i++ {
		prefix := "badges:"
		if rng.Intn(2) == 0 {
			prefix = "badgeslp:"
		}
		denomCases = append(denomCases, fmt.Sprintf("%s%d:seg%d:extra%d", prefix, rng.Uint64(), rng.Intn(10), rng.Intn(10)))
	}
	for _, d := range denomCases {
		wID, wErr1 := legacyParseDenomCollectionId(d)
		gID, gErr1 := ParseDenomCollectionId(d)
		assertKeeperErrorsExactEqual(t, wErr1, gErr1, "id "+d)
		require.Equal(t, wID, gID, "id "+d)

		wPath, wErr2 := legacyParseDenomPath(d)
		gPath, gErr2 := ParseDenomPath(d)
		assertKeeperErrorsExactEqual(t, wErr2, gErr2, "path "+d)
		require.Equal(t, wPath, gPath, "path "+d)
	}
}

func TestGetFirstMatchOnlyWithApprovalCriteria_Stride1GasOOGAndEmptyRangeParity(t *testing.T) {
	// Empty range slice with non-CollectionApproval ArbitraryValue must NOT panic
	permsEmpty := []*types.UniversalPermission{
		{TokenIds: []*types.UintRange{}, UsesTokenIds: true, ArbitraryValue: "not-a-collection-approval"},
	}
	got, err := GetFirstMatchOnlyWithApprovalCriteria(sdk.Context{}, permsEmpty)
	require.NoError(t, err)
	require.Empty(t, got)

	// Stride-1 finite-GasMeter OOG parity
	perms := []*types.UniversalPermission{
		{
			TokenIds:     []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(10)}, {Start: sdkmath.NewUint(15), End: sdkmath.NewUint(25)}},
			UsesTokenIds: true,
			ArbitraryValue: &types.CollectionApproval{
				ApprovalId: "a1", Uri: "u1", CustomData: "c1",
			},
		},
		{
			TokenIds:     []*types.UintRange{{Start: sdkmath.NewUint(5), End: sdkmath.NewUint(20)}},
			UsesTokenIds: true,
			ArbitraryValue: &types.CollectionApproval{
				ApprovalId: "a2", Uri: "u2", CustomData: "c2",
			},
		},
	}
	probe := newMeteredKeeperCtx(storetypes.NewInfiniteGasMeter())
	_, err = legacyGetFirstMatchOnlyWithApprovalCriteria(probe, perms)
	require.NoError(t, err)
	totalGas := probe.GasMeter().GasConsumed()
	require.Greater(t, totalGas, uint64(0))

	for limit := uint64(0); limit <= totalGas+25; limit++ {
		legGM := storetypes.NewGasMeter(limit)
		optGM := storetypes.NewGasMeter(limit)
		var want, got []*types.UniversalPermissionDetails
		var wErr, gErr error
		legPan, legVal := captureKeeperPanic(func() {
			want, wErr = legacyGetFirstMatchOnlyWithApprovalCriteria(newMeteredKeeperCtx(legGM), perms)
		})
		optPan, optVal := captureKeeperPanic(func() {
			got, gErr = GetFirstMatchOnlyWithApprovalCriteria(newMeteredKeeperCtx(optGM), perms)
		})
		require.Equal(t, legPan, optPan, "limit %d", limit)
		if legPan {
			require.Equal(t, fmt.Sprintf("%T:%v", legVal, legVal), fmt.Sprintf("%T:%v", optVal, optVal), "limit %d", limit)
		} else {
			require.Equal(t, wErr, gErr, "limit %d", limit)
			require.Equal(t, want, got, "limit %d", limit)
		}
		require.Equal(t, legGM.GasConsumed(), optGM.GasConsumed(), "limit %d", limit)
	}
}

func TestWrappableAndQueryBalanceForIdAndTime_ExtendedEdgeParity(t *testing.T) {
	q := Querier{Keeper: &Keeper{}}
	ctx := sdk.Context{}

	// 1. Unindexed single-rect path (totalUserRects = 500, SideB len = 1, 1x1 range)
	userBals, path := makeWrappableFixture(500, 1)
	exp, expErr := q.Keeper.calculateMaxWrappableAmount(ctx, userBals, path)
	got, gotErr := q.calculateMaxWrappableAmountFast(ctx, userBals, path)
	assertKeeperErrorsExactEqual(t, expErr, gotErr, "500x1")
	require.Equal(t, exp, got)

	// 2. Uncovered early-exit WITH nil amount in a later overlapping rect MUST still return ErrAmountNilInArbitraryValue
	full := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
	balsWithNil := []*types.Balance{
		{Amount: sdkmath.NewUint(0), TokenIds: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(5)}}, OwnershipTimes: full},
		{Amount: sdkmath.Uint{}, TokenIds: []*types.UintRange{{Start: sdkmath.NewUint(10), End: sdkmath.NewUint(15)}}, OwnershipTimes: full},
	}
	pathWithNil := &types.AliasPath{
		Denom: "badges:1:nilcheck",
		Conversion: &types.ConversionWithoutDenom{
			SideA: &types.ConversionSideA{Amount: sdkmath.NewUint(1)},
			SideB: []*types.Balance{{
				Amount: sdkmath.NewUint(1),
				TokenIds: []*types.UintRange{
					{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(5)},   // hits amount 0 first
					{Start: sdkmath.NewUint(10), End: sdkmath.NewUint(15)}, // hits nil amount second
				},
				OwnershipTimes: full,
			}},
		},
	}
	exp, expErr = q.Keeper.calculateMaxWrappableAmount(ctx, balsWithNil, pathWithNil)
	got, gotErr = q.calculateMaxWrappableAmountFast(ctx, balsWithNil, pathWithNil)
	assertKeeperErrorsExactEqual(t, expErr, gotErr, "nil amount after zero")
	require.Equal(t, exp, got)

	// 3. >uint64 256-bit ranges fallback in calculateMaxWrappableAmountFast and queryBalanceForIdAndTime
	bigStart := sdkmath.NewUintFromBigInt(new(big.Int).Lsh(big.NewInt(1), 80))
	bigEnd := bigStart.AddUint64(100)
	bigBals := []*types.Balance{{
		Amount:         sdkmath.NewUint(50),
		TokenIds:       []*types.UintRange{{Start: bigStart, End: bigEnd}},
		OwnershipTimes: full,
	}}
	bigPath := &types.AliasPath{
		Denom: "badges:1:big",
		Conversion: &types.ConversionWithoutDenom{
			SideA: &types.ConversionSideA{Amount: sdkmath.NewUint(3)},
			SideB: []*types.Balance{{
				Amount:         sdkmath.NewUint(10),
				TokenIds:       []*types.UintRange{{Start: bigStart.AddUint64(10), End: bigStart.AddUint64(20)}},
				OwnershipTimes: full,
			}},
		},
	}
	exp, expErr = q.Keeper.calculateMaxWrappableAmount(ctx, bigBals, bigPath)
	got, gotErr = q.calculateMaxWrappableAmountFast(ctx, bigBals, bigPath)
	assertKeeperErrorsExactEqual(t, expErr, gotErr, "256bit wrappable")
	require.Equal(t, exp, got)

	// queryBalanceForIdAndTime parity across uint64 and 256-bit points
	for _, pt := range []sdkmath.Uint{sdkmath.NewUint(1), sdkmath.NewUint(50), sdkmath.NewUint(math.MaxUint64), bigStart.AddUint64(5)} {
		wAmt, wErr := legacyQueryBalanceForIdAndTime(pt, sdkmath.NewUint(100), bigBals)
		gAmt, gErr := queryBalanceForIdAndTime(pt, sdkmath.NewUint(100), bigBals)
		require.Equal(t, wErr == nil, gErr == nil)
		if wErr == nil {
			require.Equal(t, wAmt, gAmt)
		}
	}

	// Counterexample parity: uninitialized End when Start > pt must short-circuit without panicking,
	// while Start <= pt with uninitialized End or uninitialized Start must preserve exact panic parity.
	shortCircuitBals := []*types.Balance{
		{
			Amount:         sdkmath.NewUint(99),
			TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(100), End: sdkmath.Uint{}}},
			OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(200)}},
		},
		{
			Amount:         sdkmath.NewUint(77),
			TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(50)}},
			OwnershipTimes: []*types.UintRange{{Start: sdkmath.NewUint(500), End: sdkmath.Uint{}}},
		},
	}
	wAmt, wErr := legacyQueryBalanceForIdAndTime(sdkmath.NewUint(25), sdkmath.NewUint(100), shortCircuitBals)
	gAmt, gErr := queryBalanceForIdAndTime(sdkmath.NewUint(25), sdkmath.NewUint(100), shortCircuitBals)
	require.NoError(t, wErr)
	require.NoError(t, gErr)
	require.Equal(t, wAmt, gAmt)

	for _, panicCase := range []struct {
		name string
		bals []*types.Balance
		tok  sdkmath.Uint
		tm   sdkmath.Uint
	}{
		{
			name: "nil_end_with_start_lte_tok",
			bals: []*types.Balance{{
				Amount:         sdkmath.NewUint(1),
				TokenIds:       []*types.UintRange{{Start: sdkmath.NewUint(10), End: sdkmath.Uint{}}},
				OwnershipTimes: full,
			}},
			tok: sdkmath.NewUint(25),
			tm:  sdkmath.NewUint(100),
		},
		{
			name: "nil_start",
			bals: []*types.Balance{{
				Amount:         sdkmath.NewUint(1),
				TokenIds:       []*types.UintRange{{Start: sdkmath.Uint{}, End: sdkmath.NewUint(50)}},
				OwnershipTimes: full,
			}},
			tok: sdkmath.NewUint(25),
			tm:  sdkmath.NewUint(100),
		},
	} {
		wPan, _ := captureKeeperPanic(func() { _, _ = legacyQueryBalanceForIdAndTime(panicCase.tok, panicCase.tm, panicCase.bals) })
		gPan, _ := captureKeeperPanic(func() { _, _ = queryBalanceForIdAndTime(panicCase.tok, panicCase.tm, panicCase.bals) })
		require.Equal(t, wPan, gPan, panicCase.name)
		require.True(t, gPan, panicCase.name)
	}
}

// =============================================================================
// Reproducible Before (Legacy) vs After (Optimized) Benchmarks
// =============================================================================

func BenchmarkCalculateRoyaltySplit_Uint64(b *testing.B) {
	amt := sdkmath.NewInt(1_234_567_890)
	bps := sdkmath.NewUint(250)
	b.Run("Before_Legacy", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			r, rem, err := legacyCalculateRoyaltySplit(amt, bps)
			if err != nil || r.IsZero() || rem.IsZero() {
				b.Fatal(err)
			}
		}
	})
	b.Run("After_Optimized", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			r, rem, err := CalculateRoyaltySplit(amt, bps)
			if err != nil || r.IsZero() || rem.IsZero() {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkExecuteCoinTransfers_10x5WithRoyalty(b *testing.B) {
	addrA := makeBech32Addr(b, 11)
	addrB := makeBech32Addr(b, 12)
	addrPayout := makeBech32Addr(b, 13)
	addrEscrow := makeBech32Addr(b, 14)

	cts := make([]*types.CoinTransfer, 10)
	for i := range cts {
		coins := make([]*sdk.Coin, 5)
		for j := range coins {
			c := sdk.NewCoin(fmt.Sprintf("udenom%d", j), sdkmath.NewInt(10000+int64(j)))
			coins[j] = &c
		}
		cts[i] = &types.CoinTransfer{To: addrB, Coins: coins}
	}
	meta := TransferMetadata{InitiatedBy: addrA, ApprovalLevel: "outgoing"}
	settings := &types.UserApprovalSettings{
		AllowedDenoms: []string{"udenom0", "udenom1", "udenom2", "udenom3", "udenom4"},
		UserRoyalties: &types.UserRoyalties{Percentage: sdkmath.NewUint(250), PayoutAddress: addrPayout},
	}
	col := &types.TokenCollection{CollectionId: sdkmath.NewUint(1), MintEscrowAddress: addrEscrow}

	b.Run("Before_Legacy", func(b *testing.B) {
		sm := &trackingSendManagerKeeper{failOnIdx: -1}
		k, ctx := newCoinTransferTestKeeper(b, sm, []string{"udenom0", "udenom1", "udenom2", "udenom3", "udenom4"})
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			sm.sends = sm.sends[:0]
			used := []CoinTransfers{}
			if _, err := legacyExecuteCoinTransfers(k, ctx, cts, meta, &used, col, settings); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("After_Optimized", func(b *testing.B) {
		sm := &trackingSendManagerKeeper{failOnIdx: -1}
		k, ctx := newCoinTransferTestKeeper(b, sm, []string{"udenom0", "udenom1", "udenom2", "udenom3", "udenom4"})
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			sm.sends = sm.sends[:0]
			used := []CoinTransfers{}
			if _, err := k.ExecuteCoinTransfers(ctx, cts, meta, &used, col, settings); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkScaleCoinTransfers_10x5(b *testing.B) {
	cts := make([]*types.CoinTransfer, 10)
	for i := range cts {
		coins := make([]*sdk.Coin, 5)
		for j := range coins {
			c := sdk.NewCoin(fmt.Sprintf("udenom%d", j), sdkmath.NewInt(10000+int64(j)))
			coins[j] = &c
		}
		cts[i] = &types.CoinTransfer{To: "bb1dest", Coins: coins}
	}
	mul := sdkmath.NewUint(25)

	b.Run("Before_Legacy", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := legacyScaleCoinTransfers(cts, mul); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("After_Optimized", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := scaleCoinTransfers(cts, mul); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkCalculateProtocolFeeAmount_Uint64(b *testing.B) {
	amt := big.NewInt(1_234_567_890)
	b.Run("Before_Legacy", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := legacyCalculateProtocolFeeAmount(amt); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("After_Optimized", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := CalculateProtocolFeeAmount(amt); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkCalculateAndDistributeProtocolFees_Empty(b *testing.B) {
	initiator := makeBech32Addr(b, 15)
	k := Keeper{sendManagerKeeper: &recordingSendManagerKeeper{}}
	ctx := sdk.Context{}

	b.Run("Before_Legacy", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := legacyCalculateAndDistributeProtocolFees(k, ctx, nil, initiator); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("After_Optimized", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := k.CalculateAndDistributeProtocolFees(ctx, nil, initiator); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkParseDenomCollectionIdAndPath(b *testing.B) {
	denom := "badgeslp:42:my:alias:path"
	b.Run("Before_Legacy", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := legacyParseDenomCollectionId(denom); err != nil {
				b.Fatal(err)
			}
			if _, err := legacyParseDenomPath(denom); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("After_Optimized", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := ParseDenomCollectionId(denom); err != nil {
				b.Fatal(err)
			}
			if _, err := ParseDenomPath(denom); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkGetFirstMatchOnlyWithApprovalCriteria_20Perms(b *testing.B) {
	perms := make([]*types.UniversalPermission, 20)
	for i := range perms {
		s := uint64(i*5 + 1)
		perms[i] = &types.UniversalPermission{
			TokenIds:     []*types.UintRange{{Start: sdkmath.NewUint(s), End: sdkmath.NewUint(s + 10)}},
			UsesTokenIds: true,
			ArbitraryValue: &types.CollectionApproval{
				ApprovalId: fmt.Sprintf("app-%d", i),
				Uri:        fmt.Sprintf("uri-%d", i),
			},
		}
	}
	ctx := newMeteredKeeperCtx(storetypes.NewInfiniteGasMeter())

	b.Run("Before_Legacy", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			res, err := legacyGetFirstMatchOnlyWithApprovalCriteria(ctx, perms)
			if err != nil || len(res) == 0 {
				b.Fatal(err)
			}
		}
	})
	b.Run("After_Optimized", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			res, err := GetFirstMatchOnlyWithApprovalCriteria(ctx, perms)
			if err != nil || len(res) == 0 {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkCalculateMaxWrappableAmountFast_Compare(b *testing.B) {
	q := Querier{Keeper: &Keeper{}}
	ctx := sdk.Context{}

	for _, tc := range []struct {
		name     string
		nBals    int
		nQueries int
	}{
		{"500x100_Indexed", 500, 100},
		{"500x1_Unindexed", 500, 1},
	} {
		userBalances, path := makeWrappableFixture(tc.nBals, tc.nQueries)
		b.Run(tc.name+"/Before_BigInt", func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				amt, err := legacyCalculateMaxWrappableAmountFastBig(q, ctx, userBalances, path)
				if err != nil || amt.IsZero() {
					b.Fatalf("unexpected: amt=%s err=%v", amt, err)
				}
			}
		})
		b.Run(tc.name+"/After_U64FastPath", func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				amt, err := q.calculateMaxWrappableAmountFast(ctx, userBalances, path)
				if err != nil || amt.IsZero() {
					b.Fatalf("unexpected: amt=%s err=%v", amt, err)
				}
			}
		})
	}
	// Split-coverage fixture: each query spans two adjacent user balance ranges so subtractRect runs heavily.
	splitBals, _ := makeWrappableFixture(500, 1)
	fullTime := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(types.MaxUint64Value)}}
	splitQueries := make([]*types.UintRange, 100)
	for i := range splitQueries {
		// Adjacent user balances cover [i*20+1, i*20+10] and [i*20+11, i*20+20]
		s := uint64(i*20 + 5)
		splitQueries[i] = &types.UintRange{Start: sdkmath.NewUint(s), End: sdkmath.NewUint(s + 12)}
	}
	splitPath := &types.AliasPath{
		Denom: "badges:1:wrap-split",
		Conversion: &types.ConversionWithoutDenom{
			SideA: &types.ConversionSideA{Amount: sdkmath.NewUint(10)},
			SideB: []*types.Balance{{
				Amount:         sdkmath.NewUint(2),
				TokenIds:       splitQueries,
				OwnershipTimes: fullTime,
			}},
		},
	}
	b.Run("500x100_SplitCoverage/Before_BigInt", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			amt, err := legacyCalculateMaxWrappableAmountFastBig(q, ctx, splitBals, splitPath)
			if err != nil || amt.IsZero() {
				b.Fatalf("unexpected: amt=%s err=%v", amt, err)
			}
		}
	})
	b.Run("500x100_SplitCoverage/After_U64FastPath", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			amt, err := q.calculateMaxWrappableAmountFast(ctx, splitBals, splitPath)
			if err != nil || amt.IsZero() {
				b.Fatalf("unexpected: amt=%s err=%v", amt, err)
			}
		}
	})
}

func BenchmarkQueryBalanceForIdAndTime_500(b *testing.B) {
	bals, _ := makeWrappableFixture(500, 1)
	tokID := sdkmath.NewUint(4955)
	timeVal := sdkmath.NewUint(1000)

	b.Run("Before_Legacy", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			amt, err := legacyQueryBalanceForIdAndTime(tokID, timeVal, bals)
			if err != nil || amt.IsZero() {
				b.Fatal(err)
			}
		}
	})
	b.Run("After_Optimized", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			amt, err := queryBalanceForIdAndTime(tokID, timeVal, bals)
			if err != nil || amt.IsZero() {
				b.Fatal(err)
			}
		}
	})
}

var _ = slices.SortFunc[[]int]
