package app

import (
	"fmt"
	"runtime"

	"github.com/cosmos/cosmos-sdk/baseapp/txnrunner"
	servertypes "github.com/cosmos/cosmos-sdk/server/types"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	vmrunner "github.com/cosmos/evm/x/vm/runner"
	evmtypes "github.com/cosmos/evm/x/vm/types"
)

// EVMParallelExecutionFlag opts a node into block-STM parallel block execution.
//
// Off by default, and deliberately so — see configureTxRunner.
const EVMParallelExecutionFlag = "evm.parallel-execution"

// configureTxRunner installs the EVM block tx runner.
//
// Installing *a* runner is required for correctness, not performance. In
// cosmos/evm v0.6 the StateDB numbered logs block-globally during execution:
//
//	log.Index = s.txConfig.LogIndex + uint(len(s.logs))
//
// v0.7 changed that to per-transaction numbering restarting at 0 for every tx,
// and moved block-global renumbering into evmtypes.PatchTxResponses, which only
// runs if a runner is installed. baseapp silently falls back to a bare
// DefaultRunner when none is, so blocks execute and everything looks healthy
// while every tx in the block reports logIndex from 0 — colliding on
// (blockHash, logIndex), the uniqueness key every indexer and explorer uses.
// PatchTxResponses rewrites res.Data and res.Events, so it feeds
// LastResultsHash and could not be corrected without another coordinated
// upgrade. app/evm_log_index_test.go pins this.
//
// The runner *choice* is the open question (BB-8). The sequential DefaultRunner
// is the default here, and switching to block-STM is opt-in per node via
// --evm.parallel-execution. That asymmetry is deliberate:
//
//   - Parallel execution across this chain's custom modules (x/tokenization,
//     x/gamm, x/poolmanager, x/sendmanager, x/custom-hooks) and their
//     precompiles, which share state, is a real determinism risk. block-STM's
//     conflict detection is only as good as the store-key surface it sees, and
//     a precompile reaching state outside that surface produces a conflict it
//     cannot detect — which shows up as a consensus fault, not a test failure.
//   - Execution order is consensus-critical. A flag that changes it must not be
//     set per-node in production: two validators disagreeing on this flag is a
//     chain halt. It exists so the option can be measured on an isolated
//     devnet, not so operators can tune it.
//   - Adopting block-STM forecloses enabling the block gas meter: baseapp's
//     SetBlockSTMTxRunner panics when handed an *STMRunner while the meter is
//     on. configureTxRunner keeps the block gas meter enabled for the default
//     sequential DefaultRunner and disables it only in the opt-in block-STM
//     branch.
func (app *App) configureTxRunner(appOpts servertypes.AppOptions) error {
	txDecoder := app.txConfig.TxDecoder()

	stmKeys := app.collectSTMStoreKeys()
	if err := validateSTMStoreKeys(app.GetStoreKeys(), stmKeys); err != nil {
		return fmt.Errorf("block-STM store key sanity check failed: %w", err)
	}
	app.stmStoreKeys = stmKeys

	if !parallelExecutionEnabled(appOpts) {
		// Explicitly enable the cumulative block gas meter for the default
		// sequential runner so FinalizeBlock enforces ConsensusParams.Block.MaxGas.
		app.BaseApp.SetDisableBlockGasMeter(false)
		vmrunner.SetRunner(app.BaseApp, txnrunner.NewDefaultRunner(txDecoder))
		return nil
	}

	// Parallel block-STM execution cannot share a mutable block gas meter;
	// disable it explicitly before installing STMRunner.
	app.BaseApp.SetDisableBlockGasMeter(true)

	if len(app.stmStoreKeys) == 0 {
		return fmt.Errorf(
			"%s is set but no store keys were collected; parallel execution cannot detect conflicts without them",
			EVMParallelExecutionFlag,
		)
	}

	workers := min(runtime.GOMAXPROCS(0), runtime.NumCPU())
	if workers < 1 {
		workers = 1
	}

	app.Logger().Warn(
		"EXPERIMENTAL: EVM parallel block execution (block-STM) is ENABLED — "+
			"block gas meter is explicitly disabled; execution order is consensus-critical "+
			"and every validator must agree on this setting",
		"flag", EVMParallelExecutionFlag,
		"workers", workers,
		"stores", len(app.stmStoreKeys),
	)

	vmrunner.SetRunner(app.BaseApp, txnrunner.NewSTMRunner(
		txDecoder,
		app.stmStoreKeys,
		workers,
		true, // estimate: pre-scan each tx's likely read/write set
		func(storetypes.MultiStore) string { return evmtypes.GetEVMCoinDenom() },
	))
	return nil
}

// collectSTMStoreKeys returns the complete store-key surface for block-STM:
// every mounted store key in app.GetStoreKeys() (including transient and memory
// stores such as customhooks_transient) plus EVM object stores mounted directly
// on BaseApp. Omitting any mounted store key would cause block-STM's map lookup
// to return zero and silently alias writes onto store index 0.
func (app *App) collectSTMStoreKeys() []storetypes.StoreKey {
	mounted := app.GetStoreKeys()
	keys := make([]storetypes.StoreKey, 0, len(mounted)+len(app.evmObjectKeys))
	seen := make(map[storetypes.StoreKey]struct{}, len(mounted)+len(app.evmObjectKeys))

	for _, k := range mounted {
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = struct{}{}
		keys = append(keys, k)
	}
	for _, k := range app.evmObjectKeys {
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = struct{}{}
		keys = append(keys, k)
	}
	return keys
}

// validateSTMStoreKeys verifies that every store key in mountedKeys is present
// in stmKeys so block-STM can never alias an omitted key to store index 0.
func validateSTMStoreKeys(mountedKeys, stmKeys []storetypes.StoreKey) error {
	present := make(map[storetypes.StoreKey]struct{}, len(stmKeys))
	for _, k := range stmKeys {
		present[k] = struct{}{}
	}
	for _, k := range mountedKeys {
		if _, ok := present[k]; !ok {
			return fmt.Errorf("mounted store key %q (%T) is missing from STM runner store keys", k.Name(), k)
		}
	}
	return nil
}

// STMStoreKeys returns a copy of the complete store-key list configured for the
// block-STM runner.
func (app *App) STMStoreKeys() []storetypes.StoreKey {
	out := make([]storetypes.StoreKey, len(app.stmStoreKeys))
	copy(out, app.stmStoreKeys)
	return out
}

func parallelExecutionEnabled(appOpts servertypes.AppOptions) bool {
	if appOpts == nil {
		return false
	}
	v := appOpts.Get(EVMParallelExecutionFlag)
	if v == nil {
		return false
	}
	enabled, ok := v.(bool)
	return ok && enabled
}
