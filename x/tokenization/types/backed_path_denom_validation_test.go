package types

import (
	"strings"
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/stretchr/testify/require"

	appparams "github.com/bitbadges/bitbadgeschain/app/params"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/testutil/sample"
)

func TestValidateCosmosCoinBackedPathDenom(t *testing.T) {
	invalidCases := []struct {
		name  string
		denom string
	}{
		{name: "empty", denom: ""},
		{name: "too short", denom: "x"},
		{name: "starts with digit", denom: "1bad"},
		{name: "contains space", denom: "bad denom"},
		{name: "too long", denom: "u" + strings.Repeat("a", 128)},
		{name: "alias denom", denom: "badgeslp:1:foo"},
		{name: "evm extended denom", denom: appparams.ExtendedCoinUnit},
	}

	for _, tc := range invalidCases {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			err := ValidateCosmosCoinBackedPathDenom(tc.denom)
			require.Error(t, err)
			require.ErrorIs(t, err, ErrInvalidRequest)
		})
	}

	validCases := []string{
		NativeDenom,
		USDCDenom,
		"ibc/1234567890ABCDEF",
		"factory/bb1abc/token",
		"badges:1:wrapped",
	}
	for _, denom := range validCases {
		t.Run("accept_"+denom, func(t *testing.T) {
			require.NoError(t, ValidateCosmosCoinBackedPathDenom(denom))
		})
	}
}

func TestBackedPathMessageValidationRejectsMalformedDenom(t *testing.T) {
	creator := sample.AccAddress()
	badDenoms := []string{"", "x", "1bad", "bad denom", "badgeslp:1:foo", appparams.ExtendedCoinUnit}

	for _, denom := range badDenoms {
		t.Run("universal_update_rejects_"+denom, func(t *testing.T) {
			msg := &MsgUniversalUpdateCollection{
				Creator:             creator,
				CollectionId:        sdkmath.ZeroUint(),
				ValidTokenIds:       oneTestRange(),
				CollectionApprovals: []*CollectionApproval{},
				Invariants: &InvariantsAddObject{
					CosmosCoinBackedPath: testBackedPathAddObject(denom),
				},
			}
			err := msg.ValidateBasic()
			require.Error(t, err)
			require.ErrorIs(t, err, ErrInvalidRequest)
		})

		t.Run("create_collection_rejects_"+denom, func(t *testing.T) {
			msg := &MsgCreateCollection{
				Creator:             creator,
				ValidTokenIds:       oneTestRange(),
				CollectionApprovals: []*CollectionApproval{},
				Invariants: &InvariantsAddObject{
					CosmosCoinBackedPath: testBackedPathAddObject(denom),
				},
			}
			err := msg.ValidateBasic()
			require.Error(t, err)
			require.ErrorIs(t, err, ErrInvalidRequest)
		})
	}

	for _, goodDenom := range []string{NativeDenom, USDCDenom, "factory/bb1abc/token"} {
		t.Run("accepts_"+goodDenom, func(t *testing.T) {
			updateMsg := &MsgUniversalUpdateCollection{
				Creator:             creator,
				CollectionId:        sdkmath.ZeroUint(),
				ValidTokenIds:       oneTestRange(),
				CollectionApprovals: []*CollectionApproval{},
				Invariants: &InvariantsAddObject{
					CosmosCoinBackedPath: testBackedPathAddObject(goodDenom),
				},
			}
			require.NoError(t, updateMsg.ValidateBasic())

			createMsg := &MsgCreateCollection{
				Creator:             creator,
				ValidTokenIds:       oneTestRange(),
				CollectionApprovals: []*CollectionApproval{},
				Invariants: &InvariantsAddObject{
					CosmosCoinBackedPath: testBackedPathAddObject(goodDenom),
				},
			}
			require.NoError(t, createMsg.ValidateBasic())
		})
	}
}
