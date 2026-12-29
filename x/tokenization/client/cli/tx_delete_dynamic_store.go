package cli

import (
	"fmt"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"

	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/client/flags"
	"github.com/cosmos/cosmos-sdk/client/tx"
	"github.com/spf13/cobra"
)

func CmdDeleteDynamicStore() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "delete-dynamic-store [store-id]",
		Short: "Broadcast message deleteDynamicStore",
		Long:  MsgHelpLinks("delete-dynamic-store"),
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) (err error) {
			argStoreId, err := types.ParseUint(args[0])
			if err != nil {
				return fmt.Errorf("invalid store-id %q: %w", args[0], err)
			}

			clientCtx, err := client.GetClientTxContext(cmd)
			if err != nil {
				return err
			}

			msg := types.NewMsgDeleteDynamicStore(
				clientCtx.GetFromAddress().String(),
				argStoreId,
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
