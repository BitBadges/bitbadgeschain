package types

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	tokenizationtypes "github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

// maxTransferJSONDepth bounds recursive JSON key normalization to prevent stack exhaustion DoS.
const maxTransferJSONDepth = 32

// UnmarshalTransfersFromJSON takes the raw JSON "transfers" array from the memo (snake_case keys)
// and unmarshals it directly into protobuf Transfer types (which use camelCase JSON tags).
// Performs single-pass streaming JSON key normalization without intermediate map[string]any
// allocations or json.Marshal roundtrips while enforcing identical depth, malformed-key,
// and duplicate-normalized-key rejection semantics.
func UnmarshalTransfersFromJSON(transfersJSON json.RawMessage) ([]*tokenizationtypes.Transfer, error) {
	camelJSON, err := normalizeTransferArrayJSON(transfersJSON)
	if err != nil {
		return nil, err
	}

	var transfers []*tokenizationtypes.Transfer
	if err := json.Unmarshal(camelJSON, &transfers); err != nil {
		return nil, fmt.Errorf("failed to unmarshal into proto transfers: %w", err)
	}

	return transfers, nil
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
		return nil, fmt.Errorf("failed to parse transfers JSON: unexpected end of JSON input")
	}
	// Preserve json.Unmarshal([]byte("null"), &raw) -> empty slice semantics.
	if n.src[n.pos] == 'n' {
		if err := n.copyLiteral("null"); err != nil {
			return nil, fmt.Errorf("failed to parse transfers JSON: %w", err)
		}
		n.skipWS()
		if n.pos != len(n.src) {
			return nil, fmt.Errorf("failed to parse transfers JSON: trailing data after null")
		}
		return []byte("[]"), nil
	}
	if n.src[n.pos] != '[' {
		return nil, fmt.Errorf("failed to parse transfers JSON: expected JSON array")
	}
	n.pos++
	n.out = append(n.out, '[')
	n.skipWS()
	if n.pos >= len(n.src) {
		return nil, fmt.Errorf("failed to parse transfers JSON: unexpected end of JSON input")
	}
	if n.src[n.pos] == ']' {
		n.pos++
		n.out = append(n.out, ']')
		n.skipWS()
		if n.pos != len(n.src) {
			return nil, fmt.Errorf("failed to parse transfers JSON: trailing data after array")
		}
		return n.out, nil
	}

	elemIdx := 0
	for {
		if elemIdx > 0 {
			n.out = append(n.out, ',')
		}
		if err := n.normalizeValue(1); err != nil {
			return nil, fmt.Errorf("failed to normalize transfer[%d] JSON keys: %w", elemIdx, err)
		}
		n.skipWS()
		if n.pos >= len(n.src) {
			return nil, fmt.Errorf("failed to parse transfers JSON: unexpected end of JSON input")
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
		return nil, fmt.Errorf("failed to parse transfers JSON: expected ',' or ']'")
	}

	n.skipWS()
	if n.pos != len(n.src) {
		return nil, fmt.Errorf("failed to parse transfers JSON: trailing data after array")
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
		return fmt.Errorf("invalid literal")
	}
	n.out = append(n.out, lit...)
	n.pos += len(lit)
	return nil
}

func (n *jsonKeyNormalizer) normalizeValue(depth int) error {
	if depth > maxTransferJSONDepth {
		return fmt.Errorf("JSON nesting depth exceeds maximum of %d", maxTransferJSONDepth)
	}
	n.skipWS()
	if n.pos >= len(n.src) {
		return fmt.Errorf("unexpected end of JSON input")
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
		return fmt.Errorf("unexpected end of JSON input")
	}
	if n.src[n.pos] == '}' {
		n.pos++
		n.out = append(n.out, '}')
		return nil
	}

	// Track seen normalized keys deterministically in wire order.
	// Use a small inline array for common small objects (<= 8 keys) to avoid map allocation.
	var seenArr [8]string
	seenLen := 0
	var seenMap map[string]struct{}

	first := true
	for {
		n.skipWS()
		if n.pos >= len(n.src) || n.src[n.pos] != '"' {
			return fmt.Errorf("expected object key string")
		}
		if !first {
			n.out = append(n.out, ',')
		}
		first = false

		rawKeyStart := n.pos
		keyEnd, hasEscape, err := n.scanStringEnd()
		if err != nil {
			return err
		}
		var rawKey string
		if !hasEscape {
			rawKey = string(n.src[rawKeyStart+1 : keyEnd])
		} else {
			if err := json.Unmarshal(n.src[rawKeyStart:keyEnd+1], &rawKey); err != nil {
				return err
			}
		}
		n.pos = keyEnd + 1

		camelKey, err := snakeToCamel(rawKey)
		if err != nil {
			return err
		}

		// Duplicate normalized key check.
		if seenMap != nil {
			if _, exists := seenMap[camelKey]; exists {
				return fmt.Errorf("duplicate normalized JSON key %q (from %q)", camelKey, rawKey)
			}
			seenMap[camelKey] = struct{}{}
		} else {
			for i := 0; i < seenLen; i++ {
				if seenArr[i] == camelKey {
					return fmt.Errorf("duplicate normalized JSON key %q (from %q)", camelKey, rawKey)
				}
			}
			if seenLen < len(seenArr) {
				seenArr[seenLen] = camelKey
				seenLen++
			} else {
				seenMap = make(map[string]struct{}, 16)
				for i := 0; i < seenLen; i++ {
					seenMap[seenArr[i]] = struct{}{}
				}
				seenMap[camelKey] = struct{}{}
			}
		}

		if !hasEscape && camelKey == rawKey {
			n.out = append(n.out, n.src[rawKeyStart:keyEnd+1]...)
		} else if !hasEscape {
			n.out = append(n.out, '"')
			n.out = append(n.out, camelKey...)
			n.out = append(n.out, '"')
		} else {
			encoded, err := json.Marshal(camelKey)
			if err != nil {
				return err
			}
			n.out = append(n.out, encoded...)
		}

		n.skipWS()
		if n.pos >= len(n.src) || n.src[n.pos] != ':' {
			return fmt.Errorf("expected ':' after object key")
		}
		n.pos++
		n.out = append(n.out, ':')

		if err := n.normalizeValue(depth + 1); err != nil {
			return err
		}

		n.skipWS()
		if n.pos >= len(n.src) {
			return fmt.Errorf("unexpected end of JSON input")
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
		return fmt.Errorf("expected ',' or '}' in object")
	}
}

func (n *jsonKeyNormalizer) normalizeArray(depth int) error {
	n.pos++ // consume '['
	n.out = append(n.out, '[')
	n.skipWS()
	if n.pos >= len(n.src) {
		return fmt.Errorf("unexpected end of JSON input")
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
			return fmt.Errorf("unexpected end of JSON input")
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
		return fmt.Errorf("expected ',' or ']' in array")
	}
}

// scanStringEnd locates the closing '"' of a JSON string starting at n.pos.
func (n *jsonKeyNormalizer) scanStringEnd() (endIdx int, hasEscape bool, err error) {
	i := n.pos + 1
	for i < len(n.src) {
		c := n.src[i]
		if c == '"' {
			return i, hasEscape, nil
		}
		if c == '\\' {
			hasEscape = true
			i += 2
			if i > len(n.src) {
				return 0, true, fmt.Errorf("unterminated escape sequence in JSON string")
			}
			continue
		}
		if c < 0x20 {
			return 0, hasEscape, fmt.Errorf("invalid control character in JSON string")
		}
		i++
	}
	return 0, hasEscape, fmt.Errorf("unterminated JSON string")
}

func (n *jsonKeyNormalizer) copyString() error {
	start := n.pos
	end, _, err := n.scanStringEnd()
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
		return fmt.Errorf("invalid JSON value")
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
