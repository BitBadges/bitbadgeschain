package app

import (
	"math/big"
	"slices"
	"testing"

	sdk "github.com/cosmos/cosmos-sdk/types"
	ethcommon "github.com/ethereum/go-ethereum/common"
	ethtypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/stretchr/testify/require"
)

// TestActiveStaticPrecompilesMatchRegisteredInstances verifies that after
// EnableAllPrecompiles(ctx):
//  1. Every address in ActiveStaticPrecompiles resolves via
//     EVMKeeper.GetStaticPrecompileInstance to a non-nil instance.
//  2. Calling every active static precompile via a signed EVM transaction
//     completes cleanly without panicking.
//  3. Unregistered addresses (including 0x0803) are excluded from
//     ActiveStaticPrecompiles while remaining blocked from bank sends, and
//     enabling unregistered addresses is filtered out.
func TestActiveStaticPrecompilesMatchRegisteredInstances(t *testing.T) {
	bbApp := Setup(false)
	ctx := bbApp.NewContext(false)

	// Enabling twice confirms idempotency.
	require.NoError(t, bbApp.EnableAllPrecompiles(ctx))
	require.NoError(t, bbApp.EnableAllPrecompiles(ctx))

	vestingAddr := ethcommon.HexToAddress("0x0000000000000000000000000000000000000803")
	unregisteredCustom := ethcommon.HexToAddress("0x0000000000000000000000000000000000001099")

	// Attempting to enable unregistered addresses must not add them to ActiveStaticPrecompiles.
	require.NoError(t, bbApp.enableRegisteredStaticPrecompiles(ctx, vestingAddr, unregisteredCustom))

	params := bbApp.EVMKeeper.GetParams(ctx)
	require.NotEmpty(t, params.ActiveStaticPrecompiles)
	require.False(t, slices.Contains(params.ActiveStaticPrecompiles, vestingAddr.Hex()),
		"unregistered address 0x0803 must not be written into ActiveStaticPrecompiles")
	require.False(t, slices.Contains(params.ActiveStaticPrecompiles, unregisteredCustom.Hex()),
		"unregistered address must not be written into ActiveStaticPrecompiles")

	// 0x0803 must remain blocked from bank sends via GetBlockedPrecompileAddresses().
	require.True(t, slices.Contains(GetBlockedPrecompileAddresses(), vestingAddr),
		"0x0803 must remain in GetBlockedPrecompileAddresses()")
	require.True(t, bbApp.BankKeeper.BlockedAddr(sdk.AccAddress(vestingAddr.Bytes())),
		"0x0803 must remain blocked in BankKeeper")

	// Every active static precompile address must resolve to a registered instance.
	for _, hexAddr := range params.ActiveStaticPrecompiles {
		addr := ethcommon.HexToAddress(hexAddr)
		var (
			instance interface{}
			found    bool
			err      error
		)
		require.NotPanics(t, func() {
			instance, found, err = bbApp.EVMKeeper.GetStaticPrecompileInstance(&params, addr)
		}, "GetStaticPrecompileInstance must not panic for active precompile %s", hexAddr)
		require.NoError(t, err, "GetStaticPrecompileInstance error for %s", hexAddr)
		require.True(t, found, "active precompile %s must be found", hexAddr)
		require.NotNil(t, instance, "active precompile %s instance must be non-nil", hexAddr)
	}

	// Drive a signed EVM call to every active static precompile plus 0x0803 to confirm
	// none of them panic during block execution.
	key, from := newFundedEVMAccount(t, bbApp, ctx)
	targets := make([]ethcommon.Address, 0, len(params.ActiveStaticPrecompiles)+1)
	for _, hexAddr := range params.ActiveStaticPrecompiles {
		targets = append(targets, ethcommon.HexToAddress(hexAddr))
	}
	targets = append(targets, vestingAddr)

	calldata := []byte{0xde, 0xad, 0xbe, 0xef}
	for _, target := range targets {
		nonce := nonceOf(t, bbApp, from)
		tx, err := ethtypes.SignTx(
			ethtypes.NewTransaction(nonce, target, big.NewInt(0), 500_000, testGasPrice, calldata),
			ethtypes.NewEIP155Signer(evmChainID(t)),
			key,
		)
		require.NoError(t, err)
		var resCode uint32
		require.NotPanics(t, func() {
			results := deliverBlock(t, bbApp, bbApp.LastBlockHeight()+1, from, tx)
			require.Len(t, results, 1)
			resCode = results[0].Code
		}, "EVM call to %s must not panic", target.Hex())
		require.Equal(t, uint32(0), resCode, "Cosmos tx wrapper for call to %s should succeed", target.Hex())
	}
}
