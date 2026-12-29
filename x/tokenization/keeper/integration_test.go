package keeper_test

import (
	"sync"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	"github.com/stretchr/testify/suite"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"

	"github.com/cosmos/cosmos-sdk/baseapp"
	sdk "github.com/cosmos/cosmos-sdk/types"

	bitbadgesapp "github.com/bitbadges/bitbadgeschain/app"

	banktestutil "github.com/cosmos/cosmos-sdk/x/bank/testutil"
)

const (
	//Note these are alphanumerically sorted (needed for approvals test)
	alice   = "bb1e0w5t53nrq7p66fye6c8p0ynyhf6y24lke5430"
	bob     = "bb1jmjfq0tplp9tmx4v9uemw72y4d2wa5nrjmmk3q"
	charlie = "bb1xyxs3skf3f4jfqeuv89yyaqvjc6lffav9altme"

	signer = "bb15cftznlenkhfl0ykzwl525mczzrvt7y87thrwx"
)

type TestSuite struct {
	suite.Suite

	app         *bitbadgesapp.App
	ctx         sdk.Context
	queryClient types.QueryClient
	msgServer   types.MsgServer
}

var (
	sharedBaseOnce   sync.Once
	sharedBaseApp    *bitbadgesapp.App
	sharedBaseCtx    sdk.Context
	sharedBaseKeeper keeper.Keeper
)

// initSharedBase initializes the test app and base funded accounts once per test binary.
// Each test forks an isolated CacheContext off sharedBaseCtx and restores a clean copy
// of TokenizationKeeper so state never leaks between tests.
func initSharedBase() {
	sharedBaseOnce.Do(func() {
		app := bitbadgesapp.Setup(false)
		ctx := app.BaseApp.NewContext(false)

		bobAcc := app.AccountKeeper.NewAccountWithAddress(ctx, sdk.MustAccAddressFromBech32(bob))
		aliceAcc := app.AccountKeeper.NewAccountWithAddress(ctx, sdk.MustAccAddressFromBech32(alice))
		charlieAcc := app.AccountKeeper.NewAccountWithAddress(ctx, sdk.MustAccAddressFromBech32(charlie))
		signerAcc := app.AccountKeeper.NewAccountWithAddress(ctx, sdk.MustAccAddressFromBech32(signer))

		app.AccountKeeper.SetAccount(ctx, bobAcc)
		app.AccountKeeper.SetAccount(ctx, aliceAcc)
		app.AccountKeeper.SetAccount(ctx, charlieAcc)
		app.AccountKeeper.SetAccount(ctx, signerAcc)

		ubadgeAmount := sdkmath.NewInt(100 * 1e9) // 100 BADGE
		coins := sdk.NewCoins(sdk.NewInt64Coin("ubadge", ubadgeAmount.Int64()))

		banktestutil.FundAccount(ctx, app.BankKeeper, sdk.MustAccAddressFromBech32(bob), coins)
		banktestutil.FundAccount(ctx, app.BankKeeper, sdk.MustAccAddressFromBech32(alice), coins)
		banktestutil.FundAccount(ctx, app.BankKeeper, sdk.MustAccAddressFromBech32(charlie), coins)
		banktestutil.FundAccount(ctx, app.BankKeeper, sdk.MustAccAddressFromBech32(signer), coins)

		sharedBaseApp = app
		sharedBaseCtx = ctx
		sharedBaseKeeper = keeper.CloneKeeperForTest(app.TokenizationKeeper)
	})
}

func (suite *TestSuite) SetupSuite() {
	initSharedBase()
}

// SetupTest forks an isolated CacheContext off the shared base app state.
func (suite *TestSuite) SetupTest() {
	initSharedBase()

	// Restore clean TokenizationKeeper state so tests mutating keeper pointers or
	// custom checkers/verifiers cannot affect subsequent tests.
	*sharedBaseApp.TokenizationKeeper = keeper.CloneKeeperForTest(&sharedBaseKeeper)

	ctx, _ := sharedBaseCtx.CacheContext()
	ctx = ctx.WithBlockTime(time.Now()).WithEventManager(sdk.NewEventManager())

	queryHelper := baseapp.NewQueryServerTestHelper(ctx, sharedBaseApp.AppCodec().InterfaceRegistry())
	queryClient := types.NewQueryClient(queryHelper)

	suite.app = sharedBaseApp
	suite.ctx = ctx
	suite.msgServer = keeper.NewMsgServerImpl(sharedBaseApp.TokenizationKeeper)
	suite.queryClient = queryClient
}

func TestTokenizationKeeperTestSuite(t *testing.T) {
	suite.Run(t, new(TestSuite))
}
