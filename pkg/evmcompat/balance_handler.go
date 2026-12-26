package evmcompat

import (
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	cmn "github.com/cosmos/evm/precompiles/common"
	"github.com/ethereum/go-ethereum/common"
)

// NewBalanceHandlerFactory reconciles only accounts that have an EVM address.
func NewBalanceHandlerFactory(bankKeeper cmn.BankKeeper) *cmn.BalanceHandlerFactory {
	if _, ok := bankKeeper.(evmBalanceAccounts); ok {
		return cmn.NewBalanceHandlerFactory(bankKeeper)
	}
	return cmn.NewBalanceHandlerFactory(evmBalanceAccounts{BankKeeper: bankKeeper})
}

// WrapPrecompileBankKeeper returns a cmn.BankKeeper whose BlockedAddr also
// matches all registered module accounts and non-EVM-length addresses so
// BalanceHandler leaves native bank state authoritative for those accounts.
func WrapPrecompileBankKeeper(
	bankKeeper cmn.BankKeeper,
	modulePerms map[string]authtypes.PermissionsForAddress,
) cmn.BankKeeper {
	moduleAddrs := make(map[string]struct{}, len(modulePerms))
	for _, perm := range modulePerms {
		moduleAddrs[string(perm.GetAddress())] = struct{}{}
	}
	return evmBalanceAccounts{
		BankKeeper:  bankKeeper,
		moduleAddrs: moduleAddrs,
	}
}

type evmBalanceAccounts struct {
	cmn.BankKeeper
	moduleAddrs map[string]struct{}
}

func (k evmBalanceAccounts) BlockedAddr(addr sdk.AccAddress) bool {
	// Non-20-byte addresses and module accounts retain their native bank balances
	// without EVM StateDB reconciliation.
	if len(addr) != common.AddressLength {
		return true
	}
	if _, ok := k.moduleAddrs[string(addr)]; ok {
		return true
	}
	return k.BankKeeper.BlockedAddr(addr)
}
