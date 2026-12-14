package llm

import "strings"

// Canonical terminal finish reasons shared by every provider client and the
// agent loop. Providers use different vocabularies for the same terminal
// state; NormalizeFinishReason is the single mapping point.
const (
	FinishStop          = "stop"
	FinishLength        = "length"
	FinishToolCalls     = "tool_calls"
	FinishContentFilter = "content_filter"
)

// NormalizeFinishReason maps provider-specific terminal vocabularies to the
// canonical set above. Empty stays empty so callers can apply legacy
// text-shape fallback; unknown values are trimmed and lowercased so new
// provider spellings stay visible instead of collapsing to stop.
func NormalizeFinishReason(reason string) string {
	trimmed := strings.TrimSpace(reason)
	if trimmed == "" {
		return ""
	}
	lowered := strings.ToLower(trimmed)
	switch lowered {
	case "function_call", "function_calls", "tool_call", "tool_calls", "tools":
		return FinishToolCalls
	case "length", "max_tokens", "max_output_tokens", "max_tokens_exceeded":
		return FinishLength
	case "stop", "eos", "end_turn", "completed":
		return FinishStop
	case "content_filter", "content_filtered", "safety", "guardrail", "refusal":
		return FinishContentFilter
	default:
		return lowered
	}
}
