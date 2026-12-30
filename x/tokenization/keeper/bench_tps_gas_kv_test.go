package keeper_test

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	abci "github.com/cometbft/cometbft/abci/types"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	signingtypes "github.com/cosmos/cosmos-sdk/types/tx/signing"
	authsigning "github.com/cosmos/cosmos-sdk/x/auth/signing"
	banktestutil "github.com/cosmos/cosmos-sdk/x/bank/testutil"
	transfertypes "github.com/lfdt-ibc/ibc-go/v11/modules/apps/transfer/types"
	channeltypes "github.com/lfdt-ibc/ibc-go/v11/modules/core/04-channel/types"
	porttypes "github.com/lfdt-ibc/ibc-go/v11/modules/core/05-port/types"
	ibcexported "github.com/lfdt-ibc/ibc-go/v11/modules/core/exported"
	"github.com/stretchr/testify/require"

	bitbadgesapp "github.com/bitbadges/bitbadgeschain/app"
	appparams "github.com/bitbadges/bitbadgeschain/app/params"
	v35 "github.com/bitbadges/bitbadgeschain/app/upgrades/v35"
	"github.com/bitbadges/bitbadgeschain/third_party/osmomath"
	customhooks "github.com/bitbadges/bitbadgeschain/x/custom-hooks"
	customhookskeeper "github.com/bitbadges/bitbadgeschain/x/custom-hooks/keeper"
	"github.com/bitbadges/bitbadgeschain/x/gamm/poolmodels/balancer"
	ibchooks "github.com/bitbadges/bitbadgeschain/x/ibc-hooks"
	ibchookstypes "github.com/bitbadges/bitbadgeschain/x/ibc-hooks/types"
	ibcratelimithooks "github.com/bitbadges/bitbadgeschain/x/ibc-rate-limit/hooks"
	ibcratelimittypes "github.com/bitbadges/bitbadgeschain/x/ibc-rate-limit/types"
	"github.com/bitbadges/bitbadgeschain/x/poolmanager"
	poolmanagertypes "github.com/bitbadges/bitbadgeschain/x/poolmanager/types"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/keeper"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

const (
	// Mainnet consensus limits (see app/upgrades/v35/upgrades.go).
	benchMainnetBlockMaxGas  = uint64(v35.BlockMaxGas) // 100,000,000 gas
	benchMainnetBlockTimeSec = 5.0
	benchStressTxGasLimit    = uint64(50_000_000)
)

// =============================================================================
// KVStore & GasMeter Profiling Instrumentation (Zero Core SDK Edits)
// =============================================================================

type kvPrefixCounter struct {
	Gets            uint64 `json:"gets"`
	Has             uint64 `json:"has"`
	Sets            uint64 `json:"sets"`
	Deletes         uint64 `json:"deletes"`
	ValBytesRead    uint64 `json:"val_bytes_read"`
	ValBytesWritten uint64 `json:"val_bytes_written"`
}

type kvProfileStats struct {
	Gets             uint64                      `json:"gets"`
	Has              uint64                      `json:"has"`
	Sets             uint64                      `json:"sets"`
	Deletes          uint64                      `json:"deletes"`
	Iterators        uint64                      `json:"iterators"`
	ReverseIterators uint64                      `json:"reverse_iterators"`
	IterNexts        uint64                      `json:"iter_nexts"`
	KeyBytesRead     uint64                      `json:"key_bytes_read"`
	ValBytesRead     uint64                      `json:"val_bytes_read"`
	KeyBytesWritten  uint64                      `json:"key_bytes_written"`
	ValBytesWritten  uint64                      `json:"val_bytes_written"`
	ByPrefix         map[string]*kvPrefixCounter `json:"-"`
}

func newKVProfileStats() *kvProfileStats {
	return &kvProfileStats{
		ByPrefix: make(map[string]*kvPrefixCounter, 16),
	}
}

func (s *kvProfileStats) prefix(name string) *kvPrefixCounter {
	c, ok := s.ByPrefix[name]
	if !ok {
		c = &kvPrefixCounter{}
		s.ByPrefix[name] = c
	}
	return c
}

func (s *kvProfileStats) merge(other *kvProfileStats) {
	s.Gets += other.Gets
	s.Has += other.Has
	s.Sets += other.Sets
	s.Deletes += other.Deletes
	s.Iterators += other.Iterators
	s.ReverseIterators += other.ReverseIterators
	s.IterNexts += other.IterNexts
	s.KeyBytesRead += other.KeyBytesRead
	s.ValBytesRead += other.ValBytesRead
	s.KeyBytesWritten += other.KeyBytesWritten
	s.ValBytesWritten += other.ValBytesWritten
	for k, v := range other.ByPrefix {
		dst := s.prefix(k)
		dst.Gets += v.Gets
		dst.Has += v.Has
		dst.Sets += v.Sets
		dst.Deletes += v.Deletes
		dst.ValBytesRead += v.ValBytesRead
		dst.ValBytesWritten += v.ValBytesWritten
	}
}

func classifyKVKey(storeName string, key []byte) string {
	if len(key) == 0 {
		return storeName + ":empty"
	}
	switch storeName {
	case types.StoreKey:
		switch key[0] {
		case 0x01:
			return "tokenization:Collection"
		case 0x02:
			return "tokenization:UserBalance"
		case 0x03:
			return "tokenization:NextCollectionId"
		case 0x04:
			return "tokenization:UsedClaimChallenge"
		case 0x06:
			return "tokenization:AddressList"
		case 0x07:
			return "tokenization:ApprovalTracker"
		case 0x0A:
			return "tokenization:NextAddressListId"
		case 0x0B:
			return "tokenization:ApprovalVersion"
		case 0x0D:
			return "tokenization:DynamicStore"
		case 0x0E:
			return "tokenization:NextDynamicStoreId"
		case 0x0F:
			return "tokenization:DynamicStoreValue"
		case 0x10:
			return "tokenization:ETHSignatureTracker"
		case 0x11:
			return "tokenization:ReservedProtocolAddr"
		case 0x13:
			return "tokenization:PoolAddressCache"
		case 0x14:
			return "tokenization:VotingTracker"
		case 0x15:
			return "tokenization:CollectionStats"
		case 0x16:
			return "tokenization:VotingChallengeTracker"
		case 'p':
			return "tokenization:Params"
		default:
			return fmt.Sprintf("tokenization:0x%02x", key[0])
		}
	case ibcratelimittypes.StoreKey:
		switch key[0] {
		case 'p':
			return "ibc-rate-limit:Params"
		case 0x01:
			return "ibc-rate-limit:ChannelFlow"
		case 0x02:
			return "ibc-rate-limit:ChannelFlowWindow"
		case 0x03:
			return "ibc-rate-limit:UniqueSenders"
		case 0x04:
			return "ibc-rate-limit:UniqueSendersWindow"
		case 0x05:
			return "ibc-rate-limit:AddressTransferData"
		case 0x06:
			return "ibc-rate-limit:AddressTransferWindow"
		case 0x07:
			return "ibc-rate-limit:PendingSend"
		case 0x08:
			return "ibc-rate-limit:PendingReceive"
		default:
			return fmt.Sprintf("ibc-rate-limit:0x%02x", key[0])
		}
	case "bank":
		switch key[0] {
		case 0x00:
			return "bank:Supply"
		case 0x01:
			return "bank:DenomMetadata"
		case 0x02:
			return "bank:Balances"
		case 0x03:
			return "bank:DenomAddressIndex"
		case 0x04:
			return "bank:SendEnabled"
		case 0x05:
			return "bank:Params"
		default:
			return fmt.Sprintf("bank:0x%02x", key[0])
		}
	case "acc":
		switch key[0] {
		case 0x01:
			return "acc:Account"
		case 0x02:
			return "acc:GlobalAccountNum"
		default:
			return fmt.Sprintf("acc:0x%02x", key[0])
		}
	case "gamm":
		switch key[0] {
		case 0x01:
			return "gamm:NextPoolId"
		case 0x02:
			return "gamm:Pools"
		case 0x03:
			return "gamm:TotalLiquidity"
		default:
			return fmt.Sprintf("gamm:0x%02x", key[0])
		}
	case "poolmanager":
		switch key[0] {
		case 0x01:
			return "poolmanager:NextPoolId"
		case 0x02:
			return "poolmanager:SwapModuleRouter"
		case 0x03:
			return "poolmanager:PoolVolume"
		case 0x04:
			return "poolmanager:DenomTradePairTakerFee"
		case 0x0A:
			return "poolmanager:TakerFeeSkimAccrual"
		case 0x0B:
			return "poolmanager:TakerFeeShare"
		case 0x0C:
			return "poolmanager:RegisteredAlloyPool"
		case 0x0E:
			return "poolmanager:Params"
		default:
			return fmt.Sprintf("poolmanager:0x%02x", key[0])
		}
	default:
		return fmt.Sprintf("%s:0x%02x", storeName, key[0])
	}
}

type countingMultiStore struct {
	inner storetypes.MultiStore
	stats *kvProfileStats
}

func (m *countingMultiStore) GetStoreType() storetypes.StoreType { return m.inner.GetStoreType() }
func (m *countingMultiStore) CacheWrap() storetypes.CacheWrap    { return m.CacheMultiStore() }
func (m *countingMultiStore) CacheMultiStore() storetypes.CacheMultiStore {
	cms := m.inner.CacheMultiStore()
	return &countingCacheMultiStore{
		countingMultiStore: countingMultiStore{inner: cms, stats: m.stats},
		cacheInner:         cms,
	}
}
func (m *countingMultiStore) CacheMultiStoreWithVersion(version int64) (storetypes.CacheMultiStore, error) {
	cms, err := m.inner.CacheMultiStoreWithVersion(version)
	if err != nil {
		return nil, err
	}
	return &countingCacheMultiStore{
		countingMultiStore: countingMultiStore{inner: cms, stats: m.stats},
		cacheInner:         cms,
	}, nil
}
func (m *countingMultiStore) GetStore(key storetypes.StoreKey) storetypes.Store {
	return m.inner.GetStore(key)
}
func (m *countingMultiStore) GetKVStore(key storetypes.StoreKey) storetypes.KVStore {
	return &countingKVStore{
		inner:     m.inner.GetKVStore(key),
		storeName: key.Name(),
		stats:     m.stats,
	}
}
func (m *countingMultiStore) GetObjKVStore(key storetypes.StoreKey) storetypes.ObjKVStore {
	return m.inner.GetObjKVStore(key)
}
func (m *countingMultiStore) LatestVersion() int64 { return m.inner.LatestVersion() }

type countingCacheMultiStore struct {
	countingMultiStore
	cacheInner storetypes.CacheMultiStore
}

func (m *countingCacheMultiStore) Write() { m.cacheInner.Write() }

type countingKVStore struct {
	inner     storetypes.KVStore
	storeName string
	stats     *kvProfileStats
}

func (s *countingKVStore) GetStoreType() storetypes.StoreType { return s.inner.GetStoreType() }
func (s *countingKVStore) CacheWrap() storetypes.CacheWrap    { return s.inner.CacheWrap() }

func (s *countingKVStore) Get(key []byte) []byte {
	val := s.inner.Get(key)
	s.stats.Gets++
	s.stats.KeyBytesRead += uint64(len(key))
	s.stats.ValBytesRead += uint64(len(val))
	p := s.stats.prefix(classifyKVKey(s.storeName, key))
	p.Gets++
	p.ValBytesRead += uint64(len(val))
	return val
}

func (s *countingKVStore) Has(key []byte) bool {
	ok := s.inner.Has(key)
	s.stats.Has++
	s.stats.KeyBytesRead += uint64(len(key))
	p := s.stats.prefix(classifyKVKey(s.storeName, key))
	p.Has++
	return ok
}

func (s *countingKVStore) Set(key, value []byte) {
	s.stats.Sets++
	s.stats.KeyBytesWritten += uint64(len(key))
	s.stats.ValBytesWritten += uint64(len(value))
	p := s.stats.prefix(classifyKVKey(s.storeName, key))
	p.Sets++
	p.ValBytesWritten += uint64(len(value))
	s.inner.Set(key, value)
}

func (s *countingKVStore) Delete(key []byte) {
	s.stats.Deletes++
	s.stats.KeyBytesWritten += uint64(len(key))
	p := s.stats.prefix(classifyKVKey(s.storeName, key))
	p.Deletes++
	s.inner.Delete(key)
}

func (s *countingKVStore) Iterator(start, end []byte) storetypes.Iterator {
	s.stats.Iterators++
	return &countingIterator{inner: s.inner.Iterator(start, end), stats: s.stats}
}

func (s *countingKVStore) ReverseIterator(start, end []byte) storetypes.Iterator {
	s.stats.ReverseIterators++
	return &countingIterator{inner: s.inner.ReverseIterator(start, end), stats: s.stats}
}

type countingIterator struct {
	inner storetypes.Iterator
	stats *kvProfileStats
}

func (it *countingIterator) Domain() (start, end []byte) { return it.inner.Domain() }
func (it *countingIterator) Valid() bool                 { return it.inner.Valid() }
func (it *countingIterator) Next() {
	it.stats.IterNexts++
	it.inner.Next()
}
func (it *countingIterator) Key() []byte {
	k := it.inner.Key()
	it.stats.KeyBytesRead += uint64(len(k))
	return k
}
func (it *countingIterator) Value() []byte {
	v := it.inner.Value()
	it.stats.ValBytesRead += uint64(len(v))
	return v
}
func (it *countingIterator) Error() error { return it.inner.Error() }
func (it *countingIterator) Close() error { return it.inner.Close() }

type gasDescCounter struct {
	Calls uint64 `json:"calls"`
	Gas   uint64 `json:"gas"`
}

type gasProfileStats struct {
	TotalGas     uint64                     `json:"total_gas"`
	KVReadGas    uint64                     `json:"kv_read_gas"`
	KVWriteGas   uint64                     `json:"kv_write_gas"`
	CustomGas    uint64                     `json:"custom_gas"`
	ByDescriptor map[string]*gasDescCounter `json:"-"`
}

func newGasProfileStats() *gasProfileStats {
	return &gasProfileStats{
		ByDescriptor: make(map[string]*gasDescCounter, 16),
	}
}

func (g *gasProfileStats) merge(other *gasProfileStats) {
	g.TotalGas += other.TotalGas
	g.KVReadGas += other.KVReadGas
	g.KVWriteGas += other.KVWriteGas
	g.CustomGas += other.CustomGas
	for desc, c := range other.ByDescriptor {
		dst, ok := g.ByDescriptor[desc]
		if !ok {
			dst = &gasDescCounter{}
			g.ByDescriptor[desc] = dst
		}
		dst.Calls += c.Calls
		dst.Gas += c.Gas
	}
}

type profilingGasMeter struct {
	inner storetypes.GasMeter
	stats *gasProfileStats
}

func newProfilingGasMeter(limit storetypes.Gas) *profilingGasMeter {
	return &profilingGasMeter{
		inner: storetypes.NewGasMeter(limit),
		stats: newGasProfileStats(),
	}
}

func (m *profilingGasMeter) GasConsumed() storetypes.Gas        { return m.inner.GasConsumed() }
func (m *profilingGasMeter) GasConsumedToLimit() storetypes.Gas { return m.inner.GasConsumedToLimit() }
func (m *profilingGasMeter) GasRemaining() storetypes.Gas       { return m.inner.GasRemaining() }
func (m *profilingGasMeter) Limit() storetypes.Gas              { return m.inner.Limit() }
func (m *profilingGasMeter) IsPastLimit() bool                  { return m.inner.IsPastLimit() }
func (m *profilingGasMeter) IsOutOfGas() bool                   { return m.inner.IsOutOfGas() }
func (m *profilingGasMeter) String() string                     { return m.inner.String() }

func (m *profilingGasMeter) ConsumeGas(amount storetypes.Gas, descriptor string) {
	m.inner.ConsumeGas(amount, descriptor)
	m.stats.TotalGas += amount
	c, ok := m.stats.ByDescriptor[descriptor]
	if !ok {
		c = &gasDescCounter{}
		m.stats.ByDescriptor[descriptor] = c
	}
	c.Calls++
	c.Gas += amount
	switch descriptor {
	case "ReadFlat", "ReadPerByte", "Has", "IterNextFlat":
		m.stats.KVReadGas += amount
	case "WriteFlat", "WritePerByte", "Delete":
		m.stats.KVWriteGas += amount
	default:
		m.stats.CustomGas += amount
	}
}

func (m *profilingGasMeter) RefundGas(amount storetypes.Gas, descriptor string) {
	m.inner.RefundGas(amount, descriptor)
	if m.stats.TotalGas >= amount {
		m.stats.TotalGas -= amount
	} else {
		m.stats.TotalGas = 0
	}
}

// =============================================================================
// Metrics Aggregation & Reporting Types
// =============================================================================

type descriptorShare struct {
	Descriptor string  `json:"descriptor"`
	AvgCalls   float64 `json:"avg_calls"`
	AvgGas     float64 `json:"avg_gas"`
	PctOfTotal float64 `json:"pct_of_total"`
}

type prefixShare struct {
	Prefix             string  `json:"prefix"`
	AvgGets            float64 `json:"avg_gets"`
	AvgHas             float64 `json:"avg_has"`
	AvgSets            float64 `json:"avg_sets"`
	AvgDeletes         float64 `json:"avg_deletes"`
	AvgValBytesRead    float64 `json:"avg_val_bytes_read"`
	AvgValBytesWritten float64 `json:"avg_val_bytes_written"`
}

type workloadReport struct {
	Name                   string            `json:"name"`
	Category               string            `json:"category"`
	TxCount                int               `json:"tx_count"`
	TotalExecMs            float64           `json:"total_exec_ms"`
	CommitMs               float64           `json:"commit_ms"`
	TotalBlockMs           float64           `json:"total_block_ms"`
	SerialExecTPS          float64           `json:"serial_exec_tps"`
	SerialEndToEndTPS      float64           `json:"serial_end_to_end_tps"`
	AvgLatencyUs           float64           `json:"avg_latency_us"`
	P50LatencyUs           float64           `json:"p50_latency_us"`
	P95LatencyUs           float64           `json:"p95_latency_us"`
	P99LatencyUs           float64           `json:"p99_latency_us"`
	AvgGasPerTx            float64           `json:"avg_gas_per_tx"`
	AvgKVReadGas           float64           `json:"avg_kv_read_gas"`
	AvgKVWriteGas          float64           `json:"avg_kv_write_gas"`
	AvgCustomGas           float64           `json:"avg_custom_gas"`
	GasLimitedMaxTxsBlock  float64           `json:"gas_limited_max_txs_per_block"`
	GasLimitedTPS5s        float64           `json:"gas_limited_tps_5s"`
	GasRateLimiterGapRatio float64           `json:"gas_rate_limiter_gap_ratio"`
	AvgKVGets              float64           `json:"avg_kv_gets"`
	AvgKVHas               float64           `json:"avg_kv_has"`
	AvgKVSets              float64           `json:"avg_kv_sets"`
	AvgKVDeletes           float64           `json:"avg_kv_deletes"`
	AvgKVIterators         float64           `json:"avg_kv_iterators"`
	AvgKVIterNexts         float64           `json:"avg_kv_iter_nexts"`
	AvgKVReadBytes         float64           `json:"avg_kv_read_bytes"`
	AvgKVWriteBytes        float64           `json:"avg_kv_write_bytes"`
	TopGasDescriptors      []descriptorShare `json:"top_gas_descriptors"`
	TopKVPrefixes          []prefixShare     `json:"top_kv_prefixes"`
}

type blockSweepReport struct {
	ProfileName           string  `json:"profile_name"`
	Layer                 string  `json:"layer"`
	BlockSizeTxs          int     `json:"block_size_txs"`
	ExecMs                float64 `json:"exec_ms"`
	CommitMs              float64 `json:"commit_ms"`
	TotalBlockFloorMs     float64 `json:"total_block_floor_ms"`
	RawExecTPS            float64 `json:"raw_exec_tps"`
	EndToEndTPS           float64 `json:"end_to_end_tps"`
	AvgLatencyUs          float64 `json:"avg_latency_us"`
	P50LatencyUs          float64 `json:"p50_latency_us"`
	P95LatencyUs          float64 `json:"p95_latency_us"`
	P99LatencyUs          float64 `json:"p99_latency_us"`
	TotalBlockGas         uint64  `json:"total_block_gas"`
	AvgGasPerTx           float64 `json:"avg_gas_per_tx"`
	FitsMainnet100MGas    bool    `json:"fits_mainnet_100m_gas"`
	GasLimitedMaxTxsBlock float64 `json:"gas_limited_max_txs_per_block"`
	GasLimitedTPS5s       float64 `json:"gas_limited_tps_5s"`
	GasRateLimiterGap     float64 `json:"gas_rate_limiter_gap_ratio"`
	AvgKVGets             float64 `json:"avg_kv_gets"`
	AvgKVSets             float64 `json:"avg_kv_sets"`
}

type stressBenchmarkSuiteReport struct {
	TimestampUTC       string             `json:"timestamp_utc"`
	GoVersion          string             `json:"go_version"`
	GOOS               string             `json:"goos"`
	GOARCH             string             `json:"goarch"`
	GOMAXPROCS         int                `json:"gomaxprocs"`
	StressMode         bool               `json:"stress_mode"`
	MainnetBlockMaxGas uint64             `json:"mainnet_block_max_gas"`
	MainnetBlockTimeS  float64            `json:"mainnet_block_time_sec"`
	Workloads          []workloadReport   `json:"workloads"`
	BlockSweeps        []blockSweepReport `json:"block_sweeps"`
}

func percentileDurationUs(sorted []time.Duration, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(math.Ceil(p*float64(len(sorted)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return float64(sorted[idx].Nanoseconds()) / 1000.0
}

func buildWorkloadReport(
	name, category string,
	latencies []time.Duration,
	totalExec, commitDur time.Duration,
	kv *kvProfileStats,
	gas *gasProfileStats,
) workloadReport {
	n := len(latencies)
	sorted := make([]time.Duration, n)
	copy(sorted, latencies)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })

	var sumNs int64
	for _, d := range sorted {
		sumNs += d.Nanoseconds()
	}
	avgLatUs := float64(sumNs) / float64(n) / 1000.0
	execMs := float64(totalExec.Nanoseconds()) / 1e6
	commitMs := float64(commitDur.Nanoseconds()) / 1e6
	totalBlockMs := execMs + commitMs
	execTPS := float64(n) / totalExec.Seconds()
	e2eTPS := float64(n) / (totalExec + commitDur).Seconds()

	avgGas := float64(gas.TotalGas) / float64(n)
	var gasMaxTxs, gasTPS5s, gapRatio float64
	if avgGas > 0 {
		gasMaxTxs = float64(benchMainnetBlockMaxGas) / avgGas
		gasTPS5s = gasMaxTxs / benchMainnetBlockTimeSec
		gapRatio = execTPS / gasTPS5s
	}

	topDescs := make([]descriptorShare, 0, len(gas.ByDescriptor))
	for desc, c := range gas.ByDescriptor {
		pct := 0.0
		if gas.TotalGas > 0 {
			pct = 100.0 * float64(c.Gas) / float64(gas.TotalGas)
		}
		topDescs = append(topDescs, descriptorShare{
			Descriptor: desc,
			AvgCalls:   float64(c.Calls) / float64(n),
			AvgGas:     float64(c.Gas) / float64(n),
			PctOfTotal: pct,
		})
	}
	sort.Slice(topDescs, func(i, j int) bool {
		if topDescs[i].AvgGas == topDescs[j].AvgGas {
			return topDescs[i].Descriptor < topDescs[j].Descriptor
		}
		return topDescs[i].AvgGas > topDescs[j].AvgGas
	})
	if len(topDescs) > 8 {
		topDescs = topDescs[:8]
	}

	topPrefixes := make([]prefixShare, 0, len(kv.ByPrefix))
	for pfx, c := range kv.ByPrefix {
		topPrefixes = append(topPrefixes, prefixShare{
			Prefix:             pfx,
			AvgGets:            float64(c.Gets) / float64(n),
			AvgHas:             float64(c.Has) / float64(n),
			AvgSets:            float64(c.Sets) / float64(n),
			AvgDeletes:         float64(c.Deletes) / float64(n),
			AvgValBytesRead:    float64(c.ValBytesRead) / float64(n),
			AvgValBytesWritten: float64(c.ValBytesWritten) / float64(n),
		})
	}
	sort.Slice(topPrefixes, func(i, j int) bool {
		opsI := topPrefixes[i].AvgGets + topPrefixes[i].AvgHas + topPrefixes[i].AvgSets + topPrefixes[i].AvgDeletes
		opsJ := topPrefixes[j].AvgGets + topPrefixes[j].AvgHas + topPrefixes[j].AvgSets + topPrefixes[j].AvgDeletes
		if opsI == opsJ {
			return topPrefixes[i].Prefix < topPrefixes[j].Prefix
		}
		return opsI > opsJ
	})
	if len(topPrefixes) > 10 {
		topPrefixes = topPrefixes[:10]
	}

	return workloadReport{
		Name:                   name,
		Category:               category,
		TxCount:                n,
		TotalExecMs:            execMs,
		CommitMs:               commitMs,
		TotalBlockMs:           totalBlockMs,
		SerialExecTPS:          execTPS,
		SerialEndToEndTPS:      e2eTPS,
		AvgLatencyUs:           avgLatUs,
		P50LatencyUs:           percentileDurationUs(sorted, 0.50),
		P95LatencyUs:           percentileDurationUs(sorted, 0.95),
		P99LatencyUs:           percentileDurationUs(sorted, 0.99),
		AvgGasPerTx:            avgGas,
		AvgKVReadGas:           float64(gas.KVReadGas) / float64(n),
		AvgKVWriteGas:          float64(gas.KVWriteGas) / float64(n),
		AvgCustomGas:           float64(gas.CustomGas) / float64(n),
		GasLimitedMaxTxsBlock:  gasMaxTxs,
		GasLimitedTPS5s:        gasTPS5s,
		GasRateLimiterGapRatio: gapRatio,
		AvgKVGets:              float64(kv.Gets) / float64(n),
		AvgKVHas:               float64(kv.Has) / float64(n),
		AvgKVSets:              float64(kv.Sets) / float64(n),
		AvgKVDeletes:           float64(kv.Deletes) / float64(n),
		AvgKVIterators:         float64(kv.Iterators+kv.ReverseIterators) / float64(n),
		AvgKVIterNexts:         float64(kv.IterNexts) / float64(n),
		AvgKVReadBytes:         float64(kv.KeyBytesRead+kv.ValBytesRead) / float64(n),
		AvgKVWriteBytes:        float64(kv.KeyBytesWritten+kv.ValBytesWritten) / float64(n),
		TopGasDescriptors:      topDescs,
		TopKVPrefixes:          topPrefixes,
	}
}

// =============================================================================
// Bench Harness: Real App + RootMulti + GasKV + Pools + IBC Rate-Limit & Hooks
// =============================================================================

type benchAccount struct {
	priv *secp256k1.PrivKey
	addr sdk.AccAddress
	bech string
}

type benchIBCApp struct {
	app *bitbadgesapp.App
}

func (m *benchIBCApp) SetICS4Wrapper(porttypes.ICS4Wrapper) {}
func (m *benchIBCApp) OnChanOpenInit(sdk.Context, channeltypes.Order, []string, string, string, channeltypes.Counterparty, string) (string, error) {
	return "ics20-1", nil
}
func (m *benchIBCApp) OnChanOpenTry(sdk.Context, channeltypes.Order, []string, string, string, channeltypes.Counterparty, string) (string, error) {
	return "ics20-1", nil
}
func (m *benchIBCApp) OnChanOpenAck(sdk.Context, string, string, string, string) error { return nil }
func (m *benchIBCApp) OnChanOpenConfirm(sdk.Context, string, string) error             { return nil }
func (m *benchIBCApp) OnChanCloseInit(sdk.Context, string, string) error               { return nil }
func (m *benchIBCApp) OnChanCloseConfirm(sdk.Context, string, string) error            { return nil }
func (m *benchIBCApp) OnAcknowledgementPacket(sdk.Context, string, channeltypes.Packet, []byte, sdk.AccAddress) error {
	return nil
}
func (m *benchIBCApp) OnTimeoutPacket(sdk.Context, string, channeltypes.Packet, sdk.AccAddress) error {
	return nil
}

// OnRecvPacket mirrors ICS-20 voucher crediting into x/bank so the benchmark
// captures real bank KV reads/writes alongside rate-limit & custom-hooks compliance.
func (m *benchIBCApp) OnRecvPacket(ctx sdk.Context, _ string, packet channeltypes.Packet, _ sdk.AccAddress) ibcexported.Acknowledgement {
	var data transfertypes.FungibleTokenPacketData
	if err := json.Unmarshal(packet.GetData(), &data); err != nil {
		return channeltypes.NewErrorAcknowledgement(err)
	}
	amt, ok := sdkmath.NewIntFromString(data.Amount)
	if !ok || !amt.IsPositive() {
		return channeltypes.NewErrorAcknowledgement(fmt.Errorf("invalid amount %q", data.Amount))
	}
	recvAddr, err := sdk.AccAddressFromBech32(data.Receiver)
	if err != nil {
		return channeltypes.NewErrorAcknowledgement(err)
	}
	denom := transfertypes.ExtractDenomFromPath(
		fmt.Sprintf("%s/%s/%s", packet.DestinationPort, packet.DestinationChannel, data.Denom),
	).IBCDenom()
	coins := sdk.NewCoins(sdk.NewCoin(denom, amt))
	if err := m.app.BankKeeper.MintCoins(ctx, "mint", coins); err != nil {
		return channeltypes.NewErrorAcknowledgement(err)
	}
	if err := m.app.BankKeeper.SendCoinsFromModuleToAccount(ctx, "mint", recvAddr, coins); err != nil {
		return channeltypes.NewErrorAcknowledgement(err)
	}
	return channeltypes.NewResultAcknowledgement([]byte{1})
}

type benchEnv struct {
	t                testing.TB
	app              *bitbadgesapp.App
	tokMsgServer     types.MsgServer
	pmMsgServer      poolmanagertypes.MsgServer
	ibcMiddleware    ibchooks.IBCMiddleware
	height           int64
	blockTime        time.Time
	accounts         []benchAccount
	royaltyRecipient benchAccount
	// Fixture IDs
	directColID    sdkmath.Uint
	trackerColID   sdkmath.Uint
	royaltyColID   sdkmath.Uint
	batchColID     sdkmath.Uint
	updateColID    sdkmath.Uint
	aliasColID     sdkmath.Uint
	ibcHookColID   sdkmath.Uint
	aliasDenom     string
	stdPoolID      uint64
	aliasPoolID    uint64
	ibcChannelID   string
	ibcLocalDenom  string
	ibcSeq         uint64
	ibcHookSenders []string
	ibcHookRecvs   []string
	updateNonce    uint64
}

func makeBenchAccount(seed int) benchAccount {
	secret := make([]byte, 32)
	for i := range secret {
		secret[i] = byte((seed*31 + i*17 + 7) & 0xff)
	}
	secret[0] |= 1
	priv := &secp256k1.PrivKey{Key: secret}
	addr := sdk.AccAddress(priv.PubKey().Address())
	return benchAccount{
		priv: priv,
		addr: addr,
		bech: addr.String(),
	}
}

func newBenchEnv(t testing.TB, numAccounts int) *benchEnv {
	t.Helper()

	app := bitbadgesapp.Setup(false)
	blockTime := time.Unix(1_735_000_000, 0).UTC()
	// Flush InitChain genesis state into CommitMultiStore via block 1.
	_, err := app.FinalizeBlock(&abci.RequestFinalizeBlock{
		Height: 1,
		Time:   blockTime,
	})
	require.NoError(t, err)
	_, err = app.Commit()
	require.NoError(t, err)

	height := app.LastBlockHeight() + 1
	blockTime = blockTime.Add(5 * time.Second)
	ctx := app.NewUncachedContext(false, cmtproto.Header{
		Height: height,
		Time:   blockTime,
	})

	env := &benchEnv{
		t:                t,
		app:              app,
		tokMsgServer:     keeper.NewMsgServerImpl(app.TokenizationKeeper),
		pmMsgServer:      poolmanager.NewMsgServerImpl(&app.PoolManagerKeeper),
		height:           height,
		blockTime:        blockTime,
		accounts:         make([]benchAccount, numAccounts),
		royaltyRecipient: makeBenchAccount(9999),
		ibcChannelID:     "channel-7",
	}

	// Fund accounts with generous ubadge + uatom for royalties, swaps, and gas fees.
	fundCoins := sdk.NewCoins(
		sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(1_000_000_000_000_000)),
		sdk.NewCoin("uatom", sdkmath.NewInt(1_000_000_000_000_000)),
	)
	for i := 0; i < numAccounts; i++ {
		acc := makeBenchAccount(i + 1)
		env.accounts[i] = acc
		baseAcc := app.AccountKeeper.NewAccountWithAddress(ctx, acc.addr)
		app.AccountKeeper.SetAccount(ctx, baseAcc)
		require.NoError(t, banktestutil.FundAccount(ctx, app.BankKeeper, acc.addr, fundCoins))
	}
	royAcc := app.AccountKeeper.NewAccountWithAddress(ctx, env.royaltyRecipient.addr)
	app.AccountKeeper.SetAccount(ctx, royAcc)
	require.NoError(t, banktestutil.FundAccount(ctx, app.BankKeeper, env.royaltyRecipient.addr, fundCoins))

	creator := env.accounts[0]
	fullRange := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
	oneRange := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}
	valid100 := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(100)}}
	defaultBal := &types.UserBalanceStore{
		AutoApproveSelfInitiatedOutgoingTransfers: true,
		AutoApproveSelfInitiatedIncomingTransfers: true,
		AutoApproveAllIncomingTransfers:           true,
	}

	// Helper to create a collection and mint a huge supply to creator.
	createAndMint := func(approvals []*types.CollectionApproval, aliasPaths []*types.AliasPathAddObject) sdkmath.Uint {
		mintApproval := &types.CollectionApproval{
			FromListId:        types.MintAddress,
			ToListId:          "AllWithoutMint",
			InitiatedByListId: "AllWithoutMint",
			TransferTimes:     fullRange,
			TokenIds:          valid100,
			OwnershipTimes:    fullRange,
			ApprovalId:        "mint-supply",
			ApprovalCriteria: &types.ApprovalCriteria{
				OverridesFromOutgoingApprovals: true,
				OverridesToIncomingApprovals:   true,
			},
		}
		allApprovals := append([]*types.CollectionApproval{mintApproval}, approvals...)
		resp, err := env.tokMsgServer.UniversalUpdateCollection(sdk.WrapSDKContext(ctx), &types.MsgUniversalUpdateCollection{
			Creator:                     creator.bech,
			CollectionId:                sdkmath.ZeroUint(),
			UpdateValidTokenIds:         true,
			ValidTokenIds:               valid100,
			UpdateCollectionApprovals:   true,
			CollectionApprovals:         allApprovals,
			UpdateCollectionPermissions: true,
			CollectionPermissions:       &types.CollectionPermissions{},
			UpdateCollectionMetadata:    true,
			CollectionMetadata:          &types.CollectionMetadata{Uri: "ipfs://bench-collection"},
			UpdateCustomData:            true,
			CustomData:                  `{"bench":true}`,
			DefaultBalances:             defaultBal,
			AliasPathsToAdd:             aliasPaths,
		})
		require.NoError(t, err)

		// Mint 100,000,000 tokens to creator for stress sweeps.
		_, err = env.tokMsgServer.TransferTokens(sdk.WrapSDKContext(ctx), &types.MsgTransferTokens{
			Creator:      creator.bech,
			CollectionId: resp.CollectionId,
			Transfers: []*types.Transfer{{
				From:        types.MintAddress,
				ToAddresses: []string{creator.bech},
				Balances: []*types.Balance{{
					Amount:         sdkmath.NewUint(100_000_000),
					TokenIds:       oneRange,
					OwnershipTimes: fullRange,
				}},
				PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
					ApprovalId:    "mint-supply",
					ApprovalLevel: "collection",
					Version:       sdkmath.ZeroUint(),
				}},
			}},
		})
		require.NoError(t, err)
		return resp.CollectionId
	}

	// 1. Direct transfer collection (open transfer approval, auto-approved user flags).
	env.directColID = createAndMint([]*types.CollectionApproval{{
		FromListId:        "AllWithoutMint",
		ToListId:          "AllWithoutMint",
		InitiatedByListId: "AllWithoutMint",
		TransferTimes:     fullRange,
		TokenIds:          valid100,
		OwnershipTimes:    fullRange,
		ApprovalId:        "open-transfer",
		ApprovalCriteria:  &types.ApprovalCriteria{},
	}}, nil)

	// 2. Collection-approved transfer with MaxNumTransfers + ApprovalAmounts trackers.
	env.trackerColID = createAndMint([]*types.CollectionApproval{{
		FromListId:        "AllWithoutMint",
		ToListId:          "AllWithoutMint",
		InitiatedByListId: "AllWithoutMint",
		TransferTimes:     fullRange,
		TokenIds:          valid100,
		OwnershipTimes:    fullRange,
		ApprovalId:        "tracked-transfer",
		ApprovalCriteria: &types.ApprovalCriteria{
			MaxNumTransfers: &types.MaxNumTransfers{
				OverallMaxNumTransfers:        sdkmath.NewUint(1_000_000),
				PerFromAddressMaxNumTransfers: sdkmath.NewUint(1_000_000),
				AmountTrackerId:               "tracked-count",
			},
			ApprovalAmounts: &types.ApprovalAmounts{
				OverallApprovalAmount:        sdkmath.NewUint(1_000_000_000),
				PerFromAddressApprovalAmount: sdkmath.NewUint(1_000_000_000),
				AmountTrackerId:              "tracked-amount",
			},
			OverridesToIncomingApprovals: true,
		},
	}}, nil)

	// 3. Coin-transfer + royalty collection (requires 10,000 ubadge royalty + 0.1% protocol fee).
	env.royaltyColID = createAndMint([]*types.CollectionApproval{{
		FromListId:        "AllWithoutMint",
		ToListId:          "AllWithoutMint",
		InitiatedByListId: "AllWithoutMint",
		TransferTimes:     fullRange,
		TokenIds:          valid100,
		OwnershipTimes:    fullRange,
		ApprovalId:        "royalty-transfer",
		ApprovalCriteria: &types.ApprovalCriteria{
			CoinTransfers: []*types.CoinTransfer{{
				To: env.royaltyRecipient.bech,
				Coins: []*sdk.Coin{{
					Denom:  appparams.BaseCoinUnit,
					Amount: sdkmath.NewInt(10_000),
				}},
			}},
			OverridesToIncomingApprovals: true,
		},
	}}, nil)

	// 4. Batch 10-recipient collection.
	env.batchColID = createAndMint([]*types.CollectionApproval{{
		FromListId:        "AllWithoutMint",
		ToListId:          "AllWithoutMint",
		InitiatedByListId: "AllWithoutMint",
		TransferTimes:     fullRange,
		TokenIds:          valid100,
		OwnershipTimes:    fullRange,
		ApprovalId:        "batch-transfer",
		ApprovalCriteria:  &types.ApprovalCriteria{},
	}}, nil)

	// 5. Update target collection.
	env.updateColID = createAndMint(nil, nil)

	// 6. Alias badgeslp: collection + AMM pool.
	env.aliasColID = createAndMint([]*types.CollectionApproval{{
		FromListId:        "AllWithoutMint",
		ToListId:          "AllWithoutMint",
		InitiatedByListId: "AllWithoutMint",
		TransferTimes:     fullRange,
		TokenIds:          oneRange,
		OwnershipTimes:    fullRange,
		ApprovalId:        "alias-pool-transfer",
		ApprovalCriteria: &types.ApprovalCriteria{
			OverridesFromOutgoingApprovals: false,
			OverridesToIncomingApprovals:   true,
		},
	}}, []*types.AliasPathAddObject{{
		Denom: "benchalias",
		Conversion: &types.ConversionWithoutDenom{
			SideA: &types.ConversionSideA{Amount: sdkmath.NewUint(1)},
			SideB: []*types.Balance{{
				Amount:         sdkmath.NewUint(1),
				TokenIds:       oneRange,
				OwnershipTimes: fullRange,
			}},
		},
		Symbol:     "BALIAS",
		DenomUnits: []*types.DenomUnit{{Decimals: sdkmath.NewUint(6), Symbol: "benchalias", IsDefaultDisplay: true}},
	}})
	env.aliasDenom = keeper.AliasDenomPrefix + env.aliasColID.String() + ":benchalias"

	// 7. IBC custom-hooks transfer_tokens compliance collection (mintable via IBC hook).
	env.ibcHookColID = createAndMint([]*types.CollectionApproval{{
		FromListId:        types.MintAddress,
		ToListId:          "AllWithoutMint",
		InitiatedByListId: "AllWithoutMint",
		TransferTimes:     fullRange,
		TokenIds:          oneRange,
		OwnershipTimes:    fullRange,
		ApprovalId:        "ibc-hook-claim",
		ApprovalCriteria: &types.ApprovalCriteria{
			MaxNumTransfers: &types.MaxNumTransfers{
				OverallMaxNumTransfers: sdkmath.NewUint(1_000_000),
				AmountTrackerId:        "ibc-claim-tracker",
			},
			OverridesFromOutgoingApprovals: true,
			OverridesToIncomingApprovals:   true,
		},
	}}, nil)

	// 8. Standard AMM Balancer Pool (ubadge / uatom, 0.3% swap fee).
	swapFee := osmomath.MustNewDecFromStr("0.003")
	stdPoolID, err := app.PoolManagerKeeper.CreatePool(ctx, balancer.NewMsgCreateBalancerPool(
		creator.addr,
		balancer.PoolParams{SwapFee: swapFee, ExitFee: osmomath.ZeroDec()},
		[]balancer.PoolAsset{
			{Weight: osmomath.NewInt(1), Token: sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(100_000_000_000))},
			{Weight: osmomath.NewInt(1), Token: sdk.NewCoin("uatom", sdkmath.NewInt(100_000_000_000))},
		},
	))
	require.NoError(t, err)
	env.stdPoolID = stdPoolID

	// 9. Alias AMM Balancer Pool (ubadge / badgeslp:<id>:benchalias, 0.3% swap fee).
	aliasPoolID, err := app.PoolManagerKeeper.CreatePool(ctx, balancer.NewMsgCreateBalancerPool(
		creator.addr,
		balancer.PoolParams{SwapFee: swapFee, ExitFee: osmomath.ZeroDec()},
		[]balancer.PoolAsset{
			{Weight: osmomath.NewInt(1), Token: sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(100_000_000_000))},
			{Weight: osmomath.NewInt(1), Token: sdk.NewCoin(env.aliasDenom, sdkmath.NewInt(10_000_000))},
		},
	))
	require.NoError(t, err)
	env.aliasPoolID = aliasPoolID

	// Seed a few accounts with alias tokens so alias sells work from multiple accounts too.
	for i := 1; i < len(env.accounts) && i <= 16; i++ {
		_, err = env.tokMsgServer.TransferTokens(sdk.WrapSDKContext(ctx), &types.MsgTransferTokens{
			Creator:      creator.bech,
			CollectionId: env.aliasColID,
			Transfers: []*types.Transfer{{
				From:        types.MintAddress,
				ToAddresses: []string{env.accounts[i].bech},
				Balances: []*types.Balance{{
					Amount:         sdkmath.NewUint(100_000),
					TokenIds:       oneRange,
					OwnershipTimes: fullRange,
				}},
				PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
					ApprovalId:    "mint-supply",
					ApprovalLevel: "collection",
					Version:       sdkmath.ZeroUint(),
				}},
			}},
		})
		require.NoError(t, err)
	}

	// 10. Configure realistic multi-timeframe IBC rate-limit compliance rules + CombinedIBCHooks.
	env.ibcLocalDenom = transfertypes.ExtractDenomFromPath(
		fmt.Sprintf("transfer/%s/uatom", env.ibcChannelID),
	).IBCDenom()
	rlParams := ibcratelimittypes.DefaultParams()
	rlParams.RateLimits = []ibcratelimittypes.RateLimitConfig{{
		ChannelId: env.ibcChannelID,
		Denom:     env.ibcLocalDenom,
		SupplyShiftLimits: []ibcratelimittypes.TimeframeLimit{
			{
				MaxAmount:         sdkmath.NewInt(1_000_000_000_000),
				TimeframeType:     ibcratelimittypes.TimeframeType_TIMEFRAME_TYPE_HOUR,
				TimeframeDuration: 1,
			},
			{
				MaxAmount:         sdkmath.NewInt(10_000_000_000_000),
				TimeframeType:     ibcratelimittypes.TimeframeType_TIMEFRAME_TYPE_DAY,
				TimeframeDuration: 1,
			},
		},
		UniqueSenderLimits: []ibcratelimittypes.UniqueSenderLimit{{
			MaxUniqueSenders:  10_000,
			TimeframeType:     ibcratelimittypes.TimeframeType_TIMEFRAME_TYPE_DAY,
			TimeframeDuration: 1,
		}},
		AddressLimits: []ibcratelimittypes.AddressLimit{{
			MaxTransfers:      100_000,
			MaxAmount:         sdkmath.NewInt(1_000_000_000_000),
			TimeframeType:     ibcratelimittypes.TimeframeType_TIMEFRAME_TYPE_HOUR,
			TimeframeDuration: 1,
		}},
	}}
	require.NoError(t, app.IBCRateLimitKeeper.SetParams(ctx, rlParams))

	bech32Prefix := sdk.GetConfig().GetBech32AccountAddrPrefix()
	customHooksKeeper := customhookskeeper.NewKeeper(
		app.Logger(),
		&app.GammKeeper,
		app.BankKeeper,
		app.TokenizationKeeper,
		&app.SendmanagerKeeper,
		app.TransferKeeper,
		app.HooksICS4Wrapper,
		app.IBCKeeper.ChannelKeeper,
		env.tokMsgServer,
	)
	ch := customhooks.NewCustomHooks(customHooksKeeper, bech32Prefix)
	rlHooks := ibcratelimithooks.NewRateLimitOverrideHooks(app.IBCRateLimitKeeper)
	combined := &bitbadgesapp.CombinedIBCHooks{
		RateLimitOverrideHooks: rlHooks,
		CustomHooks:            ch,
	}
	ics4 := ibchooks.NewICS4Middleware(app.IBCKeeper.ChannelKeeper, combined)
	env.ibcMiddleware = ibchooks.NewIBCMiddleware(&benchIBCApp{app: app}, &ics4)

	// Pre-compute derived intermediate senders for IBC hook packets.
	env.ibcHookSenders = make([]string, 32)
	env.ibcHookRecvs = make([]string, 32)
	for i := range env.ibcHookSenders {
		orig := fmt.Sprintf("cosmos1benchsender%024d", i)
		env.ibcHookSenders[i] = orig
		derived, err := ibchookstypes.DeriveIntermediateSender(env.ibcChannelID, orig, bech32Prefix)
		require.NoError(t, err)
		env.ibcHookRecvs[i] = derived
	}

	// Commit initial fixture state to IAVL so subsequent blocks run against realistic committed trees.
	app.CommitMultiStore().Commit()
	env.height++
	env.blockTime = env.blockTime.Add(5 * time.Second)
	return env
}

// =============================================================================
// Workload Executors (Executed on a Profiled Per-Tx Context)
// =============================================================================

func (e *benchEnv) execWorkloadTx(ctx sdk.Context, workload string, idx int) error {
	creator := e.accounts[0]
	recip := e.accounts[1+(idx%(len(e.accounts)-1))]
	fullRange := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
	oneRange := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}
	valid100 := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(100)}}
	wctx := sdk.WrapSDKContext(ctx)

	switch workload {
	case "1a_collection_create_simple":
		_, err := e.tokMsgServer.UniversalUpdateCollection(wctx, &types.MsgUniversalUpdateCollection{
			Creator:             creator.bech,
			CollectionId:        sdkmath.ZeroUint(),
			UpdateValidTokenIds: true,
			ValidTokenIds:       valid100,
			DefaultBalances: &types.UserBalanceStore{
				AutoApproveSelfInitiatedOutgoingTransfers: true,
				AutoApproveSelfInitiatedIncomingTransfers: true,
			},
		})
		return err

	case "1b_collection_create_rich":
		_, err := e.tokMsgServer.UniversalUpdateCollection(wctx, &types.MsgUniversalUpdateCollection{
			Creator:                   creator.bech,
			CollectionId:              sdkmath.ZeroUint(),
			UpdateValidTokenIds:       true,
			ValidTokenIds:             valid100,
			UpdateCollectionApprovals: true,
			CollectionApprovals: []*types.CollectionApproval{
				{
					FromListId:        types.MintAddress,
					ToListId:          "AllWithoutMint",
					InitiatedByListId: creator.bech,
					TransferTimes:     fullRange,
					TokenIds:          valid100,
					OwnershipTimes:    fullRange,
					ApprovalId:        "rich-mint",
					ApprovalCriteria: &types.ApprovalCriteria{
						OverridesFromOutgoingApprovals: true,
						OverridesToIncomingApprovals:   true,
					},
				},
				{
					FromListId:        "AllWithoutMint",
					ToListId:          "AllWithoutMint",
					InitiatedByListId: "AllWithoutMint",
					TransferTimes:     fullRange,
					TokenIds:          valid100,
					OwnershipTimes:    fullRange,
					ApprovalId:        "rich-transfer",
					ApprovalCriteria: &types.ApprovalCriteria{
						MaxNumTransfers: &types.MaxNumTransfers{
							OverallMaxNumTransfers: sdkmath.NewUint(50_000),
							AmountTrackerId:        "rich-tracker",
						},
					},
				},
				{
					FromListId:        "AllWithoutMint",
					ToListId:          "AllWithoutMint",
					InitiatedByListId: "AllWithoutMint",
					TransferTimes:     fullRange,
					TokenIds:          oneRange,
					OwnershipTimes:    fullRange,
					ApprovalId:        "rich-royalty",
					ApprovalCriteria: &types.ApprovalCriteria{
						CoinTransfers: []*types.CoinTransfer{{
							To: e.royaltyRecipient.bech,
							Coins: []*sdk.Coin{{
								Denom:  appparams.BaseCoinUnit,
								Amount: sdkmath.NewInt(5_000),
							}},
						}},
					},
				},
			},
			UpdateCollectionMetadata: true,
			CollectionMetadata:       &types.CollectionMetadata{Uri: fmt.Sprintf("ipfs://QmRichCollectionMetadata%06d", idx)},
			UpdateTokenMetadata:      true,
			TokenMetadata: []*types.TokenMetadata{{
				Uri:      "ipfs://QmRichTokenMetadata/{id}",
				TokenIds: valid100,
			}},
			UpdateStandards:             true,
			Standards:                   []string{"NFTs", "Badges", "Liquid"},
			UpdateCustomData:            true,
			CustomData:                  fmt.Sprintf(`{"tier":"rich","seq":%d,"category":"benchmark"}`, idx),
			UpdateCollectionPermissions: true,
			CollectionPermissions: &types.CollectionPermissions{
				CanUpdateCollectionMetadata: []*types.ActionPermission{{PermanentlyPermittedTimes: fullRange}},
				CanUpdateTokenMetadata:      []*types.TokenIdsActionPermission{{PermanentlyPermittedTimes: fullRange}},
				CanUpdateStandards:          []*types.ActionPermission{{PermanentlyPermittedTimes: fullRange}},
				CanUpdateCustomData:         []*types.ActionPermission{{PermanentlyPermittedTimes: fullRange}},
			},
			DefaultBalances: &types.UserBalanceStore{
				AutoApproveSelfInitiatedOutgoingTransfers: true,
				AutoApproveSelfInitiatedIncomingTransfers: true,
				AutoApproveAllIncomingTransfers:           true,
			},
		})
		return err

	case "1c_collection_update":
		e.updateNonce++
		_, err := e.tokMsgServer.UniversalUpdateCollection(wctx, &types.MsgUniversalUpdateCollection{
			Creator:                  creator.bech,
			CollectionId:             e.updateColID,
			UpdateCollectionMetadata: true,
			CollectionMetadata:       &types.CollectionMetadata{Uri: fmt.Sprintf("ipfs://QmUpdatedMeta%08d", e.updateNonce)},
			UpdateCustomData:         true,
			CustomData:               fmt.Sprintf(`{"updated_nonce":%d}`, e.updateNonce),
		})
		return err

	case "2a_transfer_direct":
		_, err := e.tokMsgServer.TransferTokens(wctx, &types.MsgTransferTokens{
			Creator:      creator.bech,
			CollectionId: e.directColID,
			Transfers: []*types.Transfer{{
				From:        creator.bech,
				ToAddresses: []string{recip.bech},
				Balances: []*types.Balance{{
					Amount:         sdkmath.OneUint(),
					TokenIds:       oneRange,
					OwnershipTimes: fullRange,
				}},
				PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
					ApprovalId:    "open-transfer",
					ApprovalLevel: "collection",
					Version:       sdkmath.ZeroUint(),
				}},
			}},
		})
		return err

	case "2b_transfer_approved_tracker":
		_, err := e.tokMsgServer.TransferTokens(wctx, &types.MsgTransferTokens{
			Creator:      creator.bech,
			CollectionId: e.trackerColID,
			Transfers: []*types.Transfer{{
				From:        creator.bech,
				ToAddresses: []string{recip.bech},
				Balances: []*types.Balance{{
					Amount:         sdkmath.OneUint(),
					TokenIds:       oneRange,
					OwnershipTimes: fullRange,
				}},
				PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
					ApprovalId:    "tracked-transfer",
					ApprovalLevel: "collection",
					Version:       sdkmath.ZeroUint(),
				}},
			}},
		})
		return err

	case "2c_transfer_coin_royalty":
		_, err := e.tokMsgServer.TransferTokens(wctx, &types.MsgTransferTokens{
			Creator:      creator.bech,
			CollectionId: e.royaltyColID,
			Transfers: []*types.Transfer{{
				From:        creator.bech,
				ToAddresses: []string{recip.bech},
				Balances: []*types.Balance{{
					Amount:         sdkmath.OneUint(),
					TokenIds:       oneRange,
					OwnershipTimes: fullRange,
				}},
				PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
					ApprovalId:    "royalty-transfer",
					ApprovalLevel: "collection",
					Version:       sdkmath.ZeroUint(),
				}},
			}},
		})
		return err

	case "2d_transfer_batch_10":
		recips := make([]string, 10)
		for i := 0; i < 10; i++ {
			recips[i] = e.accounts[1+((idx*10+i)%(len(e.accounts)-1))].bech
		}
		_, err := e.tokMsgServer.TransferTokens(wctx, &types.MsgTransferTokens{
			Creator:      creator.bech,
			CollectionId: e.batchColID,
			Transfers: []*types.Transfer{{
				From:        creator.bech,
				ToAddresses: recips,
				Balances: []*types.Balance{{
					Amount:         sdkmath.OneUint(),
					TokenIds:       oneRange,
					OwnershipTimes: fullRange,
				}},
				PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
					ApprovalId:    "batch-transfer",
					ApprovalLevel: "collection",
					Version:       sdkmath.ZeroUint(),
				}},
			}},
		})
		return err

	case "3a_swap_standard_amm":
		// Alternate direction so pool reserves stay balanced across 1,000+ swaps.
		inDenom, outDenom := appparams.BaseCoinUnit, "uatom"
		if idx%2 == 1 {
			inDenom, outDenom = "uatom", appparams.BaseCoinUnit
		}
		_, err := e.pmMsgServer.SwapExactAmountIn(wctx, &poolmanagertypes.MsgSwapExactAmountIn{
			Sender: recip.bech,
			Routes: []poolmanagertypes.SwapAmountInRoute{{
				PoolId:        e.stdPoolID,
				TokenOutDenom: outDenom,
			}},
			TokenIn:           sdk.NewCoin(inDenom, sdkmath.NewInt(1_000_000)),
			TokenOutMinAmount: osmomath.NewInt(1),
		})
		return err

	case "3b_swap_alias_buy_badgeslp":
		trader := e.accounts[1+(idx%16)]
		_, err := e.pmMsgServer.SwapExactAmountIn(wctx, &poolmanagertypes.MsgSwapExactAmountIn{
			Sender: trader.bech,
			Routes: []poolmanagertypes.SwapAmountInRoute{{
				PoolId:        e.aliasPoolID,
				TokenOutDenom: e.aliasDenom,
			}},
			TokenIn:           sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(50_000)),
			TokenOutMinAmount: osmomath.NewInt(1),
		})
		return err

	case "3c_swap_alias_sell_badgeslp":
		trader := e.accounts[1+(idx%16)]
		_, err := e.pmMsgServer.SwapExactAmountIn(wctx, &poolmanagertypes.MsgSwapExactAmountIn{
			Sender: trader.bech,
			Routes: []poolmanagertypes.SwapAmountInRoute{{
				PoolId:        e.aliasPoolID,
				TokenOutDenom: appparams.BaseCoinUnit,
			}},
			TokenIn:           sdk.NewCoin(e.aliasDenom, sdkmath.NewInt(5)),
			TokenOutMinAmount: osmomath.NewInt(1),
		})
		return err

	case "4a_ibc_recv_rate_limit":
		e.ibcSeq++
		senderIdx := idx % len(e.ibcHookSenders)
		pktData := transfertypes.FungibleTokenPacketData{
			Denom:    "uatom",
			Amount:   "10000",
			Sender:   e.ibcHookSenders[senderIdx],
			Receiver: recip.bech,
			Memo:     "",
		}
		raw, err := json.Marshal(pktData)
		if err != nil {
			return err
		}
		pkt := channeltypes.Packet{
			Sequence:           e.ibcSeq,
			SourcePort:         "transfer",
			SourceChannel:      "channel-0",
			DestinationPort:    "transfer",
			DestinationChannel: e.ibcChannelID,
			Data:               raw,
		}
		ack := e.ibcMiddleware.OnRecvPacket(ctx, "ics20-1", pkt, creator.addr)
		if ack == nil || !ack.Success() {
			return fmt.Errorf("ibc recv rate limit failed: %v", ack)
		}
		return nil

	case "4b_ibc_recv_rate_limit_tok_hook":
		e.ibcSeq++
		senderIdx := idx % len(e.ibcHookSenders)
		memo := fmt.Sprintf(`{
			"transfer_tokens": {
				"collection_id": "%s",
				"transfers": [{
					"from": "Mint",
					"to_addresses": ["%s"],
					"balances": [{
						"amount": "1",
						"ownership_times": [{"start": "1", "end": "18446744073709551615"}],
						"token_ids": [{"start": "1", "end": "1"}]
					}],
					"prioritized_approvals": [{
						"approval_id": "ibc-hook-claim",
						"approval_level": "collection",
						"approver_address": "",
						"version": "0"
					}]
				}],
				"fail_on_error": true
			}
		}`, e.ibcHookColID.String(), recip.bech)
		pktData := transfertypes.FungibleTokenPacketData{
			Denom:    "uatom",
			Amount:   "10000",
			Sender:   e.ibcHookSenders[senderIdx],
			Receiver: e.ibcHookRecvs[senderIdx],
			Memo:     memo,
		}
		raw, err := json.Marshal(pktData)
		if err != nil {
			return err
		}
		pkt := channeltypes.Packet{
			Sequence:           e.ibcSeq,
			SourcePort:         "transfer",
			SourceChannel:      "channel-0",
			DestinationPort:    "transfer",
			DestinationChannel: e.ibcChannelID,
			Data:               raw,
		}
		ack := e.ibcMiddleware.OnRecvPacket(ctx, "ics20-1", pkt, creator.addr)
		if ack == nil || !ack.Success() {
			return fmt.Errorf("ibc recv rate limit + tokenization hook failed: %v", ack)
		}
		return nil

	default:
		return fmt.Errorf("unknown workload %q", workload)
	}
}

func (e *benchEnv) runBlockOfWorkloads(workloads []string) ([]time.Duration, time.Duration, time.Duration, *kvProfileStats, *gasProfileStats) {
	e.t.Helper()
	n := len(workloads)
	latencies := make([]time.Duration, n)
	aggKV := newKVProfileStats()
	aggGas := newGasProfileStats()

	cms := e.app.CommitMultiStore()
	baseHeader := cmtproto.Header{
		Height: e.height,
		Time:   e.blockTime,
	}
	baseCtx := sdk.NewContext(cms, baseHeader, false, e.app.Logger()).
		WithBlockGasMeter(storetypes.NewInfiniteGasMeter()).
		WithKVGasConfig(storetypes.KVGasConfig()).
		WithTransientKVGasConfig(storetypes.TransientGasConfig())

	execStart := time.Now()
	for i, w := range workloads {
		txKV := newKVProfileStats()
		txCache := cms.CacheMultiStore()
		countingMS := &countingCacheMultiStore{
			countingMultiStore: countingMultiStore{inner: txCache, stats: txKV},
			cacheInner:         txCache,
		}
		gm := newProfilingGasMeter(benchStressTxGasLimit)
		txCtx := baseCtx.
			WithMultiStore(countingMS).
			WithGasMeter(gm).
			WithEventManager(sdk.NewEventManager())

		t0 := time.Now()
		err := e.execWorkloadTx(txCtx, w, i)
		require.NoError(e.t, err, "workload %s tx #%d failed", w, i)
		txCache.Write()
		latencies[i] = time.Since(t0)

		require.Equal(e.t, gm.GasConsumed(), gm.stats.TotalGas, "descriptor sum must equal GasConsumed for %s", w)
		aggKV.merge(txKV)
		aggGas.merge(gm.stats)
	}
	totalExec := time.Since(execStart)

	commitStart := time.Now()
	cms.Commit()
	commitDur := time.Since(commitStart)

	e.height++
	e.blockTime = e.blockTime.Add(5 * time.Second)
	return latencies, totalExec, commitDur, aggKV, aggGas
}

// buildMixTokenization75_25 returns a deterministic 75% MsgTransferTokens + 25% Collection CRUD schedule.
func buildMixTokenization75_25(size int) []string {
	pattern := []string{
		"2a_transfer_direct",
		"2a_transfer_direct",
		"2a_transfer_direct",
		"2a_transfer_direct",
		"2a_transfer_direct",
		"2a_transfer_direct",
		"2a_transfer_direct",
		"2a_transfer_direct",
		"2b_transfer_approved_tracker",
		"2b_transfer_approved_tracker",
		"2b_transfer_approved_tracker",
		"2c_transfer_coin_royalty",
		"2c_transfer_coin_royalty",
		"2d_transfer_batch_10",
		"2d_transfer_batch_10",
		"1a_collection_create_simple",
		"1a_collection_create_simple",
		"1b_collection_create_rich",
		"1c_collection_update",
		"1c_collection_update",
	} // 20 slots: 15 transfers (75%) + 5 CRUD (25%)
	out := make([]string, size)
	for i := 0; i < size; i++ {
		out[i] = pattern[i%len(pattern)]
	}
	return out
}

// buildMixFullChainRealistic returns a deterministic 45% Transfers + 25% Swaps + 15% IBC Compliance + 15% CRUD schedule.
func buildMixFullChainRealistic(size int) []string {
	pattern := []string{
		"2a_transfer_direct",
		"2a_transfer_direct",
		"2a_transfer_direct",
		"2a_transfer_direct",
		"2a_transfer_direct",
		"2b_transfer_approved_tracker",
		"2b_transfer_approved_tracker",
		"2c_transfer_coin_royalty",
		"2d_transfer_batch_10",
		"3a_swap_standard_amm",
		"3a_swap_standard_amm",
		"3a_swap_standard_amm",
		"3b_swap_alias_buy_badgeslp",
		"3c_swap_alias_sell_badgeslp",
		"4a_ibc_recv_rate_limit",
		"4a_ibc_recv_rate_limit",
		"4b_ibc_recv_rate_limit_tok_hook",
		"1a_collection_create_simple",
		"1b_collection_create_rich",
		"1c_collection_update",
	} // 20 slots: 9 transfers (45%) + 5 swaps (25%) + 3 IBC (15%) + 3 CRUD (15%)
	out := make([]string, size)
	for i := 0; i < size; i++ {
		out[i] = pattern[i%len(pattern)]
	}
	return out
}

// =============================================================================
// Full app.FinalizeBlock + app.Commit() Harness (Signed Cosmos Txs + IAVL)
// =============================================================================

func signSecp256k1DirectTx(
	t testing.TB,
	app *bitbadgesapp.App,
	ctx sdk.Context,
	acc benchAccount,
	chainID string,
	accNum, seq uint64,
	gasLimit uint64,
	feeAmt int64,
	msgs ...sdk.Msg,
) []byte {
	t.Helper()
	txCfg := app.GetTxConfig()
	builder := txCfg.NewTxBuilder()
	require.NoError(t, builder.SetMsgs(msgs...))
	builder.SetGasLimit(gasLimit)
	builder.SetFeeAmount(sdk.NewCoins(sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(feeAmt))))

	pub := acc.priv.PubKey()
	sigV2 := signingtypes.SignatureV2{
		PubKey: pub,
		Data: &signingtypes.SingleSignatureData{
			SignMode: signingtypes.SignMode_SIGN_MODE_DIRECT,
		},
		Sequence: seq,
	}
	require.NoError(t, builder.SetSignatures(sigV2))

	signerData := authsigning.SignerData{
		Address:       acc.bech,
		ChainID:       chainID,
		AccountNumber: accNum,
		Sequence:      seq,
		PubKey:        pub,
	}
	signBytes, err := authsigning.GetSignBytesAdapter(
		ctx,
		txCfg.SignModeHandler(),
		signingtypes.SignMode_SIGN_MODE_DIRECT,
		signerData,
		builder.GetTx(),
	)
	require.NoError(t, err)

	sigBytes, err := acc.priv.Sign(signBytes)
	require.NoError(t, err)

	sigV2.Data = &signingtypes.SingleSignatureData{
		SignMode:  signingtypes.SignMode_SIGN_MODE_DIRECT,
		Signature: sigBytes,
	}
	require.NoError(t, builder.SetSignatures(sigV2))

	raw, err := txCfg.TxEncoder()(builder.GetTx())
	require.NoError(t, err)
	return raw
}

func runFinalizeBlockSweeps(t *testing.T, blockSizes []int) []blockSweepReport {
	t.Helper()

	app := bitbadgesapp.Setup(false)
	blockTime := time.Unix(1_735_100_000, 0).UTC()

	// Flush InitChain genesis state into CommitMultiStore via block 1.
	_, err := app.FinalizeBlock(&abci.RequestFinalizeBlock{
		Height: 1,
		Time:   blockTime,
	})
	require.NoError(t, err)
	_, err = app.Commit()
	require.NoError(t, err)

	// Raise block MaxGas / MaxBytes for CPU-floor stress testing while reporting against
	// mainnet's 100,000,000 gas ceiling.
	initHeight := app.LastBlockHeight()
	writeCtx := app.NewUncachedContext(false, cmtproto.Header{Height: initHeight, Time: blockTime})
	cParams, err := app.ConsensusParamsKeeper.ParamsStore.Get(writeCtx)
	require.NoError(t, err)
	cParams.Block.MaxGas = 2_000_000_000
	cParams.Block.MaxBytes = 64 * 1024 * 1024
	require.NoError(t, app.ConsensusParamsKeeper.ParamsStore.Set(writeCtx, cParams))

	// Zero fee-market base fee so Cosmos fees never flake across high-gas stress blocks.
	fmParams := app.FeeMarketKeeper.GetParams(writeCtx)
	fmParams.NoBaseFee = true
	fmParams.MinGasPrice = sdkmath.LegacyZeroDec()
	require.NoError(t, app.FeeMarketKeeper.SetParams(writeCtx, fmParams))

	const numSenders = 20
	senders := make([]benchAccount, numSenders)
	accNums := make([]uint64, numSenders)
	seqs := make([]uint64, numSenders)
	fundCoins := sdk.NewCoins(
		sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(1_000_000_000_000_000)),
		sdk.NewCoin("uatom", sdkmath.NewInt(1_000_000_000_000_000)),
	)
	for i := 0; i < numSenders; i++ {
		acc := makeBenchAccount(2000 + i)
		senders[i] = acc
		baseAcc := app.AccountKeeper.NewAccountWithAddress(writeCtx, acc.addr)
		app.AccountKeeper.SetAccount(writeCtx, baseAcc)
		require.NoError(t, banktestutil.FundAccount(writeCtx, app.BankKeeper, acc.addr, fundCoins))
		accNums[i] = baseAcc.GetAccountNumber()
		seqs[i] = 0
	}

	// Setup collections & AMM pool in state before FinalizeBlock sweeps.
	tokSrv := keeper.NewMsgServerImpl(app.TokenizationKeeper)
	fullRange := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(math.MaxUint64)}}
	oneRange := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(1)}}
	valid100 := []*types.UintRange{{Start: sdkmath.NewUint(1), End: sdkmath.NewUint(100)}}

	colResp, err := tokSrv.UniversalUpdateCollection(sdk.WrapSDKContext(writeCtx), &types.MsgUniversalUpdateCollection{
		Creator:                   senders[0].bech,
		CollectionId:              sdkmath.ZeroUint(),
		UpdateValidTokenIds:       true,
		ValidTokenIds:             valid100,
		UpdateCollectionApprovals: true,
		CollectionApprovals: []*types.CollectionApproval{
			{
				FromListId:        types.MintAddress,
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRange,
				TokenIds:          valid100,
				OwnershipTimes:    fullRange,
				ApprovalId:        "fb-mint",
				ApprovalCriteria: &types.ApprovalCriteria{
					OverridesFromOutgoingApprovals: true,
					OverridesToIncomingApprovals:   true,
				},
			},
			{
				FromListId:        "AllWithoutMint",
				ToListId:          "AllWithoutMint",
				InitiatedByListId: "AllWithoutMint",
				TransferTimes:     fullRange,
				TokenIds:          valid100,
				OwnershipTimes:    fullRange,
				ApprovalId:        "fb-transfer",
				ApprovalCriteria:  &types.ApprovalCriteria{},
			},
		},
		UpdateCollectionPermissions: true,
		CollectionPermissions:       &types.CollectionPermissions{},
		DefaultBalances: &types.UserBalanceStore{
			AutoApproveSelfInitiatedOutgoingTransfers: true,
			AutoApproveSelfInitiatedIncomingTransfers: true,
			AutoApproveAllIncomingTransfers:           true,
		},
	})
	require.NoError(t, err)
	colID := colResp.CollectionId

	// Mint supply to every sender so each sender can concurrently/independently transfer in the block.
	for i := 0; i < numSenders; i++ {
		_, err = tokSrv.TransferTokens(sdk.WrapSDKContext(writeCtx), &types.MsgTransferTokens{
			Creator:      senders[0].bech,
			CollectionId: colID,
			Transfers: []*types.Transfer{{
				From:        types.MintAddress,
				ToAddresses: []string{senders[i].bech},
				Balances: []*types.Balance{{
					Amount:         sdkmath.NewUint(10_000_000),
					TokenIds:       oneRange,
					OwnershipTimes: fullRange,
				}},
				PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
					ApprovalId:    "fb-mint",
					ApprovalLevel: "collection",
					Version:       sdkmath.ZeroUint(),
				}},
			}},
		})
		require.NoError(t, err)
	}

	// Create standard AMM pool for FinalizeBlock swap txs.
	poolID, err := app.PoolManagerKeeper.CreatePool(writeCtx, balancer.NewMsgCreateBalancerPool(
		senders[0].addr,
		balancer.PoolParams{SwapFee: osmomath.MustNewDecFromStr("0.003"), ExitFee: osmomath.ZeroDec()},
		[]balancer.PoolAsset{
			{Weight: osmomath.NewInt(1), Token: sdk.NewCoin(appparams.BaseCoinUnit, sdkmath.NewInt(100_000_000_000))},
			{Weight: osmomath.NewInt(1), Token: sdk.NewCoin("uatom", sdkmath.NewInt(100_000_000_000))},
		},
	))
	require.NoError(t, err)

	// Commit setup via an empty FinalizeBlock + Commit so ConsensusParams take effect in BaseApp.
	nextHeight := app.LastBlockHeight() + 1
	blockTime = blockTime.Add(5 * time.Second)
	_, err = app.FinalizeBlock(&abci.RequestFinalizeBlock{
		Height: nextHeight,
		Time:   blockTime,
	})
	require.NoError(t, err)
	_, err = app.Commit()
	require.NoError(t, err)
	nextHeight++

	chainID := app.ChainID()
	signCtx := app.NewContext(true)

	reports := make([]blockSweepReport, 0, len(blockSizes))
	for _, sz := range blockSizes {
		rawTxs := make([][]byte, sz)
		for i := 0; i < sz; i++ {
			sIdx := i % numSenders
			rIdx := (sIdx + 1) % numSenders
			sender := senders[sIdx]
			recip := senders[rIdx]

			// 50% MsgTransferTokens, 30% MsgSwapExactAmountIn, 20% MsgUniversalUpdateCollection
			var msg sdk.Msg
			slot := i % 10
			switch {
			case slot < 5:
				msg = &types.MsgTransferTokens{
					Creator:      sender.bech,
					CollectionId: colID,
					Transfers: []*types.Transfer{{
						From:        sender.bech,
						ToAddresses: []string{recip.bech},
						Balances: []*types.Balance{{
							Amount:         sdkmath.OneUint(),
							TokenIds:       oneRange,
							OwnershipTimes: fullRange,
						}},
						PrioritizedApprovals: []*types.ApprovalIdentifierDetails{{
							ApprovalId:    "fb-transfer",
							ApprovalLevel: "collection",
							Version:       sdkmath.ZeroUint(),
						}},
					}},
				}
			case slot < 8:
				inDenom, outDenom := appparams.BaseCoinUnit, "uatom"
				if i%2 == 1 {
					inDenom, outDenom = "uatom", appparams.BaseCoinUnit
				}
				msg = &poolmanagertypes.MsgSwapExactAmountIn{
					Sender: sender.bech,
					Routes: []poolmanagertypes.SwapAmountInRoute{{
						PoolId:        poolID,
						TokenOutDenom: outDenom,
					}},
					TokenIn:           sdk.NewCoin(inDenom, sdkmath.NewInt(1_000_000)),
					TokenOutMinAmount: osmomath.NewInt(1),
				}
			default:
				msg = &types.MsgUniversalUpdateCollection{
					Creator:             sender.bech,
					CollectionId:        sdkmath.ZeroUint(),
					UpdateValidTokenIds: true,
					ValidTokenIds:       valid100,
					DefaultBalances: &types.UserBalanceStore{
						AutoApproveSelfInitiatedOutgoingTransfers: true,
						AutoApproveSelfInitiatedIncomingTransfers: true,
					},
				}
			}

			rawTxs[i] = signSecp256k1DirectTx(t, app, signCtx, sender, chainID, accNums[sIdx], seqs[sIdx], 1_000_000, 1_000, msg)
			seqs[sIdx]++
		}

		blockTime = blockTime.Add(5 * time.Second)
		fbStart := time.Now()
		res, err := app.FinalizeBlock(&abci.RequestFinalizeBlock{
			Height: nextHeight,
			Time:   blockTime,
			Txs:    rawTxs,
		})
		fbDur := time.Since(fbStart)
		require.NoError(t, err)
		require.Len(t, res.TxResults, sz)

		var totalGas uint64
		for i, txRes := range res.TxResults {
			require.Equal(t, uint32(0), txRes.Code, "FinalizeBlock size=%d tx=%d failed: %s", sz, i, txRes.Log)
			totalGas += uint64(txRes.GasUsed)
		}

		commitStart := time.Now()
		_, err = app.Commit()
		commitDur := time.Since(commitStart)
		require.NoError(t, err)
		nextHeight++

		execMs := float64(fbDur.Nanoseconds()) / 1e6
		commitMs := float64(commitDur.Nanoseconds()) / 1e6
		totalMs := execMs + commitMs
		rawTPS := float64(sz) / fbDur.Seconds()
		e2eTPS := float64(sz) / (fbDur + commitDur).Seconds()
		avgGas := float64(totalGas) / float64(sz)
		gasMaxTxs := float64(benchMainnetBlockMaxGas) / avgGas
		gasTPS5s := gasMaxTxs / benchMainnetBlockTimeSec

		reports = append(reports, blockSweepReport{
			ProfileName:           "finalize_block_signed_mix_50tx_30swap_20crud",
			Layer:                 "app.FinalizeBlock+Commit (secp256k1)",
			BlockSizeTxs:          sz,
			ExecMs:                execMs,
			CommitMs:              commitMs,
			TotalBlockFloorMs:     totalMs,
			RawExecTPS:            rawTPS,
			EndToEndTPS:           e2eTPS,
			AvgLatencyUs:          float64(fbDur.Nanoseconds()) / float64(sz) / 1000.0,
			TotalBlockGas:         totalGas,
			AvgGasPerTx:           avgGas,
			FitsMainnet100MGas:    totalGas <= benchMainnetBlockMaxGas,
			GasLimitedMaxTxsBlock: gasMaxTxs,
			GasLimitedTPS5s:       gasTPS5s,
			GasRateLimiterGap:     e2eTPS / gasTPS5s,
		})
	}
	return reports
}

// =============================================================================
// Main Stress & Profiling Test Entrypoint
// =============================================================================

func TestStressTPSGasKVProfile(t *testing.T) {
	stressMode := os.Getenv("BITBADGES_STRESS_BENCH") == "1" && !testing.Short()

	perWorkloadN := 5
	blockSizes := []int{20}
	fbBlockSizes := []int{10}
	if stressMode {
		perWorkloadN = 100
		blockSizes = []int{100, 500, 1000}
		fbBlockSizes = []int{100, 500, 1000}
	}

	env := newBenchEnv(t, 40)

	type workloadSpec struct {
		name     string
		category string
	}
	specs := []workloadSpec{
		{"1a_collection_create_simple", "Collection CRUD"},
		{"1b_collection_create_rich", "Collection CRUD"},
		{"1c_collection_update", "Collection CRUD"},
		{"2a_transfer_direct", "Token Transfers"},
		{"2b_transfer_approved_tracker", "Token Transfers"},
		{"2c_transfer_coin_royalty", "Token Transfers"},
		{"2d_transfer_batch_10", "Token Transfers"},
		{"3a_swap_standard_amm", "Swaps (GAMM/PoolManager)"},
		{"3b_swap_alias_buy_badgeslp", "Swaps (GAMM/PoolManager)"},
		{"3c_swap_alias_sell_badgeslp", "Swaps (GAMM/PoolManager)"},
		{"4a_ibc_recv_rate_limit", "IBC + Compliance"},
		{"4b_ibc_recv_rate_limit_tok_hook", "IBC + Compliance"},
	}

	// Warmup 2 txs of each workload so caches / one-time init / first-write collection stats settle.
	warmup := make([]string, 0, len(specs)*2)
	for _, s := range specs {
		warmup = append(warmup, s.name, s.name)
	}
	env.runBlockOfWorkloads(warmup)

	suiteRep := stressBenchmarkSuiteReport{
		TimestampUTC:       time.Now().UTC().Format(time.RFC3339),
		GoVersion:          runtime.Version(),
		GOOS:               runtime.GOOS,
		GOARCH:             runtime.GOARCH,
		GOMAXPROCS:         runtime.GOMAXPROCS(0),
		StressMode:         stressMode,
		MainnetBlockMaxGas: benchMainnetBlockMaxGas,
		MainnetBlockTimeS:  benchMainnetBlockTimeSec,
	}

	for _, spec := range specs {
		batch := make([]string, perWorkloadN)
		for i := range batch {
			batch[i] = spec.name
		}
		lats, execDur, commitDur, kv, gas := env.runBlockOfWorkloads(batch)
		rep := buildWorkloadReport(spec.name, spec.category, lats, execDur, commitDur, kv, gas)
		require.Greater(t, rep.AvgGasPerTx, 0.0, "workload %s must consume gas", spec.name)
		require.Greater(t, rep.AvgKVGets+rep.AvgKVSets, 0.0, "workload %s must touch KVStore", spec.name)
		suiteRep.Workloads = append(suiteRep.Workloads, rep)
	}

	// Mixed realistic block sweeps (Keeper/MsgServer + real RootMulti/IAVL Commit).
	for _, sz := range blockSizes {
		for _, mix := range []struct {
			name  string
			build func(int) []string
		}{
			{"mix_tokenization_75_25", buildMixTokenization75_25},
			{"mix_full_chain_realistic", buildMixFullChainRealistic},
		} {
			lats, execDur, commitDur, kv, gas := env.runBlockOfWorkloads(mix.build(sz))
			rep := buildWorkloadReport(mix.name, "Mixed Block", lats, execDur, commitDur, kv, gas)
			suiteRep.BlockSweeps = append(suiteRep.BlockSweeps, blockSweepReport{
				ProfileName:           mix.name,
				Layer:                 "Keeper/MsgServer + RootMulti/IAVL",
				BlockSizeTxs:          sz,
				ExecMs:                rep.TotalExecMs,
				CommitMs:              rep.CommitMs,
				TotalBlockFloorMs:     rep.TotalBlockMs,
				RawExecTPS:            rep.SerialExecTPS,
				EndToEndTPS:           rep.SerialEndToEndTPS,
				AvgLatencyUs:          rep.AvgLatencyUs,
				P50LatencyUs:          rep.P50LatencyUs,
				P95LatencyUs:          rep.P95LatencyUs,
				P99LatencyUs:          rep.P99LatencyUs,
				TotalBlockGas:         gas.TotalGas,
				AvgGasPerTx:           rep.AvgGasPerTx,
				FitsMainnet100MGas:    gas.TotalGas <= benchMainnetBlockMaxGas,
				GasLimitedMaxTxsBlock: rep.GasLimitedMaxTxsBlock,
				GasLimitedTPS5s:       rep.GasLimitedTPS5s,
				GasRateLimiterGap:     rep.SerialEndToEndTPS / rep.GasLimitedTPS5s,
				AvgKVGets:             rep.AvgKVGets,
				AvgKVSets:             rep.AvgKVSets,
			})
		}
	}

	// Full app.FinalizeBlock + app.Commit() sweeps with real secp256k1 signed Cosmos transactions.
	fbReports := runFinalizeBlockSweeps(t, fbBlockSizes)
	suiteRep.BlockSweeps = append(suiteRep.BlockSweeps, fbReports...)

	// Print summary tables to test log.
	var sb strings.Builder
	fmt.Fprintf(&sb, "\n=== BitBadges Chain TPS, Gas & KVStore Profile (GOMAXPROCS=%d, StressMode=%v, MainnetMaxGas=%d, BlockTime=%.0fs) ===\n",
		suiteRep.GOMAXPROCS, suiteRep.StressMode, suiteRep.MainnetBlockMaxGas, suiteRep.MainnetBlockTimeS)
	fmt.Fprintf(&sb, "%-34s | %8s | %8s | %8s | %9s | %8s | %6s | %6s | %6s | %s\n",
		"Workload", "ExecTPS", "p50(us)", "p99(us)", "AvgGas", "GasTPS5s", "GapX", "KVGet", "KVSet", "Top Gas Descriptors")
	fmt.Fprintf(&sb, "%s\n", strings.Repeat("-", 150))
	for _, w := range suiteRep.Workloads {
		topDescStrs := make([]string, 0, 3)
		for i := 0; i < len(w.TopGasDescriptors) && i < 3; i++ {
			d := w.TopGasDescriptors[i]
			topDescStrs = append(topDescStrs, fmt.Sprintf("%s:%.0f%%", d.Descriptor, d.PctOfTotal))
		}
		fmt.Fprintf(&sb, "%-34s | %8.0f | %8.1f | %8.1f | %9.0f | %8.1f | %5.1fx | %6.1f | %6.1f | %s\n",
			w.Name, w.SerialExecTPS, w.P50LatencyUs, w.P99LatencyUs, w.AvgGasPerTx, w.GasLimitedTPS5s,
			w.GasRateLimiterGapRatio, w.AvgKVGets, w.AvgKVSets, strings.Join(topDescStrs, ", "))
	}

	fmt.Fprintf(&sb, "\n=== Block-Time Floor & Mixed Block Sweeps ===\n")
	fmt.Fprintf(&sb, "%-44s | %-36s | %5s | %8s | %8s | %8s | %8s | %8s | %9s | %8s\n",
		"Profile", "Layer", "Txs", "Exec(ms)", "Cmt(ms)", "Tot(ms)", "RawTPS", "E2ETPS", "AvgGas", "GasTPS5s")
	fmt.Fprintf(&sb, "%s\n", strings.Repeat("-", 155))
	for _, b := range suiteRep.BlockSweeps {
		fmt.Fprintf(&sb, "%-44s | %-36s | %5d | %8.1f | %8.1f | %8.1f | %8.0f | %8.0f | %9.0f | %8.1f\n",
			b.ProfileName, b.Layer, b.BlockSizeTxs, b.ExecMs, b.CommitMs, b.TotalBlockFloorMs,
			b.RawExecTPS, b.EndToEndTPS, b.AvgGasPerTx, b.GasLimitedTPS5s)
	}
	t.Log(sb.String())

	if outPath := os.Getenv("BITBADGES_STRESS_JSON_OUT"); outPath != "" {
		require.NoError(t, os.MkdirAll(filepath.Dir(outPath), 0o755))
		encoded, err := json.MarshalIndent(suiteRep, "", "  ")
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(outPath, encoded, 0o644))
		t.Logf("Wrote JSON baseline report to %s", outPath)
	}
}

// =============================================================================
// Standard Go Benchmarks (-bench BenchmarkBlockTPS)
// =============================================================================

func runWorkloadBenchmark(b *testing.B, workload string) {
	b.Helper()
	env := newBenchEnv(b, 40)
	env.runBlockOfWorkloads([]string{workload, workload})

	cms := env.app.CommitMultiStore()
	baseCtx := sdk.NewContext(cms, cmtproto.Header{Height: env.height, Time: env.blockTime}, false, env.app.Logger()).
		WithBlockGasMeter(storetypes.NewInfiniteGasMeter()).
		WithKVGasConfig(storetypes.KVGasConfig()).
		WithTransientKVGasConfig(storetypes.TransientGasConfig())

	var totalGas uint64
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		txCache := cms.CacheMultiStore()
		gm := storetypes.NewGasMeter(benchStressTxGasLimit)
		txCtx := baseCtx.WithMultiStore(txCache).WithGasMeter(gm).WithEventManager(sdk.NewEventManager())
		if err := env.execWorkloadTx(txCtx, workload, i); err != nil {
			b.Fatalf("workload %s failed at iter %d: %v", workload, i, err)
		}
		txCache.Write()
		totalGas += gm.GasConsumed()
	}
	b.StopTimer()
	if b.N > 0 {
		b.ReportMetric(float64(totalGas)/float64(b.N), "gas/op")
		b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "tx/s")
	}
}

func BenchmarkBlockTPS_CollectionCreateSimple(b *testing.B) {
	runWorkloadBenchmark(b, "1a_collection_create_simple")
}

func BenchmarkBlockTPS_TransferDirect(b *testing.B) {
	runWorkloadBenchmark(b, "2a_transfer_direct")
}

func BenchmarkBlockTPS_SwapStandardAMM(b *testing.B) {
	runWorkloadBenchmark(b, "3a_swap_standard_amm")
}

func BenchmarkBlockTPS_SwapAliasBadgesLP(b *testing.B) {
	runWorkloadBenchmark(b, "3b_swap_alias_buy_badgeslp")
}

func BenchmarkBlockTPS_IBCRateLimitCompliance(b *testing.B) {
	runWorkloadBenchmark(b, "4a_ibc_recv_rate_limit")
}

func BenchmarkBlockTPS_MixedBlock100(b *testing.B) {
	env := newBenchEnv(b, 40)
	mix := buildMixFullChainRealistic(100)
	env.runBlockOfWorkloads(mix[:20])

	b.ReportAllocs()
	b.ResetTimer()
	var totalGas uint64
	for i := 0; i < b.N; i++ {
		_, _, _, _, gas := env.runBlockOfWorkloads(mix)
		totalGas += gas.TotalGas
	}
	b.StopTimer()
	if b.N > 0 {
		totalTxs := float64(b.N * len(mix))
		b.ReportMetric(totalTxs/b.Elapsed().Seconds(), "tx/s")
		b.ReportMetric(float64(totalGas)/totalTxs, "gas/tx")
		b.ReportMetric(float64(b.Elapsed().Milliseconds())/float64(b.N), "ms/100tx-block")
	}
}
