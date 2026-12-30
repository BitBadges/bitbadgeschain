package keeper

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"math"
	"strconv"
	"strings"

	errorsmod "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	"github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

var (
	CollectionKey              = []byte{0x01}
	UserBalanceKey             = []byte{0x02}
	NextCollectionIdKey        = []byte{0x03}
	UsedClaimChallengeKey      = []byte{0x04}
	AddressListKey             = []byte{0x06}
	ApprovalTrackerKey         = []byte{0x07}
	AccountGenerationPrefix    = []byte{0x08}
	AddressGenerationPrefix    = []byte{0x09}
	NextAddressListIdKey       = []byte{0x0A}
	ApprovalVersionKey         = []byte{0x0B}
	DynamicStoreKey            = []byte{0x0D}
	NextDynamicStoreIdKey      = []byte{0x0E}
	DynamicStoreValueKey       = []byte{0x0F}
	ETHSignatureTrackerKey     = []byte{0x10}
	ReservedProtocolAddressKey = []byte{0x11}
	PoolAddressCacheKey        = []byte{0x13}
	VotingTrackerKey           = []byte{0x14}
	CollectionStatsKey         = []byte{0x15}
	VotingChallengeTrackerKey  = []byte{0x16}

	WrapperPathGenerationPrefix = []byte{0x0C}
	BackedPathGenerationPrefix  = []byte{0x12}

	Delimiter   = []byte{0xDD}
	Placeholder = []byte{0xFF}

	IDLength = 8

	BalanceKeyDelimiter = "-"
	trackerKeyV2Marker  = "-v2-"
)

const StoreKey = types.ModuleName

type BalanceKeyDetails struct {
	collectionId sdkmath.Uint
	address      string
}

// Helper functions to manipulate the balance keys. These aren't prefixed. They will be after they are passed into the functions further down in this file.

func appendUintDecimal(dst []byte, id sdkmath.Uint) []byte {
	if !id.IsNil() {
		if bi := id.BigIntMut(); bi.IsUint64() {
			return strconv.AppendUint(dst, bi.Uint64(), 10)
		}
	}
	return append(dst, id.String()...)
}

// Creates the balance key from an address and collectionId. Note this is not prefixed yet. It is just performing a delimited string concatenation.
func ConstructBalanceKey(address string, id sdkmath.Uint) string {
	var stackBuf [96]byte
	buf := appendUintDecimal(stackBuf[:0], id)
	buf = append(buf, '-')
	buf = append(buf, address...)
	return string(buf)
}

func ConstructApprovalTrackerKey(collectionID sdkmath.Uint, addressForApproval, approvalID, amountTrackerID, level, trackerType, address string) string {
	return constructV2TrackerKey(collectionID,
		addressForApproval,
		approvalID,
		amountTrackerID,
		level,
		trackerType,
		address,
	)
}

func constructLegacyApprovalTrackerKey(collectionID sdkmath.Uint, addressForApproval, approvalID, amountTrackerID, level, trackerType, address string) string {
	return constructLegacyTrackerKey(collectionID,
		addressForApproval,
		approvalID,
		amountTrackerID,
		level,
		trackerType,
		address,
	)
}

func ConstructApprovalVersionKey(collectionId sdkmath.Uint, approvalLevel string, approverAddress string, approvalId string) string {
	var idBuf [24]byte
	idBytes := appendUintDecimal(idBuf[:0], collectionId)
	var b strings.Builder
	b.Grow(len(idBytes) + 1 + len(approvalLevel) + 1 + len(approverAddress) + 1 + len(approvalId))
	b.Write(idBytes)
	b.WriteByte('-')
	b.WriteString(approvalLevel)
	b.WriteByte('-')
	b.WriteString(approverAddress)
	b.WriteByte('-')
	b.WriteString(approvalId)
	return b.String()
}

func ConstructUsedClaimChallengeKey(collectionId sdkmath.Uint, addressForChallenge string, approvalLevel string, approvalId string, challengeId string, codeLeafIndex sdkmath.Uint) string {
	return constructV2TrackerKey(collectionId, addressForChallenge, approvalLevel, approvalId, challengeId, codeLeafIndex.String())
}

func constructLegacyUsedClaimChallengeKey(collectionId sdkmath.Uint, addressForChallenge string, approvalLevel string, approvalId string, challengeId string, codeLeafIndex sdkmath.Uint) string {
	return constructLegacyTrackerKey(collectionId, addressForChallenge, approvalLevel, approvalId, challengeId, codeLeafIndex.String())
}

// Keep the collection/approver prefix for purge and address-migration routines.
func ConstructETHSignatureTrackerKey(collectionId sdkmath.Uint, addressForChallenge string, approvalLevel string, approvalId string, challengeId string, nonce string) string {
	var idStack [24]byte
	idBytes := appendUintDecimal(idStack[:0], collectionId)
	digest := sha256.Sum256([]byte(types.ETHSignatureTrackerScope(string(idBytes), addressForChallenge, approvalLevel, approvalId, challengeId, nonce)))
	totalLen := len(idBytes) + 1 + len(addressForChallenge) + 1 + len(approvalLevel) + len(trackerKeyV2Marker) + sha256.Size*2
	out := make([]byte, totalLen)
	pos := copy(out, idBytes)
	out[pos] = '-'
	pos++
	pos += copy(out[pos:], addressForChallenge)
	out[pos] = '-'
	pos++
	pos += copy(out[pos:], approvalLevel)
	pos += copy(out[pos:], trackerKeyV2Marker)
	hex.Encode(out[pos:], digest[:])
	return string(out)
}

// ConstructVotingTrackerKey constructs a unique key for tracking votes.
// The key includes: collectionId, approverAddress, approvalLevel, approvalId, proposalId, and voterAddress.
// This key is used to store and retrieve votes for a given voting challenge.
func ConstructVotingTrackerKey(collectionId sdkmath.Uint, approverAddress string, approvalLevel string, approvalId string, proposalId string, voterAddress string) string {
	return constructV2TrackerKey(collectionId, approverAddress, approvalLevel, approvalId, proposalId, voterAddress)
}

// ConstructVotingTrackerKeyWithDigest constructs a unique 6-field v2 key for tracking payload-bound votes.
// The key includes: collectionId, approverAddress, approvalLevel, approvalId, proposalId, transferDigest, and voterAddress.
// Because it has 6 fields (vs 5 for unbound votes), legacyVotingTrackerKey never matches it.
func ConstructVotingTrackerKeyWithDigest(collectionId sdkmath.Uint, approverAddress string, approvalLevel string, approvalId string, proposalId string, transferDigest string, voterAddress string) string {
	return constructV2TrackerKey(collectionId, approverAddress, approvalLevel, approvalId, proposalId, transferDigest, voterAddress)
}

// ConstructVotingChallengeTrackerKey constructs a unique key for the voting challenge tracker.
// Unlike ConstructVotingTrackerKey, this is per-proposal (not per-voter) and tracks quorum state.
func ConstructVotingChallengeTrackerKey(collectionId sdkmath.Uint, approverAddress string, approvalLevel string, approvalId string, proposalId string) string {
	return constructV2TrackerKey(collectionId, approverAddress, approvalLevel, approvalId, proposalId)
}

// ConstructVotingChallengeTrackerKeyWithDigest constructs a unique 5-field v2 key for tracking quorum state
// of a payload-bound voting challenge scoped to a specific transferDigest.
// Because it has 5 fields (vs 4 for unbound trackers), legacyVotingChallengeTrackerKey never matches it.
func ConstructVotingChallengeTrackerKeyWithDigest(collectionId sdkmath.Uint, approverAddress string, approvalLevel string, approvalId string, proposalId string, transferDigest string) string {
	return constructV2TrackerKey(collectionId, approverAddress, approvalLevel, approvalId, proposalId, transferDigest)
}

func uvarintLen(x uint64) int {
	n := 1
	for x >= 0x80 {
		x >>= 7
		n++
	}
	return n
}

func constructV2TrackerKey(collectionID sdkmath.Uint, fields ...string) string {
	encodedLen := 0
	for _, field := range fields {
		encodedLen += uvarintLen(uint64(len(field))) + len(field)
	}

	var idStack [24]byte
	idBytes := appendUintDecimal(idStack[:0], collectionID)

	var encStack [256]byte
	var encoded []byte
	if encodedLen <= len(encStack) {
		encoded = encStack[:0]
	} else {
		encoded = make([]byte, 0, encodedLen)
	}
	for _, field := range fields {
		encoded = binary.AppendUvarint(encoded, uint64(len(field)))
		encoded = append(encoded, field...)
	}

	totalLen := len(idBytes) + len(trackerKeyV2Marker) + hex.EncodedLen(len(encoded))
	out := make([]byte, totalLen)
	pos := copy(out, idBytes)
	pos += copy(out[pos:], trackerKeyV2Marker)
	hex.Encode(out[pos:], encoded)
	return string(out)
}

func constructLegacyTrackerKey(collectionID sdkmath.Uint, fields ...string) string {
	var idStack [24]byte
	idBytes := appendUintDecimal(idStack[:0], collectionID)
	totalLen := len(idBytes)
	for _, field := range fields {
		totalLen += 1 + len(field)
	}
	var b strings.Builder
	b.Grow(totalLen)
	b.Write(idBytes)
	for _, field := range fields {
		b.WriteByte('-')
		b.WriteString(field)
	}
	return b.String()
}

func decodeV2TrackerKey(key string, expectedFields int) (sdkmath.Uint, []string, bool) {
	parts := strings.SplitN(key, trackerKeyV2Marker, 2)
	if len(parts) != 2 {
		return sdkmath.Uint{}, nil, false
	}
	collectionID, err := sdkmath.ParseUint(parts[0])
	if err != nil {
		return sdkmath.Uint{}, nil, false
	}
	encoded, err := hex.DecodeString(parts[1])
	if err != nil {
		return sdkmath.Uint{}, nil, false
	}
	fields := make([]string, 0, expectedFields)
	for len(encoded) > 0 {
		length, bytesRead := binary.Uvarint(encoded)
		if bytesRead <= 0 || length > uint64(len(encoded)-bytesRead) {
			return sdkmath.Uint{}, nil, false
		}
		encoded = encoded[bytesRead:]
		fields = append(fields, string(encoded[:length]))
		encoded = encoded[length:]
	}
	if len(fields) != expectedFields {
		return sdkmath.Uint{}, nil, false
	}
	return collectionID, fields, true
}

func legacyVotingTrackerKey(key string) (string, bool) {
	collectionID, fields, ok := decodeV2TrackerKey(key, 5)
	if !ok {
		return "", false
	}
	return constructLegacyTrackerKey(collectionID, fields...), true
}

func legacyVotingChallengeTrackerKey(key string) (string, bool) {
	collectionID, fields, ok := decodeV2TrackerKey(key, 4)
	if !ok {
		return "", false
	}
	return constructLegacyTrackerKey(collectionID, fields...), true
}

// Note be careful when getting details from a key because there could be a "-" (BalanceKeyDelimiter) in other fields.

// validateBalanceKeyAndExtractAddress validates a balance key identically to
// GetDetailsFromBalanceKey and returns the parsed (collectionIdU64, address) without
// allocating an sdkmath.Uint/big.Int.
func validateBalanceKeyAndExtractAddress(id string) (uint64, string, error) {
	dashIdx := strings.IndexByte(id, '-')
	if dashIdx < 0 {
		return 0, "", errorsmod.Wrapf(ErrInvalidBalanceKeyFormat, "expected 2 parts, got 1")
	}
	part0 := id[:dashIdx]
	part1 := id[dashIdx+1:]
	if strings.IndexByte(part1, '-') >= 0 {
		return 0, "", errorsmod.Wrapf(ErrInvalidBalanceKeyFormat, "expected 2 parts, got %d", strings.Count(id, BalanceKeyDelimiter)+1)
	}

	// Validate that the collection ID can be parsed
	if part0 == "" {
		return 0, "", errorsmod.Wrap(ErrEmptyCollectionIDInBalanceKey, "")
	}

	collection_id, err := strconv.ParseUint(part0, 10, 64)
	if err != nil {
		return 0, "", errorsmod.Wrapf(ErrInvalidBalanceKeyFormat, "invalid collection ID '%s' in balance key: %v", part0, err)
	}

	// Validate collection ID is not zero (collection IDs start from 1)
	if collection_id == 0 {
		return 0, "", errorsmod.Wrap(ErrCollectionIDCannotBeZero, "")
	}

	// Validate that the address is not empty
	if part1 == "" {
		return 0, "", errorsmod.Wrap(ErrEmptyAddressInBalanceKey, "")
	}

	return collection_id, part1, nil
}

// Helper function to unparse a balance key and get the information from it.
func GetDetailsFromBalanceKey(id string) (BalanceKeyDetails, error) {
	collection_id, addr, err := validateBalanceKeyAndExtractAddress(id)
	if err != nil {
		return BalanceKeyDetails{}, err
	}
	return BalanceKeyDetails{
		address:      addr,
		collectionId: types.NewUintFromU64(collection_id),
	}, nil
}

// Prefixer functions

// storeKey safely builds a prefixed store key from a prefix and a string suffix.
// It guards against integer overflow when computing the allocation size.
func storeKey(prefix []byte, suffix string) []byte {
	if len(suffix) > math.MaxInt-len(prefix) {
		panic("store key allocation size overflow")
	}
	key := make([]byte, len(prefix)+len(suffix))
	copy(key, prefix)
	copy(key[len(prefix):], suffix)
	return key
}

// collectionStoreKey returns the byte representation of the collection key ([]byte{0x01} + collectionId as 8-byte big-endian)
// Uses fixed-width binary encoding to prevent key collisions from decimal string truncation
func collectionStoreKey(collectionId sdkmath.Uint) []byte {
	key := make([]byte, len(CollectionKey)+IDLength)
	copy(key, CollectionKey)
	// Use fixed-width binary encoding (8 bytes big-endian) instead of decimal string
	// This prevents truncation when collectionId >= 100,000,000 (9+ digits)
	binary.BigEndian.PutUint64(key[len(CollectionKey):], collectionId.BigIntMut().Uint64())
	return key
}

// userBalanceStoreKey returns the byte representation of the collection balance store key ([]byte{0x02} + balanceKey)
func userBalanceStoreKey(balanceKey string) []byte {
	return storeKey(UserBalanceKey, balanceKey)
}

func usedClaimChallengeStoreKey(usedClaimChallengeKey string) []byte {
	return storeKey(UsedClaimChallengeKey, usedClaimChallengeKey)
}

// nextCollectionIdKey returns the byte representation of the next asset id key ([]byte{0x03})
func nextCollectionIdKey() []byte {
	return NextCollectionIdKey
}

func nextAddressListCounterKey() []byte {
	return NextAddressListIdKey
}

func addressListStoreKey(addressListKey string) []byte {
	return storeKey(AddressListKey, addressListKey)
}

func approvalTrackerStoreKey(approvalTrackerKey string) []byte {
	return storeKey(ApprovalTrackerKey, approvalTrackerKey)
}

func approvalVersionStoreKey(approvalVersionKey string) []byte {
	return storeKey(ApprovalVersionKey, approvalVersionKey)
}

func dynamicStoreStoreKey(storeId sdkmath.Uint) []byte {
	key := make([]byte, len(DynamicStoreKey)+IDLength)
	copy(key, DynamicStoreKey)
	// Use fixed-width binary encoding (8 bytes big-endian) instead of decimal string
	// This prevents truncation when storeId >= 100,000,000 (9+ digits)
	binary.BigEndian.PutUint64(key[len(DynamicStoreKey):], storeId.BigIntMut().Uint64())
	return key
}

func nextDynamicStoreIdKey() []byte {
	return NextDynamicStoreIdKey
}

func dynamicStoreValueStoreKey(storeId sdkmath.Uint, address string) []byte {
	key := make([]byte, len(DynamicStoreValueKey)+IDLength+len(address))
	copy(key, DynamicStoreValueKey)
	// Use fixed-width binary encoding (8 bytes big-endian) instead of decimal string
	// This prevents truncation when storeId >= 100,000,000 (9+ digits)
	binary.BigEndian.PutUint64(key[len(DynamicStoreValueKey):], storeId.BigIntMut().Uint64())
	copy(key[len(DynamicStoreValueKey)+IDLength:], address)
	return key
}

func ethSignatureTrackerStoreKey(ethSignatureTrackerKey string) []byte {
	return storeKey(ETHSignatureTrackerKey, ethSignatureTrackerKey)
}

func votingTrackerStoreKey(votingTrackerKey string) []byte {
	return storeKey(VotingTrackerKey, votingTrackerKey)
}

func votingChallengeTrackerStoreKey(key string) []byte {
	return storeKey(VotingChallengeTrackerKey, key)
}

func reservedProtocolAddressStoreKey(address string) []byte {
	return storeKey(ReservedProtocolAddressKey, address)
}

func poolAddressCacheStoreKey(address string) []byte {
	return storeKey(PoolAddressCacheKey, address)
}

// collectionStatsStoreKey returns the byte representation of the collection stats key ([]byte{0x15} + collectionId as 8-byte big-endian)
func collectionStatsStoreKey(collectionId sdkmath.Uint) []byte {
	key := make([]byte, len(CollectionStatsKey)+IDLength)
	copy(key, CollectionStatsKey)
	binary.BigEndian.PutUint64(key[len(CollectionStatsKey):], collectionId.BigIntMut().Uint64())
	return key
}
