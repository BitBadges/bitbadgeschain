package keeper

import (
	"math/big"
	"strings"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

// HandleSpecialAddressWrapping processes cosmos coin wrapping/unwrapping for special addresses
func (k Keeper) HandleSpecialAddressWrapping(
	ctx sdk.Context,
	collection *types.TokenCollection,
	transferBalances []*types.Balance,
	from string,
	to string,
	initiatedBy string,
) error {
	// Get denomination information
	denomInfo := &types.CosmosCoinWrapperPath{}
	isSendingToSpecialAddress := false
	isSendingFromSpecialAddress := false

	for _, path := range collection.CosmosCoinWrapperPaths {
		if path.Address == to {
			isSendingToSpecialAddress = true
			denomInfo = path
		}
		if path.Address == from {
			isSendingFromSpecialAddress = true
			denomInfo = path
		}
	}

	if !isSendingToSpecialAddress && !isSendingFromSpecialAddress {
		return nil
	}

	if denomInfo == nil || denomInfo.Denom == "" {
		return sdkerrors.Wrapf(ErrNotImplemented, "no denom info found")
	}

	ibcDenom := denomInfo.Denom
	if len(transferBalances) == 0 || len(transferBalances[0].TokenIds) == 0 {
		return sdkerrors.Wrapf(types.ErrInvalidRequest, "transfer balances must contain at least one token ID")
	}

	// Validate initiator
	// Note: We previously verify isPrioritized elsewhere as well
	if err := validateSpecialAddressTransfer(isSendingToSpecialAddress, isSendingFromSpecialAddress, from, to, initiatedBy); err != nil {
		return err
	}

	// Wrapping requires initiator == sender/recipient (no on-behalf-of for wrapping)
	if isSendingToSpecialAddress && initiatedBy != from {
		return sdkerrors.Wrapf(ErrNotImplemented, "initiator must be the same as the sender when wrapping")
	}
	if isSendingFromSpecialAddress && initiatedBy != to {
		return sdkerrors.Wrapf(ErrNotImplemented, "initiator must be the same as the recipient when unwrapping")
	}

	firstTokenId := transferBalances[0].TokenIds[0].Start

	// Check if the denom contains the {id} placeholder and dynamic replace if so
	// We use the requested token ID from the transfer balances so must be size() == 1 and start == end
	if strings.Contains(denomInfo.Denom, "{id}") {
		if !denomInfo.AllowOverrideWithAnyValidToken {
			return sdkerrors.Wrapf(ErrInvalidConversion, "allowOverrideWithAnyValidToken is not true for this wrapper path")
		}

		// Throw if balances len != 1
		if len(transferBalances) != 1 {
			return sdkerrors.Wrapf(ErrInvalidConversion, "cannot determine token ID for {id} placeholder replacement")
		}

		// Throw if TokenIds len != 1
		if len(transferBalances[0].TokenIds) != 1 {
			return sdkerrors.Wrapf(ErrInvalidConversion, "cannot determine token ID for {id} placeholder replacement")
		}

		// Throw if TokenIds[0].Start != TokenIds[0].End
		if !transferBalances[0].TokenIds[0].Start.Equal(transferBalances[0].TokenIds[0].End) {
			return sdkerrors.Wrapf(ErrInvalidConversion, "cannot determine token ID for {id} placeholder replacement")
		}

		if firstTokenId.IsNil() || firstTokenId.LT(sdkmath.NewUint(1)) {
			return sdkerrors.Wrapf(ErrInvalidConversion, "token ID not in valid range for overrideWithAnyValidToken")
		}
		isValidTokenId, err := types.SearchUintRangesForUint(firstTokenId, collection.ValidTokenIds)
		if err != nil || !isValidTokenId {
			return sdkerrors.Wrapf(ErrInvalidConversion, "token ID not in valid range for overrideWithAnyValidToken")
		}

		// For {id} placeholder, we need to replace it with the actual token ID
		// Since we're in a transfer context, we can use the first token ID from the transfer
		ibcDenom = strings.ReplaceAll(denomInfo.Denom, "{id}", firstTokenId.String())
	}

	// If allowOverrideWithAnyValidToken is true, allow any valid token ID
	if denomInfo.Conversion == nil || denomInfo.Conversion.SideA == nil {
		return sdkerrors.Wrapf(ErrNotImplemented, "conversion or sideA is nil")
	}

	// Only substitute the transferred token id when the denom carries {id}; otherwise every
	// id would share one bank denom and unwrapping could return a different id than deposited.
	conversionBalances := types.DeepCopyBalances(denomInfo.Conversion.SideB)
	if denomInfo.AllowOverrideWithAnyValidToken && strings.Contains(denomInfo.Denom, "{id}") {
		for _, balance := range conversionBalances {
			balance.TokenIds = []*types.UintRange{
				{
					Start: firstTokenId,
					End:   firstTokenId,
				},
			}
		}
	}

	// Conversion Rate = [{ amount: conversion.SideA.Amount, denom: denom }] x 1 -> conversion.SideB x 1
	multiplier, err := k.calculateConversionMultiplier(ctx, transferBalances, conversionBalances)
	if err != nil {
		return err
	}

	// This is important. Prefixing allows only our module to control such denominations
	// and doesn't allow users to mint other coins like "ubadge" or "factory/..."
	ibcDenom = WrappedDenomPrefix + collection.CollectionId.String() + ":" + ibcDenom
	if err := sdk.ValidateDenom(ibcDenom); err != nil {
		return sdkerrors.Wrapf(ErrInvalidConversion, "wrapped denom %s is not a valid bank denom", ibcDenom)
	}
	amountInt := new(big.Int).Mul(multiplier.BigInt(), denomInfo.Conversion.SideA.Amount.BigInt())
	if amountInt.BitLen() > sdkmath.MaxBitLen {
		return sdkerrors.Wrapf(ErrInvalidConversion, "wrapped amount exceeds the maximum bank coin amount")
	}

	if isSendingToSpecialAddress {
		userAddressAcc, err := sdk.AccAddressFromBech32(from)
		if err != nil {
			return sdkerrors.Wrapf(err, "invalid from address: %s", from)
		}
		err = k.bankKeeper.MintCoins(ctx, types.ModuleName, sdk.Coins{sdk.NewCoin(ibcDenom, sdkmath.NewIntFromBigInt(amountInt))})
		if err != nil {
			return err
		}

		err = k.bankKeeper.SendCoinsFromModuleToAccount(ctx, types.ModuleName, userAddressAcc, sdk.Coins{sdk.NewCoin(ibcDenom, sdkmath.NewIntFromBigInt(amountInt))})
		if err != nil {
			return err
		}
	} else if isSendingFromSpecialAddress {
		userAddressAcc, err := sdk.AccAddressFromBech32(to)
		if err != nil {
			return sdkerrors.Wrapf(err, "invalid to address: %s", to)
		}
		err = k.bankKeeper.SendCoinsFromAccountToModule(ctx, userAddressAcc, types.ModuleName, sdk.Coins{sdk.NewCoin(ibcDenom, sdkmath.NewIntFromBigInt(amountInt))})
		if err != nil {
			return err
		}

		err = k.bankKeeper.BurnCoins(ctx, types.ModuleName, sdk.Coins{sdk.NewCoin(ibcDenom, sdkmath.NewIntFromBigInt(amountInt))})
		if err != nil {
			return err
		}
	}

	return nil
}

// HandleSpecialAddressBacking processes cosmos coin backing/unbacking for special addresses.
// This uses bankKeeper.SendCoins instead of minting/burning coins.
//
// Cross-collection shared-escrow note (not exploitable under current invariants):
// The escrow address `path.Address` is derived from (denom, BackedPathGenerationPrefix) only,
// so two collections declaring the same SideA.Denom resolve to the same bech32. A naive read
// of the code below (SendCoins from specialAddressAcc -> initiator) looks like it would let a
// new collection drain a victim collection's pre-existing bank balance at the shared address.
// That drain is currently blocked upstream by:
//   1. ValidateTransferWithInvariants (validate_basic.go) rejects from=Mint transfers on any
//      collection with CosmosCoinBackedPath, so an attacker cannot mint collection tokens
//      from thin air to feed into the backing direction.
//   2. The only way to obtain collection tokens is the legitimate unbacking flow, which
//      requires SendCoins(initiator -> specialAddress, ibcDenom) first -- i.e. the attacker
//      has to deposit the real bank coin before they can redeem it.
//   3. calculateConversionMultiplier enforces evenly-divisible conversions, so the same
//      SideA/SideB ratio applies in both directions -- redeem returns exactly what was deposited.
// Together (1)+(2)+(3) make the drain net-zero for an attacker under their OWN collection's
// conversion, regardless of what other collections have deposited at the shared address.
//
// Caveats / do NOT remove lightly:
//   - Creation/update-time enforcement: ValidateCollectionApprovalsWithInvariants
//     (in both types and keeper) rejects collection approvals whose FromListId
//     includes Mint when CosmosCoinBackedPath is set, alongside the transfer-time
//     check in ValidateTransferWithInvariants.
//   - If a future change introduces any collection-token issuance path that bypasses the
//     from=Mint invariant (e.g. a new message type, a cross-chain inbound mint, a relaxed
//     invariant), the shared-address drain becomes live and this comment is no longer true.
//   - Scoping the derived address by collectionId (mixing collection.CollectionId into the
//     module-credential input in generatePathAddress) would make this defense structural
//     rather than invariant-dependent, and is the recommended long-term fix.
func (k Keeper) HandleSpecialAddressBacking(
	ctx sdk.Context,
	collection *types.TokenCollection,
	transferBalances []*types.Balance,
	from string,
	to string,
	initiatedBy string,
) error {
	// Get denomination information
	var denomInfo *types.CosmosCoinBackedPath
	isSendingToSpecialAddress := false
	isSendingFromSpecialAddress := false

	if collection.Invariants != nil && collection.Invariants.CosmosCoinBackedPath != nil {
		path := collection.Invariants.CosmosCoinBackedPath
		if path.Address == to {
			isSendingToSpecialAddress = true
			denomInfo = path
		}
		if path.Address == from {
			isSendingFromSpecialAddress = true
			denomInfo = path
		}
	}

	if !isSendingToSpecialAddress && !isSendingFromSpecialAddress {
		return nil
	}

	if denomInfo == nil || denomInfo.Conversion == nil || denomInfo.Conversion.SideA == nil || denomInfo.Conversion.SideA.Denom == "" {
		return sdkerrors.Wrapf(ErrNotImplemented, "no ibc denom info found")
	}

	// Validate initiator
	if err := validateSpecialAddressTransfer(isSendingToSpecialAddress, isSendingFromSpecialAddress, from, to, initiatedBy); err != nil {
		return err
	}

	// Conversion Rate = [{ amount: conversion.SideA.Amount, denom: conversion.SideA.Denom }] x 1 -> conversion.SideB x 1
	if denomInfo.Conversion == nil || denomInfo.Conversion.SideA == nil {
		return sdkerrors.Wrapf(ErrNotImplemented, "conversion or sideA is nil")
	}

	ibcDenom := denomInfo.Conversion.SideA.Denom
	if err := sdk.ValidateDenom(ibcDenom); err != nil {
		return sdkerrors.Wrapf(ErrInvalidConversion, "backed denom %s is not a valid bank denom: %v", ibcDenom, err)
	}
	conversionBalances := types.DeepCopyBalances(denomInfo.Conversion.SideB)
	multiplier, err := k.calculateConversionMultiplier(ctx, transferBalances, conversionBalances)
	if err != nil {
		return err
	}

	amountInt := new(big.Int).Mul(multiplier.BigInt(), denomInfo.Conversion.SideA.Amount.BigInt())
	if amountInt.BitLen() > sdkmath.MaxBitLen {
		return sdkerrors.Wrapf(ErrInvalidConversion, "backed amount exceeds the maximum bank coin amount")
	}

	// Bank transfers always debit/credit the initiator (the tx signer).
	// This enables "on behalf of" flows where the initiator pays/receives IBC coins
	// while tokens move to/from a different user. The approval system handles authorization.
	initiatorAcc, err := sdk.AccAddressFromBech32(initiatedBy)
	if err != nil {
		return sdkerrors.Wrapf(err, "invalid initiator address: %s", initiatedBy)
	}
	specialAddressAcc, err := sdk.AccAddressFromBech32(denomInfo.Address)
	if err != nil {
		return sdkerrors.Wrapf(err, "invalid special address: %s", denomInfo.Address)
	}

	if isSendingToSpecialAddress {
		// Backing: tokens go TO special address, IBC coins go FROM special address TO initiator
		err = k.bankKeeper.SendCoins(ctx, specialAddressAcc, initiatorAcc, sdk.Coins{sdk.NewCoin(ibcDenom, sdkmath.NewIntFromBigInt(amountInt))})
		if err != nil {
			return err
		}
		// Backing: decrease circulating supply
		if err := k.UpdateCirculatingSupplyOnBacking(ctx, collection.CollectionId, transferBalances, true); err != nil {
			return err
		}
	} else if isSendingFromSpecialAddress {
		// Unbacking: tokens go FROM special address, IBC coins go FROM initiator TO special address
		err = k.bankKeeper.SendCoins(ctx, initiatorAcc, specialAddressAcc, sdk.Coins{sdk.NewCoin(ibcDenom, sdkmath.NewIntFromBigInt(amountInt))})
		if err != nil {
			return err
		}
		// Unbacking: increase circulating supply
		if err := k.UpdateCirculatingSupplyOnBacking(ctx, collection.CollectionId, transferBalances, false); err != nil {
			return err
		}
	}

	return nil
}
