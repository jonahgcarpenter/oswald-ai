package agent

import (
	"context"
	"testing"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm"
	"github.com/jonahgcarpenter/oswald-ai/internal/tools/governance"
	"github.com/jonahgcarpenter/oswald-ai/internal/tools/registry"
)

func newFinishClockRegistry(t *testing.T) *registry.Registry {
	t.Helper()
	reg := registry.New(config.NewLogger(config.LevelError))
	if err := registerTestTool(t, reg, testToolSpec{Name: "test.clock", Schema: &llm.ToolParameters{Type: "object"}}, testToolPolicy(), func(context.Context, map[string]interface{}) (governance.Result, error) {
		return productiveResult("twelve"), nil
	}); err != nil {
		t.Fatal(err)
	}
	return reg
}

func TestLengthContinuationConcatenates(t *testing.T) {
	chat := &fakeChatter{responses: []*llm.ChatResponse{
		{Model: "test-model", DoneReason: "length", Message: llm.ChatMessage{Role: "assistant", Content: "partial "}},
		{Model: "test-model", DoneReason: "stop", Message: llm.ChatMessage{Role: "assistant", Content: "continued"}},
	}}
	a, _ := newTestAgent(t, chat, nil, nil)
	resp, err := a.Process(context.Background(), Request{Principal: statelessPrincipal(), Prompt: "hi", Stateless: true})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Response != "partial continued" {
		t.Fatalf("response %q, want concatenated", resp.Response)
	}
	if resp.FinishReason != "" {
		t.Fatalf("finish reason %q, want empty (recovered stop)", resp.FinishReason)
	}
	if resp.Truncated {
		t.Fatal("recovered continuation should not be truncated")
	}
	if len(chat.requests) != 2 {
		t.Fatalf("calls=%d, want 2", len(chat.requests))
	}
}

func TestRepeatedLengthTruncates(t *testing.T) {
	chat := &fakeChatter{responses: []*llm.ChatResponse{
		{Model: "test-model", DoneReason: "length", Message: llm.ChatMessage{Role: "assistant", Content: "partial "}},
		{Model: "test-model", DoneReason: "length", Message: llm.ChatMessage{Role: "assistant", Content: "more"}},
	}}
	a, _ := newTestAgent(t, chat, nil, nil)
	resp, err := a.Process(context.Background(), Request{Principal: statelessPrincipal(), Prompt: "hi", Stateless: true})
	if err != nil {
		t.Fatal(err)
	}
	if resp.FinishReason != "length" {
		t.Fatalf("finish reason %q, want length", resp.FinishReason)
	}
	if !resp.Truncated {
		t.Fatal("repeated length must be truncated")
	}
	if resp.Response != "partial more" {
		t.Fatalf("response %q, want concatenated partials", resp.Response)
	}
}

func TestStopWithToolsStillExecutes(t *testing.T) {
	chat := &fakeChatter{responses: []*llm.ChatResponse{
		toolCallResponseWithReason("c1", "test.clock", map[string]interface{}{}, "stop"),
		{Model: "test-model", DoneReason: "stop", Message: llm.ChatMessage{Role: "assistant", Content: "done"}},
	}}
	reg := newFinishClockRegistry(t)
	a, _ := newTestAgent(t, chat, nil, reg)
	resp, err := a.Process(context.Background(), Request{Principal: statelessPrincipal(), Prompt: "hi", Stateless: true})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Response != "done" {
		t.Fatalf("response %q, want done", resp.Response)
	}
	if len(chat.requests) != 2 {
		t.Fatalf("calls=%d, want tool then text", len(chat.requests))
	}
}

func TestLengthWithToolsIgnored(t *testing.T) {
	chat := &fakeChatter{responses: []*llm.ChatResponse{
		toolCallResponseWithReason("c1", "test.clock", map[string]interface{}{}, "length"),
		{Model: "test-model", DoneReason: "stop", Message: llm.ChatMessage{Role: "assistant", Content: "recovered"}},
	}}
	reg := newFinishClockRegistry(t)
	a, _ := newTestAgent(t, chat, nil, reg)
	resp, err := a.Process(context.Background(), Request{Principal: statelessPrincipal(), Prompt: "hi", Stateless: true})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Response != "recovered" {
		t.Fatalf("response %q, want recovered (partial tools ignored)", resp.Response)
	}
}

func TestContentFilterDegraded(t *testing.T) {
	chat := &fakeChatter{responses: []*llm.ChatResponse{
		{Model: "test-model", DoneReason: "content_filter", Message: llm.ChatMessage{Role: "assistant", Content: "partial"}},
	}}
	a, _ := newTestAgent(t, chat, nil, nil)
	resp, err := a.Process(context.Background(), Request{Principal: statelessPrincipal(), Prompt: "hi", Stateless: true})
	if err != nil {
		t.Fatal(err)
	}
	if resp.FinishReason != "content_filter" {
		t.Fatalf("finish %q, want content_filter", resp.FinishReason)
	}
	if resp.Response != "partial" {
		t.Fatalf("response %q, want partial", resp.Response)
	}
}

func toolCallResponseWithReason(id, name string, args map[string]interface{}, reason string) *llm.ChatResponse {
	resp := toolCallResponse(id, name, args)
	resp.DoneReason = reason
	return resp
}
