package helpers

import (
	"encoding/json"
	"math/big"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/vm"
	"github.com/holiman/uint256"

	sdkmath "cosmossdk.io/math"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	"github.com/cosmos/cosmos-sdk/baseapp"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/bitbadges/bitbadgeschain/app"
	"github.com/bitbadges/bitbadgeschain/app/params"
	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	gammkeeper "github.com/bitbadges/bitbadgeschain/x/gamm/keeper"
	"github.com/bitbadges/bitbadgeschain/x/gamm/poolmodels/balancer"
	gamm "github.com/bitbadges/bitbadgeschain/x/gamm/precompile"
	gammtypes "github.com/bitbadges/bitbadgeschain/x/gamm/types"

	"github.com/bitbadges/bitbadgeschain/third_party/apptesting"
)

// init ensures SDK config is initialized with "bb" prefix before any tests run
// This must be called before any address operations to ensure correct Bech32 prefix
func init() {
	// Initialize SDK config with "bb" prefix if not already set
	// This is safe to call multiple times - it will only set if not already "bb"
	params.InitSDKConfigWithoutSeal()
}

// TestSuite provides common test utilities and fixtures
// Uses apptesting.KeeperTestHelper for full app integration
type TestSuite struct {
	apptesting.KeeperTestHelper

	Precompile  *gamm.Precompile
	MsgServer   gammtypes.MsgServer
	QueryClient gammtypes.QueryClient

	// Test addresses (EVM format)
	AliceEVM   common.Address
	BobEVM     common.Address
	CharlieEVM common.Address

	// Test addresses (Cosmos format)
	Alice   sdk.AccAddress
	Bob     sdk.AccAddress
	Charlie sdk.AccAddress

	// Test pool data
	PoolId uint64
}

var (
	defaultTestStartTime = time.Now().UTC()

	sharedGammBaseOnce sync.Once
	sharedGammApp      *app.App
	sharedGammBaseCtx  sdk.Context
	sharedGammAliceEVM = common.HexToAddress("0x1111111111111111111111111111111111111111")
	sharedGammBobEVM   = common.HexToAddress("0x2222222222222222222222222222222222222222")
	sharedGammCharlEVM = common.HexToAddress("0x3333333333333333333333333333333333333333")
)

func initSharedGammBase(t *testing.T) {
	sharedGammBaseOnce.Do(func() {
		params.InitSDKConfigWithoutSeal()

		base := &TestSuite{}
		base.SetT(t)
		base.App = app.Setup(false)
		base.Ctx = base.App.BaseApp.NewContextLegacy(false, cmtproto.Header{Height: 1, ChainID: "bitbadges-1", Time: defaultTestStartTime})

		alice := sdk.AccAddress(sharedGammAliceEVM.Bytes())
		bob := sdk.AccAddress(sharedGammBobEVM.Bytes())
		charlie := sdk.AccAddress(sharedGammCharlEVM.Bytes())

		defaultCoins := sdk.NewCoins(
			sdk.NewCoin("uosmo", osmomath.NewInt(1_000_000_000_000_000_000)),
			sdk.NewCoin("uion", osmomath.NewInt(1_000_000_000_000_000_000)),
		)
		base.FundAcc(alice, defaultCoins)
		base.FundAcc(bob, defaultCoins)
		base.FundAcc(charlie, defaultCoins)

		sharedGammApp = base.App
		sharedGammBaseCtx = base.Ctx
	})
}

// NewTestSuite creates a new test suite with initialized keeper and isolated CacheContext
// forked off a shared base app instance.
func NewTestSuite(t *testing.T) *TestSuite {
	params.InitSDKConfigWithoutSeal()
	initSharedGammBase(t)

	sharedGammApp.PoolManagerKeeper.ResetCaches()

	ts := &TestSuite{}
	ts.SetT(t)
	ts.App = sharedGammApp

	ctx, _ := sharedGammBaseCtx.CacheContext()
	ts.Ctx = ctx.WithGasMeter(storetypes.NewInfiniteGasMeter()).
		WithBlockGasMeter(storetypes.NewInfiniteGasMeter()).
		WithEventManager(sdk.NewEventManager())
	ts.QueryHelper = &baseapp.QueryServiceTestHelper{
		GRPCQueryRouter: ts.App.GRPCQueryRouter(),
		Ctx:             ts.Ctx,
	}
	ts.TestAccs = []sdk.AccAddress{}

	ts.Precompile = gamm.NewPrecompile(ts.App.GammKeeper, ts.App.PreciseBankKeeper)
	ts.MsgServer = gammkeeper.NewMsgServerImpl(&ts.App.GammKeeper)
	ts.QueryClient = gammtypes.NewQueryClient(ts.QueryHelper)
	ts.AliceEVM = sharedGammAliceEVM
	ts.BobEVM = sharedGammBobEVM
	ts.CharlieEVM = sharedGammCharlEVM
	ts.Alice = sdk.AccAddress(sharedGammAliceEVM.Bytes())
	ts.Bob = sdk.AccAddress(sharedGammBobEVM.Bytes())
	ts.Charlie = sdk.AccAddress(sharedGammCharlEVM.Bytes())
	ts.PoolId = 0

	return ts
}

// CreateMockContract creates a mock EVM contract for testing
func (ts *TestSuite) CreateMockContract(caller common.Address, input []byte) *vm.Contract {
	precompileAddr := common.HexToAddress(gamm.GammPrecompileAddress)
	valueUint256, _ := uint256.FromBig(big.NewInt(0))
	contract := vm.NewContract(caller, precompileAddr, valueUint256, 1000000, nil)
	if len(input) > 0 {
		contract.SetCallCode(common.Hash{}, input)
	}
	return contract
}

// CreateTestBalancerPool creates a basic balancer pool for testing
func (ts *TestSuite) CreateTestBalancerPool(creator sdk.AccAddress, poolAssets []balancer.PoolAsset) (uint64, error) {
	poolParams := balancer.PoolParams{
		SwapFee: osmomath.MustNewDecFromStr("0.025"), // 2.5% swap fee
		ExitFee: osmomath.ZeroDec(),
	}

	msg := balancer.NewMsgCreateBalancerPool(creator, poolParams, poolAssets)
	
	// Use pool manager to create pool
	poolId, err := ts.App.PoolManagerKeeper.CreatePool(ts.Ctx, msg)
	if err != nil {
		return 0, err
	}

	ts.PoolId = poolId
	return poolId, nil
}

// CreateDefaultTestPool creates a default two-asset balancer pool for testing
func (ts *TestSuite) CreateDefaultTestPool(creator sdk.AccAddress) (uint64, error) {
	oneTrillion := osmomath.NewInt(1e12)
	poolAssets := []balancer.PoolAsset{
		{
			Token:  sdk.NewCoin("uatom", oneTrillion),
			Weight: osmomath.NewInt(100),
		},
		{
			Token:  sdk.NewCoin("uosmo", oneTrillion),
			Weight: osmomath.NewInt(100),
		},
	}

	return ts.CreateTestBalancerPool(creator, poolAssets)
}

// FundAccount funds an account with coins
// Uses the KeeperTestHelper's FundAcc method
func (ts *TestSuite) FundAccount(addr sdk.AccAddress, coins sdk.Coins) {
	ts.FundAcc(addr, coins)
}

// CreateMockMethod creates a mock abi.Method for testing
func CreateMockMethod(name string, inputs, outputs abi.Arguments) abi.Method {
	// Create a mock method ID (first 4 bytes of keccak256 hash)
	methodSig := name
	hash := common.BytesToHash([]byte(methodSig))
	methodID := hash[:4]

	return abi.Method{
		Name:    name,
		RawName: name,
		Type:    abi.Function,
		Inputs:  inputs,
		Outputs: outputs,
		ID:      methodID,
	}
}

// BigIntToInt converts *big.Int to sdkmath.Int
func BigIntToInt(bi *big.Int) sdkmath.Int {
	return sdkmath.NewIntFromBigInt(bi)
}

// IntToBigInt converts sdkmath.Int to *big.Int
func IntToBigInt(i sdkmath.Int) *big.Int {
	return i.BigInt()
}

// PackMethodWithJSON packs a method call with a JSON string argument
func PackMethodWithJSON(method *abi.Method, jsonStr string) ([]byte, error) {
	args := []interface{}{jsonStr}
	packed, err := method.Inputs.Pack(args...)
	if err != nil {
		return nil, err
	}
	return append(method.ID, packed...), nil
}

// BuildQueryJSON is a generic helper to build JSON for any query request
// queryData should be a map[string]interface{} with the query fields
func BuildQueryJSON(queryData map[string]interface{}) (string, error) {
	jsonBytes, err := json.Marshal(queryData)
	if err != nil {
		return "", err
	}
	return string(jsonBytes), nil
}

// BuildGetPoolQueryJSON builds a JSON string for getPool query
func BuildGetPoolQueryJSON(poolId uint64) (string, error) {
	query := map[string]interface{}{
		"pool_id": poolId,
	}
	return BuildQueryJSON(query)
}

