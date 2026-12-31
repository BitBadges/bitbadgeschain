package keeper

import (
	"context"

	errorsmod "cosmossdk.io/errors"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"

	"github.com/bitbadges/bitbadgeschain/x/evmbank/types"
)

type internalReserveOpKey struct{}

// withInternalReserveOp tags ctx as originating from an authorized internal
// x/evmbank reserve transfer (borrow deposit or carry release).
func withInternalReserveOp(ctx sdk.Context) sdk.Context {
	return ctx.WithValue(internalReserveOpKey{}, true)
}

func isInternalReserveOp(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	allowed, ok := ctx.Value(internalReserveOpKey{}).(bool)
	return ok && allowed
}

// SendRestrictionFn is registered on x/bank via BankKeeper.AppendSendRestriction
// as a defense-in-depth boundary across every direct x/bank transfer path
// (MsgSend, MsgMultiSend, IBC, x/sendmanager, precompiles, and other modules):
//   - Any x/bank transfer touching the "precisebank" reserve module account is
//     rejected unless explicitly authorized via withInternalReserveOp.
//   - Any x/bank transfer carrying the extended denom (e.g. "abadge") is
//     unconditionally rejected on non-18-decimal chains.
func (k Keeper) SendRestrictionFn(ctx context.Context, fromAddr, toAddr sdk.AccAddress, amt sdk.Coins) (sdk.AccAddress, error) {
	if (k.isReserveAddress(fromAddr) || k.isReserveAddress(toAddr)) && !isInternalReserveOp(ctx) {
		return toAddr, errorsmod.Wrapf(
			sdkerrors.ErrUnauthorized,
			"direct x/bank transfer involving %s reserve module account is prohibited",
			types.ModuleName,
		)
	}

	if intDenom, extDenom, ok := types.TryDenomPair(); ok && extDenom != "" && intDenom != extDenom {
		for _, coin := range amt {
			if coin.Denom == extDenom {
				return toAddr, errorsmod.Wrapf(
					sdkerrors.ErrInvalidCoins,
					"direct x/bank transfer of extended denom %q is prohibited on non-18-decimal chains",
					coin.Denom,
				)
			}
		}
	}

	return toAddr, nil
}
