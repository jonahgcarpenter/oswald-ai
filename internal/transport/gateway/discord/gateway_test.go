package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/agent"
	"github.com/jonahgcarpenter/oswald-ai/internal/app/commands"
	"github.com/jonahgcarpenter/oswald-ai/internal/broker"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/identity"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/profiles"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/requestctx"
	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm"
	"github.com/jonahgcarpenter/oswald-ai/internal/session/compaction/budget"
	"github.com/jonahgcarpenter/oswald-ai/internal/session/memory"
	"github.com/jonahgcarpenter/oswald-ai/internal/session/soul"
	"github.com/jonahgcarpenter/oswald-ai/internal/tools/governance"
	"github.com/jonahgcarpenter/oswald-ai/internal/tools/registry"
	gatewayruntime "github.com/jonahgcarpenter/oswald-ai/internal/transport/gateway/runtime"
	"github.com/jonahgcarpenter/oswald-ai/internal/transport/media"
	"github.com/jonahgcarpenter/oswald-ai/internal/transport/media/docache"
)

func TestDiscordWebSearchStatusReportsDegradation(t *testing.T) {
	status := discordToolStatusFor(&agent.ToolStreamPayload{
		Name: "web_search",
		WebSearch: &agent.ToolStreamSearchPayload{
			Query: "current pricing", IsDegraded: true,
			Results:             make([]agent.ToolStreamSearchResult, 5),
			UnresponsiveEngines: []string{"example-engine"},
		},
	})
	if status.completed != "Searched the web for `current pricing` (5 results, 1 unresponsive engine, limited sources)." {
		t.Fatalf("completed status = %q", status.completed)
	}
}

func TestDiscordToolStatusDurationAndFailureWording(t *testing.T) {
	tests := []struct {
		name string
		tool *agent.ToolStreamPayload
		want string
	}{
		{
			name: "web search degraded duration",
			tool: &agent.ToolStreamPayload{Name: "web_search", DurationMS: 420, WebSearch: &agent.ToolStreamSearchPayload{Query: "synthetic query", IsDegraded: true}},
			want: "Searched the web for `synthetic query` (0 results, limited sources) in 420ms.",
		},
		{
			name: "web search failed seconds",
			tool: &agent.ToolStreamPayload{Name: "web_search", DurationMS: 1200, WebSearch: &agent.ToolStreamSearchPayload{Query: "synthetic query"}},
			want: "Web search failed for `synthetic query` in 1.2s.",
		},
		{
			name: "generic completed",
			tool: &agent.ToolStreamPayload{Name: "read_file", Arguments: map[string]interface{}{"path": "notes.txt"}, DurationMS: 25},
			want: "Completed `read_file` in 25ms · `notes.txt`.",
		},
		{
			name: "generic failed long duration",
			tool: &agent.ToolStreamPayload{Name: "read_file", Arguments: map[string]interface{}{"path": "notes.txt"}, DurationMS: 12000},
			want: "Failed `read_file` in 12s · `notes.txt`.",
		},
		{
			name: "zero duration omitted",
			tool: &agent.ToolStreamPayload{Name: "read_file", Arguments: map[string]interface{}{"path": "notes.txt"}},
			want: "Completed `read_file` · `notes.txt`.",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			status := discordToolStatusFor(tc.tool)
			got := status.completed
			if strings.HasPrefix(tc.want, "Web search failed") || strings.HasPrefix(tc.want, "Failed") {
				got = status.failed
			}
			if got != tc.want {
				t.Fatalf("status = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDiscordToolCodeBlockFormats(t *testing.T) {
	tests := []struct {
		name string
		tool *agent.ToolStreamPayload
		want string
	}{
		{
			name: "terminal",
			tool: &agent.ToolStreamPayload{Name: "terminal", Arguments: map[string]interface{}{"command": "git status --short"}},
			want: "Running `terminal`...\n\n```bash\ngit status --short\n```",
		},
		{
			name: "execute code",
			tool: &agent.ToolStreamPayload{Name: "execute_code", Arguments: map[string]interface{}{"code": "print(sum(range(3)))"}},
			want: "Running `execute_code`...\n\n```python\nprint(sum(range(3)))\n```",
		},
		{
			name: "patch",
			tool: &agent.ToolStreamPayload{Name: "patch", Arguments: map[string]interface{}{
				"path": "notes/example.txt", "old_string": "old line", "new_string": "new line",
			}},
			want: "Running `patch` · `notes/example.txt`...\n\n```diff\n-old line\n+new line\n```",
		},
		{
			name: "write file preview",
			tool: &agent.ToolStreamPayload{Name: "write_file", Arguments: map[string]interface{}{
				"path": "notes/example.md", "content": "# Example\n\nBody",
			}},
			want: "Running `write_file` · `notes/example.md` · 3 lines · 15 bytes...\n\n```markdown\n# Example\n\nBody\n```",
		},
		{
			name: "vision question quote",
			tool: &agent.ToolStreamPayload{Name: "vision_analyze", Arguments: map[string]interface{}{
				"question": "What colour is the car?", "source_label": "example.com/photo.jpg",
			}},
			want: "Running `vision_analyze` · `example.com/photo.jpg`...\n\n> What colour is the car?",
		},
		{
			name: "image prompt quote",
			tool: &agent.ToolStreamPayload{Name: "image_generate", Arguments: map[string]interface{}{
				"prompt": "A watercolor lighthouse at dawn", "aspect_ratio": "landscape", "source_label": "example.com/input.jpg",
			}},
			want: "Running `image_generate` · landscape · source `example.com/input.jpg`...\n\n> A watercolor lighthouse at dawn",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			status := discordToolStatusFor(tc.tool)
			if got := status.render(); got != tc.want {
				t.Fatalf("render = %q, want %q", got, tc.want)
			}
			status.done = true
			got := status.render()
			if !strings.Contains(got, "\n\n```") && !strings.Contains(got, "\n\n> ") {
				t.Fatalf("completed render lost body: %q", got)
			}
			if !strings.Contains(got, "Completed `") {
				t.Fatalf("completed render = %q", got)
			}
		})
	}
}

func TestDiscordToolCodeBlockLimitsAndFences(t *testing.T) {
	long := discordToolStatusFor(&agent.ToolStreamPayload{
		Name:      "terminal",
		Arguments: map[string]interface{}{"command": strings.Repeat("echo synthetic\n", 400)},
	})
	rendered := long.render()
	if discordContentLength(rendered) > discordToolStatusRenderLimit || !strings.Contains(rendered, "… [truncated]") || !strings.HasSuffix(rendered, "\n```") || !strings.Contains(rendered, "\n```bash\n") {
		t.Fatalf("long status did not remain a bounded code block: len=%d tail=%q", discordContentLength(rendered), rendered[max(0, len(rendered)-40):])
	}
	fenced := discordToolStatusFor(&agent.ToolStreamPayload{
		Name:      "terminal",
		Arguments: map[string]interface{}{"command": "printf '```'\necho done"},
	}).render()
	if !strings.Contains(fenced, "\n````bash\n") || !strings.HasSuffix(fenced, "\n````") {
		t.Fatalf("command backticks broke the outer fence: %q", fenced)
	}
	preview := discordToolStatusFor(&agent.ToolStreamPayload{
		Name:      "write_file",
		Arguments: map[string]interface{}{"path": "notes/example.go", "content": strings.Repeat("line\n", 30)},
	}).render()
	if !strings.Contains(preview, "\n```go\n") || !strings.Contains(preview, "… [truncated]") || strings.Count(preview, "\nline") > 24 {
		t.Fatalf("write_file preview not bounded: %q", preview)
	}
	inline := discordToolStatusFor(&agent.ToolStreamPayload{Name: "read_file", Arguments: map[string]interface{}{"path": "notes.txt"}}).render()
	if strings.Contains(inline, "```") || inline != "Running `read_file` · `notes.txt`..." {
		t.Fatalf("non-block tool changed format: %q", inline)
	}
	console := discordToolStatusFor(&agent.ToolStreamPayload{Name: "browser_console", Arguments: map[string]interface{}{"expression": "document.title"}}).render()
	if console != "Running `browser_console` with expression=\"document.title\"..." {
		t.Fatalf("browser_console lost inline format: %q", console)
	}
}

func TestDiscordToolDisplayModesAndMarkdown(t *testing.T) {
	terminal := &agent.ToolStreamPayload{Name: "terminal", Arguments: map[string]interface{}{"command": "git status --short"}}
	minimal := discordToolStatusFor(terminal, config.DiscordToolDisplayMinimal).render()
	if minimal != "Running `terminal`..." {
		t.Fatalf("minimal terminal = %q", minimal)
	}
	minimalSearch := discordToolStatusFor(&agent.ToolStreamPayload{
		Name: "web_search", DurationMS: 420, WebSearch: &agent.ToolStreamSearchPayload{Query: "synthetic", IsDegraded: true},
	}, config.DiscordToolDisplayMinimal)
	if minimalSearch.completed != "Completed `web_search` with limited sources in 420ms." {
		t.Fatalf("minimal web search = %q", minimalSearch.completed)
	}
	full := discordToolStatusFor(terminal, config.DiscordToolDisplayFull).render()
	if full != "Running `terminal`...\n\n```bash\ngit status --short\n```" {
		t.Fatalf("full terminal = %q", full)
	}
	longContent := strings.Repeat("A full memory sentence. ", 12)
	status := discordToolStatusFor(&agent.ToolStreamPayload{Name: "memory", Arguments: map[string]interface{}{
		"action": "add", "target": "user", "content": longContent,
	}})
	rendered := status.render()
	if !strings.Contains(rendered, "Running `memory` · target `user`...") || !strings.Contains(rendered, "**Add**\n"+strings.TrimSpace(longContent)) {
		t.Fatalf("memory content not shown in full: %q", rendered)
	}
	vault := discordToolStatusFor(&agent.ToolStreamPayload{Name: "browser_vault_save_login", Arguments: map[string]interface{}{"identifier": "alice@example.com"}})
	if vault.render() != "Running `browser_vault_save_login`..." {
		t.Fatalf("vault exposed arguments: %q", vault.render())
	}
	nested := discordToolStatusFor(&agent.ToolStreamPayload{Name: "mcp__example__create", Arguments: map[string]interface{}{
		"owner": "acme", "title": "Crash on login", "options": map[string]interface{}{"assignee": "alice"},
	}}).render()
	if nested != "Running `mcp__example__create` · options.assignee `alice` · owner `acme` · title \"Crash on login\"..." {
		t.Fatalf("nested MCP metadata = %q", nested)
	}
}

func TestDiscordStreamHonorsMinimalProfileDisplay(t *testing.T) {
	rest := newFakeDiscordREST(t)
	defer rest.server.Close()
	dg := &Gateway{
		Token: "token", APIBaseURL: rest.server.URL, Log: config.NewLogger(config.LevelError),
		replyIndex: make(map[string]replyContext),
		ToolDisplayForProfile: func(profile string) config.DiscordToolDisplay {
			if profile == "alice" {
				return config.DiscordToolDisplayMinimal
			}
			return config.DiscordToolDisplayFull
		},
	}
	r := newRuntimeResponder(dg, "req-1", "channel-1", "message-1", "discord:dm:123", "123")
	r.profile = "alice"
	r.stream.editInterval = 5 * time.Millisecond
	r.Stream(agent.StreamChunk{Type: agent.ChunkThinking, Text: "processing"})
	waitForDiscordMessages(t, rest, 1)
	r.Stream(agent.StreamChunk{Type: agent.ChunkToolCall, Tool: &agent.ToolStreamPayload{Name: "terminal", Arguments: map[string]interface{}{"command": "git status --short"}}})
	waitForDiscordEdit(t, rest, "sent-1", "Running `terminal`...")
	r.Stream(agent.StreamChunk{Type: agent.ChunkToolResult, Tool: &agent.ToolStreamPayload{Name: "terminal", Arguments: map[string]interface{}{"command": "git status --short"}, DurationMS: 25}})
	waitForDiscordEdit(t, rest, "sent-1", "Completed `terminal` in 25ms.")
	if err := r.SendAgentResponse(&agent.Response{Model: "test-model", Response: "Done."}); err != nil {
		t.Fatal(err)
	}
}

func TestDiscordToolCodeBlockFailureStatus(t *testing.T) {
	status := discordToolStatusFor(&agent.ToolStreamPayload{
		Name: "terminal", Arguments: map[string]interface{}{"command": "false"}, DurationMS: 1200, IsError: true,
	})
	status.done = true
	status.isError = true
	want := "Failed `terminal` in 1.2s.\n\n```bash\nfalse\n```"
	if got := status.render(); got != want {
		t.Fatalf("failed render = %q, want %q", got, want)
	}
}

func TestDiscordCompletionReactionDefaultsOffAndTargetsSourceMessage(t *testing.T) {
	newResponder := func(t *testing.T, rest *fakeDiscordREST, enabled bool, sourceMessageID string) *runtimeResponder {
		t.Helper()
		dg := &Gateway{
			Token: "token", APIBaseURL: rest.server.URL, Log: config.NewLogger(config.LevelError),
			replyIndex: map[string]replyContext{},
			ReactionOnCompleteForProfile: func(profile string) bool {
				return enabled && profile == "alice"
			},
		}
		r := newRuntimeResponder(dg, "req-react", "channel-1", "", "discord:dm:123", "123")
		r.profile = "alice"
		r.sourceMessageID = sourceMessageID
		return r
	}

	t.Run("disabled", func(t *testing.T) {
		rest := newFakeDiscordREST(t)
		defer rest.server.Close()
		r := newResponder(t, rest, false, "user-message-1")
		if err := r.SendAgentResponse(&agent.Response{Response: "Done."}); err != nil {
			t.Fatal(err)
		}
		if got := rest.reactionPaths(); len(got) != 0 {
			t.Fatalf("disabled reaction sent: %v", got)
		}
	})
	t.Run("enabled", func(t *testing.T) {
		rest := newFakeDiscordREST(t)
		defer rest.server.Close()
		r := newResponder(t, rest, true, "user-message-1")
		r.Stream(agent.StreamChunk{Type: agent.ChunkThinking, Text: "working"})
		if err := r.SendAgentResponse(&agent.Response{Response: "Done."}); err != nil {
			t.Fatal(err)
		}
		want := "/channels/channel-1/messages/user-message-1/reactions/%E2%9C%85/@me"
		if got := rest.reactionPaths(); len(got) != 1 || got[0] != want {
			t.Fatalf("reactions = %v, want %q", got, want)
		}
	})
	t.Run("last steer target", func(t *testing.T) {
		rest := newFakeDiscordREST(t)
		defer rest.server.Close()
		r := newResponder(t, rest, true, "user-message-1")
		r.Stream(agent.StreamChunk{Type: agent.ChunkSteer, PlatformMessageID: "steer-message-2"})
		if err := r.SendAgentResponse(&agent.Response{Response: "Revised."}); err != nil {
			t.Fatal(err)
		}
		want := "/channels/channel-1/messages/steer-message-2/reactions/%E2%9C%85/@me"
		if got := rest.reactionPaths(); len(got) != 1 || got[0] != want {
			t.Fatalf("reactions = %v, want %q", got, want)
		}
	})
	t.Run("no reaction on failure or command", func(t *testing.T) {
		rest := newFakeDiscordREST(t)
		defer rest.server.Close()
		errorResponder := newResponder(t, rest, true, "user-message-1")
		if err := errorResponder.SendAgentError("Failed."); err != nil {
			t.Fatal(err)
		}
		cancelResponder := newResponder(t, rest, true, "user-message-2")
		if err := cancelResponder.CancelAgentResponse(); err != nil {
			t.Fatal(err)
		}
		commandResponder := newResponder(t, rest, true, "user-message-3")
		if err := commandResponder.SendCommandResponse(commands.Result{Text: "Command done."}); err != nil {
			t.Fatal(err)
		}
		agentErrorResponder := newResponder(t, rest, true, "user-message-4")
		if err := agentErrorResponder.SendAgentResponse(&agent.Response{Response: "Failed.", Error: "safe error"}); err != nil {
			t.Fatal(err)
		}
		if got := rest.reactionPaths(); len(got) != 0 {
			t.Fatalf("unexpected reactions: %v", got)
		}
	})
}

func TestDiscordCompletionReactionFailureDoesNotFailDelivery(t *testing.T) {
	var messages, reactions int
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodPut && strings.Contains(r.URL.Path, "/reactions/"):
			reactions++
			w.WriteHeader(http.StatusForbidden)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/messages"):
			messages++
			_, _ = w.Write([]byte(`{"id":"sent-1"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	dg := &Gateway{
		Token: "token", APIBaseURL: server.URL, Log: config.NewLogger(config.LevelError),
		replyIndex:                   map[string]replyContext{},
		ReactionOnCompleteForProfile: func(string) bool { return true },
	}
	r := newRuntimeResponder(dg, "req-react-fail", "channel-1", "", "discord:dm:123", "123")
	r.profile = "alice"
	r.sourceMessageID = "user-message-1"
	if err := r.SendAgentResponse(&agent.Response{Response: "Delivered."}); err != nil {
		t.Fatalf("reaction failure broke delivery: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if messages != 1 || reactions != 1 {
		t.Fatalf("messages=%d reactions=%d, want 1 and 1", messages, reactions)
	}
}

func TestDiscordHandleDirectMessageSendsReply(t *testing.T) {
	rest := newFakeDiscordREST(t)
	dg, b, chat := newDiscordTestGateway(t, rest.server.URL)
	defer b.Shutdown()
	defer rest.server.Close()

	dg.handleMessage(discordMessage("msg-1", "channel-1", "", "123", "Alice", "hello discord"))

	primary := primaryDiscordRequests(chat.requests)
	if len(primary) != 1 {
		t.Fatalf("expected one LLM request, got %d", len(primary))
	}
	if len(primary[0].Messages) != 2 || primary[0].Messages[0].Role != "system" || primary[0].Messages[1].Role != "user" {
		t.Fatalf("expected system policy and current user prompt without file context, got %+v", primary[0].Messages)
	}
	last := primary[0].Messages[len(primary[0].Messages)-1]
	if last.Content != "hello discord" {
		t.Fatalf("unexpected prompt %q", last.Content)
	}
	if rest.lastMessageContent() != "discord response" || len(rest.editedMessages()) != 0 {
		t.Fatalf("unexpected lifecycle delivery: sent=%+v edited=%+v", rest.sentMessages(), rest.editedMessages())
	}
	if _, ok := dg.lookupReply("sent-1"); !ok {
		t.Fatal("expected sent bot reply remembered")
	}
	principal := chat.lastPrincipal()
	if principal.CanonicalUserID == "" || principal.Gateway != "discord" || principal.ExternalID != "123" || principal.Assurance != identity.AssuranceDiscordGateway {
		t.Fatalf("unexpected principal: %+v", principal)
	}
}

func TestDiscordHandleDirectMessageStreamsAndFinalizesReply(t *testing.T) {
	rest := newFakeDiscordREST(t)
	dg, b, chat := newDiscordTestGateway(t, rest.server.URL)
	defer b.Shutdown()
	defer rest.server.Close()
	const responseText = "A streamed Discord response that is long enough to display."
	chat.streamChunks = []llm.ChatMessage{{Content: responseText}}
	chat.response = responseText

	dg.handleMessage(discordMessage("msg-1", "channel-1", "", "123", "Alice", "hello discord"))

	primary := primaryDiscordRequests(chat.requests)
	if len(primary) != 1 || !primary[0].Stream {
		t.Fatalf("expected one streaming LLM request, got %+v", primary)
	}
	sent := rest.sentMessages()
	edited := rest.editedMessages()
	if len(sent) != 1 || sent[0]["content"] != discordWorkingStatus {
		t.Fatalf("unexpected progressive sends: %+v", sent)
	}
	if len(edited) != 1 || edited[0]["content"] != responseText {
		t.Fatalf("unexpected final edits: %+v", edited)
	}
	ctx, ok := dg.lookupReply("sent-1")
	if !ok || ctx.Text != responseText {
		t.Fatalf("final reply context not recorded: %+v, %t", ctx, ok)
	}
}

func TestDiscordStreamShowsCompactToolProgress(t *testing.T) {
	rest := newFakeDiscordREST(t)
	defer rest.server.Close()
	dg := &Gateway{Token: "token", APIBaseURL: rest.server.URL, Log: config.NewLogger(config.LevelError), replyIndex: make(map[string]replyContext)}
	r := newRuntimeResponder(dg, "req-1", "channel-1", "message-1", "discord:dm:123", "123")
	r.stream.editInterval = 5 * time.Millisecond

	r.Stream(agent.StreamChunk{Type: agent.ChunkThinking, Text: "private reasoning"})
	r.Stream(agent.StreamChunk{Type: agent.ChunkToolCall, Tool: &agent.ToolStreamPayload{Name: "web_search", Arguments: map[string]interface{}{"query": "secret query", "authorization": "Bearer private-token"}}})
	waitForDiscordEdit(t, rest, "sent-1", "Searching the web for `secret query`...")
	r.Stream(agent.StreamChunk{Type: agent.ChunkToolResult, Tool: &agent.ToolStreamPayload{Name: "web_search", Arguments: map[string]interface{}{"query": "secret query"}, ResultText: "private result", DurationMS: 420}})
	waitForDiscordEdit(t, rest, "sent-1", "Searched the web for `secret query` in 420ms.")
	r.Stream(agent.StreamChunk{Type: agent.ChunkThinking, Text: "post tool reasoning"})
	waitForDiscordEdit(t, rest, "sent-1", discordWorkingStatus)
	r.Stream(agent.StreamChunk{Type: agent.ChunkContent, Text: "The final streamed response is now arriving."})
	if err := r.SendAgentResponse(&agent.Response{Model: "test-model", Response: "The final answer."}); err != nil {
		t.Fatal(err)
	}

	sent := rest.sentMessages()
	edited := rest.editedMessages()
	if len(sent) != 1 || sent[0]["content"] != discordWorkingStatus {
		t.Fatalf("expected one lifecycle message, got %+v", sent)
	}
	if len(edited) < 4 || edited[len(edited)-1]["content"] != "The final answer." {
		t.Fatalf("unexpected stream edits: %+v", edited)
	}
	serialized, _ := json.Marshal(struct {
		Sent   []map[string]interface{}
		Edited []map[string]interface{}
	}{sent, edited})
	if strings.Contains(string(serialized), "private reasoning") || !strings.Contains(string(serialized), "secret query") || strings.Contains(string(serialized), "private result") || strings.Contains(string(serialized), "private-token") {
		t.Fatalf("unexpected lifecycle data exposure: %s", serialized)
	}
}

func TestDiscordStreamPreservesMultilineStatus(t *testing.T) {
	rest := newFakeDiscordREST(t)
	defer rest.server.Close()
	dg := &Gateway{Token: "token", APIBaseURL: rest.server.URL, Log: config.NewLogger(config.LevelError), replyIndex: make(map[string]replyContext)}
	r := newRuntimeResponder(dg, "req-1", "channel-1", "message-1", "discord:dm:123", "123")
	ask := "**Security review \u2014 decision needed** (decode-pipe to shell). Full command:\n```bash\ncat cache/scratch/payload.b64 | base64 -d | sh\n```\nReply `/approve` to run it exactly as shown."
	r.Stream(agent.StreamChunk{Type: agent.ChunkStatus, Text: ask})
	if err := r.SendAgentResponse(&agent.Response{Model: "test-model", Response: "The final answer."}); err != nil {
		t.Fatal(err)
	}
	sent := rest.sentMessages()
	if len(sent) != 1 || !strings.Contains(sent[0]["content"].(string), "```bash\ncat cache/scratch/payload.b64") {
		t.Fatalf("multiline status flattened: %+v", sent)
	}
	if len(rest.editedMessages()) == 0 {
		t.Fatal("status was not replaced by the final answer")
	}
}

func TestDiscordPinnedNoticeSurvivesTurn(t *testing.T) {
	rest := newFakeDiscordREST(t)
	defer rest.server.Close()
	dg := &Gateway{Token: "token", APIBaseURL: rest.server.URL, Log: config.NewLogger(config.LevelError), replyIndex: make(map[string]replyContext)}
	r := newRuntimeResponder(dg, "req-1", "channel-1", "message-1", "discord:dm:123", "123")

	r.Stream(agent.StreamChunk{Type: agent.ChunkNotice, Text: "**Security review \u2014 decision needed** (x). Full command:\n```bash\ncat x | base64 -d | sh\n```"})
	r.Stream(agent.StreamChunk{Type: agent.ChunkThinking, Text: "continuing after approval"})
	if err := r.SendAgentResponse(&agent.Response{Model: "test-model", Response: "The final answer."}); err != nil {
		t.Fatal(err)
	}

	sent := rest.sentMessages()
	if len(sent) != 2 || !strings.Contains(sent[0]["content"].(string), "```bash") {
		t.Fatalf("pinned ask missing or flattened: %+v", sent)
	}
	for _, id := range rest.deletedMessageIDs() {
		if id == "sent-1" {
			t.Fatalf("pinned ask was deleted: %v", rest.deletedMessageIDs())
		}
	}
	for _, id := range rest.editedMessageIDs() {
		if id == "sent-1" {
			t.Fatalf("pinned ask was edited over: %v", rest.editedMessageIDs())
		}
	}
}

func TestDiscordStreamShowsAndReplacesCompactionStatus(t *testing.T) {
	rest := newFakeDiscordREST(t)
	defer rest.server.Close()
	dg := &Gateway{Token: "token", APIBaseURL: rest.server.URL, Log: config.NewLogger(config.LevelError), replyIndex: make(map[string]replyContext)}
	r := newRuntimeResponder(dg, "req-1", "channel-1", "message-1", "discord:dm:123", "123")
	r.stream.editInterval = 5 * time.Millisecond

	r.Stream(agent.StreamChunk{Type: agent.ChunkStatus, Text: "Compacting context..."})
	r.Stream(agent.StreamChunk{Type: agent.ChunkThinking, Text: "continuing with the compacted context"})
	waitForDiscordEdit(t, rest, "sent-1", discordWorkingStatus)
	r.Stream(agent.StreamChunk{Type: agent.ChunkContent, Text: "The answer is arriving."})
	if err := r.SendAgentResponse(&agent.Response{Model: "test-model", Response: "The final answer."}); err != nil {
		t.Fatal(err)
	}

	sent := rest.sentMessages()
	edited := rest.editedMessages()
	if len(sent) != 1 || sent[0]["content"] != "Compacting context..." {
		t.Fatalf("compaction status was not sent: %+v", sent)
	}
	if len(edited) != 2 || edited[0]["content"] != discordWorkingStatus || edited[1]["content"] != "The final answer." {
		t.Fatalf("compaction status was not replaced by lifecycle output: %+v", edited)
	}
}

func TestDiscordCancellationRemovesPartialLifecycleOutput(t *testing.T) {
	rest := newFakeDiscordREST(t)
	defer rest.server.Close()
	dg := &Gateway{Token: "token", APIBaseURL: rest.server.URL, Log: config.NewLogger(config.LevelError), replyIndex: make(map[string]replyContext)}
	r := newRuntimeResponder(dg, "req-1", "channel-1", "message-1", "discord:dm:123", "123")
	r.stream.editInterval = time.Millisecond
	r.Stream(agent.StreamChunk{Type: agent.ChunkThinking, Text: "partial reasoning"})
	deadline := time.Now().Add(time.Second)
	for len(rest.sentMessages()) == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if len(rest.sentMessages()) != 1 {
		t.Fatalf("partial lifecycle message was not sent: %+v", rest.sentMessages())
	}
	if err := r.CancelAgentResponse(); err != nil {
		t.Fatal(err)
	}
	deleted := rest.deletedMessageIDs()
	if len(deleted) != 1 || deleted[0] != "sent-1" {
		t.Fatalf("deleted lifecycle messages = %v", deleted)
	}
	r.Stream(agent.StreamChunk{Type: agent.ChunkContent, Text: "late content"})
}

func TestDiscordSteerBoundarySealsPreviewAndStartsNewMessage(t *testing.T) {
	rest := newFakeDiscordREST(t)
	defer rest.server.Close()
	dg := &Gateway{Token: "token", APIBaseURL: rest.server.URL, Log: config.NewLogger(config.LevelError), replyIndex: make(map[string]replyContext)}
	r := newRuntimeResponder(dg, "req-1", "channel-1", "message-1", "discord:dm:123", "123")

	r.Stream(agent.StreamChunk{Type: agent.ChunkContent, Text: "first draft"})
	r.Stream(agent.StreamChunk{Type: agent.ChunkSteer})
	r.Stream(agent.StreamChunk{Type: agent.ChunkContent, Text: "revised answer"})
	if err := r.SendAgentResponse(&agent.Response{Model: "test-model", Response: "revised answer"}); err != nil {
		t.Fatal(err)
	}

	sent := rest.sentMessages()
	if len(sent) != 2 || sent[0]["content"] != discordWorkingStatus || sent[1]["content"] != discordWorkingStatus {
		t.Fatalf("unexpected sent messages: %+v", sent)
	}
	edited := rest.editedMessages()
	ids := rest.editedMessageIDs()
	if len(edited) != 2 || ids[0] != "sent-1" || edited[0]["content"] != discordSteerStatus || ids[1] != "sent-2" || edited[1]["content"] != "revised answer" {
		t.Fatalf("unexpected edits: ids=%v edited=%+v", ids, edited)
	}
	if deleted := rest.deletedMessageIDs(); len(deleted) != 0 {
		t.Fatalf("steer boundary deleted messages: %v", deleted)
	}
	if ctx, ok := dg.lookupReply("sent-1"); !ok || ctx.Text != discordSteerStatus {
		t.Fatalf("sealed status reply context=%+v found=%t", ctx, ok)
	}
	if ctx, ok := dg.lookupReply("sent-2"); !ok || ctx.Text != "revised answer" {
		t.Fatalf("final reply context=%+v found=%t", ctx, ok)
	}
}

func TestDiscordSteerBoundaryHandlesMultipleSteers(t *testing.T) {
	rest := newFakeDiscordREST(t)
	defer rest.server.Close()
	dg := &Gateway{Token: "token", APIBaseURL: rest.server.URL, Log: config.NewLogger(config.LevelError), replyIndex: make(map[string]replyContext)}
	r := newRuntimeResponder(dg, "req-1", "channel-1", "message-1", "discord:dm:123", "123")

	r.Stream(agent.StreamChunk{Type: agent.ChunkContent, Text: "first"})
	r.Stream(agent.StreamChunk{Type: agent.ChunkSteer})
	r.Stream(agent.StreamChunk{Type: agent.ChunkContent, Text: "second"})
	r.Stream(agent.StreamChunk{Type: agent.ChunkSteer})
	r.Stream(agent.StreamChunk{Type: agent.ChunkContent, Text: "third"})
	if err := r.SendAgentResponse(&agent.Response{Model: "test-model", Response: "third"}); err != nil {
		t.Fatal(err)
	}

	if sent := rest.sentMessages(); len(sent) != 3 {
		t.Fatalf("sent messages=%d, want 3: %+v", len(sent), sent)
	}
	edited := rest.editedMessages()
	ids := rest.editedMessageIDs()
	if len(edited) != 3 ||
		ids[0] != "sent-1" || edited[0]["content"] != discordSteerStatus ||
		ids[1] != "sent-2" || edited[1]["content"] != discordSteerStatus ||
		ids[2] != "sent-3" || edited[2]["content"] != "third" {
		t.Fatalf("unexpected edits: ids=%v edited=%+v", ids, edited)
	}
}

func TestDiscordNoticeBoundarySealsProgressAndStartsBelowNotice(t *testing.T) {
	rest := newFakeDiscordREST(t)
	defer rest.server.Close()
	dg := &Gateway{Token: "token", APIBaseURL: rest.server.URL, Log: config.NewLogger(config.LevelError), replyIndex: make(map[string]replyContext)}
	r := newRuntimeResponder(dg, "req-1", "channel-1", "message-1", "discord:dm:123", "123")

	r.Stream(agent.StreamChunk{Type: agent.ChunkContent, Text: "first draft"})
	r.Stream(agent.StreamChunk{Type: agent.ChunkNotice, Text: "Approval needed"})
	r.Stream(agent.StreamChunk{Type: agent.ChunkContent, Text: "final answer"})
	if err := r.SendAgentResponse(&agent.Response{Model: "test-model", Response: "final answer"}); err != nil {
		t.Fatal(err)
	}

	sent := rest.sentMessages()
	if len(sent) != 3 || sent[0]["content"] != discordWorkingStatus || sent[1]["content"] != "Approval needed" || sent[2]["content"] != discordWorkingStatus {
		t.Fatalf("unexpected sent messages: %+v", sent)
	}
	edited := rest.editedMessages()
	ids := rest.editedMessageIDs()
	if len(edited) != 2 || ids[0] != "sent-1" || edited[0]["content"] != discordWaitingStatus || ids[1] != "sent-3" || edited[1]["content"] != "final answer" {
		t.Fatalf("unexpected edits: ids=%v edited=%+v", ids, edited)
	}
	if deleted := rest.deletedMessageIDs(); len(deleted) != 0 {
		t.Fatalf("notice boundary deleted messages: %v", deleted)
	}
	if ctx, ok := dg.lookupReply("sent-1"); !ok || ctx.Text != discordWaitingStatus {
		t.Fatalf("sealed status reply context=%+v found=%t", ctx, ok)
	}
	if ctx, ok := dg.lookupReply("sent-2"); !ok || ctx.Text != "Approval needed" {
		t.Fatalf("pinned notice reply context=%+v found=%t", ctx, ok)
	}
	if ctx, ok := dg.lookupReply("sent-3"); !ok || ctx.Text != "final answer" {
		t.Fatalf("final reply context=%+v found=%t", ctx, ok)
	}
}

func TestDiscordSteerBoundaryWithoutActiveMessage(t *testing.T) {
	rest := newFakeDiscordREST(t)
	defer rest.server.Close()
	dg := &Gateway{Token: "token", APIBaseURL: rest.server.URL, Log: config.NewLogger(config.LevelError), replyIndex: make(map[string]replyContext)}
	r := newRuntimeResponder(dg, "req-1", "channel-1", "message-1", "discord:dm:123", "123")

	r.Stream(agent.StreamChunk{Type: agent.ChunkSteer})
	r.Stream(agent.StreamChunk{Type: agent.ChunkContent, Text: "answer"})
	if err := r.SendAgentResponse(&agent.Response{Model: "test-model", Response: "answer"}); err != nil {
		t.Fatal(err)
	}
	if sent := rest.sentMessages(); len(sent) != 1 || sent[0]["content"] != discordWorkingStatus {
		t.Fatalf("unexpected sent messages: %+v", sent)
	}
	edited := rest.editedMessages()
	if len(edited) != 1 || edited[0]["content"] != "answer" {
		t.Fatalf("unexpected edits: %+v", edited)
	}
}

func TestDiscordSteerBoundaryCancelKeepsSealedStatus(t *testing.T) {
	rest := newFakeDiscordREST(t)
	defer rest.server.Close()
	dg := &Gateway{Token: "token", APIBaseURL: rest.server.URL, Log: config.NewLogger(config.LevelError), replyIndex: make(map[string]replyContext)}
	r := newRuntimeResponder(dg, "req-1", "channel-1", "message-1", "discord:dm:123", "123")

	r.Stream(agent.StreamChunk{Type: agent.ChunkContent, Text: "first"})
	r.Stream(agent.StreamChunk{Type: agent.ChunkSteer})
	r.Stream(agent.StreamChunk{Type: agent.ChunkContent, Text: "partial"})
	if err := r.CancelAgentResponse(); err != nil {
		t.Fatal(err)
	}
	deleted := rest.deletedMessageIDs()
	if len(deleted) != 1 || deleted[0] != "sent-2" {
		t.Fatalf("deleted messages=%v, want [sent-2]", deleted)
	}
	edited := rest.editedMessages()
	if len(edited) != 1 || edited[0]["content"] != discordSteerStatus {
		t.Fatalf("unexpected edits: %+v", edited)
	}
}

func TestDiscordStreamFinalizesLongResponseAcrossMessages(t *testing.T) {
	rest := newFakeDiscordREST(t)
	defer rest.server.Close()
	dg := &Gateway{Token: "token", APIBaseURL: rest.server.URL, Log: config.NewLogger(config.LevelError), replyIndex: make(map[string]replyContext)}
	r := newRuntimeResponder(dg, "req-1", "channel-1", "message-1", "discord:dm:123", "123")
	responseText := strings.Repeat("long response text ", 260)
	r.Stream(agent.StreamChunk{Type: agent.ChunkContent, Text: responseText})
	if err := r.SendAgentResponse(&agent.Response{Model: "test-model", Response: responseText}); err != nil {
		t.Fatal(err)
	}

	chunks := splitMessage(responseText, 2000)
	sent := rest.sentMessages()
	edited := rest.editedMessages()
	if len(chunks) < 2 || len(sent) != len(chunks) || len(edited) != 1 {
		t.Fatalf("chunks=%d sent=%d edits=%d", len(chunks), len(sent), len(edited))
	}
	if edited[0]["content"] != chunks[0] {
		t.Fatalf("first final chunk mismatch: got %q want %q", edited[0]["content"], chunks[0])
	}
	for i := range chunks {
		ctx, ok := dg.lookupReply(fmt.Sprintf("sent-%d", i+1))
		if !ok || ctx.Text != chunks[i] {
			t.Fatalf("chunk %d reply context=%+v found=%t", i, ctx, ok)
		}
	}
}

func TestDiscordStreamFinalizesLongFencedCodeAcrossMessages(t *testing.T) {
	rest := newFakeDiscordREST(t)
	defer rest.server.Close()
	dg := &Gateway{Token: "token", APIBaseURL: rest.server.URL, Log: config.NewLogger(config.LevelError), replyIndex: make(map[string]replyContext)}
	r := newRuntimeResponder(dg, "req-1", "channel-1", "message-1", "discord:dm:123", "123")
	responseText := "Here is code:\n```go\n" + strings.Repeat("fmt.Println(\"hello\")\n", 200) + "```\nDone."
	r.Stream(agent.StreamChunk{Type: agent.ChunkContent, Text: responseText})
	if err := r.SendAgentResponse(&agent.Response{Model: "test-model", Response: responseText}); err != nil {
		t.Fatal(err)
	}
	chunks := splitMessage(responseText, 2000)
	if len(chunks) < 2 {
		t.Fatalf("expected a multi-chunk response, got %d", len(chunks))
	}
	for i, chunk := range chunks {
		if discordContentLength(chunk) > 2000 || strings.Count(chunk, "```")%2 != 0 {
			t.Fatalf("chunk %d is unbalanced or oversized: units=%d text=%q", i, discordContentLength(chunk), chunk)
		}
		ctx, ok := dg.lookupReply(fmt.Sprintf("sent-%d", i+1))
		if !ok || ctx.Text != chunk {
			t.Fatalf("chunk %d reply context=%+v found=%t", i, ctx, ok)
		}
	}
}

func TestDiscordFastResponseSkipsIntermediatePreviewEdits(t *testing.T) {
	rest := newFakeDiscordREST(t)
	defer rest.server.Close()
	dg := &Gateway{Token: "token", APIBaseURL: rest.server.URL, Log: config.NewLogger(config.LevelError), replyIndex: make(map[string]replyContext)}
	r := newRuntimeResponder(dg, "req-1", "channel-1", "message-1", "discord:dm:123", "123")
	r.stream.editInterval = time.Hour

	r.Stream(agent.StreamChunk{Type: agent.ChunkContent, Text: "first draft"})
	r.Stream(agent.StreamChunk{Type: agent.ChunkContent, Text: " more"})
	if err := r.SendAgentResponse(&agent.Response{Model: "test-model", Response: "first draft more"}); err != nil {
		t.Fatal(err)
	}
	sent := rest.sentMessages()
	if len(sent) != 1 || sent[0]["content"] != discordWorkingStatus {
		t.Fatalf("unexpected sent messages: %+v", sent)
	}
	edited := rest.editedMessages()
	if len(edited) != 1 || edited[0]["content"] != "first draft more" {
		t.Fatalf("fast response emitted intermediate edits: %+v", edited)
	}
}

func TestDiscordSlowResponseShowsDelayedCoarsePreview(t *testing.T) {
	rest := newFakeDiscordREST(t)
	defer rest.server.Close()
	dg := &Gateway{Token: "token", APIBaseURL: rest.server.URL, Log: config.NewLogger(config.LevelError), replyIndex: make(map[string]replyContext)}
	r := newRuntimeResponder(dg, "req-1", "channel-1", "message-1", "discord:dm:123", "123")
	r.stream.editInterval = 5 * time.Millisecond
	r.stream.previewDelay = 15 * time.Millisecond
	r.stream.previewInterval = time.Hour

	streamed := strings.Repeat("a", 2000) + "tail"
	r.Stream(agent.StreamChunk{Type: agent.ChunkContent, Text: streamed})
	waitForDiscordEdit(t, rest, "sent-1", discordPreviewText(streamed))
	if sent := rest.sentMessages(); len(sent) != 1 || sent[0]["content"] != discordWorkingStatus {
		t.Fatalf("preview created continuation messages before final: %+v", sent)
	}
	updated := streamed + " updated"
	r.Stream(agent.StreamChunk{Type: agent.ChunkContent, Text: " updated"})
	time.Sleep(25 * time.Millisecond)
	if edited := rest.editedMessages(); len(edited) != 1 {
		t.Fatalf("preview updates were not throttled: %+v", edited)
	}
	if err := r.SendAgentResponse(&agent.Response{Model: "test-model", Response: updated}); err != nil {
		t.Fatal(err)
	}
	chunks := splitMessage(updated, 2000)
	if len(chunks) != 2 {
		t.Fatalf("chunk count=%d, want 2", len(chunks))
	}
	for i, chunk := range chunks {
		ctx, ok := dg.lookupReply(fmt.Sprintf("sent-%d", i+1))
		if !ok || ctx.Text != chunk {
			t.Fatalf("chunk %d reply context=%+v found=%t", i, ctx, ok)
		}
	}
}

func TestDiscordToolCallResetsDelayedPreview(t *testing.T) {
	rest := newFakeDiscordREST(t)
	defer rest.server.Close()
	dg := &Gateway{Token: "token", APIBaseURL: rest.server.URL, Log: config.NewLogger(config.LevelError), replyIndex: make(map[string]replyContext)}
	r := newRuntimeResponder(dg, "req-1", "channel-1", "message-1", "discord:dm:123", "123")
	r.stream.editInterval = 5 * time.Millisecond
	r.stream.previewDelay = 0
	r.stream.previewInterval = 0

	r.Stream(agent.StreamChunk{Type: agent.ChunkContent, Text: "partial answer"})
	waitForDiscordEdit(t, rest, "sent-1", "partial answer"+discordStreamCursor)
	r.Stream(agent.StreamChunk{Type: agent.ChunkToolCall, Tool: &agent.ToolStreamPayload{Name: "web_search"}})
	waitForDiscordEdit(t, rest, "sent-1", "Searching the web...")

	const finalText = "Final answer after the tool call."
	r.Stream(agent.StreamChunk{Type: agent.ChunkToolResult, Tool: &agent.ToolStreamPayload{Name: "web_search"}})
	r.Stream(agent.StreamChunk{Type: agent.ChunkContent, Text: finalText})
	if err := r.SendAgentResponse(&agent.Response{Model: "test-model", Response: finalText}); err != nil {
		t.Fatal(err)
	}
	if deleted := rest.deletedMessageIDs(); len(deleted) != 0 {
		t.Fatalf("tool progress deleted lifecycle messages: %v", deleted)
	}
	edited := rest.editedMessages()
	if len(edited) == 0 || edited[len(edited)-1]["content"] != finalText {
		t.Fatalf("final answer was not delivered: %+v", edited)
	}
}

func TestDiscordEditMessageRetriesRateLimit(t *testing.T) {
	attempts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if attempts == 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"retry_after":0.001}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"sent-1"}`))
	}))
	defer server.Close()
	dg := &Gateway{Token: "token", APIBaseURL: server.URL, Log: config.NewLogger(config.LevelError)}
	if err := dg.editMessage("channel-1", "sent-1", "final"); err != nil {
		t.Fatal(err)
	}
	if attempts != 2 {
		t.Fatalf("attempts=%d, want 2", attempts)
	}
}

func TestDiscordStreamRecoversPreviewAfterRateLimit(t *testing.T) {
	var mu sync.Mutex
	patches := 0
	var edited []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			_, _ = w.Write([]byte(`{"id":"sent-1"}`))
		case http.MethodPatch:
			var payload map[string]interface{}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			patches++
			attempt := patches
			mu.Unlock()
			if attempt <= 2 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"retry_after":0.01}`))
				return
			}
			mu.Lock()
			edited = append(edited, payload["content"].(string))
			mu.Unlock()
			_, _ = w.Write([]byte(`{"id":"sent-1"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	dg := &Gateway{Token: "token", APIBaseURL: server.URL, Log: config.NewLogger(config.LevelError), replyIndex: make(map[string]replyContext)}
	r := newRuntimeResponder(dg, "req-1", "channel-1", "message-1", "discord:dm:123", "123")
	r.stream.editInterval = 5 * time.Millisecond
	r.stream.previewDelay = 0
	r.stream.previewInterval = 0
	r.Stream(agent.StreamChunk{Type: agent.ChunkContent, Text: "streamed preview"})

	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		count := len(edited)
		attempts := patches
		mu.Unlock()
		if count > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("preview did not recover after rate limit; patches=%d", attempts)
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	preview := edited[0]
	mu.Unlock()
	if preview != "streamed preview"+discordStreamCursor {
		t.Fatalf("unexpected recovered preview %q", preview)
	}
	if err := r.SendAgentResponse(&agent.Response{Model: "test-model", Response: "Final answer."}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(edited) != 2 || edited[1] != "Final answer." {
		t.Fatalf("final delivery after rate limit: %q", edited)
	}
}

func TestDiscordStreamFallsBackWhenLifecycleMessageIsMissing(t *testing.T) {
	var mu sync.Mutex
	var posts []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		var payload map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatalf("decode payload: %v", err)
		}
		if r.Method == http.MethodPatch {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		mu.Lock()
		posts = append(posts, payload["content"].(string))
		id := len(posts)
		mu.Unlock()
		_, _ = fmt.Fprintf(w, `{"id":"sent-%d"}`, id)
	}))
	defer server.Close()
	dg := &Gateway{Token: "token", APIBaseURL: server.URL, Log: config.NewLogger(config.LevelError), replyIndex: make(map[string]replyContext)}
	r := newRuntimeResponder(dg, "req-1", "channel-1", "message-1", "discord:dm:123", "123")
	r.Stream(agent.StreamChunk{Type: agent.ChunkContent, Text: "A response preview that is long enough to send."})

	if err := r.SendAgentResponse(&agent.Response{Model: "test-model", Response: "The authoritative final answer."}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(posts) != 2 || posts[1] != "The authoritative final answer." {
		t.Fatalf("unexpected fallback posts: %q", posts)
	}
}

func TestDiscordStreamReportsStaleLifecycleCleanupFailure(t *testing.T) {
	postCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			postCount++
			_, _ = fmt.Fprintf(w, `{"id":"sent-%d"}`, postCount)
		case http.MethodPatch, http.MethodDelete:
			w.WriteHeader(http.StatusForbidden)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	dg := &Gateway{Token: "token", APIBaseURL: server.URL, Log: config.NewLogger(config.LevelError), replyIndex: make(map[string]replyContext)}
	r := newRuntimeResponder(dg, "req-1", "channel-1", "message-1", "discord:dm:123", "123")
	r.Stream(agent.StreamChunk{Type: agent.ChunkThinking, Text: "temporary thinking"})

	err := r.SendAgentResponse(&agent.Response{Model: "test-model", Response: "The authoritative final answer."})
	if err == nil || postCount != 1 {
		t.Fatalf("error=%v post_count=%d, want permanent error without replacement", err, postCount)
	}
}

func TestDiscordStreamReportsStaleLifecycleErrorCleanupFailure(t *testing.T) {
	postCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			postCount++
			_, _ = fmt.Fprintf(w, `{"id":"sent-%d"}`, postCount)
		case http.MethodPatch, http.MethodDelete:
			w.WriteHeader(http.StatusForbidden)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	dg := &Gateway{Token: "token", APIBaseURL: server.URL, Log: config.NewLogger(config.LevelError), replyIndex: make(map[string]replyContext)}
	r := newRuntimeResponder(dg, "req-1", "channel-1", "message-1", "discord:dm:123", "123")
	r.Stream(agent.StreamChunk{Type: agent.ChunkThinking, Text: "temporary thinking"})

	err := r.SendAgentError("Safe error response.")
	if err == nil || postCount != 1 {
		t.Fatalf("error=%v post_count=%d, want permanent error without replacement", err, postCount)
	}
}

func TestDiscordToolStatusReplacesPlaceholderThroughPhases(t *testing.T) {
	rest := newFakeDiscordREST(t)
	defer rest.server.Close()
	dg := &Gateway{Token: "token", APIBaseURL: rest.server.URL, Log: config.NewLogger(config.LevelError), replyIndex: make(map[string]replyContext)}
	r := newRuntimeResponder(dg, "req-1", "channel-1", "message-1", "discord:dm:123", "123")
	r.stream.editInterval = 5 * time.Millisecond

	r.Stream(agent.StreamChunk{Type: agent.ChunkThinking, Text: "First thinking paragraph."})
	r.Stream(agent.StreamChunk{Type: agent.ChunkToolCall, Tool: &agent.ToolStreamPayload{Name: "web_search"}})
	waitForDiscordEdit(t, rest, "sent-1", "Searching the web...")
	r.Stream(agent.StreamChunk{Type: agent.ChunkToolResult, Tool: &agent.ToolStreamPayload{Name: "web_search", DurationMS: 25}})
	waitForDiscordEdit(t, rest, "sent-1", "Searched the web in 25ms.")
	r.Stream(agent.StreamChunk{Type: agent.ChunkThinking, Text: "Second thinking paragraph."})
	waitForDiscordEdit(t, rest, "sent-1", discordWorkingStatus)
	r.Stream(agent.StreamChunk{Type: agent.ChunkContent, Text: "Authoritative content"})
	if err := r.SendAgentResponse(&agent.Response{Model: "test-model", Response: "Authoritative content complete."}); err != nil {
		t.Fatal(err)
	}

	sent := rest.sentMessages()
	if len(sent) != 1 || sent[0]["content"] != discordWorkingStatus {
		t.Fatalf("expected one lifecycle message, got %+v", sent)
	}
	edited := rest.editedMessages()
	if len(edited) < 4 || edited[len(edited)-1]["content"] != "Authoritative content complete." {
		t.Fatalf("unexpected stream edits: %+v", edited)
	}
	for _, messageID := range rest.editedMessageIDs() {
		if messageID != "sent-1" {
			t.Fatalf("edit targeted %q, want sent-1", messageID)
		}
	}
}

func TestDiscordStreamReportsFinalContinuationFailure(t *testing.T) {
	postCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			_, _ = w.Write([]byte(`{"id":"sent-1"}`))
			return
		}
		postCount++
		if postCount > 1 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(`{"id":"sent-1"}`))
	}))
	defer server.Close()
	dg := &Gateway{Token: "token", APIBaseURL: server.URL, Log: config.NewLogger(config.LevelError), replyIndex: make(map[string]replyContext)}
	r := newRuntimeResponder(dg, "req-1", "channel-1", "message-1", "discord:dm:123", "123")
	responseText := strings.Repeat("long response text ", 260)
	r.Stream(agent.StreamChunk{Type: agent.ChunkContent, Text: responseText})

	if err := r.SendAgentResponse(&agent.Response{Model: "test-model", Response: responseText}); err == nil {
		t.Fatal("expected continuation delivery failure")
	}
	first, ok := dg.lookupReply("sent-1")
	if !ok || first.Text != splitMessage(responseText, 2000)[0] {
		t.Fatalf("successful first chunk was not remembered: %+v found=%t", first, ok)
	}
}

func TestDiscordStreamRecoversFinalAnswerAfterStatusEditFailure(t *testing.T) {
	postCount := 0
	patchCount := 0
	deleteCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			postCount++
			_, _ = fmt.Fprintf(w, `{"id":"sent-%d"}`, postCount)
		case http.MethodPatch:
			patchCount++
			if patchCount <= 2 {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			_, _ = fmt.Fprintf(w, `{"id":%q}`, id)
		case http.MethodDelete:
			deleteCount++
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	dg := &Gateway{Token: "token", APIBaseURL: server.URL, Log: config.NewLogger(config.LevelError), replyIndex: make(map[string]replyContext)}
	r := newRuntimeResponder(dg, "req-1", "channel-1", "message-1", "discord:dm:123", "123")
	r.Stream(agent.StreamChunk{Type: agent.ChunkContent, Text: "A commentary preview that is long enough to send."})
	r.Stream(agent.StreamChunk{Type: agent.ChunkToolCall, Tool: &agent.ToolStreamPayload{Name: "web_search"}})
	r.Stream(agent.StreamChunk{Type: agent.ChunkToolResult, Tool: &agent.ToolStreamPayload{Name: "web_search", DurationMS: 10}})
	r.Stream(agent.StreamChunk{Type: agent.ChunkContent, Text: "The final response is long enough to preview."})
	if err := r.SendAgentResponse(&agent.Response{Model: "test-model", Response: "The final response is long enough to preview."}); err != nil {
		t.Fatal(err)
	}
	if deleteCount != 0 || postCount != 1 || patchCount != 3 {
		t.Fatalf("delete_count=%d post_count=%d patch_count=%d, want 0, 1, and 3", deleteCount, postCount, patchCount)
	}
}

func TestDiscordCommandAttachmentMultipart(t *testing.T) {
	var payloads []map[string]any
	var filenames, mimeTypes []string
	var attachmentData [][]byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/channels/channel-1/messages" {
			t.Fatalf("unexpected path %q", r.URL.Path)
		}
		var payload map[string]any
		if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
			if err := r.ParseMultipartForm(commands.MaxAttachmentBytes + 4096); err != nil {
				t.Fatalf("parse multipart: %v", err)
			}
			if err := json.Unmarshal([]byte(r.FormValue("payload_json")), &payload); err != nil {
				t.Fatalf("decode payload_json: %v", err)
			}
			file, header, err := r.FormFile("files[0]")
			if err != nil {
				t.Fatalf("read file part: %v", err)
			}
			data, err := io.ReadAll(file)
			_ = file.Close()
			if err != nil {
				t.Fatal(err)
			}
			filenames = append(filenames, header.Filename)
			mimeTypes = append(mimeTypes, header.Header.Get("Content-Type"))
			attachmentData = append(attachmentData, data)
		} else {
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Fatalf("decode message payload: %v", err)
			}
		}
		payloads = append(payloads, payload)
		_, _ = w.Write([]byte(`{"id":"sent-attachment"}`))
	}))
	defer server.Close()
	dg := &Gateway{Token: "token", APIBaseURL: server.URL, Log: config.NewLogger(config.LevelError)}
	responder := newRuntimeResponder(dg, "request", "channel-1", "message-1", "session", "user")
	err := responder.SendCommandResponse(commands.Result{Text: "export ready", Attachments: []commands.Attachment{
		{Filename: "export.json.part001", MIMEType: "application/octet-stream", Data: []byte("first")},
		{Filename: "export.json.part002", MIMEType: "application/octet-stream", Data: []byte("second")},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(payloads) != 3 {
		t.Fatalf("request payload count=%d, want 3", len(payloads))
	}
	reference, _ := payloads[0]["message_reference"].(map[string]any)
	firstMetadata, _ := payloads[0]["attachments"].([]any)
	secondMetadata, _ := payloads[1]["attachments"].([]any)
	if reference["message_id"] != "message-1" || len(firstMetadata) != 1 || len(secondMetadata) != 1 || payloads[2]["content"] != "export ready" || len(filenames) != 2 || filenames[0] != "export.json.part001" || filenames[1] != "export.json.part002" || mimeTypes[0] != "application/octet-stream" || string(attachmentData[0]) != "first" || string(attachmentData[1]) != "second" {
		t.Fatalf("unexpected payloads=%+v filenames=%q mime=%q data=%q", payloads, filenames, mimeTypes, attachmentData)
	}
}

func TestDiscordCommandAttachmentProviderFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "private-content", http.StatusBadGateway)
	}))
	defer server.Close()
	dg := &Gateway{Token: "token", APIBaseURL: server.URL, Log: config.NewLogger(config.LevelError)}
	_, err := dg.sendCommandAttachment("channel-1", commands.Result{Attachments: []commands.Attachment{{
		Filename: "export.json", MIMEType: "application/json", Data: []byte("private-content"),
	}}}, "")
	if err == nil || strings.Contains(err.Error(), "private-content") {
		t.Fatalf("unexpected provider error: %v", err)
	}
}

func TestDiscordAgentResponseDeliversAttachmentBeforeFinalText(t *testing.T) {
	var calls []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
			if err := r.ParseMultipartForm(commands.MaxAttachmentBytes + 4096); err != nil {
				t.Fatal(err)
			}
			file, header, err := r.FormFile("files[0]")
			if err != nil {
				t.Fatal(err)
			}
			data, _ := io.ReadAll(file)
			_ = file.Close()
			calls = append(calls, "attachment:"+header.Filename+":"+string(data))
		} else {
			var payload map[string]interface{}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Fatal(err)
			}
			calls = append(calls, "text:"+payload["content"].(string))
		}
		_, _ = w.Write([]byte(fmt.Sprintf(`{"id":"message-%d"}`, len(calls))))
	}))
	defer server.Close()
	dg := &Gateway{Token: "token", APIBaseURL: server.URL, Log: config.NewLogger(config.LevelError), replyIndex: make(map[string]replyContext)}
	responder := newRuntimeResponder(dg, "request", "channel-1", "source-1", "session", "user")
	err := responder.SendAgentResponse(&agent.Response{Response: "generated", Attachments: []media.OutputAttachment{{Filename: "generated.png", MIMEType: "image/png", Data: []byte("image-data")}}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"attachment:generated.png:image-data", "text:generated"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls=%v want=%v", calls, want)
	}
}

func TestDiscordDefersStreamAttachmentsUntilFinalResponse(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	attachmentStarted := make(chan struct{})
	releaseAttachment := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
			if err := r.ParseMultipartForm(commands.MaxAttachmentBytes + 4096); err != nil {
				t.Error(err)
			}
			file, header, err := r.FormFile("files[0]")
			if err != nil {
				t.Error(err)
			} else {
				_ = file.Close()
			}
			mu.Lock()
			calls = append(calls, "attachment:"+header.Filename)
			mu.Unlock()
			close(attachmentStarted)
			<-releaseAttachment
		} else {
			var payload map[string]interface{}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Error(err)
			}
			mu.Lock()
			calls = append(calls, strings.ToLower(r.Method)+":"+fmt.Sprint(payload["content"]))
			mu.Unlock()
		}
		_, _ = w.Write([]byte(`{"id":"message-1"}`))
	}))
	defer server.Close()
	dg := &Gateway{Token: "token", APIBaseURL: server.URL, Log: config.NewLogger(config.LevelError), replyIndex: make(map[string]replyContext)}
	responder := newRuntimeResponder(dg, "request", "channel-1", "source-1", "session", "user")
	attachment := media.OutputAttachment{Filename: "generated.png", MIMEType: "image/png", Data: []byte("image-data")}
	streamReturned := make(chan struct{})
	go func() {
		responder.Stream(agent.StreamChunk{Type: agent.ChunkToolResult, Tool: &agent.ToolStreamPayload{Name: "image_generate"}, Attachments: []media.OutputAttachment{attachment}})
		close(streamReturned)
	}()
	<-streamReturned
	select {
	case <-attachmentStarted:
		t.Fatal("attachment uploaded before final response")
	default:
	}
	close(releaseAttachment)

	responder.Stream(agent.StreamChunk{Type: agent.ChunkContent, Text: "generated"})
	if err := responder.SendAgentResponse(&agent.Response{Response: "generated", Attachments: []media.OutputAttachment{attachment}}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	attachmentCount := 0
	finalTextIndex := -1
	for i, call := range calls {
		if strings.HasPrefix(call, "attachment:") {
			attachmentCount++
		}
		if strings.HasSuffix(call, ":generated") {
			finalTextIndex = i
		}
	}
	if attachmentCount != 1 || finalTextIndex < 0 {
		t.Fatalf("calls=%v", calls)
	}
}

func TestDiscordDoesNotRetryPermanentlyFailedFinalAttachment(t *testing.T) {
	attachmentCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
			attachmentCalls++
			http.Error(w, "provider body", http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(`{"id":"message-1"}`))
	}))
	defer server.Close()
	dg := &Gateway{Token: "token", APIBaseURL: server.URL, Log: config.NewLogger(config.LevelError), replyIndex: make(map[string]replyContext)}
	responder := newRuntimeResponder(dg, "request", "channel-1", "source-1", "session", "user")
	attachment := media.OutputAttachment{Filename: "generated.png", MIMEType: "image/png", Data: []byte("image-data")}
	responder.Stream(agent.StreamChunk{Type: agent.ChunkToolResult, Attachments: []media.OutputAttachment{attachment}})
	if err := responder.SendAgentResponse(&agent.Response{Response: "generated", Attachments: []media.OutputAttachment{attachment}}); err == nil {
		t.Fatal("attachment failure was not returned at final delivery")
	}
	if attachmentCalls != 1 {
		t.Fatalf("attachment calls=%d, want 1", attachmentCalls)
	}
}

func TestDiscordIgnoresUnmentionedGuildMessage(t *testing.T) {
	rest := newFakeDiscordREST(t)
	dg, b, chat := newDiscordTestGateway(t, rest.server.URL)
	defer b.Shutdown()
	defer rest.server.Close()

	dg.handleMessage(discordMessage("msg-1", "channel-1", "guild-1", "123", "Alice", "hello guild"))

	if len(primaryDiscordRequests(chat.requests)) != 0 {
		t.Fatalf("expected no LLM request, got %d", len(primaryDiscordRequests(chat.requests)))
	}
	if len(rest.sentMessages()) != 0 {
		t.Fatalf("expected no sent messages, got %+v", rest.sentMessages())
	}
}

func TestDiscordMentionedGuildMessageStripsMentionAndResolvesMentions(t *testing.T) {
	rest := newFakeDiscordREST(t)
	dg, b, chat := newDiscordTestGateway(t, rest.server.URL)
	defer b.Shutdown()
	defer rest.server.Close()

	msg := discordMessage("msg-1", "channel-1", "guild-1", "123", "Alice", "<@bot-1> hello <@456>")
	msg.Mentions = []struct {
		ID       string `json:"id"`
		Username string `json:"username"`
	}{{ID: "456", Username: "Bob"}}
	dg.handleMessage(msg)

	primary := primaryDiscordRequests(chat.requests)
	if len(primary) != 1 {
		t.Fatalf("expected one LLM request, got %d", len(primary))
	}
	if len(primary[0].Messages) != 2 || primary[0].Messages[0].Role != "system" || primary[0].Messages[1].Role != "user" {
		t.Fatalf("expected system policy and current user prompt without file context, got %+v", primary[0].Messages)
	}
	prompt := primary[0].Messages[len(primary[0].Messages)-1].Content
	if prompt != "hello @Bob" {
		t.Fatalf("unexpected prompt %q", prompt)
	}
}

func TestDiscordStripsOnlyLeadingBotMention(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string
	}{
		{name: "user mention", content: " <@9001> keep Oswald and <@9001> and <@456>"},
		{name: "nickname mention", content: "<@!9001> keep Oswald and <@!9001> and <@456>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rest := newFakeDiscordREST(t)
			dg, b, chat := newDiscordTestGateway(t, rest.server.URL)
			dg.BotID = "9001"
			defer b.Shutdown()
			defer rest.server.Close()

			msg := discordMessage("msg-1", "channel-1", "guild-1", "123", "Alice", tc.content)
			msg.Mentions = []struct {
				ID       string `json:"id"`
				Username string `json:"username"`
			}{{ID: "9001", Username: "Oswald"}, {ID: "456", Username: "Bob"}}
			dg.handleMessage(msg)

			primary := primaryDiscordRequests(chat.requests)
			if len(primary) != 1 {
				t.Fatalf("expected one LLM request, got %d", len(primary))
			}
			prompt := primary[0].Messages[len(primary[0].Messages)-1].Content
			if prompt != "keep Oswald and @Oswald and @Bob" {
				t.Fatalf("unexpected prompt %q", prompt)
			}
		})
	}
}

func TestDiscordCommandUsesGroupAdmission(t *testing.T) {
	rest := newFakeDiscordREST(t)
	dg, b, _ := newDiscordTestGateway(t, rest.server.URL)
	defer b.Shutdown()
	defer rest.server.Close()

	service, err := commands.NewServiceWithCommands(commands.Command{Handler: commands.HandlerFunc{
		DefinitionValue: commands.Definition{Name: "ping", Summary: "Ping."},
		ExecuteFunc: func(context.Context, commands.Request) (commands.Result, error) {
			return commands.Result{Text: "pong"}, nil
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	dg.Runtime.Commands = service

	dg.handleMessage(discordMessage("msg-ignored", "channel-1", "guild-1", "123", "Alice", "/ping"))
	if len(rest.sentMessages()) != 0 {
		t.Fatalf("unmentioned group command produced output: %+v", rest.sentMessages())
	}
	dg.handleMessage(discordMessage("msg-command", "channel-1", "guild-1", "123", "Alice", "<@bot-1> /ping"))
	sent := rest.sentMessages()
	if len(sent) != 1 || sent[0]["content"] != "pong" {
		t.Fatalf("mentioned group command delivery: %+v", sent)
	}
}

func TestDiscordReplyToBotIncludesReplyContext(t *testing.T) {
	rest := newFakeDiscordREST(t)
	dg, b, chat := newDiscordTestGateway(t, rest.server.URL)
	defer b.Shutdown()
	defer rest.server.Close()
	dg.rememberReply("bot-msg", replyContext{SessionKey: "discord:channel-1:123", ChannelID: "channel-1", DisplayName: "Oswald", Text: "prior answer", IsFromBot: true, CreatedAt: time.Now()})

	msg := discordMessage("msg-2", "channel-1", "guild-1", "123", "Alice", "follow up")
	msg.ReferencedMessage = &struct {
		ID          string       `json:"id"`
		Content     string       `json:"content"`
		Attachments []Attachment `json:"attachments,omitempty"`
		Embeds      []Embed      `json:"embeds,omitempty"`
		Author      struct {
			ID       string `json:"id"`
			Username string `json:"username"`
		} `json:"author"`
	}{ID: "bot-msg"}
	msg.ReferencedMessage.Author.ID = "bot-1"
	msg.ReferencedMessage.Author.Username = "Oswald"
	dg.handleMessage(msg)

	primary := primaryDiscordRequests(chat.requests)
	if len(primary) != 1 {
		t.Fatalf("expected one LLM request, got %d", len(primary))
	}
	prompt := primary[0].Messages[len(primary[0].Messages)-1].Content
	if !strings.Contains(prompt, "[Replying to Oswald: \"prior answer\"]") || !strings.Contains(prompt, "follow up") {
		t.Fatalf("unexpected prompt %q", prompt)
	}
}

func TestDiscordReplyToSelfInvokingParentAdmitsGroupFollowUp(t *testing.T) {
	rest := newFakeDiscordREST(t)
	dg, b, chat := newDiscordTestGateway(t, rest.server.URL)
	defer b.Shutdown()
	defer rest.server.Close()

	msg := discordMessage("msg-2", "channel-1", "guild-1", "123", "Alice", "time*")
	msg.ReferencedMessage = &struct {
		ID          string       `json:"id"`
		Content     string       `json:"content"`
		Attachments []Attachment `json:"attachments,omitempty"`
		Embeds      []Embed      `json:"embeds,omitempty"`
		Author      struct {
			ID       string `json:"id"`
			Username string `json:"username"`
		} `json:"author"`
	}{ID: "parent-1", Content: "<@bot-1> what tine is it"}
	msg.ReferencedMessage.Author.ID = "123"
	msg.ReferencedMessage.Author.Username = "Alice"
	dg.handleMessage(msg)

	primary := primaryDiscordRequests(chat.requests)
	if len(primary) != 1 {
		t.Fatalf("expected one LLM request, got %d", len(primary))
	}
	prompt := primary[0].Messages[len(primary[0].Messages)-1].Content
	if !strings.Contains(prompt, "time*") {
		t.Fatalf("unexpected prompt %q", prompt)
	}
}

func TestDiscordReplyToSelfPlainParentStaysIgnored(t *testing.T) {
	rest := newFakeDiscordREST(t)
	dg, b, chat := newDiscordTestGateway(t, rest.server.URL)
	defer b.Shutdown()
	defer rest.server.Close()

	msg := discordMessage("msg-2", "channel-1", "guild-1", "123", "Alice", "actually 8")
	msg.ReferencedMessage = &struct {
		ID          string       `json:"id"`
		Content     string       `json:"content"`
		Attachments []Attachment `json:"attachments,omitempty"`
		Embeds      []Embed      `json:"embeds,omitempty"`
		Author      struct {
			ID       string `json:"id"`
			Username string `json:"username"`
		} `json:"author"`
	}{ID: "parent-1", Content: "see you at 7"}
	msg.ReferencedMessage.Author.ID = "123"
	msg.ReferencedMessage.Author.Username = "Alice"
	dg.handleMessage(msg)

	if len(primaryDiscordRequests(chat.requests)) != 0 {
		t.Fatalf("expected no LLM request, got %d", len(primaryDiscordRequests(chat.requests)))
	}
}

func TestDiscordGroupPublicTextPreservesRawMentionsEmojiAndImageURL(t *testing.T) {
	rest := newFakeDiscordREST(t)
	defer rest.server.Close()
	dg, b, chat := newDiscordTestGateway(t, rest.server.URL)
	defer b.Shutdown()
	imageBytes := testDiscordJPEG(t)
	imageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(imageBytes)
	}))
	defer imageServer.Close()
	const imageURL = "https://example.com/photo.jpg"
	const raw = "  <@bot-1> inspect <@456> <:wave:789> " + imageURL + "  "
	msg := discordMessage("msg-public", "channel-1", "guild-1", "123", "Alice", raw)
	msg.Mentions = []struct {
		ID       string `json:"id"`
		Username string `json:"username"`
	}{{ID: "456", Username: "Bob"}}
	msg.Embeds = []Embed{{Type: "image", URL: imageURL, Image: EmbedImage{ProxyURL: imageServer.URL + "/photo.jpg"}}}
	dg.handleMessage(msg)
	chat.mu.Lock()
	defer chat.mu.Unlock()
	primary := primaryDiscordRequests(chat.requests)
	if len(primary) != 1 {
		t.Fatalf("model requests=%d", len(primary))
	}
	current := primary[0].Messages[len(primary[0].Messages)-1]
	if current.Content != "inspect @Bob :wave:" || len(current.Images) != 1 {
		t.Fatalf("expected cleaned prompt and embed image: %q images=%d", current.Content, len(current.Images))
	}
	if chat.metadata.GroupGateway != "discord" || chat.metadata.GroupChatID != msg.ChannelID || chat.metadata.PublicUserText != raw {
		t.Fatalf("raw public metadata lost: %+v", chat.metadata)
	}
}

func TestDiscordHelpers(t *testing.T) {
	chunks := splitMessage("one. two three\nfour", 10)
	if len(chunks) != 3 || chunks[0] != "one." || chunks[1] != "two three" || chunks[2] != "four" {
		t.Fatalf("unexpected chunks: %+v", chunks)
	}
	mentions := []struct {
		ID       string `json:"id"`
		Username string `json:"username"`
	}{{ID: "123", Username: "Alice"}}
	if got := resolveMentions("hi <@123> and <@!999>", mentions); got != "hi @Alice and <@!999>" {
		t.Fatalf("unexpected resolved mentions %q", got)
	}
	if resolveGatewayURL("gateway.discord.gg") != "wss://gateway.discord.gg/?v=10&encoding=json" {
		t.Fatal("unexpected resolved gateway URL")
	}
	preview := discordPreviewText("Here is code:\n```go\nfmt.Println(\"hello\")")
	if preview != "Here is code:\n```go\nfmt.Println(\"hello\")\n```"+discordStreamCursor {
		t.Fatalf("unbalanced streaming preview %q", preview)
	}
	emojiChunks := splitMessage(strings.Repeat("😀", 1001), 2000)
	if len(emojiChunks) != 2 || discordContentLength(emojiChunks[0]) > 2000 || discordContentLength(emojiChunks[1]) > 2000 {
		t.Fatalf("emoji response was not split by Discord units: lengths=%d,%d", discordContentLength(emojiChunks[0]), discordContentLength(emojiChunks[1]))
	}
}

func TestDiscordMCPToolStatusFormatsSafePrimitiveArguments(t *testing.T) {
	status := discordToolStatusFor(&agent.ToolStreamPayload{
		Name: "github.list_issues",
		Arguments: map[string]interface{}{
			"state":         "open",
			"repo":          "api",
			"owner":         "acme",
			"authorization": "Bearer private-token",
			"auth":          "private-auth",
			"bearer":        "private-bearer",
			"jwt":           "private-jwt",
			"session_id":    "private-session",
			"x-api-key":     "private-key",
			"privateKey":    "private-camel-key",
			"sshKey":        "private-ssh-key",
			"passphrase":    "private-passphrase",
			"nested":        map[string]interface{}{"hidden": true},
		},
	})
	if status.running != "Running `github.list_issues` · nested.hidden true · owner `acme` · repo `api` · state `open`..." {
		t.Fatalf("unexpected MCP status %q", status.running)
	}
	if strings.Contains(status.running, "private-") || strings.Contains(status.completed, " ms") {
		t.Fatalf("unsafe MCP status: %+v", status)
	}
}

func TestDiscordEmbedIntentionalMediaClassification(t *testing.T) {
	tests := []struct {
		embedType string
		want      bool
	}{
		{embedType: "image", want: true},
		{embedType: " IMAGE ", want: true},
		{embedType: "gifv", want: true},
		{embedType: "GIFV", want: true},
		{embedType: ""},
		{embedType: "article"},
		{embedType: "link"},
		{embedType: "rich"},
		{embedType: "video"},
		{embedType: "unknown"},
	}
	for _, test := range tests {
		t.Run(test.embedType, func(t *testing.T) {
			if got := discordEmbedIsIntentionalMedia(Embed{Type: test.embedType}); got != test.want {
				t.Fatalf("discordEmbedIsIntentionalMedia(%q) = %t, want %t", test.embedType, got, test.want)
			}
		})
	}
}

func TestDiscordWebpagePreviewEmbedsAreIgnoredAndURLPreserved(t *testing.T) {
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requestCount++
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(testDiscordJPEG(t))
	}))
	defer server.Close()
	dg := &Gateway{HTTPClient: server.Client(), Log: config.NewLogger(config.LevelError)}
	const pageURL = "https://docs.example.com/guide"
	for _, embedType := range []string{"article", "link", "rich"} {
		embed := Embed{
			Type: embedType, URL: pageURL,
			Image: EmbedImage{ProxyURL: server.URL + "/image.jpg"}, Thumbnail: EmbedImage{URL: server.URL + "/thumbnail.jpg"},
		}
		images, _, unsupported := dg.loadEmbedImagesLimit([]Embed{embed}, 1, "alice")
		if len(images) != 0 || len(unsupported) != 0 {
			t.Fatalf("%s preview produced images=%d unsupported=%v", embedType, len(images), unsupported)
		}
		if labels := discordEmbedLabels([]Embed{embed}); len(labels) != 0 {
			t.Fatalf("%s preview labels = %v", embedType, labels)
		}
		if got := stripEmbedURLsFromText("Please inspect "+pageURL, []Embed{embed}); got != "Please inspect "+pageURL {
			t.Fatalf("%s preview text = %q", embedType, got)
		}
	}
	if requestCount != 0 {
		t.Fatalf("webpage previews triggered %d media requests", requestCount)
	}
}

func TestDiscordDirectImageEmbedRemainsIntentionalMedia(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(testDiscordJPEG(t))
	}))
	defer server.Close()
	dg := &Gateway{HTTPClient: server.Client(), Log: config.NewLogger(config.LevelError)}
	const imageURL = "https://images.example.com/photo.jpg"
	embed := Embed{Type: "image", URL: imageURL, Image: EmbedImage{ProxyURL: server.URL + "/photo.jpg"}}
	images, _, unsupported := dg.loadEmbedImagesLimit([]Embed{embed}, 1, "alice")
	if len(images) != 1 || len(unsupported) != 0 {
		t.Fatalf("images=%d unsupported=%v", len(images), unsupported)
	}
	if got := stripEmbedURLsFromText(imageURL, []Embed{embed}); got != "" {
		t.Fatalf("direct image URL was not stripped: %q", got)
	}
}

func TestDiscordMixedEmbedsStripOnlyDirectMediaURL(t *testing.T) {
	const pageURL = "https://docs.example.com/guide"
	const imageURL = "https://images.example.com/photo.jpg"
	embeds := []Embed{
		{Type: "article", URL: pageURL, Thumbnail: EmbedImage{URL: "https://cdn.example.com/preview.jpg"}},
		{Type: "image", URL: imageURL, Image: EmbedImage{URL: "https://cdn.example.com/photo.jpg"}},
	}
	text := "Compare " + pageURL + " " + imageURL
	if got := stripEmbedURLsFromText(text, embeds); got != "Compare "+pageURL {
		t.Fatalf("mixed embed text = %q", got)
	}
	if labels := discordEmbedLabels(embeds); len(labels) != 1 {
		t.Fatalf("mixed embed labels = %v", labels)
	}
}

func TestDiscordGIFVEmbedCachesMedia(t *testing.T) {
	videoPayload := []byte("mock mp4")
	requestedThumbnail := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/video.mp4":
			_, _ = w.Write(videoPayload)
		case "/thumbnail.jpg":
			requestedThumbnail = true
			_, _ = w.Write(testDiscordJPEG(t))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	dg := &Gateway{
		HTTPClient: server.Client(),
		MediaCache: docache.NewMedia(t.TempDir()),
		Log:        config.NewLogger(config.LevelError),
	}
	embed := Embed{
		Type:      "gifv",
		Video:     EmbedImage{ProxyURL: server.URL + "/video.mp4"},
		Thumbnail: EmbedImage{ProxyURL: server.URL + "/thumbnail.jpg"},
	}

	images, mediaRefs, unsupported := dg.loadEmbedImagesLimit([]Embed{embed}, 1, "alice")
	if len(images) != 0 || len(mediaRefs) != 1 || len(unsupported) != 0 {
		t.Fatalf("images=%d media=%d unsupported=%v", len(images), len(mediaRefs), unsupported)
	}
	if mediaRefs[0].MIMEType != "video/mp4" || mediaRefs[0].Path == "" || mediaRefs[0].Size != int64(len(videoPayload)) {
		t.Fatalf("media ref = %+v", mediaRefs[0])
	}
	if requestedThumbnail {
		t.Fatal("static thumbnail was requested after successful media caching")
	}
}

func TestDiscordGIFVEmbedFallsBackToStaticThumbnail(t *testing.T) {
	requestedThumbnail := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/video.mp4":
			_, _ = w.Write([]byte("mock mp4"))
		case "/thumbnail.jpg":
			requestedThumbnail = true
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(testDiscordJPEG(t))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	dg := &Gateway{
		HTTPClient: server.Client(),
		Log:        config.NewLogger(config.LevelError),
	}
	embed := Embed{
		Type:      "gifv",
		Video:     EmbedImage{URL: server.URL + "/video.mp4"},
		Thumbnail: EmbedImage{URL: server.URL + "/thumbnail.jpg"},
	}

	images, mediaRefs, unsupported := dg.loadEmbedImagesLimit([]Embed{embed}, 1, "alice")
	if len(images) != 1 || len(mediaRefs) != 0 || len(unsupported) != 0 || !requestedThumbnail {
		t.Fatalf("images=%d media=%d unsupported=%v thumbnail_requested=%t", len(images), len(mediaRefs), unsupported, requestedThumbnail)
	}
}

func TestDiscordGIFVEmbedJSONIncludesVideo(t *testing.T) {
	var embed Embed
	err := json.Unmarshal([]byte(`{"type":"gifv","video":{"url":"https://cdn.example/video.mp4","proxy_url":"https://proxy.example/video.mp4","width":480,"height":270}}`), &embed)
	if err != nil {
		t.Fatal(err)
	}
	if got := discordEmbedVideoURL(embed); got != "https://proxy.example/video.mp4" {
		t.Fatalf("video URL = %q", got)
	}
}

func testDiscordJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.Set(x, y, color.RGBA{R: 40, G: 80, B: 120, A: 255})
		}
	}
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, img, nil); err != nil {
		t.Fatal(err)
	}
	return encoded.Bytes()
}

type discordFakeChatter struct {
	mu           sync.Mutex
	metadata     requestctx.Metadata
	requests     []llm.ChatRequest
	principal    identity.Principal
	streamChunks []llm.ChatMessage
	response     string
}

func (f *discordFakeChatter) Chat(ctx context.Context, req llm.ChatRequest, cb func(llm.ChatMessage)) (*llm.ChatResponse, error) {
	f.mu.Lock()
	f.requests = append(f.requests, req)
	f.principal, _ = requestctx.PrincipalFromContext(ctx)
	f.metadata = requestctx.MetadataFromContext(ctx)
	streamChunks := append([]llm.ChatMessage(nil), f.streamChunks...)
	response := f.response
	f.mu.Unlock()
	if req.Format == "json_object" {
		return &llm.ChatResponse{Model: "test-model", Message: llm.ChatMessage{Role: "assistant", Content: `{"session_updates":{"summary":"","open_threads":[],"decisions":[],"user_goals":[]},"memory_candidates":[]}`}}, nil
	}
	if req.Stream && cb != nil {
		for _, chunk := range streamChunks {
			cb(chunk)
		}
	}
	if response == "" {
		response = "discord response"
	}
	return &llm.ChatResponse{Model: "test-model", Message: llm.ChatMessage{Role: "assistant", Content: response}}, nil
}

func (f *discordFakeChatter) lastPrincipal() identity.Principal {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.principal
}

func primaryDiscordRequests(requests []llm.ChatRequest) []llm.ChatRequest {
	out := make([]llm.ChatRequest, 0, len(requests))
	for _, req := range requests {
		if req.Format != "json_object" {
			out = append(out, req)
		}
	}
	return out
}

type fakeDiscordREST struct {
	server    *httptest.Server
	mu        sync.Mutex
	sent      []map[string]interface{}
	edited    []map[string]interface{}
	editIDs   []string
	deleted   []string
	reactions []string
	nextID    int
}

func newFakeDiscordREST(t *testing.T) *fakeDiscordREST {
	t.Helper()
	rest := &fakeDiscordREST{}
	rest.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/typing") {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/messages") {
			var payload map[string]interface{}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Fatalf("decode discord message payload: %v", err)
			}
			rest.mu.Lock()
			rest.sent = append(rest.sent, payload)
			rest.nextID++
			id := rest.nextID
			rest.mu.Unlock()
			_, _ = fmt.Fprintf(w, `{"id":"sent-%d"}`, id)
			return
		}
		if r.Method == http.MethodPatch && strings.Contains(r.URL.Path, "/messages/") {
			var payload map[string]interface{}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Fatalf("decode discord edit payload: %v", err)
			}
			id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			rest.mu.Lock()
			rest.edited = append(rest.edited, payload)
			rest.editIDs = append(rest.editIDs, id)
			rest.mu.Unlock()
			_, _ = fmt.Fprintf(w, `{"id":%q}`, id)
			return
		}
		if r.Method == http.MethodPut && strings.Contains(r.URL.Path, "/reactions/") {
			rest.mu.Lock()
			rest.reactions = append(rest.reactions, r.URL.EscapedPath())
			rest.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/messages/") {
			id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			rest.mu.Lock()
			rest.deleted = append(rest.deleted, id)
			rest.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/messages/") {
			_, _ = w.Write([]byte(`{"id":"fetched","content":"fetched reply","author":{"id":"bot-1","username":"Oswald"}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	return rest
}

func (r *fakeDiscordREST) sentMessages() []map[string]interface{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]map[string]interface{}(nil), r.sent...)
}

func (r *fakeDiscordREST) editedMessages() []map[string]interface{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]map[string]interface{}(nil), r.edited...)
}

func (r *fakeDiscordREST) editedMessageIDs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.editIDs...)
}

func (r *fakeDiscordREST) deletedMessageIDs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.deleted...)
}

func (r *fakeDiscordREST) reactionPaths() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.reactions...)
}

func waitForDiscordMessages(t *testing.T, rest *fakeDiscordREST, count int) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if len(rest.sentMessages()) >= count {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("sent message count=%d, want at least %d", len(rest.sentMessages()), count)
}

func waitForDiscordEdit(t *testing.T, rest *fakeDiscordREST, messageID, content string) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		messages := rest.editedMessages()
		ids := rest.editedMessageIDs()
		for i := range messages {
			if ids[i] == messageID && messages[i]["content"] == content {
				return
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("edit for %s with content %q was not observed", messageID, content)
}

func waitForDiscordDeletion(t *testing.T, rest *fakeDiscordREST, messageID string) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		for _, deletedID := range rest.deletedMessageIDs() {
			if deletedID == messageID {
				return
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("deletion for %s was not observed", messageID)
}

func (r *fakeDiscordREST) lastMessageContent() string {
	sent := r.sentMessages()
	if len(sent) == 0 {
		return ""
	}
	content, _ := sent[len(sent)-1]["content"].(string)
	return content
}

func newDiscordTestGateway(t *testing.T, apiBaseURL string) (*Gateway, *broker.Broker, *discordFakeChatter) {
	t.Helper()
	log := config.NewLogger(config.LevelError)
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	memories, err := memory.NewProfileStore(context.Background(), dir, "default", log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { memories.Close() })
	links, err := profiles.NewDirectory(&config.Config{ProfileRoot: dir, ProfileName: "default", DiscordToken: "token", DiscordPolicy: config.AdmissionPolicy{Banned: []string{"456"}}, DiscordGroupRequireMention: true, ProfileRoutes: []config.ProfileRoute{{Platform: "discord", UserID: "123", Profile: "default"}}}, log)
	if err != nil {
		t.Fatal(err)
	}
	soulPath := filepath.Join(dir, "soul.md")
	if err := os.WriteFile(soulPath, []byte("You are Oswald."), 0o600); err != nil {
		t.Fatalf("write soul fixture: %v", err)
	}
	soulStore := soul.NewProfileStore(dir, "default", soulPath)
	chat := &discordFakeChatter{}
	ai := agent.NewAgent(chat, registry.New(log), "test-model", "test-provider", soulStore, memories, budget.ContextBudget{PromptLimit: 100000}, governance.GlobalPolicy{MaxExecutions: 12, MaxToolIterations: 8}, log)
	b := broker.NewBroker(ai, 1, log)
	b.Start()
	commandService, err := commands.NewServiceWithCommands()
	if err != nil {
		t.Fatalf("new command service: %v", err)
	}
	dg := &Gateway{
		Token:      "token",
		BotID:      "bot-1",
		Broker:     b,
		Links:      links,
		Runtime:    gatewayruntime.Dependencies{Commands: commandService, Log: log},
		Log:        log,
		APIBaseURL: apiBaseURL,
		replyIndex: make(map[string]replyContext),
		hbAcked:    true,
	}
	return dg, b, chat
}

func discordMessage(id, channelID, guildID, authorID, username, content string) MessageCreate {
	var msg MessageCreate
	msg.ID = id
	msg.ChannelID = channelID
	msg.GuildID = guildID
	msg.Content = content
	msg.Author.ID = authorID
	msg.Author.Username = username
	return msg
}

func TestDiscordMediaAttachmentCachesRaw(t *testing.T) {
	payload := []byte("synthetic video bytes")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer server.Close()
	dg := &Gateway{HTTPClient: server.Client(), MediaCache: docache.NewMedia(t.TempDir()), Log: config.NewLogger(config.LevelError)}
	refs, unsupported := dg.loadMedia([]Attachment{{Filename: "clip.mp4", ContentType: "video/mp4", URL: server.URL + "/clip.mp4", Size: len(payload)}}, "alice")
	if len(refs) != 1 || len(unsupported) != 0 {
		t.Fatalf("refs=%d unsupported=%v", len(refs), unsupported)
	}
	if refs[0].MIMEType != "video/mp4" || refs[0].Size != int64(len(payload)) || !strings.HasSuffix(refs[0].Path, ".mp4") {
		t.Fatalf("ref = %+v", refs[0])
	}
	oversized := Attachment{Filename: "big.mp4", ContentType: "video/mp4", URL: server.URL + "/big.mp4", Size: media.MaxMediaBytes + 1}
	if _, unsupported := dg.loadMedia([]Attachment{oversized}, "alice"); len(unsupported) != 1 {
		t.Fatalf("oversize unsupported = %v", unsupported)
	}
}

func TestDiscordMediaLaneAcceptsAudioAndCatchAll(t *testing.T) {
	payload := []byte("PK\x03\x04 synthetic")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer server.Close()
	dg := &Gateway{HTTPClient: server.Client(), MediaCache: docache.NewMedia(t.TempDir()), Log: config.NewLogger(config.LevelError)}
	refs, unsupported := dg.loadMedia([]Attachment{
		{Filename: "voice.m4a", ContentType: "audio/mp4", URL: server.URL + "/voice", Size: len(payload)},
		{Filename: "bundle.zip", ContentType: "application/zip", URL: server.URL + "/zip", Size: len(payload)},
	}, "alice")
	if len(refs) != 2 || len(unsupported) != 0 {
		t.Fatalf("refs=%d unsupported=%v", len(refs), unsupported)
	}
	if refs[0].Lane != media.LaneMedia || refs[0].MIMEType != "audio/mp4" {
		t.Fatalf("audio ref = %+v", refs[0])
	}
	if refs[1].Lane != media.LaneAttachment || refs[1].MIMEType != "application/zip" {
		t.Fatalf("catch-all ref = %+v", refs[1])
	}
}
