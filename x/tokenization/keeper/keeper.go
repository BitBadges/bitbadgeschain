package keeper

import (
	"fmt"
	"sync/atomic"

	approvalcriteria "github.com/bitbadges/bitbadgeschain/x/tokenization/approval_criteria"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"

	"cosmossdk.io/core/store"
	"cosmossdk.io/log/v2"
	cmtmldsa65 "github.com/cometbft/cometbft/crypto/mldsa65"
	"github.com/cosmos/cosmos-sdk/codec"
	"github.com/cosmos/cosmos-sdk/runtime"
	"github.com/cosmos/cosmos-sdk/store/v2/prefix"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	ibckeeper "github.com/lfdt-ibc/ibc-go/v11/modules/core/keeper"
)

const (
	WrappedDenomPrefix = "badges:"
	AliasDenomPrefix   = "badgeslp:"
)

type (
	Keeper struct {
		cdc          codec.BinaryCodec
		storeService store.KVStoreService
		// Optional direct StoreKey wired by app initialization; when set, kvStore(ctx)
		// calls ctx.KVStore(k.storeKey) directly without boxing sdk.Context into
		// context.Context or allocating coreKVStore/KVStoreAdapter wrappers.
		storeKey storetypes.StoreKey
		logger   log.Logger

		// the address capable of executing a MsgUpdateParams message. Typically, this
		// should be the x/gov module account.
		authority string

		bankKeeper         types.BankKeeper
		accountKeeper      types.AccountKeeper
		distributionKeeper types.DistributionKeeper

		// Optional keepers for address checks
		gammKeeper types.GammKeeper
		evmKeeper  types.EVMKeeper

		// SendManager keeper for alias denom routing
		sendManagerKeeper types.SendManagerKeeper

		ibcKeeperFn func() *ibckeeper.Keeper

		// Custom approval criteria checkers
		// Each function receives the approval and can return custom checkers to append
		customCheckerProviders []func(*types.CollectionApproval) []approvalcriteria.ApprovalCriteriaChecker

		// Custom global transfer checkers
		// Each function receives transfer details and can return custom checkers to run
		// These checkers run before HandleTransfer() and can validate transfers globally
		customGlobalTransferCheckerProviders []func(ctx sdk.Context, from string, to string, initiatedBy string, collection *types.TokenCollection, transferBalances []*types.Balance, memo string) []GlobalTransferChecker

		// Custom collection verifiers
		// These verifiers run before SetCollectionInStore and can validate collections
		customCollectionVerifiers []CollectionVerifier

		// Optional instance-scoped ML-DSA-65 public key parser used by tests for
		// concurrency-safe instrumentation without mutating package-level state.
		mldsa65PubKeyParser func([]byte) (cmtmldsa65.PubKey, error)

		// Optional instance-scoped counter incremented for each executed signature or
		// Merkle path verification in challenge handlers, used by tests.
		proofVerifyCounter *atomic.Int64
	}
)

func NewKeeper(
	cdc codec.BinaryCodec,
	storeService store.KVStoreService,
	logger log.Logger,
	authority string,
	bankKeeper types.BankKeeper,
	accountKeeper types.AccountKeeper,
	distributionKeeper types.DistributionKeeper,
	sendManagerKeeper types.SendManagerKeeper,
	ibcKeeperFn func() *ibckeeper.Keeper,
) Keeper {
	// Validate authority address (should use "bb" prefix)
	if _, err := sdk.AccAddressFromBech32(authority); err != nil {
		panic(fmt.Sprintf("invalid authority address: %s", authority))
	}

	return Keeper{
		cdc:                                  cdc,
		storeService:                         storeService,
		authority:                            authority,
		logger:                               logger,
		bankKeeper:                           bankKeeper,
		accountKeeper:                        accountKeeper,
		distributionKeeper:                   distributionKeeper,
		sendManagerKeeper:                    sendManagerKeeper,
		ibcKeeperFn:                          ibcKeeperFn,
		customCheckerProviders:               []func(*types.CollectionApproval) []approvalcriteria.ApprovalCriteriaChecker{},
		customGlobalTransferCheckerProviders: []func(ctx sdk.Context, from string, to string, initiatedBy string, collection *types.TokenCollection, transferBalances []*types.Balance, memo string) []GlobalTransferChecker{},
		customCollectionVerifiers:            []CollectionVerifier{},
	}
}

// SetStoreKey configures the underlying StoreKey for zero-allocation direct
// ctx.KVStore(storeKey) access (with automatic fallback to storeService when unset).
func (k *Keeper) SetStoreKey(storeKey storetypes.StoreKey) {
	k.storeKey = storeKey
}

// SetGammKeeper sets the gamm keeper (optional)
func (k *Keeper) SetGammKeeper(gammKeeper types.GammKeeper) {
	k.gammKeeper = gammKeeper
}

// SetEVMKeeper sets the EVM keeper (optional)
func (k *Keeper) SetEVMKeeper(evmKeeper types.EVMKeeper) {
	k.evmKeeper = evmKeeper
}

// RegisterCustomApprovalCriteriaChecker registers a custom checker provider function.
// The provider function receives the approval and can return custom checkers to append.
// This allows developers to add custom validation logic that runs alongside the built-in checkers.
// Example usage in app.go:
//
//	app.TokenizationKeeper.RegisterCustomApprovalCriteriaChecker(func(approval *types.CollectionApproval) []approvalcriteria.ApprovalCriteriaChecker {
//	    // Add custom checkers based on approval criteria
//	    if approval.ApprovalCriteria != nil && /* some condition */ {
//	        return []approvalcriteria.ApprovalCriteriaChecker{myCustomChecker}
//	    }
//	    return nil
//	})
func (k *Keeper) RegisterCustomApprovalCriteriaChecker(provider func(*types.CollectionApproval) []approvalcriteria.ApprovalCriteriaChecker) {
	k.customCheckerProviders = append(k.customCheckerProviders, provider)
}

// RegisterCustomGlobalTransferChecker registers a custom global transfer checker provider function.
// The provider function receives transfer details and can return custom checkers to run.
// Global transfer checkers run before HandleTransfer() and can validate transfers
// based on from, to, initiatedBy, collection, transfer balances, and memo.
// This allows developers to add custom validation logic that runs at a global level
// before any transfer processing occurs.
// Example usage in app.go:
//
//	app.TokenizationKeeper.RegisterCustomGlobalTransferChecker(func(ctx sdk.Context, from string, to string, initiatedBy string, collection *types.TokenCollection, transferBalances []*types.Balance, memo string) []GlobalTransferChecker {
//	    // Add custom checkers based on transfer details
//	    if /* some condition */ {
//	        return []GlobalTransferChecker{&MyGlobalTransferChecker{}}
//	    }
//	    return nil
//	})
func (k *Keeper) RegisterCustomGlobalTransferChecker(provider func(ctx sdk.Context, from string, to string, initiatedBy string, collection *types.TokenCollection, transferBalances []*types.Balance, memo string) []GlobalTransferChecker) {
	k.customGlobalTransferCheckerProviders = append(k.customGlobalTransferCheckerProviders, provider)
}

// RegisterCustomCollectionVerifier registers a custom collection verifier.
// Collection verifiers run before SetCollectionInStore and can validate collections.
// This allows developers to add custom validation logic that runs before collections are stored.
// Example usage in app.go:
//
//	app.TokenizationKeeper.RegisterCustomCollectionVerifier(&MyCollectionVerifier{})
func (k *Keeper) RegisterCustomCollectionVerifier(verifier CollectionVerifier) {
	k.customCollectionVerifiers = append(k.customCollectionVerifiers, verifier)
}

// GetAuthority returns the module's authority.
func (k Keeper) GetAuthority() string {
	return k.authority
}

// Logger returns a module-specific logger.
func (k Keeper) Logger() log.Logger {
	return k.logger.With("module", fmt.Sprintf("x/%s", types.ModuleName))
}

// GetAllowedDenoms returns the allowed denoms from params
func (k Keeper) GetAllowedDenoms(ctx sdk.Context) []string {
	params := k.GetParams(ctx)
	return params.AllowedDenoms
}

// ----------------------------------------------------------------------------
// IBC Keeper Logic
// ----------------------------------------------------------------------------

// ChanCloseInit defines a wrapper function for the channel Keeper's function.
// IBC v10: capabilities removed, no capability parameter needed
func (k Keeper) ChanCloseInit(ctx sdk.Context, portID, channelID string) error {
	return k.ibcKeeperFn().ChannelKeeper.ChanCloseInit(ctx, portID, channelID)
}

// ShouldBound checks if the IBC app module can be bound to the desired port
// IBC v10: ports are managed automatically, this always returns true
func (k Keeper) ShouldBound(ctx sdk.Context, portID string) bool {
	return true
}

// BindPort defines a wrapper function for the port Keeper's function in
// order to expose it to module's InitGenesis function
// IBC v10: ports are managed automatically, no binding needed
func (k Keeper) BindPort(ctx sdk.Context, portID string) error {
	// In IBC v10, ports are managed automatically - no action needed
	return nil
}

// GetPort returns the portID for the IBC app module. Used in ExportGenesis
func (k Keeper) GetPort(ctx sdk.Context) string {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	return string(store.Get(types.PortKey))
}

// SetPort sets the portID for the IBC app module. Used in InitGenesis
func (k Keeper) SetPort(ctx sdk.Context, portID string) {
	storeAdapter := runtime.KVStoreAdapter(k.storeService.OpenKVStore(ctx))
	store := prefix.NewStore(storeAdapter, []byte{})
	store.Set(types.PortKey, []byte(portID))
}

// IBC v10: Capability-related methods removed as capabilities are no longer used
