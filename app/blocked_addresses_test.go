package app

import (
	"testing"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	bankkeeper "github.com/cosmos/cosmos-sdk/x/bank/keeper"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	appparams "github.com/bitbadges/bitbadgeschain/app/params"
)

// TestModuleAccountsBlockedFromBankSends checks that every module account
// except gov (which receives proposal deposits) refuses bank sends, both in
// the live bank keeper and in the BlockedAddresses helper used by the
// simulation tests.
func TestModuleAccountsBlockedFromBankSends(t *testing.T) {
	app := Setup(false)

	blocked := BlockedAddresses()
	precompiles := GetBlockedPrecompileAddresses()
	// All active module accounts except gov, plus the retired precisebank reserve,
	// plus all static precompile addresses.
	require.Len(t, blocked, len(moduleAccPerms)+len(precompiles),
		"all module accounts (except gov), retired precisebank, and all static precompiles must be blocked")
	require.True(t, blocked["precisebank"], "retired precisebank reserve must remain blocked")
	require.True(t, app.BankKeeper.BlockedAddr(authtypes.NewModuleAddress("precisebank")),
		"retired precisebank reserve must be blocked in BankKeeper")

	for _, perm := range moduleAccPerms {
		addr := authtypes.NewModuleAddress(perm.Account)
		if perm.Account == govtypes.ModuleName {
			require.False(t, app.BankKeeper.BlockedAddr(addr), "gov must accept deposits")
			require.False(t, blocked[perm.Account])
			continue
		}
		require.True(t, app.BankKeeper.BlockedAddr(addr), "module account %q must be blocked from bank sends", perm.Account)
		require.True(t, blocked[perm.Account], "BlockedAddresses must list %q", perm.Account)
	}
}

// TestStaticPrecompilesBlockedFromBankSends verifies that every static precompile
// address (Ethereum 0x0001..0x000a + Osaka, Cosmos defaults 0x0400/0x0800..0x0807,
// and custom BitBadges 0x1001..0x1003) is blocked in BankKeeper and
// BlockedAddresses(), and that MsgSend to a custom precompile is rejected.
func TestStaticPrecompilesBlockedFromBankSends(t *testing.T) {
	app := Setup(false)
	ctx := app.NewContext(false)
	blocked := BlockedAddresses()

	// Explicit mandatory ranges from security audit (CHAIN-H2)
	mandatory := []common.Address{
		common.HexToAddress("0x0000000000000000000000000000000000000001"),
		common.HexToAddress("0x0000000000000000000000000000000000000002"),
		common.HexToAddress("0x0000000000000000000000000000000000000003"),
		common.HexToAddress("0x0000000000000000000000000000000000000004"),
		common.HexToAddress("0x0000000000000000000000000000000000000005"),
		common.HexToAddress("0x0000000000000000000000000000000000000006"),
		common.HexToAddress("0x0000000000000000000000000000000000000007"),
		common.HexToAddress("0x0000000000000000000000000000000000000008"),
		common.HexToAddress("0x0000000000000000000000000000000000000009"),
		common.HexToAddress("0x000000000000000000000000000000000000000a"),
		common.HexToAddress("0x0000000000000000000000000000000000000400"),
		common.HexToAddress("0x0000000000000000000000000000000000000800"),
		common.HexToAddress("0x0000000000000000000000000000000000000801"),
		common.HexToAddress("0x0000000000000000000000000000000000000802"),
		common.HexToAddress("0x0000000000000000000000000000000000000803"),
		common.HexToAddress("0x0000000000000000000000000000000000000804"),
		common.HexToAddress("0x0000000000000000000000000000000000000805"),
		common.HexToAddress("0x0000000000000000000000000000000000000806"),
		common.HexToAddress("0x0000000000000000000000000000000000000807"),
		common.HexToAddress("0x0000000000000000000000000000000000001001"),
		common.HexToAddress("0x0000000000000000000000000000000000001002"),
		common.HexToAddress("0x0000000000000000000000000000000000001003"),
	}

	allToCheck := append(mandatory, GetBlockedPrecompileAddresses()...)
	for _, evmAddr := range allToCheck {
		accAddr := sdk.AccAddress(evmAddr.Bytes())
		require.True(t, app.BankKeeper.BlockedAddr(accAddr),
			"BankKeeper.BlockedAddr must return true for precompile %s (%s)", evmAddr.Hex(), accAddr.String())
		require.True(t, blocked[accAddr.String()],
			"BlockedAddresses() must contain precompile %s (%s)", evmAddr.Hex(), accAddr.String())
	}

	// Verify MsgSend to 0x1001..0x1003 fails at the bank msg server.
	sender := sdk.AccAddress(newEVMAddress(t).Bytes())
	funds := sdk.NewCoins(sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(1_000)))
	require.NoError(t, app.BankKeeper.MintCoins(ctx, "mint", funds))
	require.NoError(t, app.BankKeeper.SendCoinsFromModuleToAccount(ctx, "mint", sender, funds))

	msgServer := bankkeeper.NewMsgServerImpl(app.BankKeeper)
	for _, customAddr := range GetAllCustomPrecompileAddresses() {
		toAddr := sdk.AccAddress(customAddr.Bytes())
		_, err := msgServer.Send(ctx, &banktypes.MsgSend{
			FromAddress: sender.String(),
			ToAddress:   toAddr.String(),
			Amount:      sdk.NewCoins(sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(1))),
		})
		require.Error(t, err, "MsgSend to custom precompile %s must be rejected", customAddr.Hex())
		require.Contains(t, err.Error(), "not allowed to receive funds")
	}
}
