package types

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	gogoproto "github.com/cosmos/gogoproto/proto"
	"google.golang.org/protobuf/encoding/protowire"
	proto2 "google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
)

const (
	genesisProtoPath = "cosmos/evm/precisebank/v1/genesis.proto"
	queryProtoPath   = "cosmos/evm/precisebank/v1/query.proto"
	protoPackage     = "cosmos.evm.precisebank.v1"
)

// GenesisState defines the wire-compatible genesis schema for the precisebank store.
type GenesisState struct {
	Balances  FractionalBalances `protobuf:"bytes,1,rep,name=balances,proto3,castrepeated=FractionalBalances" json:"balances"`
	Remainder sdkmath.Int        `protobuf:"bytes,2,opt,name=remainder,proto3,customtype=cosmossdk.io/math.Int" json:"remainder"`
}

// FractionalBalance records a single address's sub-integer fractional balance.
type FractionalBalance struct {
	Address string      `protobuf:"bytes,1,opt,name=address,proto3" json:"address,omitempty"`
	Amount  sdkmath.Int `protobuf:"bytes,2,opt,name=amount,proto3,customtype=cosmossdk.io/math.Int" json:"amount"`
}

// QueryRemainderRequest is the gRPC/REST request for Query/Remainder.
type QueryRemainderRequest struct{}

// QueryRemainderResponse is the gRPC/REST response for Query/Remainder.
type QueryRemainderResponse struct {
	Remainder sdk.Coin `protobuf:"bytes,1,opt,name=remainder,proto3" json:"remainder"`
}

// QueryFractionalBalanceRequest is the gRPC/REST request for Query/FractionalBalance.
type QueryFractionalBalanceRequest struct {
	Address string `protobuf:"bytes,1,opt,name=address,proto3" json:"address,omitempty"`
}

// QueryFractionalBalanceResponse is the gRPC/REST response for Query/FractionalBalance.
type QueryFractionalBalanceResponse struct {
	FractionalBalance sdk.Coin `protobuf:"bytes,1,opt,name=fractional_balance,json=fractionalBalance,proto3" json:"fractional_balance"`
}

var (
	genesisFileDescriptorGz []byte
	queryFileDescriptorGz   []byte
)

func init() {
	genesisFileDescriptorGz = mustGzipFileDescriptor(buildGenesisFileDescriptor())
	queryFileDescriptorGz = mustGzipFileDescriptor(buildQueryFileDescriptor())

	gogoproto.RegisterType((*GenesisState)(nil), protoPackage+".GenesisState")
	gogoproto.RegisterType((*FractionalBalance)(nil), protoPackage+".FractionalBalance")
	gogoproto.RegisterType((*QueryRemainderRequest)(nil), protoPackage+".QueryRemainderRequest")
	gogoproto.RegisterType((*QueryRemainderResponse)(nil), protoPackage+".QueryRemainderResponse")
	gogoproto.RegisterType((*QueryFractionalBalanceRequest)(nil), protoPackage+".QueryFractionalBalanceRequest")
	gogoproto.RegisterType((*QueryFractionalBalanceResponse)(nil), protoPackage+".QueryFractionalBalanceResponse")

	gogoproto.RegisterFile(genesisProtoPath, genesisFileDescriptorGz)
	gogoproto.RegisterFile(queryProtoPath, queryFileDescriptorGz)
}

func mustGzipFileDescriptor(fd *descriptorpb.FileDescriptorProto) []byte {
	raw, err := proto2.Marshal(fd)
	if err != nil {
		panic(fmt.Errorf("marshal file descriptor %s: %w", fd.GetName(), err))
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(raw); err != nil {
		panic(fmt.Errorf("gzip file descriptor %s: %w", fd.GetName(), err))
	}
	if err := gz.Close(); err != nil {
		panic(fmt.Errorf("close gzip file descriptor %s: %w", fd.GetName(), err))
	}
	return buf.Bytes()
}

func buildGenesisFileDescriptor() *descriptorpb.FileDescriptorProto {
	opt := descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL
	rep := descriptorpb.FieldDescriptorProto_LABEL_REPEATED
	tMsg := descriptorpb.FieldDescriptorProto_TYPE_MESSAGE
	tStr := descriptorpb.FieldDescriptorProto_TYPE_STRING

	return &descriptorpb.FileDescriptorProto{
		Name:    proto2.String(genesisProtoPath),
		Package: proto2.String(protoPackage),
		Syntax:  proto2.String("proto3"),
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name: proto2.String("GenesisState"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:     proto2.String("balances"),
						Number:   proto2.Int32(1),
						Label:    &rep,
						Type:     &tMsg,
						TypeName: proto2.String("." + protoPackage + ".FractionalBalance"),
						JsonName: proto2.String("balances"),
					},
					{
						Name:     proto2.String("remainder"),
						Number:   proto2.Int32(2),
						Label:    &opt,
						Type:     &tStr,
						JsonName: proto2.String("remainder"),
					},
				},
			},
			{
				Name: proto2.String("FractionalBalance"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:     proto2.String("address"),
						Number:   proto2.Int32(1),
						Label:    &opt,
						Type:     &tStr,
						JsonName: proto2.String("address"),
					},
					{
						Name:     proto2.String("amount"),
						Number:   proto2.Int32(2),
						Label:    &opt,
						Type:     &tStr,
						JsonName: proto2.String("amount"),
					},
				},
			},
		},
	}
}

func buildQueryFileDescriptor() *descriptorpb.FileDescriptorProto {
	opt := descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL
	tMsg := descriptorpb.FieldDescriptorProto_TYPE_MESSAGE
	tStr := descriptorpb.FieldDescriptorProto_TYPE_STRING

	return &descriptorpb.FileDescriptorProto{
		Name:       proto2.String(queryProtoPath),
		Package:    proto2.String(protoPackage),
		Syntax:     proto2.String("proto3"),
		Dependency: []string{"cosmos/base/v1beta1/coin.proto"},
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name: proto2.String("QueryRemainderRequest"),
			},
			{
				Name: proto2.String("QueryRemainderResponse"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:     proto2.String("remainder"),
						Number:   proto2.Int32(1),
						Label:    &opt,
						Type:     &tMsg,
						TypeName: proto2.String(".cosmos.base.v1beta1.Coin"),
						JsonName: proto2.String("remainder"),
					},
				},
			},
			{
				Name: proto2.String("QueryFractionalBalanceRequest"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:     proto2.String("address"),
						Number:   proto2.Int32(1),
						Label:    &opt,
						Type:     &tStr,
						JsonName: proto2.String("address"),
					},
				},
			},
			{
				Name: proto2.String("QueryFractionalBalanceResponse"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{
						Name:     proto2.String("fractional_balance"),
						Number:   proto2.Int32(1),
						Label:    &opt,
						Type:     &tMsg,
						TypeName: proto2.String(".cosmos.base.v1beta1.Coin"),
						JsonName: proto2.String("fractionalBalance"),
					},
				},
			},
		},
		Service: []*descriptorpb.ServiceDescriptorProto{
			{
				Name: proto2.String("Query"),
				Method: []*descriptorpb.MethodDescriptorProto{
					{
						Name:       proto2.String("Remainder"),
						InputType:  proto2.String("." + protoPackage + ".QueryRemainderRequest"),
						OutputType: proto2.String("." + protoPackage + ".QueryRemainderResponse"),
					},
					{
						Name:       proto2.String("FractionalBalance"),
						InputType:  proto2.String("." + protoPackage + ".QueryFractionalBalanceRequest"),
						OutputType: proto2.String("." + protoPackage + ".QueryFractionalBalanceResponse"),
					},
				},
			},
		},
	}
}

// ----------------------------------------------------------------------------
// Protobuf wire helpers
// ----------------------------------------------------------------------------

func safeInt(v sdkmath.Int) sdkmath.Int {
	if v.IsNil() {
		return sdkmath.ZeroInt()
	}
	return v
}

func appendIntField(dst []byte, num protowire.Number, v sdkmath.Int) ([]byte, error) {
	bz, err := safeInt(v).Marshal()
	if err != nil {
		return nil, err
	}
	dst = protowire.AppendTag(dst, num, protowire.BytesType)
	return protowire.AppendBytes(dst, bz), nil
}

func appendCoinField(dst []byte, num protowire.Number, c sdk.Coin) ([]byte, error) {
	bz, err := c.Marshal()
	if err != nil {
		return nil, err
	}
	dst = protowire.AppendTag(dst, num, protowire.BytesType)
	return protowire.AppendBytes(dst, bz), nil
}

func consumeField(b []byte) (protowire.Number, protowire.Type, int, error) {
	num, typ, n := protowire.ConsumeTag(b)
	if n < 0 {
		return 0, 0, 0, protowire.ParseError(n)
	}
	return num, typ, n, nil
}

func skipUnknown(b []byte, num protowire.Number, typ protowire.Type) (int, error) {
	n := protowire.ConsumeFieldValue(num, typ, b)
	if n < 0 {
		return 0, protowire.ParseError(n)
	}
	return n, nil
}

func marshalToBuf(dst, src []byte) (int, error) {
	if len(dst) < len(src) {
		return 0, io.ErrShortBuffer
	}
	copy(dst, src)
	return len(src), nil
}

func marshalToSizedBuf(dst, src []byte) (int, error) {
	if len(dst) < len(src) {
		return 0, io.ErrShortBuffer
	}
	copy(dst[len(dst)-len(src):], src)
	return len(src), nil
}

// ----------------------------------------------------------------------------
// GenesisState protobuf methods
// ----------------------------------------------------------------------------

func (m *GenesisState) Reset()                    { *m = GenesisState{} }
func (m *GenesisState) String() string            { return gogoproto.CompactTextString(m) }
func (*GenesisState) ProtoMessage()               {}
func (*GenesisState) Descriptor() ([]byte, []int) { return genesisFileDescriptorGz, []int{0} }

func (m *GenesisState) GetBalances() FractionalBalances {
	if m != nil {
		return m.Balances
	}
	return nil
}

func (m *GenesisState) Marshal() ([]byte, error) {
	if m == nil {
		return []byte{}, nil
	}
	var out []byte
	for i := range m.Balances {
		item, err := m.Balances[i].Marshal()
		if err != nil {
			return nil, err
		}
		out = protowire.AppendTag(out, 1, protowire.BytesType)
		out = protowire.AppendBytes(out, item)
	}
	return appendIntField(out, 2, m.Remainder)
}

func (m *GenesisState) MarshalTo(dst []byte) (int, error) {
	bz, err := m.Marshal()
	if err != nil {
		return 0, err
	}
	return marshalToBuf(dst, bz)
}

func (m *GenesisState) MarshalToSizedBuffer(dst []byte) (int, error) {
	bz, err := m.Marshal()
	if err != nil {
		return 0, err
	}
	return marshalToSizedBuf(dst, bz)
}

func (m *GenesisState) Size() int {
	if m == nil {
		return 0
	}
	n := 0
	for i := range m.Balances {
		sz := m.Balances[i].Size()
		n += protowire.SizeTag(1) + protowire.SizeBytes(sz)
	}
	rem := safeInt(m.Remainder)
	remSz := rem.Size()
	n += protowire.SizeTag(2) + protowire.SizeBytes(remSz)
	return n
}

func (m *GenesisState) Unmarshal(b []byte) error {
	if m == nil {
		return errors.New("cannot unmarshal into nil GenesisState")
	}
	for len(b) > 0 {
		num, typ, n, err := consumeField(b)
		if err != nil {
			return err
		}
		b = b[n:]
		switch num {
		case 1:
			if typ != protowire.BytesType {
				return fmt.Errorf("GenesisState.balances: unexpected wire type %d", typ)
			}
			v, vn := protowire.ConsumeBytes(b)
			if vn < 0 {
				return protowire.ParseError(vn)
			}
			var item FractionalBalance
			if err := item.Unmarshal(v); err != nil {
				return err
			}
			m.Balances = append(m.Balances, item)
			b = b[vn:]
		case 2:
			if typ != protowire.BytesType {
				return fmt.Errorf("GenesisState.remainder: unexpected wire type %d", typ)
			}
			v, vn := protowire.ConsumeBytes(b)
			if vn < 0 {
				return protowire.ParseError(vn)
			}
			if err := m.Remainder.Unmarshal(v); err != nil {
				return err
			}
			b = b[vn:]
		default:
			sn, err := skipUnknown(b, num, typ)
			if err != nil {
				return err
			}
			b = b[sn:]
		}
	}
	return nil
}

// ----------------------------------------------------------------------------
// FractionalBalance protobuf methods
// ----------------------------------------------------------------------------

func (m *FractionalBalance) Reset()                    { *m = FractionalBalance{} }
func (m *FractionalBalance) String() string            { return gogoproto.CompactTextString(m) }
func (*FractionalBalance) ProtoMessage()               {}
func (*FractionalBalance) Descriptor() ([]byte, []int) { return genesisFileDescriptorGz, []int{1} }

func (m *FractionalBalance) Marshal() ([]byte, error) {
	if m == nil {
		return []byte{}, nil
	}
	var out []byte
	if len(m.Address) > 0 {
		out = protowire.AppendTag(out, 1, protowire.BytesType)
		out = protowire.AppendString(out, m.Address)
	}
	return appendIntField(out, 2, m.Amount)
}

func (m *FractionalBalance) MarshalTo(dst []byte) (int, error) {
	bz, err := m.Marshal()
	if err != nil {
		return 0, err
	}
	return marshalToBuf(dst, bz)
}

func (m *FractionalBalance) MarshalToSizedBuffer(dst []byte) (int, error) {
	bz, err := m.Marshal()
	if err != nil {
		return 0, err
	}
	return marshalToSizedBuf(dst, bz)
}

func (m *FractionalBalance) Size() int {
	if m == nil {
		return 0
	}
	n := 0
	if len(m.Address) > 0 {
		n += protowire.SizeTag(1) + protowire.SizeBytes(len(m.Address))
	}
	amt := safeInt(m.Amount)
	amtSz := amt.Size()
	n += protowire.SizeTag(2) + protowire.SizeBytes(amtSz)
	return n
}

func (m *FractionalBalance) Unmarshal(b []byte) error {
	if m == nil {
		return errors.New("cannot unmarshal into nil FractionalBalance")
	}
	for len(b) > 0 {
		num, typ, n, err := consumeField(b)
		if err != nil {
			return err
		}
		b = b[n:]
		switch num {
		case 1:
			if typ != protowire.BytesType {
				return fmt.Errorf("FractionalBalance.address: unexpected wire type %d", typ)
			}
			v, vn := protowire.ConsumeString(b)
			if vn < 0 {
				return protowire.ParseError(vn)
			}
			m.Address = v
			b = b[vn:]
		case 2:
			if typ != protowire.BytesType {
				return fmt.Errorf("FractionalBalance.amount: unexpected wire type %d", typ)
			}
			v, vn := protowire.ConsumeBytes(b)
			if vn < 0 {
				return protowire.ParseError(vn)
			}
			if err := m.Amount.Unmarshal(v); err != nil {
				return err
			}
			b = b[vn:]
		default:
			sn, err := skipUnknown(b, num, typ)
			if err != nil {
				return err
			}
			b = b[sn:]
		}
	}
	return nil
}

// ----------------------------------------------------------------------------
// QueryRemainderRequest protobuf methods
// ----------------------------------------------------------------------------

func (m *QueryRemainderRequest) Reset()                    { *m = QueryRemainderRequest{} }
func (m *QueryRemainderRequest) String() string            { return gogoproto.CompactTextString(m) }
func (*QueryRemainderRequest) ProtoMessage()               {}
func (*QueryRemainderRequest) Descriptor() ([]byte, []int) { return queryFileDescriptorGz, []int{0} }
func (*QueryRemainderRequest) Size() int                   { return 0 }
func (*QueryRemainderRequest) Marshal() ([]byte, error)    { return []byte{}, nil }
func (*QueryRemainderRequest) MarshalTo(_ []byte) (int, error) {
	return 0, nil
}
func (*QueryRemainderRequest) MarshalToSizedBuffer(_ []byte) (int, error) {
	return 0, nil
}
func (m *QueryRemainderRequest) Unmarshal(b []byte) error {
	if m == nil {
		return errors.New("cannot unmarshal into nil QueryRemainderRequest")
	}
	for len(b) > 0 {
		num, typ, n, err := consumeField(b)
		if err != nil {
			return err
		}
		b = b[n:]
		sn, err := skipUnknown(b, num, typ)
		if err != nil {
			return err
		}
		b = b[sn:]
	}
	return nil
}

// ----------------------------------------------------------------------------
// QueryRemainderResponse protobuf methods
// ----------------------------------------------------------------------------

func (m *QueryRemainderResponse) Reset()                    { *m = QueryRemainderResponse{} }
func (m *QueryRemainderResponse) String() string            { return gogoproto.CompactTextString(m) }
func (*QueryRemainderResponse) ProtoMessage()               {}
func (*QueryRemainderResponse) Descriptor() ([]byte, []int) { return queryFileDescriptorGz, []int{1} }

func (m *QueryRemainderResponse) Marshal() ([]byte, error) {
	if m == nil {
		return []byte{}, nil
	}
	return appendCoinField(nil, 1, m.Remainder)
}

func (m *QueryRemainderResponse) MarshalTo(dst []byte) (int, error) {
	bz, err := m.Marshal()
	if err != nil {
		return 0, err
	}
	return marshalToBuf(dst, bz)
}

func (m *QueryRemainderResponse) MarshalToSizedBuffer(dst []byte) (int, error) {
	bz, err := m.Marshal()
	if err != nil {
		return 0, err
	}
	return marshalToSizedBuf(dst, bz)
}

func (m *QueryRemainderResponse) Size() int {
	if m == nil {
		return 0
	}
	sz := m.Remainder.Size()
	return protowire.SizeTag(1) + protowire.SizeBytes(sz)
}

func (m *QueryRemainderResponse) Unmarshal(b []byte) error {
	if m == nil {
		return errors.New("cannot unmarshal into nil QueryRemainderResponse")
	}
	for len(b) > 0 {
		num, typ, n, err := consumeField(b)
		if err != nil {
			return err
		}
		b = b[n:]
		switch num {
		case 1:
			if typ != protowire.BytesType {
				return fmt.Errorf("QueryRemainderResponse.remainder: unexpected wire type %d", typ)
			}
			v, vn := protowire.ConsumeBytes(b)
			if vn < 0 {
				return protowire.ParseError(vn)
			}
			if err := m.Remainder.Unmarshal(v); err != nil {
				return err
			}
			b = b[vn:]
		default:
			sn, err := skipUnknown(b, num, typ)
			if err != nil {
				return err
			}
			b = b[sn:]
		}
	}
	return nil
}

// ----------------------------------------------------------------------------
// QueryFractionalBalanceRequest protobuf methods
// ----------------------------------------------------------------------------

func (m *QueryFractionalBalanceRequest) Reset()                    { *m = QueryFractionalBalanceRequest{} }
func (m *QueryFractionalBalanceRequest) String() string            { return gogoproto.CompactTextString(m) }
func (*QueryFractionalBalanceRequest) ProtoMessage()               {}
func (*QueryFractionalBalanceRequest) Descriptor() ([]byte, []int) { return queryFileDescriptorGz, []int{2} }

func (m *QueryFractionalBalanceRequest) Marshal() ([]byte, error) {
	if m == nil || len(m.Address) == 0 {
		return []byte{}, nil
	}
	out := protowire.AppendTag(nil, 1, protowire.BytesType)
	return protowire.AppendString(out, m.Address), nil
}

func (m *QueryFractionalBalanceRequest) MarshalTo(dst []byte) (int, error) {
	bz, err := m.Marshal()
	if err != nil {
		return 0, err
	}
	return marshalToBuf(dst, bz)
}

func (m *QueryFractionalBalanceRequest) MarshalToSizedBuffer(dst []byte) (int, error) {
	bz, err := m.Marshal()
	if err != nil {
		return 0, err
	}
	return marshalToSizedBuf(dst, bz)
}

func (m *QueryFractionalBalanceRequest) Size() int {
	if m == nil || len(m.Address) == 0 {
		return 0
	}
	return protowire.SizeTag(1) + protowire.SizeBytes(len(m.Address))
}

func (m *QueryFractionalBalanceRequest) Unmarshal(b []byte) error {
	if m == nil {
		return errors.New("cannot unmarshal into nil QueryFractionalBalanceRequest")
	}
	for len(b) > 0 {
		num, typ, n, err := consumeField(b)
		if err != nil {
			return err
		}
		b = b[n:]
		switch num {
		case 1:
			if typ != protowire.BytesType {
				return fmt.Errorf("QueryFractionalBalanceRequest.address: unexpected wire type %d", typ)
			}
			v, vn := protowire.ConsumeString(b)
			if vn < 0 {
				return protowire.ParseError(vn)
			}
			m.Address = v
			b = b[vn:]
		default:
			sn, err := skipUnknown(b, num, typ)
			if err != nil {
				return err
			}
			b = b[sn:]
		}
	}
	return nil
}

// ----------------------------------------------------------------------------
// QueryFractionalBalanceResponse protobuf methods
// ----------------------------------------------------------------------------

func (m *QueryFractionalBalanceResponse) Reset()                    { *m = QueryFractionalBalanceResponse{} }
func (m *QueryFractionalBalanceResponse) String() string            { return gogoproto.CompactTextString(m) }
func (*QueryFractionalBalanceResponse) ProtoMessage()               {}
func (*QueryFractionalBalanceResponse) Descriptor() ([]byte, []int) { return queryFileDescriptorGz, []int{3} }

func (m *QueryFractionalBalanceResponse) Marshal() ([]byte, error) {
	if m == nil {
		return []byte{}, nil
	}
	return appendCoinField(nil, 1, m.FractionalBalance)
}

func (m *QueryFractionalBalanceResponse) MarshalTo(dst []byte) (int, error) {
	bz, err := m.Marshal()
	if err != nil {
		return 0, err
	}
	return marshalToBuf(dst, bz)
}

func (m *QueryFractionalBalanceResponse) MarshalToSizedBuffer(dst []byte) (int, error) {
	bz, err := m.Marshal()
	if err != nil {
		return 0, err
	}
	return marshalToSizedBuf(dst, bz)
}

func (m *QueryFractionalBalanceResponse) Size() int {
	if m == nil {
		return 0
	}
	sz := m.FractionalBalance.Size()
	return protowire.SizeTag(1) + protowire.SizeBytes(sz)
}

func (m *QueryFractionalBalanceResponse) Unmarshal(b []byte) error {
	if m == nil {
		return errors.New("cannot unmarshal into nil QueryFractionalBalanceResponse")
	}
	for len(b) > 0 {
		num, typ, n, err := consumeField(b)
		if err != nil {
			return err
		}
		b = b[n:]
		switch num {
		case 1:
			if typ != protowire.BytesType {
				return fmt.Errorf("QueryFractionalBalanceResponse.fractional_balance: unexpected wire type %d", typ)
			}
			v, vn := protowire.ConsumeBytes(b)
			if vn < 0 {
				return protowire.ParseError(vn)
			}
			if err := m.FractionalBalance.Unmarshal(v); err != nil {
				return err
			}
			b = b[vn:]
		default:
			sn, err := skipUnknown(b, num, typ)
			if err != nil {
				return err
			}
			b = b[sn:]
		}
	}
	return nil
}
