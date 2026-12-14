package llm

import "testing"

func TestNormalizeFinishReason(t *testing.T) {
	cases := map[string]string{
		"stop":               FinishStop,
		"STOP":               FinishStop,
		" tool_calls ":       FinishToolCalls,
		"function_call":      FinishToolCalls,
		"FUNCTION_CALL":      FinishToolCalls,
		"length":             FinishLength,
		"max_tokens":         FinishLength,
		"MAX_OUTPUT_TOKENS":  FinishLength,
		"content_filter":     FinishContentFilter,
		"CONTENT_FILTER":     FinishContentFilter,
		"safety":             FinishContentFilter,
		"":                   "",
		"   ":                "",
		"some_future_reason": "some_future_reason",
	}
	for in, want := range cases {
		if got := NormalizeFinishReason(in); got != want {
			t.Fatalf("NormalizeFinishReason(%q)=%q, want %q", in, got, want)
		}
	}
}
