package anthropic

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

func TestAnthropicStreamsTextThinkingToolsAndUsage(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" || r.Method != http.MethodPost {
			t.Fatalf("request = %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("x-api-key") != "synthetic-key" || r.Header.Get("anthropic-version") != anthropicVersion {
			t.Fatalf("headers = %v", r.Header)
		}
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatal(err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		events := []string{
			`{"type":"message_start","message":{"model":"claude-test","usage":{"input_tokens":100,"cache_read_input_tokens":20,"cache_creation_input_tokens":5}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello "}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"world"}}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"thinking","thinking":""}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"thinking_delta","thinking":"thinking"}}`,
			`{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_1","name":"shell"}}`,
			`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"cmd\":\"date\"}"}}`,
			`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":30}}`,
			`{"type":"message_stop"}`,
		}
		for _, event := range events {
			_, _ = io.WriteString(w, "data: "+event+"\n\n")
		}
	}))
	defer server.Close()
	client := NewClient(server.URL, "synthetic-key", config.NewLogger(config.LevelError))
	client.HTTPClient = server.Client()
	var streamedContent, streamedThinking strings.Builder
	resp, err := client.Chat(context.Background(), llm.ChatRequest{
		Model: "claude-test", Stream: true, MaxTokens: intPtr(256),
		Messages: []llm.ChatMessage{
			{Role: "system", Content: "system"},
			{Role: "user", Content: "hi"},
			{Role: "assistant", Content: "checking", ToolCalls: []llm.ToolCall{{ID: "call_1", Function: llm.ToolFunction{Name: "shell", Arguments: map[string]any{"cmd": "pwd"}}}}},
			{Role: "tool", ToolCallID: "call_1", ToolName: "shell", Content: "result"},
		},
		Tools:      []llm.Tool{{Type: "function", Function: llm.ToolDefinition{Name: "shell", Description: "run", Parameters: llm.ToolParameters{Type: "object"}}}},
		ToolChoice: llm.ToolChoiceRequired,
	}, func(chunk llm.ChatMessage) {
		streamedContent.WriteString(chunk.Content)
		streamedThinking.WriteString(chunk.Thinking)
	})
	if err != nil {
		t.Fatal(err)
	}
	if body["model"] != "claude-test" || body["system"] != "system" || body["stream"] != true || body["max_tokens"] != float64(256) {
		t.Fatalf("request body = %#v", body)
	}
	if _, ok := body["tool_choice"]; !ok {
		t.Fatalf("tool choice missing: %#v", body)
	}
	if streamedContent.String() != "Hello world" || streamedThinking.String() != "thinking" {
		t.Fatalf("streamed content=%q thinking=%q", streamedContent.String(), streamedThinking.String())
	}
	if resp.DoneReason != "tool_calls" || len(resp.Message.ToolCalls) != 1 || resp.Message.ToolCalls[0].ID != "toolu_1" || resp.Message.ToolCalls[0].Function.Name != "shell" || resp.Message.ToolCalls[0].Function.Arguments["cmd"] != "date" {
		t.Fatalf("response = %+v", resp)
	}
	if resp.PromptTokens != 125 || resp.CompletionTokens != 30 || resp.CacheReadTokens != 20 || resp.CacheWriteTokens != 5 || !resp.UsageReported || !resp.UsageComplete {
		t.Fatalf("usage = %+v", resp)
	}
}

func TestAnthropicNonStreamingAndFinishMapping(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"model":"claude-test","stop_reason":"max_tokens","content":[{"type":"text","text":"partial"}],"usage":{"input_tokens":10,"output_tokens":2}}`)
	}))
	defer server.Close()
	client := NewClient(server.URL, "synthetic-key", config.NewLogger(config.LevelError))
	client.HTTPClient = server.Client()
	resp, err := client.Chat(context.Background(), llm.ChatRequest{Model: "claude-test", Messages: []llm.ChatMessage{{Role: "user", Content: "hi"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Message.Content != "partial" || resp.DoneReason != "length" || resp.PromptTokens != 10 || resp.CompletionTokens != 2 {
		t.Fatalf("response = %+v", resp)
	}
}

func intPtr(v int) *int { return &v }
