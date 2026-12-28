package keeper

import (
	"context"
	"strings"

	errorsmod "cosmossdk.io/errors"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"

	"github.com/bitbadges/bitbadgeschain/x/gamm/types"
	tokenizationkeeper "github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	tokenizationtypes "github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

type allowedGammShareOpKey struct{}

// withAllowedGammShareOp marks ctx as originating from an authorized internal x/gamm
// share mint/burn operation (MintPoolShareToAccount / BurnPoolShareFromAccount).
func withAllowedGammShareOp(ctx sdk.Context) sdk.Context {
	return ctx.WithValue(allowedGammShareOpKey{}, true)
}

func isAllowedGammShareOp(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	allowed, ok := ctx.Value(allowedGammShareOpKey{}).(bool)
	return ok && allowed
}

// SendRestrictionFn is registered on x/bank via BankKeeper.AppendSendRestriction to
// enforce tokenization guardrails across every x/bank transfer path (MsgSend, MsgMultiSend,
// IBC transfer, x/sendmanager, x/precisebank, and EVM precompiles):
//   - badgeslp:* alias denoms are always rejected from raw x/bank transfers.
//   - gamm/pool/<id> LP shares of pools containing tokenization assets are non-transferable
//     except during authorized x/gamm MintPoolShareToAccount / BurnPoolShareFromAccount calls.
//   - badges:<collectionId>:<denom> wrapped coins are frozen whenever the underlying
//     collection is archived (or missing/malformed, failing closed).
func (k Keeper) SendRestrictionFn(ctx context.Context, fromAddr, toAddr sdk.AccAddress, amt sdk.Coins) (sdk.AccAddress, error) {
	var (
		sdkCtx         sdk.Context
		sdkCtxUnwrapped bool
		gammModuleAddr sdk.AccAddress
	)

	for _, coin := range amt {
		denom := coin.Denom
		isGammShare := strings.HasPrefix(denom, types.GAMMTokenPrefix)
		isAlias := tokenizationkeeper.CheckStartsWithAliasDenom(denom)
		isWrapped := tokenizationkeeper.CheckStartsWithWrappedDenom(denom)
		if !isGammShare && !isAlias && !isWrapped {
			continue
		}

		if isAlias {
			return toAddr, errorsmod.Wrapf(
				types.ErrTokenizationPoolOperationDisallowed,
				"direct x/bank transfer of alias denom %q is prohibited; route via x/tokenization or x/sendmanager",
				denom,
			)
		}

		if !sdkCtxUnwrapped {
			sdkCtx = sdk.UnwrapSDKContext(ctx)
			sdkCtxUnwrapped = true
		}

		if isGammShare {
			poolId, err := types.GetPoolIdFromShareDenom(denom)
			if err != nil {
				return toAddr, errorsmod.Wrapf(
					types.ErrPoolShareTransferRestricted,
					"invalid gamm share denom %q: %v",
					denom,
					err,
				)
			}

			pool, err := k.GetPool(sdkCtx, poolId)
			if err != nil {
				return toAddr, errorsmod.Wrapf(
					types.ErrPoolShareTransferRestricted,
					"cannot transfer share denom %q for unknown pool %d: %v",
					denom,
					poolId,
					err,
				)
			}

			if k.PoolContainsTokenizationAsset(sdkCtx, pool) {
				if gammModuleAddr == nil {
					gammModuleAddr = authtypes.NewModuleAddress(types.ModuleName)
				}
				if !isAllowedGammShareOp(ctx) || (!fromAddr.Equals(gammModuleAddr) && !toAddr.Equals(gammModuleAddr)) {
					return toAddr, errorsmod.Wrapf(
						types.ErrPoolShareTransferRestricted,
						"LP shares %q of pool %d containing tokenization assets are non-transferable",
						denom,
						poolId,
					)
				}
			}
			continue
		}

		// isWrapped: badges:<collectionId>:<denom>
		if k.tokenizationKeeper == nil {
			return toAddr, errorsmod.Wrapf(
				types.ErrTokenizationPoolOperationDisallowed,
				"cannot validate wrapped denom %q: tokenization keeper not initialized",
				denom,
			)
		}

		collection, err := k.tokenizationKeeper.ParseCollectionFromDenom(sdkCtx, denom)
		if err != nil {
			return toAddr, errorsmod.Wrapf(
				types.ErrTokenizationPoolOperationDisallowed,
				"invalid or unknown wrapped denom %q: %v",
				denom,
				err,
			)
		}

		if tokenizationtypes.GetIsArchived(sdkCtx, collection) {
			return toAddr, errorsmod.Wrapf(
				types.ErrTokenizationPoolOperationDisallowed,
				"transfers of wrapped denom %q are frozen because collection %s is archived",
				denom,
				collection.CollectionId.String(),
			)
		}
	}

	return toAddr, nil
}
