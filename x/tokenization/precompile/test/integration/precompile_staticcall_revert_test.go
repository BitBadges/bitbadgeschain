package tokenization_test

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"math/big"
	"testing"

	sdkmath "cosmossdk.io/math"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	evmtypes "github.com/cosmos/evm/x/vm/types"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/suite"

	appparams "github.com/bitbadges/bitbadgeschain/app/params"
	gammprecompile "github.com/bitbadges/bitbadgeschain/x/gamm/precompile"
	sendmanagerprecompile "github.com/bitbadges/bitbadgeschain/x/sendmanager/precompile"
	tokenizationkeeper "github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	tokenization "github.com/bitbadges/bitbadgeschain/x/tokenization/precompile"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/precompile/test/helpers"
	tokenizationtypes "github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

// PrecompileStaticCallRevertSuite tests real vm.EVM + statedb.StateDB execution
// of STATICCALL immutability, mid-execution REVERT/OOG rollback parity, and
// StateDB <-> Cosmos KVStore reconciliation with wrapped badges: denoms and
// precompile mutations in the same EVM transaction.
type PrecompileStaticCallRevertSuite struct {
	EVMKeeperIntegrationBaseSuite
}

func TestPrecompileStaticCallRevertSuite(t *testing.T) {
	suite.Run(t, new(PrecompileStaticCallRevertSuite))
}

func (suite *PrecompileStaticCallRevertSuite) SetupTest() {
	suite.EVMKeeperIntegrationBaseSuite.SetupTest()
	// Also register and enable SendManager precompile (0x1003) on this test's context.
	smPrecompile := sendmanagerprecompile.NewPrecompile(suite.App.SendmanagerKeeper, suite.App.PreciseBankKeeper)
	smAddr := common.HexToAddress(sendmanagerprecompile.SendManagerPrecompileAddress)
	suite.EVMKeeper.RegisterStaticPrecompile(smAddr, smPrecompile)
	suite.Require().NoError(suite.EVMKeeper.EnableStaticPrecompiles(suite.Ctx, smAddr))
}

// wrapRuntimeBytecode wraps EVM runtime bytecode in a 14-byte deployment constructor.
func wrapRuntimeBytecode(runtime []byte) []byte {
	n := len(runtime)
	initCode := make([]byte, 0, 14+n)
	initCode = append(initCode,
		0x61, byte(n>>8), byte(n), // PUSH2 runtimeLen
		0x60, 0x0e, // PUSH1 14
		0x60, 0x00, // PUSH1 0
		0x39,                      // CODECOPY
		0x61, byte(n>>8), byte(n), // PUSH2 runtimeLen
		0x60, 0x00, // PUSH1 0
		0xf3, // RETURN
	)
	initCode = append(initCode, runtime...)
	return initCode
}

// buildStaticCallForwarderInitCode returns initCode for a contract that forwards all
// calldata to target via STATICCALL (0xFA) and returns [32-byte ok flag || returndata].
func buildStaticCallForwarderInitCode(target common.Address) []byte {
	runtime := make([]byte, 0, 64)
	runtime = append(runtime,
		0x36,       // CALLDATASIZE
		0x60, 0x00, // PUSH1 0
		0x60, 0x00, // PUSH1 0
		0x37,       // CALLDATACOPY(0, 0, calldatasize)
		0x60, 0x00, // PUSH1 0 (retSize)
		0x60, 0x00, // PUSH1 0 (retOffset)
		0x36,       // CALLDATASIZE (argsSize)
		0x60, 0x00, // PUSH1 0 (argsOffset)
		0x73, // PUSH20 target
	)
	runtime = append(runtime, target.Bytes()...)
	runtime = append(runtime,
		0x5a,       // GAS
		0xfa,       // STATICCALL -> [ok]
		0x60, 0x00, // PUSH1 0
		0x52,       // MSTORE(0, ok)
		0x3d,       // RETURNDATASIZE
		0x60, 0x00, // PUSH1 0 (srcOffset)
		0x60, 0x20, // PUSH1 32 (destOffset)
		0x3e,       // RETURNDATACOPY(32, 0, returndatasize)
		0x3d,       // RETURNDATASIZE
		0x60, 0x20, // PUSH1 32
		0x01,       // ADD -> 32 + returndatasize
		0x60, 0x00, // PUSH1 0
		0xf3, // RETURN(0, 32 + returndatasize)
	)
	return wrapRuntimeBytecode(runtime)
}

// buildCallThenRevertInitCode calls target with all calldata via CALL (0xF1),
// stores the 32-byte success flag in memory[0..31], and unconditionally REVERTs.
func buildCallThenRevertInitCode(target common.Address) []byte {
	runtime := make([]byte, 0, 50)
	runtime = append(runtime,
		0x36,       // CALLDATASIZE
		0x60, 0x00, // PUSH1 0
		0x60, 0x00, // PUSH1 0
		0x37,       // CALLDATACOPY(0, 0, calldatasize)
		0x60, 0x00, // retSize
		0x60, 0x00, // retOffset
		0x36,       // argsSize
		0x60, 0x00, // argsOffset
		0x60, 0x00, // value
		0x73, // PUSH20 target
	)
	runtime = append(runtime, target.Bytes()...)
	runtime = append(runtime,
		0x5a,       // GAS
		0xf1,       // CALL -> [ok]
		0x60, 0x00, // PUSH1 0
		0x52,       // MSTORE(0, ok)
		0x60, 0x20, // PUSH1 32
		0x60, 0x00, // PUSH1 0
		0xfd, // REVERT(0, 32)
	)
	return wrapRuntimeBytecode(runtime)
}

type evmSubcall struct {
	target common.Address
	offset uint16
	length uint16
}

// buildPayableOrchestratorInitCode accepts msg.value, runs a sequence of CALLs
// from slices of calldata, stores each ok flag in storage slot i, and returns 1.
func buildPayableOrchestratorInitCode(calls []evmSubcall) []byte {
	var runtime []byte
	for i, c := range calls {
		var lenBuf, offBuf [2]byte
		binary.BigEndian.PutUint16(lenBuf[:], c.length)
		binary.BigEndian.PutUint16(offBuf[:], c.offset)

		runtime = append(runtime,
			0x61, lenBuf[0], lenBuf[1], // PUSH2 length
			0x61, offBuf[0], offBuf[1], // PUSH2 offset
			0x60, 0x00, // PUSH1 0
			0x37,       // CALLDATACOPY
			0x60, 0x00, // retSize
			0x60, 0x00, // retOffset
			0x61, lenBuf[0], lenBuf[1], // argsSize
			0x60, 0x00, // argsOffset
			0x60, 0x00, // value
			0x73, // PUSH20 target
		)
		runtime = append(runtime, c.target.Bytes()...)
		runtime = append(runtime,
			0x5a,          // GAS
			0xf1,          // CALL -> [ok]
			0x60, byte(i), // PUSH1 slot i
			0x55, // SSTORE
		)
	}
	runtime = append(runtime,
		0x60, 0x01,
		0x60, 0x00,
		0x52,
		0x60, 0x20,
		0x60, 0x00,
		0xf3,
	)
	return wrapRuntimeBytecode(runtime)
}

func (suite *PrecompileStaticCallRevertSuite) execTx(to *common.Address, data []byte, value *big.Int, gas uint64) (*evmtypes.MsgEthereumTxResponse, error) {
	// Each Cosmos tx runs with a fresh gas meter; reset both before and after so
	// OOG gas saturation or prior txs never leak into subsequent assertions or txs.
	txCtx := suite.Ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
	tx, err := helpers.BuildEVMTransaction(suite.AliceKey, to, data, value, gas, big.NewInt(0), suite.getNonce(suite.AliceEVM), suite.getChainID())
	suite.Require().NoError(err)
	resp, execErr := helpers.ExecuteEVMTransaction(txCtx, suite.EVMKeeper, tx)
	suite.Ctx = suite.Ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
	return resp, execErr
}

func (suite *PrecompileStaticCallRevertSuite) deployContract(initCode []byte) common.Address {
	nonce := suite.getNonce(suite.AliceEVM)
	resp, err := suite.execTx(nil, initCode, big.NewInt(0), 2_000_000)
	suite.Require().NoError(err)
	suite.Require().Empty(resp.VmError, "contract deploy failed: %s", resp.VmError)
	return crypto.CreateAddress(suite.AliceEVM, nonce)
}

func (suite *PrecompileStaticCallRevertSuite) tokStoreHash() [32]byte {
	key := suite.App.UnsafeFindStoreKey(tokenizationtypes.StoreKey)
	suite.Require().NotNil(key)
	// Read with a separate infinite gas meter so snapshot scanning never bills suite.Ctx.
	readCtx := suite.Ctx.WithGasMeter(storetypes.NewInfiniteGasMeter())
	kv := readCtx.KVStore(key.(storetypes.StoreKey))
	iter := kv.Iterator(nil, nil)
	defer iter.Close()
	h := sha256.New()
	var buf [8]byte
	for ; iter.Valid(); iter.Next() {
		k, v := iter.Key(), iter.Value()
		binary.BigEndian.PutUint64(buf[:], uint64(len(k)))
		h.Write(buf[:])
		h.Write(k)
		binary.BigEndian.PutUint64(buf[:], uint64(len(v)))
		h.Write(buf[:])
		h.Write(v)
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// TestStaticCallAllCustomPrecompilesViaRealEVM verifies real EVM STATICCALL (0xFA)
// against 0x...1001 (Tokenization), 0x...1002 (GAMM), and 0x...1003 (SendManager).
func (suite *PrecompileStaticCallRevertSuite) TestStaticCallAllCustomPrecompilesViaRealEVM() {
	tokAddr := common.HexToAddress(tokenization.TokenizationPrecompileAddress)
	gammAddr := common.HexToAddress(gammprecompile.GammPrecompileAddress)
	smAddr := common.HexToAddress(sendmanagerprecompile.SendManagerPrecompileAddress)

	tokStaticFwd := suite.deployContract(buildStaticCallForwarderInitCode(tokAddr))
	gammStaticFwd := suite.deployContract(buildStaticCallForwarderInitCode(gammAddr))
	smStaticFwd := suite.deployContract(buildStaticCallForwarderInitCode(smAddr))

	// Fund the forwarders with ubadge and set DefaultBalances with default approval on collection.
	suite.Require().NoError(helpers.FundEVMAccount(suite.Ctx, suite.BankKeeper, sdk.AccAddress(smStaticFwd.Bytes()), sdk.NewCoins(sdk.NewInt64Coin(appparams.BaseCoinUnit, 10_000))))
	col, found := suite.TokenizationKeeper.GetCollectionFromStore(suite.Ctx, suite.CollectionId)
	suite.Require().True(found)
	full := []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
	col.DefaultBalances = &tokenizationtypes.UserBalanceStore{
		Balances: []*tokenizationtypes.Balance{{Amount: sdkmath.NewUint(5), TokenIds: []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}, OwnershipTimes: full}},
		IncomingApprovals: []*tokenizationtypes.UserIncomingApproval{{
			ApprovalId:        "static-default-in",
			FromListId:        "All",
			InitiatedByListId: "All",
			TransferTimes:     full,
			TokenIds:          full,
			OwnershipTimes:    full,
			ApprovalCriteria:  &tokenizationtypes.IncomingApprovalCriteria{},
		}},
	}
	suite.Require().NoError(suite.TokenizationKeeper.SetCollectionInStore(suite.Ctx, col, false))

	// 1. Mutating methods on 0x...1001 via real STATICCALL MUST return ok=0 and leave KVStore untouched.
	tokMutating := []struct {
		method string
		json   string
	}{
		{tokenization.CreateCollectionMethod, fmt.Sprintf(`{"validTokenIds":[{"start":"1","end":"5"}],"collectionPermissions":{},"manager":%q,"collectionMetadata":{"uri":"https://x"}}`, tokStaticFwd.Hex())},
		{tokenization.SetCustomDataMethod, fmt.Sprintf(`{"collectionId":%q,"customData":"static-mut"}`, suite.CollectionId)},
		{tokenization.TransferTokensMethod, fmt.Sprintf(`{"collectionId":%q,"transfers":[{"from":%q,"toAddresses":[%q],"balances":[{"amount":"1","tokenIds":[{"start":"1","end":"1"}],"ownershipTimes":[{"start":"1","end":"100"}]}]}]}`, suite.CollectionId, tokStaticFwd.Hex(), suite.Bob.String())},
		{tokenization.SetIncomingApprovalMethod, fmt.Sprintf(`{"collectionId":%q,"approval":{"approvalId":"s1","fromListId":"All","initiatedByListId":"All","transferTimes":[{"start":"1","end":"10"}],"tokenIds":[{"start":"1","end":"1"}],"ownershipTimes":[{"start":"1","end":"10"}],"approvalCriteria":{}}}`, suite.CollectionId)},
		{tokenization.SetOutgoingApprovalMethod, fmt.Sprintf(`{"collectionId":%q,"approval":{"approvalId":"s2","toListId":"All","initiatedByListId":"All","transferTimes":[{"start":"1","end":"10"}],"tokenIds":[{"start":"1","end":"1"}],"ownershipTimes":[{"start":"1","end":"10"}],"approvalCriteria":{}}}`, suite.CollectionId)},
		{tokenization.CreateDynamicStoreMethod, `{"defaultValue":true,"uri":"https://ds"}`},
		{tokenization.CreateAddressListsMethod, fmt.Sprintf(`{"addressLists":[{"listId":"staticl","addresses":[%q],"whitelist":true}]}`, suite.Bob.String())},
	}

	for _, tc := range tokMutating {
		m := suite.Precompile.ABI.Methods[tc.method]
		input, err := helpers.PackMethodWithJSON(&m, tc.json)
		suite.Require().NoError(err)

		hashBefore := suite.tokStoreHash()
		resp, err := suite.execTx(&tokStaticFwd, input, big.NewInt(0), 2_000_000)
		suite.Require().NoError(err)
		suite.Require().Empty(resp.VmError)
		suite.Require().GreaterOrEqual(len(resp.Ret), 32)
		suite.Equal(byte(0), resp.Ret[31], "STATICCALL to 0x1001.%s MUST fail (ok=0); ret=%q", tc.method, string(resp.Ret[32:]))
		suite.Equal(hashBefore, suite.tokStoreHash(), "STATICCALL to 0x1001.%s MUST NOT mutate KVStore", tc.method)
	}

	// 2. All 5 mutating methods on 0x...1002 (GAMM) via real STATICCALL MUST return ok=0.
	gammMutating := []struct {
		method string
		json   string
	}{
		{gammprecompile.JoinPoolMethod, `{"pool_id":"1","share_out_amount":"1","token_in_maxs":[]}`},
		{gammprecompile.ExitPoolMethod, `{"pool_id":"1","share_in_amount":"1","token_out_mins":[]}`},
		{gammprecompile.SwapExactAmountInMethod, `{"routes":[],"token_in":{"denom":"ubadge","amount":"1"},"token_out_min_amount":"1"}`},
		{gammprecompile.SwapExactAmountInWithIBCTransferMethod, `{"routes":[],"token_in":{"denom":"ubadge","amount":"1"},"token_out_min_amount":"1"}`},
		{gammprecompile.CreatePoolMethod, `{"pool_params":{},"pool_assets":[]}`},
	}
	for _, tc := range gammMutating {
		m := gammprecompile.ABI.Methods[tc.method]
		input, err := helpers.PackMethodWithJSON(&m, tc.json)
		suite.Require().NoError(err)

		resp, err := suite.execTx(&gammStaticFwd, input, big.NewInt(0), 2_000_000)
		suite.Require().NoError(err)
		suite.Require().Empty(resp.VmError)
		suite.Require().GreaterOrEqual(len(resp.Ret), 32)
		suite.Equal(byte(0), resp.Ret[31], "STATICCALL to 0x1002.%s MUST fail (ok=0); ret=%q", tc.method, string(resp.Ret[32:]))
	}

	// 3. SendManager 0x...1003 send via real STATICCALL MUST return ok=0 and move 0 coins.
	smBefore := suite.BankKeeper.GetBalance(suite.Ctx, sdk.AccAddress(smStaticFwd.Bytes()), appparams.BaseCoinUnit).Amount
	smInput, err := sendmanagerprecompile.ABI.Pack(sendmanagerprecompile.SendMethod,
		fmt.Sprintf(`{"to_address":%q,"amount":[{"denom":%q,"amount":"100"}]}`, suite.BobEVM.Hex(), appparams.BaseCoinUnit))
	suite.Require().NoError(err)
	resp, err := suite.execTx(&smStaticFwd, smInput, big.NewInt(0), 2_000_000)
	suite.Require().NoError(err)
	suite.Require().Empty(resp.VmError)
	suite.Require().GreaterOrEqual(len(resp.Ret), 32)
	suite.Equal(byte(0), resp.Ret[31], "STATICCALL to 0x1003.send MUST fail (ok=0); ret=%q", string(resp.Ret[32:]))
	suite.Equal(smBefore, suite.BankKeeper.GetBalance(suite.Ctx, sdk.AccAddress(smStaticFwd.Bytes()), appparams.BaseCoinUnit).Amount)

	// 4. Read-only queries on 0x...1001 via real STATICCALL succeed with ZERO KVStore mutations
	// (including zero approval-version persistence on fresh address).
	_, freshEVM, freshAcc := helpers.CreateEVMAccount()
	tokQueries := []struct {
		method string
		json   string
	}{
		{tokenization.GetCollectionMethod, fmt.Sprintf(`{"collectionId":%q}`, suite.CollectionId)},
		{tokenization.GetCollectionStatsMethod, fmt.Sprintf(`{"collectionId":%q}`, suite.CollectionId)},
		{tokenization.GetBalanceMethod, fmt.Sprintf(`{"collectionId":%q,"address":%q}`, suite.CollectionId, freshEVM.Hex())},
		{tokenization.GetBalanceAmountMethod, fmt.Sprintf(`{"collectionId":%q,"address":%q,"tokenId":"1","ownershipTime":"10"}`, suite.CollectionId, freshEVM.Hex())},
		{tokenization.GetBalanceForTokenMethod, fmt.Sprintf(`{"collectionId":%q,"address":%q,"tokenId":"1","time":"10"}`, suite.CollectionId, freshEVM.Hex())},
		{tokenization.GetTotalSupplyMethod, fmt.Sprintf(`{"collectionId":%q,"tokenId":"1","ownershipTime":"10"}`, suite.CollectionId)},
		{tokenization.ParamsMethod, `{}`},
	}
	for _, tc := range tokQueries {
		m := suite.Precompile.ABI.Methods[tc.method]
		input, err := helpers.PackMethodWithJSON(&m, tc.json)
		suite.Require().NoError(err)

		hashBefore := suite.tokStoreHash()
		resp, err := suite.execTx(&tokStaticFwd, input, big.NewInt(0), 2_000_000)
		suite.Require().NoError(err)
		suite.Require().Empty(resp.VmError)
		suite.Require().GreaterOrEqual(len(resp.Ret), 32)
		suite.Equal(byte(1), resp.Ret[31], "STATICCALL to view 0x1001.%s must succeed (ok=1); ret=%q", tc.method, string(resp.Ret[32:]))
		suite.Equal(hashBefore, suite.tokStoreHash(), "STATICCALL to view 0x1001.%s must NOT write KVStore", tc.method)
	}

	// Verify freshAcc still has uninitialized default approval version (0).
	cacheCtx, _ := suite.Ctx.CacheContext()
	freshStore, appliedDefault, err := suite.TokenizationKeeper.GetBalanceOrApplyDefault(cacheCtx, col, freshAcc.String())
	suite.Require().NoError(err)
	suite.Require().True(appliedDefault)
	suite.True(freshStore.IncomingApprovals[0].Version.IsZero())
}

// TestRevertAndOOGStateDBRollbackViaRealEVM verifies that an inner 0x...1001 mutation
// (including holder-count increments and collection updates) followed by an outer EVM REVERT
// or insufficient gas rolls back cleanly with zero KVStore mutation and zero holder-count drift.
func (suite *PrecompileStaticCallRevertSuite) TestRevertAndOOGStateDBRollbackViaRealEVM() {
	tokAddr := common.HexToAddress(tokenization.TokenizationPrecompileAddress)

	// Predict deployed CallThenRevert address and give it manager + token balance.
	nonce := suite.getNonce(suite.AliceEVM)
	predictedReverter := crypto.CreateAddress(suite.AliceEVM, nonce)
	reverterAcc := sdk.AccAddress(predictedReverter.Bytes()).String()

	reverterAddr := suite.deployContract(buildCallThenRevertInitCode(tokAddr))
	suite.Require().Equal(predictedReverter, reverterAddr)

	// Allow incoming transfers without per-user approval for setup & test transfers.
	col, found := suite.TokenizationKeeper.GetCollectionFromStore(suite.Ctx, suite.CollectionId)
	suite.Require().True(found)
	col.CollectionApprovals[0].ApprovalCriteria.OverridesToIncomingApprovals = true
	suite.Require().NoError(suite.TokenizationKeeper.SetCollectionInStore(suite.Ctx, col, false))

	// Transfer tokens from Alice to reverterAddr so reverterAddr can transfer to a brand-new holder Charlie.
	_, _, charlieAcc := helpers.CreateEVMAccount()
	msgSrv := tokenizationkeeper.NewMsgServerImpl(suite.TokenizationKeeper)
	_, err := msgSrv.TransferTokens(suite.Ctx, &tokenizationtypes.MsgTransferTokens{
		Creator:      suite.Alice.String(),
		CollectionId: suite.CollectionId,
		Transfers: []*tokenizationtypes.Transfer{{
			From:        suite.Alice.String(),
			ToAddresses: []string{reverterAcc},
			Balances: []*tokenizationtypes.Balance{{
				Amount:         sdkmath.NewUint(20),
				TokenIds:       []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(5)}},
				OwnershipTimes: []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1_000_000)}},
			}},
		}},
	})
	suite.Require().NoError(err)

	// Allow reverterAddr to self-transfer outgoing tokens.
	_, err = msgSrv.UpdateUserApprovals(suite.Ctx, &tokenizationtypes.MsgUpdateUserApprovals{
		Creator:      reverterAcc,
		CollectionId: suite.CollectionId,
		UpdateAutoApproveSelfInitiatedOutgoingTransfers: true,
		AutoApproveSelfInitiatedOutgoingTransfers:       true,
	})
	suite.Require().NoError(err)

	hashBefore := suite.tokStoreHash()
	statsBefore, err := suite.TokenizationKeeper.GetCollectionStats(suite.Ctx, &tokenizationtypes.QueryGetCollectionStatsRequest{CollectionId: suite.CollectionId.String()})
	suite.Require().NoError(err)

	// Call reverterAddr with transferTokens(reverterAddr -> charlieAcc).
	// Inner precompile MUST succeed (Ret[31]==1), then outer REVERTs -> ALL state & holder count MUST revert!
	m := suite.Precompile.ABI.Methods[tokenization.TransferTokensMethod]
	transferJSON := fmt.Sprintf(
		`{"collectionId":%q,"transfers":[{"from":%q,"toAddresses":[%q],"balances":[{"amount":"5","tokenIds":[{"start":"1","end":"1"}],"ownershipTimes":[{"start":"1","end":"1000"}]}]}]}`,
		suite.CollectionId, reverterAddr.Hex(), charlieAcc.String())
	input, err := helpers.PackMethodWithJSON(&m, transferJSON)
	suite.Require().NoError(err)

	resp, err := suite.execTx(&reverterAddr, input, big.NewInt(0), 2_000_000)
	suite.Require().NoError(err)
	suite.Require().NotEmpty(resp.VmError, "outer CallThenRevert must revert")
	suite.Require().Len(resp.Ret, 32)
	suite.Equal(byte(1), resp.Ret[31], "inner 0x1001.transferTokens must have succeeded before outer REVERT")

	suite.Equal(hashBefore, suite.tokStoreHash(), "outer EVM REVERT must completely roll back 0x1001 KVStore writes")
	statsAfter, err := suite.TokenizationKeeper.GetCollectionStats(suite.Ctx, &tokenizationtypes.QueryGetCollectionStatsRequest{CollectionId: suite.CollectionId.String()})
	suite.Require().NoError(err)
	suite.Equal(statsBefore.Stats.HolderCount, statsAfter.Stats.HolderCount, "holder count must not drift on outer EVM REVERT")

	// Tight gas budgets calling 0x...1001 directly with a VALID Alice->oogRecipient transfer:
	// budgets span both pre-RequiredGas rejection and mid-RunNativeAction storetypes.ErrorOutOfGas
	// (intrinsic tx gas + RequiredGas + small execution slice) so we prove real mid-keeper-write
	// OOG rolls back atomically with zero KVStore diff and zero holder-count drift.
	_, oogRecipEVM, oogRecipAcc := helpers.CreateEVMAccount()
	aliceTransferJSON := fmt.Sprintf(
		`{"collectionId":%q,"transfers":[{"from":%q,"toAddresses":[%q],"balances":[{"amount":"5","tokenIds":[{"start":"1","end":"1"}],"ownershipTimes":[{"start":"1","end":"1000"}]}]}]}`,
		suite.CollectionId, suite.AliceEVM.Hex(), oogRecipEVM.Hex())
	aliceTransferInput, err := helpers.PackMethodWithJSON(&m, aliceTransferJSON)
	suite.Require().NoError(err)

	reqGas := suite.Precompile.RequiredGas(aliceTransferInput)
	intrinsicApprox := uint64(21_000) + uint64(len(aliceTransferInput))*16
	oogBudgets := []uint64{
		25_000,
		50_000,
		100_000,
		reqGas + 22_000,
		reqGas + 25_000,
		reqGas + 35_000,
		intrinsicApprox + reqGas + 1_000,
		intrinsicApprox + reqGas + 5_000,
		intrinsicApprox + reqGas + 15_000,
	}
	sawMidExecutionOOG := false
	for _, lowGas := range oogBudgets {
		hashPreOOG := suite.tokStoreHash()
		statsPreOOG, err := suite.TokenizationKeeper.GetCollectionStats(suite.Ctx, &tokenizationtypes.QueryGetCollectionStatsRequest{CollectionId: suite.CollectionId.String()})
		suite.Require().NoError(err)

		oogResp, err := suite.execTx(&tokAddr, aliceTransferInput, big.NewInt(0), lowGas)
		if err == nil && oogResp.VmError == "" {
			// If a budget happened to be large enough to complete, skip it for the OOG assertion
			// and stop sweeping upward (we already proved smaller budgets hit OOG).
			break
		}
		if err == nil && oogResp.VmError != "" && lowGas > intrinsicApprox+reqGas {
			sawMidExecutionOOG = true
		}
		suite.Equal(hashPreOOG, suite.tokStoreHash(), "OOG at gas=%d must leave KVStore unchanged", lowGas)
		statsPostOOG, err := suite.TokenizationKeeper.GetCollectionStats(suite.Ctx, &tokenizationtypes.QueryGetCollectionStatsRequest{CollectionId: suite.CollectionId.String()})
		suite.Require().NoError(err)
		suite.Equal(statsPreOOG.Stats.HolderCount, statsPostOOG.Stats.HolderCount, "OOG at gas=%d must not drift holder count", lowGas)
		balRecip, err := suite.TokenizationKeeper.GetBalanceForToken(suite.Ctx, &tokenizationtypes.QueryGetBalanceForTokenRequest{
			CollectionId: suite.CollectionId.String(), Address: oogRecipAcc.String(), TokenId: "1", Time: "100",
		})
		suite.Require().NoError(err)
		suite.Equal("0", balRecip.Balance, "OOG at gas=%d must leave recipient balance 0", lowGas)
	}
	suite.True(sawMidExecutionOOG, "expected at least one budget above intrinsic+RequiredGas to hit mid-RunNativeAction OOG")

	// Prove the exact same aliceTransferInput succeeds when given ample gas.
	okResp, err := suite.execTx(&tokAddr, aliceTransferInput, big.NewInt(0), 2_000_000)
	suite.Require().NoError(err)
	suite.Require().Empty(okResp.VmError, "valid Alice transfer must succeed with ample gas: %s", okResp.VmError)
	balRecipAfter, err := suite.TokenizationKeeper.GetBalanceForToken(suite.Ctx, &tokenizationtypes.QueryGetBalanceForTokenRequest{
		CollectionId: suite.CollectionId.String(), Address: oogRecipAcc.String(), TokenId: "1", Time: "100",
	})
	suite.Require().NoError(err)
	suite.Equal("5", balRecipAfter.Balance)
}

// TestExecuteMultipleAtomicityViaRealEVM verifies HandleExecuteMultiple's nested
// evmcompat.NewAtomicContext inside real vm.EVM (IsEvmContext() == true):
//
//	(a) Direct executeMultiple partial failure rolls back prior messages' KVStore
//	    writes and holder-count increments cleanly.
//	(b) A succeeding executeMultiple inside CallThenRevert followed by an outer EVM
//	    REVERT rolls back both nested snapshots cleanly without snapshot stack panic.
func (suite *PrecompileStaticCallRevertSuite) TestExecuteMultipleAtomicityViaRealEVM() {
	tokAddr := common.HexToAddress(tokenization.TokenizationPrecompileAddress)
	type batchTuple struct {
		MessageType string `abi:"messageType"`
		MsgJson     string `abi:"msgJson"`
	}

	// Ensure incoming transfers succeed without per-user approval.
	col, found := suite.TokenizationKeeper.GetCollectionFromStore(suite.Ctx, suite.CollectionId)
	suite.Require().True(found)
	col.CollectionApprovals[0].ApprovalCriteria.OverridesToIncomingApprovals = true
	col.CustomData = "initial-batch-custom"
	suite.Require().NoError(suite.TokenizationKeeper.SetCollectionInStore(suite.Ctx, col, false))

	// --- (a) Direct executeMultiple partial failure inside real EVM ---
	_, recipAEVM, recipAAcc := helpers.CreateEVMAccount()
	partialFailInput, err := suite.Precompile.ABI.Pack(tokenization.ExecuteMultipleMethod, []batchTuple{
		{
			MessageType: tokenization.SetCustomDataMethod,
			MsgJson:     fmt.Sprintf(`{"collectionId":%q,"customData":"should-rollback-a"}`, suite.CollectionId),
		},
		{
			MessageType: tokenization.TransferTokensMethod,
			MsgJson: fmt.Sprintf(
				`{"collectionId":%q,"transfers":[{"from":%q,"toAddresses":[%q],"balances":[{"amount":"5","tokenIds":[{"start":"1","end":"1"}],"ownershipTimes":[{"start":"1","end":"1000"}]}]}]}`,
				suite.CollectionId, suite.AliceEVM.Hex(), recipAEVM.Hex()),
		},
		{
			MessageType: tokenization.TransferTokensMethod,
			MsgJson: fmt.Sprintf(
				`{"collectionId":%q,"transfers":[{"from":%q,"toAddresses":[%q],"balances":[{"amount":"999999","tokenIds":[{"start":"1","end":"1"}],"ownershipTimes":[{"start":"1","end":"1000"}]}]}]}`,
				suite.CollectionId, suite.AliceEVM.Hex(), suite.BobEVM.Hex()),
		},
	})
	suite.Require().NoError(err)

	hashBeforeA := suite.tokStoreHash()
	statsBeforeA, err := suite.TokenizationKeeper.GetCollectionStats(suite.Ctx, &tokenizationtypes.QueryGetCollectionStatsRequest{CollectionId: suite.CollectionId.String()})
	suite.Require().NoError(err)

	respA, err := suite.execTx(&tokAddr, partialFailInput, big.NewInt(0), 3_000_000)
	suite.Require().NoError(err)
	suite.Require().NotEmpty(respA.VmError, "executeMultiple with failing final msg must revert")
	suite.Equal(hashBeforeA, suite.tokStoreHash(), "partial executeMultiple failure must roll back all prior KVStore mutations")

	statsAfterA, err := suite.TokenizationKeeper.GetCollectionStats(suite.Ctx, &tokenizationtypes.QueryGetCollectionStatsRequest{CollectionId: suite.CollectionId.String()})
	suite.Require().NoError(err)
	suite.Equal(statsBeforeA.Stats.HolderCount, statsAfterA.Stats.HolderCount, "partial executeMultiple failure must not drift holder count")
	balRecipA, err := suite.TokenizationKeeper.GetBalanceForToken(suite.Ctx, &tokenizationtypes.QueryGetBalanceForTokenRequest{
		CollectionId: suite.CollectionId.String(), Address: recipAAcc.String(), TokenId: "1", Time: "100",
	})
	suite.Require().NoError(err)
	suite.Equal("0", balRecipA.Balance)

	// --- (b) Succeeding executeMultiple followed by outer EVM REVERT ---
	nonce := suite.getNonce(suite.AliceEVM)
	predictedReverter := crypto.CreateAddress(suite.AliceEVM, nonce)
	reverterAddr := suite.deployContract(buildCallThenRevertInitCode(tokAddr))
	suite.Require().Equal(predictedReverter, reverterAddr)
	reverterAcc := sdk.AccAddress(reverterAddr.Bytes()).String()

	// Make reverterAddr manager and give it tokens so both messages inside executeMultiple succeed.
	msgSrv := tokenizationkeeper.NewMsgServerImpl(suite.TokenizationKeeper)
	_, err = msgSrv.SetManager(suite.Ctx, &tokenizationtypes.MsgSetManager{
		Creator:      suite.Alice.String(),
		CollectionId: suite.CollectionId,
		Manager:      reverterAcc,
	})
	suite.Require().NoError(err)
	_, err = msgSrv.TransferTokens(suite.Ctx, &tokenizationtypes.MsgTransferTokens{
		Creator:      suite.Alice.String(),
		CollectionId: suite.CollectionId,
		Transfers: []*tokenizationtypes.Transfer{{
			From:        suite.Alice.String(),
			ToAddresses: []string{reverterAcc},
			Balances: []*tokenizationtypes.Balance{{
				Amount:         sdkmath.NewUint(15),
				TokenIds:       []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(5)}},
				OwnershipTimes: []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1_000_000)}},
			}},
		}},
	})
	suite.Require().NoError(err)
	_, err = msgSrv.UpdateUserApprovals(suite.Ctx, &tokenizationtypes.MsgUpdateUserApprovals{
		Creator:      reverterAcc,
		CollectionId: suite.CollectionId,
		UpdateAutoApproveSelfInitiatedOutgoingTransfers: true,
		AutoApproveSelfInitiatedOutgoingTransfers:       true,
	})
	suite.Require().NoError(err)

	_, recipBEVM, recipBAcc := helpers.CreateEVMAccount()
	succeedingBatchInput, err := suite.Precompile.ABI.Pack(tokenization.ExecuteMultipleMethod, []batchTuple{
		{
			MessageType: tokenization.SetCustomDataMethod,
			MsgJson:     fmt.Sprintf(`{"collectionId":%q,"customData":"should-rollback-b"}`, suite.CollectionId),
		},
		{
			MessageType: tokenization.TransferTokensMethod,
			MsgJson: fmt.Sprintf(
				`{"collectionId":%q,"transfers":[{"from":%q,"toAddresses":[%q],"balances":[{"amount":"7","tokenIds":[{"start":"1","end":"1"}],"ownershipTimes":[{"start":"1","end":"1000"}]}]}]}`,
				suite.CollectionId, reverterAddr.Hex(), recipBEVM.Hex()),
		},
	})
	suite.Require().NoError(err)

	hashBeforeB := suite.tokStoreHash()
	statsBeforeB, err := suite.TokenizationKeeper.GetCollectionStats(suite.Ctx, &tokenizationtypes.QueryGetCollectionStatsRequest{CollectionId: suite.CollectionId.String()})
	suite.Require().NoError(err)

	respB, err := suite.execTx(&reverterAddr, succeedingBatchInput, big.NewInt(0), 3_000_000)
	suite.Require().NoError(err)
	suite.Require().NotEmpty(respB.VmError, "outer CallThenRevert must revert")
	suite.Require().Len(respB.Ret, 32)
	suite.Equal(byte(1), respB.Ret[31], "inner executeMultiple must have succeeded before outer REVERT")

	suite.Equal(hashBeforeB, suite.tokStoreHash(), "outer EVM REVERT must roll back committed nested executeMultiple snapshot")
	statsAfterB, err := suite.TokenizationKeeper.GetCollectionStats(suite.Ctx, &tokenizationtypes.QueryGetCollectionStatsRequest{CollectionId: suite.CollectionId.String()})
	suite.Require().NoError(err)
	suite.Equal(statsBeforeB.Stats.HolderCount, statsAfterB.Stats.HolderCount, "holder count must not drift after outer EVM REVERT of executeMultiple")
	balRecipB, err := suite.TokenizationKeeper.GetBalanceForToken(suite.Ctx, &tokenizationtypes.QueryGetBalanceForTokenRequest{
		CollectionId: suite.CollectionId.String(), Address: recipBAcc.String(), TokenId: "1", Time: "100",
	})
	suite.Require().NoError(err)
	suite.Equal("0", balRecipB.Balance)
	colAfterB, found := suite.TokenizationKeeper.GetCollectionFromStore(suite.Ctx, suite.CollectionId)
	suite.Require().True(found)
	suite.Equal("initial-batch-custom", colAfterB.CustomData)
}

// TestStateDBAndKVStoreReconciliationWithAliasesAndPrecompile verifies that combining
// EVM value transfer (dirtying StateDB), 0x...1001 wrapping into badges:<id>:wrap +
// native token transfer, 0x...1003 SendManager native + wrapped denom transfer, and a
// caught failing 0x...1001 subcall in ONE EVM transaction maintains complete StateDB <-> KVStore parity.
func (suite *PrecompileStaticCallRevertSuite) TestStateDBAndKVStoreReconciliationWithAliasesAndPrecompile() {
	tokAddr := common.HexToAddress(tokenization.TokenizationPrecompileAddress)
	smAddr := common.HexToAddress(sendmanagerprecompile.SendManagerPrecompileAddress)
	denom := evmtypes.GetEVMCoinDenom()

	// Fund Alice with ubadge so she can send msg.value.
	suite.Require().NoError(helpers.FundEVMAccount(suite.Ctx, suite.BankKeeper, suite.Alice, sdk.NewCoins(sdk.NewInt64Coin(denom, 1_000_000))))
	_, charlieEVM, charlieAcc := helpers.CreateEVMAccount()

	// Create a collection with a wrapper path badges:<id>:evmwrap managed by the upcoming orchestrator.
	orchNonce := suite.getNonce(suite.AliceEVM)
	predictedOrch := crypto.CreateAddress(suite.AliceEVM, orchNonce)
	orchAcc := sdk.AccAddress(predictedOrch.Bytes())
	wrapperAddr := tokenizationkeeper.MustGenerateWrapperPathAddress("evmwrap")
	full := []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
	one := []*tokenizationtypes.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}

	msgSrv := tokenizationkeeper.NewMsgServerImpl(suite.TokenizationKeeper)
	cResp, err := msgSrv.UniversalUpdateCollection(suite.Ctx, &tokenizationtypes.MsgUniversalUpdateCollection{
		Creator:             orchAcc.String(),
		CollectionId:        sdkmath.ZeroUint(),
		UpdateValidTokenIds: true,
		ValidTokenIds:       one,
		UpdateManager:       true,
		Manager:             orchAcc.String(),
		DefaultBalances: &tokenizationtypes.UserBalanceStore{
			Balances: []*tokenizationtypes.Balance{},
			AutoApproveSelfInitiatedOutgoingTransfers: true,
			AutoApproveSelfInitiatedIncomingTransfers: true,
			AutoApproveAllIncomingTransfers:           true,
		},
		UpdateCollectionApprovals: true,
		CollectionApprovals: []*tokenizationtypes.CollectionApproval{
			{
				ApprovalId: "mint", FromListId: "Mint", ToListId: "AllWithoutMint", InitiatedByListId: "AllWithoutMint",
				TransferTimes: full, TokenIds: one, OwnershipTimes: full,
				ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{OverridesFromOutgoingApprovals: true, OverridesToIncomingApprovals: true},
			},
			{
				ApprovalId: "wrap", FromListId: "AllWithoutMint", ToListId: wrapperAddr, InitiatedByListId: "AllWithoutMint",
				TransferTimes: full, TokenIds: one, OwnershipTimes: full,
				ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{AllowSpecialWrapping: true, MustPrioritize: true, OverridesFromOutgoingApprovals: true, OverridesToIncomingApprovals: true},
			},
			{
				ApprovalId: "xfer", FromListId: "AllWithoutMint", ToListId: "AllWithoutMint", InitiatedByListId: "AllWithoutMint",
				TransferTimes: full, TokenIds: one, OwnershipTimes: full,
				ApprovalCriteria: &tokenizationtypes.ApprovalCriteria{OverridesFromOutgoingApprovals: true, OverridesToIncomingApprovals: true},
			},
		},
		CosmosCoinWrapperPathsToAdd: []*tokenizationtypes.CosmosCoinWrapperPathAddObject{{
			Denom: "evmwrap",
			Conversion: &tokenizationtypes.ConversionWithoutDenom{
				SideA: &tokenizationtypes.ConversionSideA{Amount: sdkmath.NewUint(1)},
				SideB: []*tokenizationtypes.Balance{{Amount: sdkmath.NewUint(1), TokenIds: one, OwnershipTimes: full}},
			},
			Symbol:     "EVW",
			DenomUnits: []*tokenizationtypes.DenomUnit{{Decimals: sdkmath.NewUint(6), Symbol: "evmwrap", IsDefaultDisplay: true}},
		}},
	})
	suite.Require().NoError(err)
	colID := cResp.CollectionId
	wrapDenom := tokenizationkeeper.WrappedDenomPrefix + colID.String() + ":evmwrap"

	// Mint 1000 tokens to predictedOrch.
	_, err = msgSrv.TransferTokens(suite.Ctx, &tokenizationtypes.MsgTransferTokens{
		Creator: orchAcc.String(), CollectionId: colID,
		Transfers: []*tokenizationtypes.Transfer{{
			From: "Mint", ToAddresses: []string{orchAcc.String()},
			Balances: []*tokenizationtypes.Balance{{Amount: sdkmath.NewUint(1000), TokenIds: one, OwnershipTimes: full}},
		}},
	})
	suite.Require().NoError(err)

	// Build 4 subcalls for a single EVM tx:
	//  0) 0x1001 transferTokens: wrap 300 tokens -> badges:<id>:evmwrap AND send 100 native tokens -> Bob (succeeds)
	//  1) 0x1001 transferTokens: attempt impossible 999999 transfer (fails, caught!)
	//  2) 0x1003 send: transfer 200 ubadge (from msg.value) + 120 badges:<id>:evmwrap from orchestrator -> Charlie (succeeds)
	//  3) 0x1001 setCustomData: update collection customData (succeeds)
	xferMethod := suite.Precompile.ABI.Methods[tokenization.TransferTokensMethod]
	pay0, err := helpers.PackMethodWithJSON(&xferMethod, fmt.Sprintf(
		`{"collectionId":%q,"transfers":[`+
			`{"from":%q,"toAddresses":[%q],"balances":[{"amount":"300","tokenIds":[{"start":"1","end":"1"}],"ownershipTimes":[{"start":"1","end":"18446744073709551615"}]}],"prioritizedApprovals":[{"approvalId":"wrap","approvalLevel":"collection","approverAddress":"","version":"0"}]},`+
			`{"from":%q,"toAddresses":[%q],"balances":[{"amount":"100","tokenIds":[{"start":"1","end":"1"}],"ownershipTimes":[{"start":"1","end":"18446744073709551615"}]}]}`+
			`]}`,
		colID, predictedOrch.Hex(), wrapperAddr, predictedOrch.Hex(), suite.BobEVM.Hex()))
	suite.Require().NoError(err)

	pay1, err := helpers.PackMethodWithJSON(&xferMethod, fmt.Sprintf(
		`{"collectionId":%q,"transfers":[{"from":%q,"toAddresses":[%q],"balances":[{"amount":"999999","tokenIds":[{"start":"1","end":"1"}],"ownershipTimes":[{"start":"1","end":"1000"}]}]}]}`,
		colID, predictedOrch.Hex(), charlieEVM.Hex()))
	suite.Require().NoError(err)

	// Cosmos sdk.Coins must be sorted alphabetically by denom ("badges:..." < "ubadge").
	pay2, err := sendmanagerprecompile.ABI.Pack(sendmanagerprecompile.SendMethod, fmt.Sprintf(
		`{"to_address":%q,"amount":[{"denom":%q,"amount":"120"},{"denom":%q,"amount":"200"}]}`,
		charlieEVM.Hex(), wrapDenom, denom))
	suite.Require().NoError(err)

	cdMethod := suite.Precompile.ABI.Methods[tokenization.SetCustomDataMethod]
	pay3, err := helpers.PackMethodWithJSON(&cdMethod, fmt.Sprintf(
		`{"collectionId":%q,"customData":"reconciled-ok"}`, colID))
	suite.Require().NoError(err)

	off0 := uint16(0)
	off1 := off0 + uint16(len(pay0))
	off2 := off1 + uint16(len(pay1))
	off3 := off2 + uint16(len(pay2))
	calldata := append(append(append(append([]byte(nil), pay0...), pay1...), pay2...), pay3...)

	orchAddr := suite.deployContract(buildPayableOrchestratorInitCode([]evmSubcall{
		{target: tokAddr, offset: off0, length: uint16(len(pay0))},
		{target: tokAddr, offset: off1, length: uint16(len(pay1))},
		{target: smAddr, offset: off2, length: uint16(len(pay2))},
		{target: tokAddr, offset: off3, length: uint16(len(pay3))},
	}))
	suite.Require().Equal(predictedOrch, orchAddr)

	// Send 500 ubadge (in 18-decimal wei = 500 * 1e9) as msg.value to dirty StateDB balances!
	weiPerUbadge := big.NewInt(1_000_000_000)
	msgValueWei := new(big.Int).Mul(big.NewInt(500), weiPerUbadge)
	resp, err := suite.execTx(&orchAddr, calldata, msgValueWei, 3_000_000)
	suite.Require().NoError(err)
	suite.Require().Empty(resp.VmError, "orchestrator tx must succeed: %s", resp.VmError)

	// 1. Verify exact subcall storage outcomes: [0]=1, [1]=0 (caught), [2]=1, [3]=1.
	suite.Equal(common.BigToHash(big.NewInt(1)), suite.EVMKeeper.GetState(suite.Ctx, orchAddr, common.BigToHash(big.NewInt(0))))
	suite.Equal(common.BigToHash(big.NewInt(0)), suite.EVMKeeper.GetState(suite.Ctx, orchAddr, common.BigToHash(big.NewInt(1))))
	suite.Equal(common.BigToHash(big.NewInt(1)), suite.EVMKeeper.GetState(suite.Ctx, orchAddr, common.BigToHash(big.NewInt(2))))
	suite.Equal(common.BigToHash(big.NewInt(1)), suite.EVMKeeper.GetState(suite.Ctx, orchAddr, common.BigToHash(big.NewInt(3))))

	// 2. Verify bank native ubadge + wrapped badges: balances (zero StateDB overwrite!).
	suite.Equal(sdkmath.NewInt(300), suite.BankKeeper.GetBalance(suite.Ctx, orchAcc, denom).Amount, "orchestrator must retain 500 - 200 = 300 ubadge")
	suite.Equal(sdkmath.NewInt(200), suite.BankKeeper.GetBalance(suite.Ctx, charlieAcc, denom).Amount, "charlie must receive 200 ubadge")
	suite.Equal(sdkmath.NewInt(180), suite.BankKeeper.GetBalance(suite.Ctx, orchAcc, wrapDenom).Amount, "orchestrator must retain 300 - 120 = 180 wrapped badges:")
	suite.Equal(sdkmath.NewInt(120), suite.BankKeeper.GetBalance(suite.Ctx, charlieAcc, wrapDenom).Amount, "charlie must receive 120 wrapped badges:")

	// 3. Verify EVM Keeper balance view matches Cosmos bank exactly for orchestrator & charlie.
	orchEvmBal, err := suite.EVMKeeper.Balance(suite.Ctx, &evmtypes.QueryBalanceRequest{Address: orchAddr.Hex()})
	suite.Require().NoError(err)
	suite.Equal(new(big.Int).Mul(big.NewInt(300), weiPerUbadge).String(), orchEvmBal.Balance)
	charlieEvmBal, err := suite.EVMKeeper.Balance(suite.Ctx, &evmtypes.QueryBalanceRequest{Address: charlieEVM.Hex()})
	suite.Require().NoError(err)
	suite.Equal(new(big.Int).Mul(big.NewInt(200), weiPerUbadge).String(), charlieEvmBal.Balance)

	// 4. Verify x/tokenization balances + customData + holder counts are consistent.
	orchTok, err := suite.TokenizationKeeper.GetBalanceForToken(suite.Ctx, &tokenizationtypes.QueryGetBalanceForTokenRequest{
		CollectionId: colID.String(), Address: orchAcc.String(), TokenId: "1", Time: "100",
	})
	suite.Require().NoError(err)
	suite.Equal("600", orchTok.Balance, "orchestrator must hold 1000 - 300 wrapped - 100 sent = 600")

	bobTok, err := suite.TokenizationKeeper.GetBalanceForToken(suite.Ctx, &tokenizationtypes.QueryGetBalanceForTokenRequest{
		CollectionId: colID.String(), Address: suite.Bob.String(), TokenId: "1", Time: "100",
	})
	suite.Require().NoError(err)
	suite.Equal("100", bobTok.Balance, "bob must hold 100")

	charlieTok, err := suite.TokenizationKeeper.GetBalanceForToken(suite.Ctx, &tokenizationtypes.QueryGetBalanceForTokenRequest{
		CollectionId: colID.String(), Address: charlieAcc.String(), TokenId: "1", Time: "100",
	})
	suite.Require().NoError(err)
	suite.Equal("0", charlieTok.Balance, "charlie must hold 0 native tokens (failing subcall 1 rolled back)")

	colAfter, found := suite.TokenizationKeeper.GetCollectionFromStore(suite.Ctx, colID)
	suite.Require().True(found)
	suite.Equal("reconciled-ok", colAfter.CustomData)
}
