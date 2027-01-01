package types

import (
	"encoding/hex"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"

	sdkerrors "cosmossdk.io/errors"
	sdkmath "cosmossdk.io/math"
	appparams "github.com/bitbadges/bitbadgeschain/app/params"
	"github.com/bitbadges/bitbadgeschain/pkg/bech32fast"
	cmtmldsa65 "github.com/cometbft/cometbft/crypto/mldsa65"
	sdk "github.com/cosmos/cosmos-sdk/types"
)

const (
	// MaxUint64Value represents the maximum value for uint64
	MaxUint64Value = math.MaxUint64
	// MaxMerkleProofs caps the number of Merkle proofs allowed per transfer.
	MaxMerkleProofs = 100
)

var (
	// URI must be a valid URI. Method <= 10 characters long. Path <= 90 characters long.
	reUriString = `\w+:(\/?\/?)[^\s]+`
	reUri       = regexp.MustCompile(fmt.Sprintf(`^%s$`, reUriString))

	// Cosmos wrapper path denom/symbol validation: only a-zA-Z, _, {, }, and -
	reCosmosWrapperPathString = `^[a-zA-Z_{}-]+$`
	reCosmosWrapperPath       = regexp.MustCompile(reCosmosWrapperPathString)

	// Approval ID validation: only alphanumeric characters, hyphens, and underscores
	reApprovalIdString = `^[a-zA-Z0-9_-]+$`
	reApprovalId       = regexp.MustCompile(reApprovalIdString)

	// Maximum user royalty basis points (100%)
	maxRoyaltyPercentageUint = sdkmath.NewUint(10000)
)

func duplicateInStringArray(arr []string) bool {
	n := len(arr)
	if n <= 1 {
		return false
	}
	if n <= 8 {
		for i := 1; i < n; i++ {
			v := arr[i]
			for j := 0; j < i; j++ {
				if arr[j] == v {
					return true
				}
			}
		}
		return false
	}
	visited := make(map[string]struct{}, n)
	for i := 0; i < n; i++ {
		if _, exists := visited[arr[i]]; exists {
			return true
		}
		visited[arr[i]] = struct{}{}
	}
	return false
}

// findDuplicateInStringArray returns the first duplicate value found and its indices
func findDuplicateInStringArray(arr []string) (string, int, int) {
	n := len(arr)
	if n <= 1 {
		return "", -1, -1
	}
	if n <= 8 {
		for i := 1; i < n; i++ {
			v := arr[i]
			for j := 0; j < i; j++ {
				if arr[j] == v {
					return v, j, i
				}
			}
		}
		return "", -1, -1
	}
	visited := make(map[string]int, n)
	for i := 0; i < n; i++ {
		if prevIndex, exists := visited[arr[i]]; exists {
			return arr[i], prevIndex, i
		}
		visited[arr[i]] = i
	}
	return "", -1, -1
}

// isValidURI matches `^\w+:(\/?\/?)[^\s]+$` (RE2 ASCII \w=[0-9A-Za-z_], \s=[\t\n\f\r ])
// in a single zero-allocation byte pass.
func isValidURI(uri string) bool {
	n := len(uri)
	i := 0
	for i < n {
		c := uri[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' {
			i++
			continue
		}
		break
	}
	if i == 0 || i >= n || uri[i] != ':' {
		return false
	}
	i++ // consume ':'
	if i >= n {
		return false
	}
	for ; i < n; i++ {
		switch uri[i] {
		case ' ', '\t', '\n', '\f', '\r':
			return false
		}
	}
	return true
}

func isValidCosmosWrapperPathChars(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || c == '{' || c == '}' || c == '-') {
			return false
		}
	}
	return true
}

// Validate uri and subasset uri returns whether both the uri and subasset uri is valid. Max 100 characters each.
func ValidateURI(uri string) error {
	if uri == "" {
		return nil
	}

	if !isValidURI(uri) {
		return sdkerrors.Wrapf(ErrInvalidURI, "invalid URI: %s", uri)
	}

	return nil
}

// ValidateCosmosWrapperPathDenom validates that a cosmos wrapper path denom contains only allowed characters: a-zA-Z, _, {, }, and -
func ValidateCosmosWrapperPathDenom(denom string) error {
	if denom == "" {
		return sdkerrors.Wrapf(ErrInvalidRequest, "denom cannot be empty")
	}

	if !isValidCosmosWrapperPathChars(denom) {
		return sdkerrors.Wrapf(ErrInvalidRequest, "denom contains invalid characters - only a-zA-Z, _, {, }, and - are allowed: %s", denom)
	}

	// Braces are only allowed as a single {id} placeholder; the substituted denom must be a
	// valid bank denom once the module prefix ("badges:<collectionId>:") is applied.
	if strings.Count(denom, "{id}") > 1 {
		return sdkerrors.Wrapf(ErrInvalidRequest, "denom may contain the {id} placeholder at most once: %s", denom)
	}
	substituted := strings.ReplaceAll(denom, "{id}", "1")
	if strings.ContainsAny(substituted, "{}") {
		return sdkerrors.Wrapf(ErrInvalidRequest, "denom contains braces other than the {id} placeholder: %s", denom)
	}
	if err := sdk.ValidateDenom("badges:1:" + substituted); err != nil {
		return sdkerrors.Wrapf(ErrInvalidRequest, "denom is not a valid bank denom: %s", denom)
	}

	return nil
}

// ValidateCosmosCoinBackedPathDenom validates that a cosmos coin backed path denom is a valid,
// bank-transferable denomination.
func ValidateCosmosCoinBackedPathDenom(denom string) error {
	if denom == "" {
		return sdkerrors.Wrapf(ErrInvalidRequest, "ibc denom cannot be empty")
	}
	if err := sdk.ValidateDenom(denom); err != nil {
		return sdkerrors.Wrapf(ErrInvalidRequest, "invalid cosmos coin backed path denom %q: %v", denom, err)
	}
	if strings.HasPrefix(denom, "badgeslp:") {
		return sdkerrors.Wrapf(ErrInvalidRequest, "cosmos coin backed path denom cannot be an alias denom: %s", denom)
	}
	if denom == appparams.ExtendedCoinUnit {
		return sdkerrors.Wrapf(ErrInvalidRequest, "cosmos coin backed path denom cannot be the EVM extended denom: %s", denom)
	}
	return nil
}

// ValidateCosmosWrapperPathSymbol validates that a cosmos wrapper path symbol contains only allowed characters: a-zA-Z, _, {, }, and -
func ValidateCosmosWrapperPathSymbol(symbol string) error {
	if symbol == "" {
		return nil // Symbol can be empty
	}

	if !isValidCosmosWrapperPathChars(symbol) {
		return sdkerrors.Wrapf(ErrInvalidRequest, "symbol contains invalid characters - only a-zA-Z, _, {, }, and - are allowed: %s", symbol)
	}

	return nil
}

// ValidateApprovalId validates that an approval ID contains only alphanumeric characters, hyphens, and underscores.
func ValidateApprovalId(approvalId string) error {
	if approvalId == "" {
		return sdkerrors.Wrapf(ErrInvalidRequest, "approval id cannot be empty")
	}

	for i := 0; i < len(approvalId); i++ {
		c := approvalId[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return sdkerrors.Wrapf(ErrInvalidRequest, "approval id contains invalid characters (only alphanumeric, hyphens, and underscores allowed): %s", approvalId)
		}
	}

	return nil
}

// getSDKConfigFast delegates to the shared process-scoped *sdk.Config fast path.
func getSDKConfigFast() *sdk.Config {
	return bech32fast.GetSDKConfigFast()
}

// isValidCanonicalLowerBech32AccAddr delegates to the shared zero-allocation stack
// Bech32 account address verifier.
func isValidCanonicalLowerBech32AccAddr(address string) bool {
	return bech32fast.IsValidCanonicalLowerAccAddr(address)
}

func ValidateAddress(address string, alowMint bool) error {
	if alowMint && (address == "Mint") {
		return nil
	}

	if isValidCanonicalLowerBech32AccAddr(address) {
		return nil
	}

	// Validate address using global SDK config (should be "bb" prefix)
	accAddr, err := sdk.AccAddressFromBech32(address)
	if err != nil {
		return sdkerrors.Wrapf(ErrInvalidAddress, "invalid address: %s", err)
	}

	// bech32 decoding also accepts the all-uppercase spelling; addresses are used as
	// store keys and compared as strings, so only the canonical spelling is accepted.
	if accAddr.String() != address {
		return sdkerrors.Wrapf(ErrInvalidAddress, "invalid address: %s is not in canonical form (expected %s)", address, accAddr.String())
	}
	return nil
}

func DoRangesOverlap(ids []*UintRange) bool {
	n := len(ids)
	if n <= 1 {
		return false
	}

	// Zero-allocation O(n) fast path when ranges are valid, strictly sorted, and disjoint.
	strictlyDisjoint := !ids[0].Start.GT(ids[0].End)
	if strictlyDisjoint {
		for i := 1; i < n; i++ {
			if ids[i].Start.GT(ids[i].End) || !ids[i-1].End.LT(ids[i].Start) {
				strictlyDisjoint = false
				break
			}
		}
		if strictlyDisjoint {
			return false
		}
	}

	// Create a copy to avoid modifying the input slice
	idsCopy := make([]*UintRange, n)
	copy(idsCopy, ids)

	sortUintRanges(idsCopy)

	// Check if any overlap
	for i := 1; i < n; i++ {
		if idsCopy[i].Start.LTE(idsCopy[i-1].End) {
			return true
		}
	}

	return false
}

type indexedUintRange struct {
	idx   int
	start sdkmath.Uint
	end   sdkmath.Uint
}

// findFirstOverlappingRangePair returns the exact lexicographically smallest (i, j) with i < j
// whose ranges overlap in O(n log n) time, or (-1, -1) if no ranges overlap.
// Precondition: every element in ranges is non-nil with non-nil Start <= End.
func findFirstOverlappingRangePair(ranges []*UintRange) (int, int) {
	n := len(ranges)
	indexed := make([]indexedUintRange, n)
	for i, r := range ranges {
		indexed[i] = indexedUintRange{idx: i, start: r.Start, end: r.End}
	}
	slices.SortFunc(indexed, func(a, b indexedUintRange) int {
		if a.start.LT(b.start) {
			return -1
		}
		if a.start.GT(b.start) {
			return 1
		}
		if a.idx < b.idx {
			return -1
		}
		if a.idx > b.idx {
			return 1
		}
		return 0
	})

	// An interval indexed[p] overlaps at least one other interval iff either:
	//   (1) p > 0 && indexed[p].start <= max_{t < p} indexed[t].end, or
	//   (2) p+1 < n && indexed[p+1].start <= indexed[p].end.
	// The minimum original index among all overlapping intervals is therefore
	// guaranteed to be the exact smallest i in the lexicographically first pair (i, j).
	minI := math.MaxInt
	maxEnd := indexed[0].end
	for p := 0; p < n; p++ {
		overlaps := (p > 0 && indexed[p].start.LTE(maxEnd)) ||
			(p+1 < n && indexed[p+1].start.LTE(indexed[p].end))
		if overlaps && indexed[p].idx < minI {
			minI = indexed[p].idx
		}
		if indexed[p].end.GT(maxEnd) {
			maxEnd = indexed[p].end
		}
	}
	if minI == math.MaxInt {
		return -1, -1
	}

	ri := ranges[minI]
	for j := minI + 1; j < n; j++ {
		rj := ranges[j]
		if ri.Start.LTE(rj.End) && rj.Start.LTE(ri.End) {
			return minI, j
		}
	}
	return -1, -1
}

// Validates ranges are valid. If end.IsZero(), we assume end == start.
func ValidateRangesAreValid(tokenUintRanges []*UintRange, allowAllUints bool, errorOnEmpty bool) error {
	if len(tokenUintRanges) == 0 {
		if errorOnEmpty {
			return sdkerrors.Wrapf(ErrInvalidUintRangeSpecified, "ID ranges cannot be empty (length == 0)")
		}
		return nil
	}

	strictlyDisjoint := true
	if !allowAllUints {
		var prevEnd uint64
		for i, tokenUintRange := range tokenUintRanges {
			if tokenUintRange == nil {
				return sdkerrors.Wrapf(ErrRangesIsNil, "range at index %d is nil", i)
			}

			if tokenUintRange.Start.IsNil() || tokenUintRange.End.IsNil() {
				return sdkerrors.Wrapf(ErrUintUnititialized, "ID range at index %d has nil start and/or end", i)
			}

			sBI := tokenUintRange.Start.BigIntMut()
			eBI := tokenUintRange.End.BigIntMut()
			if sBI.IsUint64() && eBI.IsUint64() {
				s := sBI.Uint64()
				e := eBI.Uint64()
				if s > e {
					return sdkerrors.Wrapf(ErrStartGreaterThanEnd, "range at index %d has start %s greater than end %s", i, tokenUintRange.Start.String(), tokenUintRange.End.String())
				}
				if s == 0 || e == 0 {
					return sdkerrors.Wrapf(ErrUintUnititialized, "ID range at index %d has zero start and/or end", i)
				}
				if i > 0 && strictlyDisjoint && prevEnd >= s {
					strictlyDisjoint = false
				}
				prevEnd = e
				continue
			}

			if tokenUintRange.Start.GT(tokenUintRange.End) {
				return sdkerrors.Wrapf(ErrStartGreaterThanEnd, "range at index %d has start %s greater than end %s", i, tokenUintRange.Start.String(), tokenUintRange.End.String())
			}
			if isUintZero(tokenUintRange.Start) || isUintZero(tokenUintRange.End) {
				return sdkerrors.Wrapf(ErrUintUnititialized, "ID range at index %d has zero start and/or end", i)
			}
			if !sBI.IsUint64() {
				return sdkerrors.Wrapf(ErrUintGreaterThanMax, "range at index %d has start %s greater than max %s", i, tokenUintRange.Start.String(), maxUint64DefaultVal.String())
			}
			return sdkerrors.Wrapf(ErrUintGreaterThanMax, "range at index %d has end %s greater than max %s", i, tokenUintRange.End.String(), maxUint64DefaultVal.String())
		}
	} else {
		var prevEnd sdkmath.Uint
		for i, tokenUintRange := range tokenUintRanges {
			if tokenUintRange == nil {
				return sdkerrors.Wrapf(ErrRangesIsNil, "range at index %d is nil", i)
			}

			if tokenUintRange.Start.IsNil() || tokenUintRange.End.IsNil() {
				return sdkerrors.Wrapf(ErrUintUnititialized, "ID range at index %d has nil start and/or end", i)
			}

			if tokenUintRange.Start.GT(tokenUintRange.End) {
				return sdkerrors.Wrapf(ErrStartGreaterThanEnd, "range at index %d has start %s greater than end %s", i, tokenUintRange.Start.String(), tokenUintRange.End.String())
			}

			if i > 0 && strictlyDisjoint && !prevEnd.LT(tokenUintRange.Start) {
				strictlyDisjoint = false
			}
			prevEnd = tokenUintRange.End
		}
	}

	if strictlyDisjoint {
		return nil
	}

	if i, j := findFirstOverlappingRangePair(tokenUintRanges); i >= 0 {
		return sdkerrors.Wrapf(ErrRangesOverlap, "ranges at indices %d [%s-%s] and %d [%s-%s] overlap", i, tokenUintRanges[i].Start.String(), tokenUintRanges[i].End.String(), j, tokenUintRanges[j].Start.String(), tokenUintRanges[j].End.String())
	}

	return nil
}

// Validates no element is X
func ValidateNoElementIsX(amounts []sdkmath.Uint, x sdkmath.Uint) error {
	for _, amount := range amounts {
		if amount.Equal(x) {
			return sdkerrors.Wrapf(ErrElementCantEqualThis, "amount cannot equal %s", x.String())
		}
	}
	return nil
}

// Validates no element is X
func ValidateNoStringElementIsX(addresses []string, x string) error {
	for _, amount := range addresses {
		if amount == x {
			return sdkerrors.Wrapf(ErrElementCantEqualThis, "address cannot equal %s", x)
		}
	}
	return nil
}

// MaxTimezoneOffsetMinutes is the widest real-world UTC offset in minutes
// (UTC+14:00 is observed in Kiribati; UTC-12:00 is the westernmost common
// offset). We bound |offset| ≤ 14 * 60 = 840 regardless of sign. Anything
// larger is either a malformed client or a griefing attempt.
const MaxTimezoneOffsetMinutes = uint64(14 * 60)

// ValidateAltTimeChecks validates alt time checks for offline hours, days,
// months, days-of-month, weeks-of-year, and the timezone offset magnitude.
//
// All fields originate from attacker-controlled messages (e.g.
// MsgSetIncomingApproval). Without these bounds, a caller can set
// TimezoneOffsetMinutes to an arbitrary sdkmath.Uint, which would later
// panic during transfer evaluation when the consumer calls .Uint64() on an
// out-of-uint64-range value, or silently wrap through int64 overflow for
// values in [2^63, 2^64-1]. We reject at validate-basic time so the producer
// fails fast rather than the consumer band-aiding.
func ValidateAltTimeChecks(altTimeChecks *AltTimeChecks) error {
	if altTimeChecks == nil {
		return nil
	}

	// Validate offline hours (0-23)
	if err := validateTimeRanges(altTimeChecks.OfflineHours, 0, 23, "offline hours"); err != nil {
		return err
	}

	// Validate offline days of week (0-6, Sunday..Saturday)
	if err := validateTimeRanges(altTimeChecks.OfflineDays, 0, 6, "offline days"); err != nil {
		return err
	}

	// Validate offline months (1-12, January..December)
	if err := validateTimeRanges(altTimeChecks.OfflineMonths, 1, 12, "offline months"); err != nil {
		return err
	}

	// Validate offline days of month (1-31)
	if err := validateTimeRanges(altTimeChecks.OfflineDaysOfMonth, 1, 31, "offline days of month"); err != nil {
		return err
	}

	// Validate offline weeks of year (1-53, ISO 8601 week numbering).
	// ISO weeks can be 53 in long years (e.g. 2020, 2026), so upper bound is 53.
	if err := validateTimeRanges(altTimeChecks.OfflineWeeksOfYear, 1, 53, "offline weeks of year"); err != nil {
		return err
	}

	// Validate timezone offset magnitude. The proto field is an sdkmath.Uint
	// (arbitrary 256-bit), so we must defend against values that would panic
	// or silently wrap when converted to a time.Duration later in
	// x/tokenization/approval_criteria/alt_time_checks.go.
	if !altTimeChecks.TimezoneOffsetMinutes.IsNil() {
		// Reject anything that doesn't fit in uint64 (would panic in .Uint64()).
		tzBI := altTimeChecks.TimezoneOffsetMinutes.BigIntMut()
		if !tzBI.IsUint64() {
			return sdkerrors.Wrapf(ErrInvalidRequest, "timezoneOffsetMinutes exceeds uint64 range (max real-world offset is %d minutes)", MaxTimezoneOffsetMinutes)
		}
		offsetMinutes := tzBI.Uint64()
		if offsetMinutes > MaxTimezoneOffsetMinutes {
			return sdkerrors.Wrapf(ErrInvalidRequest, "timezoneOffsetMinutes %d exceeds maximum real-world offset of %d minutes (±14 hours from UTC)", offsetMinutes, MaxTimezoneOffsetMinutes)
		}
	}

	return nil
}

// validateTimeRanges validates time ranges for hours or days
// It ensures:
// 1. Ranges are valid numbers within min-max (inclusive, allowing zero)
// 2. No duplicate values across multiple range objects
// 3. No wrapping allowed (if you need to wrap, create two separate ranges)
func validateTimeRanges(ranges []*UintRange, min, max uint64, fieldName string) error {
	if len(ranges) == 0 {
		return nil
	}

	// Track all values to check for duplicates using a zero-allocation uint64
	// bitmask when max < 64 (covers all AltTimeChecks domains: hours <= 23,
	// days <= 6, months <= 12, daysOfMonth <= 31, weeksOfYear <= 53).
	var seenMask uint64
	var seenValues map[uint64]bool
	useBitmask := max < 64
	if !useBitmask {
		seenValues = make(map[uint64]bool)
	}

	for i, r := range ranges {
		if r == nil {
			return sdkerrors.Wrapf(ErrInvalidRequest, "%s range at index %d is nil", fieldName, i)
		}

		if r.Start.IsNil() || r.End.IsNil() {
			return sdkerrors.Wrapf(ErrUintUnititialized, "%s range at index %d has nil start or end", fieldName, i)
		}

		// Reject values that do not fit in uint64 before calling .Uint64(),
		// which would panic on overflow. The subsequent `start > max` /
		// `end > max` checks will then reject values that fit in uint64 but
		// exceed the field's logical max.
		startBI := r.Start.BigIntMut()
		if !startBI.IsUint64() {
			return sdkerrors.Wrapf(ErrInvalidRequest, "%s range at index %d has start value that exceeds uint64 range (maximum is %d)", fieldName, i, max)
		}
		endBI := r.End.BigIntMut()
		if !endBI.IsUint64() {
			return sdkerrors.Wrapf(ErrInvalidRequest, "%s range at index %d has end value that exceeds uint64 range (maximum is %d)", fieldName, i, max)
		}

		start := startBI.Uint64()
		end := endBI.Uint64()

		// Check that start and end are within valid range [min, max] inclusive.
		if start < min {
			return sdkerrors.Wrapf(ErrInvalidRequest, "%s range at index %d has start value %d which is below minimum %d", fieldName, i, start, min)
		}

		if end < min {
			return sdkerrors.Wrapf(ErrInvalidRequest, "%s range at index %d has end value %d which is below minimum %d", fieldName, i, end, min)
		}

		if start > max {
			return sdkerrors.Wrapf(ErrInvalidRequest, "%s range at index %d has start value %d which exceeds maximum %d", fieldName, i, start, max)
		}

		if end > max {
			return sdkerrors.Wrapf(ErrInvalidRequest, "%s range at index %d has end value %d which exceeds maximum %d", fieldName, i, end, max)
		}

		// Check that start <= end (no wrapping allowed)
		if start > end {
			return sdkerrors.Wrapf(ErrInvalidRequest, "%s range at index %d has start %d greater than end %d (wrapping not allowed, use two separate ranges)", fieldName, i, start, end)
		}

		// Check for duplicates and collect all values in the range
		if useBitmask {
			for val := start; val <= end; val++ {
				bit := uint64(1) << val
				if seenMask&bit != 0 {
					return sdkerrors.Wrapf(ErrInvalidRequest, "%s range at index %d contains duplicate value %d that was already defined in another range", fieldName, i, val)
				}
				seenMask |= bit
			}
		} else {
			for val := start; val <= end; val++ {
				if seenValues[val] {
					return sdkerrors.Wrapf(ErrInvalidRequest, "%s range at index %d contains duplicate value %d that was already defined in another range", fieldName, i, val)
				}
				seenValues[val] = true
			}
		}
	}

	return nil
}

func ValidateAddressList(addressList *AddressList) error {
	if addressList.ListId == "" ||
		addressList.ListId == "Mint" ||
		addressList.ListId == "Manager" ||
		addressList.ListId == "AllWithoutMint" ||
		addressList.ListId == "None" {
		return sdkerrors.Wrapf(ErrInvalidAddress, "list ID is uninitialized")
	}

	if _, err := sdk.AccAddressFromBech32(addressList.ListId); err == nil {
		return sdkerrors.Wrapf(ErrInvalidAddress, "list ID cannot be a valid address")
	}

	if strings.Contains(addressList.ListId, ":") || strings.Contains(addressList.ListId, "!") {
		return sdkerrors.Wrapf(ErrInvalidAddress, "list ID cannot contain : or !")
	}

	if addressList.Uri != "" {
		if err := ValidateURI(addressList.Uri); err != nil {
			return err
		}
	}

	for _, address := range addressList.Addresses {
		// Check for empty addresses
		if address == "" {
			return sdkerrors.Wrapf(ErrInvalidAddress, "address list cannot contain empty addresses")
		}
		if err := ValidateAddress(address, false); err != nil {
			return err
		}
	}

	// check duplicate addresses in a single presized pass
	if dupValue, firstIdx, secondIdx := findDuplicateInStringArray(addressList.Addresses); firstIdx >= 0 {
		return sdkerrors.Wrapf(ErrDuplicateAddresses, "duplicate address '%s' found at indices %d and %d", dupValue, firstIdx, secondIdx)
	}

	return nil
}

// ValidateAddressListInput validates an AddressListInput (same validation as AddressList but without createdBy check)
func ValidateAddressListInput(addressListInput *AddressListInput) error {
	if addressListInput == nil {
		return sdkerrors.Wrapf(ErrInvalidRequest, "address list input cannot be nil")
	}

	if addressListInput.ListId == "" ||
		addressListInput.ListId == "Mint" ||
		addressListInput.ListId == "Total" ||
		addressListInput.ListId == "Manager" ||
		addressListInput.ListId == "All" ||
		addressListInput.ListId == "AllWithMint" ||
		addressListInput.ListId == "AllWithoutMint" ||
		addressListInput.ListId == "None" {
		return sdkerrors.Wrapf(ErrInvalidAddress, "list ID is uninitialized or reserved")
	}

	if err := ValidateAddress(addressListInput.ListId, false); err == nil {
		return sdkerrors.Wrapf(ErrInvalidAddress, "list ID cannot be a valid address")
	}

	if strings.Contains(addressListInput.ListId, ":") || strings.Contains(addressListInput.ListId, "!") {
		return sdkerrors.Wrapf(ErrInvalidAddress, "list ID cannot contain : or !")
	}

	if addressListInput.Uri != "" {
		if err := ValidateURI(addressListInput.Uri); err != nil {
			return err
		}
	}

	for _, address := range addressListInput.Addresses {
		// Check for empty addresses
		if address == "" {
			return sdkerrors.Wrapf(ErrInvalidAddress, "address list cannot contain empty addresses")
		}
		if err := ValidateAddress(address, false); err != nil {
			return err
		}
	}

	// check duplicate addresses in a single presized pass
	if dupValue, firstIdx, secondIdx := findDuplicateInStringArray(addressListInput.Addresses); firstIdx >= 0 {
		return sdkerrors.Wrapf(ErrDuplicateAddresses, "duplicate address '%s' found at indices %d and %d", dupValue, firstIdx, secondIdx)
	}

	return nil
}

func ValidateUserOutgoingApprovals(ctx sdk.Context, userOutgoingApprovals []*UserOutgoingApproval, fromAddress string, canChangeValues bool) error {
	for i, approval := range userOutgoingApprovals {
		if approval == nil {
			return sdkerrors.Wrapf(ErrInvalidRequest, "nil approval entry at index %d", i)
		}
	}
	castedTransfers := CastOutgoingTransfersToCollectionTransfers(userOutgoingApprovals, fromAddress)
	err := ValidateCollectionApprovals(ctx, castedTransfers, canChangeValues)
	return err
}

func ValidateUserIncomingApprovals(ctx sdk.Context, userIncomingApprovals []*UserIncomingApproval, toAddress string, canChangeValues bool) error {
	for i, approval := range userIncomingApprovals {
		if approval == nil {
			return sdkerrors.Wrapf(ErrInvalidRequest, "nil approval entry at index %d", i)
		}
	}
	castedTransfers := CastIncomingTransfersToCollectionTransfers(userIncomingApprovals, toAddress)
	err := ValidateCollectionApprovals(ctx, castedTransfers, canChangeValues)
	return err
}

func MaxNumTransfersIsBasicallyNil(maxNumTransfers *MaxNumTransfers) bool {
	return maxNumTransfers == nil || ((maxNumTransfers.OverallMaxNumTransfers.IsNil() || isUintZero(maxNumTransfers.OverallMaxNumTransfers)) &&
		(maxNumTransfers.PerToAddressMaxNumTransfers.IsNil() || isUintZero(maxNumTransfers.PerToAddressMaxNumTransfers)) &&
		(maxNumTransfers.PerFromAddressMaxNumTransfers.IsNil() || isUintZero(maxNumTransfers.PerFromAddressMaxNumTransfers)) &&
		(maxNumTransfers.PerInitiatedByAddressMaxNumTransfers.IsNil() || isUintZero(maxNumTransfers.PerInitiatedByAddressMaxNumTransfers)) &&
		(maxNumTransfers.ResetTimeIntervals == nil || IsResetTimeIntervalBasicallyNil(maxNumTransfers.ResetTimeIntervals)))
}

func IsResetTimeIntervalBasicallyNil(resetTimeInterval *ResetTimeIntervals) bool {
	return resetTimeInterval == nil || (resetTimeInterval.StartTime.IsNil() || isUintZero(resetTimeInterval.StartTime)) &&
		(resetTimeInterval.IntervalLength.IsNil() || isUintZero(resetTimeInterval.IntervalLength))
}

func hasPositiveMaxNumTransfersLimit(maxNumTransfers *MaxNumTransfers) bool {
	if maxNumTransfers == nil {
		return false
	}
	return (!maxNumTransfers.OverallMaxNumTransfers.IsNil() && !isUintZero(maxNumTransfers.OverallMaxNumTransfers)) ||
		(!maxNumTransfers.PerToAddressMaxNumTransfers.IsNil() && !isUintZero(maxNumTransfers.PerToAddressMaxNumTransfers)) ||
		(!maxNumTransfers.PerFromAddressMaxNumTransfers.IsNil() && !isUintZero(maxNumTransfers.PerFromAddressMaxNumTransfers)) ||
		(!maxNumTransfers.PerInitiatedByAddressMaxNumTransfers.IsNil() && !isUintZero(maxNumTransfers.PerInitiatedByAddressMaxNumTransfers))
}

func ValidateResetTimeIntervals(resetTimeIntervals *ResetTimeIntervals) error {
	if resetTimeIntervals == nil {
		return nil
	}
	hasStartTime := !resetTimeIntervals.StartTime.IsNil() && !isUintZero(resetTimeIntervals.StartTime)
	hasIntervalLength := !resetTimeIntervals.IntervalLength.IsNil() && !isUintZero(resetTimeIntervals.IntervalLength)
	if hasStartTime != hasIntervalLength {
		return sdkerrors.Wrapf(ErrInvalidRequest, "resetTimeIntervals must set both startTime and intervalLength or neither")
	}
	return nil
}

func ValidateOwnershipCheckParty(party string) error {
	switch party {
	case "", "initiator", "sender", "recipient", MintAddress:
		return nil
	default:
		if err := ValidateAddress(party, false); err != nil {
			return sdkerrors.Wrapf(ErrInvalidAddress, "invalid ownershipCheckParty %q: must be empty, initiator, sender, recipient, Mint, or a valid bech32 address", party)
		}
		return nil
	}
}

func ApprovalAmountsIsBasicallyNil(approvalAmounts *ApprovalAmounts) bool {
	return approvalAmounts == nil || ((approvalAmounts.OverallApprovalAmount.IsNil() || isUintZero(approvalAmounts.OverallApprovalAmount)) &&
		(approvalAmounts.PerToAddressApprovalAmount.IsNil() || isUintZero(approvalAmounts.PerToAddressApprovalAmount)) &&
		(approvalAmounts.PerFromAddressApprovalAmount.IsNil() || isUintZero(approvalAmounts.PerFromAddressApprovalAmount)) &&
		(approvalAmounts.PerInitiatedByAddressApprovalAmount.IsNil() || isUintZero(approvalAmounts.PerInitiatedByAddressApprovalAmount)) &&
		(approvalAmounts.ResetTimeIntervals == nil || IsResetTimeIntervalBasicallyNil(approvalAmounts.ResetTimeIntervals)))
}

func CollectionApprovalIsAutoScannable(approvalCriteria *ApprovalCriteria) bool {
	if approvalCriteria == nil {
		return true
	}

	if approvalCriteria.MustPrioritize {
		return false
	}

	if len(approvalCriteria.CoinTransfers) > 0 {
		return false
	}

	if approvalCriteria.PredeterminedBalances != nil && !PredeterminedBalancesIsBasicallyNil(approvalCriteria.PredeterminedBalances) {
		return false
	}

	// Theoretically, we might be able to remove this but two things:
	// 1. It could potentially change which IDs are received (but that only makes sense if predetermined balances is true)
	// 2. We need to pass stuff to MsgTransferTokens so this doesn't really make sense for auto-scanning
	if len(approvalCriteria.MerkleChallenges) > 0 {
		return false
	}

	// I guess ETH signatures also fall under same category
	if len(approvalCriteria.EthSignatureChallenges) > 0 {
		return false
	}

	if len(approvalCriteria.EvmQueryChallenges) > 0 {
		return false
	}

	if len(approvalCriteria.VotingChallenges) > 0 {
		return false
	}

	if approvalCriteria.AllowSpecialWrapping || approvalCriteria.AllowBackedMinting {
		return false
	}

	// if approvalCriteria.MaxNumTransfers != nil && !MaxNumTransfersIsBasicallyNil(approvalCriteria.MaxNumTransfers) {
	// 	return false
	// }

	// if approvalCriteria.DynamicStoreChallenges != nil && len(approvalCriteria.DynamicStoreChallenges) > 0 {
	// 	return false
	// }

	// if approvalCriteria.ApprovalAmounts != nil && !ApprovalAmountsIsBasicallyNil(approvalCriteria.ApprovalAmounts) {
	// 	return false
	// }

	// Note: mustOwnTokens, etc are fine since they are read-only during MsgTransferTokens

	return true
}

// EnforceMustPrioritizeForNonAutoScannable sets MustPrioritize=true on non-auto-scannable
// ApprovalCriteria. Non-auto-scannable approvals already require explicit prioritization
// in the transfer logic, so this normalizes the stored value to reflect actual behavior.
func EnforceMustPrioritizeForNonAutoScannable(ac *ApprovalCriteria) {
	if ac == nil {
		return
	}
	origVal := ac.MustPrioritize
	ac.MustPrioritize = false
	if !CollectionApprovalIsAutoScannable(ac) {
		ac.MustPrioritize = true
	} else {
		ac.MustPrioritize = origVal
	}
}

// EnforceMustPrioritizeForIncoming sets MustPrioritize=true on non-auto-scannable
// IncomingApprovalCriteria by casting to collection criteria and checking.
func EnforceMustPrioritizeForIncoming(ac *IncomingApprovalCriteria) {
	if ac == nil {
		return
	}
	casted := CastIncomingApprovalCriteriaToCollectionApprovalCriteria(ac)
	EnforceMustPrioritizeForNonAutoScannable(casted)
	ac.MustPrioritize = casted.MustPrioritize
}

// EnforceMustPrioritizeForOutgoing sets MustPrioritize=true on non-auto-scannable
// OutgoingApprovalCriteria by casting to collection criteria and checking.
func EnforceMustPrioritizeForOutgoing(ac *OutgoingApprovalCriteria) {
	if ac == nil {
		return
	}
	casted := CastOutgoingApprovalCriteriaToCollectionApprovalCriteria(ac)
	EnforceMustPrioritizeForNonAutoScannable(casted)
	ac.MustPrioritize = casted.MustPrioritize
}

func isReservedApprovalId(id string) bool {
	switch id {
	case "None", "All", "AllWithMint", "Mint", "Total", "Manager",
		"default-outgoing", "default-incoming", "self-initiated-outgoing",
		"self-initiated-incoming", "all-incoming", "all-incoming-transfers",
		"one-time-outgoing":
		return true
	default:
		return false
	}
}

func ValidateCollectionApprovals(ctx sdk.Context, collectionApprovals []*CollectionApproval, canChangeValues bool) error {
	for i, collectionApproval := range collectionApprovals {
		if collectionApproval == nil {
			return sdkerrors.Wrapf(ErrInvalidRequest, "collection approved transfer is nil at index %d", i)
		}
	}

	n := len(collectionApprovals)
	var nextSameIdx []int
	if n > 8 {
		// Precompute the exact smallest index j > i sharing ApprovalId in O(n)
		// so the validation loop below preserves 100% identical error priority and (i, j) reporting.
		nextSameIdx = make([]int, n)
		earliestAfter := make(map[string]int, n)
		for k := n - 1; k >= 0; k-- {
			id := collectionApprovals[k].ApprovalId
			if j, exists := earliestAfter[id]; exists {
				nextSameIdx[k] = j
			}
			earliestAfter[id] = k
		}
	}

	for i := 0; i < n; i++ {
		approvalId := collectionApprovals[i].ApprovalId
		if approvalId == "" {
			return sdkerrors.Wrapf(ErrInvalidRequest, "approval id is uninitialized at index %d", i)
		}

		if err := ValidateApprovalId(approvalId); err != nil {
			return sdkerrors.Wrapf(ErrInvalidRequest, "invalid approval id at index %d: %s", i, err.Error())
		}

		if isReservedApprovalId(approvalId) {
			return sdkerrors.Wrapf(ErrInvalidRequest, "approval id can not be %s at index %d", approvalId, i)
		}

		if strings.HasPrefix(approvalId, "AllWithout") {
			return sdkerrors.Wrapf(ErrInvalidRequest, "approval id can not start with AllWithout at index %d: %s", i, approvalId)
		}

		if nextSameIdx != nil {
			if j := nextSameIdx[i]; j > 0 {
				return sdkerrors.Wrapf(ErrInvalidRequest, "duplicate approval ids at indices %d and %d: %s", i, j, approvalId)
			}
		} else {
			for j := i + 1; j < n; j++ {
				if approvalId == collectionApprovals[j].ApprovalId {
					return sdkerrors.Wrapf(ErrInvalidRequest, "duplicate approval ids at indices %d and %d: %s", i, j, approvalId)
				}
			}
		}
	}

	for _, collectionApproval := range collectionApprovals {
		if collectionApproval == nil {
			return sdkerrors.Wrapf(ErrInvalidRequest, "collection approved transfer is nil")
		}

		if collectionApproval.FromListId == "" {
			return sdkerrors.Wrapf(ErrInvalidAddress, "from list id is uninitialized")
		}

		if collectionApproval.ToListId == "" {
			return sdkerrors.Wrapf(ErrInvalidAddress, "to list id is uninitialized")
		}

		if collectionApproval.ToListId == "Mint" {
			return sdkerrors.Wrapf(ErrInvalidRequest, "to list id cannot be Mint")
		}

		if collectionApproval.InitiatedByListId == "" {
			return sdkerrors.Wrapf(ErrInvalidAddress, "initiated by list id is uninitialized")
		}

		if collectionApproval.InitiatedByListId == "Mint" {
			return sdkerrors.Wrapf(ErrInvalidRequest, "initiated by list id cannot be Mint")
		}

		if err := ValidateRangesAreValid(collectionApproval.TokenIds, false, true); err != nil {
			return sdkerrors.Wrapf(err, "invalid token IDs")
		}

		if err := ValidateRangesAreValid(collectionApproval.TransferTimes, false, false); err != nil {
			return sdkerrors.Wrapf(err, "invalid transfer times")
		}

		if err := ValidateRangesAreValid(collectionApproval.OwnershipTimes, false, false); err != nil {
			return sdkerrors.Wrapf(err, "invalid transfer times")
		}

		if collectionApproval.Uri != "" {
			if err := ValidateURI(collectionApproval.Uri); err != nil {
				return err
			}
		}

		approvalCriteria := collectionApproval.ApprovalCriteria
		if approvalCriteria != nil {
			for _, coinTransfer := range approvalCriteria.CoinTransfers {
				if coinTransfer == nil {
					return sdkerrors.Wrapf(ErrInvalidRequest, "coin transfer is nil")
				}

				if !coinTransfer.OverrideToWithInitiator && ValidateAddress(coinTransfer.To, true) != nil {
					return sdkerrors.Wrapf(ErrInvalidRequest, "invalid to address")
				}

				if len(coinTransfer.Coins) == 0 {
					return sdkerrors.Wrapf(ErrInvalidRequest, "coin transfer coins cannot be empty")
				}

				for _, coinToTransfer := range coinTransfer.Coins {
					if coinToTransfer == nil {
						return sdkerrors.Wrapf(ErrInvalidRequest, "coin to transfer is nil")
					}

					if coinToTransfer.Amount.IsNil() {
						return sdkerrors.Wrapf(ErrInvalidRequest, "coin amount is uninitialized")
					}

					if !coinToTransfer.Amount.IsPositive() {
						return sdkerrors.Wrapf(ErrInvalidRequest, "coin amount must be positive")
					}

					if coinToTransfer.Denom == "" {
						return sdkerrors.Wrapf(ErrInvalidRequest, "coin denom is uninitialized")
					}

					if err := sdk.ValidateDenom(coinToTransfer.Denom); err != nil {
						return sdkerrors.Wrapf(ErrInvalidRequest, "invalid coin denom: %s", err)
					}
				}
			}

			// Require at least one positive MaxNumTransfers limit when overrideFromWithApproverAddress is set.
			if !hasPositiveMaxNumTransfersLimit(approvalCriteria.MaxNumTransfers) {
				for _, coinTransfer := range approvalCriteria.CoinTransfers {
					if coinTransfer != nil && coinTransfer.OverrideFromWithApproverAddress {
						return sdkerrors.Wrapf(ErrInvalidRequest, "overrideFromWithApproverAddress cannot be used when maxNumTransfers is unlimited (nothing set)")
					}
				}
			}

			usingLeafIndexForTransferOrder := false
			challengeTrackerIdForTransferOrder := ""
			if approvalCriteria.PredeterminedBalances != nil && approvalCriteria.PredeterminedBalances.OrderCalculationMethod != nil && approvalCriteria.PredeterminedBalances.OrderCalculationMethod.UseMerkleChallengeLeafIndex {
				usingLeafIndexForTransferOrder = true
				challengeTrackerIdForTransferOrder = approvalCriteria.PredeterminedBalances.OrderCalculationMethod.ChallengeTrackerId
			}

			if err := ValidateMerkleChallenges(approvalCriteria.MerkleChallenges, usingLeafIndexForTransferOrder, challengeTrackerIdForTransferOrder); err != nil {
				return sdkerrors.Wrapf(err, "invalid challenges")
			}

			if err := ValidateETHSignatureChallenges(approvalCriteria.EthSignatureChallenges); err != nil {
				return err
			}

			if err := ValidateEVMQueryChallenges(approvalCriteria.EvmQueryChallenges); err != nil {
				return sdkerrors.Wrapf(err, "invalid EVM query challenges")
			}

			if canChangeValues {
				if approvalCriteria.MustOwnTokens == nil {
					approvalCriteria.MustOwnTokens = []*MustOwnTokens{}
				}

				if approvalCriteria.DynamicStoreChallenges == nil {
					approvalCriteria.DynamicStoreChallenges = []*DynamicStoreChallenge{}
				}

				if approvalCriteria.VotingChallenges == nil {
					approvalCriteria.VotingChallenges = []*VotingChallenge{}
				}
			}

			for _, mustOwnTokenBalance := range approvalCriteria.MustOwnTokens {
				if mustOwnTokenBalance == nil {
					return sdkerrors.Wrapf(ErrInvalidRequest, "mustOwnTokens balance is nil")
				}

				if err := ValidateRangesAreValid(mustOwnTokenBalance.TokenIds, false, false); err != nil {
					return sdkerrors.Wrapf(err, "invalid token IDs")
				}

				if err := ValidateRangesAreValid(mustOwnTokenBalance.OwnershipTimes, false, false); err != nil {
					return sdkerrors.Wrapf(err, "invalid owned times")
				}

				amountRangeArr := [1]*UintRange{mustOwnTokenBalance.AmountRange}
				if err := ValidateRangesAreValid(amountRangeArr[:], true, true); err != nil {
					return sdkerrors.Wrapf(err, "invalid transfer times")
				}

				if mustOwnTokenBalance.CollectionId.IsNil() {
					return sdkerrors.Wrapf(ErrUintUnititialized, "collection id is uninitialized (nil)")
				}
				if !mustOwnTokenBalance.CollectionId.BigIntMut().IsUint64() {
					return sdkerrors.Wrapf(ErrInvalidCollectionID, "mustOwnTokens collectionId exceeds uint64 range")
				}
				// CollectionId 0 is allowed — means "this collection" (self-reference, resolved at runtime)

				if err := ValidateOwnershipCheckParty(mustOwnTokenBalance.OwnershipCheckParty); err != nil {
					return sdkerrors.Wrapf(err, "invalid mustOwnTokens ownershipCheckParty")
				}
			}

			// Validate dynamic store challenges and check for duplicate store IDs
			var storeIds map[uint64]struct{}
			if len(approvalCriteria.DynamicStoreChallenges) > 1 {
				storeIds = make(map[uint64]struct{}, len(approvalCriteria.DynamicStoreChallenges))
			}
			for _, challenge := range approvalCriteria.DynamicStoreChallenges {
				if challenge == nil {
					return sdkerrors.Wrapf(ErrInvalidRequest, "dynamic store challenge is nil")
				}

				if challenge.StoreId.IsNil() {
					return sdkerrors.Wrapf(ErrUintUnititialized, "dynamic store challenge storeId is uninitialized")
				}

				if challenge.StoreId.IsZero() {
					return sdkerrors.Wrapf(ErrUintUnititialized, "dynamic store challenge storeId is zero")
				}

				storeIdBI := challenge.StoreId.BigIntMut()
				if !storeIdBI.IsUint64() {
					return sdkerrors.Wrapf(ErrInvalidDynamicStoreID, "dynamic store challenge storeId exceeds uint64 range")
				}

				if err := ValidateOwnershipCheckParty(challenge.OwnershipCheckParty); err != nil {
					return sdkerrors.Wrapf(err, "invalid dynamic store challenge ownershipCheckParty")
				}

				if storeIds != nil {
					storeIdU64 := storeIdBI.Uint64()
					if _, dup := storeIds[storeIdU64]; dup {
						return sdkerrors.Wrapf(ErrInvalidRequest, "duplicate dynamic store challenge storeId: %s", challenge.StoreId.String())
					}
					storeIds[storeIdU64] = struct{}{}
				}
			}

			// Validate voting challenges and check for duplicate proposal IDs
			var proposalIds map[string]struct{}
			if len(approvalCriteria.VotingChallenges) > 1 {
				proposalIds = make(map[string]struct{}, len(approvalCriteria.VotingChallenges))
			}
			for _, challenge := range approvalCriteria.VotingChallenges {
				if challenge == nil {
					return sdkerrors.Wrapf(ErrInvalidRequest, "voting challenge is nil")
				}

				if err := challenge.ValidateBasic(); err != nil {
					return sdkerrors.Wrapf(err, "invalid voting challenge")
				}

				if proposalIds != nil {
					if _, dup := proposalIds[challenge.ProposalId]; dup {
						return sdkerrors.Wrapf(ErrInvalidRequest, "duplicate voting challenge proposalId: %s", challenge.ProposalId)
					}
					proposalIds[challenge.ProposalId] = struct{}{}
				}
			}

			if canChangeValues {

				if approvalCriteria.ApprovalAmounts == nil {
					approvalCriteria.ApprovalAmounts = &ApprovalAmounts{}
				}

				if approvalCriteria.ApprovalAmounts.OverallApprovalAmount.IsNil() {
					approvalCriteria.ApprovalAmounts.OverallApprovalAmount = zeroBalanceUint
				}

				if approvalCriteria.ApprovalAmounts.PerToAddressApprovalAmount.IsNil() {
					approvalCriteria.ApprovalAmounts.PerToAddressApprovalAmount = zeroBalanceUint
				}

				if approvalCriteria.ApprovalAmounts.PerFromAddressApprovalAmount.IsNil() {
					approvalCriteria.ApprovalAmounts.PerFromAddressApprovalAmount = zeroBalanceUint
				}

				if approvalCriteria.ApprovalAmounts.PerInitiatedByAddressApprovalAmount.IsNil() {
					approvalCriteria.ApprovalAmounts.PerInitiatedByAddressApprovalAmount = zeroBalanceUint
				}

				if approvalCriteria.ApprovalAmounts.ResetTimeIntervals == nil {
					approvalCriteria.ApprovalAmounts.ResetTimeIntervals = &ResetTimeIntervals{}
				}

				if approvalCriteria.ApprovalAmounts.ResetTimeIntervals.StartTime.IsNil() {
					approvalCriteria.ApprovalAmounts.ResetTimeIntervals.StartTime = zeroBalanceUint
				}

				if approvalCriteria.ApprovalAmounts.ResetTimeIntervals.IntervalLength.IsNil() {
					approvalCriteria.ApprovalAmounts.ResetTimeIntervals.IntervalLength = zeroBalanceUint
				}
			}

			// Validate ApprovalAmounts: if amountTrackerId is empty/nil but other fields are set, throw error
			if approvalCriteria.ApprovalAmounts != nil {
				if err := ValidateResetTimeIntervals(approvalCriteria.ApprovalAmounts.ResetTimeIntervals); err != nil {
					return sdkerrors.Wrapf(err, "invalid approvalAmounts resetTimeIntervals")
				}

				hasNonNilFields := (!approvalCriteria.ApprovalAmounts.OverallApprovalAmount.IsNil() && !isUintZero(approvalCriteria.ApprovalAmounts.OverallApprovalAmount)) ||
					(!approvalCriteria.ApprovalAmounts.PerToAddressApprovalAmount.IsNil() && !isUintZero(approvalCriteria.ApprovalAmounts.PerToAddressApprovalAmount)) ||
					(!approvalCriteria.ApprovalAmounts.PerFromAddressApprovalAmount.IsNil() && !isUintZero(approvalCriteria.ApprovalAmounts.PerFromAddressApprovalAmount)) ||
					(!approvalCriteria.ApprovalAmounts.PerInitiatedByAddressApprovalAmount.IsNil() && !isUintZero(approvalCriteria.ApprovalAmounts.PerInitiatedByAddressApprovalAmount)) ||
					(approvalCriteria.ApprovalAmounts.ResetTimeIntervals != nil && !IsResetTimeIntervalBasicallyNil(approvalCriteria.ApprovalAmounts.ResetTimeIntervals))

				if hasNonNilFields && approvalCriteria.ApprovalAmounts.AmountTrackerId == "" {
					return sdkerrors.Wrapf(ErrInvalidRequest, "approvalAmounts has non-nil fields set but amountTrackerId is empty or nil")
				}
				if approvalCriteria.ApprovalAmounts.AmountTrackerId != "" {
					if err := ValidateApprovalId(approvalCriteria.ApprovalAmounts.AmountTrackerId); err != nil {
						return sdkerrors.Wrapf(ErrInvalidRequest, "invalid amountTrackerId in approvalAmounts: %s", err)
					}
				}
			}

			if canChangeValues {
				if approvalCriteria.AutoDeletionOptions == nil {
					approvalCriteria.AutoDeletionOptions = &AutoDeletionOptions{}
				}

				if approvalCriteria.UserApprovalSettings != nil && approvalCriteria.UserApprovalSettings.UserRoyalties != nil {
					if approvalCriteria.UserApprovalSettings.UserRoyalties.Percentage.IsNil() {
						approvalCriteria.UserApprovalSettings.UserRoyalties.Percentage = zeroBalanceUint
					}
				}

				if approvalCriteria.MaxNumTransfers == nil {
					approvalCriteria.MaxNumTransfers = &MaxNumTransfers{}
				}

				if approvalCriteria.MaxNumTransfers.OverallMaxNumTransfers.IsNil() {
					approvalCriteria.MaxNumTransfers.OverallMaxNumTransfers = zeroBalanceUint
				}

				if approvalCriteria.MaxNumTransfers.PerToAddressMaxNumTransfers.IsNil() {
					approvalCriteria.MaxNumTransfers.PerToAddressMaxNumTransfers = zeroBalanceUint
				}

				if approvalCriteria.MaxNumTransfers.PerFromAddressMaxNumTransfers.IsNil() {
					approvalCriteria.MaxNumTransfers.PerFromAddressMaxNumTransfers = zeroBalanceUint
				}

				if approvalCriteria.MaxNumTransfers.PerInitiatedByAddressMaxNumTransfers.IsNil() {
					approvalCriteria.MaxNumTransfers.PerInitiatedByAddressMaxNumTransfers = zeroBalanceUint
				}

				if approvalCriteria.MaxNumTransfers.ResetTimeIntervals == nil {
					approvalCriteria.MaxNumTransfers.ResetTimeIntervals = &ResetTimeIntervals{}
				}

				if approvalCriteria.MaxNumTransfers.ResetTimeIntervals.StartTime.IsNil() {
					approvalCriteria.MaxNumTransfers.ResetTimeIntervals.StartTime = zeroBalanceUint
				}

				if approvalCriteria.MaxNumTransfers.ResetTimeIntervals.IntervalLength.IsNil() {
					approvalCriteria.MaxNumTransfers.ResetTimeIntervals.IntervalLength = zeroBalanceUint
				}
			}

			if settings := approvalCriteria.UserApprovalSettings; settings != nil {
				for _, denom := range settings.AllowedDenoms {
					if err := sdk.ValidateDenom(denom); err != nil {
						return sdkerrors.Wrapf(ErrInvalidRequest, "invalid allowedDenom in userApprovalSettings: %s", err)
					}
				}
				if royalties := settings.UserRoyalties; royalties != nil && !royalties.Percentage.IsNil() {
					if royalties.Percentage.GT(maxRoyaltyPercentageUint) {
						return sdkerrors.Wrapf(ErrInvalidRequest, "userRoyalties percentage cannot exceed 10000 (100%%), got %s", royalties.Percentage.String())
					}
					if !isUintZero(royalties.Percentage) {
						if err := ValidateAddress(royalties.PayoutAddress, false); err != nil {
							return sdkerrors.Wrapf(ErrInvalidAddress, "invalid userRoyalties payoutAddress: %s", err)
						}
					}
				}
			}

			// Validate MaxNumTransfers: if amountTrackerId is empty/nil but other fields are set, throw error
			if approvalCriteria.MaxNumTransfers != nil {
				if err := ValidateResetTimeIntervals(approvalCriteria.MaxNumTransfers.ResetTimeIntervals); err != nil {
					return sdkerrors.Wrapf(err, "invalid maxNumTransfers resetTimeIntervals")
				}

				hasNonNilFields := (!approvalCriteria.MaxNumTransfers.OverallMaxNumTransfers.IsNil() && !isUintZero(approvalCriteria.MaxNumTransfers.OverallMaxNumTransfers)) ||
					(!approvalCriteria.MaxNumTransfers.PerToAddressMaxNumTransfers.IsNil() && !isUintZero(approvalCriteria.MaxNumTransfers.PerToAddressMaxNumTransfers)) ||
					(!approvalCriteria.MaxNumTransfers.PerFromAddressMaxNumTransfers.IsNil() && !isUintZero(approvalCriteria.MaxNumTransfers.PerFromAddressMaxNumTransfers)) ||
					(!approvalCriteria.MaxNumTransfers.PerInitiatedByAddressMaxNumTransfers.IsNil() && !isUintZero(approvalCriteria.MaxNumTransfers.PerInitiatedByAddressMaxNumTransfers)) ||
					(approvalCriteria.MaxNumTransfers.ResetTimeIntervals != nil && !IsResetTimeIntervalBasicallyNil(approvalCriteria.MaxNumTransfers.ResetTimeIntervals))

				if hasNonNilFields && approvalCriteria.MaxNumTransfers.AmountTrackerId == "" {
					return sdkerrors.Wrapf(ErrInvalidRequest, "maxNumTransfers has non-nil fields set but amountTrackerId is empty or nil")
				}
				if approvalCriteria.MaxNumTransfers.AmountTrackerId != "" {
					if err := ValidateApprovalId(approvalCriteria.MaxNumTransfers.AmountTrackerId); err != nil {
						return sdkerrors.Wrapf(ErrInvalidRequest, "invalid amountTrackerId in maxNumTransfers: %s", err)
					}
				}
			}

			if approvalCriteria.PredeterminedBalances != nil {
				if approvalCriteria.PredeterminedBalances.OrderCalculationMethod == nil {
					return sdkerrors.Wrapf(ErrInvalidRequest, "predetermined balances require an order calculation method")
				}

				isBasicallyNil := PredeterminedBalancesIsBasicallyNil(approvalCriteria.PredeterminedBalances)
				manualBalancesIsBasicallyNil := IsManualBalancesBasicallyNil(approvalCriteria.PredeterminedBalances.ManualBalances)
				sequentialTransferIsBasicallyNil := IsSequentialTransferBasicallyNil(approvalCriteria.PredeterminedBalances.IncrementedBalances)
				if !isBasicallyNil {
					orderType := approvalCriteria.PredeterminedBalances.OrderCalculationMethod
					if orderType == nil {
						return sdkerrors.Wrapf(ErrInvalidRequest, "order type is nil")
					}

					var enabledOptions []string
					if orderType.UseMerkleChallengeLeafIndex {
						enabledOptions = append(enabledOptions, "useMerkleChallengeLeafIndex")
					}
					if orderType.UseOverallNumTransfers {
						enabledOptions = append(enabledOptions, "useOverallNumTransfers")
					}
					if orderType.UsePerToAddressNumTransfers {
						enabledOptions = append(enabledOptions, "usePerToAddressNumTransfers")
					}
					if orderType.UsePerFromAddressNumTransfers {
						enabledOptions = append(enabledOptions, "usePerFromAddressNumTransfers")
					}
					if orderType.UsePerInitiatedByAddressNumTransfers {
						enabledOptions = append(enabledOptions, "usePerInitiatedByAddressNumTransfers")
					}

					if len(enabledOptions) != 1 {
						var statusMsg string
						if len(enabledOptions) == 0 {
							statusMsg = "none enabled"
						} else {
							statusMsg = fmt.Sprintf("enabled: %s", strings.Join(enabledOptions, ", "))
						}
						return sdkerrors.Wrapf(ErrInvalidRequest, "when using predetermined balances, exactly one order calculation can be set to true (%s)", statusMsg)
					}

					var err error
					if manualBalancesIsBasicallyNil && !sequentialTransferIsBasicallyNil {
						sequentialTransfer := approvalCriteria.PredeterminedBalances.IncrementedBalances
						sequentialTransfer.StartBalances, err = ValidateBalances(ctx, sequentialTransfer.StartBalances, canChangeValues)
						if err != nil {
							return err
						}

						if sequentialTransfer.IncrementTokenIdsBy.IsNil() {
							return sdkerrors.Wrapf(ErrUintUnititialized, "increment ids by is uninitialized")
						}

						if sequentialTransfer.IncrementOwnershipTimesBy.IsNil() {
							return sdkerrors.Wrapf(ErrUintUnititialized, "increment ownership times by is uninitialized")
						}

						if sequentialTransfer.DurationFromTimestamp.IsNil() {
							return sdkerrors.Wrapf(ErrUintUnititialized, "approval duration from now is uninitialized")
						}

						hasRecurring := false
						if sequentialTransfer.RecurringOwnershipTimes != nil {
							rot := sequentialTransfer.RecurringOwnershipTimes
							if rot.IntervalLength.IsNil() {
								return sdkerrors.Wrapf(ErrUintUnititialized, "interval length is uninitialized")
							}

							if rot.StartTime.IsNil() {
								return sdkerrors.Wrapf(ErrUintUnititialized, "start time is uninitialized")
							}

							if rot.ChargePeriodLength.IsNil() {
								return sdkerrors.Wrapf(ErrUintUnititialized, "grace period length is uninitialized")
							}

							hasRecurring = !isUintZero(rot.StartTime) || !isUintZero(rot.IntervalLength) || !isUintZero(rot.ChargePeriodLength)
							if hasRecurring {
								if isUintZero(rot.StartTime) {
									return sdkerrors.Wrapf(ErrInvalidRequest, "start time must be positive when recurring ownership times is set")
								}

								if isUintZero(rot.IntervalLength) {
									return sdkerrors.Wrapf(ErrInvalidRequest, "interval length cannot be zero when recurring ownership times is set")
								}

								if isUintZero(rot.ChargePeriodLength) {
									return sdkerrors.Wrapf(ErrInvalidRequest, "grace period length cannot be zero when recurring ownership times is set")
								}
							}

							// grace period cannot be longer than the interval length
							if rot.ChargePeriodLength.GT(rot.IntervalLength) {
								return sdkerrors.Wrapf(ErrInvalidRequest, "grace period length cannot be longer than or equal to the interval length")
							}
						}

						// Cant use both increment ownership times by and approval duration from now
						isApprovalDurationZero := sequentialTransfer.DurationFromTimestamp.IsNil() || isUintZero(sequentialTransfer.DurationFromTimestamp)
						isIncrementOwnershipTimesByZero := sequentialTransfer.IncrementOwnershipTimesBy.IsNil() || isUintZero(sequentialTransfer.IncrementOwnershipTimesBy)

						count := 0
						if !isApprovalDurationZero {
							count++
						}
						if !isIncrementOwnershipTimesByZero {
							count++
						}
						if hasRecurring {
							count++
						}

						if count > 1 {
							return sdkerrors.Wrapf(ErrInvalidRequest, "only one of increment ownership times by, approval duration from now, or recurring ownership times can be set")
						}

						tokenIdOverrideCount := 0
						if !sequentialTransfer.IncrementTokenIdsBy.IsNil() && !isUintZero(sequentialTransfer.IncrementTokenIdsBy) {
							tokenIdOverrideCount++
						}

						if sequentialTransfer.AllowOverrideWithAnyValidToken {
							tokenIdOverrideCount++
						}

						if tokenIdOverrideCount > 1 {
							return sdkerrors.Wrapf(ErrInvalidRequest, "only one of increment token ids by, or allow override with any valid ID can be set")
						}

						// When amount scaling is enabled, startBalances is a static 1x base.
						// All other fields must be zero/false/nil.
						if sequentialTransfer.AllowAmountScaling {
							if !isUintZero(sequentialTransfer.IncrementTokenIdsBy) {
								return sdkerrors.Wrapf(ErrInvalidRequest, "allowAmountScaling requires incrementTokenIdsBy == 0")
							}
							if !isUintZero(sequentialTransfer.IncrementOwnershipTimesBy) {
								return sdkerrors.Wrapf(ErrInvalidRequest, "allowAmountScaling requires incrementOwnershipTimesBy == 0")
							}
							if !isUintZero(sequentialTransfer.DurationFromTimestamp) {
								return sdkerrors.Wrapf(ErrInvalidRequest, "allowAmountScaling requires durationFromTimestamp == 0")
							}
							if sequentialTransfer.AllowOverrideTimestamp {
								return sdkerrors.Wrapf(ErrInvalidRequest, "allowAmountScaling requires allowOverrideTimestamp == false")
							}
							if sequentialTransfer.AllowOverrideWithAnyValidToken {
								return sdkerrors.Wrapf(ErrInvalidRequest, "allowAmountScaling requires allowOverrideWithAnyValidToken == false")
							}
							if hasRecurring {
								return sdkerrors.Wrapf(ErrInvalidRequest, "allowAmountScaling requires recurringOwnershipTimes to be nil/zero")
							}
							if len(sequentialTransfer.StartBalances) == 0 {
								return sdkerrors.Wrapf(ErrInvalidRequest, "allowAmountScaling requires non-empty startBalances")
							}
							for _, bal := range sequentialTransfer.StartBalances {
								if isUintZero(bal.Amount) {
									return sdkerrors.Wrapf(ErrInvalidRequest, "allowAmountScaling requires all startBalances amounts > 0")
								}
							}
							if sequentialTransfer.MaxScalingMultiplier.IsNil() || isUintZero(sequentialTransfer.MaxScalingMultiplier) {
								return sdkerrors.Wrapf(ErrInvalidRequest, "allowAmountScaling requires maxScalingMultiplier > 0")
							}
						}
					} else if !manualBalancesIsBasicallyNil && sequentialTransferIsBasicallyNil {
						for idx, manualTransfer := range approvalCriteria.PredeterminedBalances.ManualBalances {
							if manualTransfer == nil {
								return sdkerrors.Wrapf(ErrInvalidRequest, "manual balance entry at index %d is nil", idx)
							}
							manualTransfer.Balances, err = ValidateBalances(ctx, manualTransfer.Balances, canChangeValues)
							if err != nil {
								return err
							}
						}
					} else {
						return sdkerrors.Wrapf(ErrInvalidRequest, "manual transfers and sequential transfers cannot be both nil or both defined")
					}
				}
			} else {
				approvalCriteria.PredeterminedBalances = nil
			}

			// Validate AltTimeChecks
			if approvalCriteria.AltTimeChecks != nil {
				if canChangeValues && approvalCriteria.AltTimeChecks.TimezoneOffsetMinutes.IsNil() {
					approvalCriteria.AltTimeChecks.TimezoneOffsetMinutes = zeroBalanceUint
				}
				if err := ValidateAltTimeChecks(approvalCriteria.AltTimeChecks); err != nil {
					return sdkerrors.Wrapf(err, "invalid alt time checks")
				}
			}
		} else {
			approvalCriteria = &ApprovalCriteria{}
		}
	}

	return nil
}

// validateCollectionApprovalsInvariantsOnly checks collection-level invariants on
// approvals assuming ValidateCollectionApprovals has already succeeded.
func validateCollectionApprovalsInvariantsOnly(collectionApprovals []*CollectionApproval, collection *TokenCollection) error {
	// Check invariants if collection is provided
	if collection != nil && collection.Invariants != nil {
		if collection.Invariants.NoCustomOwnershipTimes {
			for _, collectionApproval := range collectionApprovals {
				if err := ValidateNoCustomOwnershipTimesInvariant(collectionApproval.OwnershipTimes, true); err != nil {
					return err
				}
				if collectionApproval.ApprovalCriteria != nil {
					if err := ValidatePredeterminedBalancesWithNoCustomOwnershipTimes(collectionApproval.ApprovalCriteria.PredeterminedBalances, true); err != nil {
						return err
					}
				}
			}
		}

		// If cosmosCoinBackedPath is set, reject any approval whose FromListId statically includes Mint.
		// Custom stored address list IDs are resolved and checked by the keeper's ValidateCollectionApprovalsWithInvariants.
		if collection.Invariants.CosmosCoinBackedPath != nil {
			for _, collectionApproval := range collectionApprovals {
				if includesMint, known := StaticListIdIncludesMint(collectionApproval.FromListId); known && includesMint {
					return sdkerrors.Wrapf(ErrInvalidRequest, "collection approval %s FromListId %q cannot include Mint address when cosmosCoinBackedPath is set", collectionApproval.ApprovalId, collectionApproval.FromListId)
				}
			}
		}
	}

	return nil
}

// ValidateCollectionApprovalsWithInvariants validates collection approvals and checks invariants
func ValidateCollectionApprovalsWithInvariants(ctx sdk.Context, collectionApprovals []*CollectionApproval, canChangeValues bool, collection *TokenCollection) error {
	// First validate the basic collection approvals
	if err := ValidateCollectionApprovals(ctx, collectionApprovals, canChangeValues); err != nil {
		return err
	}

	return validateCollectionApprovalsInvariantsOnly(collectionApprovals, collection)
}

func IsManualBalancesBasicallyNil(manualBalances []*ManualBalances) bool {
	return len(manualBalances) == 0
}

func IsOrderCalculationMethodBasicallyNil(orderCalculationMethod *PredeterminedOrderCalculationMethod) bool {
	return orderCalculationMethod == nil || (!orderCalculationMethod.UseMerkleChallengeLeafIndex &&
		!orderCalculationMethod.UseOverallNumTransfers &&
		!orderCalculationMethod.UsePerToAddressNumTransfers &&
		!orderCalculationMethod.UsePerFromAddressNumTransfers &&
		!orderCalculationMethod.UsePerInitiatedByAddressNumTransfers)
}

func IsSequentialTransferBasicallyNil(incrementedBalances *IncrementedBalances) bool {
	return incrementedBalances == nil || (len(incrementedBalances.StartBalances) == 0 &&
		(!incrementedBalances.AllowOverrideWithAnyValidToken) &&
		(!incrementedBalances.AllowOverrideTimestamp) &&
		(!incrementedBalances.AllowAmountScaling) &&
		(incrementedBalances.IncrementTokenIdsBy.IsNil() ||
			isUintZero(incrementedBalances.IncrementTokenIdsBy)) &&
		(incrementedBalances.IncrementOwnershipTimesBy.IsNil() ||
			isUintZero(incrementedBalances.IncrementOwnershipTimesBy)) &&
		(incrementedBalances.DurationFromTimestamp.IsNil() ||
			isUintZero(incrementedBalances.DurationFromTimestamp)) && (incrementedBalances.RecurringOwnershipTimes == nil ||
		(incrementedBalances.RecurringOwnershipTimes.StartTime.IsNil() ||
			isUintZero(incrementedBalances.RecurringOwnershipTimes.StartTime)) &&
			(incrementedBalances.RecurringOwnershipTimes.IntervalLength.IsNil() ||
				isUintZero(incrementedBalances.RecurringOwnershipTimes.IntervalLength))))
}

func PredeterminedBalancesIsBasicallyNil(predeterminedBalances *PredeterminedBalances) bool {
	orderCalculationMethodIsBasicallyNil := IsOrderCalculationMethodBasicallyNil(predeterminedBalances.OrderCalculationMethod)
	sequentialTransferIsBasicallyNil := IsSequentialTransferBasicallyNil(predeterminedBalances.IncrementedBalances)
	manualBalancesIsBasicallyNil := IsManualBalancesBasicallyNil(predeterminedBalances.ManualBalances)

	isBasicallyNil := orderCalculationMethodIsBasicallyNil && sequentialTransferIsBasicallyNil && manualBalancesIsBasicallyNil

	return isBasicallyNil
}

func ValidateMerkleChallenges(challenges []*MerkleChallenge, usingLeafIndexForTransferOrder bool, challengeTrackerIdForTransferOrder string) error {
	n := len(challenges)
	if n > MaxMerkleChallenges {
		return sdkerrors.Wrapf(ErrInvalidRequest, "too many merkle challenges (max %d, got %d)", MaxMerkleChallenges, n)
	}

	var hasDupAfter []bool
	if n > 8 {
		hasDupAfter = make([]bool, n)
		seen := make(map[string]struct{}, n)
		for k := n - 1; k >= 0; k-- {
			if challenges[k] == nil {
				continue
			}
			id := challenges[k].ChallengeTrackerId
			if _, exists := seen[id]; exists {
				hasDupAfter[k] = true
			}
			seen[id] = struct{}{}
		}
	}

	for i, challenge := range challenges {
		if challenge == nil {
			return sdkerrors.Wrapf(ErrInvalidRequest, "merkle challenge at index %d is nil", i)
		}
		if challenge.Root == "" {
			return sdkerrors.Wrapf(ErrInvalidRequest, "merkle challenge at index %d has empty root", i)
		}

		if challenge.ExpectedProofLength.IsNil() {
			return sdkerrors.Wrapf(ErrUintUnititialized, "expected proof length is uninitialized")
		}

		if challenge.MaxUsesPerLeaf.IsNil() {
			return sdkerrors.Wrapf(ErrUintUnititialized, "max uses per leaf is uninitialized")
		}

		if challenge.ChallengeTrackerId != "" {
			if err := ValidateApprovalId(challenge.ChallengeTrackerId); err != nil {
				return sdkerrors.Wrapf(ErrInvalidRequest, "invalid challengeTrackerId: %s", err)
			}
		}

		switch challenge.LeafSignerAlgorithm {
		case SignatureAlgorithm_SIGNATURE_ALGORITHM_UNSPECIFIED:
			if challenge.LeafSigner != "" {
				if err := ValidateStrictETHAddress(challenge.LeafSigner); err != nil {
					return sdkerrors.Wrapf(err, "merkle challenge at index %d has invalid leafSigner", i)
				}
			}
		case SignatureAlgorithm_SIGNATURE_ALGORITHM_ETH_SECP256K1:
			if challenge.LeafSigner == "" {
				return sdkerrors.Wrapf(ErrInvalidRequest, "merkle challenge at index %d has empty leafSigner with leafSignerAlgorithm %s", i, challenge.LeafSignerAlgorithm.String())
			}
			if err := ValidateStrictETHAddress(challenge.LeafSigner); err != nil {
				return sdkerrors.Wrapf(err, "merkle challenge at index %d has invalid leafSigner", i)
			}
		case SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65:
			if challenge.LeafSigner == "" {
				return sdkerrors.Wrapf(ErrInvalidRequest, "merkle challenge at index %d has empty leafSigner with leafSignerAlgorithm %s", i, challenge.LeafSignerAlgorithm.String())
			}
			if _, err := ValidateMLDSA65PublicKeyHex(challenge.LeafSigner); err != nil {
				return sdkerrors.Wrapf(err, "merkle challenge at index %d has invalid ML-DSA-65 leafSigner", i)
			}
		default:
			return sdkerrors.Wrapf(ErrInvalidRequest, "merkle challenge at index %d has unknown leafSignerAlgorithm: %d", i, challenge.LeafSignerAlgorithm)
		}

		maxOneUsePerLeaf := uintEquals(challenge.MaxUsesPerLeaf, 1)

		if !maxOneUsePerLeaf && usingLeafIndexForTransferOrder && challenge.ChallengeTrackerId == challengeTrackerIdForTransferOrder {
			return ErrPrimaryChallengeMustBeOneUsePerLeaf
		}

		// For non-whitelist trees, we can only use max one use per leaf (bc as soon as we use a leaf, the merkle path is public so anyone can use it)
		if !maxOneUsePerLeaf && !challenge.UseCreatorAddressAsLeaf {
			return ErrCanOnlyUseMaxOneUsePerLeafWithWhitelistTree
		}

		if hasDupAfter != nil {
			if hasDupAfter[i] {
				return sdkerrors.Wrapf(ErrInvalidRequest, "duplicate challenge ids")
			}
		} else {
			for j := i + 1; j < n; j++ {
				if challenges[j] == nil {
					continue
				}
				if challenge.ChallengeTrackerId == challenges[j].ChallengeTrackerId {
					return sdkerrors.Wrapf(ErrInvalidRequest, "duplicate challenge ids")
				}
			}
		}
	}

	return nil
}

func ValidateBalances(ctx sdk.Context, balances []*Balance, canChangeValues bool) ([]*Balance, error) {
	var err error
	for _, balance := range balances {
		if balance == nil {
			return balances, sdkerrors.Wrapf(ErrInvalidLengthBalances, "balances is nil")
		}

		if balance.Amount.IsNil() || isUintZero(balance.Amount) {
			return balances, sdkerrors.Wrapf(ErrAmountEqualsZero, "amount is uninitialized")
		}

		err = ValidateRangesAreValid(balance.TokenIds, false, true)
		if err != nil {
			return balances, sdkerrors.Wrapf(err, "invalid balance token ids")
		}

		err = ValidateRangesAreValid(balance.OwnershipTimes, false, true)
		if err != nil {
			return balances, sdkerrors.Wrapf(err, "invalid balance times")
		}
	}

	balances, err = HandleDuplicateTokenIds(ctx, balances, canChangeValues)
	if err != nil {
		return balances, err
	}

	return balances, nil
}

func ValidateMaxSupplyWithBacking(maxSupply Uint, hasBacking bool) error {
	if hasBacking && !maxSupply.IsNil() && !isUintZero(maxSupply) {
		return sdkerrors.Wrap(ErrInvalidRequest, "maxSupplyPerId cannot be used with cosmosCoinBackedPath")
	}
	return nil
}

// ValidateTransferInvariantsOnly checks collection-level transfer invariants assuming
// ValidateTransfer has already succeeded on transfer.
func ValidateTransferInvariantsOnly(transfer *Transfer, collection *TokenCollection) error {
	// Check invariants if collection is provided
	if collection != nil && collection.Invariants != nil {
		if collection.Invariants.NoCustomOwnershipTimes {
			for _, balance := range transfer.Balances {
				if err := ValidateNoCustomOwnershipTimesInvariant(balance.OwnershipTimes, true); err != nil {
					return err
				}
			}
		}

		// If cosmosCoinBackedPath is set, transfers from Mint address are not allowed.
		//
		// SECURITY: this check is load-bearing for cross-collection drain safety, not just
		// a UX/accounting rule. The backed-path escrow address is derived from (denom, prefix)
		// only, so two collections declaring the same SideA.Denom share one on-chain address
		// that may hold real bank coins deposited by a victim collection's users. Blocking
		// from=Mint here means an attacker cannot conjure collection tokens out of thin air
		// to feed into the backing direction -- they can only obtain tokens via the legitimate
		// unbacking flow, which requires depositing the real bank coin first. Combined with
		// evenly-divisible symmetric conversion, this makes the shared-escrow drain net-zero.
		// See HandleSpecialAddressBacking in keeper/transfer_wrap.go for the full argument.
		// Do NOT relax this check without also scoping the backed-path address derivation
		// by collection ID, or the drain becomes live.
		if collection.Invariants.CosmosCoinBackedPath != nil {
			if IsMintAddress(transfer.From) {
				return sdkerrors.Wrapf(ErrInvalidRequest, "transfers from Mint address are not allowed when cosmosCoinBackedPath is set")
			}
		}
	}

	return nil
}

// ValidateTransferWithInvariants validates a transfer and checks invariants
func ValidateTransferWithInvariants(ctx sdk.Context, transfer *Transfer, canChangeValues bool, collection *TokenCollection) error {
	// First validate the basic transfer
	if err := ValidateTransfer(ctx, transfer, canChangeValues); err != nil {
		return err
	}

	return ValidateTransferInvariantsOnly(transfer, collection)
}

func ValidateTransfer(ctx sdk.Context, transfer *Transfer, canChangeValues bool) error {
	if transfer == nil {
		return sdkerrors.Wrapf(ErrInvalidTransfers, "transfer cannot be nil")
	}

	if err := ValidateETHSignatureProofs(transfer.EthSignatureProofs); err != nil {
		return err
	}

	if err := ValidateMerkleProofs(transfer.MerkleProofs); err != nil {
		return err
	}
	var err error

	transfer.Balances, err = ValidateBalances(ctx, transfer.Balances, canChangeValues)
	if err != nil {
		return err
	}

	hasPrecalc := transfer.PrecalculateBalancesFromApproval != nil && transfer.PrecalculateBalancesFromApproval.ApprovalId != ""
	if !hasPrecalc && len(transfer.Balances) == 0 {
		return sdkerrors.Wrapf(ErrInvalidTransfers, "transfer balances cannot be empty unless precalculateBalancesFromApproval is set")
	}

	if len(transfer.ToAddresses) == 0 {
		return sdkerrors.Wrapf(ErrInvalidTransfers, "transfer must have at least one recipient address")
	}

	err = ValidateNoStringElementIsX(transfer.ToAddresses, transfer.From)
	if err != nil {
		return sdkerrors.Wrapf(ErrSenderAndReceiverSame, "sender address '%s' cannot equal any receiver address", transfer.From)
	}

	err = ValidateAddress(transfer.From, true)
	if err != nil {
		return sdkerrors.Wrapf(ErrInvalidAddress, "invalid from address (%s)", err)
	}

	if dupValue, firstIdx, secondIdx := findDuplicateInStringArray(transfer.ToAddresses); firstIdx >= 0 {
		return sdkerrors.Wrapf(ErrDuplicateAddresses, "duplicate address '%s' found in ToAddresses at indices %d and %d", dupValue, firstIdx, secondIdx)
	}

	for _, address := range transfer.ToAddresses {
		err = ValidateAddress(address, false)
		if err != nil {
			return sdkerrors.Wrapf(ErrInvalidAddress, "invalid to address (%s)", err)
		}
	}

	if len(transfer.PrioritizedApprovals) > 0 {
		for i, prioritizedApproval := range transfer.PrioritizedApprovals {
			if prioritizedApproval == nil {
				return sdkerrors.Wrapf(ErrInvalidRequest, "prioritized approval at index %d cannot be nil", i)
			}
			if prioritizedApproval.Version.IsNil() {
				return sdkerrors.Wrapf(ErrUintUnititialized, "version is uninitialized")
			}
		}
	}

	if transfer.PrecalculateBalancesFromApproval != nil {
		precalcDetails := transfer.PrecalculateBalancesFromApproval
		if precalcDetails.ApprovalLevel == "" && precalcDetails.ApproverAddress == "" && precalcDetails.ApprovalId == "" {
			// basically nil
		} else {
			if precalcDetails.ApprovalLevel != "collection" && precalcDetails.ApprovalLevel != "incoming" && precalcDetails.ApprovalLevel != "outgoing" {
				return sdkerrors.Wrapf(ErrInvalidRequest, "approval level must be collection, incoming, or outgoing")
			}

			if precalcDetails.ApproverAddress != "" {
				if err := ValidateAddress(precalcDetails.ApproverAddress, false); err != nil {
					return sdkerrors.Wrapf(ErrInvalidAddress, "invalid approval id address (%s)", err)
				}
			}

			if precalcDetails.Version.IsNil() {
				return sdkerrors.Wrapf(ErrUintUnititialized, "version is uninitialized")
			}

			if opts := precalcDetails.PrecalculationOptions; opts != nil {
				if !opts.OverrideTimestamp.IsNil() && opts.OverrideTimestamp.GT(sdkmath.NewUint(MaxUint64Value)) {
					return sdkerrors.Wrapf(ErrOverflow, "override timestamp exceeds maximum uint64 value")
				}
				if len(opts.TokenIdsOverride) > 0 {
					if err := ValidateRangesAreValid(opts.TokenIdsOverride, false, false); err != nil {
						return sdkerrors.Wrapf(err, "invalid token IDs override")
					}
				}
			}
		}
	}

	if canChangeValues {
		if transfer.PrecalculateBalancesFromApproval != nil && transfer.PrecalculateBalancesFromApproval.PrecalculationOptions == nil {
			transfer.PrecalculateBalancesFromApproval.PrecalculationOptions = &PrecalculationOptions{
				OverrideTimestamp: sdkmath.NewUint(0),
				TokenIdsOverride:  nil,
			}
		}
	}

	return nil
}

type rangeAVLNode struct {
	start  sdkmath.Uint
	end    sdkmath.Uint
	left   *rangeAVLNode
	right  *rangeAVLNode
	height int
}

func rangeAVLHeight(n *rangeAVLNode) int {
	if n == nil {
		return 0
	}
	return n.height
}

func rangeAVLUpdateHeight(n *rangeAVLNode) {
	lh := rangeAVLHeight(n.left)
	rh := rangeAVLHeight(n.right)
	if lh > rh {
		n.height = lh + 1
	} else {
		n.height = rh + 1
	}
}

func rangeAVLRotateRight(y *rangeAVLNode) *rangeAVLNode {
	x := y.left
	t2 := x.right
	x.right = y
	y.left = t2
	rangeAVLUpdateHeight(y)
	rangeAVLUpdateHeight(x)
	return x
}

func rangeAVLRotateLeft(x *rangeAVLNode) *rangeAVLNode {
	y := x.right
	t2 := y.left
	y.left = x
	x.right = t2
	rangeAVLUpdateHeight(x)
	rangeAVLUpdateHeight(y)
	return y
}

func rangeAVLInsert(n *rangeAVLNode, start, end sdkmath.Uint) *rangeAVLNode {
	if n == nil {
		return &rangeAVLNode{start: start, end: end, height: 1}
	}
	if start.LT(n.start) {
		n.left = rangeAVLInsert(n.left, start, end)
	} else {
		n.right = rangeAVLInsert(n.right, start, end)
	}
	rangeAVLUpdateHeight(n)
	balance := rangeAVLHeight(n.left) - rangeAVLHeight(n.right)
	if balance > 1 {
		if start.GT(n.left.start) {
			n.left = rangeAVLRotateLeft(n.left)
		}
		return rangeAVLRotateRight(n)
	}
	if balance < -1 {
		if start.LT(n.right.start) {
			n.right = rangeAVLRotateRight(n.right)
		}
		return rangeAVLRotateLeft(n)
	}
	return n
}

func rangeAVLBuildFromSorted(spans []uintSpan) *rangeAVLNode {
	if len(spans) == 0 {
		return nil
	}
	mid := len(spans) / 2
	node := &rangeAVLNode{
		start: spans[mid].start,
		end:   spans[mid].end,
		left:  rangeAVLBuildFromSorted(spans[:mid]),
		right: rangeAVLBuildFromSorted(spans[mid+1:]),
	}
	rangeAVLUpdateHeight(node)
	return node
}

func rangeAVLOverlaps(n *rangeAVLNode, start, end sdkmath.Uint) bool {
	for n != nil {
		if end.LT(n.start) {
			n = n.left
		} else if start.GT(n.end) {
			n = n.right
		} else {
			return true
		}
	}
	return false
}

// disjointRangeTracker tracks previously seen disjoint valid UintRanges with an O(1)
// fast path for ascending ranges and an O(log M) deterministic AVL tree fallback for
// arbitrarily ordered ranges.
type disjointRangeTracker struct {
	sorted []uintSpan
	hasMax bool
	maxEnd sdkmath.Uint
	root   *rangeAVLNode
}

func (t *disjointRangeTracker) overlapsAny(ranges []*UintRange) bool {
	if len(ranges) == 0 || (!t.hasMax && t.root == nil) {
		return false
	}
	if t.root == nil {
		for _, r := range ranges {
			if r.Start.GT(t.maxEnd) {
				continue
			}
			idx := sort.Search(len(t.sorted), func(i int) bool {
				return t.sorted[i].end.GTE(r.Start)
			})
			if idx < len(t.sorted) && t.sorted[idx].start.LTE(r.End) {
				return true
			}
		}
		return false
	}
	for _, r := range ranges {
		if rangeAVLOverlaps(t.root, r.Start, r.End) {
			return true
		}
	}
	return false
}

func (t *disjointRangeTracker) addAll(ranges []*UintRange) {
	if len(ranges) == 0 {
		return
	}
	if t.root == nil {
		// Stay in zero-tree flat mode while ranges remain strictly ascending.
		ascending := !t.hasMax || ranges[0].Start.GT(t.maxEnd)
		if ascending {
			for i := 1; i < len(ranges); i++ {
				if !ranges[i].Start.GT(ranges[i-1].End) {
					ascending = false
					break
				}
			}
		}
		if ascending {
			for _, r := range ranges {
				t.sorted = append(t.sorted, uintSpan{start: r.Start, end: r.End})
			}
			t.maxEnd = ranges[len(ranges)-1].End
			t.hasMax = true
			return
		}
		// Promote accumulated sorted spans to a balanced AVL tree in O(M).
		t.root = rangeAVLBuildFromSorted(t.sorted)
		t.sorted = nil
	}
	for _, r := range ranges {
		t.root = rangeAVLInsert(t.root, r.Start, r.End)
	}
}

func ValidateTokenMetadata(tokenMetadata []*TokenMetadata, canChangeValues bool) error {
	if len(tokenMetadata) == 0 {
		return nil
	}

	var tracker disjointRangeTracker
	for _, tm := range tokenMetadata {
		if tm == nil {
			return sdkerrors.Wrapf(ErrInvalidRequest, "token metadata is nil")
		}
		// Validate well-formedness of the message entries
		if err := ValidateURI(tm.Uri); err != nil {
			return err
		}

		if err := ValidateRangesAreValid(tm.TokenIds, false, false); err != nil {
			return sdkerrors.Wrapf(ErrInvalidRequest, "invalid IDIds")
		}

		if tracker.overlapsAny(tm.TokenIds) {
			return sdkerrors.Wrapf(ErrRangesOverlap, "token metadata has duplicate token ids")
		}

		if canChangeValues {
			merged := SortUintRangesAndMergeAdjacentAndIntersecting(tm.TokenIds)
			tm.TokenIds = merged
			tracker.addAll(merged)
		} else {
			// Preserve exact legacy in-place sort side-effect on tm.TokenIds when unsorted.
			if len(tm.TokenIds) > 1 {
				sorted := true
				for i := 1; i < len(tm.TokenIds); i++ {
					prev, curr := tm.TokenIds[i-1], tm.TokenIds[i]
					if curr.Start.LT(prev.Start) || (curr.Start.Equal(prev.Start) && curr.End.LT(prev.End)) {
						sorted = false
						break
					}
				}
				if !sorted {
					sortUintRanges(tm.TokenIds)
				}
			}
			tracker.addAll(tm.TokenIds)
		}
	}

	return nil
}

// IsFullOwnershipTimesRange checks if the ownership times represent a full range from 1 to MaxUint64
func IsFullOwnershipTimesRange(ownershipTimes []*UintRange) bool {
	if len(ownershipTimes) != 1 {
		return false
	}

	range_ := ownershipTimes[0]
	return range_.Start.Equal(uintOne) && range_.End.Equal(uintMaxUint64)
}

// ValidateNoCustomOwnershipTimesInvariant validates that all ownership times are full ranges when the invariant is enabled
func ValidateNoCustomOwnershipTimesInvariant(ownershipTimes []*UintRange, invariantEnabled bool) error {
	if !invariantEnabled {
		return nil
	}

	if !IsFullOwnershipTimesRange(ownershipTimes) {
		return sdkerrors.Wrapf(ErrInvalidRequest, "noCustomOwnershipTimes invariant is enabled: ownership times must be full range [{ start: 1, end: 18446744073709551615 }]")
	}

	return nil
}

// ValidatePredeterminedBalancesWithNoCustomOwnershipTimes validates that predetermined
// balances cannot produce custom ownership times when the NoCustomOwnershipTimes invariant is enabled.
func ValidatePredeterminedBalancesWithNoCustomOwnershipTimes(pb *PredeterminedBalances, invariantEnabled bool) error {
	if !invariantEnabled || pb == nil {
		return nil
	}

	for _, mb := range pb.ManualBalances {
		if mb == nil {
			continue
		}
		for _, bal := range mb.Balances {
			if bal == nil {
				continue
			}
			if err := ValidateNoCustomOwnershipTimesInvariant(bal.OwnershipTimes, true); err != nil {
				return sdkerrors.Wrap(err, "manual balances ownership times violate noCustomOwnershipTimes invariant")
			}
		}
	}

	if inc := pb.IncrementedBalances; inc != nil {
		for _, bal := range inc.StartBalances {
			if bal == nil {
				continue
			}
			if err := ValidateNoCustomOwnershipTimesInvariant(bal.OwnershipTimes, true); err != nil {
				return sdkerrors.Wrap(err, "incremented startBalances ownership times violate noCustomOwnershipTimes invariant")
			}
		}
		if !inc.DurationFromTimestamp.IsNil() && !inc.DurationFromTimestamp.IsZero() {
			return sdkerrors.Wrapf(ErrInvalidRequest, "noCustomOwnershipTimes invariant is enabled: durationFromTimestamp must be 0")
		}
		if !inc.IncrementOwnershipTimesBy.IsNil() && !inc.IncrementOwnershipTimesBy.IsZero() {
			return sdkerrors.Wrapf(ErrInvalidRequest, "noCustomOwnershipTimes invariant is enabled: incrementOwnershipTimesBy must be 0")
		}
		if rot := inc.RecurringOwnershipTimes; rot != nil {
			if (!rot.StartTime.IsNil() && !rot.StartTime.IsZero()) ||
				(!rot.IntervalLength.IsNil() && !rot.IntervalLength.IsZero()) ||
				(!rot.ChargePeriodLength.IsNil() && !rot.ChargePeriodLength.IsZero()) {
				return sdkerrors.Wrapf(ErrInvalidRequest, "noCustomOwnershipTimes invariant is enabled: recurringOwnershipTimes cannot be configured")
			}
		}
	}

	return nil
}

// ValidateBasic validates a VotingChallenge
func (vc *VotingChallenge) ValidateBasic() error {
	if vc.ProposalId == "" {
		return sdkerrors.Wrapf(ErrInvalidRequest, "proposalId cannot be empty")
	}

	if vc.QuorumThreshold.IsNil() || vc.QuorumThreshold.GT(sdkmath.NewUint(100)) {
		return sdkerrors.Wrapf(ErrInvalidRequest, "quorumThreshold must be between 0 and 100")
	}

	if len(vc.Voters) == 0 {
		return sdkerrors.Wrapf(ErrInvalidRequest, "voters list cannot be empty")
	}

	// Check for duplicate voters
	var voterAddresses map[string]struct{}
	if len(vc.Voters) > 8 {
		voterAddresses = make(map[string]struct{}, len(vc.Voters))
	}
	for i, voter := range vc.Voters {
		if voter == nil {
			return sdkerrors.Wrapf(ErrInvalidRequest, "voter cannot be nil")
		}
		if err := voter.ValidateBasic(); err != nil {
			return err
		}
		if voterAddresses != nil {
			if _, dup := voterAddresses[voter.Address]; dup {
				return sdkerrors.Wrapf(ErrInvalidRequest, "duplicate voter address: %s", voter.Address)
			}
			voterAddresses[voter.Address] = struct{}{}
		} else {
			for j := 0; j < i; j++ {
				if vc.Voters[j].Address == voter.Address {
					return sdkerrors.Wrapf(ErrInvalidRequest, "duplicate voter address: %s", voter.Address)
				}
			}
		}
	}

	if vc.Uri != "" {
		if err := ValidateURI(vc.Uri); err != nil {
			return err
		}
	}

	return nil
}

// ValidateBasic validates a Voter
func (v *Voter) ValidateBasic() error {
	if v.Address == "" {
		return sdkerrors.Wrapf(ErrInvalidAddress, "voter address cannot be empty")
	}

	if err := ValidateAddress(v.Address, false); err != nil {
		return sdkerrors.Wrapf(ErrInvalidAddress, "invalid voter address (%s)", err)
	}

	if v.Weight.IsNil() || v.Weight.IsZero() {
		return sdkerrors.Wrapf(ErrInvalidRequest, "voter weight cannot be zero")
	}

	return nil
}

// ValidateBasic validates a VoteProof
func (vp *VoteProof) ValidateBasic() error {
	if vp.ProposalId == "" {
		return sdkerrors.Wrapf(ErrInvalidRequest, "proposalId cannot be empty")
	}

	if vp.Voter == "" {
		return sdkerrors.Wrapf(ErrInvalidAddress, "voter address cannot be empty")
	}

	if err := ValidateAddress(vp.Voter, false); err != nil {
		return sdkerrors.Wrapf(ErrInvalidAddress, "invalid voter address (%s)", err)
	}

	if vp.YesWeight.IsNil() || vp.YesWeight.GT(sdkmath.NewUint(100)) {
		return sdkerrors.Wrapf(ErrInvalidRequest, "yesWeight must be between 0 and 100")
	}

	if vp.TransferDigest != "" {
		if err := ValidateTransferDigest(vp.TransferDigest); err != nil {
			return sdkerrors.Wrapf(err, "invalid transferDigest")
		}
	}

	return nil
}

// ValidateEVMQueryChallenges validates a slice of EVMQueryChallenges.
// Used for both approval criteria and collection invariants (post-transfer).
// Format-only checks (address format, hex calldata/expectedResult, selector length) are done here.
// Context-dependent checks (e.g. that contract address has code) must be done in the keeper.
func ValidateEVMQueryChallenges(challenges []*EVMQueryChallenge) error {
	if len(challenges) > 10 {
		return sdkerrors.Wrapf(ErrInvalidRequest, "too many EVM query challenges (max 10, got %d)", len(challenges))
	}

	for i, challenge := range challenges {
		if challenge == nil {
			continue
		}

		if challenge.ContractAddress == "" {
			return sdkerrors.Wrapf(ErrInvalidRequest, "EVM query challenge %d: contract address required", i)
		}

		if err := ValidateEVMContractAddressFormat(challenge.ContractAddress); err != nil {
			return sdkerrors.Wrapf(err, "EVM query challenge %d: invalid contract address format", i)
		}

		if challenge.Calldata == "" {
			return sdkerrors.Wrapf(ErrInvalidRequest, "EVM query challenge %d: calldata required", i)
		}

		if err := ValidateEVMQueryCalldata(challenge.Calldata); err != nil {
			return sdkerrors.Wrapf(err, "EVM query challenge %d: invalid calldata", i)
		}

		if challenge.ExpectedResult != "" {
			if err := ValidateEVMQueryExpectedResult(challenge.ExpectedResult); err != nil {
				return sdkerrors.Wrapf(err, "EVM query challenge %d: invalid expected result", i)
			}
		}

		// Validate operator
		op := challenge.ComparisonOperator
		if op != "" && op != "eq" && op != "ne" && op != "gt" && op != "gte" && op != "lt" && op != "lte" {
			return sdkerrors.Wrapf(ErrInvalidRequest, "EVM query challenge %d: invalid comparison operator %s", i, op)
		}

		// Validate gas limit
		if !challenge.GasLimit.IsNil() && !challenge.GasLimit.IsZero() && challenge.GasLimit.GT(sdkmath.NewUint(500000)) {
			return sdkerrors.Wrapf(ErrInvalidRequest, "EVM query challenge %d: gas limit exceeds maximum (500000)", i)
		}
	}

	return nil
}

// ValidateETHSignatureChallenges validates a slice of ETHSignatureChallenges, dispatching
// signer format checks according to each challenge's SignatureAlgorithm.
func ValidateETHSignatureChallenges(challenges []*ETHSignatureChallenge) error {
	if len(challenges) > MaxETHSignatureChallenges {
		return sdkerrors.Wrapf(ErrInvalidRequest, "too many ETH signature challenges (max %d, got %d)", MaxETHSignatureChallenges, len(challenges))
	}
	seenTrackerIDs := make(map[string]struct{}, len(challenges))
	for j, ethChallenge := range challenges {
		if ethChallenge == nil {
			return sdkerrors.Wrapf(ErrInvalidRequest, "ETH signature challenge at index %d is nil", j)
		}
		switch ethChallenge.Algorithm {
		case SignatureAlgorithm_SIGNATURE_ALGORITHM_UNSPECIFIED, SignatureAlgorithm_SIGNATURE_ALGORITHM_ETH_SECP256K1:
			if err := ValidateStrictETHAddress(ethChallenge.Signer); err != nil {
				return sdkerrors.Wrapf(err, "ETH signature challenge at index %d has invalid signer", j)
			}
		case SignatureAlgorithm_SIGNATURE_ALGORITHM_ML_DSA_65:
			if _, err := ValidateMLDSA65PublicKeyHex(ethChallenge.Signer); err != nil {
				return sdkerrors.Wrapf(err, "ETH signature challenge at index %d has invalid ML-DSA-65 signer", j)
			}
		default:
			return sdkerrors.Wrapf(ErrInvalidRequest, "ETH signature challenge at index %d has unknown algorithm: %d", j, ethChallenge.Algorithm)
		}
		if ethChallenge.ChallengeTrackerId != "" {
			if err := ValidateApprovalId(ethChallenge.ChallengeTrackerId); err != nil {
				return sdkerrors.Wrapf(ErrInvalidRequest, "ETH signature challenge at index %d has invalid challengeTrackerId: %s", j, err)
			}
		}
		if _, dup := seenTrackerIDs[ethChallenge.ChallengeTrackerId]; dup {
			return sdkerrors.Wrapf(ErrInvalidRequest, "duplicate ETH signature challenge tracker id: %q", ethChallenge.ChallengeTrackerId)
		}
		seenTrackerIDs[ethChallenge.ChallengeTrackerId] = struct{}{}
	}
	return nil
}

// ValidateStrictETHAddress validates that address is strictly "0x" followed by 40 hex characters
// and is not the zero address (0x0000...0000).
func ValidateStrictETHAddress(address string) error {
	if len(address) != 42 || address[0] != '0' || address[1] != 'x' {
		return sdkerrors.Wrapf(ErrInvalidAddress, "ETH address must be 0x followed by 40 hex characters, got %q", address)
	}
	allZero := true
	for i := 2; i < 42; i++ {
		c := address[i]
		if !hexByteTable[c] {
			return sdkerrors.Wrapf(ErrInvalidAddress, "ETH address contains non-hex character: %q", address)
		}
		if c != '0' {
			allZero = false
		}
	}
	if allZero {
		return sdkerrors.Wrapf(ErrInvalidAddress, "ETH address cannot be the zero address")
	}
	return nil
}

// ValidateMLDSA65PublicKeyHex validates a hex-encoded FIPS 204 ML-DSA-65 public key
// (optional 0x/0X prefix), checking exact length (1952 bytes), valid hex encoding,
// and non-all-zero bytes. Every 1952-byte FIPS 204 packed public key is structurally
// valid, so lattice matrix unpacking is deferred to signature verification.
func ValidateMLDSA65PublicKeyHex(pubKeyHex string) ([]byte, error) {
	trimmed := pubKeyHex
	if strings.HasPrefix(trimmed, "0x") || strings.HasPrefix(trimmed, "0X") {
		trimmed = trimmed[2:]
	}
	if len(trimmed) != cmtmldsa65.PubKeySize*2 {
		return nil, sdkerrors.Wrapf(ErrInvalidAddress, "ML-DSA-65 public key must be %d hex-encoded bytes (%d hex chars), got %d hex chars", cmtmldsa65.PubKeySize, cmtmldsa65.PubKeySize*2, len(trimmed))
	}
	bz, err := hex.DecodeString(trimmed)
	if err != nil {
		return nil, sdkerrors.Wrapf(ErrInvalidAddress, "ML-DSA-65 public key contains invalid hex: %s", err)
	}
	if len(bz) != cmtmldsa65.PubKeySize {
		return nil, sdkerrors.Wrapf(ErrInvalidAddress, "ML-DSA-65 public key must be %d bytes, got %d", cmtmldsa65.PubKeySize, len(bz))
	}
	allZero := true
	for _, b := range bz {
		if b != 0 {
			allZero = false
			break
		}
	}
	if allZero {
		return nil, sdkerrors.Wrap(ErrInvalidAddress, "ML-DSA-65 public key cannot be all zeros")
	}
	return bz, nil
}

// HasMLDSA65SignatureHexLength reports in O(1) whether sigHex has the exact length
// of a hex-encoded FIPS 204 ML-DSA-65 signature (with optional 0x/0X prefix).
func HasMLDSA65SignatureHexLength(sigHex string) bool {
	trimmed := sigHex
	if strings.HasPrefix(trimmed, "0x") || strings.HasPrefix(trimmed, "0X") {
		trimmed = trimmed[2:]
	}
	return len(trimmed) == cmtmldsa65.SignatureSize*2
}

// DecodeMLDSA65SignatureHex decodes a hex-encoded FIPS 204 ML-DSA-65 signature
// (optional 0x/0X prefix) and verifies it is exactly 3309 bytes.
func DecodeMLDSA65SignatureHex(sigHex string) ([]byte, error) {
	trimmed := sigHex
	if strings.HasPrefix(trimmed, "0x") || strings.HasPrefix(trimmed, "0X") {
		trimmed = trimmed[2:]
	}
	if len(trimmed) != cmtmldsa65.SignatureSize*2 {
		return nil, sdkerrors.Wrapf(ErrInvalidRequest, "ML-DSA-65 signature must be %d hex-encoded bytes (%d hex chars), got %d hex chars", cmtmldsa65.SignatureSize, cmtmldsa65.SignatureSize*2, len(trimmed))
	}
	bz, err := hex.DecodeString(trimmed)
	if err != nil {
		return nil, sdkerrors.Wrapf(ErrInvalidRequest, "ML-DSA-65 signature contains invalid hex: %s", err)
	}
	if len(bz) != cmtmldsa65.SignatureSize {
		return nil, sdkerrors.Wrapf(ErrInvalidRequest, "ML-DSA-65 signature must be %d bytes, got %d", cmtmldsa65.SignatureSize, len(bz))
	}
	return bz, nil
}

// ValidateDefaultBalancesWithNoForcefulPostMintTransfers ensures DefaultBalances cannot be used
// to bypass the NoForcefulPostMintTransfers invariant by pre-installing approvals or freezing
// user approval/auto-approve update permissions (while preserving legitimate opt-out defaults
// such as autoApproveAllIncomingTransfers=true when users retain full permission to change it).
func ValidateDefaultBalancesWithNoForcefulPostMintTransfers(defaultBalances *UserBalanceStore, noForcefulPostMintTransfers bool) error {
	if !noForcefulPostMintTransfers || defaultBalances == nil {
		return nil
	}
	if len(defaultBalances.OutgoingApprovals) > 0 {
		return sdkerrors.Wrap(ErrInvalidRequest, "noForcefulPostMintTransfers invariant is enabled: defaultBalances.outgoingApprovals must be empty")
	}
	if len(defaultBalances.IncomingApprovals) > 0 {
		return sdkerrors.Wrap(ErrInvalidRequest, "noForcefulPostMintTransfers invariant is enabled: defaultBalances.incomingApprovals must be empty")
	}
	if defaultBalances.UserPermissions != nil {
		for _, perm := range defaultBalances.UserPermissions.CanUpdateOutgoingApprovals {
			if perm != nil && len(perm.PermanentlyForbiddenTimes) > 0 {
				return sdkerrors.Wrap(ErrInvalidRequest, "noForcefulPostMintTransfers invariant is enabled: defaultBalances.userPermissions.canUpdateOutgoingApprovals cannot have permanentlyForbiddenTimes")
			}
		}
		for _, perm := range defaultBalances.UserPermissions.CanUpdateIncomingApprovals {
			if perm != nil && len(perm.PermanentlyForbiddenTimes) > 0 {
				return sdkerrors.Wrap(ErrInvalidRequest, "noForcefulPostMintTransfers invariant is enabled: defaultBalances.userPermissions.canUpdateIncomingApprovals cannot have permanentlyForbiddenTimes")
			}
		}
		for _, perm := range defaultBalances.UserPermissions.CanUpdateAutoApproveAllIncomingTransfers {
			if perm != nil && len(perm.PermanentlyForbiddenTimes) > 0 {
				return sdkerrors.Wrap(ErrInvalidRequest, "noForcefulPostMintTransfers invariant is enabled: defaultBalances.userPermissions.canUpdateAutoApproveAllIncomingTransfers cannot have permanentlyForbiddenTimes")
			}
		}
	}
	return nil
}

// ValidateEVMContractAddressFormat checks that the address is either a valid EVM hex address (0x + 40 hex chars)
// or a valid bech32 address (e.g. bb1...). Used for EVM query challenge contract addresses.
func ValidateEVMContractAddressFormat(address string) error {
	if address == "" {
		return sdkerrors.Wrap(ErrInvalidRequest, "contract address cannot be empty")
	}
	addr := strings.TrimSpace(address)
	if len(addr) >= 2 && addr[0] == '0' && (addr[1] == 'x' || addr[1] == 'X') {
		hexPart := addr[2:]
		if len(hexPart) != 40 {
			return sdkerrors.Wrapf(ErrInvalidRequest, "EVM contract address must be 0x followed by 40 hex characters, got %d", len(hexPart))
		}
		if !isValidHexString(hexPart) {
			return sdkerrors.Wrapf(ErrInvalidRequest, "EVM contract address contains non-hex character")
		}
		return nil
	}
	if isValidCanonicalLowerBech32AccAddr(addr) {
		return nil
	}
	_, err := sdk.AccAddressFromBech32(addr)
	if err != nil {
		return sdkerrors.Wrapf(ErrInvalidAddress, "contract address is not valid EVM (0x + 40 hex) or bech32: %s", err)
	}
	return nil
}

// evmQueryPlaceholders are the allowed calldata placeholders (replaced at runtime).
// Address placeholders become 40 hex chars; $collectionId becomes 64 hex chars (uint256); $recipients becomes 64+ hex.
var (
	evmQueryPlaceholderAddress      = "0000000000000000000000000000000000000000"                         // 40 hex
	evmQueryPlaceholderUint256      = "0000000000000000000000000000000000000000000000000000000000000000" // 64 hex
	evmQueryPlaceholdersOrder       = []string{"$collectionId", "$recipients", "$initiator", "$sender", "$recipient"}
	evmQueryPlaceholderReplacements = map[string]string{
		"$initiator":    evmQueryPlaceholderAddress,
		"$sender":       evmQueryPlaceholderAddress,
		"$recipient":    evmQueryPlaceholderAddress,
		"$collectionId": evmQueryPlaceholderUint256,
		"$recipients":   evmQueryPlaceholderUint256, // min length for validation; runtime can be longer
	}
)

// ValidateEVMQueryCalldata checks that calldata is valid hex (after placeholder substitution) and
// has at least 4 bytes (function selector). Placeholders $initiator, $sender, $recipient, $collectionId, $recipients are allowed.
func ValidateEVMQueryCalldata(calldata string) error {
	replaced := calldata
	if strings.IndexByte(replaced, '$') >= 0 {
		for _, p := range evmQueryPlaceholdersOrder {
			if sub, ok := evmQueryPlaceholderReplacements[p]; ok {
				replaced = strings.ReplaceAll(replaced, p, sub)
			}
		}
	}
	hexStr := strings.TrimPrefix(strings.TrimSpace(replaced), "0x")
	if hexStr == "" {
		return sdkerrors.Wrap(ErrInvalidRequest, "calldata is empty or only placeholders")
	}
	if len(hexStr)%2 != 0 {
		return sdkerrors.Wrapf(ErrInvalidRequest, "calldata must have even hex length (got %d)", len(hexStr))
	}
	if !isValidHexString(hexStr) {
		return sdkerrors.Wrapf(ErrInvalidRequest, "calldata contains non-hex character (only 0-9, a-f, A-F and placeholders $initiator, $sender, $recipient, $collectionId, $recipients are allowed)")
	}
	if len(hexStr) < 8 {
		return sdkerrors.Wrapf(ErrInvalidRequest, "calldata must be at least 4 bytes (8 hex chars) for function selector, got %d bytes", len(hexStr)/2)
	}
	return nil
}

// ValidateEVMQueryExpectedResult checks that expectedResult is valid hex with even length when non-empty.
func ValidateEVMQueryExpectedResult(expectedResult string) error {
	s := strings.TrimSpace(expectedResult)
	if s == "" {
		return nil
	}
	hexStr := strings.TrimPrefix(s, "0x")
	if len(hexStr)%2 != 0 {
		return sdkerrors.Wrapf(ErrInvalidRequest, "expected result must have even hex length (got %d)", len(hexStr))
	}
	if !isValidHexString(hexStr) {
		return sdkerrors.Wrapf(ErrInvalidRequest, "expected result contains non-hex character")
	}
	return nil
}
