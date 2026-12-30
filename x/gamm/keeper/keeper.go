package keeper

import (
	"fmt"
	"strings"

	errorsmod "cosmossdk.io/errors"
	"github.com/bitbadges/bitbadgeschain/x/gamm/types"

	"github.com/cosmos/cosmos-sdk/codec"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	transfertypes "github.com/lfdt-ibc/ibc-go/v11/modules/apps/transfer/types"
	clienttypes "github.com/lfdt-ibc/ibc-go/v11/modules/core/02-client/types"

	sdkmath "cosmossdk.io/math"
	poolmanagertypes "github.com/bitbadges/bitbadgeschain/x/poolmanager/types"
	tokenizationkeeper "github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	tokenizationtypes "github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

func permContains(perms []string, perm string) bool {
	for _, v := range perms {
		if v == perm {
			return true
		}
	}

	return false
}

type Keeper struct {
	storeKey storetypes.StoreKey
	cdc      codec.BinaryCodec

	// keepers
	accountKeeper       types.AccountKeeper
	bankKeeper          types.BankKeeper
	communityPoolKeeper types.CommunityPoolKeeper
	poolManager         types.PoolManager
	tokenizationKeeper  *tokenizationkeeper.Keeper
	sendManagerKeeper   types.SendManagerKeeper
	transferKeeper      types.TransferKeeper

	// IBC keepers (optional, for IBC transfer functionality)
	ics4Wrapper   types.ICS4Wrapper
	channelKeeper types.ChannelKeeper
}

func NewKeeper(
	cdc codec.BinaryCodec, storeKey storetypes.StoreKey, accountKeeper types.AccountKeeper, bankKeeper types.BankKeeper, communityPoolKeeper types.CommunityPoolKeeper, tokenizationKeeper *tokenizationkeeper.Keeper,
	sendManagerKeeper types.SendManagerKeeper,
	transferKeeper types.TransferKeeper,
	ics4Wrapper types.ICS4Wrapper,
	channelKeeper types.ChannelKeeper,
) Keeper {
	// Ensure that the module account are set.
	moduleAddr, perms := accountKeeper.GetModuleAddressAndPermissions(types.ModuleName)
	if moduleAddr == nil {
		panic(fmt.Sprintf("%s module account has not been set", types.ModuleName))
	}
	if !permContains(perms, authtypes.Minter) {
		panic(fmt.Sprintf("%s module account should have the minter permission", types.ModuleName))
	}
	if !permContains(perms, authtypes.Burner) {
		panic(fmt.Sprintf("%s module account should have the burner permission", types.ModuleName))
	}
	return Keeper{
		storeKey: storeKey,
		cdc:      cdc,
		// keepers
		accountKeeper:       accountKeeper,
		bankKeeper:          bankKeeper,
		communityPoolKeeper: communityPoolKeeper,
		tokenizationKeeper:  tokenizationKeeper,
		sendManagerKeeper:   sendManagerKeeper,
		transferKeeper:      transferKeeper,
		ics4Wrapper:         ics4Wrapper,
		channelKeeper:       channelKeeper,
	}
}

func (k *Keeper) SetPoolManager(poolManager types.PoolManager) {
	k.poolManager = poolManager
}

func (k Keeper) GetPoolManager() types.PoolManager {
	return k.poolManager
}

// ExecuteIBCTransfer executes an IBC transfer by delegating to the IBC
// transfer module, which correctly escrows native tokens or burns IBC
// vouchers before sending the packet.
func (k Keeper) ExecuteIBCTransfer(ctx sdk.Context, sender sdk.AccAddress, ibcTransferInfo *types.IBCTransferInfo, token sdk.Coin) error {
	if ibcTransferInfo == nil {
		return fmt.Errorf("ibc_transfer_info cannot be nil")
	}

	if k.transferKeeper == nil {
		return fmt.Errorf("transfer keeper not set")
	}

	// Use timeout_timestamp from message, or default to current time + 5 minutes
	timeoutTimestamp := ibcTransferInfo.TimeoutTimestamp
	if timeoutTimestamp == 0 {
		timeoutTimestamp = uint64(ctx.BlockTime().UnixNano()) + uint64(5*60*1e9)
	}

	// Delegate to the IBC transfer module which handles escrow/burn + SendPacket
	msg := &transfertypes.MsgTransfer{
		SourcePort:       transfertypes.PortID,
		SourceChannel:    ibcTransferInfo.SourceChannel,
		Token:            token,
		Sender:           sender.String(),
		Receiver:         ibcTransferInfo.Receiver,
		TimeoutHeight:    clienttypes.ZeroHeight(),
		TimeoutTimestamp: timeoutTimestamp,
		Memo:             ibcTransferInfo.Memo,
	}

	_, err := k.transferKeeper.Transfer(ctx, msg)
	if err != nil {
		return fmt.Errorf("failed to execute IBC transfer")
	}

	return nil
}

// GetParams returns the total set params.
func (k Keeper) GetParams(_ sdk.Context) types.Params {
	return types.DefaultParams()
}

// setParams sets the total set of params.
func (k Keeper) setParams(_ sdk.Context, _ types.Params) {}

// Wrapper methods that delegate to badges keeper for pool integration

// SendCoinsToPoolWithAliasRouting sends coins to a pool, wrapping badges denoms if needed.
// IMPORTANT: Should ONLY be called when to address is a pool address
func (k Keeper) SendCoinsToPoolWithAliasRouting(ctx sdk.Context, from sdk.AccAddress, to sdk.AccAddress, coins sdk.Coins) error {
	return k.tokenizationKeeper.SendCoinsToPoolWithAliasRouting(ctx, from, to, coins)
}

// SendCoinsFromPoolWithAliasRouting sends coins from a pool, unwrapping badges denoms if needed.
// IMPORTANT: Should ONLY be called when from address is a pool address
func (k Keeper) SendCoinsFromPoolWithAliasRouting(ctx sdk.Context, from sdk.AccAddress, to sdk.AccAddress, coins sdk.Coins) error {
	return k.tokenizationKeeper.SendCoinsFromPoolWithAliasRouting(ctx, from, to, coins)
}

// FundCommunityPoolWithAliasRouting funds the community pool, wrapping badges denoms if needed.
// Used for taker fees
func (k Keeper) FundCommunityPoolWithAliasRouting(ctx sdk.Context, from sdk.AccAddress, coins sdk.Coins) error {
	return k.sendManagerKeeper.FundCommunityPoolWithAliasRouting(ctx, from, coins)
}

// CheckPoolLiquidityInvariant checks that the pool address has enough underlying assets for all recorded pool liquidity.
// This is a global invariant check that compares recorded liquidity with actual balances behind the scenes.
func (k Keeper) CheckPoolLiquidityInvariant(ctx sdk.Context, pool poolmanagertypes.PoolI) error {
	return k.checkPoolLiquidityInvariantWithHints(ctx, pool, nil, false)
}

func appendAliasHints(
	dst []tokenizationkeeper.AliasPoolTransferHint,
	balHintsValid *bool,
	incoming []tokenizationkeeper.AliasPoolTransferHint,
) []tokenizationkeeper.AliasPoolTransferHint {
	for _, h := range incoming {
		if h.PoolBalance == nil {
			*balHintsValid = false
		}
		dst = append(dst, h)
	}
	return dst
}

func findHintedCollection(hints []tokenizationkeeper.AliasPoolTransferHint, denom string) *tokenizationtypes.TokenCollection {
	for i := len(hints) - 1; i >= 0; i-- {
		if hints[i].Denom == denom && hints[i].Collection != nil {
			return hints[i].Collection
		}
	}
	return nil
}

func findHintedPoolBalance(hints []tokenizationkeeper.AliasPoolTransferHint, balHintsValid bool, colID sdkmath.Uint) *tokenizationtypes.UserBalanceStore {
	if !balHintsValid {
		return nil
	}
	for i := len(hints) - 1; i >= 0; i-- {
		if hints[i].Collection != nil && hints[i].Collection.CollectionId.Equal(colID) {
			return hints[i].PoolBalance
		}
	}
	return nil
}

func (k Keeper) checkPoolLiquidityInvariantWithHints(
	ctx sdk.Context,
	pool poolmanagertypes.PoolI,
	aliasHints []tokenizationkeeper.AliasPoolTransferHint,
	balHintsValid bool,
) error {
	poolAddress := pool.GetAddress()

	// Convert to CFMMPoolI to access GetTotalPoolLiquidity
	cfmmPool, ok := pool.(types.CFMMPoolI)
	if !ok {
		return fmt.Errorf("pool does not implement CFMMPoolI")
	}

	poolLiquidity := cfmmPool.GetTotalPoolLiquidity(ctx)

	type collectionRequirement struct {
		collection *tokenizationtypes.TokenCollection
		balances   []*tokenizationtypes.Balance
		denoms     []string
	}
	// Stack-allocated fast path for the common single-alias-denom pool (avoids map,
	// slice, and CollectionId.String allocations on every swap).
	var (
		hasFirstAlias        bool
		firstAliasCol        *tokenizationtypes.TokenCollection
		firstAliasBalances   []*tokenizationtypes.Balance
		firstAliasDenom      string
		aliasRequirements    map[string]*collectionRequirement
		aliasCollectionOrder []string
	)

	// Iterate over all denoms in the pool's liquidity
	for _, coin := range poolLiquidity {
		// Check if this is an alias badges denom (badgeslp: prefix only)
		var (
			collection *tokenizationtypes.TokenCollection
			isAlias    bool
		)
		if tokenizationkeeper.CheckStartsWithAliasDenom(coin.Denom) {
			if hintedCol := findHintedCollection(aliasHints, coin.Denom); hintedCol != nil {
				collection = hintedCol
				isAlias = true
			} else if col, err := k.tokenizationKeeper.ParseCollectionFromDenom(ctx, coin.Denom); err == nil {
				if _, pathErr := tokenizationkeeper.GetCorrespondingAliasPath(col, coin.Denom); pathErr == nil {
					collection = col
					isAlias = true
				}
			}
		}
		if isAlias {
			// Get the balances that would be needed for the recorded amount
			var amtUint sdkmath.Uint
			if bi := coin.Amount.BigIntMut(); bi.IsUint64() {
				amtUint = tokenizationtypes.NewUintFromU64(bi.Uint64())
			} else {
				amtUint = sdkmath.NewUintFromBigInt(bi)
			}
			balancesNeeded, err := tokenizationkeeper.GetBalancesToTransferWithAlias(collection, coin.Denom, amtUint)
			if err != nil {
				return fmt.Errorf("failed to get balances to transfer for denom: %s: %w", coin.Denom, err)
			}

			if !hasFirstAlias {
				hasFirstAlias = true
				firstAliasCol = collection
				firstAliasDenom = coin.Denom
				if len(balancesNeeded) <= 1 {
					firstAliasBalances = balancesNeeded
				} else {
					firstAliasBalances, err = tokenizationtypes.AddBalances(ctx, []*tokenizationtypes.Balance{}, balancesNeeded)
					if err != nil {
						return fmt.Errorf("failed to accumulate required balances for collection %s (denom %s): %w", collection.CollectionId.String(), coin.Denom, err)
					}
				}
				continue
			}

			if aliasRequirements == nil {
				aliasRequirements = make(map[string]*collectionRequirement, 2)
				firstColKey := firstAliasCol.CollectionId.String()
				aliasRequirements[firstColKey] = &collectionRequirement{
					collection: firstAliasCol,
					balances:   firstAliasBalances,
					denoms:     []string{firstAliasDenom},
				}
				aliasCollectionOrder = append(aliasCollectionOrder, firstColKey)
			}

			colKey := collection.CollectionId.String()
			req, exists := aliasRequirements[colKey]
			if !exists {
				req = &collectionRequirement{
					collection: collection,
				}
				if len(balancesNeeded) <= 1 {
					req.balances = balancesNeeded
				} else {
					req.balances, err = tokenizationtypes.AddBalances(ctx, []*tokenizationtypes.Balance{}, balancesNeeded)
					if err != nil {
						return fmt.Errorf("failed to accumulate required balances for collection %s (denom %s): %w", colKey, coin.Denom, err)
					}
				}
				req.denoms = []string{coin.Denom}
				aliasRequirements[colKey] = req
				aliasCollectionOrder = append(aliasCollectionOrder, colKey)
			} else {
				req.balances, err = tokenizationtypes.AddBalances(ctx, req.balances, balancesNeeded)
				if err != nil {
					return fmt.Errorf("failed to accumulate required balances for collection %s (denom %s): %w", colKey, coin.Denom, err)
				}
				req.denoms = append(req.denoms, coin.Denom)
			}
		} else {
			// For all other denoms (including IBC, wrapped badges:, and native), check single-denom bank balance
			poolBalance := k.bankKeeper.GetBalance(ctx, poolAddress, coin.Denom).Amount

			if poolBalance.LT(coin.Amount) {
				return fmt.Errorf("pool address %s has insufficient liquidity: required %s, available %s for denom %s",
					poolAddress.String(), coin.Amount.String(), poolBalance.String(), coin.Denom)
			}
		}
	}

	if !hasFirstAlias {
		return nil
	}

	var poolAddressStr string
	if aliasRequirements == nil {
		poolBalances := findHintedPoolBalance(aliasHints, balHintsValid, firstAliasCol.CollectionId)
		if poolBalances == nil {
			poolAddressStr = poolAddress.String()
			var err error
			poolBalances, _, err = k.tokenizationKeeper.GetBalanceOrApplyDefaultReadOnly(ctx, firstAliasCol, poolAddressStr)
			if err != nil {
				return err
			}
		}

		poolBalancesCopy := tokenizationtypes.DeepCopyBalances(poolBalances.Balances)
		_, err := tokenizationtypes.SubtractBalances(ctx, firstAliasBalances, poolBalancesCopy)
		if err != nil {
			if poolAddressStr == "" {
				poolAddressStr = poolAddress.String()
			}
			return fmt.Errorf("pool address %s has insufficient badges liquidity for collection %s (denoms: %v)",
				poolAddressStr, firstAliasCol.CollectionId.String(), []string{firstAliasDenom})
		}
		return nil
	}

	// Verify accumulated native token requirements per collection once against the pool's actual balance.
	for _, colKey := range aliasCollectionOrder {
		req := aliasRequirements[colKey]
		poolBalances := findHintedPoolBalance(aliasHints, balHintsValid, req.collection.CollectionId)
		if poolBalances == nil {
			if poolAddressStr == "" {
				poolAddressStr = poolAddress.String()
			}
			var err error
			poolBalances, _, err = k.tokenizationKeeper.GetBalanceOrApplyDefaultReadOnly(ctx, req.collection, poolAddressStr)
			if err != nil {
				return err
			}
		}

		poolBalancesCopy := tokenizationtypes.DeepCopyBalances(poolBalances.Balances)
		_, err := tokenizationtypes.SubtractBalances(ctx, req.balances, poolBalancesCopy)
		if err != nil {
			if poolAddressStr == "" {
				poolAddressStr = poolAddress.String()
			}
			return fmt.Errorf("pool address %s has insufficient badges liquidity for collection %s (denoms: %v)",
				poolAddressStr, colKey, req.denoms)
		}
	}

	return nil
}

// PoolContainsTokenizationAsset reports whether any asset in the pool uses a
// tokenization wrapped (badges:) or alias (badgeslp:) denom.
func (k Keeper) PoolContainsTokenizationAsset(ctx sdk.Context, pool poolmanagertypes.PoolI) bool {
	if pool == nil {
		return false
	}
	if cfmmPool, ok := pool.(types.CFMMPoolI); ok {
		for _, coin := range cfmmPool.GetTotalPoolLiquidity(ctx) {
			if tokenizationkeeper.CheckStartsWithWrappedOrAliasDenom(coin.Denom) {
				return true
			}
		}
		return false
	}
	for _, denom := range pool.GetPoolDenoms(ctx) {
		if tokenizationkeeper.CheckStartsWithWrappedOrAliasDenom(denom) {
			return true
		}
	}
	return false
}

// ValidatePoolCreationAllowed checks if pool creation is allowed for all assets in the given coins.
// It blocks:
//   - pool-of-pools containing invalid/unknown gamm/pool/ share denoms or LP shares of pools with tokenization assets;
//   - unknown or malformed badges:/badgeslp: denoms (fail closed);
//   - archived collections;
//   - collections with invariants.disablePoolCreation set to true;
//   - unregistered badgeslp: alias denoms.
func (k Keeper) ValidatePoolCreationAllowed(ctx sdk.Context, coins sdk.Coins) error {
	for _, coin := range coins {
		// Block pool-of-pools wrapping restricted LP shares (or invalid/unknown gamm/pool/ share denoms).
		if strings.HasPrefix(coin.Denom, types.GAMMTokenPrefix) {
			refPoolId, err := types.GetPoolIdFromShareDenom(coin.Denom)
			if err != nil {
				return errorsmod.Wrapf(types.ErrPoolShareTransferRestricted, "invalid pool share denom %q: %v", coin.Denom, err)
			}
			refPool, err := k.GetPool(ctx, refPoolId)
			if err != nil {
				return errorsmod.Wrapf(types.ErrPoolShareTransferRestricted, "referenced pool %d not found for share denom %q: %v", refPoolId, coin.Denom, err)
			}
			if k.PoolContainsTokenizationAsset(ctx, refPool) {
				return errorsmod.Wrapf(types.ErrPoolShareTransferRestricted, "cannot create pool containing LP shares (%s) of pool %d with tokenization assets", coin.Denom, refPoolId)
			}
			continue
		}

		// Check if this is a badges: or badgeslp: denom
		if !tokenizationkeeper.CheckStartsWithWrappedOrAliasDenom(coin.Denom) {
			continue
		}

		// Fail closed: parse collection from denom
		collection, err := k.tokenizationKeeper.ParseCollectionFromDenom(ctx, coin.Denom)
		if err != nil {
			return errorsmod.Wrapf(types.ErrTokenizationPoolOperationDisallowed, "invalid or unknown tokenization denom %s: %v", coin.Denom, err)
		}

		// Disallow pool creation for archived collections
		if tokenizationtypes.GetIsArchived(ctx, collection) {
			return errorsmod.Wrapf(types.ErrTokenizationPoolOperationDisallowed, "pool creation is not allowed for archived collection %s (denom: %s)", collection.CollectionId.String(), coin.Denom)
		}

		// Check if the collection disables pool creation
		// If invariants is nil or disablePoolCreation is not explicitly set to true, allow it (default behavior)
		// Only fail if disablePoolCreation is explicitly set to true
		if collection.Invariants != nil && collection.Invariants.DisablePoolCreation {
			return fmt.Errorf("pool creation is not allowed for collection %s (denom: %s). The collection's disablePoolCreation invariant is set to true",
				collection.CollectionId.String(),
				coin.Denom)
		}

		// Reject unregistered badgeslp: alias denoms
		if tokenizationkeeper.CheckStartsWithAliasDenom(coin.Denom) {
			if _, err := tokenizationkeeper.GetCorrespondingAliasPath(collection, coin.Denom); err != nil {
				return errorsmod.Wrapf(types.ErrTokenizationPoolOperationDisallowed, "unregistered alias denom %s cannot be used to create a pool", coin.Denom)
			}
		}
	}

	return nil
}
