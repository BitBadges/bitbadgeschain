package app

import (
	"fmt"
	"math/big"
	"testing"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	evmtypes "github.com/cosmos/evm/x/vm/types"
	ethcommon "github.com/ethereum/go-ethereum/common"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	ethcrypto "github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	appparams "github.com/bitbadges/bitbadgeschain/app/params"
	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	evmbanktypes "github.com/bitbadges/bitbadgeschain/x/evmbank/types"
	"github.com/bitbadges/bitbadgeschain/x/gamm/poolmodels/balancer"
	gammprecompile "github.com/bitbadges/bitbadgeschain/x/gamm/precompile"
)

func fundAccountDenom(t *testing.T, bbApp *App, ctx sdk.Context, addr ethcommon.Address, denom string, amount int64) {
	t.Helper()
	coins := sdk.NewCoins(sdk.NewInt64Coin(denom, amount))
	require.NoError(t, bbApp.BankKeeper.MintCoins(ctx, "mint", coins))
	require.NoError(t, bbApp.BankKeeper.SendCoinsFromModuleToAccount(ctx, "mint", sdk.AccAddress(addr.Bytes()), coins))
}

func fundAccountFractionalAbadge(t *testing.T, bbApp *App, ctx sdk.Context, addr ethcommon.Address, fracAbadge int64) {
	t.Helper()
	coins := sdk.NewCoins(sdk.NewInt64Coin(evmbanktypes.ExtendedCoinDenom(), fracAbadge))
	require.NoError(t, bbApp.PreciseBankKeeper.MintCoins(ctx, evmtypes.ModuleName, coins))
	require.NoError(t, bbApp.PreciseBankKeeper.SendCoinsFromModuleToAccount(ctx, evmtypes.ModuleName, sdk.AccAddress(addr.Bytes()), coins))
}

func createUbadgeUatomPool(t *testing.T, bbApp *App, ctx sdk.Context, creator ethcommon.Address) uint64 {
	t.Helper()
	fundAccountDenom(t, bbApp, ctx, creator, appparams.BaseCoinUnit, 20_000_000)
	fundAccountDenom(t, bbApp, ctx, creator, "uatom", 20_000_000)

	poolID, err := bbApp.PoolManagerKeeper.CreatePool(ctx, balancer.NewMsgCreateBalancerPool(
		sdk.AccAddress(creator.Bytes()),
		balancer.PoolParams{
			SwapFee: osmomath.ZeroDec(),
			ExitFee: osmomath.ZeroDec(),
		},
		[]balancer.PoolAsset{
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin(appparams.BaseCoinUnit, 10_000_000)},
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin("uatom", 10_000_000)},
		},
	))
	require.NoError(t, err)
	return poolID
}

// TestGammPrecompileUbadgeAndFractionalAbadgeAtomicity verifies end-to-end through
// FinalizeBlock + Commit that 0x1002 GAMM precompile operations involving ubadge
// interact cleanly with x/evmbank fractional abadge balances on both commit and
// outer EVM frame revert.
func TestGammPrecompileUbadgeAndFractionalAbadgeAtomicity(t *testing.T) {
	t.Run("commit_preserves_fractional_abadge_and_updates_ubadge_parity", func(t *testing.T) {
		bbApp := Setup(false)
		ctx := bbApp.NewContext(false)
		require.NoError(t, bbApp.EnableAllPrecompiles(ctx))

		key, from := newFundedEVMAccount(t, bbApp, ctx)
		lpCreator := newEVMAddress(t)
		poolID := createUbadgeUatomPool(t, bbApp, ctx, lpCreator)

		// Give the EVM caller a non-zero fractional abadge balance (< 1e9) alongside ubadge.
		const initialFrac = int64(345_678_901)
		fundAccountFractionalAbadge(t, bbApp, ctx, from, initialFrac)

		fromAcc := sdk.AccAddress(from.Bytes())
		require.Equal(t, sdkmath.NewInt(initialFrac), bbApp.PreciseBankKeeper.GetFractionalBalance(ctx, fromAcc))
		ubadgeBefore := bbApp.BankKeeper.GetBalance(ctx, fromAcc, appparams.BaseCoinUnit).Amount
		uatomBefore := bbApp.BankKeeper.GetBalance(ctx, fromAcc, "uatom").Amount
		require.True(t, uatomBefore.IsZero())

		// Swap 500_000 ubadge -> uatom via 0x1002 GAMM precompile.
		const swapInUbadge = int64(500_000)
		swapJSON := fmt.Sprintf(
			`{"routes":[{"pool_id":%d,"token_out_denom":"uatom"}],"token_in":{"denom":%q,"amount":"%d"},"token_out_min_amount":"1"}`,
			poolID, appparams.BaseCoinUnit, swapInUbadge,
		)
		swapInput, err := gammprecompile.ABI.Pack(gammprecompile.SwapExactAmountInMethod, swapJSON)
		require.NoError(t, err)

		gammAddr := ethcommon.HexToAddress(gammprecompile.GammPrecompileAddress)
		nonce := nonceOf(t, bbApp, from)
		tx, err := ethtypes.SignTx(
			ethtypes.NewTransaction(nonce, gammAddr, big.NewInt(0), maxTestGasLimit, testGasPrice, swapInput),
			ethtypes.NewEIP155Signer(evmChainID(t)),
			key,
		)
		require.NoError(t, err)

		res := deliverBlock(t, bbApp, bbApp.LastBlockHeight()+1, from, tx)
		evmResp := extractEthereumTxResponse(t, res[0])
		require.Empty(t, evmResp.VmError, "0x1002 GAMM swapExactAmountIn must succeed: %s", evmResp.VmError)

		unpacked, err := gammprecompile.ABI.Methods[gammprecompile.SwapExactAmountInMethod].Outputs.Unpack(evmResp.Ret)
		require.NoError(t, err)
		require.Len(t, unpacked, 1)
		tokenOut := unpacked[0].(*big.Int)
		require.True(t, tokenOut.Sign() > 0, "swap output must be positive")

		// Check post-commit integer ubadge, uatom, fractional abadge, and global EVM<->Cosmos parity.
		checkCtx := bbApp.NewContext(true)
		feeUnits := new(big.Int).Div(new(big.Int).Mul(testGasPrice, big.NewInt(res[0].GasUsed)), ubadgeToWeiFactor)
		wantUbadge := ubadgeBefore.Sub(sdkmath.NewInt(swapInUbadge)).Sub(sdkmath.NewIntFromBigInt(feeUnits))
		require.Equal(t, wantUbadge.String(), bbApp.BankKeeper.GetBalance(checkCtx, fromAcc, appparams.BaseCoinUnit).Amount.String(),
			"caller ubadge balance must reflect swap input + gas fee after commit")
		require.Equal(t, tokenOut.String(), bbApp.BankKeeper.GetBalance(checkCtx, fromAcc, "uatom").Amount.String(),
			"caller uatom balance must match returned swap output")
		require.Equal(t, sdkmath.NewInt(initialFrac).String(), bbApp.PreciseBankKeeper.GetFractionalBalance(checkCtx, fromAcc).String(),
			"caller fractional abadge balance must be preserved across integer-denom GAMM swap")

		assertEVMParityAndBankConservation(t, bbApp, checkCtx, from, lpCreator)

		// Swap the received uatom back to ubadge to verify bidirectional ubadge credit into StateDB + x/evmbank.
		ubadgeBeforeBack := bbApp.BankKeeper.GetBalance(checkCtx, fromAcc, appparams.BaseCoinUnit).Amount
		swapBackJSON := fmt.Sprintf(
			`{"routes":[{"pool_id":%d,"token_out_denom":%q}],"token_in":{"denom":"uatom","amount":%q},"token_out_min_amount":"1"}`,
			poolID, appparams.BaseCoinUnit, tokenOut.String(),
		)
		swapBackInput, err := gammprecompile.ABI.Pack(gammprecompile.SwapExactAmountInMethod, swapBackJSON)
		require.NoError(t, err)

		nonce = nonceOf(t, bbApp, from)
		txBack, err := ethtypes.SignTx(
			ethtypes.NewTransaction(nonce, gammAddr, big.NewInt(0), maxTestGasLimit, testGasPrice, swapBackInput),
			ethtypes.NewEIP155Signer(evmChainID(t)),
			key,
		)
		require.NoError(t, err)

		resBack := deliverBlock(t, bbApp, bbApp.LastBlockHeight()+1, from, txBack)
		evmRespBack := extractEthereumTxResponse(t, resBack[0])
		require.Empty(t, evmRespBack.VmError, "reverse swap must succeed: %s", evmRespBack.VmError)

		unpackedBack, err := gammprecompile.ABI.Methods[gammprecompile.SwapExactAmountInMethod].Outputs.Unpack(evmRespBack.Ret)
		require.NoError(t, err)
		ubadgeOut := unpackedBack[0].(*big.Int)
		require.True(t, ubadgeOut.Sign() > 0)

		checkCtx = bbApp.NewContext(true)
		feeUnitsBack := new(big.Int).Div(new(big.Int).Mul(testGasPrice, big.NewInt(resBack[0].GasUsed)), ubadgeToWeiFactor)
		wantUbadgeAfterBack := ubadgeBeforeBack.Add(sdkmath.NewIntFromBigInt(ubadgeOut)).Sub(sdkmath.NewIntFromBigInt(feeUnitsBack))
		require.Equal(t, wantUbadgeAfterBack.String(), bbApp.BankKeeper.GetBalance(checkCtx, fromAcc, appparams.BaseCoinUnit).Amount.String(),
			"reverse swap ubadge proceeds must persist through StateDB commit")
		require.Equal(t, sdkmath.NewInt(initialFrac).String(), bbApp.PreciseBankKeeper.GetFractionalBalance(checkCtx, fromAcc).String(),
			"caller fractional abadge balance must remain intact after reverse swap")
		assertEVMParityAndBankConservation(t, bbApp, checkCtx, from, lpCreator)
	})

	t.Run("outer_revert_rolls_back_gamm_swap_and_preserves_fractional_abadge", func(t *testing.T) {
		bbApp := Setup(false)
		ctx := bbApp.NewContext(false)
		require.NoError(t, bbApp.EnableAllPrecompiles(ctx))

		key, eoa := newFundedEVMAccount(t, bbApp, ctx)
		lpCreator := newEVMAddress(t)
		poolID := createUbadgeUatomPool(t, bbApp, ctx, lpCreator)

		gammAddr := ethcommon.HexToAddress(gammprecompile.GammPrecompileAddress)
		predictedReverter := ethcrypto.CreateAddress(eoa, 0)

		// Fund the CallThenRevert contract with both integer ubadge and fractional abadge.
		const contractUbadge = int64(1_000_000)
		const contractFrac = int64(777_654_321)
		fundAccountUbadge(t, bbApp, ctx, predictedReverter, contractUbadge)
		fundAccountFractionalAbadge(t, bbApp, ctx, predictedReverter, contractFrac)

		reverter := deployContractViaBlock(t, bbApp, key, eoa, bbApp.LastBlockHeight()+1, buildCallThenRevertInitCode(gammAddr))
		require.Equal(t, predictedReverter, reverter)

		// Snapshot pool liquidity and balances before the reverting tx.
		beforeCtx := bbApp.NewContext(true)
		reverterAcc := sdk.AccAddress(reverter.Bytes())
		poolBefore, err := bbApp.GammKeeper.GetPoolAndPoke(beforeCtx, poolID)
		require.NoError(t, err)
		poolLiqBefore := poolBefore.GetTotalPoolLiquidity(beforeCtx)
		eoaBefore := bbApp.BankKeeper.GetBalance(beforeCtx, sdk.AccAddress(eoa.Bytes()), appparams.BaseCoinUnit).Amount

		swapJSON := fmt.Sprintf(
			`{"routes":[{"pool_id":%d,"token_out_denom":"uatom"}],"token_in":{"denom":%q,"amount":"250000"},"token_out_min_amount":"1"}`,
			poolID, appparams.BaseCoinUnit,
		)
		swapInput, err := gammprecompile.ABI.Pack(gammprecompile.SwapExactAmountInMethod, swapJSON)
		require.NoError(t, err)

		nonce := nonceOf(t, bbApp, eoa)
		tx, err := ethtypes.SignTx(
			ethtypes.NewTransaction(nonce, reverter, big.NewInt(0), maxTestGasLimit, testGasPrice, swapInput),
			ethtypes.NewEIP155Signer(evmChainID(t)),
			key,
		)
		require.NoError(t, err)

		res := deliverBlock(t, bbApp, bbApp.LastBlockHeight()+1, eoa, tx)
		evmResp := extractEthereumTxResponse(t, res[0])
		require.NotEmpty(t, evmResp.VmError, "outer CallThenRevert contract must revert")
		require.Len(t, evmResp.Ret, 32, "revert payload must carry inner CALL result")
		require.Equal(t, byte(1), evmResp.Ret[31],
			"inner 0x1002 GAMM swap must have succeeded before outer REVERT")

		// Verify complete rollback of bank, pool liquidity, and fractional abadge state.
		afterCtx := bbApp.NewContext(true)
		require.Equal(t, sdkmath.NewInt(contractUbadge).String(),
			bbApp.BankKeeper.GetBalance(afterCtx, reverterAcc, appparams.BaseCoinUnit).Amount.String(),
			"reverter ubadge balance must be restored after outer revert")
		require.True(t,
			bbApp.BankKeeper.GetBalance(afterCtx, reverterAcc, "uatom").Amount.IsZero(),
			"reverter must hold 0 uatom after outer revert")
		require.Equal(t, sdkmath.NewInt(contractFrac).String(),
			bbApp.PreciseBankKeeper.GetFractionalBalance(afterCtx, reverterAcc).String(),
			"reverter fractional abadge balance must be restored after outer revert")

		poolAfter, err := bbApp.GammKeeper.GetPoolAndPoke(afterCtx, poolID)
		require.NoError(t, err)
		require.Equal(t, poolLiqBefore.String(), poolAfter.GetTotalPoolLiquidity(afterCtx).String(),
			"pool liquidity must be completely unchanged after outer revert")

		eoaAfter := bbApp.BankKeeper.GetBalance(afterCtx, sdk.AccAddress(eoa.Bytes()), appparams.BaseCoinUnit).Amount
		require.True(t, eoaAfter.LT(eoaBefore), "EOA must pay gas for reverted tx")
		assertEVMParityAndBankConservation(t, bbApp, afterCtx, eoa, reverter, lpCreator)
	})
}
