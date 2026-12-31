package app

import (
	"encoding/hex"
	"fmt"
	"math"
	"math/big"
	"testing"

	sdkmath "cosmossdk.io/math"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/ethereum/go-ethereum/accounts/abi"
	ethcommon "github.com/ethereum/go-ethereum/common"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/core/vm"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	appparams "github.com/bitbadges/bitbadgeschain/app/params"
	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	"github.com/bitbadges/bitbadgeschain/x/gamm/poolmodels/balancer"
	gammprecompile "github.com/bitbadges/bitbadgeschain/x/gamm/precompile"
	gammtypes "github.com/bitbadges/bitbadgeschain/x/gamm/types"
	sendmanagerprecompile "github.com/bitbadges/bitbadgeschain/x/sendmanager/precompile"
	tokenizationkeeper "github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	tokenizationtypes "github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

// buildToggleableStaticCallForwarderInitCode deploys a minimal EVM contract
// targeting targetAddr (0x1002):
//   - Call with 32-byte calldata: stores calldata[0..32] into storage slot 0.
//   - Any other call: if slot 0 == 0 returns empty bytes; otherwise forwards
//     calldata via STATICCALL (0xFA) to targetAddr and propagates output or
//     revert data.
func buildToggleableStaticCallForwarderInitCode(target ethcommon.Address) []byte {
	runtime := make([]byte, 0, 77)
	runtime = append(runtime,
		0x36,       // 0x00: CALLDATASIZE
		0x60, 0x20, // 0x01: PUSH1 32
		0x14,       // 0x03: EQ
		0x60, 0x0e, // 0x04: PUSH1 0x0e (setter)
		0x57,       // 0x06: JUMPI
		0x60, 0x00, // 0x07: PUSH1 0
		0x54,       // 0x09: SLOAD
		0x60, 0x16, // 0x0a: PUSH1 0x16 (forwarder)
		0x57, // 0x0c: JUMPI
		0x00, // 0x0d: STOP (disabled)
		// setter @ 0x0e:
		0x5b,       // 0x0e: JUMPDEST
		0x60, 0x00, // 0x0f: PUSH1 0
		0x35,       // 0x11: CALLDATALOAD
		0x60, 0x00, // 0x12: PUSH1 0
		0x55, // 0x14: SSTORE
		0x00, // 0x15: STOP
		// forwarder @ 0x16:
		0x5b,       // 0x16: JUMPDEST
		0x36,       // 0x17: CALLDATASIZE
		0x60, 0x00, // 0x18: PUSH1 0
		0x60, 0x00, // 0x1a: PUSH1 0
		0x37,       // 0x1c: CALLDATACOPY
		0x60, 0x00, // 0x1d: PUSH1 0 (retSize)
		0x60, 0x00, // 0x1f: PUSH1 0 (retOffset)
		0x36,       // 0x21: CALLDATASIZE (argsSize)
		0x60, 0x00, // 0x22: PUSH1 0 (argsOffset)
		0x73, // 0x24: PUSH20 target
	)
	runtime = append(runtime, target.Bytes()...)
	runtime = append(runtime,
		0x5a,       // 0x39: GAS
		0xfa,       // 0x3a: STATICCALL
		0x3d,       // 0x3b: RETURNDATASIZE
		0x60, 0x00, // 0x3c: PUSH1 0
		0x60, 0x00, // 0x3e: PUSH1 0
		0x3e,       // 0x40: RETURNDATACOPY
		0x60, 0x48, // 0x41: PUSH1 0x48
		0x57,       // 0x43: JUMPI
		0x3d,       // 0x44: RETURNDATASIZE
		0x60, 0x00, // 0x45: PUSH1 0
		0xfd,       // 0x47: REVERT
		0x5b,       // 0x48: JUMPDEST
		0x3d,       // 0x49: RETURNDATASIZE
		0x60, 0x00, // 0x4a: PUSH1 0
		0xf3, // 0x4c: RETURN
	)
	return wrapRuntimeAsInitCode(runtime)
}

// TestGammSettlementEVMQueryChallengeReadConsistency exercises real cross-VM
// calls where a badgeslp: pool's tokenization transfer invokes a post-transfer
// EVMQueryChallenge that queries 0x1002 (getPool, spotPrice, getTotalShares).
// Mid-settlement 0x1002 reads during swapExactAmountIn, joinPool, exitPool, and
// createPool must be rejected deterministically, while standalone 0x1002
// queries and normal non-GAMM transfers invoking the exact same
// EVMQueryChallenge must succeed.
func TestGammSettlementEVMQueryChallengeReadConsistency(t *testing.T) {
	const expectedGuardMsg = "gamm pool queries are unavailable while pool settlement is in progress"

	queryKinds := []string{"getPool", "spotPrice", "getTotalShares"}

	for _, kind := range queryKinds {
		t.Run("query_"+kind, func(t *testing.T) {
			bbApp := Setup(false)
			ctx := bbApp.NewContext(false)
			require.NoError(t, bbApp.EnableAllPrecompiles(ctx))

			key, from := newFundedEVMAccount(t, bbApp, ctx)
			peer := newEVMAddress(t)
			fromAcc := sdk.AccAddress(from.Bytes())
			fromBech32 := fromAcc.String()

			gammAddr := ethcommon.HexToAddress(gammprecompile.GammPrecompileAddress)
			sendAddr := ethcommon.HexToAddress(sendmanagerprecompile.SendManagerPrecompileAddress)

			// Deploy the toggleable STATICCALL forwarder targeting 0x1002.
			// Initially slot 0 == 0 so initial mint and initial CreatePool succeed.
			forwarder := deployContractViaBlock(t, bbApp, key, from, bbApp.LastBlockHeight()+1, buildToggleableStaticCallForwarderInitCode(gammAddr))

			// Predict collection ID (1) and pool ID (1) on this fresh app instance.
			const predictedPoolID = uint64(1)
			aliasDenom := tokenizationkeeper.AliasDenomPrefix + "1:qsettle"

			var queryCalldata []byte
			var err error
			switch kind {
			case "getPool":
				queryCalldata, err = gammprecompile.ABI.Pack(gammprecompile.GetPoolMethod, fmt.Sprintf(`{"pool_id":%d}`, predictedPoolID))
			case "spotPrice":
				queryCalldata, err = gammprecompile.ABI.Pack(
					gammprecompile.SpotPriceMethod,
					fmt.Sprintf(`{"pool_id":%d,"base_asset_denom":%q,"quote_asset_denom":%q}`, predictedPoolID, appparams.BaseCoinUnit, aliasDenom),
				)
			case "getTotalShares":
				queryCalldata, err = gammprecompile.ABI.Pack(gammprecompile.GetTotalSharesMethod, fmt.Sprintf(`{"pool_id":%d}`, predictedPoolID))
			}
			require.NoError(t, err)

			fullRange := []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
			oneRange := []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}
			tokSrv := tokenizationkeeper.NewMsgServerImpl(bbApp.TokenizationKeeper)

			writeCtx := bbApp.NewUncachedContext(false, cmtproto.Header{Height: bbApp.LastBlockHeight()})
			createResp, err := tokSrv.UniversalUpdateCollection(sdk.WrapSDKContext(writeCtx), &tokenizationtypes.MsgUniversalUpdateCollection{
				Creator:             fromBech32,
				CollectionId:        sdkmath.ZeroUint(),
				UpdateValidTokenIds: true,
				ValidTokenIds:       oneRange,
				UpdateManager:       true,
				Manager:             fromBech32,
				UpdateCollectionPermissions: true,
				CollectionPermissions:       &tokenizationtypes.CollectionPermissions{},
				DefaultBalances: &tokenizationtypes.UserBalanceStore{
					Balances:                                  []*tokenizationtypes.Balance{},
					AutoApproveSelfInitiatedOutgoingTransfers: true,
					AutoApproveSelfInitiatedIncomingTransfers: true,
					AutoApproveAllIncomingTransfers:           true,
					UserPermissions:                           &tokenizationtypes.UserPermissions{},
				},
				UpdateCollectionApprovals: true,
				CollectionApprovals: []*tokenizationtypes.CollectionApproval{
					{
						ApprovalId:        "mint",
						FromListId:        tokenizationtypes.MintAddress,
						ToListId:          "AllWithoutMint",
						InitiatedByListId: fromBech32,
						TransferTimes:     fullRange,
						TokenIds:          oneRange,
						OwnershipTimes:    fullRange,
						ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{
							OverridesFromOutgoingApprovals: true,
							OverridesToIncomingApprovals:   true,
						},
					},
					{
						ApprovalId:        "transfer",
						FromListId:        "AllWithoutMint",
						ToListId:          "AllWithoutMint",
						InitiatedByListId: "AllWithoutMint",
						TransferTimes:     fullRange,
						TokenIds:          oneRange,
						OwnershipTimes:    fullRange,
						ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{
							OverridesFromOutgoingApprovals: false,
							OverridesToIncomingApprovals:   true,
						},
					},
				},
				Invariants: &tokenizationtypes.InvariantsAddObject{
					EvmQueryChallenges: []*tokenizationtypes.EVMQueryChallenge{
						{
							ContractAddress: forwarder.Hex(),
							Calldata:        hex.EncodeToString(queryCalldata),
							GasLimit:        sdkmath.NewUint(350_000),
						},
					},
				},
				AliasPathsToAdd: []*tokenizationtypes.AliasPathAddObject{
					{
						Denom: "qsettle",
						Conversion: &tokenizationtypes.ConversionWithoutDenom{
							SideA: &tokenizationtypes.ConversionSideA{Amount: sdkmath.NewUint(1)},
							SideB: []*tokenizationtypes.Balance{{Amount: sdkmath.NewUint(1), TokenIds: oneRange, OwnershipTimes: fullRange}},
						},
						Symbol:     "QST",
						DenomUnits: []*tokenizationtypes.DenomUnit{{Decimals: sdkmath.NewUint(6), Symbol: "qsettle", IsDefaultDisplay: true}},
					},
				},
			})
			require.NoError(t, err)
			collID := createResp.CollectionId
			require.Equal(t, sdkmath.NewUint(1), collID)

			_, err = tokSrv.TransferTokens(sdk.WrapSDKContext(writeCtx), &tokenizationtypes.MsgTransferTokens{
				Creator:      fromBech32,
				CollectionId: collID,
				Transfers: []*tokenizationtypes.Transfer{
					{
						From:        tokenizationtypes.MintAddress,
						ToAddresses: []string{fromBech32},
						Balances:    []*tokenizationtypes.Balance{{Amount: sdkmath.NewUint(10_000), TokenIds: oneRange, OwnershipTimes: fullRange}},
					},
				},
			})
			require.NoError(t, err)

			// Create pool 1 while forwarder slot 0 == 0.
			poolID, err := bbApp.PoolManagerKeeper.CreatePool(writeCtx, balancer.NewMsgCreateBalancerPool(
				fromAcc,
				balancer.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
				[]balancer.PoolAsset{
					{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin(aliasDenom, 1_000)},
					{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin(appparams.BaseCoinUnit, 10_000_000)},
				},
			))
			require.NoError(t, err)
			require.Equal(t, predictedPoolID, poolID)
			shareDenom := gammtypes.GetPoolShareDenom(poolID)

			signAndDeliver := func(target ethcommon.Address, input []byte, gas uint64) *ethtypes.Transaction {
				t.Helper()
				tx, signErr := ethtypes.SignTx(
					ethtypes.NewTransaction(nonceOf(t, bbApp, from), target, big.NewInt(0), gas, testGasPrice, input),
					ethtypes.NewEIP155Signer(evmChainID(t)),
					key,
				)
				require.NoError(t, signErr)
				return tx
			}

			// Enable the forwarder (slot 0 = 1) so every subsequent collection transfer
			// invokes STATICCALL -> 0x1002(queryCalldata).
			enablePayload := ethcommon.BigToHash(big.NewInt(1)).Bytes()
			enableRes := deliverBlock(t, bbApp, bbApp.LastBlockHeight()+1, from, signAndDeliver(forwarder, enablePayload, 200_000))
			require.Empty(t, extractEthereumTxResponse(t, enableRes[0]).VmError)
			require.Equal(t, ethcommon.BigToHash(big.NewInt(1)), bbApp.EVMKeeper.GetState(bbApp.NewContext(true), forwarder, ethcommon.BigToHash(big.NewInt(0))))

			// 1. Standalone 0x1002 query succeeds.
			qRes := deliverBlock(t, bbApp, bbApp.LastBlockHeight()+1, from, signAndDeliver(gammAddr, queryCalldata, 500_000))
			qResp := extractEthereumTxResponse(t, qRes[0])
			require.Empty(t, qResp.VmError, "standalone 0x1002 %s query must succeed", kind)
			require.NotEmpty(t, qResp.Ret)

			// 2. Normal non-GAMM transfer via 0x1003.send invoking the exact same EVMQueryChallenge -> 0x1002 succeeds.
			normalSendJSON := fmt.Sprintf(`{"to_address":%q,"amount":[{"denom":%q,"amount":"1"}]}`, peer.Hex(), aliasDenom)
			normalSendInput, err := sendmanagerprecompile.ABI.Pack(sendmanagerprecompile.SendMethod, normalSendJSON)
			require.NoError(t, err)
			normalRes := deliverBlock(t, bbApp, bbApp.LastBlockHeight()+1, from, signAndDeliver(sendAddr, normalSendInput, 1_500_000))
			normalResp := extractEthereumTxResponse(t, normalRes[0])
			require.Empty(t, normalResp.VmError, "normal non-GAMM transfer with EVMQueryChallenge(%s) must succeed: %s", kind, normalResp.VmError)
			require.Equal(t, sdkmath.NewUint(1), tokenBalanceOf(t, bbApp, bbApp.NewContext(true), collID, peer))

			// Snapshot pool & LP state before mid-settlement GAMM operations.
			beforeCtx := bbApp.NewContext(true)
			poolBefore, err := bbApp.GammKeeper.GetPoolAndPoke(beforeCtx, poolID)
			require.NoError(t, err)
			liqBefore := poolBefore.GetTotalPoolLiquidity(beforeCtx)
			sharesBefore := bbApp.BankKeeper.GetBalance(beforeCtx, fromAcc, shareDenom).Amount
			tokensBefore := tokenBalanceOf(t, bbApp, beforeCtx, collID, from)
			nextPoolIDBefore := bbApp.PoolManagerKeeper.GetNextPoolId(beforeCtx)

			const expectedInvariantRevert = "post-transfer invariant 0 failed: EVM execution error: execution reverted"

			// 3. Mid-settlement 0x1002.swapExactAmountIn must reject the nested 0x1002 query deterministically.
			swapJSON := fmt.Sprintf(
				`{"routes":[{"pool_id":%d,"token_out_denom":%q}],"token_in":{"denom":%q,"amount":"500000"},"token_out_min_amount":"1"}`,
				poolID, aliasDenom, appparams.BaseCoinUnit,
			)
			swapInput, err := gammprecompile.ABI.Pack(gammprecompile.SwapExactAmountInMethod, swapJSON)
			require.NoError(t, err)
			swapRes := deliverBlock(t, bbApp, bbApp.LastBlockHeight()+1, from, signAndDeliver(gammAddr, swapInput, 2_000_000))
			swapResp := extractEthereumTxResponse(t, swapRes[0])
			require.NotEmpty(t, swapResp.VmError, "swapExactAmountIn triggering mid-settlement 0x1002 %s must revert", kind)
			swapReason, err := abi.UnpackRevert(swapResp.Ret)
			require.NoError(t, err)
			require.Contains(t, swapReason, expectedInvariantRevert)

			// 4. Mid-settlement 0x1002.joinPool must reject the nested 0x1002 query deterministically.
			joinShares := gammtypes.InitPoolSharesSupply.QuoRaw(10)
			joinJSON := fmt.Sprintf(
				`{"pool_id":%d,"share_out_amount":%q,"token_in_maxs":[{"denom":%q,"amount":"200"},{"denom":%q,"amount":"2000000"}]}`,
				poolID, joinShares.String(), aliasDenom, appparams.BaseCoinUnit,
			)
			joinInput, err := gammprecompile.ABI.Pack(gammprecompile.JoinPoolMethod, joinJSON)
			require.NoError(t, err)
			joinRes := deliverBlock(t, bbApp, bbApp.LastBlockHeight()+1, from, signAndDeliver(gammAddr, joinInput, 2_000_000))
			joinResp := extractEthereumTxResponse(t, joinRes[0])
			require.NotEmpty(t, joinResp.VmError, "joinPool triggering mid-settlement 0x1002 %s must revert", kind)
			joinReason, err := abi.UnpackRevert(joinResp.Ret)
			require.NoError(t, err)
			require.Contains(t, joinReason, expectedInvariantRevert)

			// 5. Mid-settlement 0x1002.exitPool must reject the nested 0x1002 query deterministically.
			exitShares := gammtypes.InitPoolSharesSupply.QuoRaw(10)
			exitJSON := fmt.Sprintf(
				`{"pool_id":%d,"share_in_amount":%q,"token_out_mins":[]}`,
				poolID, exitShares.String(),
			)
			exitInput, err := gammprecompile.ABI.Pack(gammprecompile.ExitPoolMethod, exitJSON)
			require.NoError(t, err)
			exitRes := deliverBlock(t, bbApp, bbApp.LastBlockHeight()+1, from, signAndDeliver(gammAddr, exitInput, 2_000_000))
			exitResp := extractEthereumTxResponse(t, exitRes[0])
			require.NotEmpty(t, exitResp.VmError, "exitPool triggering mid-settlement 0x1002 %s must revert", kind)
			exitReason, err := abi.UnpackRevert(exitResp.Ret)
			require.NoError(t, err)
			require.Contains(t, exitReason, expectedInvariantRevert)

			// 6. Mid-settlement 0x1002.createPool must also reject the nested 0x1002 query deterministically.
			createPoolJSON := fmt.Sprintf(
				`{"pool_params":{"swap_fee":"0","exit_fee":"0"},"pool_assets":[{"weight":"1","token":{"denom":%q,"amount":"100"}},{"weight":"1","token":{"denom":%q,"amount":"1000000"}}]}`,
				aliasDenom, appparams.BaseCoinUnit,
			)
			createPoolInput, err := gammprecompile.ABI.Pack(gammprecompile.CreatePoolMethod, createPoolJSON)
			require.NoError(t, err)
			createRes := deliverBlock(t, bbApp, bbApp.LastBlockHeight()+1, from, signAndDeliver(gammAddr, createPoolInput, 2_000_000))
			createRespEvm := extractEthereumTxResponse(t, createRes[0])
			require.NotEmpty(t, createRespEvm.VmError, "createPool triggering mid-settlement 0x1002 %s must revert", kind)
			createReason, err := abi.UnpackRevert(createRespEvm.Ret)
			require.NoError(t, err)
			require.Contains(t, createReason, expectedInvariantRevert)

			// Verify pool liquidity, LP shares, pool count, and caller balances are completely unchanged.
			afterCtx := bbApp.NewContext(true)
			poolAfter, err := bbApp.GammKeeper.GetPoolAndPoke(afterCtx, poolID)
			require.NoError(t, err)
			require.Equal(t, liqBefore.String(), poolAfter.GetTotalPoolLiquidity(afterCtx).String())
			require.Equal(t, sharesBefore.String(), bbApp.BankKeeper.GetBalance(afterCtx, fromAcc, shareDenom).Amount.String())
			require.Equal(t, tokensBefore, tokenBalanceOf(t, bbApp, afterCtx, collID, from))
			require.Equal(t, nextPoolIDBefore, bbApp.PoolManagerKeeper.GetNextPoolId(afterCtx))

			// 7. Verify the exact deterministic guard message directly on the 0x1002 precompile
			// when ctx carries the settlement marker, and verify the unmarked ctx succeeds.
			gammPrecompile := gammprecompile.NewPrecompile(bbApp.GammKeeper, bbApp.PreciseBankKeeper)
			contract := vm.NewContract(from, gammAddr, uint256.NewInt(0), 500_000, nil)
			contract.Input = queryCalldata
			_, markedErr := gammPrecompile.Execute(gammtypes.WithPoolSettlementInProgress(afterCtx), contract, true)
			require.Error(t, markedErr)
			require.Contains(t, markedErr.Error(), expectedGuardMsg)
			unmarkedOut, unmarkedErr := gammPrecompile.Execute(afterCtx, contract, true)
			require.NoError(t, unmarkedErr)
			require.NotEmpty(t, unmarkedOut)

			// 8. Disabling the forwarder (slot 0 = 0) lets the exact same swapExactAmountIn
			// and joinPool succeed cleanly, confirming the reverts above came strictly from
			// the mid-settlement 0x1002 query guard.
			disablePayload := ethcommon.BigToHash(big.NewInt(0)).Bytes()
			disableRes := deliverBlock(t, bbApp, bbApp.LastBlockHeight()+1, from, signAndDeliver(forwarder, disablePayload, 200_000))
			require.Empty(t, extractEthereumTxResponse(t, disableRes[0]).VmError)

			swapOkRes := deliverBlock(t, bbApp, bbApp.LastBlockHeight()+1, from, signAndDeliver(gammAddr, swapInput, 2_000_000))
			require.Empty(t, extractEthereumTxResponse(t, swapOkRes[0]).VmError, "swapExactAmountIn must succeed once mid-settlement 0x1002 query is disabled")

			assertEVMParityAndBankConservation(t, bbApp, bbApp.NewContext(true), from, peer)
		})
	}
}
