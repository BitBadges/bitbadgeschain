package app

import (
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	govv1beta1 "github.com/cosmos/cosmos-sdk/x/gov/types/v1beta1"
	"github.com/cosmos/gogoproto/proto"

	// Import legacy types packages - their init() functions register proto types
	badgestypes "github.com/bitbadges/bitbadgeschain/x/badges/types"
	wasmtypes "github.com/bitbadges/bitbadgeschain/x/wasm/types"
)

// Legacy types for backward compatibility during genesis export.
// These types are registered so that old governance proposals referencing
// removed/renamed module messages can be properly marshaled/unmarshaled.
//
// These stubs are needed because:
// - WASM module has been removed from the chain
// - badges module has been renamed to tokenization
// - x/params module has been removed in Cosmos SDK v0.55
// Old governance proposals may still reference these old message/content types.

// LegacyParamChange mirrors cosmos.params.v1beta1.ParamChange for decoding
// historical parameter-change governance proposals.
type LegacyParamChange struct {
	Subspace string `protobuf:"bytes,1,opt,name=subspace,proto3" json:"subspace,omitempty"`
	Key      string `protobuf:"bytes,2,opt,name=key,proto3" json:"key,omitempty"`
	Value    string `protobuf:"bytes,3,opt,name=value,proto3" json:"value,omitempty"`
}

func (m *LegacyParamChange) Reset()         { *m = LegacyParamChange{} }
func (m *LegacyParamChange) String() string { return proto.CompactTextString(m) }
func (*LegacyParamChange) ProtoMessage()    {}

// LegacyParameterChangeProposal mirrors cosmos.params.v1beta1.ParameterChangeProposal
// for decode-only compatibility during genesis export and governance queries.
// No legacy gov router handler is registered for "params".
type LegacyParameterChangeProposal struct {
	Title       string               `protobuf:"bytes,1,opt,name=title,proto3" json:"title,omitempty"`
	Description string               `protobuf:"bytes,2,opt,name=description,proto3" json:"description,omitempty"`
	Changes     []*LegacyParamChange `protobuf:"bytes,3,rep,name=changes,proto3" json:"changes,omitempty"`
}

var _ govv1beta1.Content = (*LegacyParameterChangeProposal)(nil)

func (p *LegacyParameterChangeProposal) Reset()         { *p = LegacyParameterChangeProposal{} }
func (p *LegacyParameterChangeProposal) String() string { return proto.CompactTextString(p) }
func (*LegacyParameterChangeProposal) ProtoMessage()    {}

func (p *LegacyParameterChangeProposal) GetTitle() string       { return p.Title }
func (p *LegacyParameterChangeProposal) GetDescription() string { return p.Description }
func (p *LegacyParameterChangeProposal) ProposalRoute() string  { return "params" }
func (p *LegacyParameterChangeProposal) ProposalType() string   { return "ParameterChange" }
func (p *LegacyParameterChangeProposal) ValidateBasic() error {
	return govv1beta1.ValidateAbstract(p)
}

func init() {
	proto.RegisterType((*LegacyParamChange)(nil), "cosmos.params.v1beta1.ParamChange")
	proto.RegisterType((*LegacyParameterChangeProposal)(nil), "cosmos.params.v1beta1.ParameterChangeProposal")
}

// RegisterLegacyParamsInterfaces registers the legacy x/params proposal content
// type for decode-only compatibility during genesis export and governance queries.
func RegisterLegacyParamsInterfaces(registry codectypes.InterfaceRegistry) {
	registry.RegisterImplementations(
		(*govv1beta1.Content)(nil),
		&LegacyParameterChangeProposal{},
	)
}

// RegisterLegacyWasmInterfaces registers the legacy WASM types for backward
// compatibility when exporting/importing genesis with old governance proposals.
func RegisterLegacyWasmInterfaces(registry codectypes.InterfaceRegistry) {
	registry.RegisterImplementations(
		(*sdk.Msg)(nil),
		&wasmtypes.MsgUpdateParams{},
	)
}

// RegisterLegacyBadgesInterfaces registers the legacy badges types for backward
// compatibility when exporting/importing genesis with old governance proposals.
func RegisterLegacyBadgesInterfaces(registry codectypes.InterfaceRegistry) {
	registry.RegisterImplementations(
		(*sdk.Msg)(nil),
		&badgestypes.MsgUpdateParams{},
	)
}
