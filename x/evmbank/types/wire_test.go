package types_test

import (
	"io"
	"strings"
	"testing"

	sdkmath "cosmossdk.io/math"
	sdk "github.com/cosmos/cosmos-sdk/types"
	evmtypes "github.com/cosmos/evm/x/vm/types"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protowire"

	"github.com/bitbadges/bitbadgeschain/x/evmbank/types"
)

func initWireTestEVMConfig(t *testing.T) {
	t.Helper()
	cfg := evmtypes.NewEVMConfigurator()
	cfg.ResetTestConfig()
	require.NoError(t, cfg.WithEVMCoinInfo(evmtypes.EvmCoinInfo{
		Denom:         "ubadge",
		ExtendedDenom: "abadge",
		DisplayDenom:  "badge",
		Decimals:      uint32(evmtypes.NineDecimals),
	}).Configure())
}

func TestWireNilReceiversAndShortBuffers(t *testing.T) {
	// Nil receivers must never panic on Marshal, Size, Unmarshal, GetBalances.
	var nilGen *types.GenesisState
	var nilFB *types.FractionalBalance
	var nilRemReq *types.QueryRemainderRequest
	var nilRemResp *types.QueryRemainderResponse
	var nilFBReq *types.QueryFractionalBalanceRequest
	var nilFBResp *types.QueryFractionalBalanceResponse

	require.Nil(t, nilGen.GetBalances())
	require.Zero(t, nilGen.Size())
	require.Zero(t, nilFB.Size())
	require.Zero(t, nilRemReq.Size())
	require.Zero(t, nilRemResp.Size())
	require.Zero(t, nilFBReq.Size())
	require.Zero(t, nilFBResp.Size())

	for _, fn := range []func() ([]byte, error){
		nilGen.Marshal,
		nilFB.Marshal,
		nilRemReq.Marshal,
		nilRemResp.Marshal,
		nilFBReq.Marshal,
		nilFBResp.Marshal,
	} {
		bz, err := fn()
		require.NoError(t, err)
		require.Empty(t, bz)
	}

	require.Error(t, nilGen.Unmarshal([]byte{0x0a, 0x00}))
	require.Error(t, nilFB.Unmarshal([]byte{0x0a, 0x00}))
	require.Error(t, nilRemReq.Unmarshal([]byte{0x08, 0x01}))
	require.Error(t, nilRemResp.Unmarshal([]byte{0x0a, 0x00}))
	require.Error(t, nilFBReq.Unmarshal([]byte{0x0a, 0x00}))
	require.Error(t, nilFBResp.Unmarshal([]byte{0x0a, 0x00}))

	// Undersized buffers must return io.ErrShortBuffer for MarshalTo and MarshalToSizedBuffer.
	addr := sdk.AccAddress(make([]byte, 20)).String()
	gs := types.NewGenesisState(
		types.FractionalBalances{types.NewFractionalBalance(addr, sdkmath.NewInt(123))},
		sdkmath.NewInt(999_999_877),
	)
	fb := &gs.Balances[0]
	remResp := &types.QueryRemainderResponse{Remainder: sdk.NewInt64Coin("abadge", 77)}
	fbReq := &types.QueryFractionalBalanceRequest{Address: addr}
	fbResp := &types.QueryFractionalBalanceResponse{FractionalBalance: sdk.NewInt64Coin("abadge", 42)}

	type sizedMarshaler interface {
		Size() int
		MarshalTo([]byte) (int, error)
		MarshalToSizedBuffer([]byte) (int, error)
	}
	for _, msg := range []sizedMarshaler{gs, fb, remResp, fbReq, fbResp} {
		require.Positive(t, msg.Size())
		short := make([]byte, msg.Size()-1)
		_, err := msg.MarshalTo(short)
		require.ErrorIs(t, err, io.ErrShortBuffer)
		_, err = msg.MarshalToSizedBuffer(short)
		require.ErrorIs(t, err, io.ErrShortBuffer)

		exact := make([]byte, msg.Size())
		n, err := msg.MarshalTo(exact)
		require.NoError(t, err)
		require.Equal(t, msg.Size(), n)

		exactSized := make([]byte, msg.Size())
		n, err = msg.MarshalToSizedBuffer(exactSized)
		require.NoError(t, err)
		require.Equal(t, msg.Size(), n)
		require.Equal(t, exact, exactSized)
	}
}

func TestWireHostileProtowireInputs(t *testing.T) {
	// Build a deeply nested start-group bomb with missing end-groups.
	groupBomb := make([]byte, 0, 128)
	for i := 0; i < 64; i++ {
		groupBomb = protowire.AppendTag(groupBomb, 99, protowire.StartGroupType)
	}

	hostileInputs := []struct {
		name string
		data []byte
	}{
		{"truncated_varint_tag", []byte{0x80}},
		{"field_number_zero", []byte{0x00, 0x01}},
		{"truncated_bytes_len_field1", []byte{0x0a, 0x10, 0x01, 0x02}},
		{"huge_length_prefix_overflow", []byte{0x0a, 0xff, 0xff, 0xff, 0xff, 0x07}},
		{"wrong_wire_type_varint_on_field1", protowire.AppendVarint(protowire.AppendTag(nil, 1, protowire.VarintType), 42)},
		{"wrong_wire_type_fixed64_on_field1", protowire.AppendFixed64(protowire.AppendTag(nil, 1, protowire.Fixed64Type), 42)},
		{"unexpected_end_group", protowire.AppendTag(nil, 1, protowire.EndGroupType)},
		{"unclosed_group_bomb", groupBomb},
		{"invalid_math_int_in_field2", protowire.AppendString(protowire.AppendTag(nil, 2, protowire.BytesType), "not-an-integer")},
	}

	for _, tc := range hostileInputs {
		t.Run(tc.name, func(t *testing.T) {
			require.Error(t, (&types.GenesisState{}).Unmarshal(tc.data))
			require.Error(t, (&types.FractionalBalance{}).Unmarshal(tc.data))
			if tc.name != "invalid_math_int_in_field2" {
				require.Error(t, (&types.QueryRemainderResponse{}).Unmarshal(tc.data))
				require.Error(t, (&types.QueryFractionalBalanceRequest{}).Unmarshal(tc.data))
				require.Error(t, (&types.QueryFractionalBalanceResponse{}).Unmarshal(tc.data))
			}
		})
	}

	// QueryRemainderRequest skips valid unknown fields (varint, bytes, 32-bit, 64-bit, matched group)
	// and rejects malformed unknown fields.
	var unknown []byte
	unknown = protowire.AppendTag(unknown, 7, protowire.VarintType)
	unknown = protowire.AppendVarint(unknown, 12345)
	unknown = protowire.AppendTag(unknown, 8, protowire.BytesType)
	unknown = protowire.AppendString(unknown, "extra")
	unknown = protowire.AppendTag(unknown, 9, protowire.Fixed32Type)
	unknown = protowire.AppendFixed32(unknown, 0xdeadbeef)
	unknown = protowire.AppendTag(unknown, 10, protowire.Fixed64Type)
	unknown = protowire.AppendFixed64(unknown, 0x0102030405060708)
	unknown = protowire.AppendTag(unknown, 11, protowire.StartGroupType)
	unknown = protowire.AppendTag(unknown, 11, protowire.EndGroupType)

	require.NoError(t, (&types.QueryRemainderRequest{}).Unmarshal(unknown))
	require.NoError(t, (&types.GenesisState{}).Unmarshal(unknown))
	require.NoError(t, (&types.FractionalBalance{}).Unmarshal(unknown))
	require.NoError(t, (&types.QueryRemainderResponse{}).Unmarshal(unknown))
	require.NoError(t, (&types.QueryFractionalBalanceRequest{}).Unmarshal(unknown))
	require.NoError(t, (&types.QueryFractionalBalanceResponse{}).Unmarshal(unknown))

	require.Error(t, (&types.QueryRemainderRequest{}).Unmarshal(groupBomb))
	require.Error(t, (&types.QueryRemainderRequest{}).Unmarshal([]byte{0x00}))
}

func TestGenesisValidationCanonicalBech32AndNilGuards(t *testing.T) {
	initWireTestEVMConfig(t)

	var nilGS *types.GenesisState
	require.Error(t, nilGS.Validate())
	require.Error(t, nilGS.ValidateBasic())

	addr := sdk.AccAddress([]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20})
	canonical := addr.String()
	upper := strings.ToUpper(canonical)
	require.NotEqual(t, canonical, upper)

	// Non-canonical uppercase Bech32 must be rejected in both Validate and ValidateBasic.
	gsUpper := types.NewGenesisState(
		types.FractionalBalances{types.NewFractionalBalance(upper, sdkmath.NewInt(500_000_000))},
		sdkmath.NewInt(500_000_000),
	)
	require.ErrorContains(t, gsUpper.Validate(), "non-canonical")
	require.ErrorContains(t, gsUpper.ValidateBasic(), "non-canonical")

	// Duplicate canonical addresses must be rejected.
	gsDup := types.NewGenesisState(
		types.FractionalBalances{
			types.NewFractionalBalance(canonical, sdkmath.NewInt(500_000_000)),
			types.NewFractionalBalance(canonical, sdkmath.NewInt(500_000_000)),
		},
		sdkmath.ZeroInt(),
	)
	require.ErrorContains(t, gsDup.Validate(), "duplicate")
	require.ErrorContains(t, gsDup.ValidateBasic(), "duplicate")

	// Nil remainder or negative remainder rejected.
	require.Error(t, (&types.GenesisState{}).Validate())
	require.Error(t, (&types.GenesisState{}).ValidateBasic())
	require.Error(t, types.NewGenesisState(nil, sdkmath.NewInt(-1)).Validate())
	require.Error(t, types.NewGenesisState(nil, sdkmath.NewInt(-1)).ValidateBasic())

	// Non-multiple of 10^9 rejected.
	gsOff := types.NewGenesisState(
		types.FractionalBalances{types.NewFractionalBalance(canonical, sdkmath.NewInt(500_000_000))},
		sdkmath.NewInt(499_999_999),
	)
	require.ErrorContains(t, gsOff.Validate(), "not a multiple")
}
