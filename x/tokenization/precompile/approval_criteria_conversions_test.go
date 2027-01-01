package tokenization

import (
	"testing"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	tokenizationtypes "github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

func TestEthSignatureChallengeToSolidity_PreservesHexSigner(t *testing.T) {
	t.Run("hex signer preserved", func(t *testing.T) {
		hexSigner := "0x1234567890AbCdEf1234567890aBcDeF12345678"
		res := ethSignatureChallengeToSolidity(&tokenizationtypes.ETHSignatureChallenge{
			Signer:             hexSigner,
			ChallengeTrackerId: "tracker-1",
			Uri:                "https://example.com",
			CustomData:         "meta",
		})
		require.Len(t, res, 4)
		require.Equal(t, common.HexToAddress(hexSigner), res[0].(common.Address))
		require.NotEqual(t, common.Address{}, res[0].(common.Address))
		require.Equal(t, "tracker-1", res[1].(string))
		require.Equal(t, "https://example.com", res[2].(string))
		require.Equal(t, "meta", res[3].(string))
	})

	t.Run("bech32 signer fallback preserved", func(t *testing.T) {
		rawBytes := []byte("01234567890123456789")
		bech32Signer := sdk.AccAddress(rawBytes).String()
		res := ethSignatureChallengeToSolidity(&tokenizationtypes.ETHSignatureChallenge{
			Signer: bech32Signer,
		})
		require.Len(t, res, 4)
		require.Equal(t, common.BytesToAddress(rawBytes), res[0].(common.Address))
	})

	t.Run("nil and empty return zero address", func(t *testing.T) {
		nilRes := ethSignatureChallengeToSolidity(nil)
		require.Len(t, nilRes, 4)
		require.Equal(t, common.Address{}, nilRes[0].(common.Address))

		emptyRes := ethSignatureChallengeToSolidity(&tokenizationtypes.ETHSignatureChallenge{})
		require.Len(t, emptyRes, 4)
		require.Equal(t, common.Address{}, emptyRes[0].(common.Address))
	})
}
