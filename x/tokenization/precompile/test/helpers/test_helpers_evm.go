package helpers

import (
	"crypto/ecdsa"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"

	evmkeeper "github.com/cosmos/evm/x/vm/keeper"
	evmtypes "github.com/cosmos/evm/x/vm/types"

	sdk "github.com/cosmos/cosmos-sdk/types"
	bankkeeper "github.com/cosmos/cosmos-sdk/x/bank/keeper"

	"github.com/bitbadges/bitbadgeschain/testing/precompilehelpers"
)

func CreateEVMAccount() (*ecdsa.PrivateKey, common.Address, sdk.AccAddress) {
	return precompilehelpers.CreateEVMAccount()
}

func FundEVMAccount(ctx sdk.Context, bankKeeper bankkeeper.Keeper, addr sdk.AccAddress, amount sdk.Coins) error {
	return precompilehelpers.FundEVMAccount(ctx, bankKeeper, addr, amount)
}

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
	return precompilehelpers.BuildEVMTransaction(fromKey, to, data, value, gasLimit, gasPrice, nonce, chainID)
}

func ExecuteEVMTransaction(
	ctx sdk.Context,
	evmKeeper *evmkeeper.Keeper,
	tx *types.Transaction,
) (*evmtypes.MsgEthereumTxResponse, error) {
	return precompilehelpers.ExecuteEVMTransaction(ctx, evmKeeper, tx)
}

func GetEventsFromContext(ctx sdk.Context) []sdk.Event {
	return precompilehelpers.GetEventsFromContext(ctx)
}

func FindEventByName(events []sdk.Event, eventType string) *sdk.Event {
	return precompilehelpers.FindEventByName(events, eventType)
}

func FindEventsByModule(events []sdk.Event, moduleName string) []sdk.Event {
	return precompilehelpers.FindEventsByModule(events, moduleName)
}

func VerifyEventAttributes(event *sdk.Event, expectedAttrs map[string]string) bool {
	return precompilehelpers.VerifyEventAttributes(event, expectedAttrs)
}
