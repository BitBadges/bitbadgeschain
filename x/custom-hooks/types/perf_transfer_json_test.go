package types

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUnmarshalTransfersFromJSON_DifferentialParity(t *testing.T) {
	// Valid & edge-case inputs: assert exact value AND exact error-string parity
	// against the canonical 4-pass legacy implementation.
	cases := []struct {
		name    string
		payload []byte
	}{
		{"empty_array", []byte(`[]`)},
		{"null", []byte(`null`)},
		{
			"standard_snake_case",
			[]byte(`[{"from":"Mint","to_addresses":["bb1a","bb1b"],"balances":[{"amount":"10","token_ids":[{"start":"1","end":"5"}],"ownership_times":[{"start":"1","end":"18446744073709551615"}]}],"memo":"hello \"world\" \n🚀","only_check_prioritized_collection_approvals":true}]`),
		},
		{
			"standard_camel_case_with_prioritized",
			[]byte(`[{"from":"bb1from","toAddresses":["bb1to"],"balances":[{"amount":"1","tokenIds":[{"start":"1","end":"1"}],"ownershipTimes":[{"start":"1","end":"100"}]}],"prioritized_approvals":[{"approval_id":"app-1","approval_level":"collection","approver_address":"","version":"0"}]}]`),
		},
		{
			"escaped_underscore_key",
			[]byte(`[{"from":"Mint","to\u005faddresses":["bb1escaped"]}]`),
		},
		{
			"duplicate_raw_keys",
			[]byte(`[{"from":"a","from":"b"}]`),
		},
		{
			"case_folded_keys_lower_then_upper",
			[]byte(`[{"from":"a","From":"b"}]`),
		},
		{
			"case_folded_keys_upper_then_lower",
			[]byte(`[{"From":"b","from":"a"}]`),
		},
		{
			"invalid_utf8_keys_collision",
			[]byte("[{\"\xff_a\":\"1\",\"\ufffdA\":\"2\"}]"),
		},
		{
			"invalid_utf8_single_key",
			[]byte("[{\"from\":\"Mint\",\"\xff_x\":\"1\"}]"),
		},
		{
			"colliding_snake_then_camel",
			[]byte(`[{"from":"Mint","to_addresses":["bb1a"],"toAddresses":["bb1b"]}]`),
		},
		{
			"colliding_camel_then_snake",
			[]byte(`[{"from":"Mint","toAddresses":["bb1b"],"to_addresses":["bb1a"]}]`),
		},
		{
			"non_array_object",
			[]byte(`{"not":"array"}`),
		},
		{
			"malformed_number_leading_zero_in_skipped_field",
			[]byte(`[{"from":"Mint","unknown_field":01}]`),
		},
		{
			"overflow_float_in_skipped_field",
			[]byte(`[{"from":"Mint","unknown":1e309}]`),
		},
		{
			"malformed_key_leading_underscore",
			[]byte(`[{"_from":"Mint"}]`),
		},
		{
			"malformed_key_trailing_underscore",
			[]byte(`[{"from_":"Mint"}]`),
		},
		{
			"malformed_key_double_underscore",
			[]byte(`[{"to__addresses":["bb1a"]}]`),
		},
		{
			"nested_depth_exceeded",
			[]byte(`[` + strings.Repeat(`{"a":`, 35) + `"leaf"` + strings.Repeat(`}`, 35) + `]`),
		},
		{
			"unicode_non_ascii_key",
			[]byte(`[{"from":"Mint","café_bar":"val"}]`),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want, wantErr := unmarshalTransfersFromJSONLegacy(json.RawMessage(tc.payload))
			got, gotErr := UnmarshalTransfersFromJSON(json.RawMessage(tc.payload))
			if wantErr != nil {
				require.Error(t, gotErr)
				require.Equal(t, wantErr.Error(), gotErr.Error())
				require.Nil(t, got)
			} else {
				require.NoError(t, gotErr)
				require.Equal(t, want, got)
			}
		})
	}
}

func BenchmarkUnmarshalTransfersFromJSON(b *testing.B) {
	payload := json.RawMessage(`[{"from":"Mint","to_addresses":["bb1a000000000000000000000000000000000000"],"balances":[{"amount":"10","token_ids":[{"start":"1","end":"5"}],"ownership_times":[{"start":"1","end":"18446744073709551615"}]}],"memo":"ibc-hook-transfer","only_check_prioritized_collection_approvals":false}]`)

	b.Run("Legacy_4PassMapRoundtrip", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			out, err := unmarshalTransfersFromJSONLegacy(payload)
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

func TestParseHookDataFromMemo_RawMessageParity(t *testing.T) {
	// Empty & plaintext memos pass through cleanly as nil, nil.
	for _, memo := range []string{"", "123456", "plain exchange memo", "[]", "null", `{"other":"value"}`, `{"transfer_tokens":null,"swap_and_action":null}`} {
		hd, err := ParseHookDataFromMemo(memo)
		require.NoError(t, err, "memo=%q", memo)
		require.Nil(t, hd, "memo=%q", memo)
	}

	// Mutual exclusivity must error.
	_, err := ParseHookDataFromMemo(`{"swap_and_action":{},"transfer_tokens":{"collection_id":"1","transfers":[]}}`)
	require.Error(t, err)
	require.ErrorIs(t, err, ErrMutuallyExclusiveHooks)

	// Valid transfer_tokens hook parses directly without interface{} roundtrip.
	hd, err := ParseHookDataFromMemo(`{"transfer_tokens":{"collection_id":"42","transfers":[{"from":"Mint"}],"fail_on_error":true}}`)
	require.NoError(t, err)
	require.NotNil(t, hd)
	require.NotNil(t, hd.TransferTokens)
	require.Nil(t, hd.SwapAndAction)
	require.Equal(t, "42", hd.TransferTokens.CollectionId)
	require.True(t, hd.TransferTokens.FailOnError)

	// Valid swap_and_action hook with null transfer_tokens sibling succeeds.
	hd2, err := ParseHookDataFromMemo(`{"transfer_tokens":null,"swap_and_action":{"destination_recover_address":"bb1recover"}}`)
	require.NoError(t, err)
	require.NotNil(t, hd2)
	require.NotNil(t, hd2.SwapAndAction)
	require.Nil(t, hd2.TransferTokens)
	require.Equal(t, "bb1recover", hd2.SwapAndAction.DestinationRecoverAddress)

	// Malformed hook value must return an unmarshal error.
	_, err = ParseHookDataFromMemo(`{"transfer_tokens":"not-an-object"}`)
	require.Error(t, err)
}
