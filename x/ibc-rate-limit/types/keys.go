package types

import (
	"encoding/binary"
	"strconv"
)

const (
	ModuleName = "ibcratelimit"
	RouterKey  = ModuleName
	StoreKey   = ModuleName
)

var (
	// ParamsKey stores the module parameters
	ParamsKey = []byte("p_ibcratelimit")

	// KeyPrefixChannelFlow stores the net flow for each channel+denom+timeframe combination
	// Key: ChannelFlowKey(channelID, denom, timeframeType, timeframeDuration) -> ChannelFlow
	KeyPrefixChannelFlow = []byte{0x01}

	// KeyPrefixChannelFlowWindow stores the time window for each channel+denom+timeframe combination
	// Key: ChannelFlowWindowKey(channelID, denom, timeframeType, timeframeDuration) -> ChannelFlowWindow
	KeyPrefixChannelFlowWindow = []byte{0x02}

	// KeyPrefixUniqueSenders stores legacy protobuf unique sender lists (pre-v37).
	// Retained for read/migration compatibility with active pre-v37 windows.
	// Key: UniqueSendersKey(channelID, denom, timeframeType, timeframeDuration) -> UniqueSenders
	KeyPrefixUniqueSenders = []byte{0x03}

	// KeyPrefixUniqueSendersWindow stores the time window for unique sender tracking
	// Key: UniqueSendersWindowKey(channelID, denom, timeframeType, timeframeDuration) -> ChannelFlowWindow
	KeyPrefixUniqueSendersWindow = []byte{0x04}

	// KeyPrefixAddressTransferData stores transfer data for each address+channel+denom+timeframe combination
	// Key: AddressTransferDataKey(address, channelID, denom, timeframeType, timeframeDuration) -> AddressTransferData
	KeyPrefixAddressTransferData = []byte{0x05}

	// KeyPrefixAddressTransferWindow stores the time window for address transfer tracking
	// Key: AddressTransferWindowKey(address, channelID, denom, timeframeType, timeframeDuration) -> ChannelFlowWindow
	KeyPrefixAddressTransferWindow = []byte{0x06}

	// KeyPrefixPendingSend stores, per outbound packet and per limit, the start of
	// the window the send was debited in. Ack/timeout refunds are only applied
	// while that window is still current.
	// Key: PendingSendKey(port, channel, sequence, scope, timeframeType, timeframeDuration) -> big-endian window start
	KeyPrefixPendingSend    = []byte{0x07}
	KeyPrefixPendingReceive = []byte{0x08}

	// KeyPrefixUniqueSenderCount stores compact O(1) unique sender window metadata
	// and count (windowStart, windowDuration, count) encoded as varints.
	// Key: UniqueSenderCountKey(channelID, denom, timeframeType, timeframeDuration) -> EncodeUniqueSenderMeta
	KeyPrefixUniqueSenderCount = []byte{0x09}

	// KeyPrefixUniqueSenderMember stores O(1) per-sender membership markers scoped
	// to a specific windowStart so window rollover never requires O(N) deletion in tx gas.
	// Key: UniqueSenderMemberKey(channelID, denom, timeframeType, timeframeDuration, windowStart, sender) -> []byte{1}
	KeyPrefixUniqueSenderMember = []byte{0x0a}

	// KeyPrefixStaleUniqueSendersWindow queues expired unique-sender window prefixes
	// for bounded deterministic pruning in EndBlock.
	// Key: StaleUniqueSendersWindowKey(channelID, denom, timeframeType, timeframeDuration, windowStart) -> []byte{1}
	KeyPrefixStaleUniqueSendersWindow = []byte{0x0b}
)

// EncodeUniqueSenderMeta encodes (windowStart, windowDuration, count) into a compact
// deterministic varint byte slice (typically 4-10 bytes).
func EncodeUniqueSenderMeta(windowStart, windowDuration int64, count uint64) []byte {
	buf := make([]byte, 0, 3*binary.MaxVarintLen64)
	buf = binary.AppendUvarint(buf, uint64(windowStart))
	buf = binary.AppendUvarint(buf, uint64(windowDuration))
	buf = binary.AppendUvarint(buf, count)
	return buf
}

// DecodeUniqueSenderMeta decodes bytes written by EncodeUniqueSenderMeta.
// Returns ok=false if the bytes are malformed or contain trailing data.
func DecodeUniqueSenderMeta(bz []byte) (windowStart, windowDuration int64, count uint64, ok bool) {
	ws, n1 := binary.Uvarint(bz)
	if n1 <= 0 {
		return 0, 0, 0, false
	}
	wd, n2 := binary.Uvarint(bz[n1:])
	if n2 <= 0 {
		return 0, 0, 0, false
	}
	c, n3 := binary.Uvarint(bz[n1+n2:])
	if n3 <= 0 || n1+n2+n3 != len(bz) {
		return 0, 0, 0, false
	}
	return int64(ws), int64(wd), c, true
}

func PendingReceivePrefix(port, channel string, sequence uint64) []byte {
	key := PendingSendPrefix(port, channel, sequence)
	key[0] = KeyPrefixPendingReceive[0]
	return key
}

func PendingReceiveKey(port, channel string, sequence uint64, scope string, timeframeType int32, timeframeDuration int64) []byte {
	key := PendingSendKey(port, channel, sequence, scope, timeframeType, timeframeDuration)
	key[0] = KeyPrefixPendingReceive[0]
	return key
}

const (
	// PendingSendScopeSupplyShift marks a pending-send record for a supply shift limit
	PendingSendScopeSupplyShift = "s"
	// PendingSendScopeAddress marks a pending-send record for a per-address limit
	PendingSendScopeAddress = "a"
)

// PendingSendPrefix returns the key prefix shared by all pending-send records of one packet
func PendingSendPrefix(port, channel string, sequence uint64) []byte {
	key := make([]byte, 0, len(KeyPrefixPendingSend)+len(port)+1+len(channel)+1+20+1)
	key = append(key, KeyPrefixPendingSend...)
	key = append(key, port...)
	key = append(key, '|')
	key = append(key, channel...)
	key = append(key, '|')
	key = strconv.AppendUint(key, sequence, 10)
	key = append(key, '|')
	return key
}

// PendingSendKey returns the key for one limit's pending-send record of a packet
func PendingSendKey(port, channel string, sequence uint64, scope string, timeframeType int32, timeframeDuration int64) []byte {
	key := make([]byte, 0, len(KeyPrefixPendingSend)+len(port)+1+len(channel)+1+20+1+len(scope)+1+11+1+20)
	key = append(key, KeyPrefixPendingSend...)
	key = append(key, port...)
	key = append(key, '|')
	key = append(key, channel...)
	key = append(key, '|')
	key = strconv.AppendUint(key, sequence, 10)
	key = append(key, '|')
	key = append(key, scope...)
	key = append(key, '|')
	key = strconv.AppendInt(key, int64(timeframeType), 10)
	key = append(key, '|')
	key = strconv.AppendInt(key, timeframeDuration, 10)
	return key
}

func buildLegacyChannelDenomKey(prefix []byte, channelID, denom string) []byte {
	key := make([]byte, 0, len(prefix)+len(channelID)+1+len(denom))
	key = append(key, prefix...)
	key = append(key, channelID...)
	key = append(key, '|')
	key = append(key, denom...)
	return key
}

func buildTimeframeKey(prefix []byte, channelID, denom string, timeframeType int32, timeframeDuration int64) []byte {
	key := make([]byte, 0, len(prefix)+len(channelID)+1+len(denom)+1+11+1+20)
	key = append(key, prefix...)
	key = append(key, channelID...)
	key = append(key, '|')
	key = append(key, denom...)
	key = append(key, '|')
	key = strconv.AppendInt(key, int64(timeframeType), 10)
	key = append(key, '|')
	key = strconv.AppendInt(key, timeframeDuration, 10)
	return key
}

func buildAddressTimeframeKey(prefix []byte, address, channelID, denom string, timeframeType int32, timeframeDuration int64) []byte {
	key := make([]byte, 0, len(prefix)+len(address)+1+len(channelID)+1+len(denom)+1+11+1+20)
	key = append(key, prefix...)
	key = append(key, address...)
	key = append(key, '|')
	key = append(key, channelID...)
	key = append(key, '|')
	key = append(key, denom...)
	key = append(key, '|')
	key = strconv.AppendInt(key, int64(timeframeType), 10)
	key = append(key, '|')
	key = strconv.AppendInt(key, timeframeDuration, 10)
	return key
}

// ChannelFlowKeyLegacy returns the key for storing channel flow state (backward compatibility)
func ChannelFlowKeyLegacy(channelID, denom string) []byte {
	return buildLegacyChannelDenomKey(KeyPrefixChannelFlow, channelID, denom)
}

// ChannelFlowWindowKeyLegacy returns the key for storing channel flow window (backward compatibility)
func ChannelFlowWindowKeyLegacy(channelID, denom string) []byte {
	return buildLegacyChannelDenomKey(KeyPrefixChannelFlowWindow, channelID, denom)
}

// ChannelFlowKey returns the key for storing channel flow state for a specific channel, denom, and timeframe
func ChannelFlowKey(channelID, denom string, timeframeType int32, timeframeDuration int64) []byte {
	return buildTimeframeKey(KeyPrefixChannelFlow, channelID, denom, timeframeType, timeframeDuration)
}

// ChannelFlowWindowKey returns the key for storing channel flow window for a specific channel, denom, and timeframe
func ChannelFlowWindowKey(channelID, denom string, timeframeType int32, timeframeDuration int64) []byte {
	return buildTimeframeKey(KeyPrefixChannelFlowWindow, channelID, denom, timeframeType, timeframeDuration)
}

// UniqueSendersKey returns the legacy key for storing unique senders for a specific channel, denom, and timeframe
func UniqueSendersKey(channelID, denom string, timeframeType int32, timeframeDuration int64) []byte {
	return buildTimeframeKey(KeyPrefixUniqueSenders, channelID, denom, timeframeType, timeframeDuration)
}

// UniqueSendersWindowKey returns the key for storing unique senders window for a specific channel, denom, and timeframe
func UniqueSendersWindowKey(channelID, denom string, timeframeType int32, timeframeDuration int64) []byte {
	return buildTimeframeKey(KeyPrefixUniqueSendersWindow, channelID, denom, timeframeType, timeframeDuration)
}

// UniqueSenderCountKey returns the key for storing compact unique sender metadata and count
func UniqueSenderCountKey(channelID, denom string, timeframeType int32, timeframeDuration int64) []byte {
	return buildTimeframeKey(KeyPrefixUniqueSenderCount, channelID, denom, timeframeType, timeframeDuration)
}

// UniqueSenderMemberWindowPrefix returns the prefix covering all unique sender markers in a specific window.
func UniqueSenderMemberWindowPrefix(channelID, denom string, timeframeType int32, timeframeDuration, windowStart int64) []byte {
	key := make([]byte, 0, len(KeyPrefixUniqueSenderMember)+len(channelID)+1+len(denom)+1+11+1+20+1+20+1)
	key = append(key, KeyPrefixUniqueSenderMember...)
	key = append(key, channelID...)
	key = append(key, '|')
	key = append(key, denom...)
	key = append(key, '|')
	key = strconv.AppendInt(key, int64(timeframeType), 10)
	key = append(key, '|')
	key = strconv.AppendInt(key, timeframeDuration, 10)
	key = append(key, '|')
	key = strconv.AppendInt(key, windowStart, 10)
	key = append(key, '|')
	return key
}

// UniqueSenderMemberKey returns the O(1) membership marker key for a sender in a specific window.
func UniqueSenderMemberKey(channelID, denom string, timeframeType int32, timeframeDuration, windowStart int64, sender string) []byte {
	key := make([]byte, 0, len(KeyPrefixUniqueSenderMember)+len(channelID)+1+len(denom)+1+11+1+20+1+20+1+len(sender))
	key = append(key, KeyPrefixUniqueSenderMember...)
	key = append(key, channelID...)
	key = append(key, '|')
	key = append(key, denom...)
	key = append(key, '|')
	key = strconv.AppendInt(key, int64(timeframeType), 10)
	key = append(key, '|')
	key = strconv.AppendInt(key, timeframeDuration, 10)
	key = append(key, '|')
	key = strconv.AppendInt(key, windowStart, 10)
	key = append(key, '|')
	key = append(key, sender...)
	return key
}

// StaleUniqueSendersWindowKey returns the EndBlock cleanup queue key for an expired unique-sender window.
func StaleUniqueSendersWindowKey(channelID, denom string, timeframeType int32, timeframeDuration, windowStart int64) []byte {
	key := make([]byte, 0, len(KeyPrefixStaleUniqueSendersWindow)+len(channelID)+1+len(denom)+1+11+1+20+1+20)
	key = append(key, KeyPrefixStaleUniqueSendersWindow...)
	key = append(key, channelID...)
	key = append(key, '|')
	key = append(key, denom...)
	key = append(key, '|')
	key = strconv.AppendInt(key, int64(timeframeType), 10)
	key = append(key, '|')
	key = strconv.AppendInt(key, timeframeDuration, 10)
	key = append(key, '|')
	key = strconv.AppendInt(key, windowStart, 10)
	return key
}

// AddressTransferDataKey returns the key for storing address transfer data for a specific address, channel, denom, and timeframe
func AddressTransferDataKey(address, channelID, denom string, timeframeType int32, timeframeDuration int64) []byte {
	return buildAddressTimeframeKey(KeyPrefixAddressTransferData, address, channelID, denom, timeframeType, timeframeDuration)
}

// AddressTransferWindowKey returns the key for storing address transfer window for a specific address, channel, denom, and timeframe
func AddressTransferWindowKey(address, channelID, denom string, timeframeType int32, timeframeDuration int64) []byte {
	return buildAddressTimeframeKey(KeyPrefixAddressTransferWindow, address, channelID, denom, timeframeType, timeframeDuration)
}
