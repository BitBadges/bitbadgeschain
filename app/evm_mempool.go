package app

import (
	errorsmod "cosmossdk.io/errors"
	"cosmossdk.io/log/v2"
	abci "github.com/cometbft/cometbft/abci/types"
	"github.com/cosmos/cosmos-sdk/baseapp"
	servertypes "github.com/cosmos/cosmos-sdk/server/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	"github.com/cosmos/cosmos-sdk/x/authz"

	evmmempool "github.com/cosmos/evm/mempool"
	"github.com/cosmos/evm/server"
	evmtypes "github.com/cosmos/evm/x/vm/types"
)

// maxEthTxAuthzNestingDepth caps authz MsgExec recursion during decode-time
// MsgEthereumTx payload validation, matching AuthzLimiterDecorator.
const maxEthTxAuthzNestingDepth = 7

// configureEVMMempool sets up the EVM mempool and related handlers using app options.
// This is an advanced configuration - only needed if JSON-RPC is enabled.
// The mempool is NOT created automatically - the app must create it.
//
// cosmos/evm v0.7 removed NewExperimentalEVMMempool and the hand-rolled
// EVMMempoolConfig. The mempool is now built from server.ResolveMempoolConfig
// and driven through explicit Insert/Reap/CheckTx handlers on BaseApp, which
// requires `mempool.type = "app"` in config.toml to take effect.
func (app *App) configureEVMMempool(appOpts servertypes.AppOptions, logger log.Logger) error {
	if evmtypes.GetChainConfig() == nil {
		logger.Debug("evm chain config is not set, skipping mempool configuration")
		return nil
	}

	// NOTE: this deliberately does NOT gate on json-rpc.enable.
	//
	// Whether the EVM mempool is active is decided by app.toml's
	// mempool.max-txs, and cosmos/evm enforces that it agree with config.toml's
	// mempool.type (see server/config.ValidateCrossConfig). JSON-RPC is not part
	// of that contract.
	//
	// Gating here on json-rpc.enable broke the default configuration: the
	// cross-config check saw the EVM mempool as enabled and required
	// mempool.type = "app", but this function returned before installing any of
	// the handlers. CometBFT then routed to an app mempool with no ReapTxs
	// handler, so the node logged "ReapTxs handler not set" on every block and
	// could never include a transaction — while still producing empty blocks,
	// so it looked healthy.
	//
	// The cosmosPoolMaxTx < 0 check below is the correct gate and mirrors
	// upstream's own condition exactly.
	mpConfig := server.ResolveMempoolConfig(app.BaseApp.AnteHandler(), appOpts, logger)

	cosmosPoolMaxTx := server.GetCosmosPoolMaxTx(appOpts, logger)
	if cosmosPoolMaxTx < 0 {
		logger.Debug("app-side mempool is disabled, skipping evm mempool configuration")
		return nil
	}

	if err := server.ValidateReapBounds(appOpts, mpConfig.BlockGasLimit); err != nil {
		return err
	}

	txEncoder := evmmempool.NewTxEncoder(app.txConfig)
	evmRechecker := evmmempool.NewTxRechecker(mpConfig.AnteHandler, txEncoder)
	cosmosAnteHandler := wrapAnteWithTxBytes(mpConfig.AnteHandler, app.txConfig.TxEncoder())
	cosmosRechecker := evmmempool.NewTxRechecker(cosmosAnteHandler, txEncoder)
	checkTxTimeout := server.GetMempoolCheckTxTimeout(appOpts, logger)

	mempool := evmmempool.NewMempool(
		app.CreateQueryContext,
		logger,
		app.EVMKeeper,
		app.FeeMarketKeeper,
		app.txConfig,
		evmRechecker,
		cosmosRechecker,
		mpConfig,
		cosmosPoolMaxTx,
	)
	app.EVMMempool = mempool

	safeTxDecoder := safeEVMMempoolTxDecoder(app.TxDecode)
	abciProposalHandler := baseapp.NewDefaultProposalHandler(mempool, safeProposalTxVerifier{
		BaseApp:   app.BaseApp,
		txDecoder: safeTxDecoder,
	})
	app.SetPrepareProposal(abciProposalHandler.PrepareProposalHandler())
	app.SetProcessProposal(app.newProcessProposalHandler())
	app.SetInsertTxHandler(mempool.NewInsertTxHandler(safeTxDecoder))
	app.SetReapTxsHandler(mempool.NewReapTxsHandler())
	app.SetCheckTxHandler(mempool.NewCheckTxHandler(safeTxDecoder, checkTxTimeout))
	app.SetMempool(mempool)

	// v0.7 removed the VM keeper's end-blocker notification; the mempool is
	// told about new blocks here instead when no event bus is wired up.
	app.SetPrepareCheckStater(func(_ sdk.Context) {
		if !mempool.HasEventBus() {
			mempool.NotifyNewBlock()
		}
	})

	return nil
}

// newProcessProposalHandler returns a validating ABCI ProcessProposal handler
// that runs unconditionally regardless of whether the app-side mempool is
// enabled. It mirrors BaseApp's default ProcessProposal validation loop without
// the NoOpMempool bypass so every validator enforces identical tx validation
// and ConsensusParams.Block.MaxGas limits.
func (app *App) newProcessProposalHandler() sdk.ProcessProposalHandler {
	verifier := safeProposalTxVerifier{
		BaseApp:   app.BaseApp,
		txDecoder: safeEVMMempoolTxDecoder(app.TxDecode),
	}

	return func(ctx sdk.Context, req *abci.RequestProcessProposal) (*abci.ResponseProcessProposal, error) {
		var totalTxGas uint64

		var maxBlockGas int64
		if b := ctx.ConsensusParams().Block; b != nil {
			maxBlockGas = b.MaxGas
		}

		for _, txBytes := range req.Txs {
			tx, gasWanted, err := verifier.ProcessProposalVerifyTx(txBytes)
			if err != nil {
				return &abci.ResponseProcessProposal{Status: abci.ResponseProcessProposal_REJECT}, nil
			}

			if maxBlockGas > 0 {
				txGas := proposalTxGas(tx, gasWanted)
				if txGas > uint64(maxBlockGas) || totalTxGas > uint64(maxBlockGas)-txGas {
					return &abci.ResponseProcessProposal{Status: abci.ResponseProcessProposal_REJECT}, nil
				}
				totalTxGas += txGas
			}
		}

		return &abci.ResponseProcessProposal{Status: abci.ResponseProcessProposal_ACCEPT}, nil
	}
}

// proposalTxGas returns the gas to account against ConsensusParams.Block.MaxGas
// for a proposed transaction, preferring ante-reported gasWanted and falling
// back to the transaction's declared gas limit.
func proposalTxGas(tx sdk.Tx, gasWanted uint64) uint64 {
	if gasWanted > 0 {
		return gasWanted
	}
	if gasTx, ok := tx.(sdk.GasTx); ok {
		return gasTx.GetGas()
	}
	return 0
}

// safeProposalTxVerifier wraps BaseApp with safeTxDecoder so proposal decoding
// and verification validate decoded payloads once without a redundant second
// protobuf decode.
type safeProposalTxVerifier struct {
	*baseapp.BaseApp
	txDecoder sdk.TxDecoder
}

func (v safeProposalTxVerifier) TxDecode(txBz []byte) (sdk.Tx, error) {
	return v.txDecoder(txBz)
}

func (v safeProposalTxVerifier) ProcessProposalVerifyTx(txBz []byte) (sdk.Tx, uint64, error) {
	tx, err := v.txDecoder(txBz)
	if err != nil {
		return nil, 0, err
	}

	gInfo, _, _, err := v.BaseApp.RunTx(sdk.ExecModeProcessProposal, txBz, tx, -1, nil, nil)
	if err != nil {
		return nil, 0, err
	}

	return tx, gInfo.GasWanted, nil
}

// safeEVMMempoolTxDecoder wraps txDecoder to reject any decoded transaction
// containing an empty MsgEthereumTx payload (including nested inside authz
// MsgExec) or an unsupported/malformed signer public key before mempool or
// proposal handlers inspect the transaction.
func safeEVMMempoolTxDecoder(txDecoder sdk.TxDecoder) sdk.TxDecoder {
	return func(txBytes []byte) (sdk.Tx, error) {
		tx, err := txDecoder(txBytes)
		if err != nil {
			return nil, err
		}
		if err := validateEthTxPayloads(tx); err != nil {
			return nil, err
		}
		if err := validateTxPubKeys(tx); err != nil {
			return nil, err
		}
		return tx, nil
	}
}

// validateEthTxPayloads verifies that every MsgEthereumTx in tx (including
// messages nested inside authz MsgExec) carries a non-nil raw Ethereum
// transaction payload.
func validateEthTxPayloads(tx sdk.Tx) error {
	if tx == nil {
		return errorsmod.Wrap(sdkerrors.ErrInvalidRequest, "nil transaction")
	}
	return validateEthTxMsgs(tx.GetMsgs(), 1)
}

func validateEthTxMsgs(msgs []sdk.Msg, depth int) error {
	if depth >= maxEthTxAuthzNestingDepth {
		return errorsmod.Wrapf(
			sdkerrors.ErrInvalidRequest,
			"authz MsgExec nesting depth %d exceeds limit %d",
			depth,
			maxEthTxAuthzNestingDepth,
		)
	}
	for _, msg := range msgs {
		switch m := msg.(type) {
		case *evmtypes.MsgEthereumTx:
			if m == nil || m.Raw.Transaction == nil || m.AsTransaction() == nil {
				return errorsmod.Wrap(sdkerrors.ErrInvalidRequest, "empty ethereum transaction payload")
			}
		case *authz.MsgExec:
			if m == nil {
				continue
			}
			innerMsgs, err := m.GetMessages()
			if err != nil {
				return errorsmod.Wrap(sdkerrors.ErrInvalidRequest, err.Error())
			}
			if err := validateEthTxMsgs(innerMsgs, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

// wrapAnteWithTxBytes ensures ctx.TxBytes() is populated before delegating to
// anteHandler so ConsumeGasForTxSizeDecorator charges accurate tx-size gas
// during CheckTx, InsertTx, and mempool rechecks of Cosmos transactions.
func wrapAnteWithTxBytes(anteHandler sdk.AnteHandler, txEncoder sdk.TxEncoder) sdk.AnteHandler {
	return func(ctx sdk.Context, tx sdk.Tx, simulate bool) (sdk.Context, error) {
		if len(ctx.TxBytes()) == 0 && txEncoder != nil {
			bz, err := txEncoder(tx)
			if err != nil {
				return ctx, err
			}
			ctx = ctx.WithTxBytes(bz)
		}
		return anteHandler(ctx, tx, simulate)
	}
}
