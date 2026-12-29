package cli

import (
	"fmt"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"

	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/client/flags"
	"github.com/spf13/cobra"
)

func CmdGetCollection() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "collection [id]",
		Short: "Query collection",
		Long:  QueryHelpLinks("collection"),
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) (err error) {
			reqId, err := types.ParseUint(args[0])
			if err != nil {
				return fmt.Errorf("invalid collection id %q: %w", args[0], err)
			}

			clientCtx, err := client.GetClientTxContext(cmd)
			if err != nil {
				return err
			}

			queryClient := types.NewQueryClient(clientCtx)

			params := &types.QueryGetCollectionRequest{
				CollectionId: reqId.String(),
			}

			res, err := queryClient.GetCollection(cmd.Context(), params)
			if err != nil {
				return err
			}

			return clientCtx.PrintProto(res)
		},
	}

	flags.AddQueryFlagsToCmd(cmd)

	return cmd
}
