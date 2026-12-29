package cli

import (
	"fmt"
	"strconv"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"

	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/client/flags"
	"github.com/cosmos/cosmos-sdk/client/tx"
	"github.com/spf13/cobra"
)

func CmdSetDynamicStoreValue() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "set-dynamic-store-value [store-id] [address] [value]",
		Short: "Broadcast message setDynamicStoreValue",
		Long:  MsgHelpLinks("set-dynamic-store-value"),
		Args:  cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) (err error) {
			argStoreId, err := types.ParseUint(args[0])
			if err != nil {
				return fmt.Errorf("invalid store-id %q: %w", args[0], err)
			}
			argAddress := args[1]
			argValue, err := strconv.ParseBool(args[2])
			if err != nil {
				return err
			}

			clientCtx, err := client.GetClientTxContext(cmd)
			if err != nil {
				return err
			}

			msg := types.NewMsgSetDynamicStoreValue(
				clientCtx.GetFromAddress().String(),
				argStoreId,
				argAddress,
				argValue,
			)
			if err := msg.ValidateBasic(); err != nil {
				return err
			}
			return tx.GenerateOrBroadcastTxCLI(clientCtx, cmd.Flags(), msg)
		},
	}

	flags.AddTxFlagsToCmd(cmd)

	return cmd
}
