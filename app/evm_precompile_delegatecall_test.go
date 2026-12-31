package app

import (
	"fmt"
	"math"
	"math/big"
	"strings"
	"testing"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/ethereum/go-ethereum/accounts/abi"
	ethcommon "github.com/ethereum/go-ethereum/common"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	ethcrypto "github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	appparams "github.com/bitbadges/bitbadgeschain/app/params"
	gammprecompile "github.com/bitbadges/bitbadgeschain/x/gamm/precompile"
	sendmanagerprecompile "github.com/bitbadges/bitbadgeschain/x/sendmanager/precompile"
	tokenizationkeeper "github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	tokenizationprecompile "github.com/bitbadges/bitbadgeschain/x/tokenization/precompile"
	tokenizationtypes "github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

type executeMultipleMessageTuple struct {
	MessageType string `abi:"messageType"`
	MsgJson     string `abi:"msgJson"`
}

func tokenBalanceOf(t *testing.T, bbApp *App, ctx sdk.Context, collID sdkmath.Uint, addr ethcommon.Address) sdkmath.Uint {
	t.Helper()
	coll, found := bbApp.TokenizationKeeper.GetCollectionFromStore(ctx, collID)
	require.True(t, found)
	store, _, err := bbApp.TokenizationKeeper.GetBalanceOrApplyDefaultReadOnly(ctx, coll, sdk.AccAddress(addr.Bytes()).String())
	require.NoError(t, err)
	total := sdkmath.ZeroUint()
	for _, b := range store.Balances {
		total = total.Add(b.Amount)
	}
	return total
}

// TestEVMPrecompileDelegateCallAndCallCodeNoStateMutation deploys real EVM
// proxy contracts executing DELEGATECALL (0xF4) and CALLCODE (0xF2) against
// 0x1001 (single transaction and executeMultiple), 0x1002 (swapExactAmountIn),
// and 0x1003 (send) using fully funded accounts and valid transaction payloads.
// Every delegated or callcode state-changing call must revert with zero state
// mutation and zero caller attribution mismatch.
func TestEVMPrecompileDelegateCallAndCallCodeNoStateMutation(t *testing.T) {
	require.NoError(t, tokenizationprecompile.GetABILoadError())
	require.NoError(t, gammprecompile.GetABILoadError())
	require.NoError(t, sendmanagerprecompile.GetABILoadError())

	modes := []struct {
		name        string
		useCallCode bool
	}{
		{name: "delegatecall_0xF4", useCallCode: false},
		{name: "callcode_0xF2", useCallCode: true},
	}

	for _, mode := range modes {
		t.Run(mode.name, func(t *testing.T) {
			bbApp := Setup(false)
			ctx := bbApp.NewContext(false)
			require.NoError(t, bbApp.EnableAllPrecompiles(ctx))

			callerKey, caller := newFundedEVMAccount(t, bbApp, ctx)
			lpCreator := newEVMAddress(t)
			recipient := newEVMAddress(t)

			tokAddr := ethcommon.HexToAddress(tokenizationprecompile.TokenizationPrecompileAddress)
			gammAddr := ethcommon.HexToAddress(gammprecompile.GammPrecompileAddress)
			sendAddr := ethcommon.HexToAddress(sendmanagerprecompile.SendManagerPrecompileAddress)

			// Pre-compute deterministic proxy addresses for nonces 0, 1, 2 so we can
			// fund proxies and mint tokens before block 1.
			predTokProxy := ethcrypto.CreateAddress(caller, 0)
			predGammProxy := ethcrypto.CreateAddress(caller, 1)
			predSendProxy := ethcrypto.CreateAddress(caller, 2)

			const proxyInitialUbadge = int64(2_000_000)
			fundAccountUbadge(t, bbApp, ctx, predTokProxy, proxyInitialUbadge)
			fundAccountUbadge(t, bbApp, ctx, predGammProxy, proxyInitialUbadge)
			fundAccountUbadge(t, bbApp, ctx, predSendProxy, proxyInitialUbadge)

			// Create a live ubadge/uatom pool so 0x1002 swapExactAmountIn payloads are valid.
			poolID := createUbadgeUatomPool(t, bbApp, ctx, lpCreator)

			// Create a live collection managed by caller, with tokens minted to both caller and tokProxy.
			fullRange := []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
			oneRange := []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}
			callerBech32 := sdk.AccAddress(caller.Bytes()).String()
			predTokProxyBech32 := sdk.AccAddress(predTokProxy.Bytes()).String()
			recipientBech32 := sdk.AccAddress(recipient.Bytes()).String()

			tokSrv := tokenizationkeeper.NewMsgServerImpl(bbApp.TokenizationKeeper)
			createResp, err := tokSrv.UniversalUpdateCollection(sdk.WrapSDKContext(ctx), &tokenizationtypes.MsgUniversalUpdateCollection{
				Creator:             callerBech32,
				CollectionId:        sdkmath.ZeroUint(),
				UpdateValidTokenIds: true,
				ValidTokenIds:       oneRange,
				UpdateManager:       true,
				Manager:             callerBech32,
				UpdateCollectionPermissions: true,
				CollectionPermissions:       &tokenizationtypes.CollectionPermissions{},
				UpdateCustomData:            true,
				CustomData:                  "untouched-initial-data",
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
						ApprovalId:        "mint-all",
						FromListId:        tokenizationtypes.MintAddress,
						ToListId:          "AllWithoutMint",
						InitiatedByListId: callerBech32,
						TransferTimes:     fullRange,
						TokenIds:          oneRange,
						OwnershipTimes:    fullRange,
						ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{
							OverridesFromOutgoingApprovals: true,
							OverridesToIncomingApprovals:   true,
						},
					},
					{
						ApprovalId:        "user-transfers",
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
			})
			require.NoError(t, err)
			collID := createResp.CollectionId

			const initialTokenAmt = uint64(500)
			_, err = tokSrv.TransferTokens(sdk.WrapSDKContext(ctx), &tokenizationtypes.MsgTransferTokens{
				Creator:      callerBech32,
				CollectionId: collID,
				Transfers: []*tokenizationtypes.Transfer{
					{
						From:        tokenizationtypes.MintAddress,
						ToAddresses: []string{callerBech32, predTokProxyBech32},
						Balances: []*tokenizationtypes.Balance{
							{Amount: sdkmath.NewUint(initialTokenAmt), TokenIds: oneRange, OwnershipTimes: fullRange},
						},
					},
				},
			})
			require.NoError(t, err)

			// Deploy the three proxy contracts in blocks 1, 2, 3.
			tokProxy := deployContractViaBlock(t, bbApp, callerKey, caller, bbApp.LastBlockHeight()+1, buildPrecompileProxyInitCode(tokAddr, mode.useCallCode))
			require.Equal(t, predTokProxy, tokProxy)
			gammProxy := deployContractViaBlock(t, bbApp, callerKey, caller, bbApp.LastBlockHeight()+1, buildPrecompileProxyInitCode(gammAddr, mode.useCallCode))
			require.Equal(t, predGammProxy, gammProxy)
			sendProxy := deployContractViaBlock(t, bbApp, callerKey, caller, bbApp.LastBlockHeight()+1, buildPrecompileProxyInitCode(sendAddr, mode.useCallCode))
			require.Equal(t, predSendProxy, sendProxy)

			callProxyAndExpectRevert := func(proxy ethcommon.Address, input []byte, desc string) {
				t.Helper()
				tx, signErr := ethtypes.SignTx(
					ethtypes.NewTransaction(nonceOf(t, bbApp, caller), proxy, big.NewInt(0), 1_000_000, testGasPrice, input),
					ethtypes.NewEIP155Signer(evmChainID(t)),
					callerKey,
				)
				require.NoError(t, signErr)
				res := deliverBlock(t, bbApp, bbApp.LastBlockHeight()+1, caller, tx)
				evmResp := extractEthereumTxResponse(t, res[0])
				require.NotEmpty(t, evmResp.VmError, "%s must revert", desc)
				if len(evmResp.Ret) > 0 {
					reason, unpackErr := abi.UnpackRevert(evmResp.Ret)
					require.NoError(t, unpackErr, "%s revert payload must decode as Error(string)", desc)
					require.True(t,
						strings.Contains(reason, "delegated or callcode") || strings.Contains(reason, "write protection"),
						"%s revert reason must come from delegatecall/callcode or write-protection guard, got: %s", desc, reason,
					)
				}
			}

			// 1. 0x1001 single tx: valid transferTokens (caller -> recipient) & setCustomData (as collection manager).
			transferFromCallerJSON := fmt.Sprintf(
				`{"collectionId":%q,"transfers":[{"from":%q,"toAddresses":[%q],"balances":[{"amount":"50","tokenIds":[{"start":"1","end":"1"}],"ownershipTimes":[{"start":"1","end":"%d"}]}]}]}`,
				collID.String(), callerBech32, recipientBech32, uint64(math.MaxUint64),
			)
			transferFromCallerInput, err := tokenizationprecompile.ABI.Pack(tokenizationprecompile.TransferTokensMethod, transferFromCallerJSON)
			require.NoError(t, err)
			callProxyAndExpectRevert(tokProxy, transferFromCallerInput, "0x1001 transferTokens(caller->recipient)")

			transferFromProxyJSON := fmt.Sprintf(
				`{"collectionId":%q,"transfers":[{"from":%q,"toAddresses":[%q],"balances":[{"amount":"50","tokenIds":[{"start":"1","end":"1"}],"ownershipTimes":[{"start":"1","end":"%d"}]}]}]}`,
				collID.String(), predTokProxyBech32, recipientBech32, uint64(math.MaxUint64),
			)
			transferFromProxyInput, err := tokenizationprecompile.ABI.Pack(tokenizationprecompile.TransferTokensMethod, transferFromProxyJSON)
			require.NoError(t, err)
			callProxyAndExpectRevert(tokProxy, transferFromProxyInput, "0x1001 transferTokens(proxy->recipient)")

			setCustomDataJSON := fmt.Sprintf(`{"collectionId":%q,"customData":"mutated-via-proxy"}`, collID.String())
			setCustomDataInput, err := tokenizationprecompile.ABI.Pack(tokenizationprecompile.SetCustomDataMethod, setCustomDataJSON)
			require.NoError(t, err)
			callProxyAndExpectRevert(tokProxy, setCustomDataInput, "0x1001 setCustomData")

			// 2. 0x1001 executeMultiple batch combining valid setCustomData + transferTokens.
			batchInput, err := tokenizationprecompile.ABI.Pack(
				tokenizationprecompile.ExecuteMultipleMethod,
				[]executeMultipleMessageTuple{
					{MessageType: tokenizationprecompile.SetCustomDataMethod, MsgJson: setCustomDataJSON},
					{MessageType: tokenizationprecompile.TransferTokensMethod, MsgJson: transferFromCallerJSON},
				},
			)
			require.NoError(t, err)
			callProxyAndExpectRevert(tokProxy, batchInput, "0x1001 executeMultiple")

			// Assert zero x/tokenization mutation.
			checkCtx := bbApp.NewContext(true)
			collAfter, found := bbApp.TokenizationKeeper.GetCollectionFromStore(checkCtx, collID)
			require.True(t, found)
			require.Equal(t, "untouched-initial-data", collAfter.CustomData, "collection customData must remain unchanged")
			require.Equal(t, sdkmath.NewUint(initialTokenAmt), tokenBalanceOf(t, bbApp, checkCtx, collID, caller))
			require.Equal(t, sdkmath.NewUint(initialTokenAmt), tokenBalanceOf(t, bbApp, checkCtx, collID, tokProxy))
			require.True(t, tokenBalanceOf(t, bbApp, checkCtx, collID, recipient).IsZero(), "recipient must hold 0 tokens")

			// 3. 0x1002 swapExactAmountIn with valid pool and funded caller + proxy.
			poolBefore, err := bbApp.GammKeeper.GetPoolAndPoke(checkCtx, poolID)
			require.NoError(t, err)
			poolLiqBefore := poolBefore.GetTotalPoolLiquidity(checkCtx)

			swapJSON := fmt.Sprintf(
				`{"routes":[{"pool_id":%d,"token_out_denom":"uatom"}],"token_in":{"denom":%q,"amount":"250000"},"token_out_min_amount":"1"}`,
				poolID, appparams.BaseCoinUnit,
			)
			swapInput, err := gammprecompile.ABI.Pack(gammprecompile.SwapExactAmountInMethod, swapJSON)
			require.NoError(t, err)
			callProxyAndExpectRevert(gammProxy, swapInput, "0x1002 swapExactAmountIn")

			checkCtx = bbApp.NewContext(true)
			poolAfter, err := bbApp.GammKeeper.GetPoolAndPoke(checkCtx, poolID)
			require.NoError(t, err)
			require.Equal(t, poolLiqBefore.String(), poolAfter.GetTotalPoolLiquidity(checkCtx).String(), "pool liquidity must remain unchanged")
			require.True(t, bbApp.BankKeeper.GetBalance(checkCtx, sdk.AccAddress(caller.Bytes()), "uatom").IsZero(), "caller must receive 0 uatom")
			require.True(t, bbApp.BankKeeper.GetBalance(checkCtx, sdk.AccAddress(gammProxy.Bytes()), "uatom").IsZero(), "gammProxy must receive 0 uatom")
			require.Equal(t, sdkmath.NewInt(proxyInitialUbadge), bbApp.BankKeeper.GetBalance(checkCtx, sdk.AccAddress(gammProxy.Bytes()), appparams.BaseCoinUnit).Amount)

			// 4. 0x1003 send with valid recipient and funded caller + proxy.
			sendJSON := fmt.Sprintf(`{"to_address":%q,"amount":[{"denom":%q,"amount":"1000"}]}`, recipient.Hex(), appparams.BaseCoinUnit)
			sendInput, err := sendmanagerprecompile.ABI.Pack(sendmanagerprecompile.SendMethod, sendJSON)
			require.NoError(t, err)
			callProxyAndExpectRevert(sendProxy, sendInput, "0x1003 send")

			checkCtx = bbApp.NewContext(true)
			require.True(t, bbApp.BankKeeper.GetBalance(checkCtx, sdk.AccAddress(recipient.Bytes()), appparams.BaseCoinUnit).IsZero(), "recipient must receive 0 ubadge")
			require.Equal(t, sdkmath.NewInt(proxyInitialUbadge), bbApp.BankKeeper.GetBalance(checkCtx, sdk.AccAddress(sendProxy.Bytes()), appparams.BaseCoinUnit).Amount)

			// 5. Read-only queries through 0x1001 and 0x1002 proxies continue to succeed.
			numPoolsInput, err := gammprecompile.ABI.Pack(gammprecompile.GetNumPoolsMethod, `{}`)
			require.NoError(t, err)
			qTx, err := ethtypes.SignTx(
				ethtypes.NewTransaction(nonceOf(t, bbApp, caller), gammProxy, big.NewInt(0), 500_000, testGasPrice, numPoolsInput),
				ethtypes.NewEIP155Signer(evmChainID(t)),
				callerKey,
			)
			require.NoError(t, err)
			qRes := deliverBlock(t, bbApp, bbApp.LastBlockHeight()+1, caller, qTx)
			qResp := extractEthereumTxResponse(t, qRes[0])
			require.Empty(t, qResp.VmError, "read-only 0x1002 query via proxy must succeed")

			checkCtx = bbApp.NewContext(true)
			assertEVMParityAndBankConservation(t, bbApp, checkCtx, caller, tokProxy, gammProxy, sendProxy, recipient, lpCreator)
		})
	}
}
