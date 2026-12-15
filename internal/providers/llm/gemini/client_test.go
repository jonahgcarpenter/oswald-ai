package gemini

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

func TestGeminiStreamsTextThoughtToolAndUsage(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != "/v1beta/models/gemini-test:streamGenerateContent" || r.URL.Query().Get("alt") != "sse" {
			t.Fatalf("request = %s", r.URL.String())
		}
		if r.Header.Get("x-goog-api-key") != "synthetic-key" {
			t.Fatalf("key header missing")
		}
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatal(err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		chunks := []string{
			`{"modelVersion":"gemini-test","candidates":[{"content":{"parts":[{"text":"Hello "},{"text":"thought","thought":true}]}}]}`,
			`{"candidates":[{"content":{"parts":[{"text":"world"},{"functionCall":{"name":"shell","args":{"cmd":"date"}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":100,"cachedContentTokenCount":20,"candidatesTokenCount":10,"thoughtsTokenCount":4,"totalTokenCount":114}}`,
		}
		for _, chunk := range chunks {
			_, _ = io.WriteString(w, "data: "+chunk+"\n\n")
		}
	}))
	defer server.Close()
	client := NewClient(server.URL, "synthetic-key", config.NewLogger(config.LevelError))
	client.HTTPClient = server.Client()
	var streamed strings.Builder
	resp, err := client.Chat(context.Background(), llm.ChatRequest{
		Model: "gemini-test", Stream: true, MaxTokens: intPtrGemini(256),
		Messages: []llm.ChatMessage{
			{Role: "system", Content: "system"},
			{Role: "user", Content: "hi"},
			{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "c1", Function: llm.ToolFunction{Name: "shell", Arguments: map[string]any{"cmd": "pwd"}}}}},
			{Role: "tool", ToolCallID: "c1", ToolName: "shell", Content: "result"},
		},
		Tools: []llm.Tool{{Type: "function", Function: llm.ToolDefinition{Name: "shell", Description: "run", Parameters: llm.ToolParameters{Type: "object"}}}},
	}, func(chunk llm.ChatMessage) { streamed.WriteString(chunk.Content) })
	if err != nil {
		t.Fatal(err)
	}
	if body["systemInstruction"] == nil || body["contents"] == nil || body["tools"] == nil || body["generationConfig"] == nil {
		t.Fatalf("request body = %#v", body)
	}
	if resp.Message.Content != "Hello world" || resp.Message.Thinking != "thought" || resp.DoneReason != "tool_calls" || len(resp.Message.ToolCalls) != 1 || resp.Message.ToolCalls[0].Function.Name != "shell" || resp.Message.ToolCalls[0].Function.Arguments["cmd"] != "date" {
		t.Fatalf("response = %+v", resp)
	}
	if resp.PromptTokens != 100 || resp.CacheReadTokens != 20 || resp.CompletionTokens != 14 || resp.ReasoningTokens != 4 || resp.TotalTokens != 114 || !resp.UsageReported || !resp.UsageComplete {
		t.Fatalf("usage = %+v", resp)
	}
	if streamed.String() != "Hello world" {
		t.Fatalf("streamed = %q", streamed.String())
	}
}

func TestGeminiNonStreamingAndFinishMapping(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != "/v1beta/models/gemini-test:generateContent" {
			t.Fatalf("request path = %s", r.URL.EscapedPath())
		}
		_, _ = io.WriteString(w, `{"modelVersion":"gemini-test","candidates":[{"content":{"parts":[{"text":"partial"}]},"finishReason":"MAX_TOKENS"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":2,"totalTokenCount":12}}`)
	}))
	defer server.Close()
	client := NewClient(server.URL, "synthetic-key", config.NewLogger(config.LevelError))
	client.HTTPClient = server.Client()
	resp, err := client.Chat(context.Background(), llm.ChatRequest{Model: "gemini-test", Messages: []llm.ChatMessage{{Role: "user", Content: "hi"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Message.Content != "partial" || resp.DoneReason != "length" || resp.PromptTokens != 10 || resp.CompletionTokens != 2 {
		t.Fatalf("response = %+v", resp)
	}
}

func intPtrGemini(v int) *int { return &v }
