package keeper

import (
	"sync/atomic"

	cmtmldsa65 "github.com/cometbft/cometbft/crypto/mldsa65"
)

// WithMLDSA65PubKeyUnpackCounter returns a shallow copy of k configured to
// count invocations of cmtmldsa65.NewPubKeyFromBytes without mutating any
// package-level state or the caller's Keeper instance.
func WithMLDSA65PubKeyUnpackCounter(k Keeper) (Keeper, *atomic.Int64) {
	count := &atomic.Int64{}
	k.mldsa65PubKeyParser = func(bz []byte) (cmtmldsa65.PubKey, error) {
		count.Add(1)
		return cmtmldsa65.NewPubKeyFromBytes(bz)
	}
	return k, count
}
