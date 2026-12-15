package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm"
)

func newResponsesTestClient(handler http.HandlerFunc) (*ResponsesClient, *httptest.Server) {
	server := httptest.NewServer(handler)
	client := NewResponsesClient(server.URL, "synthetic-key", "", config.NewLogger(config.LevelError))
	client.HTTPClient = server.Client()
	return client, server
}

func TestResponsesClientMapsRequestAndNonStreamingResponse(t *testing.T) {
	var got map[string]any
	client, server := newResponsesTestClient(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" || r.Method != http.MethodPost {
			t.Fatalf("request = %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer synthetic-key" {
			t.Fatalf("auth header = %q", r.Header.Get("Authorization"))
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(w, `{"id":"resp-1","model":"muse-test","status":"completed","output":[{"type":"message","id":"msg-final","phase":"final_answer","content":[{"type":"output_text","text":"Final answer"}]}],"usage":{"input_tokens":1000,"output_tokens":200,"total_tokens":1200,"input_tokens_details":{"cached_tokens":400},"output_tokens_details":{"reasoning_tokens":45}}}`)
	})
	defer server.Close()

	resp, err := client.Chat(context.Background(), llm.ChatRequest{
		Model: "muse-test",
		Messages: []llm.ChatMessage{
			{Role: "system", Content: "system rules"},
			{Role: "user", Content: "hello"},
			{Role: "assistant", Content: "Checking.", Phase: "commentary", ToolCalls: []llm.ToolCall{{ID: "call_1", Function: llm.ToolFunction{Name: "shell", RawArguments: `{"cmd":"date"}`}}}},
			{Role: "tool", ToolCallID: "call_1", ToolName: "shell", Content: "today"},
		},
		Tools:      []llm.Tool{{Type: "function", Function: llm.ToolDefinition{Name: "shell", Description: "run", Parameters: llm.ToolParameters{Type: "object"}}}},
		ToolChoice: llm.ToolChoiceRequired,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got["model"] != "muse-test" || got["instructions"] != "system rules" || got["stream"] != false || got["store"] != false {
		t.Fatalf("request body = %#v", got)
	}
	input, _ := got["input"].([]any)
	if len(input) != 4 {
		t.Fatalf("input = %#v", got["input"])
	}
	assistantItem, _ := input[1].(map[string]any)
	if assistantItem["role"] != "assistant" || assistantItem["phase"] != "commentary" {
		t.Fatalf("assistant history missing phase: %#v", assistantItem)
	}
	callItem, _ := input[2].(map[string]any)
	if callItem["type"] != "function_call" || callItem["call_id"] != "call_1" || callItem["name"] != "shell" {
		t.Fatalf("function call history = %#v", callItem)
	}
	toolItem, _ := input[3].(map[string]any)
	if toolItem["type"] != "function_call_output" || toolItem["call_id"] != "call_1" || toolItem["output"] != "today" {
		t.Fatalf("tool result history = %#v", toolItem)
	}
	if resp.Message.Content != "Final answer" || resp.Message.Phase != "final_answer" || resp.DoneReason != "stop" {
		t.Fatalf("response = %+v", resp)
	}
	if resp.PromptTokens != 1000 || resp.CompletionTokens != 200 || resp.CacheReadTokens != 400 || resp.ReasoningTokens != 45 || !resp.UsageReported || !resp.UsageComplete {
		t.Fatalf("response usage = %+v", resp)
	}
}

func TestResponsesClientStreamsCommentaryPhaseAndToolCall(t *testing.T) {
	client, server := newResponsesTestClient(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, `data: {"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"msg-1","phase":"commentary"}}`+"\n\n")
		_, _ = io.WriteString(w, `data: {"type":"response.output_text.delta","item_id":"msg-1","delta":"Checking."}`+"\n\n")
		_, _ = io.WriteString(w, `data: {"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","id":"fc-1","call_id":"call_1","name":"shell","arguments":""}}`+"\n\n")
		_, _ = io.WriteString(w, `data: {"type":"response.function_call_arguments.delta","item_id":"fc-1","delta":"{\"cmd\":\"date\"}"}`+"\n\n")
		_, _ = io.WriteString(w, `data: {"type":"response.completed","response":{"id":"resp-1","model":"muse-test","status":"completed","output":[{"type":"message","id":"msg-1","phase":"commentary","content":[{"type":"output_text","text":"Checking."}]},{"type":"function_call","id":"fc-1","call_id":"call_1","name":"shell","arguments":"{\"cmd\":\"date\"}"}],"usage":{"input_tokens":100,"output_tokens":20,"total_tokens":120,"input_tokens_details":{"cached_tokens":10},"output_tokens_details":{"reasoning_tokens":4}}}}`+"\n\n")
	})
	defer server.Close()
	var phases []string
	resp, err := client.Chat(context.Background(), llm.ChatRequest{Model: "muse-test", Stream: true, Messages: []llm.ChatMessage{{Role: "user", Content: "hi"}}}, func(chunk llm.ChatMessage) {
		if chunk.Content != "" {
			phases = append(phases, chunk.Phase)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.DoneReason != "tool_calls" || resp.Message.Phase != "commentary" || resp.Message.Content != "Checking." {
		t.Fatalf("response = %+v", resp)
	}
	if len(resp.Message.ToolCalls) != 1 || resp.Message.ToolCalls[0].ID != "call_1" || resp.Message.ToolCalls[0].Function.Name != "shell" || resp.Message.ToolCalls[0].Function.RawArguments != `{"cmd":"date"}` || resp.Message.ToolCalls[0].Function.Arguments["cmd"] != "date" {
		t.Fatalf("tool calls = %+v", resp.Message.ToolCalls)
	}
	if len(phases) == 0 || phases[0] != "commentary" {
		t.Fatalf("stream phases = %v", phases)
	}
	if resp.PromptTokens != 100 || resp.CacheReadTokens != 10 || resp.ReasoningTokens != 4 || !resp.UsageReported || !resp.UsageComplete {
		t.Fatalf("usage = %+v", resp)
	}
}

func TestResponsesClientClassifiesCommentaryOnlyStop(t *testing.T) {
	client, server := newResponsesTestClient(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"id":"resp-1","model":"muse-test","status":"completed","output":[{"type":"message","id":"msg-1","phase":"commentary","content":[{"type":"output_text","text":"Let me compute that."}]}]}`)
	})
	defer server.Close()
	resp, err := client.Chat(context.Background(), llm.ChatRequest{Model: "muse-test", Messages: []llm.ChatMessage{{Role: "user", Content: "hi"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.DoneReason != "stop" || resp.Message.Phase != "commentary" || resp.Message.Content != "Let me compute that." {
		t.Fatalf("response = %+v", resp)
	}
}

func TestResponsesClientRetryableAndFinishErrors(t *testing.T) {
	cases := []struct {
		name string
		body string
		want func(*llm.ChatResponse, error) bool
	}{
		{
			name: "server_error",
			body: `data: {"type":"response.failed","response":{"status":"failed","error":{"code":"server_error","message":"private body"}}}` + "\n\n",
			want: func(resp *llm.ChatResponse, err error) bool {
				return resp == nil && llm.IsRetryableStreamError(err) && !strings.Contains(err.Error(), "private")
			},
		},
		{
			name: "incomplete max tokens",
			body: `data: {"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"message","id":"m","content":[{"type":"output_text","text":"partial"}]}]}}` + "\n\n",
			want: func(resp *llm.ChatResponse, err error) bool {
				return err == nil && resp.DoneReason == "length" && resp.Message.Content == "partial"
			},
		},
		{
			name: "missing identity",
			body: `data: {"type":"response.completed","response":{"status":"completed","output":[{"type":"function_call","id":"fc-1","arguments":"{}"}]}}` + "\n\n",
			want: func(resp *llm.ChatResponse, err error) bool {
				return resp == nil && llm.IsRetryableStreamError(err)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client, server := newResponsesTestClient(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, tc.body)
			})
			defer server.Close()
			resp, err := client.Chat(context.Background(), llm.ChatRequest{Model: "m", Stream: true, Messages: []llm.ChatMessage{{Role: "user", Content: "hi"}}}, nil)
			if !tc.want(resp, err) {
				t.Fatalf("resp=%+v err=%v", resp, err)
			}
		})
	}
}

func TestResponsesClientMissingIdentityErrorIsRetryable(t *testing.T) {
	client, server := newResponsesTestClient(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"status":"completed","output":[{"type":"function_call","call_id":"c1","name":"","arguments":"{}"}]}`)
	})
	defer server.Close()
	_, err := client.Chat(context.Background(), llm.ChatRequest{Model: "m", Messages: []llm.ChatMessage{{Role: "user", Content: "hi"}}}, nil)
	if !llm.IsRetryableStreamError(err) || !errors.Is(err, err) {
		t.Fatalf("err=%v", err)
	}
}

func TestChatStreamMissingToolCallNameReturnsRetryableError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"arguments":"{}"}}]}}]}`+"\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer server.Close()
	client := newTestClient(server.URL, "", "", config.NewLogger(config.LevelError))
	_, err := client.Chat(context.Background(), llm.ChatRequest{Model: "m", Stream: true}, nil)
	if !llm.IsRetryableStreamError(err) {
		t.Fatalf("err = %v, want retryable stream error", err)
	}
}
