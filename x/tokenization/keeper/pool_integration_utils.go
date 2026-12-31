package keeper

import (
	"strconv"
	"strings"

	errorsmod "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	customhookstypes "github.com/bitbadges/bitbadgeschain/x/custom-hooks/types"
	tokenizationtypes "github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

func CheckStartsWithAliasDenom(denom string) bool {
	return strings.HasPrefix(denom, AliasDenomPrefix)
}

func CheckStartsWithWrappedDenom(denom string) bool {
	return strings.HasPrefix(denom, WrappedDenomPrefix)
}

func CheckStartsWithWrappedOrAliasDenom(denom string) bool {
	return strings.HasPrefix(denom, WrappedDenomPrefix) || strings.HasPrefix(denom, AliasDenomPrefix)
}

// GetPartsFromDenom parses a tokenization denom into its parts
func GetPartsFromDenom(denom string) ([]string, error) {
	if !CheckStartsWithWrappedOrAliasDenom(denom) {
		return nil, errorsmod.Wrapf(ErrInvalidDenomFormat, "denom: %s", denom)
	}

	parts := strings.Split(denom, ":")
	if len(parts) < 3 {
		return nil, errorsmod.Wrapf(ErrInvalidDenomFormat, "denom: %s", denom)
	}
	return parts, nil
}

// splitDenomPartsZeroAlloc locates the first two ':' delimiters in a wrapped/alias denom
// without allocating a []string slice.
func splitDenomPartsZeroAlloc(denom string) (collectionIDPart string, pathPart string, err error) {
	if !CheckStartsWithWrappedOrAliasDenom(denom) {
		return "", "", errorsmod.Wrapf(ErrInvalidDenomFormat, "denom: %s", denom)
	}
	first := strings.IndexByte(denom, ':')
	if first < 0 {
		return "", "", errorsmod.Wrapf(ErrInvalidDenomFormat, "denom: %s", denom)
	}
	rest := denom[first+1:]
	second := strings.IndexByte(rest, ':')
	if second < 0 {
		return "", "", errorsmod.Wrapf(ErrInvalidDenomFormat, "denom: %s", denom)
	}
	return rest[:second], rest[second+1:], nil
}

// ParseDenomCollectionId extracts the canonical collection ID from a tokenization denom.
func ParseDenomCollectionId(denom string) (uint64, error) {
	colIDPart, _, err := splitDenomPartsZeroAlloc(denom)
	if err != nil {
		return 0, err
	}
	id, err := strconv.ParseUint(colIDPart, 10, 64)
	if err != nil {
		return 0, err
	}
	var buf [20]byte
	canonical := strconv.AppendUint(buf[:0], id, 10)
	if len(canonical) != len(colIDPart) || string(canonical) != colIDPart {
		return 0, errorsmod.Wrapf(ErrInvalidDenomFormat, "non-canonical collection ID in denom: %s", denom)
	}
	return id, nil
}

// ParseDenomCollectionIdLenient extracts the collection ID from a wrapped or alias
// tokenization denom without requiring canonical base-10 formatting. Intended for
// read-only checks against existing pool assets during collection deletion.
func ParseDenomCollectionIdLenient(denom string) (uint64, bool) {
	colIDPart, _, err := splitDenomPartsZeroAlloc(denom)
	if err != nil {
		return 0, false
	}
	id, err := strconv.ParseUint(colIDPart, 10, 64)
	if err != nil {
		return 0, false
	}
	return id, true
}

// ParseDenomPath extracts the path from a tokenization denom
func ParseDenomPath(denom string) (string, error) {
	_, pathPart, err := splitDenomPartsZeroAlloc(denom)
	if err != nil {
		return "", err
	}
	return pathPart, nil
}

// GetCorrespondingAliasPath finds the AliasPath for a given denom
func GetCorrespondingAliasPath(collection *tokenizationtypes.TokenCollection, denom string) (*tokenizationtypes.AliasPath, error) {
	baseDenom, err := ParseDenomPath(denom)
	if err != nil {
		return nil, err
	}

	aliasPaths := collection.AliasPaths
	for _, path := range aliasPaths {
		if path.Denom == baseDenom {
			return path, nil
		}
	}

	return nil, errorsmod.Wrapf(ErrAliasPathNotFound, "denom: %s", denom)
}

// ResolveAliasCollection checks whether denom is a registered badgeslp: alias denom
// and returns the loaded collection and matching AliasPath in a single KVStore read.
func (k Keeper) ResolveAliasCollection(ctx sdk.Context, denom string) (*tokenizationtypes.TokenCollection, *tokenizationtypes.AliasPath, bool) {
	if !CheckStartsWithAliasDenom(denom) {
		return nil, nil, false
	}

	collection, err := k.ParseCollectionFromDenom(ctx, denom)
	if err != nil {
		return nil, nil, false
	}

	path, err := GetCorrespondingAliasPath(collection, denom)
	if err != nil {
		return nil, nil, false
	}

	return collection, path, true
}

// CheckIsAliasDenom checks if a denom is an alias tokenization denom (badgeslp: prefix only).
func (k Keeper) CheckIsAliasDenom(ctx sdk.Context, denom string) bool {
	_, _, ok := k.ResolveAliasCollection(ctx, denom)
	return ok
}

// ParseCollectionFromDenom parses a collection from a tokenization denom
func (k Keeper) ParseCollectionFromDenom(ctx sdk.Context, denom string) (*tokenizationtypes.TokenCollection, error) {
	collectionId, err := ParseDenomCollectionId(denom)
	if err != nil {
		return nil, err
	}

	collection, found := k.GetCollectionFromStore(ctx, sdkmath.NewUint(collectionId))
	if !found {
		return nil, customhookstypes.WrapErr(&ctx, tokenizationtypes.ErrInvalidCollectionID, "collection %s not found",
			sdkmath.NewUint(collectionId).String())
	}

	return collection, nil
}
