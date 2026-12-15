package chatgpt

import (
	"encoding/json"
	"testing"
)

func TestCodexUsageParsesCacheAndReasoningDetails(t *testing.T) {
	var usage codexUsage
	payload := `{"input_tokens":1000,"output_tokens":200,"total_tokens":1200,"input_tokens_details":{"cached_tokens":400,"cache_write_tokens":64},"output_tokens_details":{"reasoning_tokens":45}}`
	if err := json.Unmarshal([]byte(payload), &usage); err != nil {
		t.Fatal(err)
	}
	if usage.PromptTokens != 1000 || usage.CompletionTokens != 200 || usage.CacheReadTokens != 400 || usage.CacheWriteTokens != 64 || usage.ReasoningTokens != 45 {
		t.Fatalf("usage fields wrong: %+v", usage)
	}
	if !usage.reported || !usage.cacheReadReported || !usage.cacheWriteReported || !usage.reasoningReported {
		t.Fatalf("presence flags wrong: %+v", usage)
	}
}
