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

func CmdUpdateDynamicStore() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "update-dynamic-store [store-id] [default-value] [global-enabled]",
		Short: "Broadcast message updateDynamicStore",
		Long: `Update a dynamic store. 
		
Arguments:
  store-id: The ID of the dynamic store to update
  default-value: The default value for uninitialized addresses (true/false)
  global-enabled: The global kill switch state (true = enabled, false = disabled/halted)` + "\n" + MsgHelpLinks("update-dynamic-store"),
		Args: cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) (err error) {
			argStoreId, err := types.ParseUint(args[0])
			if err != nil {
				return fmt.Errorf("invalid store-id %q: %w", args[0], err)
			}
			defaultValue, err := strconv.ParseBool(args[1])
			if err != nil {
				return err
			}
			globalEnabled, err := strconv.ParseBool(args[2])
			if err != nil {
				return err
			}

			clientCtx, err := client.GetClientTxContext(cmd)
			if err != nil {
				return err
			}

			msg := types.NewMsgUpdateDynamicStoreWithGlobalEnabled(
				clientCtx.GetFromAddress().String(),
				argStoreId,
				defaultValue,
				globalEnabled,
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
