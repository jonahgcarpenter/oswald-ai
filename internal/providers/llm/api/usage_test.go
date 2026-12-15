package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm"
)

func TestGatewayUsageParsesCacheAndReasoningDetails(t *testing.T) {
	payload := `{"prompt_tokens":1000,"completion_tokens":200,"total_tokens":1200,"prompt_tokens_details":{"cached_tokens":400,"cache_write_tokens":64},"completion_tokens_details":{"reasoning_tokens":45}}`
	var usage gatewayUsage
	if err := json.Unmarshal([]byte(payload), &usage); err != nil {
		t.Fatal(err)
	}
	if !usage.reported || !usage.promptReported || !usage.completionReported || !usage.totalReported || !usage.cacheReadReported || !usage.cacheWriteReported || !usage.reasoningReported {
		t.Fatalf("presence flags wrong: %+v", usage)
	}
	if usage.PromptTokens != 1000 || usage.CompletionTokens != 200 || usage.CacheReadTokens != 400 || usage.CacheWriteTokens != 64 || usage.ReasoningTokens != 45 {
		t.Fatalf("usage fields wrong: %+v", usage)
	}
}

func TestGatewayChatCarriesCacheAndReasoningUsageSyncAndStream(t *testing.T) {
	result := `{"model":"example/model","choices":[{"finish_reason":"stop","message":{"content":"ok"}}],"usage":{"prompt_tokens":1000,"completion_tokens":200,"total_tokens":1200,"prompt_tokens_details":{"cached_tokens":400,"cache_write_tokens":64},"completion_tokens_details":{"reasoning_tokens":45}}}`
	for _, streaming := range []bool{false, true} {
		t.Run(map[bool]string{false: "sync", true: "stream"}[streaming], func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if streaming {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, "data: "+strings.Replace(result, `"message"`, `"delta"`, 1)+"\n\ndata: [DONE]\n\n")
					return
				}
				_, _ = io.WriteString(w, result)
			}))
			defer server.Close()
			client := newTestClient(server.URL, "", "", config.NewLogger(config.LevelError))
			resp, err := client.Chat(context.Background(), llm.ChatRequest{Model: "example/model", Stream: streaming}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if resp.PromptTokens != 1000 || resp.CompletionTokens != 200 || resp.CacheReadTokens != 400 || resp.CacheWriteTokens != 64 || resp.ReasoningTokens != 45 {
				t.Fatalf("usage not carried: %+v", resp)
			}
			if !resp.UsageReported || !resp.UsageComplete {
				t.Fatalf("usage flags wrong: reported=%v complete=%v", resp.UsageReported, resp.UsageComplete)
			}
		})
	}
}

func TestGatewayUsageAliasesForCacheCounters(t *testing.T) {
	var usage gatewayUsage
	if err := json.Unmarshal([]byte(`{"prompt_cache_hit_tokens":300,"prompt_cache_creation_tokens":20}`), &usage); err != nil {
		t.Fatal(err)
	}
	if usage.CacheReadTokens != 300 || usage.CacheWriteTokens != 20 || !usage.cacheReadReported || !usage.cacheWriteReported {
		t.Fatalf("aliases not parsed: %+v", usage)
	}
}
