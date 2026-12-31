package app

import (
	"fmt"
	"math"
	"math/big"
	"testing"

	sdkmath "cosmossdk.io/math"
	abci "github.com/cometbft/cometbft/abci/types"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/ethereum/go-ethereum/accounts/abi"
	ethcommon "github.com/ethereum/go-ethereum/common"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	"github.com/bitbadges/bitbadgeschain/x/gamm/poolmodels/balancer"
	gammprecompile "github.com/bitbadges/bitbadgeschain/x/gamm/precompile"
	gammtypes "github.com/bitbadges/bitbadgeschain/x/gamm/types"
	sendmanagerprecompile "github.com/bitbadges/bitbadgeschain/x/sendmanager/precompile"
	tokenizationkeeper "github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	tokenizationtypes "github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

// TestPrecompileTokenizationGuardrails verifies end-to-end through signed EVM transactions
// that BankKeeper.AppendSendRestriction(app.GammKeeper.SendRestrictionFn) and GAMM guardrails
// fire on EVM precompile paths (0x1003 SendManager and 0x1002 GAMM) as well as PreciseBankKeeper.
func TestPrecompileTokenizationGuardrails(t *testing.T) {
	app := Setup(false)
	ctx := app.NewContext(false)
	require.NoError(t, app.EnableAllPrecompiles(ctx))

	key, from := newFundedEVMAccount(t, app, ctx)
	to := newEVMAddress(t)
	fromAcc := sdk.AccAddress(from.Bytes())
	toAcc := sdk.AccAddress(to.Bytes())

	// Create collection with an alias path (badgeslp:1:evmtest) and wrapper path (badges:1:evmwrap)
	fullRange := []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
	oneRange := []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}
	wrapperAddr := tokenizationkeeper.MustGenerateWrapperPathAddress("evmwrap")

	tokMsgServer := tokenizationkeeper.NewMsgServerImpl(app.TokenizationKeeper)
	resp, err := tokMsgServer.UniversalUpdateCollection(sdk.WrapSDKContext(ctx), &tokenizationtypes.MsgUniversalUpdateCollection{
		Creator:             fromAcc.String(),
		CollectionId:        sdkmath.NewUint(0),
		UpdateValidTokenIds: true,
		ValidTokenIds:       oneRange,
		UpdateManager:       true,
		Manager:             fromAcc.String(),
		DefaultBalances: &tokenizationtypes.UserBalanceStore{
			Balances:                                  []*tokenizationtypes.Balance{},
			AutoApproveSelfInitiatedOutgoingTransfers: true,
			AutoApproveSelfInitiatedIncomingTransfers: true,
			UserPermissions:                           &tokenizationtypes.UserPermissions{},
		},
		UpdateCollectionApprovals: true,
		CollectionApprovals: []*tokenizationtypes.CollectionApproval{
			{
				ApprovalId:        "mint",
				FromListId:        "Mint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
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
			{
				ApprovalId:        "wrap",
				FromListId:        "AllWithoutMint",
				ToListId:          wrapperAddr,
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRange,
				TokenIds:          oneRange,
				OwnershipTimes:    fullRange,
				ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{
					AllowSpecialWrapping:           true,
					MustPrioritize:                 true,
					OverridesFromOutgoingApprovals: true,
					OverridesToIncomingApprovals:   true,
				},
			},
		},
		AliasPathsToAdd: []*tokenizationtypes.AliasPathAddObject{
			{
				Denom: "evmtest",
				Conversion: &tokenizationtypes.ConversionWithoutDenom{
					SideA: &tokenizationtypes.ConversionSideA{Amount: sdkmath.NewUint(1)},
					SideB: []*tokenizationtypes.Balance{{Amount: sdkmath.NewUint(1), TokenIds: oneRange, OwnershipTimes: fullRange}},
				},
				Symbol:     "EVMT",
				DenomUnits: []*tokenizationtypes.DenomUnit{{Decimals: sdkmath.NewUint(6), Symbol: "evmtest", IsDefaultDisplay: true}},
			},
		},
		CosmosCoinWrapperPathsToAdd: []*tokenizationtypes.CosmosCoinWrapperPathAddObject{
			{
				Denom: "evmwrap",
				Conversion: &tokenizationtypes.ConversionWithoutDenom{
					SideA: &tokenizationtypes.ConversionSideA{Amount: sdkmath.NewUint(1)},
					SideB: []*tokenizationtypes.Balance{{Amount: sdkmath.NewUint(1), TokenIds: oneRange, OwnershipTimes: fullRange}},
				},
				Symbol:     "EVMW",
				DenomUnits: []*tokenizationtypes.DenomUnit{{Decimals: sdkmath.NewUint(6), Symbol: "evmwrap", IsDefaultDisplay: true}},
			},
		},
	})
	require.NoError(t, err)
	colID := resp.CollectionId
	aliasDenom := tokenizationkeeper.AliasDenomPrefix + colID.String() + ":evmtest"
	wrapDenom := tokenizationkeeper.WrappedDenomPrefix + colID.String() + ":evmwrap"

	// Mint tokens & wrap 1000 into badges:<id>:evmwrap
	_, err = tokMsgServer.TransferTokens(sdk.WrapSDKContext(ctx), &tokenizationtypes.MsgTransferTokens{
		Creator:      fromAcc.String(),
		CollectionId: colID,
		Transfers: []*tokenizationtypes.Transfer{
			{
				From:        "Mint",
				ToAddresses: []string{fromAcc.String()},
				Balances:    []*tokenizationtypes.Balance{{Amount: sdkmath.NewUint(10_000), TokenIds: oneRange, OwnershipTimes: fullRange}},
			},
			{
				From:        fromAcc.String(),
				ToAddresses: []string{wrapperAddr},
				Balances:    []*tokenizationtypes.Balance{{Amount: sdkmath.NewUint(1_000), TokenIds: oneRange, OwnershipTimes: fullRange}},
				PrioritizedApprovals: []*tokenizationtypes.ApprovalIdentifierDetails{
					{ApprovalId: "wrap", ApprovalLevel: "collection", ApproverAddress: "", Version: sdkmath.NewUint(0)},
				},
			},
		},
	})
	require.NoError(t, err)

	// Create a badgeslp: pool so fromAcc holds restricted gamm/pool/1 LP shares
	poolID, err := app.PoolManagerKeeper.CreatePool(ctx, balancer.NewMsgCreateBalancerPool(
		fromAcc,
		balancer.PoolParams{SwapFee: osmomath.ZeroDec(), ExitFee: osmomath.ZeroDec()},
		[]balancer.PoolAsset{
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin(aliasDenom, 100)},
			{Weight: osmomath.NewInt(1), Token: sdk.NewInt64Coin("ubadge", 10_000_000)},
		},
	))
	require.NoError(t, err)
	shareDenom := gammtypes.GetPoolShareDenom(poolID)

	smPrecompileAddr := ethcommon.HexToAddress(sendmanagerprecompile.SendManagerPrecompileAddress)
	gammPrecompileAddr := ethcommon.HexToAddress(gammprecompile.GammPrecompileAddress)

	signAndSend := func(target ethcommon.Address, input []byte) *abci.ExecTxResult {
		nonce := nonceOf(t, app, from)
		tx, signErr := ethtypes.SignTx(
			ethtypes.NewTransaction(nonce, target, big.NewInt(0), maxTestGasLimit, testGasPrice, input),
			ethtypes.NewEIP155Signer(evmChainID(t)),
			key,
		)
		require.NoError(t, signErr)
		results := deliverBlock(t, app, app.LastBlockHeight()+1, from, tx)
		require.Len(t, results, 1)
		return results[0]
	}

	// 1. EVM 0x1003 SendManager precompile: transferring restricted LP shares MUST revert (balance unchanged)!
	lpSendJSON := fmt.Sprintf(`{"to_address":%q,"amount":[{"denom":%q,"amount":"%s"}]}`, to.Hex(), shareDenom, gammtypes.OneShare.String())
	lpSendInput, err := sendmanagerprecompile.ABI.Pack(sendmanagerprecompile.SendMethod, lpSendJSON)
	require.NoError(t, err)
	lpSendRes := signAndSend(smPrecompileAddr, lpSendInput)
	lpSendEvmResp := extractEthereumTxResponse(t, lpSendRes)
	require.NotEmpty(t, lpSendEvmResp.VmError, "0x1003 SendManager precompile must revert on restricted LP shares")

	checkCtx := app.NewContext(true)
	require.True(t, app.BankKeeper.GetBalance(checkCtx, toAcc, shareDenom).IsZero(),
		"0x1003 SendManager precompile must not transfer restricted gamm/pool/ LP shares")

	// 2. EVM 0x1002 GAMM precompile: dust-rounding exitPool MUST revert via the dust-truncation guardrail!
	dustShares := gammtypes.InitPoolSharesSupply.QuoRaw(200) // 0.5% of 100 alias tokens -> floor(0.5) = 0
	dustExitJSON := fmt.Sprintf(`{"pool_id":%d,"share_in_amount":"%s","token_out_mins":[]}`, poolID, dustShares.String())
	dustExitInput, err := gammprecompile.ABI.Pack(gammprecompile.ExitPoolMethod, dustExitJSON)
	require.NoError(t, err)
	sharesBefore := app.BankKeeper.GetBalance(checkCtx, fromAcc, shareDenom).Amount
	dustExitRes := signAndSend(gammPrecompileAddr, dustExitInput)
	dustExitEvmResp := extractEthereumTxResponse(t, dustExitRes)
	require.NotEmpty(t, dustExitEvmResp.VmError, "0x1002 GAMM precompile must revert on dust-rounding exitPool")
	revertReason, unpackErr := abi.UnpackRevert(dustExitEvmResp.Ret)
	require.NoError(t, unpackErr, "dust-rounding exitPool revert payload must decode as Error(string)")
	require.Contains(t, revertReason, "truncated tokenization asset",
		"revert reason must come from the dust-truncation guardrail, not JSON decoding")

	checkCtx = app.NewContext(true)
	require.Equal(t, sharesBefore.String(), app.BankKeeper.GetBalance(checkCtx, fromAcc, shareDenom).Amount.String(),
		"0x1002 GAMM precompile must reject dust-rounding exitPool that truncates badgeslp to 0")

	// 3. EVM 0x1003 SendManager precompile: badges:<id>:evmwrap works while active...
	wrapSendJSON := fmt.Sprintf(`{"to_address":%q,"amount":[{"denom":%q,"amount":"10"}]}`, to.Hex(), wrapDenom)
	wrapSendInput, err := sendmanagerprecompile.ABI.Pack(sendmanagerprecompile.SendMethod, wrapSendJSON)
	require.NoError(t, err)
	wrapActiveRes := signAndSend(smPrecompileAddr, wrapSendInput)
	wrapActiveEvmResp := extractEthereumTxResponse(t, wrapActiveRes)
	require.Empty(t, wrapActiveEvmResp.VmError, "active wrapped coin send should succeed")

	checkCtx = app.NewContext(true)
	require.Equal(t, sdkmath.NewInt(10), app.BankKeeper.GetBalance(checkCtx, toAcc, wrapDenom).Amount,
		"0x1003 SendManager precompile should transfer active wrapped badges: coins")

	// ...and is FROZEN once archived!
	writeCtx := app.NewUncachedContext(false, cmtproto.Header{Height: app.LastBlockHeight()})
	_, err = tokMsgServer.SetIsArchived(sdk.WrapSDKContext(writeCtx), &tokenizationtypes.MsgSetIsArchived{
		Creator:      fromAcc.String(),
		CollectionId: colID,
		IsArchived:   true,
	})
	require.NoError(t, err)

	wrapArchivedRes := signAndSend(smPrecompileAddr, wrapSendInput)
	wrapArchivedEvmResp := extractEthereumTxResponse(t, wrapArchivedRes)
	require.NotEmpty(t, wrapArchivedEvmResp.VmError, "archived wrapped coin send must revert")
	checkCtx = app.NewContext(true)
	require.Equal(t, sdkmath.NewInt(10), app.BankKeeper.GetBalance(checkCtx, toAcc, wrapDenom).Amount,
		"0x1003 SendManager precompile must reject archived wrapped badges: coins via SendRestrictionFn")
}
