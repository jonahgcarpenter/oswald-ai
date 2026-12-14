package chatgpt

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm"
)

func TestCompletedWithCallsReportsToolCalls(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: response.completed\n"))
		_, _ = w.Write([]byte("data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp-1\",\"model\":\"codex-mini\",\"status\":\"completed\",\"output\":[{\"type\":\"function_call\",\"id\":\"fc-1\",\"call_id\":\"call-1\",\"name\":\"search\",\"arguments\":\"{\\\"q\\\":\\\"x\\\"}\"}],\"usage\":{\"input_tokens\":1,\"output_tokens\":1,\"total_tokens\":2}}}\n\n"))
	}))
	defer server.Close()
	root := t.TempDir()
	store, err := NewStore(root, "sub")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := store.Save(ctx, TokenSet{AccessToken: "synthetic-access", ExpiresAt: time.Now().Add(time.Hour).Unix()}); err != nil {
		t.Fatal(err)
	}
	client, err := NewClient(server.URL, root, "sub", "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Chat(ctx, llm.ChatRequest{Model: "codex-mini", Messages: []llm.ChatMessage{{Role: "user", Content: "hi"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.DoneReason != llm.FinishToolCalls {
		t.Fatalf("done_reason=%q, want tool_calls", resp.DoneReason)
	}
}

func TestIncompleteLengthMaps(t *testing.T) {
	for _, kind := range []string{"max_output_tokens", "MAX_OUTPUT_TOKENS", "length"} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("event: response.completed\n"))
			_, _ = w.Write([]byte("data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp-1\",\"model\":\"codex-mini\",\"status\":\"incomplete\",\"incomplete_details\":{\"type\":\"" + kind + "\"},\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"partial\"}]}],\"usage\":{}}}\n\n"))
		}))
		root := t.TempDir()
		store, _ := NewStore(root, "sub")
		ctx := context.Background()
		_ = store.Save(ctx, TokenSet{AccessToken: "synthetic-access", ExpiresAt: time.Now().Add(time.Hour).Unix()})
		client, _ := NewClient(server.URL, root, "sub", "", nil, nil)
		resp, err := client.Chat(ctx, llm.ChatRequest{Model: "codex-mini", Messages: []llm.ChatMessage{{Role: "user", Content: "hi"}}}, nil)
		server.Close()
		if err != nil {
			t.Fatal(err)
		}
		if resp.DoneReason != llm.FinishLength {
			t.Fatalf("kind %q => %q, want length", kind, resp.DoneReason)
		}
	}
}
