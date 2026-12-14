package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm"
)

func TestStreamEmptyFinalChunkPreservesReason(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"finish_reason\":\"length\",\"delta\":{\"content\":\"partial\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{}}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer server.Close()
	client := newTestClient(server.URL, "", "", config.NewLogger(config.LevelError))
	resp, err := client.Chat(context.Background(), llm.ChatRequest{Model: "m", Stream: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.DoneReason != "length" {
		t.Fatalf("done_reason=%q, want length (empty chunk must not erase)", resp.DoneReason)
	}
	if resp.Message.Content != "partial" {
		t.Fatalf("content=%q, want partial", resp.Message.Content)
	}
}

func TestNormalizeFinishReasonVariations(t *testing.T) {
	cases := map[string]string{
		"function_call":     "tool_calls",
		"FUNCTION_CALL":     "tool_calls",
		"max_tokens":        "length",
		"MAX_OUTPUT_TOKENS": "length",
		"STOP":              "stop",
		"content_filter":    "content_filter",
		"":                  "",
	}
	for in, want := range cases {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"` + in + `","message":{"role":"assistant","content":"hi"}}]}`))
		}))
		client := newTestClient(server.URL, "", "", config.NewLogger(config.LevelError))
		resp, err := client.Chat(context.Background(), llm.ChatRequest{Model: "m"}, nil)
		if err != nil {
			server.Close()
			t.Fatal(err)
		}
		if resp.DoneReason != want {
			t.Fatalf("finish_reason %q => %q, want %q", in, resp.DoneReason, want)
		}
		server.Close()
	}
}
