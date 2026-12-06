package keeper

import (
	"strings"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/ethereum/go-ethereum/common"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// normalizeQueryAddress resolves the address given to a balance query to the bech32 form used as
// the store key. "Mint" and "Total" are returned as-is, 0x addresses are converted to bech32, and
// anything that is not a valid bech32 address is rejected instead of silently resolving to the
// collection's default balances.
func normalizeQueryAddress(address string) (string, error) {
	if types.IsMintOrTotalAddress(address) {
		return address, nil
	}

	if strings.HasPrefix(address, "0x") || strings.HasPrefix(address, "0X") {
		if !common.IsHexAddress(address) {
			return "", status.Error(codes.InvalidArgument, "invalid address: expected a 20-byte 0x address")
		}
		return sdk.AccAddress(common.HexToAddress(address).Bytes()).String(), nil
	}

	// Decodable bech32 with the chain prefix passes through unchanged: balances are keyed by the
	// exact string, so a non-canonical spelling (e.g. uppercase) keeps resolving to no holdings.
	if _, err := sdk.AccAddressFromBech32(address); err != nil {
		return "", status.Error(codes.InvalidArgument, "invalid address: expected a bb1 address, a 0x address, Mint or Total")
	}
	return address, nil
}
