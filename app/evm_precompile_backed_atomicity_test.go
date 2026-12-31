package app

import (
	"fmt"
	"math"
	"math/big"
	"testing"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/ethereum/go-ethereum/accounts/abi"
	ethcommon "github.com/ethereum/go-ethereum/common"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	ethcrypto "github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	appparams "github.com/bitbadges/bitbadgeschain/app/params"
	sendmanagerprecompile "github.com/bitbadges/bitbadgeschain/x/sendmanager/precompile"
	tokenizationkeeper "github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	tokenizationprecompile "github.com/bitbadges/bitbadgeschain/x/tokenization/precompile"
	tokenizationtypes "github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

func createUbadgeBackedCollection(t *testing.T, bbApp *App, ctx sdk.Context, creator ethcommon.Address, ubadgePerToken uint64) (*tokenizationtypes.TokenCollection, sdk.AccAddress) {
	t.Helper()
	creatorBech32 := sdk.AccAddress(creator.Bytes()).String()
	fullRange := []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
	oneRange := []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}

	tokSrv := tokenizationkeeper.NewMsgServerImpl(bbApp.TokenizationKeeper)
	resp, err := tokSrv.UniversalUpdateCollection(sdk.WrapSDKContext(ctx), &tokenizationtypes.MsgUniversalUpdateCollection{
		Creator:             creatorBech32,
		CollectionId:        sdkmath.ZeroUint(),
		UpdateValidTokenIds: true,
		ValidTokenIds:       oneRange,
		UpdateManager:       true,
		Manager:             creatorBech32,
		UpdateCollectionPermissions: true,
		CollectionPermissions:       &tokenizationtypes.CollectionPermissions{},
		DefaultBalances: &tokenizationtypes.UserBalanceStore{
			Balances:                                  []*tokenizationtypes.Balance{},
			AutoApproveSelfInitiatedOutgoingTransfers: true,
			AutoApproveSelfInitiatedIncomingTransfers: true,
			AutoApproveAllIncomingTransfers:           true,
			UserPermissions:                           &tokenizationtypes.UserPermissions{},
		},
		Invariants: &tokenizationtypes.InvariantsAddObject{
			CosmosCoinBackedPath: &tokenizationtypes.CosmosCoinBackedPathAddObject{
				Conversion: &tokenizationtypes.Conversion{
					SideA: &tokenizationtypes.ConversionSideAWithDenom{
						Amount: sdkmath.NewUint(ubadgePerToken),
						Denom:  appparams.BaseCoinUnit,
					},
					SideB: []*tokenizationtypes.Balance{
						{
							Amount:         sdkmath.NewUint(1),
							TokenIds:       oneRange,
							OwnershipTimes: fullRange,
						},
					},
				},
			},
		},
	})
	require.NoError(t, err)

	coll, found := bbApp.TokenizationKeeper.GetCollectionFromStore(ctx, resp.CollectionId)
	require.True(t, found)
	require.NotNil(t, coll.Invariants)
	require.NotNil(t, coll.Invariants.CosmosCoinBackedPath)

	backingAddr := coll.Invariants.CosmosCoinBackedPath.Address
	escrowAcc, err := sdk.AccAddressFromBech32(backingAddr)
	require.NoError(t, err)
	require.Len(t, escrowAcc, 32, "CosmosCoinBackedPath escrow must be a 32-byte derived address")

	// Attach unback (from escrow -> user) and back (from user -> escrow) approvals.
	_, err = tokSrv.UniversalUpdateCollection(sdk.WrapSDKContext(ctx), &tokenizationtypes.MsgUniversalUpdateCollection{
		Creator:                   creatorBech32,
		CollectionId:              coll.CollectionId,
		UpdateCollectionApprovals: true,
		CollectionApprovals: []*tokenizationtypes.CollectionApproval{
			{
				ApprovalId:        "backed-unback",
				FromListId:        backingAddr,
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRange,
				TokenIds:          oneRange,
				OwnershipTimes:    fullRange,
				ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{
					AllowBackedMinting: true,
					MustPrioritize:     true,
				},
			},
			{
				ApprovalId:        "backed-back",
				FromListId:        "AllWithoutMint",
				ToListId:          backingAddr,
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRange,
				TokenIds:          oneRange,
				OwnershipTimes:    fullRange,
				ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{
					AllowBackedMinting: true,
					MustPrioritize:     true,
				},
			},
		},
	})
	require.NoError(t, err)

	coll, found = bbApp.TokenizationKeeper.GetCollectionFromStore(ctx, resp.CollectionId)
	require.True(t, found)
	return coll, escrowAcc
}

func packBackedTransferInput(t *testing.T, collID sdkmath.Uint, fromBech32, toBech32 string, amount uint64, approvalID string) []byte {
	t.Helper()
	msgJSON := fmt.Sprintf(
		`{"collectionId":%q,"transfers":[{"from":%q,"toAddresses":[%q],"balances":[{"amount":"%d","tokenIds":[{"start":"1","end":"1"}],"ownershipTimes":[{"start":"1","end":"%d"}]}],"prioritizedApprovals":[{"approvalId":%q,"approvalLevel":"collection","approverAddress":"","version":"0"}]}]}`,
		collID.String(), fromBech32, toBech32, amount, uint64(math.MaxUint64), approvalID,
	)
	input, err := tokenizationprecompile.ABI.Pack(tokenizationprecompile.TransferTokensMethod, msgJSON)
	require.NoError(t, err)
	return input
}

// TestEVMPrecompileBackedPathAndAliasMultiCoinAtomicity verifies end-to-end
// through FinalizeBlock + Commit that:
//  1. 0x1001.transferTokens on a ubadge-backed CosmosCoinBackedPath (32-byte
//     derived escrow) preserves x/evmbank fractional abadge balances and full
//     supply conservation across commit, outer EVM revert, and try/catch inner
//     revert.
//  2. 0x1003.send with badgeslp: alias denoms and multi-coin payloads preserves
//     atomicity and x/evmbank conservation across commit, multi-coin partial
//     failure, outer EVM revert, and try/catch inner revert.
func TestEVMPrecompileBackedPathAndAliasMultiCoinAtomicity(t *testing.T) {
	t.Run("tokenization_cosmos_coin_backed_path_ubadge_commit_outer_revert_and_try_catch", func(t *testing.T) {
		bbApp := Setup(false)
		ctx := bbApp.NewContext(false)
		require.NoError(t, bbApp.EnableAllPrecompiles(ctx))

		key, eoa := newFundedEVMAccount(t, bbApp, ctx)
		tokAddr := ethcommon.HexToAddress(tokenizationprecompile.TokenizationPrecompileAddress)

		const ubadgePerToken = uint64(100)
		coll, escrowAcc := createUbadgeBackedCollection(t, bbApp, ctx, eoa, ubadgePerToken)
		backingAddr := coll.Invariants.CosmosCoinBackedPath.Address
		eoaAcc := sdk.AccAddress(eoa.Bytes())
		eoaBech32 := eoaAcc.String()

		// Pre-compute deterministic contract addresses for nonces 2 (reverter) and 3 (orchestrator)
		// after 2 direct EOA commit txs (nonces 0 and 1).
		predReverter := ethcrypto.CreateAddress(eoa, 2)
		predOrch := ethcrypto.CreateAddress(eoa, 3)

		const (
			eoaFrac      = int64(234_567_891)
			reverterFrac = int64(444_555_666)
			orchFrac     = int64(888_777_666)
		)
		fundAccountFractionalAbadge(t, bbApp, ctx, eoa, eoaFrac)
		fundAccountUbadge(t, bbApp, ctx, predReverter, 5_000)
		fundAccountFractionalAbadge(t, bbApp, ctx, predReverter, reverterFrac)
		fundAccountUbadge(t, bbApp, ctx, predOrch, 5_000)
		fundAccountFractionalAbadge(t, bbApp, ctx, predOrch, orchFrac)

		// --- (a) Direct commit: unback 5 tokens (500 ubadge eoa -> 32-byte escrow) ---
		ubadgeBeforeUnback := bbApp.BankKeeper.GetBalance(ctx, eoaAcc, appparams.BaseCoinUnit).Amount
		unbackInput := packBackedTransferInput(t, coll.CollectionId, backingAddr, eoaBech32, 5, "backed-unback")
		txUnback, err := ethtypes.SignTx(
			ethtypes.NewTransaction(nonceOf(t, bbApp, eoa), tokAddr, big.NewInt(0), 1_000_000, testGasPrice, unbackInput),
			ethtypes.NewEIP155Signer(evmChainID(t)),
			key,
		)
		require.NoError(t, err)
		resUnback := deliverBlock(t, bbApp, bbApp.LastBlockHeight()+1, eoa, txUnback)
		evmRespUnback := extractEthereumTxResponse(t, resUnback[0])
		unbackRev, _ := abi.UnpackRevert(evmRespUnback.Ret)
		require.Empty(t, evmRespUnback.VmError, "0x1001 backed unback must succeed: %s (reason=%q)", evmRespUnback.VmError, unbackRev)

		checkCtx := bbApp.NewContext(true)
		feeUnits := new(big.Int).Div(new(big.Int).Mul(testGasPrice, big.NewInt(resUnback[0].GasUsed)), ubadgeToWeiFactor)
		wantUbadge := ubadgeBeforeUnback.Sub(sdkmath.NewInt(500)).Sub(sdkmath.NewIntFromBigInt(feeUnits))
		require.Equal(t, wantUbadge.String(), bbApp.BankKeeper.GetBalance(checkCtx, eoaAcc, appparams.BaseCoinUnit).Amount.String())
		require.Equal(t, sdkmath.NewInt(500).String(), bbApp.BankKeeper.GetBalance(checkCtx, escrowAcc, appparams.BaseCoinUnit).Amount.String())
		require.Equal(t, sdkmath.NewUint(5), tokenBalanceOf(t, bbApp, checkCtx, coll.CollectionId, eoa))
		require.Equal(t, sdkmath.NewInt(eoaFrac).String(), bbApp.PreciseBankKeeper.GetFractionalBalance(checkCtx, eoaAcc).String())
		assertEVMParityAndBankConservation(t, bbApp, checkCtx, eoa)

		// --- (b) Direct commit: back 3 tokens (300 ubadge 32-byte escrow -> eoa) ---
		ubadgeBeforeBack := bbApp.BankKeeper.GetBalance(checkCtx, eoaAcc, appparams.BaseCoinUnit).Amount
		backInput := packBackedTransferInput(t, coll.CollectionId, eoaBech32, backingAddr, 3, "backed-back")
		txBack, err := ethtypes.SignTx(
			ethtypes.NewTransaction(nonceOf(t, bbApp, eoa), tokAddr, big.NewInt(0), 1_000_000, testGasPrice, backInput),
			ethtypes.NewEIP155Signer(evmChainID(t)),
			key,
		)
		require.NoError(t, err)
		resBack := deliverBlock(t, bbApp, bbApp.LastBlockHeight()+1, eoa, txBack)
		evmRespBack := extractEthereumTxResponse(t, resBack[0])
		require.Empty(t, evmRespBack.VmError, "0x1001 backed back must succeed: %s", evmRespBack.VmError)

		checkCtx = bbApp.NewContext(true)
		feeUnitsBack := new(big.Int).Div(new(big.Int).Mul(testGasPrice, big.NewInt(resBack[0].GasUsed)), ubadgeToWeiFactor)
		wantUbadgeAfterBack := ubadgeBeforeBack.Add(sdkmath.NewInt(300)).Sub(sdkmath.NewIntFromBigInt(feeUnitsBack))
		require.Equal(t, wantUbadgeAfterBack.String(), bbApp.BankKeeper.GetBalance(checkCtx, eoaAcc, appparams.BaseCoinUnit).Amount.String())
		require.Equal(t, sdkmath.NewInt(200).String(), bbApp.BankKeeper.GetBalance(checkCtx, escrowAcc, appparams.BaseCoinUnit).Amount.String())
		require.Equal(t, sdkmath.NewUint(2), tokenBalanceOf(t, bbApp, checkCtx, coll.CollectionId, eoa))
		require.Equal(t, sdkmath.NewInt(eoaFrac).String(), bbApp.PreciseBankKeeper.GetFractionalBalance(checkCtx, eoaAcc).String())
		assertEVMParityAndBankConservation(t, bbApp, checkCtx, eoa)

		// --- (c) Deploy reverter (nonce 2) and orchestrator (nonce 3) so both hold pre-funded ubadge + fractional abadge ---
		reverter := deployContractViaBlock(t, bbApp, key, eoa, bbApp.LastBlockHeight()+1, buildCallThenRevertInitCode(tokAddr))
		require.Equal(t, predReverter, reverter)
		reverterAcc := sdk.AccAddress(reverter.Bytes())
		orchAcc := sdk.AccAddress(predOrch.Bytes())
		reverterUnbackInput := packBackedTransferInput(t, coll.CollectionId, backingAddr, reverterAcc.String(), 4, "backed-unback")
		orchUnbackInput := packBackedTransferInput(t, coll.CollectionId, backingAddr, orchAcc.String(), 2, "backed-unback")

		orchInitCode := buildTryCatchOrchestratorInitCode([]subcallSpec{
			{target: reverter, offset: 0, length: uint16(len(reverterUnbackInput))},
			{target: tokAddr, offset: uint16(len(reverterUnbackInput)), length: uint16(len(orchUnbackInput))},
		})
		orch := deployContractViaBlock(t, bbApp, key, eoa, bbApp.LastBlockHeight()+1, orchInitCode)
		require.Equal(t, predOrch, orch)

		// --- (d) Outer EVM revert after inner 0x1001 backed unback succeeds ---
		txOuterRev, err := ethtypes.SignTx(
			ethtypes.NewTransaction(nonceOf(t, bbApp, eoa), reverter, big.NewInt(0), 1_000_000, testGasPrice, reverterUnbackInput),
			ethtypes.NewEIP155Signer(evmChainID(t)),
			key,
		)
		require.NoError(t, err)
		resOuterRev := deliverBlock(t, bbApp, bbApp.LastBlockHeight()+1, eoa, txOuterRev)
		evmRespOuterRev := extractEthereumTxResponse(t, resOuterRev[0])
		require.NotEmpty(t, evmRespOuterRev.VmError, "outer reverter must revert")
		require.Len(t, evmRespOuterRev.Ret, 32)
		require.Equal(t, byte(1), evmRespOuterRev.Ret[31], "inner 0x1001 backed transfer must have succeeded before outer REVERT")

		checkCtx = bbApp.NewContext(true)
		require.Equal(t, sdkmath.NewInt(5_000).String(), bbApp.BankKeeper.GetBalance(checkCtx, reverterAcc, appparams.BaseCoinUnit).Amount.String())
		require.Equal(t, sdkmath.NewInt(reverterFrac).String(), bbApp.PreciseBankKeeper.GetFractionalBalance(checkCtx, reverterAcc).String())
		require.Equal(t, sdkmath.NewInt(200).String(), bbApp.BankKeeper.GetBalance(checkCtx, escrowAcc, appparams.BaseCoinUnit).Amount.String())
		require.True(t, tokenBalanceOf(t, bbApp, checkCtx, coll.CollectionId, reverter).IsZero())
		assertEVMParityAndBankConservation(t, bbApp, checkCtx, eoa, reverter, orch)

		// --- (e) try/catch inner revert + outer commit ---
		calldata := append(append([]byte{}, reverterUnbackInput...), orchUnbackInput...)
		txOrch, err := ethtypes.SignTx(
			ethtypes.NewTransaction(nonceOf(t, bbApp, eoa), orch, big.NewInt(0), 2_000_000, testGasPrice, calldata),
			ethtypes.NewEIP155Signer(evmChainID(t)),
			key,
		)
		require.NoError(t, err)
		resOrch := deliverBlock(t, bbApp, bbApp.LastBlockHeight()+1, eoa, txOrch)
		evmRespOrch := extractEthereumTxResponse(t, resOrch[0])
		require.Empty(t, evmRespOrch.VmError, "try/catch orchestrator must succeed: %s", evmRespOrch.VmError)

		checkCtx = bbApp.NewContext(true)
		require.Equal(t, ethcommon.BigToHash(big.NewInt(0)), bbApp.EVMKeeper.GetState(checkCtx, orch, ethcommon.BigToHash(big.NewInt(0))))
		require.Equal(t, ethcommon.BigToHash(big.NewInt(1)), bbApp.EVMKeeper.GetState(checkCtx, orch, ethcommon.BigToHash(big.NewInt(1))))
		require.Equal(t, ethcommon.BigToHash(big.NewInt(0xCAFE)), bbApp.EVMKeeper.GetState(checkCtx, orch, ethcommon.BigToHash(big.NewInt(0xFF))))

		// Reverter completely rolled back; orch unbacked 2 tokens (200 ubadge -> escrow) while preserving fractional abadge.
		require.Equal(t, sdkmath.NewInt(5_000).String(), bbApp.BankKeeper.GetBalance(checkCtx, reverterAcc, appparams.BaseCoinUnit).Amount.String())
		require.Equal(t, sdkmath.NewInt(reverterFrac).String(), bbApp.PreciseBankKeeper.GetFractionalBalance(checkCtx, reverterAcc).String())
		require.True(t, tokenBalanceOf(t, bbApp, checkCtx, coll.CollectionId, reverter).IsZero())

		require.Equal(t, sdkmath.NewInt(4_800).String(), bbApp.BankKeeper.GetBalance(checkCtx, orchAcc, appparams.BaseCoinUnit).Amount.String())
		require.Equal(t, sdkmath.NewInt(orchFrac).String(), bbApp.PreciseBankKeeper.GetFractionalBalance(checkCtx, orchAcc).String())
		require.Equal(t, sdkmath.NewInt(400).String(), bbApp.BankKeeper.GetBalance(checkCtx, escrowAcc, appparams.BaseCoinUnit).Amount.String())
		require.Equal(t, sdkmath.NewUint(2), tokenBalanceOf(t, bbApp, checkCtx, coll.CollectionId, orch))
		require.Equal(t, sdkmath.NewInt(eoaFrac).String(), bbApp.PreciseBankKeeper.GetFractionalBalance(checkCtx, eoaAcc).String())
		assertEVMParityAndBankConservation(t, bbApp, checkCtx, eoa, reverter, orch)
	})

	t.Run("sendmanager_badgeslp_alias_multicoin_commit_partial_failure_outer_revert_and_try_catch", func(t *testing.T) {
		bbApp := Setup(false)
		ctx := bbApp.NewContext(false)
		require.NoError(t, bbApp.EnableAllPrecompiles(ctx))

		key, eoa := newFundedEVMAccount(t, bbApp, ctx)
		recipient := newEVMAddress(t)
		winner := newEVMAddress(t)
		sendAddr := ethcommon.HexToAddress(sendmanagerprecompile.SendManagerPrecompileAddress)

		eoaAcc := sdk.AccAddress(eoa.Bytes())
		eoaBech32 := eoaAcc.String()

		// Deploy contracts at nonces 0 (reverter) and 1 (orch) first so we can predict and fund both cleanly.
		predReverter := ethcrypto.CreateAddress(eoa, 0)
		predOrch := ethcrypto.CreateAddress(eoa, 1)
		reverterAcc := sdk.AccAddress(predReverter.Bytes())
		orchAcc := sdk.AccAddress(predOrch.Bytes())

		const (
			eoaFrac      = int64(111_222_333)
			reverterFrac = int64(555_666_777)
			orchFrac     = int64(909_808_707)
		)
		fundAccountFractionalAbadge(t, bbApp, ctx, eoa, eoaFrac)
		fundAccountUbadge(t, bbApp, ctx, predReverter, 5_000)
		fundAccountFractionalAbadge(t, bbApp, ctx, predReverter, reverterFrac)
		fundAccountUbadge(t, bbApp, ctx, predOrch, 5_000)
		fundAccountFractionalAbadge(t, bbApp, ctx, predOrch, orchFrac)

		// Create collection with badgeslp:<id>:mcoin alias denom and mint tokens to eoa, reverter, and orch.
		fullRange := []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
		oneRange := []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}
		tokSrv := tokenizationkeeper.NewMsgServerImpl(bbApp.TokenizationKeeper)
		createResp, err := tokSrv.UniversalUpdateCollection(sdk.WrapSDKContext(ctx), &tokenizationtypes.MsgUniversalUpdateCollection{
			Creator:             eoaBech32,
			CollectionId:        sdkmath.ZeroUint(),
			UpdateValidTokenIds: true,
			ValidTokenIds:       oneRange,
			UpdateManager:       true,
			Manager:             eoaBech32,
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
					InitiatedByListId: eoaBech32,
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
			AliasPathsToAdd: []*tokenizationtypes.AliasPathAddObject{
				{
					Denom: "mcoin",
					Conversion: &tokenizationtypes.ConversionWithoutDenom{
						SideA: &tokenizationtypes.ConversionSideA{Amount: sdkmath.NewUint(1)},
						SideB: []*tokenizationtypes.Balance{{Amount: sdkmath.NewUint(1), TokenIds: oneRange, OwnershipTimes: fullRange}},
					},
					Symbol:     "MCN",
					DenomUnits: []*tokenizationtypes.DenomUnit{{Decimals: sdkmath.NewUint(6), Symbol: "mcoin", IsDefaultDisplay: true}},
				},
			},
		})
		require.NoError(t, err)
		collID := createResp.CollectionId
		aliasDenom := tokenizationkeeper.AliasDenomPrefix + collID.String() + ":mcoin"

		_, err = tokSrv.TransferTokens(sdk.WrapSDKContext(ctx), &tokenizationtypes.MsgTransferTokens{
			Creator:      eoaBech32,
			CollectionId: collID,
			Transfers: []*tokenizationtypes.Transfer{
				{
					From:        tokenizationtypes.MintAddress,
					ToAddresses: []string{eoaBech32, reverterAcc.String(), orchAcc.String()},
					Balances: []*tokenizationtypes.Balance{
						{Amount: sdkmath.NewUint(100), TokenIds: oneRange, OwnershipTimes: fullRange},
					},
				},
			},
		})
		require.NoError(t, err)

		packMultiSend := func(to ethcommon.Address, coinsJSON string) []byte {
			t.Helper()
			msgJSON := fmt.Sprintf(`{"to_address":%q,"amount":[%s]}`, to.Hex(), coinsJSON)
			input, packErr := sendmanagerprecompile.ABI.Pack(sendmanagerprecompile.SendMethod, msgJSON)
			require.NoError(t, packErr)
			return input
		}

		// Subcall payloads for orchestrator (deployed at nonce 1 right after reverter at nonce 0).
		// Cosmos sdk.Coins must be sorted alphabetically by denom (badgeslp:... < ubadge).
		reverterPayload := packMultiSend(recipient, fmt.Sprintf(`{"denom":%q,"amount":"5"},{"denom":%q,"amount":"300"}`, aliasDenom, appparams.BaseCoinUnit))
		partialFailPayload := packMultiSend(recipient, fmt.Sprintf(`{"denom":%q,"amount":"999999"},{"denom":%q,"amount":"100"}`, aliasDenom, appparams.BaseCoinUnit))
		validOrchPayload := packMultiSend(winner, fmt.Sprintf(`{"denom":%q,"amount":"4"},{"denom":%q,"amount":"150"}`, aliasDenom, appparams.BaseCoinUnit))

		reverter := deployContractViaBlock(t, bbApp, key, eoa, bbApp.LastBlockHeight()+1, buildCallThenRevertInitCode(sendAddr))
		require.Equal(t, predReverter, reverter)

		off0 := uint16(0)
		off1 := off0 + uint16(len(reverterPayload))
		off2 := off1 + uint16(len(partialFailPayload))
		orchInit := buildTryCatchOrchestratorInitCode([]subcallSpec{
			{target: reverter, offset: off0, length: uint16(len(reverterPayload))},
			{target: sendAddr, offset: off1, length: uint16(len(partialFailPayload))},
			{target: sendAddr, offset: off2, length: uint16(len(validOrchPayload))},
		})
		orch := deployContractViaBlock(t, bbApp, key, eoa, bbApp.LastBlockHeight()+1, orchInit)
		require.Equal(t, predOrch, orch)

		// --- (a) Commit: multi-coin send [badgeslp:, ubadge] from EOA -> recipient ---
		checkCtx := bbApp.NewContext(true)
		eoaUbadgeBefore := bbApp.BankKeeper.GetBalance(checkCtx, eoaAcc, appparams.BaseCoinUnit).Amount
		commitInput := packMultiSend(recipient, fmt.Sprintf(`{"denom":%q,"amount":"7"},{"denom":%q,"amount":"250"}`, aliasDenom, appparams.BaseCoinUnit))
		txCommit, err := ethtypes.SignTx(
			ethtypes.NewTransaction(nonceOf(t, bbApp, eoa), sendAddr, big.NewInt(0), 1_000_000, testGasPrice, commitInput),
			ethtypes.NewEIP155Signer(evmChainID(t)),
			key,
		)
		require.NoError(t, err)
		resCommit := deliverBlock(t, bbApp, bbApp.LastBlockHeight()+1, eoa, txCommit)
		evmRespCommit := extractEthereumTxResponse(t, resCommit[0])
		commitRev, _ := abi.UnpackRevert(evmRespCommit.Ret)
		require.Empty(t, evmRespCommit.VmError, "multi-coin send commit must succeed: %s (reason=%q)", evmRespCommit.VmError, commitRev)

		checkCtx = bbApp.NewContext(true)
		feeCommit := new(big.Int).Div(new(big.Int).Mul(testGasPrice, big.NewInt(resCommit[0].GasUsed)), ubadgeToWeiFactor)
		require.Equal(t, eoaUbadgeBefore.Sub(sdkmath.NewInt(250)).Sub(sdkmath.NewIntFromBigInt(feeCommit)).String(),
			bbApp.BankKeeper.GetBalance(checkCtx, eoaAcc, appparams.BaseCoinUnit).Amount.String())
		require.Equal(t, sdkmath.NewInt(250).String(), bbApp.BankKeeper.GetBalance(checkCtx, sdk.AccAddress(recipient.Bytes()), appparams.BaseCoinUnit).Amount.String())
		require.Equal(t, sdkmath.NewUint(93), tokenBalanceOf(t, bbApp, checkCtx, collID, eoa))
		require.Equal(t, sdkmath.NewUint(7), tokenBalanceOf(t, bbApp, checkCtx, collID, recipient))
		require.Equal(t, sdkmath.NewInt(eoaFrac).String(), bbApp.PreciseBankKeeper.GetFractionalBalance(checkCtx, eoaAcc).String())
		assertEVMParityAndBankConservation(t, bbApp, checkCtx, eoa, recipient, reverter, orch)

		// --- (b) Multi-coin partial failure atomicity (both orderings) ---
		// Ordering 1: valid ubadge + excessive badgeslp:
		txFail1, err := ethtypes.SignTx(
			ethtypes.NewTransaction(nonceOf(t, bbApp, eoa), sendAddr, big.NewInt(0), 1_000_000, testGasPrice, partialFailPayload),
			ethtypes.NewEIP155Signer(evmChainID(t)),
			key,
		)
		require.NoError(t, err)
		resFail1 := deliverBlock(t, bbApp, bbApp.LastBlockHeight()+1, eoa, txFail1)
		require.NotEmpty(t, extractEthereumTxResponse(t, resFail1[0]).VmError, "multi-coin partial failure (excessive alias) must revert")

		// Ordering 2: valid badgeslp: + excessive ubadge
		fail2Input := packMultiSend(recipient, fmt.Sprintf(`{"denom":%q,"amount":"5"},{"denom":%q,"amount":"999999999999999999999999999999"}`, aliasDenom, appparams.BaseCoinUnit))
		txFail2, err := ethtypes.SignTx(
			ethtypes.NewTransaction(nonceOf(t, bbApp, eoa), sendAddr, big.NewInt(0), 1_000_000, testGasPrice, fail2Input),
			ethtypes.NewEIP155Signer(evmChainID(t)),
			key,
		)
		require.NoError(t, err)
		resFail2 := deliverBlock(t, bbApp, bbApp.LastBlockHeight()+1, eoa, txFail2)
		require.NotEmpty(t, extractEthereumTxResponse(t, resFail2[0]).VmError, "multi-coin partial failure (excessive ubadge) must revert")

		checkCtx = bbApp.NewContext(true)
		require.Equal(t, sdkmath.NewInt(250).String(), bbApp.BankKeeper.GetBalance(checkCtx, sdk.AccAddress(recipient.Bytes()), appparams.BaseCoinUnit).Amount.String(), "recipient ubadge unchanged on partial failure")
		require.Equal(t, sdkmath.NewUint(7), tokenBalanceOf(t, bbApp, checkCtx, collID, recipient), "recipient alias tokens unchanged on partial failure")
		require.Equal(t, sdkmath.NewUint(93), tokenBalanceOf(t, bbApp, checkCtx, collID, eoa), "eoa alias tokens unchanged on partial failure")
		require.Equal(t, sdkmath.NewInt(eoaFrac).String(), bbApp.PreciseBankKeeper.GetFractionalBalance(checkCtx, eoaAcc).String())
		assertEVMParityAndBankConservation(t, bbApp, checkCtx, eoa, recipient)

		// --- (c) Outer EVM revert after inner multi-coin 0x1003.send succeeds ---
		txOuterRev, err := ethtypes.SignTx(
			ethtypes.NewTransaction(nonceOf(t, bbApp, eoa), reverter, big.NewInt(0), 1_000_000, testGasPrice, reverterPayload),
			ethtypes.NewEIP155Signer(evmChainID(t)),
			key,
		)
		require.NoError(t, err)
		resOuterRev := deliverBlock(t, bbApp, bbApp.LastBlockHeight()+1, eoa, txOuterRev)
		evmRespOuterRev := extractEthereumTxResponse(t, resOuterRev[0])
		require.NotEmpty(t, evmRespOuterRev.VmError, "outer reverter must revert")
		require.Len(t, evmRespOuterRev.Ret, 32)
		require.Equal(t, byte(1), evmRespOuterRev.Ret[31], "inner multi-coin 0x1003.send must have succeeded before outer REVERT")

		checkCtx = bbApp.NewContext(true)
		require.Equal(t, sdkmath.NewInt(5_000).String(), bbApp.BankKeeper.GetBalance(checkCtx, reverterAcc, appparams.BaseCoinUnit).Amount.String())
		require.Equal(t, sdkmath.NewInt(reverterFrac).String(), bbApp.PreciseBankKeeper.GetFractionalBalance(checkCtx, reverterAcc).String())
		require.Equal(t, sdkmath.NewUint(100), tokenBalanceOf(t, bbApp, checkCtx, collID, reverter))
		require.Equal(t, sdkmath.NewInt(250).String(), bbApp.BankKeeper.GetBalance(checkCtx, sdk.AccAddress(recipient.Bytes()), appparams.BaseCoinUnit).Amount.String())
		require.Equal(t, sdkmath.NewUint(7), tokenBalanceOf(t, bbApp, checkCtx, collID, recipient))

		// --- (d) try/catch inner revert + partial failure + outer multi-coin commit ---
		orchCalldata := make([]byte, 0, len(reverterPayload)+len(partialFailPayload)+len(validOrchPayload))
		orchCalldata = append(orchCalldata, reverterPayload...)
		orchCalldata = append(orchCalldata, partialFailPayload...)
		orchCalldata = append(orchCalldata, validOrchPayload...)

		txOrch, err := ethtypes.SignTx(
			ethtypes.NewTransaction(nonceOf(t, bbApp, eoa), orch, big.NewInt(0), 2_000_000, testGasPrice, orchCalldata),
			ethtypes.NewEIP155Signer(evmChainID(t)),
			key,
		)
		require.NoError(t, err)
		resOrch := deliverBlock(t, bbApp, bbApp.LastBlockHeight()+1, eoa, txOrch)
		require.Empty(t, extractEthereumTxResponse(t, resOrch[0]).VmError, "try/catch orchestrator must succeed")

		checkCtx = bbApp.NewContext(true)
		require.Equal(t, ethcommon.BigToHash(big.NewInt(0)), bbApp.EVMKeeper.GetState(checkCtx, orch, ethcommon.BigToHash(big.NewInt(0))))
		require.Equal(t, ethcommon.BigToHash(big.NewInt(0)), bbApp.EVMKeeper.GetState(checkCtx, orch, ethcommon.BigToHash(big.NewInt(1))))
		require.Equal(t, ethcommon.BigToHash(big.NewInt(1)), bbApp.EVMKeeper.GetState(checkCtx, orch, ethcommon.BigToHash(big.NewInt(2))))
		require.Equal(t, ethcommon.BigToHash(big.NewInt(0xCAFE)), bbApp.EVMKeeper.GetState(checkCtx, orch, ethcommon.BigToHash(big.NewInt(0xFF))))

		// Reverter & recipient untouched; winner received exact 150 ubadge + 4 alias tokens from orch.
		require.Equal(t, sdkmath.NewInt(5_000).String(), bbApp.BankKeeper.GetBalance(checkCtx, reverterAcc, appparams.BaseCoinUnit).Amount.String())
		require.Equal(t, sdkmath.NewInt(reverterFrac).String(), bbApp.PreciseBankKeeper.GetFractionalBalance(checkCtx, reverterAcc).String())
		require.Equal(t, sdkmath.NewUint(100), tokenBalanceOf(t, bbApp, checkCtx, collID, reverter))

		require.Equal(t, sdkmath.NewInt(250).String(), bbApp.BankKeeper.GetBalance(checkCtx, sdk.AccAddress(recipient.Bytes()), appparams.BaseCoinUnit).Amount.String())
		require.Equal(t, sdkmath.NewUint(7), tokenBalanceOf(t, bbApp, checkCtx, collID, recipient))

		require.Equal(t, sdkmath.NewInt(4_850).String(), bbApp.BankKeeper.GetBalance(checkCtx, orchAcc, appparams.BaseCoinUnit).Amount.String())
		require.Equal(t, sdkmath.NewInt(orchFrac).String(), bbApp.PreciseBankKeeper.GetFractionalBalance(checkCtx, orchAcc).String())
		require.Equal(t, sdkmath.NewUint(96), tokenBalanceOf(t, bbApp, checkCtx, collID, orch))

		require.Equal(t, sdkmath.NewInt(150).String(), bbApp.BankKeeper.GetBalance(checkCtx, sdk.AccAddress(winner.Bytes()), appparams.BaseCoinUnit).Amount.String())
		require.Equal(t, sdkmath.NewUint(4), tokenBalanceOf(t, bbApp, checkCtx, collID, winner))

		assertEVMParityAndBankConservation(t, bbApp, checkCtx, eoa, recipient, winner, reverter, orch)
	})
}
