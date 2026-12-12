package types

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUnmarshalTransfersFromJSON_DeterministicCollisionAndMalformedKeyRejection(t *testing.T) {
	t.Run("trailing underscore collision deterministic across 100 iterations", func(t *testing.T) {
		payload := json.RawMessage(`[{"from": "a", "from_": "b"}]`)
		var firstErr string
		for i := 0; i < 100; i++ {
			transfers, err := UnmarshalTransfersFromJSON(payload)
			require.Error(t, err, "iteration %d must reject colliding/malformed key", i)
			require.Nil(t, transfers)
			if i == 0 {
				firstErr = err.Error()
			} else {
				require.Equal(t, firstErr, err.Error(), "error must be deterministic across iterations")
			}
		}
	})

	t.Run("snake_case and camelCase collision deterministic across 100 iterations", func(t *testing.T) {
		payload := json.RawMessage(`[{"from": "Mint", "to_addresses": ["bb1a"], "toAddresses": ["bb1b"]}]`)
		var firstErr string
		for i := 0; i < 100; i++ {
			transfers, err := UnmarshalTransfersFromJSON(payload)
			require.Error(t, err, "iteration %d must reject duplicate normalized keys", i)
			require.Nil(t, transfers)
			require.Contains(t, err.Error(), "duplicate normalized JSON key")
			if i == 0 {
				firstErr = err.Error()
			} else {
				require.Equal(t, firstErr, err.Error(), "error must be deterministic across iterations")
			}
		}
	})

	t.Run("leading, trailing, and consecutive underscores rejected", func(t *testing.T) {
		cases := []struct {
			name    string
			payload string
		}{
			{"leading underscore", `[{"_from": "Mint"}]`},
			{"trailing underscore", `[{"from_": "Mint"}]`},
			{"consecutive underscores", `[{"to__addresses": ["bb1a"]}]`},
			{"nested malformed key", `[{"from": "Mint", "balances": [{"token__ids": []}]}]`},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				transfers, err := UnmarshalTransfersFromJSON(json.RawMessage(tc.payload))
				require.Error(t, err)
				require.Nil(t, transfers)
				require.Contains(t, err.Error(), "malformed JSON key")
			})
		}
	})

	t.Run("excessive JSON nesting depth rejected", func(t *testing.T) {
		// Build a JSON object nested 40 levels deep inside the transfers array (> maxTransferJSONDepth=32).
		var b strings.Builder
		b.WriteString(`[`)
		for i := 0; i < 40; i++ {
			b.WriteString(`{"a":`)
		}
		b.WriteString(`"leaf"`)
		for i := 0; i < 40; i++ {
			b.WriteString(`}`)
		}
		b.WriteString(`]`)

		transfers, err := UnmarshalTransfersFromJSON(json.RawMessage(b.String()))
		require.Error(t, err)
		require.Nil(t, transfers)
		require.Contains(t, err.Error(), "nesting depth")
	})
}
