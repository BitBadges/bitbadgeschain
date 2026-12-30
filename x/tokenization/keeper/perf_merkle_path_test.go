package keeper

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/rand"
	"testing"

	sdkerrors "cosmossdk.io/errors"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"
)

func legacyCheckMerklePath(ctx sdk.Context, leaf string, expectedRoot string, aunts []*types.MerklePathItem) error {
	if ctx.GasMeter() != nil {
		ctx.GasMeter().ConsumeGas(types.MerklePathBaseGas, "merkle path leaf hash")
	}
	hashedMsgLeaf := sha256.Sum256([]byte(leaf))
	currHash := hashedMsgLeaf[:]

	for _, aunt := range aunts {
		if aunt == nil {
			return sdkerrors.Wrap(types.ErrInvalidRequest, "merkle path aunt is nil")
		}
		if ctx.GasMeter() != nil {
			ctx.GasMeter().ConsumeGas(types.MerklePathStepGas, "merkle path step")
		}
		if len(aunt.Aunt) != types.MerkleAuntHexLength {
			return sdkerrors.Wrapf(ErrDecodingHexString, "invalid aunt hex length %d (expected %d)", len(aunt.Aunt), types.MerkleAuntHexLength)
		}
		decodedAunt, err := hex.DecodeString(aunt.Aunt)
		if err != nil {
			return sdkerrors.Wrapf(ErrDecodingHexString, "error decoding aunt %s", aunt.Aunt)
		}

		var combined [64]byte
		if aunt.OnRight {
			copy(combined[:32], currHash)
			copy(combined[32:], decodedAunt)
		} else {
			copy(combined[:32], decodedAunt)
			copy(combined[32:], currHash)
		}
		parentHash := sha256.Sum256(combined[:])
		currHash = parentHash[:]
	}

	hexCurrHash := hex.EncodeToString(currHash)
	if hexCurrHash != expectedRoot {
		return sdkerrors.Wrapf(ErrRootHashInvalid, "expected root %s, got %s", expectedRoot, hexCurrHash)
	}

	return nil
}

func makeMerklePathFixture(leaf string, depth int, seed int64) (string, []*types.MerklePathItem) {
	rng := rand.New(rand.NewSource(seed))
	aunts := make([]*types.MerklePathItem, depth)
	curr := sha256.Sum256([]byte(leaf))
	for i := 0; i < depth; i++ {
		var sibling [32]byte
		for j := range sibling {
			sibling[j] = byte(rng.Intn(256))
		}
		onRight := rng.Intn(2) == 0
		aunts[i] = &types.MerklePathItem{
			Aunt:    hex.EncodeToString(sibling[:]),
			OnRight: onRight,
		}
		var combined [64]byte
		if onRight {
			copy(combined[:32], curr[:])
			copy(combined[32:], sibling[:])
		} else {
			copy(combined[:32], sibling[:])
			copy(combined[32:], curr[:])
		}
		curr = sha256.Sum256(combined[:])
	}
	return hex.EncodeToString(curr[:]), aunts
}

func TestCheckMerklePath_DifferentialAndGasParity(t *testing.T) {
	for _, depth := range []int{0, 1, 2, 10, 20} {
		leaf := fmt.Sprintf("bb1leafaddress_%d", depth)
		root, aunts := makeMerklePathFixture(leaf, depth, int64(depth+42))

		cases := []struct {
			name  string
			root  string
			aunts []*types.MerklePathItem
		}{
			{"valid", root, aunts},
			{"wrong_root", "0000000000000000000000000000000000000000000000000000000000000000", aunts},
		}
		if depth > 0 {
			badLen := make([]*types.MerklePathItem, len(aunts))
			copy(badLen, aunts)
			badLen[depth/2] = &types.MerklePathItem{Aunt: "abcd"}
			cases = append(cases, struct {
				name  string
				root  string
				aunts []*types.MerklePathItem
			}{"bad_hex_len", root, badLen})

			badHex := make([]*types.MerklePathItem, len(aunts))
			copy(badHex, aunts)
			badHex[depth/2] = &types.MerklePathItem{Aunt: "zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz"}
			cases = append(cases, struct {
				name  string
				root  string
				aunts []*types.MerklePathItem
			}{"bad_hex_chars", root, badHex})

			nilAunt := make([]*types.MerklePathItem, len(aunts))
			copy(nilAunt, aunts)
			nilAunt[depth/2] = nil
			cases = append(cases, struct {
				name  string
				root  string
				aunts []*types.MerklePathItem
			}{"nil_aunt", root, nilAunt})
		}

		for _, tc := range cases {
			ctxOpt := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
			ctxRef := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())

			gotErr := CheckMerklePath(ctxOpt, leaf, tc.root, tc.aunts)
			wantErr := legacyCheckMerklePath(ctxRef, leaf, tc.root, tc.aunts)

			if wantErr != nil {
				require.Error(t, gotErr, "depth=%d case=%s", depth, tc.name)
				require.Equal(t, wantErr.Error(), gotErr.Error(), "depth=%d case=%s", depth, tc.name)
			} else {
				require.NoError(t, gotErr, "depth=%d case=%s", depth, tc.name)
			}
			require.Equal(t, ctxRef.GasMeter().GasConsumed(), ctxOpt.GasMeter().GasConsumed(), "depth=%d case=%s GasConsumed mismatch", depth, tc.name)
		}
	}
}

func BenchmarkCheckMerklePath_Depth20(b *testing.B) {
	leaf := "bb1qypqxpq9qcrsszg2pvxq6rs0zqg3yyc5lzv7xu"
	root, aunts := makeMerklePathFixture(leaf, 20, 777)

	b.Run("Legacy", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			ctx := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
			if err := legacyCheckMerklePath(ctx, leaf, root, aunts); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Optimized", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			ctx := sdk.Context{}.WithGasMeter(storetypes.NewInfiniteGasMeter())
			if err := CheckMerklePath(ctx, leaf, root, aunts); err != nil {
				b.Fatal(err)
			}
		}
	})
}
