package app

import (
	"context"
	"testing"

	"cosmossdk.io/log/v2"
	abci "github.com/cometbft/cometbft/abci/types"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	"github.com/cosmos/cosmos-sdk/baseapp/txnrunner"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	evmtypes "github.com/cosmos/evm/x/vm/types"
	"github.com/stretchr/testify/require"

	customhookstypes "github.com/bitbadges/bitbadgeschain/x/custom-hooks/types"
)

// TestSTMStoreKeysIncludeAllMountedStores verifies CHAIN-C5:
//   - Every store key in app.GetStoreKeys() (including customhooks_transient) is
//     present in app.STMStoreKeys().
//   - evmNonTransientKeys remains strictly non-transient for evmkeeper.NewKeeper.
//   - validateSTMStoreKeys rejects an incomplete store-key slice.
func TestSTMStoreKeysIncludeAllMountedStores(t *testing.T) {
	app := SetupWithAppOptions(false, parallelOpts())

	stmKeys := app.STMStoreKeys()
	require.NotEmpty(t, stmKeys)

	// Startup sanity check must pass for the configured keys.
	require.NoError(t, validateSTMStoreKeys(app.GetStoreKeys(), stmKeys))

	// customhooks_transient MUST be in stmKeys, and MUST NOT be in evmNonTransientKeys.
	require.Contains(t, stmKeys, storetypes.StoreKey(customhookstypes.TransientStoreKey),
		"STM runner must include customhookstypes.TransientStoreKey")
	require.NotContains(t, app.evmNonTransientKeys, storetypes.StoreKey(customhookstypes.TransientStoreKey),
		"evmNonTransientKeys must continue excluding transient stores for evmkeeper snapshotter")

	// Startup sanity check must reject evmNonTransientKeys because it omits customhooks_transient.
	err := validateSTMStoreKeys(app.GetStoreKeys(), app.evmNonTransientKeys)
	require.Error(t, err)
	require.Contains(t, err.Error(), customhookstypes.TransientStoreKey.Name())
}

// TestSTMRunnerSetDeterministicErrorMatchesDefaultRunner verifies CHAIN-C5 at runtime:
// executing SetDeterministicError inside block-STM with app.STMStoreKeys() never
// leaks "deterministic_error" into store index 0 (or any KV store) and produces
// identical KV state to DefaultRunner.
func TestSTMRunnerSetDeterministicErrorMatchesDefaultRunner(t *testing.T) {
	app := SetupWithAppOptions(false, parallelOpts())

	stmKeys := app.STMStoreKeys()
	require.NotEmpty(t, stmKeys)

	noopDecoder := func(_ []byte) (sdk.Tx, error) { return nil, nil }
	coinDenomFn := func(storetypes.MultiStore) string { return evmtypes.GetEVMCoinDenom() }

	makeDeliverFn := func(fallbackMS storetypes.MultiStore) sdk.DeliverTxFunc {
		return func(_ []byte, _ sdk.Tx, ms storetypes.MultiStore, _ int, _ map[string]any) *abci.ExecTxResult {
			if ms == nil {
				// DefaultRunner passes nil ms, expecting the caller to use its block multistore.
				ms = fallbackMS
			}
			txCtx := sdk.NewContext(ms, cmtproto.Header{Height: 2}, false, log.NewNopLogger())
			customhookstypes.SetDeterministicError(txCtx, "simulated deterministic hook error")
			got, found := customhookstypes.GetDeterministicError(txCtx)
			if !found || got != "simulated deterministic hook error" {
				return &abci.ExecTxResult{Code: 1, Log: "transient store roundtrip failed"}
			}
			return &abci.ExecTxResult{Code: 0}
		}
	}

	txs := [][]byte{[]byte("tx-0"), []byte("tx-1")}

	// Run under STMRunner with the fixed complete store key slice.
	stmMS := app.CommitMultiStore().CacheMultiStore()
	stmRunner := txnrunner.NewSTMRunner(noopDecoder, stmKeys, 2, false, coinDenomFn)
	stmRes, err := stmRunner.Run(context.Background(), stmMS, txs, makeDeliverFn(stmMS))
	require.NoError(t, err)
	require.Len(t, stmRes, len(txs))
	for i, r := range stmRes {
		require.Equal(t, uint32(0), r.Code, "stm tx %d failed: %s", i, r.Log)
	}

	// Run under DefaultRunner for parity comparison.
	defMS := app.CommitMultiStore().CacheMultiStore()
	defRunner := txnrunner.NewDefaultRunner(noopDecoder)
	defRes, err := defRunner.Run(context.Background(), defMS, txs, makeDeliverFn(defMS))
	require.NoError(t, err)
	require.Len(t, defRes, len(txs))
	for i, r := range defRes {
		require.Equal(t, uint32(0), r.Code, "default tx %d failed: %s", i, r.Log)
	}

	// Verify store index 0 and EVERY KV store have zero leakage of DeterministicErrorKey
	// and match DefaultRunner state exactly.
	if kv0, ok := stmKeys[0].(*storetypes.KVStoreKey); ok {
		require.Nil(t, stmMS.GetKVStore(kv0).Get(customhookstypes.DeterministicErrorKey),
			"store index 0 (%s) must never receive deterministic_error under STMRunner", kv0.Name())
		require.Equal(t,
			defMS.GetKVStore(kv0).Get(customhookstypes.DeterministicErrorKey),
			stmMS.GetKVStore(kv0).Get(customhookstypes.DeterministicErrorKey),
		)
	}
	for _, k := range app.GetStoreKeys() {
		kvKey, ok := k.(*storetypes.KVStoreKey)
		if !ok {
			continue
		}
		stmVal := stmMS.GetKVStore(kvKey).Get(customhookstypes.DeterministicErrorKey)
		defVal := defMS.GetKVStore(kvKey).Get(customhookstypes.DeterministicErrorKey)
		require.Nil(t, stmVal, "KV store %q leaked deterministic_error under STMRunner", kvKey.Name())
		require.Equal(t, defVal, stmVal, "KV store %q diverged between STMRunner and DefaultRunner", kvKey.Name())
	}
}
