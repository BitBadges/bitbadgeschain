package types

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode"

	tokenizationtypes "github.com/bitbadges/bitbadgeschain/x/tokenization/types"
)

// maxTransferJSONDepth bounds recursive JSON key normalization to prevent stack exhaustion DoS.
const maxTransferJSONDepth = 32

// UnmarshalTransfersFromJSON takes the raw JSON "transfers" array from the memo (snake_case keys)
// and unmarshals it directly into protobuf Transfer types (which use camelCase JSON tags).
// This avoids needing intermediate types — just re-key and unmarshal.
func UnmarshalTransfersFromJSON(transfersJSON json.RawMessage) ([]*tokenizationtypes.Transfer, error) {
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

// snakeToCamel converts a snake_case string to camelCase.
// Rejects keys with leading, trailing, or consecutive underscores.
// e.g. "to_addresses" → "toAddresses", "only_check_prioritized_collection_approvals" → "onlyCheckPrioritizedCollectionApprovals"
func snakeToCamel(s string) (string, error) {
	if strings.HasPrefix(s, "_") || strings.HasSuffix(s, "_") || strings.Contains(s, "__") {
		return "", fmt.Errorf("malformed JSON key %q: leading, trailing, or consecutive underscores are not allowed", s)
	}
	parts := strings.Split(s, "_")
	if len(parts) <= 1 {
		return s, nil
	}
	var b strings.Builder
	b.WriteString(parts[0])
	for _, part := range parts[1:] {
		runes := []rune(part)
		runes[0] = unicode.ToUpper(runes[0])
		b.WriteString(string(runes))
	}
	return b.String(), nil
}
