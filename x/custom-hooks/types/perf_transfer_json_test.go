package types

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode"

	tokenizationtypes "github.com/bitbadges/bitbadgeschain/x/tokenization/types"
	"github.com/stretchr/testify/require"
)

func legacyUnmarshalTransfersFromJSON(transfersJSON json.RawMessage) ([]*tokenizationtypes.Transfer, error) {
	var raw []interface{}
	if err := json.Unmarshal(transfersJSON, &raw); err != nil {
		return nil, fmt.Errorf("failed to parse transfers JSON: %w", err)
	}
	camelCased := make([]interface{}, len(raw))
	for i, item := range raw {
		converted, err := legacySnakeToCamelKeys(item, 1)
		if err != nil {
			return nil, fmt.Errorf("failed to normalize transfer[%d] JSON keys: %w", i, err)
		}
		camelCased[i] = converted
	}
	camelJSON, err := json.Marshal(camelCased)
	if err != nil {
		return nil, fmt.Errorf("failed to re-marshal transfers: %w", err)
	}
	var transfers []*tokenizationtypes.Transfer
	if err := json.Unmarshal(camelJSON, &transfers); err != nil {
		return nil, fmt.Errorf("failed to unmarshal into proto transfers: %w", err)
	}
	return transfers, nil
}

func legacySnakeToCamelKeys(v interface{}, depth int) (interface{}, error) {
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
			if strings.HasPrefix(k, "_") || strings.HasSuffix(k, "_") || strings.Contains(k, "__") {
				return nil, fmt.Errorf("malformed JSON key %q", k)
			}
			parts := strings.Split(k, "_")
			camelKey := parts[0]
			if len(parts) > 1 {
				var b strings.Builder
				b.WriteString(parts[0])
				for _, part := range parts[1:] {
					runes := []rune(part)
					runes[0] = unicode.ToUpper(runes[0])
					b.WriteString(string(runes))
				}
				camelKey = b.String()
			}
			if _, exists := result[camelKey]; exists {
				return nil, fmt.Errorf("duplicate normalized JSON key %q", camelKey)
			}
			converted, err := legacySnakeToCamelKeys(val[k], depth+1)
			if err != nil {
				return nil, err
			}
			result[camelKey] = converted
		}
		return result, nil
	case []interface{}:
		result := make([]interface{}, len(val))
		for i, item := range val {
			converted, err := legacySnakeToCamelKeys(item, depth+1)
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

func TestUnmarshalTransfersFromJSON_DifferentialParity(t *testing.T) {
	payloads := []string{
		`[]`,
		`null`,
		`[{"from":"Mint","to_addresses":["bb1a","bb1b"],"balances":[{"amount":"10","token_ids":[{"start":"1","end":"5"}],"ownership_times":[{"start":"1","end":"18446744073709551615"}]}],"memo":"hello \"world\" \n🚀","only_check_prioritized_collection_approvals":true}]`,
		`[{"from":"bb1from","toAddresses":["bb1to"],"balances":[{"amount":"1","tokenIds":[{"start":"1","end":"1"}],"ownershipTimes":[{"start":"1","end":"100"}]}],"prioritized_approvals":[{"approval_id":"app-1","approval_level":"collection","approver_address":"","version":"0"}]}]`,
		`[{"from":"Mint","to\u005faddresses":["bb1escaped"]}]`,
	}

	for i, p := range payloads {
		want, wantErr := legacyUnmarshalTransfersFromJSON(json.RawMessage(p))
		got, gotErr := UnmarshalTransfersFromJSON(json.RawMessage(p))
		require.NoError(t, wantErr, "case %d", i)
		require.NoError(t, gotErr, "case %d", i)
		require.Equal(t, want, got, "case %d", i)
	}
}

func BenchmarkUnmarshalTransfersFromJSON(b *testing.B) {
	payload := json.RawMessage(`[{"from":"Mint","to_addresses":["bb1a000000000000000000000000000000000000"],"balances":[{"amount":"10","token_ids":[{"start":"1","end":"5"}],"ownership_times":[{"start":"1","end":"18446744073709551615"}]}],"memo":"ibc-hook-transfer","only_check_prioritized_collection_approvals":false}]`)

	b.Run("Legacy_4PassMapRoundtrip", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			out, err := legacyUnmarshalTransfersFromJSON(payload)
			if err != nil || len(out) != 1 {
				b.Fatal(err)
			}
		}
	})

	b.Run("Optimized_StreamingNormalize", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			out, err := UnmarshalTransfersFromJSON(payload)
			if err != nil || len(out) != 1 {
				b.Fatal(err)
			}
		}
	})
}
