package client

import (
	"bufio"

	sdkclient "github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/client/flags"
	"github.com/cosmos/cosmos-sdk/crypto/hd"
	"github.com/cosmos/cosmos-sdk/crypto/keyring"
	cosmosevmclient "github.com/cosmos/evm/client"
	evmclientkeys "github.com/cosmos/evm/client/keys"
	evmhd "github.com/cosmos/evm/crypto/hd"
	"github.com/spf13/cobra"
)

// BitBadgesKeyringOption returns a keyring.Option enabling all account signing
// algorithms supported by BitBadgesChain:
//   - eth_secp256k1 (Ethereum / EVM keys; preserved first as default)
//   - secp256k1 (Cosmos SDK keys)
//   - ml_dsa_65 (FIPS 204 post-quantum keys)
//
// Ledger hardware algorithms remain unchanged (eth_secp256k1, secp256k1)
// because Ledger devices do not support ML-DSA-65.
func BitBadgesKeyringOption() keyring.Option {
	ethOpt := evmhd.EthSecp256k1Option()
	return func(options *keyring.Options) {
		ethOpt(options)
		if !options.SupportedAlgos.Contains(hd.MlDsa65) {
			algos := make(keyring.SigningAlgoList, len(options.SupportedAlgos), len(options.SupportedAlgos)+1)
			copy(algos, options.SupportedAlgos)
			options.SupportedAlgos = append(algos, hd.MlDsa65)
		}
	}
}

// KeyCommands wraps Cosmos EVM's KeyCommands to provide Ethereum- and
// ML-DSA-65-compatible key management. It strips empty-name separator commands
// (such as flags.LineBreak) that otherwise sort to the top of Cobra's
// alphabetical help listing as a blank row, and overrides the `add` subcommand
// so `keys add --algo ml_dsa_65` uses BitBadgesKeyringOption instead of
// bb-cosmos-evm's hardcoded EthSecp256k1Option.
func KeyCommands(defaultNodeHome string, defaultToEthKeys bool) *cobra.Command {
	cmd := cosmosevmclient.KeyCommands(defaultNodeHome, defaultToEthKeys)
	for _, sub := range cmd.Commands() {
		switch sub.Name() {
		case "":
			cmd.RemoveCommand(sub)
		case "add":
			sub.RunE = runAddCmd
		}
	}
	return cmd
}

func runAddCmd(cmd *cobra.Command, args []string) error {
	clientCtx := sdkclient.GetClientContextFromCmd(cmd).WithKeyringOptions(BitBadgesKeyringOption())
	clientCtx, err := sdkclient.ReadPersistentCommandFlags(clientCtx, cmd.Flags())
	if err != nil {
		return err
	}

	// bb-cosmos-evm's evmclientkeys.RunAddCmd handles --dry-run by creating an
	// in-memory keyring hardcoded to evmhd.EthSecp256k1Option(), which rejects
	// ml_dsa_65. Substitute an in-memory keyring configured with
	// BitBadgesKeyringOption() so --dry-run works for all supported algorithms
	// without touching disk.
	if dryRun, _ := cmd.Flags().GetBool(flags.FlagDryRun); dryRun {
		multisigKeys, _ := cmd.Flags().GetStringSlice("multisig")
		if len(multisigKeys) == 0 {
			clientCtx = clientCtx.WithKeyring(keyring.NewInMemory(clientCtx.Codec, BitBadgesKeyringOption()))
			if err := cmd.Flags().Set(flags.FlagDryRun, "false"); err == nil {
				defer func() { _ = cmd.Flags().Set(flags.FlagDryRun, "true") }()
			}
		}
	}

	buf := bufio.NewReader(clientCtx.Input)
	return evmclientkeys.RunAddCmd(clientCtx, cmd, args, buf)
}
