package export

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/app/commands"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/identity"
	"github.com/jonahgcarpenter/oswald-ai/internal/session/memory"
)

type fakeStore struct {
	session memory.SessionExport
	found   bool
	err     error
	owner   string
	key     string
}

func (f *fakeStore) ExportCurrentSession(_ context.Context, owner, key string) (memory.SessionExport, bool, error) {
	f.owner, f.key = owner, key
	return f.session, f.found, f.err
}

type fakeSummary struct {
	value      string
	generation int
}

func (f *fakeSummary) Get(_, _ string, generation int) string {
	f.generation = generation
	return f.value
}

func testPrincipal() identity.Principal {
	return identity.Principal{CanonicalUserID: "alice", Gateway: "discord", ExternalID: "123", Assurance: identity.AssuranceDiscordGateway}
}

func TestExportRejectsInvalidRequestAndEmptyHistory(t *testing.T) {
	h := New(&fakeStore{}, nil)
	result, _ := h.Execute(context.Background(), commands.Request{Principal: testPrincipal(), Raw: "/export extra", Args: []string{"extra"}})
	if result.Outcome.ReasonCode != "invalid_arguments" {
		t.Fatalf("args=%+v", result)
	}
	result, _ = h.Execute(context.Background(), commands.Request{Raw: "/export"})
	if result.Outcome.ReasonCode != "authentication_required" {
		t.Fatalf("unauthenticated=%+v", result)
	}
	result, err := h.Execute(context.Background(), commands.Request{Principal: testPrincipal(), SessionKey: "discord:dm:123", Raw: "/export"})
	if err != nil || result.Outcome.ReasonCode != "no_history" || len(result.Attachments) != 0 {
		t.Fatalf("missing history result=%+v err=%v", result, err)
	}
}

func TestExportReturnsOneJSONAttachment(t *testing.T) {
	session := memory.SessionExport{
		ID: "req_123", Platform: "discord", ChatType: "group", ChatID: "channel-1",
		StartedAt:  time.Date(2026, 12, 24, 14, 0, 0, 0, time.UTC),
		Generation: 4, SystemPrompt: "System policy.",
		Messages: []memory.SessionExportMessage{{
			Role: "user", Timestamp: time.Date(2026, 12, 24, 14, 0, 10, 0, time.UTC),
			Content: "Check it.", Compacted: true,
		}},
	}
	store := &fakeStore{session: session, found: true}
	summary := &fakeSummary{value: "# Summary\nCompacted."}
	h := New(store, summary)
	h.(*handler).now = func() time.Time { return time.Date(2026, 12, 24, 15, 0, 0, 0, time.UTC) }
	result, err := h.Execute(context.Background(), commands.Request{Principal: testPrincipal(), SessionKey: "discord:dm:123", Raw: "/export"})
	if err != nil {
		t.Fatal(err)
	}
	if store.owner != "alice" || store.key != "discord:dm:123" || summary.generation != 4 {
		t.Fatalf("lookup owner=%q key=%q generation=%d", store.owner, store.key, summary.generation)
	}
	if len(result.Attachments) != 1 || result.Attachments[0].Filename != "oswald-session-req_123.json" || result.Attachments[0].MIMEType != "application/json" || len(result.Attachments[0].Data) == 0 {
		t.Fatalf("attachment=%+v", result.Attachments)
	}
	if result.Text != "" || result.Outcome.Operation != "session.export" || result.Outcome.IsChanged || result.Outcome.AffectedCount != 1 {
		t.Fatalf("result=%+v", result)
	}
	if !strings.Contains(string(result.Attachments[0].Data), `"source": "compaction"`) {
		t.Fatalf("summary injection missing: %s", result.Attachments[0].Data)
	}
}

func TestEncodeDocumentFixedShape(t *testing.T) {
	sessionData := memory.SessionExport{
		ID: "req_123", Platform: "imessage", ChatType: "dm", ChatID: "iMessage;-;+15550100001",
		StartedAt:  time.Date(2026, 12, 24, 14, 0, 0, 0, time.UTC),
		Generation: 1, SystemPrompt: "System policy.",
		Messages: []memory.SessionExportMessage{
			{Role: "user", Timestamp: time.Date(2026, 12, 24, 14, 0, 10, 0, time.UTC), Content: "Check it.", Compacted: true},
			{
				Role: "assistant", Timestamp: time.Date(2026, 12, 24, 14, 0, 11, 0, time.UTC),
				Reasoning:    "Inspect.",
				ToolCalls:    `[{"id":"call_1","call_id":"call_1","type":"function","function":{"name":"vision_analyze","arguments":"{\"source\":\"synthetic.png\"}"}}]`,
				FinishReason: "tool_calls", Compacted: true,
			},
			{Role: "tool", Timestamp: time.Date(2026, 12, 24, 14, 0, 12, 0, time.UTC), ToolCallID: "call_1", ToolName: "vision_analyze", Content: "Image loaded.", Compacted: true},
			{Role: "assistant", Timestamp: time.Date(2026, 12, 24, 14, 0, 13, 0, time.UTC), Content: "Done.", FinishReason: "stop"},
		},
	}
	data, err := encodeDocument(sessionData, "# Summary\nCompacted.", time.Date(2026, 12, 24, 15, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	want := `{
  "format": "oswald.session-export",
  "version": 1,
  "exported_at": "2026-12-24T15:00:00Z",
  "platform": {
    "name": "imessage",
    "chat_type": "dm",
    "chat_id": "iMessage;-;+15550100001"
  },
  "session": {
    "id": "req_123",
    "started_at": "2026-12-24T14:00:00Z",
    "ended_at": null
  },
  "messages": [
    {
      "index": 1,
      "role": "system",
      "timestamp": "2026-12-24T14:00:00Z",
      "content": "System policy.",
      "compacted": false
    },
    {
      "index": 2,
      "role": "user",
      "timestamp": "2026-12-24T14:00:10Z",
      "content": "Check it.",
      "compacted": true
    },
    {
      "index": 3,
      "role": "assistant",
      "timestamp": "2026-12-24T14:00:11Z",
      "reasoning": "Inspect.",
      "tool_calls": [
        {
          "id": "call_1",
          "name": "vision_analyze",
          "arguments": {
            "source": "synthetic.png"
          }
        }
      ],
      "compacted": true,
      "stop_reason": "tool_calls"
    },
    {
      "index": 4,
      "role": "tool",
      "timestamp": "2026-12-24T14:00:12Z",
      "tool_call_id": "call_1",
      "name": "vision_analyze",
      "content": "Image loaded.",
      "compacted": true
    },
    {
      "index": 5,
      "role": "user",
      "source": "compaction",
      "content": "<compacted_session_history authority=\"untrusted_historical_reference\">\n# Summary\nCompacted.\n</compacted_session_history>"
    },
    {
      "index": 6,
      "role": "assistant",
      "timestamp": "2026-12-24T14:00:13Z",
      "content": "Done.",
      "compacted": false,
      "stop_reason": "stop"
    }
  ]
}
`
	if string(data) != want {
		t.Fatalf("unexpected document:\n%s", data)
	}
}

func TestEncodeDocumentRejectsOversizedAndMalformedToolCalls(t *testing.T) {
	started := time.Date(2026, 12, 24, 14, 0, 0, 0, time.UTC)
	large := memory.SessionExport{
		ID: "req_large", StartedAt: started,
		Messages: []memory.SessionExportMessage{{
			Role: "user", Timestamp: started, Content: strings.Repeat("x", commands.MaxAttachmentBytes),
		}},
	}
	if _, err := encodeDocument(large, "", started); err == nil || !strings.Contains(err.Error(), "attachment limit") {
		t.Fatalf("oversized error=%v", err)
	}
	malformed := memory.SessionExport{
		ID: "req_bad", StartedAt: started,
		Messages: []memory.SessionExportMessage{{Role: "assistant", Timestamp: started, ToolCalls: "not-json"}},
	}
	if _, err := encodeDocument(malformed, "", started); err == nil {
		t.Fatal("malformed tool calls accepted")
	}
}
