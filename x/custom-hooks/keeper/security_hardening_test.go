package keeper_test

import (
	"encoding/json"
	"strconv"

	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	minttypes "github.com/cosmos/cosmos-sdk/x/mint/types"

	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	"github.com/bitbadges/bitbadgeschain/x/custom-hooks/keeper"
	customhookstypes "github.com/bitbadges/bitbadgeschain/x/custom-hooks/types"
	tokenizationkeeper "github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
)

// TestNegativeTokenOutMinAmountRejected verifies CHAIN-M12:
// ExecuteSwapAndAction rejects a negative min_asset amount before executing any swap.
func (s *KeeperTestSuite) TestNegativeTokenOutMinAmountRejected() {
	poolID := s.prepareTestPool()
	sender := s.TestAccs[0]
	s.FundAcc(sender, sdk.Coins{sdk.NewCoin(sdk.DefaultBondDenom, osmomath.NewInt(1_000_000))})

	swapAndAction := &customhookstypes.SwapAndAction{
		UserSwap: &customhookstypes.UserSwap{
			SwapExactAssetIn: &customhookstypes.SwapExactAssetIn{
				Operations: []customhookstypes.Operation{{
					Pool:     strconv.FormatUint(poolID, 10),
					DenomIn:  sdk.DefaultBondDenom,
					DenomOut: "uatom",
				}},
			},
		},
		MinAsset: &customhookstypes.MinAsset{
			Native: &customhookstypes.NativeAsset{
				Denom:  "uatom",
				Amount: "-1",
			},
		},
		PostSwapAction: &customhookstypes.PostSwapAction{
			Transfer: &customhookstypes.TransferInfo{
				ToAddress: s.TestAccs[1].String(),
			},
		},
	}

	ack := s.keeper.ExecuteSwapAndAction(s.Ctx, sender, swapAndAction, sdk.NewCoin(sdk.DefaultBondDenom, osmomath.NewInt(100_000)), "osmo1orig")
	s.Require().False(ack.Success(), "negative min_asset amount must be rejected")
	s.Require().Contains(getAckError(ack), "invalid min_asset amount")
}

// TestBlockedRecoverAddressesRejected verifies CHAIN-M12:
// blocked module addresses are rejected as RecoverAddress, DestinationRecoverAddress,
// and local Transfer.ToAddress before executing swaps or transfers.
func (s *KeeperTestSuite) TestBlockedRecoverAddressesRejected() {
	blockedModuleAddr := authtypes.NewModuleAddress(minttypes.ModuleName)
	s.Require().True(s.App.BankKeeper.BlockedAddr(blockedModuleAddr), "precondition: mint module account must be blocked")

	k := keeper.NewKeeper(
		s.App.Logger(),
		&s.App.GammKeeper,
		s.App.BankKeeper,
		s.App.TokenizationKeeper,
		&s.App.SendmanagerKeeper,
		s.App.TransferKeeper,
		s.App.HooksICS4Wrapper,
		openChannelKeeper{},
		tokenizationkeeper.NewMsgServerImpl(s.App.TokenizationKeeper),
	)

	// 1. ValidatePostSwapAction rejects blocked ibc_transfer.ibc_info.recover_address
	ack := k.ValidatePostSwapAction(s.Ctx, &customhookstypes.PostSwapAction{
		IBCTransfer: &customhookstypes.IBCTransferInfo{
			IBCInfo: &customhookstypes.IBCInfo{
				SourceChannel:  "channel-0",
				Receiver:       "osmo1receiver",
				RecoverAddress: blockedModuleAddr.String(),
			},
		},
	})
	s.Require().False(ack.Success(), "blocked IBC recover_address must be rejected")
	s.Require().Contains(getAckError(ack), "blocked address")

	// 2. ValidatePostSwapAction rejects blocked transfer.to_address
	ack = k.ValidatePostSwapAction(s.Ctx, &customhookstypes.PostSwapAction{
		Transfer: &customhookstypes.TransferInfo{
			ToAddress: blockedModuleAddr.String(),
		},
	})
	s.Require().False(ack.Success(), "blocked local transfer to_address must be rejected")
	s.Require().Contains(getAckError(ack), "blocked address")

	// 3. ExecuteSwapAndAction rejects blocked destination_recover_address
	poolID := s.prepareTestPool()
	ack = k.ExecuteSwapAndAction(s.Ctx, s.TestAccs[0], &customhookstypes.SwapAndAction{
		UserSwap: &customhookstypes.UserSwap{
			SwapExactAssetIn: &customhookstypes.SwapExactAssetIn{
				Operations: []customhookstypes.Operation{{
					Pool:     strconv.FormatUint(poolID, 10),
					DenomIn:  sdk.DefaultBondDenom,
					DenomOut: "uatom",
				}},
			},
		},
		MinAsset: &customhookstypes.MinAsset{
			Native: &customhookstypes.NativeAsset{Denom: "uatom", Amount: "1"},
		},
		DestinationRecoverAddress: blockedModuleAddr.String(),
		PostSwapAction: &customhookstypes.PostSwapAction{
			Transfer: &customhookstypes.TransferInfo{ToAddress: s.TestAccs[1].String()},
		},
	}, sdk.NewCoin(sdk.DefaultBondDenom, osmomath.NewInt(100_000)), "osmo1orig")
	s.Require().False(ack.Success(), "blocked destination_recover_address must be rejected")
	s.Require().Contains(getAckError(ack), "blocked address")

	// 4. ExecuteTransferTokens rejects blocked recover_address when fail_on_error is false
	ack = k.ExecuteTransferTokens(s.Ctx, s.TestAccs[0], &customhookstypes.TransferTokensAction{
		CollectionId:   "1",
		Transfers:      json.RawMessage(`[{"from":"Mint","to_addresses":["bb1test"]}]`),
		FailOnError:    false,
		RecoverAddress: blockedModuleAddr.String(),
	}, sdk.NewCoin(sdk.DefaultBondDenom, osmomath.NewInt(100)), "osmo1orig")
	s.Require().False(ack.Success(), "blocked transfer_tokens recover_address must be rejected")
	s.Require().Contains(getAckError(ack), "blocked address")
}
