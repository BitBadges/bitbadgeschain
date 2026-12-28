package precompilehelpers

import (
	"crypto/ecdsa"
	"fmt"
	"math/big"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"

	evmkeeper "github.com/cosmos/evm/x/vm/keeper"
	evmtypes "github.com/cosmos/evm/x/vm/types"

	sdk "github.com/cosmos/cosmos-sdk/types"
	bankkeeper "github.com/cosmos/cosmos-sdk/x/bank/keeper"
)

// CreateEVMAccount creates an EVM account with a fresh ECDSA private key.
func CreateEVMAccount() (*ecdsa.PrivateKey, common.Address, sdk.AccAddress) {
	key, err := crypto.GenerateKey()
	if err != nil {
		panic(err)
	}
	addr := crypto.PubkeyToAddress(key.PublicKey)
	cosmosAddr := sdk.AccAddress(addr.Bytes())
	return key, addr, cosmosAddr
}

// FundEVMAccount mints and transfers native tokens for gas to addr.
func FundEVMAccount(ctx sdk.Context, bankKeeper bankkeeper.Keeper, addr sdk.AccAddress, amount sdk.Coins) error {
	if err := bankKeeper.MintCoins(ctx, "mint", amount); err != nil {
		return err
	}
	return bankKeeper.SendCoinsFromModuleToAccount(ctx, "mint", addr, amount)
}

// BuildEVMTransaction constructs and signs an EIP-155 EVM transaction.
// Pass nil for `to` to create a contract deployment transaction.
func BuildEVMTransaction(
	fromKey *ecdsa.PrivateKey,
	to *common.Address,
	data []byte,
	value *big.Int,
	gasLimit uint64,
	gasPrice *big.Int,
	nonce uint64,
	chainID *big.Int,
) (*types.Transaction, error) {
	var tx *types.Transaction
	if to == nil {
		tx = types.NewContractCreation(nonce, value, gasLimit, gasPrice, data)
	} else {
		tx = types.NewTransaction(nonce, *to, value, gasLimit, gasPrice, data)
	}
	return types.SignTx(tx, types.NewEIP155Signer(chainID), fromKey)
}

// ExecuteEVMTransaction executes a signed transaction via the EVM keeper.
// Handles the upstream cosmos/evm snapshot-revert panic when precompiles
// return an error with an empty snapshot stack by surfacing a VmError response.
func ExecuteEVMTransaction(
	ctx sdk.Context,
	evmKeeper *evmkeeper.Keeper,
	tx *types.Transaction,
) (*evmtypes.MsgEthereumTxResponse, error) {
	msg := &evmtypes.MsgEthereumTx{}
	msg.FromEthereumTx(tx)
	if sender, senderErr := types.LatestSignerForChainID(tx.ChainId()).Sender(tx); senderErr == nil {
		if len(msg.From) == 0 {
			msg.From = sender.Bytes()
		}
		evmKeeper.SetAnteVerifiedSender(ctx, msg.Hash(), sender)
	}

	var response *evmtypes.MsgEthereumTxResponse
	var err error

	func() {
		defer func() {
			if r := recover(); r != nil {
				errStr := fmt.Sprintf("%v", r)
				if strings.Contains(errStr, "snapshot index") && strings.Contains(errStr, "out of bound") {
					response = &evmtypes.MsgEthereumTxResponse{
						VmError: "snapshot revert error: " + errStr,
						Ret:     []byte{},
						GasUsed: 0,
					}
					err = nil
				} else {
					panic(r)
				}
			}
		}()

		response, err = evmKeeper.EthereumTx(ctx, msg)
	}()

	if response != nil && strings.Contains(response.VmError, "snapshot revert error") {
		return response, nil
	}

	if err != nil {
		errStr := err.Error()
		if strings.Contains(errStr, "snapshot index") && strings.Contains(errStr, "out of bound") {
			if response == nil {
				response = &evmtypes.MsgEthereumTxResponse{
					VmError: "snapshot revert error: " + errStr,
					Ret:     []byte{},
					GasUsed: 0,
				}
			} else {
				response.VmError = "snapshot revert error: " + errStr
			}
			return response, nil
		}
		return response, err
	}

	return response, nil
}

// GetEventsFromContext returns all events recorded in ctx's EventManager.
func GetEventsFromContext(ctx sdk.Context) []sdk.Event {
	return ctx.EventManager().Events()
}

// FindEventByName returns the first event with the given type name, or nil.
func FindEventByName(events []sdk.Event, eventType string) *sdk.Event {
	for i := range events {
		if events[i].Type == eventType {
			return &events[i]
		}
	}
	return nil
}

// FindEventsByModule returns all events whose module attribute matches moduleName.
func FindEventsByModule(events []sdk.Event, moduleName string) []sdk.Event {
	result := []sdk.Event{}
	for _, event := range events {
		for _, attr := range event.Attributes {
			if attr.Key == sdk.AttributeKeyModule && attr.Value == moduleName {
				result = append(result, event)
				break
			}
		}
	}
	return result
}

// VerifyEventAttributes reports whether event contains every key/value pair in expectedAttrs.
func VerifyEventAttributes(event *sdk.Event, expectedAttrs map[string]string) bool {
	if event == nil {
		return false
	}

	attrMap := make(map[string]string, len(event.Attributes))
	for _, attr := range event.Attributes {
		attrMap[attr.Key] = attr.Value
	}

	for key, expectedValue := range expectedAttrs {
		if actualValue, found := attrMap[key]; !found || actualValue != expectedValue {
			return false
		}
	}

	return true
}
