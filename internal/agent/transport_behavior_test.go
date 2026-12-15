package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm"
	"github.com/jonahgcarpenter/oswald-ai/internal/tools/governance"
	"github.com/jonahgcarpenter/oswald-ai/internal/tools/registry"
)

func TestCommentaryPhaseStopRetriesBeforeFinalizing(t *testing.T) {
	chat := &fakeChatter{responses: []*llm.ChatResponse{
		{Model: "test-model", DoneReason: "stop", Message: llm.ChatMessage{Role: "assistant", Content: "Let me check the numbers.", Phase: "commentary"}},
		{Model: "test-model", DoneReason: "stop", Message: llm.ChatMessage{Role: "assistant", Content: "The answer is 42.", Phase: "final_answer"}},
	}}
	a, _ := newTestAgent(t, chat, nil, nil)
	resp, err := processAgent(a, "req-commentary", "discord", "discord:dm:commentary", "user-1", "Display", "question", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Response != "The answer is 42." {
		t.Fatalf("response = %q", resp.Response)
	}
	primary := primaryRequests(chat.requests)
	if len(primary) != 2 {
		t.Fatalf("calls = %d, want 2", len(primary))
	}
	last := primary[1].Messages[len(primary[1].Messages)-1]
	if last.Role != "user" || last.Content != commentaryResponseRetryPrompt {
		t.Fatalf("retry nudge = %+v", last)
	}
}

func TestInvalidToolArgumentsBecomeToolErrorResult(t *testing.T) {
	called := 0
	reg := registry.New(config.NewLogger(config.LevelError))
	if err := registerTestTool(t, reg, testToolSpec{Name: "test.lookup", Description: "Lookup"}, testToolPolicy(), func(context.Context, map[string]interface{}) (governance.Result, error) {
		called++
		return productiveResult("should not run"), nil
	}); err != nil {
		t.Fatal(err)
	}
	chat := &fakeChatter{responses: []*llm.ChatResponse{
		{Model: "test-model", DoneReason: "tool_calls", Message: llm.ChatMessage{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "bad-1", Function: llm.ToolFunction{Name: "test.lookup", Arguments: map[string]interface{}{"_raw": "{bad"}, RawArguments: "{bad"}}}}},
		{Model: "test-model", DoneReason: "stop", Message: llm.ChatMessage{Role: "assistant", Content: "recovered"}},
	}}
	a, _ := newTestAgent(t, chat, nil, reg)
	resp, err := processAgent(a, "req-invalid-args", "imessage", "session-invalid-args", "user-1", "Display", "question", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if called != 0 {
		t.Fatalf("invalid tool executed %d times", called)
	}
	if resp.Response != "recovered" {
		t.Fatalf("response = %q", resp.Response)
	}
	primary := primaryRequests(chat.requests)
	if len(primary) != 2 {
		t.Fatalf("calls = %d, want 2", len(primary))
	}
	result := toolResultByID(primary[1].Messages, "bad-1")
	if result == nil || !strings.Contains(result.Content, "invalid tool arguments") || !strings.Contains(result.Content, "not valid JSON") {
		t.Fatalf("tool result = %+v", result)
	}
}

func TestRetryableStreamErrorRetriesOnce(t *testing.T) {
	chat := &fakeChatter{outcomes: []fakeChatOutcome{
		{err: &llm.RetryableStreamError{Message: "responses stream ended without completion"}},
		{response: &llm.ChatResponse{Model: "test-model", DoneReason: "stop", Message: llm.ChatMessage{Role: "assistant", Content: "recovered"}}},
	}}
	a, _ := newTestAgent(t, chat, nil, nil)
	resp, err := processAgent(a, "req-retryable", "imessage", "session-retryable", "user-1", "Display", "question", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Response != "recovered" || resp.Error != "" {
		t.Fatalf("response = %+v", resp)
	}
	primary := primaryRequests(chat.requests)
	if len(primary) != 2 || len(primary[1].Tools) != len(primary[0].Tools) {
		t.Fatalf("retry calls = %d", len(primary))
	}
}
