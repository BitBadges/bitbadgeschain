package app

import (
	"errors"
	"fmt"
	"io"
	"sync"

	_ "cosmossdk.io/api/cosmos/tx/config/v1" // import for side-effects
	clienthelpers "cosmossdk.io/client/v2/helpers"
	"cosmossdk.io/depinject"
	"cosmossdk.io/log/v2"
	_ "github.com/cosmos/cosmos-sdk/contrib/x/circuit" // import for side-effects
	circuitkeeper "github.com/cosmos/cosmos-sdk/contrib/x/circuit/keeper"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	_ "github.com/cosmos/cosmos-sdk/x/evidence" // import for side-effects
	evidencekeeper "github.com/cosmos/cosmos-sdk/x/evidence/keeper"
	feegrantkeeper "github.com/cosmos/cosmos-sdk/x/feegrant/keeper"
	_ "github.com/cosmos/cosmos-sdk/x/feegrant/module" // import for side-effects
	txsigning "github.com/cosmos/cosmos-sdk/x/tx/signing"
	_ "github.com/cosmos/cosmos-sdk/x/upgrade" // import for side-effects

	abci "github.com/cometbft/cometbft/abci/types"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	dbm "github.com/cosmos/cosmos-db"
	"github.com/cosmos/cosmos-sdk/baseapp"
	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/cosmos/cosmos-sdk/runtime"
	"github.com/cosmos/cosmos-sdk/server"
	"github.com/cosmos/cosmos-sdk/server/api"
	"github.com/cosmos/cosmos-sdk/server/config"
	servertypes "github.com/cosmos/cosmos-sdk/server/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/module"
	"github.com/cosmos/cosmos-sdk/x/auth"
	authkeeper "github.com/cosmos/cosmos-sdk/x/auth/keeper"
	authsims "github.com/cosmos/cosmos-sdk/x/auth/simulation"
	_ "github.com/cosmos/cosmos-sdk/x/auth/tx/config" // import for side-effects
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	_ "github.com/cosmos/cosmos-sdk/x/auth/vesting" // import for side-effects
	authzkeeper "github.com/cosmos/cosmos-sdk/x/authz/keeper"
	_ "github.com/cosmos/cosmos-sdk/x/authz/module" // import for side-effects
	_ "github.com/cosmos/cosmos-sdk/x/bank"         // import for side-effects
	bankkeeper "github.com/cosmos/cosmos-sdk/x/bank/keeper"
	_ "github.com/cosmos/cosmos-sdk/x/consensus" // import for side-effects
	consensuskeeper "github.com/cosmos/cosmos-sdk/x/consensus/keeper"
	_ "github.com/cosmos/cosmos-sdk/x/distribution" // import for side-effects
	distrkeeper "github.com/cosmos/cosmos-sdk/x/distribution/keeper"
	upgradekeeper "github.com/cosmos/cosmos-sdk/x/upgrade/keeper"

	"github.com/cosmos/cosmos-sdk/x/genutil"
	genutiltypes "github.com/cosmos/cosmos-sdk/x/genutil/types"
	"github.com/cosmos/cosmos-sdk/x/gov"
	govclient "github.com/cosmos/cosmos-sdk/x/gov/client"
	govkeeper "github.com/cosmos/cosmos-sdk/x/gov/keeper"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
	// x/group removed in v0.54 (moved to Cosmos Enterprise)
	_ "github.com/cosmos/cosmos-sdk/x/mint" // import for side-effects
	mintkeeper "github.com/cosmos/cosmos-sdk/x/mint/keeper"

	_ "github.com/cosmos/cosmos-sdk/x/slashing" // import for side-effects
	slashingkeeper "github.com/cosmos/cosmos-sdk/x/slashing/keeper"
	_ "github.com/cosmos/cosmos-sdk/x/staking" // import for side-effects
	stakingkeeper "github.com/cosmos/cosmos-sdk/x/staking/keeper"
	_ "github.com/lfdt-ibc/ibc-go/v11/modules/apps/27-interchain-accounts" // import for side-effects
	icacontrollerkeeper "github.com/lfdt-ibc/ibc-go/v11/modules/apps/27-interchain-accounts/controller/keeper"
	icahostkeeper "github.com/lfdt-ibc/ibc-go/v11/modules/apps/27-interchain-accounts/host/keeper"
	packetforward "github.com/lfdt-ibc/ibc-go/v11/modules/apps/packet-forward-middleware"
	packetforwardkeeper "github.com/lfdt-ibc/ibc-go/v11/modules/apps/packet-forward-middleware/keeper"
	packetforwardtypes "github.com/lfdt-ibc/ibc-go/v11/modules/apps/packet-forward-middleware/types"
	porttypes "github.com/lfdt-ibc/ibc-go/v11/modules/core/05-port/types"
	ibckeeper "github.com/lfdt-ibc/ibc-go/v11/modules/core/keeper"

	evmbank "github.com/bitbadges/bitbadgeschain/x/evmbank"
	evmbankkeeper "github.com/bitbadges/bitbadgeschain/x/evmbank/keeper"
	evmbanktypes "github.com/bitbadges/bitbadgeschain/x/evmbank/types"
	sdkmempool "github.com/cosmos/cosmos-sdk/types/mempool"
	evmante "github.com/cosmos/evm/ante"
	antetypes "github.com/cosmos/evm/ante/types"
	erc20keeper "github.com/cosmos/evm/x/erc20/keeper"
	feemarketkeeper "github.com/cosmos/evm/x/feemarket/keeper"
	evmmodule "github.com/cosmos/evm/x/vm"
	evmkeeper "github.com/cosmos/evm/x/vm/keeper"
	evmtypes "github.com/cosmos/evm/x/vm/types"
	"github.com/ethereum/go-ethereum/common"
	transferkeeper "github.com/lfdt-ibc/ibc-go/v11/modules/apps/transfer/keeper"

	"github.com/bitbadges/bitbadgeschain/x/poolmanager"
	sendmanagermodulekeeper "github.com/bitbadges/bitbadgeschain/x/sendmanager/keeper"

	managersplittermodulekeeper "github.com/bitbadges/bitbadgeschain/x/managersplitter/keeper"
	approvalcriteria "github.com/bitbadges/bitbadgeschain/x/tokenization/approval_criteria"
	tokenizationmodulekeeper "github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"

	gammkeeper "github.com/bitbadges/bitbadgeschain/x/gamm/keeper"

	ibchooks "github.com/bitbadges/bitbadgeschain/x/ibc-hooks"
	ibcratelimitkeeper "github.com/bitbadges/bitbadgeschain/x/ibc-rate-limit/keeper"

	// this line is used by starport scaffolding # stargate/app/moduleImport

	"github.com/bitbadges/bitbadgeschain/docs"
)

const (
	AccountAddressPrefix = "bb"
	Name                 = "bitbadgeschain"
)

// DefaultNodeHome default home directories for the application daemon
var DefaultNodeHome string

var (
	_ runtime.AppI            = (*App)(nil)
	_ servertypes.Application = (*App)(nil)
)

// App extends an ABCI application, but with most of its parameters exported.
// They are exported for convenience in creating helper functions, as object
// capabilities aren't needed for testing.
type App struct {
	*runtime.App
	legacyAmino       *codec.LegacyAmino
	appCodec          codec.Codec
	txConfig          client.TxConfig
	interfaceRegistry codectypes.InterfaceRegistry

	// keepers
	AccountKeeper         authkeeper.AccountKeeper
	BankKeeper            bankkeeper.Keeper
	PreciseBankKeeper     evmbankkeeper.Keeper
	StakingKeeper         *stakingkeeper.Keeper
	DistrKeeper           distrkeeper.Keeper
	ConsensusParamsKeeper consensuskeeper.Keeper

	SlashingKeeper slashingkeeper.Keeper
	MintKeeper     mintkeeper.Keeper
	GovKeeper      *govkeeper.Keeper
	// CrisisKeeper removed in v0.54 (moved to contrib)
	UpgradeKeeper  *upgradekeeper.Keeper
	AuthzKeeper    authzkeeper.Keeper
	EvidenceKeeper evidencekeeper.Keeper
	FeeGrantKeeper feegrantkeeper.Keeper

	CircuitBreakerKeeper circuitkeeper.Keeper

	// IBC
	IBCKeeper           *ibckeeper.Keeper // IBC Keeper must be a pointer in the app, so we can SetRouter on it correctly
	ICAControllerKeeper *icacontrollerkeeper.Keeper
	ICAHostKeeper       *icahostkeeper.Keeper
	TransferKeeper      *transferkeeper.Keeper // IBC-Go transfer keeper (v11 returns a pointer)
	PacketForwardKeeper *packetforwardkeeper.Keeper

	// IBC Hooks
	HooksICS4Wrapper    ibchooks.ICS4Middleware
	TransferICS4Wrapper porttypes.ICS4Wrapper

	// IBC Rate Limit
	IBCRateLimitKeeper ibcratelimitkeeper.Keeper

	TokenizationKeeper    *tokenizationmodulekeeper.Keeper
	ManagerSplitterKeeper managersplittermodulekeeper.Keeper

	GammKeeper        gammkeeper.Keeper
	PoolManagerKeeper poolmanager.Keeper
	SendmanagerKeeper sendmanagermodulekeeper.Keeper
	FeeMarketKeeper   feemarketkeeper.Keeper
	ERC20Keeper       erc20keeper.Keeper
	EVMKeeper         *evmkeeper.Keeper
	// this line is used by starport scaffolding # stargate/app/keeperDeclaration

	// EVM mempool and pending tx listeners for JSON-RPC support
	EVMMempool sdkmempool.ExtMempool
	evmModule  evmmodule.AppModule
	// evmNonTransientKeys is the KV + object store surface strictly for the EVM
	// snapshotter (transient stores are excluded because snapshotmulti.Store does
	// not support them).
	evmNonTransientKeys []storetypes.StoreKey
	// evmObjectKeys holds object store keys mounted directly on BaseApp (outside
	// runtime.App.GetStoreKeys).
	evmObjectKeys []storetypes.StoreKey
	// stmStoreKeys is the complete set of mounted store keys (all GetStoreKeys +
	// evmObjectKeys, including transient/memory stores) passed to block-STM so
	// no store key can silently alias to store index 0.
	stmStoreKeys       []storetypes.StoreKey
	pendingTxListeners []evmante.PendingTxListener

	// closeOnce guards Close; see the note there.
	closeOnce sync.Once

	// simulation manager
	sm *module.SimulationManager
}

func init() {
	var err error
	DefaultNodeHome, err = clienthelpers.GetNodeHomeDirectory("." + Name)
	if err != nil {
		panic(err)
	}
}

// getGovProposalHandlers return the chain proposal handlers.
func getGovProposalHandlers() []govclient.ProposalHandler {
	var govProposalHandlers []govclient.ProposalHandler
	// this line is used by starport scaffolding # stargate/app/govProposalHandlers
	return govProposalHandlers
}

// AppConfig returns the default app config.
func AppConfig() depinject.Config {
	return depinject.Configs(
		appConfig,
		depinject.Supply(
			// supply custom module basics
			map[string]module.AppModuleBasic{
				genutiltypes.ModuleName:       genutil.NewAppModuleBasic(genutiltypes.DefaultMessageValidator),
				govtypes.ModuleName:           gov.NewAppModuleBasic(getGovProposalHandlers()),
				packetforwardtypes.ModuleName: packetforward.AppModuleBasic{},
				// this line is used by starport scaffolding # stargate/appConfig/moduleBasic
			},
		),
	)
}

// New returns a reference to an initialized App.
func New(
	logger log.Logger,
	db dbm.DB,
	loadLatest bool,
	appOpts servertypes.AppOptions,
	baseAppOptions ...func(*baseapp.BaseApp),
) (*App, error) {
	homeDirOpt := appOpts.Get("home")
	if homeDirOpt != nil {
		overrideHomeDir := homeDirOpt.(string)
		if overrideHomeDir != "" {
			DefaultNodeHome = overrideHomeDir
		}
	}
	// randomHomeDir := DefaultNodeHome + "/test_" + fmt.Sprint(rand.Int63n(1000000))
	// DefaultNodeHome = randomHomeDir

	var (
		app        = &App{}
		appBuilder *runtime.AppBuilder

		// merge the AppConfig and other configuration in one config
		appConfig = depinject.Configs(
			AppConfig(),
			depinject.Supply(
				appOpts, // supply app options
				logger,  // supply logger
				// Supply with IBC keeper getter for the IBC modules with App Wiring.
				// The IBC Keeper cannot be passed because it has not been initiated yet.
				// Passing the getter, the app IBC Keeper will always be accessible.
				// This needs to be removed after IBC supports App Wiring.
				app.GetIBCKeeper,

				// here alternative options can be supplied to the DI container.
				// those options can be used f.e to override the default behavior of some modules.
				// for instance supplying a custom address codec for not using bech32 addresses.
				// read the depinject documentation and depinject module wiring for more information
				// on available options and how to use them.
			),
			depinject.Provide(
				ProvideEVMGetSigners,
			),
		)
	)

	if err := depinject.Inject(appConfig,
		&appBuilder,
		&app.appCodec,
		&app.legacyAmino,
		&app.txConfig,
		&app.interfaceRegistry,
		&app.AccountKeeper,
		&app.BankKeeper,
		&app.StakingKeeper,
		&app.DistrKeeper,
		&app.ConsensusParamsKeeper,
		&app.SlashingKeeper,
		&app.MintKeeper,
		&app.GovKeeper,
		&app.UpgradeKeeper,
		&app.AuthzKeeper,
		&app.EvidenceKeeper,
		&app.FeeGrantKeeper,

		&app.CircuitBreakerKeeper,
		&app.TokenizationKeeper,
		&app.ManagerSplitterKeeper,
		&app.SendmanagerKeeper,

		// this line is used by starport scaffolding # stargate/app/keeperDefinition
	); err != nil {
		panic(err)
	}

	// Block all static precompile addresses (Ethereum 0x0001..0x000a + Osaka,
	// Cosmos EVM defaults 0x0400/0x0800..0x0807, and custom 0x1001..0x1003)
	// from receiving bank sends. x/bank's depinject BlockedModuleAccountsOverride
	// hashes every entry via authtypes.NewModuleAddress(name), so raw precompile
	// bech32 addresses must be registered directly in the keeper's blocked map.
	blockedAddrs := app.BankKeeper.GetBlockedAddresses()
	for _, addr := range GetBlockedPrecompileAddresses() {
		blockedAddrs[sdk.AccAddress(addr.Bytes()).String()] = true
	}

	// Register legacy IBC types for backward compatibility during genesis import
	// from chains that were running IBC v8
	RegisterLegacyLocalhostInterfaces(app.interfaceRegistry)

	// Register legacy WASM types for backward compatibility during genesis export
	// Old governance proposals may reference WASM message types that no longer exist
	RegisterLegacyWasmInterfaces(app.interfaceRegistry)

	// Register legacy badges types for backward compatibility during genesis export
	// Old governance proposals may reference badges.MsgUpdateParams (now tokenization module)
	RegisterLegacyBadgesInterfaces(app.interfaceRegistry)

	// Register legacy x/params proposal type for decode-only compatibility during
	// genesis export and governance queries after x/params removal.
	RegisterLegacyParamsInterfaces(app.interfaceRegistry)

	// add to default baseapp options
	// enable optimistic execution
	baseAppOptions = append(baseAppOptions, baseapp.SetOptimisticExecution())

	// build app
	//
	// NOTE: cosmos-sdk v0.54 dropped the traceStore parameter from Build, and
	// from AppCreator/AppExporter, along with SetCommitMultiStoreTracer.
	app.App = appBuilder.Build(db, baseAppOptions...)
	app.BaseApp.SetCircuitBreaker(&app.CircuitBreakerKeeper)

	// register legacy modules

	if err := app.registerIBCModules(appOpts); err != nil {
		return nil, err
	}

	if err := app.registerGammModules(appOpts); err != nil {
		return nil, err
	}

	// x/precisebank is what makes a 9-decimal chain usable from the EVM.
	//
	// cosmos/evm v0.7 moved the module to contrib and stopped wiring it by
	// default, on the assumption that chains are 18-decimal. BADGE is not.
	// x/vm's BankWrapper.GetBalance reads the *extended* denom straight out of
	// x/bank with no scaling:
	//
	//	return w.BankKeeper.GetBalance(ctx, addr, types.GetEVMCoinExtendedDenom())
	//
	// Nothing mints abadge, so wiring x/bank directly makes every EVM balance
	// read as zero — eth_getBalance returns 0x0 for a fully funded account, and
	// EVM value transfer and gas payment are dead. Verified on a live node
	// before this was restored.
	//
	// x/evmbank (mounted under StoreKey/ModuleName "precisebank") is the bridge:
	// every abadge is backed 1:1 by a ubadge in x/bank, so EVM and Cosmos see
	// the same money at different precision with zero state migration from
	// existing mainnet precisebank state.
	//
	// Virtual fee collection is deliberately NOT enabled: EnableVirtualFeeCollection
	// panics unless the display unit is 18 decimals.
	precisebankKey := storetypes.NewKVStoreKey(evmbanktypes.StoreKey)
	if err := app.RegisterStores(precisebankKey); err != nil {
		return nil, fmt.Errorf("failed to register precisebank store: %w", err)
	}
	app.PreciseBankKeeper = evmbankkeeper.NewKeeper(
		app.appCodec,
		precisebankKey,
		app.BankKeeper,
		app.AccountKeeper,
	)

	// EVM modules first: precisebank's InitGenesis needs the EVM keeper.
	if err := app.registerEVMModules(appOpts); err != nil {
		return nil, err
	}

	precisebankModule := evmbank.NewAppModule(
		app.PreciseBankKeeper,
		app.BankKeeper,
		app.AccountKeeper,
	)
	if err := app.RegisterModules(precisebankModule); err != nil {
		return nil, fmt.Errorf("failed to register precisebank module: %w", err)
	}

	// Wire up keepers for address checks
	app.TokenizationKeeper.SetStoreKey(app.GetKey(types.StoreKey))
	app.TokenizationKeeper.SetGammKeeper(&app.GammKeeper)
	app.BankKeeper.AppendSendRestriction(app.GammKeeper.SendRestrictionFn)
	app.BankKeeper.AppendSendRestriction(app.PreciseBankKeeper.SendRestrictionFn)
	if app.EVMKeeper != nil {
		app.TokenizationKeeper.SetEVMKeeper(app.EVMKeeper)
	}

	// Register custom approval criteria checkers (optional)
	app.TokenizationKeeper.RegisterCustomApprovalCriteriaChecker(func(approval *types.CollectionApproval) []approvalcriteria.ApprovalCriteriaChecker {
		// Add custom logic as needed here
		return nil
	})

	// Register custom global transfer checkers (optional)
	app.TokenizationKeeper.RegisterCustomGlobalTransferChecker(func(ctx sdk.Context, from string, to string, initiatedBy string, collection *types.TokenCollection, transferBalances []*types.Balance, memo string) []tokenizationmodulekeeper.GlobalTransferChecker {
		// Add custom logic as needed here
		return nil
	})

	// Register custom collection verifiers (optional)
	// Example:
	// app.TokenizationKeeper.RegisterCustomCollectionVerifier(&MyCollectionVerifier{})
	app.TokenizationKeeper.RegisterCustomCollectionVerifier(&tokenizationmodulekeeper.NoOpCollectionVerifier{})

	// Register tokenization router with sendmanager (deferred to avoid circular dependency)
	// This must happen after both keepers are created
	if err := app.registerSendManagerRouters(); err != nil {
		return nil, fmt.Errorf("failed to register tokenization router: %w", err)
	}

	// register streaming services
	if err := app.RegisterStreamingServices(appOpts, app.kvStoreKeys()); err != nil {
		return nil, err
	}
	/****  Module Options ****/

	// Crisis invariants removed in v0.54

	// create the simulation manager and define the order of the modules for deterministic simulations
	overrideModules := map[string]module.AppModuleSimulation{
		authtypes.ModuleName: auth.NewAppModule(app.appCodec, app.AccountKeeper, authsims.RandomGenesisAccounts),
	}
	app.sm = module.NewSimulationManagerFromAppModules(app.ModuleManager.Modules, overrideModules)
	app.sm.RegisterStoreDecoders() // use custom AnteHandler

	// Use EVM ante handler for proper EVM transaction support (signature verification, nonce management, gas pricing)
	// This is required for MsgEthereumTx transactions to work correctly
	// Get max gas wanted from app options (defaults to 0 if not set)
	maxGasWanted := uint64(0)
	if val := appOpts.Get("evm.max-tx-gas-wanted"); val != nil {
		if i, ok := val.(uint64); ok {
			maxGasWanted = i
		} else if i, ok := val.(int); ok && i > 0 {
			maxGasWanted = uint64(i)
		}
	}

	evmAnteOptions := evmante.HandlerOptions{
		Cdc:                    app.appCodec,
		AccountKeeper:          app.AccountKeeper,
		BankKeeper:             app.BankKeeper,
		ExtensionOptionChecker: antetypes.HasDynamicFeeExtensionOption,
		EvmKeeper:              app.EVMKeeper,
		FeegrantKeeper:         app.FeeGrantKeeper,
		IBCKeeper:              app.IBCKeeper,
		FeeMarketKeeper:        app.FeeMarketKeeper,
		SignModeHandler:        app.txConfig.SignModeHandler(),
		SigGasConsumer:         BitBadgesSigVerificationGasConsumer,
		MaxTxGasWanted:         maxGasWanted,
		DynamicFeeChecker:      false,
		PendingTxListener:      app.onPendingTx,
	}
	if err := evmAnteOptions.Validate(); err != nil {
		panic(fmt.Sprintf("failed to validate EVM ante handler options: %s", err))
	}
	app.SetAnteHandler(NewBitBadgesAnteHandler(evmAnteOptions))

	// Always wire a validating ProcessProposal handler regardless of whether
	// the app-side EVM mempool is enabled so all validators enforce identical
	// proposal validation and ConsensusParams.Block.MaxGas checks.
	app.SetProcessProposal(app.newProcessProposalHandler())

	// Configure the EVM mempool. A failure here is fatal, not advisory:
	// configureEVMMempool documents the silent failure a swallowed error
	// produces.
	if app.EVMKeeper != nil {
		if err := app.configureEVMMempool(appOpts, logger); err != nil {
			return nil, fmt.Errorf("failed to configure EVM mempool: %w", err)
		}
	}

	// A custom InitChainer sets if extra pre-init-genesis logic is required.
	// This is necessary for manually registered modules that do not support app wiring.
	// Manually set the module version map as shown below.
	// The upgrade module will automatically handle de-duplication of the module version map.
	app.SetInitChainer(func(ctx sdk.Context, req *abci.RequestInitChain) (*abci.ResponseInitChain, error) {
		if err := app.UpgradeKeeper.SetModuleVersionMap(ctx, app.ModuleManager.GetVersionMap()); err != nil {
			return nil, err
		}

		// CRITICAL: Set bank denom metadata BEFORE module InitGenesis runs.
		// The EVM module's InitGenesis requires bank denom metadata for the EVM denom.
		// This is necessary for ibc-go testing which creates empty bank metadata.
		app.ensureBankDenomMetadata(ctx)

		// Call the default InitChainer which runs all module InitGenesis
		res, err := app.App.InitChainer(ctx, req)
		if err != nil {
			return nil, err
		}

		// Initialize EVM coin info after all modules are initialized
		// This ensures denom metadata and EVM params are set up correctly
		// This is needed for local dev (ignite serve) where upgrade handlers don't run
		if err := app.initializeEVMCoinInfo(ctx); err != nil {
			return nil, err
		}

		return res, nil
	})

	// Register upgrade handlers
	app.RegisterUpgradeHandlers()

	if err := app.Load(loadLatest); err != nil {
		return nil, err
	}

	if loadLatest {
		// cosmos/evm v0.7 keeps EVM configuration in process globals that are
		// seeded from the KV store. Without this, EVM execution paths that
		// build their own StateDB (notably the EVM query challenge path in
		// x/tokenization) run against unhydrated globals.
		app.evmModule.HydrateGlobals(app.NewContextLegacy(true, cmtproto.Header{
			Height:  app.LastBlockHeight(),
			ChainID: app.ChainID(),
		}))
	}

	if err := app.configureTxRunner(appOpts); err != nil {
		return nil, err
	}

	return app, nil
}

// LegacyAmino returns App's amino codec.
//
// NOTE: This is solely to be used for testing purposes as it may be desirable
// for modules to register their own custom testing types.
func (app *App) LegacyAmino() *codec.LegacyAmino {
	return app.legacyAmino
}

// AppCodec returns App's app codec.
//
// NOTE: This is solely to be used for testing purposes as it may be desirable
// for modules to register their own custom testing types.
func (app *App) AppCodec() codec.Codec {
	return app.appCodec
}

// GetKey returns the KVStoreKey for the provided store key.
func (app *App) GetKey(storeKey string) *storetypes.KVStoreKey {
	kvStoreKey, ok := app.UnsafeFindStoreKey(storeKey).(*storetypes.KVStoreKey)
	if !ok {
		return nil
	}
	return kvStoreKey
}

// GetMemKey returns the MemoryStoreKey for the provided store key.
func (app *App) GetMemKey(storeKey string) *storetypes.MemoryStoreKey {
	key, ok := app.UnsafeFindStoreKey(storeKey).(*storetypes.MemoryStoreKey)
	if !ok {
		return nil
	}

	return key
}

// kvStoreKeys returns all the kv store keys registered inside App.
func (app *App) kvStoreKeys() map[string]*storetypes.KVStoreKey {
	keys := make(map[string]*storetypes.KVStoreKey)
	for _, k := range app.GetStoreKeys() {
		if kv, ok := k.(*storetypes.KVStoreKey); ok {
			keys[kv.Name()] = kv
		}
	}

	return keys
}

// GetIBCKeeper returns the IBC keeper.
func (app *App) GetIBCKeeper() *ibckeeper.Keeper {
	return app.IBCKeeper
}

// SimulationManager implements the SimulationApp interface.
func (app *App) SimulationManager() *module.SimulationManager {
	return app.sm
}

// RegisterAPIRoutes registers all application module routes with the provided
// API server.
func (app *App) RegisterAPIRoutes(apiSvr *api.Server, apiConfig config.APIConfig) {
	app.App.RegisterAPIRoutes(apiSvr, apiConfig)
	// register swagger API in app.go so that other applications can override easily
	if err := server.RegisterSwaggerAPI(apiSvr.ClientCtx, apiSvr.Router, apiConfig.Swagger); err != nil {
		panic(err)
	}

	// register app's OpenAPI routes.
	docs.RegisterOpenAPIService(Name, apiSvr.Router)
}

func (app *App) InterfaceRegistry() codectypes.InterfaceRegistry {
	return app.interfaceRegistry
}

// GetMempool returns the EVM mempool for JSON-RPC support
func (app *App) GetMempool() sdkmempool.ExtMempool {
	return app.EVMMempool
}

// Close releases the resources the app holds, then delegates to BaseApp.Close.
//
// BaseApp.Close only closes the application db and the snapshot manager. The
// EVM mempool that cosmos/evm v0.7 introduced owns its own goroutines - a
// txpool loop, two legacypool loops, a recheck scheduler and two queue waiters
// - and none of them stop on their own, so a node that shuts down without this
// leaves them running until the process exits.
//
// Calling this is an improvement, NOT a complete release. Measured over 10
// apps: no Close leaves 6 goroutines and ~6.8 MB retained per app; calling
// Close leaves 2 goroutines and ~6.8 MB. cosmos/evm's Mempool.Close
// (mempool.go:552) closes the event bus, the recheck pool and the txpool, but
// never closes cosmosInsertQueue or evmInsertQueue, whose queue.waitForNewTxs
// goroutines each still pin the mempool, the keepers and the merged protobuf
// descriptor set. Those fields are unexported on an internal type, so they
// cannot be reached from here.
//
// That residue is why test apps do not build a mempool at all rather than
// relying on this method - see the note in test_helpers.go. Do not read this
// as "Close makes an app collectable" and re-enable the mempool in tests on
// that basis; the binary will grow by ~6.8 MB per test case again.
func (app *App) Close() error {
	var errs []error

	// geth's txpool signals shutdown on an unbuffered channel, so a second
	// Close blocks forever rather than erroring - a silent hang during node
	// shutdown, which for this chain happens at an upgrade height. Today only
	// one deferred Close is reachable per process, so this guards a future
	// caller rather than a live bug.
	app.closeOnce.Do(func() {
		errs = app.closeResources()
	})

	return errors.Join(errs...)
}

func (app *App) closeResources() []error {
	var errs []error

	if closer, ok := app.EVMMempool.(io.Closer); ok {
		if err := closer.Close(); err != nil {
			errs = append(errs, err)
		}
	}

	if err := app.App.Close(); err != nil {
		errs = append(errs, err)
	}

	return errs
}

// onPendingTx notifies all registered listeners about pending transactions
func (app *App) onPendingTx(hash common.Hash) {
	for _, listener := range app.pendingTxListeners {
		listener(hash)
	}
}

// RegisterPendingTxListener registers a listener for pending transaction notifications
// This is used by the JSON-RPC server to listen to pending transactions
func (app *App) RegisterPendingTxListener(listener func(common.Hash)) {
	app.pendingTxListeners = append(app.pendingTxListeners, listener)
}

// SetClientCtx sets the client context on the EVM mempool
// This is required by the cosmosevmserver.Application interface
// The client context is used by the mempool for querying state
func (app *App) SetClientCtx(clientCtx client.Context) {
	if app.EVMMempool != nil {
		// The mempool implements SetClientCtx - use type assertion to call it
		// This satisfies the cosmosevmserver.Application interface requirement
		if mempoolWithCtx, ok := interface{}(app.EVMMempool).(interface{ SetClientCtx(client.Context) }); ok {
			mempoolWithCtx.SetClientCtx(clientCtx)
		}
	}
}

// ProvideEVMGetSigners provides the custom signer for EVM MsgEthereumTx
func ProvideEVMGetSigners() txsigning.CustomGetSigner {
	return evmtypes.MsgEthereumTxCustomGetSigner
}

// GetMaccPerms returns a copy of the module account permissions
//
// NOTE: This is solely to be used for testing purposes.
func GetMaccPerms() map[string][]string {
	dup := make(map[string][]string)
	for _, perms := range moduleAccPerms {
		dup[perms.Account] = perms.Permissions
	}
	return dup
}

// BlockedAddresses returns all the app's blocked account addresses.
func BlockedAddresses() map[string]bool {
	result := make(map[string]bool)
	if len(blockAccAddrs) > 0 {
		for _, addr := range blockAccAddrs {
			result[addr] = true
		}
	} else {
		for addr := range GetMaccPerms() {
			result[addr] = true
		}
	}
	for _, addr := range GetBlockedPrecompileAddresses() {
		result[sdk.AccAddress(addr.Bytes()).String()] = true
	}
	return result
}

// GetBaseApp returns the underlying BaseApp. It implements ibctesting.TestingApp
// and is used by IBC integration tests.
func (app *App) GetBaseApp() *baseapp.BaseApp {
	return app.BaseApp
}

// GetTxConfig returns the app's TxConfig. It implements ibctesting.TestingApp
// and is used by IBC integration tests.
func (app *App) GetTxConfig() client.TxConfig {
	return app.txConfig
}
