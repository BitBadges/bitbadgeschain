package stableswap_test

import (
	"testing"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	stableswap "github.com/bitbadges/bitbadgeschain/x/gamm/poolmodels/stableswap"
)

func baseCreatePoolMsgGen(sender sdk.AccAddress) *stableswap.MsgCreateStableswapPool {
	testPoolAsset := sdk.Coins{
		sdk.NewCoin("atom", osmomath.NewInt(100)),
		sdk.NewCoin("osmo", osmomath.NewInt(100)),
	}

	poolParams := &stableswap.PoolParams{
		SwapFee: osmomath.NewDecWithPrec(1, 2),
		ExitFee: osmomath.ZeroDec(),
	}

	msg := &stableswap.MsgCreateStableswapPool{
		Sender:               sender.String(),
		PoolParams:           poolParams,
		InitialPoolLiquidity: testPoolAsset,
		ScalingFactors:       []uint64{1, 1},
		FuturePoolGovernor:   "",
	}

	return msg
}

func TestMsgStableSwapAdjustScalingFactorsRejectsEmptySender(t *testing.T) {
	msg := stableswap.MsgStableSwapAdjustScalingFactors{Sender: "", PoolID: 1, ScalingFactors: []uint64{1, 1}}
	require.Error(t, msg.ValidateBasic())
}
