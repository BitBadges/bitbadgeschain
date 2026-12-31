package v35

import (
	"fmt"

	sdk "github.com/cosmos/cosmos-sdk/types"
	authkeeper "github.com/cosmos/cosmos-sdk/x/auth/keeper"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	precisebanktypes "github.com/bitbadges/bitbadgeschain/x/evmbank/types"
)

// MigrateV35PreciseBankModulePermissions grants the precisebank and EVM modules
// account the minter and burner permissions its reserve needs.
//
// precisebank keeps every fractional balance backed by whole integer coins
// held in its own module account, and tops that reserve up (or trims it) by
// minting or burning one integer coin at a time. x/bank checks those
// permissions on the stored module account object, not on the app's
// configuration, so an account created before the permissions were configured
// keeps its empty list until it is rewritten. Idempotent.
func MigrateV35PreciseBankModulePermissions(ctx sdk.Context, ak authkeeper.AccountKeeper) error {
	for _, moduleName := range []string{precisebanktypes.ModuleName, "evm"} {
		addr, registeredPerms := ak.GetModuleAddressAndPermissions(moduleName)
		if addr == nil {
			return fmt.Errorf("module account %s is not registered", moduleName)
		}

		existing := ak.GetAccount(ctx, addr)
		if existing == nil {
			acc := ak.GetModuleAccount(ctx, moduleName)
			if acc == nil {
				return fmt.Errorf("module account %s does not exist", moduleName)
			}
			existing = acc
		}

		var permissions []string
		if macc, ok := existing.(sdk.ModuleAccountI); ok {
			if macc.HasPermission(authtypes.Minter) && macc.HasPermission(authtypes.Burner) {
				continue
			}
			permissions = append(permissions, macc.GetPermissions()...)
		} else {
			// Safely convert any pre-existing BaseAccount at the module address
			// into a ModuleAccount while preserving AccountNumber and Sequence.
			permissions = append(permissions, registeredPerms...)
		}

		for _, required := range []string{authtypes.Minter, authtypes.Burner} {
			found := false
			for _, p := range permissions {
				if p == required {
					found = true
					break
				}
			}
			if !found {
				permissions = append(permissions, required)
			}
		}

		base := authtypes.NewBaseAccount(existing.GetAddress(), nil, existing.GetAccountNumber(), existing.GetSequence())
		ak.SetModuleAccount(ctx, authtypes.NewModuleAccount(base, moduleName, permissions...))
	}
	return nil
}
