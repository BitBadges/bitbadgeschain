package cli_test

import (
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/x/tokenization/client/cli"
)

func TestUintArgParsingDoesNotPanicOnInvalidInput(t *testing.T) {
	testCases := []struct {
		name string
		cmd  func() *cobra.Command
		args []string
	}{
		{
			name: "delete-collection non-numeric",
			cmd:  cli.CmdDeleteCollection,
			args: []string{"not-a-uint"},
		},
		{
			name: "delete-collection negative",
			cmd:  cli.CmdDeleteCollection,
			args: []string{"-1"},
		},
		{
			name: "delete-collection empty",
			cmd:  cli.CmdDeleteCollection,
			args: []string{""},
		},
		{
			name: "cast-vote invalid collection-id",
			cmd:  cli.CmdCastVote,
			args: []string{"abc", "collection", "", "approval1", "prop1", "100"},
		},
		{
			name: "cast-vote invalid yes-weight",
			cmd:  cli.CmdCastVote,
			args: []string{"1", "collection", "", "approval1", "prop1", "-5"},
		},
		{
			name: "delete-dynamic-store invalid store-id",
			cmd:  cli.CmdDeleteDynamicStore,
			args: []string{"bad-store-id"},
		},
		{
			name: "set-dynamic-store-value invalid store-id",
			cmd:  cli.CmdSetDynamicStoreValue,
			args: []string{"-42", "bb1e0w5t53nrq7p66fye6c8p0ynyhf6y24lke5430", "true"},
		},
		{
			name: "update-dynamic-store invalid store-id",
			cmd:  cli.CmdUpdateDynamicStore,
			args: []string{"invalid", "true", "true"},
		},
		{
			name: "query collection invalid id",
			cmd:  cli.CmdGetCollection,
			args: []string{"not-a-number"},
		},
		{
			name: "query collection negative id",
			cmd:  cli.CmdGetCollection,
			args: []string{"-7"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := tc.cmd()
			var err error
			require.NotPanics(t, func() {
				err = cmd.RunE(cmd, tc.args)
			})
			require.Error(t, err)
		})
	}
}
