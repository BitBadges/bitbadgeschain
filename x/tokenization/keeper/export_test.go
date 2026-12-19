package keeper

import (
	"sync/atomic"

	cmtmldsa65 "github.com/cometbft/cometbft/crypto/mldsa65"
)

// CountMLDSA65PubKeyUnpacks executes fn while counting invocations of
// cmtmldsa65.NewPubKeyFromBytes (lattice key unpacking) in the keeper package.
func CountMLDSA65PubKeyUnpacks(fn func()) int64 {
	var count atomic.Int64
	orig := parseMLDSA65PubKey
	parseMLDSA65PubKey = func(bz []byte) (cmtmldsa65.PubKey, error) {
		count.Add(1)
		return orig(bz)
	}
	defer func() {
		parseMLDSA65PubKey = orig
	}()
	fn()
	return count.Load()
}
