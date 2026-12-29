package helpers

import (
	"encoding/json"
	"math/big"
	"sync"
	"testing"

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
	sendmanagerkeeper "github.com/bitbadges/bitbadgeschain/x/sendmanager/keeper"
	sendmanager "github.com/bitbadges/bitbadgeschain/x/sendmanager/precompile"
	sendmanagertypes "github.com/bitbadges/bitbadgeschain/x/sendmanager/types"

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

	Precompile  *sendmanager.Precompile
	MsgServer   sendmanagertypes.MsgServer
	QueryClient sendmanagertypes.QueryClient

	// Test addresses (EVM format)
	AliceEVM   common.Address
	BobEVM     common.Address
	CharlieEVM common.Address

	// Test addresses (Cosmos format)
	Alice   sdk.AccAddress
	Bob     sdk.AccAddress
	Charlie sdk.AccAddress
}

var (
	sharedSendmanagerBaseOnce sync.Once
	sharedSendmanagerApp      *app.App
	sharedSendmanagerBaseCtx  sdk.Context
	sharedSendmanagerRouter   sendmanagertypes.AliasDenomRouter
	sharedSendmanagerAliceEVM = common.HexToAddress("0x1111111111111111111111111111111111111111")
	sharedSendmanagerBobEVM   = common.HexToAddress("0x2222222222222222222222222222222222222222")
	sharedSendmanagerCharlEVM = common.HexToAddress("0x3333333333333333333333333333333333333333")
)

func initSharedSendmanagerBase(t *testing.T) {
	sharedSendmanagerBaseOnce.Do(func() {
		params.InitSDKConfigWithoutSeal()

		base := &TestSuite{}
		base.SetT(t)
		base.App = app.Setup(false)
		base.Ctx = base.App.BaseApp.NewContextLegacy(false, cmtproto.Header{Height: 1, ChainID: "bitbadges-1"})

		alice := sdk.AccAddress(sharedSendmanagerAliceEVM.Bytes())
		bob := sdk.AccAddress(sharedSendmanagerBobEVM.Bytes())
		charlie := sdk.AccAddress(sharedSendmanagerCharlEVM.Bytes())

		defaultCoins := sdk.NewCoins(
			sdk.NewCoin("stake", sdkmath.NewInt(1_000_000_000_000)),
			sdk.NewCoin("uosmo", sdkmath.NewInt(1_000_000_000_000)),
		)
		base.FundAcc(alice, defaultCoins)
		base.FundAcc(bob, defaultCoins)
		base.FundAcc(charlie, defaultCoins)

		sharedSendmanagerApp = base.App
		sharedSendmanagerBaseCtx = base.Ctx
		sharedSendmanagerRouter = sendmanagerkeeper.NewTokenizationAliasDenomRouter(base.App.TokenizationKeeper)
	})
}

// NewTestSuite creates a new test suite with initialized keeper and isolated CacheContext
// forked off a shared base app instance.
func NewTestSuite(t *testing.T) *TestSuite {
	params.InitSDKConfigWithoutSeal()
	initSharedSendmanagerBase(t)

	// Restore default alias router in case a previous test registered a mock router.
	sharedSendmanagerApp.SendmanagerKeeper.SetAliasRouter(sharedSendmanagerRouter)

	ts := &TestSuite{}
	ts.SetT(t)
	ts.App = sharedSendmanagerApp

	ctx, _ := sharedSendmanagerBaseCtx.CacheContext()
	ts.Ctx = ctx.WithGasMeter(storetypes.NewInfiniteGasMeter()).
		WithBlockGasMeter(storetypes.NewInfiniteGasMeter()).
		WithEventManager(sdk.NewEventManager())
	ts.QueryHelper = &baseapp.QueryServiceTestHelper{
		GRPCQueryRouter: ts.App.GRPCQueryRouter(),
		Ctx:             ts.Ctx,
	}
	ts.TestAccs = []sdk.AccAddress{}

	ts.Precompile = sendmanager.NewPrecompile(ts.App.SendmanagerKeeper, ts.App.PreciseBankKeeper)
	ts.MsgServer = sendmanagerkeeper.NewMsgServerImpl(ts.App.SendmanagerKeeper)
	ts.QueryClient = sendmanagertypes.NewQueryClient(ts.QueryHelper)
	ts.AliceEVM = sharedSendmanagerAliceEVM
	ts.BobEVM = sharedSendmanagerBobEVM
	ts.CharlieEVM = sharedSendmanagerCharlEVM
	ts.Alice = sdk.AccAddress(sharedSendmanagerAliceEVM.Bytes())
	ts.Bob = sdk.AccAddress(sharedSendmanagerBobEVM.Bytes())
	ts.Charlie = sdk.AccAddress(sharedSendmanagerCharlEVM.Bytes())

	return ts
}

// CreateMockContract creates a mock EVM contract for testing
func (ts *TestSuite) CreateMockContract(caller common.Address, input []byte) *vm.Contract {
	precompileAddr := common.HexToAddress(sendmanager.SendManagerPrecompileAddress)
	valueUint256, _ := uint256.FromBig(big.NewInt(0))
	contract := vm.NewContract(caller, precompileAddr, valueUint256, 1000000, nil)
	if len(input) > 0 {
		// SetupABI reads from contract.Input, so we need to set it explicitly
		contract.Input = input
		contract.SetCallCode(common.Hash{}, input)
	}
	return contract
}

// PackMethodWithJSON packs a method call with a JSON string argument
func PackMethodWithJSON(method *abi.Method, jsonStr string) ([]byte, error) {
	return method.Inputs.Pack(jsonStr)
}

// PackMethodCall packs a method ID with its arguments for precompile calls
func PackMethodCall(method *abi.Method, jsonStr string) ([]byte, error) {
	args, err := method.Inputs.Pack(jsonStr)
	if err != nil {
		return nil, err
	}
	// Prepend method ID (first 4 bytes)
	methodID := method.ID
	return append(methodID[:], args...), nil
}

// BuildQueryJSON builds a JSON string from a map
func BuildQueryJSON(data map[string]interface{}) (string, error) {
	jsonBytes, err := json.Marshal(data)
	if err != nil {
		return "", err
	}
	return string(jsonBytes), nil
}

// BuildSendJSON builds a JSON string for MsgSendWithAliasRouting
// amount should be a Coins array: [{"denom": "stake", "amount": "1000"}]
func BuildSendJSON(fromAddress string, toAddress string, amount string, denom string) (string, error) {
	msg := map[string]interface{}{
		"from_address": fromAddress,
		"to_address":   toAddress,
		"amount": []map[string]interface{}{
			{
				"denom":  denom,
				"amount": amount,
			},
		},
	}
	return BuildQueryJSON(msg)
}
