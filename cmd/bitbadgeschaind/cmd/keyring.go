package cmd

import (
	"github.com/cosmos/cosmos-sdk/crypto/keyring"

	bitbadgesclient "github.com/bitbadges/bitbadgeschain/client"
)

// BitBadgesKeyringOption returns the keyring.Option configuring all signing
// algorithms supported by BitBadgesChain (eth_secp256k1, secp256k1, ml_dsa_65),
// keeping Ledger algorithms unchanged (eth_secp256k1, secp256k1).
func BitBadgesKeyringOption() keyring.Option {
	return bitbadgesclient.BitBadgesKeyringOption()
}
