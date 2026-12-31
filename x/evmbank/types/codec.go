package types

import (
	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
)

// RegisterLegacyAminoCodec is a no-op because this module exposes no txs.
func RegisterLegacyAminoCodec(_ *codec.LegacyAmino) {}

// RegisterInterfaces is a no-op because this module exposes no concrete Any types.
func RegisterInterfaces(_ codectypes.InterfaceRegistry) {}
