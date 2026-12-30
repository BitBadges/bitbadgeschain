package types

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	tokenizationtypes "github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

// maxTransferJSONDepth bounds recursive JSON key normalization to prevent stack exhaustion DoS.
const maxTransferJSONDepth = 32

// errFallbackToLegacy signals that the streaming fast path encountered an edge case
// (escaped/non-ASCII object key or case-insensitive key collision) and must delegate
// to the canonical 4-pass legacy path for 100% value and error-string parity.
var errFallbackToLegacy = errors.New("fallback to legacy transfer JSON unmarshal")

// UnmarshalTransfersFromJSON takes the raw JSON "transfers" array from the memo (snake_case keys)
// and unmarshals it directly into protobuf Transfer types (which use camelCase JSON tags).
// Uses a single-pass streaming JSON key normalizer on the common pure-ASCII, collision-free
// happy path and falls back to the canonical 4-pass legacy implementation on any edge case
// or error so every value and IBC acknowledgement error string is 100% byte-for-byte identical.
func UnmarshalTransfersFromJSON(transfersJSON json.RawMessage) ([]*tokenizationtypes.Transfer, error) {
	if camelJSON, err := normalizeTransferArrayJSON(transfersJSON); err == nil {
		var transfers []*tokenizationtypes.Transfer
		if err := json.Unmarshal(camelJSON, &transfers); err == nil {
			return transfers, nil
		}
	}
	return unmarshalTransfersFromJSONLegacy(transfersJSON)
}

func unmarshalTransfersFromJSONLegacy(transfersJSON json.RawMessage) ([]*tokenizationtypes.Transfer, error) {
	// Parse into generic structure
	var raw []interface{}
	if err := json.Unmarshal(transfersJSON, &raw); err != nil {
		return nil, fmt.Errorf("failed to parse transfers JSON: %w", err)
	}

	// Re-key all snake_case keys to camelCase recursively with deterministic ordering
	// and strict collision/depth validation.
	camelCased := make([]interface{}, len(raw))
	for i, item := range raw {
		converted, err := snakeToCamelKeys(item, 1)
		if err != nil {
			return nil, fmt.Errorf("failed to normalize transfer[%d] JSON keys: %w", i, err)
		}
		camelCased[i] = converted
	}

	// Marshal back to JSON with camelCase keys
	camelJSON, err := json.Marshal(camelCased)
	if err != nil {
		return nil, fmt.Errorf("failed to re-marshal transfers: %w", err)
	}

	// Unmarshal into protobuf types (which have camelCase json tags)
	var transfers []*tokenizationtypes.Transfer
	if err := json.Unmarshal(camelJSON, &transfers); err != nil {
		return nil, fmt.Errorf("failed to unmarshal into proto transfers: %w", err)
	}

	return transfers, nil
}

// snakeToCamelKeys recursively converts all map keys from snake_case to camelCase.
// Map keys are sorted before iteration to guarantee consensus determinism.
// Malformed keys (leading/trailing/consecutive underscores), key collisions after
// normalization, and excessive nesting depth are rejected with an error.
func snakeToCamelKeys(v interface{}, depth int) (interface{}, error) {
	if depth > maxTransferJSONDepth {
		return nil, fmt.Errorf("JSON nesting depth exceeds maximum of %d", maxTransferJSONDepth)
	}

	switch val := v.(type) {
	case map[string]interface{}:
		keys := make([]string, 0, len(val))
		for k := range val {
			keys = append(keys, k)
		}
		slices.Sort(keys)

		result := make(map[string]interface{}, len(val))
		for _, k := range keys {
			camelKey, err := snakeToCamel(k)
			if err != nil {
				return nil, err
			}
			if _, exists := result[camelKey]; exists {
				return nil, fmt.Errorf("duplicate normalized JSON key %q (from %q)", camelKey, k)
			}
			converted, err := snakeToCamelKeys(val[k], depth+1)
			if err != nil {
				return nil, err
			}
			result[camelKey] = converted
		}
		return result, nil
	case []interface{}:
		result := make([]interface{}, len(val))
		for i, item := range val {
			converted, err := snakeToCamelKeys(item, depth+1)
			if err != nil {
				return nil, err
			}
			result[i] = converted
		}
		return result, nil
	default:
		return v, nil
	}
}

type jsonKeyNormalizer struct {
	src []byte
	pos int
	out []byte
}

func normalizeTransferArrayJSON(src []byte) ([]byte, error) {
	n := jsonKeyNormalizer{
		src: src,
		out: make([]byte, 0, len(src)),
	}
	n.skipWS()
	if n.pos >= len(n.src) {
		return nil, errFallbackToLegacy
	}
	// Preserve json.Unmarshal([]byte("null"), &raw) -> empty slice semantics.
	if n.src[n.pos] == 'n' {
		if err := n.copyLiteral("null"); err != nil {
			return nil, err
		}
		n.skipWS()
		if n.pos != len(n.src) {
			return nil, errFallbackToLegacy
		}
		return []byte("[]"), nil
	}
	if n.src[n.pos] != '[' {
		return nil, errFallbackToLegacy
	}
	n.pos++
	n.out = append(n.out, '[')
	n.skipWS()
	if n.pos >= len(n.src) {
		return nil, errFallbackToLegacy
	}
	if n.src[n.pos] == ']' {
		n.pos++
		n.out = append(n.out, ']')
		n.skipWS()
		if n.pos != len(n.src) {
			return nil, errFallbackToLegacy
		}
		return n.out, nil
	}

	elemIdx := 0
	for {
		if elemIdx > 0 {
			n.out = append(n.out, ',')
		}
		if err := n.normalizeValue(1); err != nil {
			return nil, err
		}
		n.skipWS()
		if n.pos >= len(n.src) {
			return nil, errFallbackToLegacy
		}
		c := n.src[n.pos]
		if c == ',' {
			n.pos++
			n.skipWS()
			elemIdx++
			continue
		}
		if c == ']' {
			n.pos++
			n.out = append(n.out, ']')
			break
		}
		return nil, errFallbackToLegacy
	}

	n.skipWS()
	if n.pos != len(n.src) {
		return nil, errFallbackToLegacy
	}
	return n.out, nil
}

func (n *jsonKeyNormalizer) skipWS() {
	for n.pos < len(n.src) {
		switch n.src[n.pos] {
		case ' ', '\t', '\n', '\r':
			n.pos++
		default:
			return
		}
	}
}

func (n *jsonKeyNormalizer) copyLiteral(lit string) error {
	if n.pos+len(lit) > len(n.src) || string(n.src[n.pos:n.pos+len(lit)]) != lit {
		return errFallbackToLegacy
	}
	n.out = append(n.out, lit...)
	n.pos += len(lit)
	return nil
}

func (n *jsonKeyNormalizer) normalizeValue(depth int) error {
	if depth > maxTransferJSONDepth {
		return errFallbackToLegacy
	}
	n.skipWS()
	if n.pos >= len(n.src) {
		return errFallbackToLegacy
	}
	switch n.src[n.pos] {
	case '{':
		return n.normalizeObject(depth)
	case '[':
		return n.normalizeArray(depth)
	case '"':
		return n.copyString()
	case 't':
		return n.copyLiteral("true")
	case 'f':
		return n.copyLiteral("false")
	case 'n':
		return n.copyLiteral("null")
	default:
		return n.copyNumber()
	}
}

func (n *jsonKeyNormalizer) normalizeObject(depth int) error {
	n.pos++ // consume '{'
	n.out = append(n.out, '{')
	n.skipWS()
	if n.pos >= len(n.src) {
		return errFallbackToLegacy
	}
	if n.src[n.pos] == '}' {
		n.pos++
		n.out = append(n.out, '}')
		return nil
	}

	// Track seen normalized keys case-insensitively. Any escaped/non-ASCII key or
	// case-insensitive collision (duplicate raw key, case-folded key, or snake/camel
	// collision) falls back to the canonical sorted-key legacy path.
	var seenArr [8]string
	seenLen := 0
	var seenMap map[string]struct{}

	first := true
	for {
		n.skipWS()
		if n.pos >= len(n.src) || n.src[n.pos] != '"' {
			return errFallbackToLegacy
		}
		if !first {
			n.out = append(n.out, ',')
		}
		first = false

		rawKeyStart := n.pos
		keyEnd, hasEscape, hasNonASCII, err := n.scanStringEnd()
		if err != nil || hasEscape || hasNonASCII {
			return errFallbackToLegacy
		}
		rawKey := string(n.src[rawKeyStart+1 : keyEnd])
		n.pos = keyEnd + 1

		camelKey, err := snakeToCamel(rawKey)
		if err != nil {
			return errFallbackToLegacy
		}

		// Case-insensitive duplicate key check catches exact duplicates, case-folded
		// keys (e.g. "from" vs "From"), and snake_case/camelCase collisions regardless
		// of wire order, delegating all of them to the canonical legacy path.
		if seenMap != nil {
			lowerKey := strings.ToLower(camelKey)
			if _, exists := seenMap[lowerKey]; exists {
				return errFallbackToLegacy
			}
			seenMap[lowerKey] = struct{}{}
		} else {
			for i := 0; i < seenLen; i++ {
				if strings.EqualFold(seenArr[i], camelKey) {
					return errFallbackToLegacy
				}
			}
			if seenLen < len(seenArr) {
				seenArr[seenLen] = camelKey
				seenLen++
			} else {
				seenMap = make(map[string]struct{}, 16)
				for i := 0; i < seenLen; i++ {
					seenMap[strings.ToLower(seenArr[i])] = struct{}{}
				}
				seenMap[strings.ToLower(camelKey)] = struct{}{}
			}
		}

		if camelKey == rawKey {
			n.out = append(n.out, n.src[rawKeyStart:keyEnd+1]...)
		} else {
			n.out = append(n.out, '"')
			n.out = append(n.out, camelKey...)
			n.out = append(n.out, '"')
		}

		n.skipWS()
		if n.pos >= len(n.src) || n.src[n.pos] != ':' {
			return errFallbackToLegacy
		}
		n.pos++
		n.out = append(n.out, ':')

		if err := n.normalizeValue(depth + 1); err != nil {
			return err
		}

		n.skipWS()
		if n.pos >= len(n.src) {
			return errFallbackToLegacy
		}
		c := n.src[n.pos]
		if c == ',' {
			n.pos++
			continue
		}
		if c == '}' {
			n.pos++
			n.out = append(n.out, '}')
			return nil
		}
		return errFallbackToLegacy
	}
}

func (n *jsonKeyNormalizer) normalizeArray(depth int) error {
	n.pos++ // consume '['
	n.out = append(n.out, '[')
	n.skipWS()
	if n.pos >= len(n.src) {
		return errFallbackToLegacy
	}
	if n.src[n.pos] == ']' {
		n.pos++
		n.out = append(n.out, ']')
		return nil
	}

	first := true
	for {
		if !first {
			n.out = append(n.out, ',')
		}
		first = false
		if err := n.normalizeValue(depth + 1); err != nil {
			return err
		}
		n.skipWS()
		if n.pos >= len(n.src) {
			return errFallbackToLegacy
		}
		c := n.src[n.pos]
		if c == ',' {
			n.pos++
			continue
		}
		if c == ']' {
			n.pos++
			n.out = append(n.out, ']')
			return nil
		}
		return errFallbackToLegacy
	}
}

// scanStringEnd locates the closing '"' of a JSON string starting at n.pos.
func (n *jsonKeyNormalizer) scanStringEnd() (endIdx int, hasEscape bool, hasNonASCII bool, err error) {
	i := n.pos + 1
	for i < len(n.src) {
		c := n.src[i]
		if c == '"' {
			return i, hasEscape, hasNonASCII, nil
		}
		if c == '\\' {
			hasEscape = true
			i += 2
			if i > len(n.src) {
				return 0, true, hasNonASCII, errFallbackToLegacy
			}
			continue
		}
		if c < 0x20 {
			return 0, hasEscape, hasNonASCII, errFallbackToLegacy
		}
		if c >= 0x80 {
			hasNonASCII = true
		}
		i++
	}
	return 0, hasEscape, hasNonASCII, errFallbackToLegacy
}

func (n *jsonKeyNormalizer) copyString() error {
	start := n.pos
	end, _, _, err := n.scanStringEnd()
	if err != nil {
		return err
	}
	n.out = append(n.out, n.src[start:end+1]...)
	n.pos = end + 1
	return nil
}

func (n *jsonKeyNormalizer) copyNumber() error {
	start := n.pos
	if n.pos < len(n.src) && n.src[n.pos] == '-' {
		n.pos++
	}
	digitStart := n.pos
	for n.pos < len(n.src) {
		c := n.src[n.pos]
		if (c >= '0' && c <= '9') || c == '.' || c == 'e' || c == 'E' || c == '+' || c == '-' {
			n.pos++
			continue
		}
		break
	}
	if n.pos == digitStart {
		return errFallbackToLegacy
	}
	n.out = append(n.out, n.src[start:n.pos]...)
	return nil
}

// snakeToCamel converts a snake_case string to camelCase.
// Rejects keys with leading, trailing, or consecutive underscores.
// e.g. "to_addresses" → "toAddresses", "only_check_prioritized_collection_approvals" → "onlyCheckPrioritizedCollectionApprovals"
func snakeToCamel(s string) (string, error) {
	firstUnderscore := strings.IndexByte(s, '_')
	if firstUnderscore < 0 {
		return s, nil
	}
	if firstUnderscore == 0 || s[len(s)-1] == '_' {
		return "", fmt.Errorf("malformed JSON key %q: leading, trailing, or consecutive underscores are not allowed", s)
	}

	var stackBuf [64]byte
	var buf []byte
	if len(s) <= len(stackBuf) {
		buf = stackBuf[:0]
	} else {
		buf = make([]byte, 0, len(s))
	}

	buf = append(buf, s[:firstUnderscore]...)
	i := firstUnderscore
	for i < len(s) {
		if s[i] != '_' {
			buf = append(buf, s[i])
			i++
			continue
		}
		i++ // skip '_'
		if i >= len(s) || s[i] == '_' {
			return "", fmt.Errorf("malformed JSON key %q: leading, trailing, or consecutive underscores are not allowed", s)
		}
		if s[i] < utf8.RuneSelf {
			c := s[i]
			if c >= 'a' && c <= 'z' {
				c -= 'a' - 'A'
			}
			buf = append(buf, c)
			i++
		} else {
			r, size := utf8.DecodeRuneInString(s[i:])
			buf = utf8.AppendRune(buf, unicode.ToUpper(r))
			i += size
		}
	}
	return string(buf), nil
}
