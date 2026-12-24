package memory

import (
	"context"
	"testing"
	"time"
)

func TestExportCurrentSessionReadsDeliveredCurrentSessionOnly(t *testing.T) {
	s, _ := newProfileStateFixture(t)
	ctx := context.Background()
	key := "imessage:dm:+15550100001"
	session, err := s.ResolveSessionContext(ctx, "alice", key, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	open, err := s.AppendPendingSessionTurn(ctx, SessionTurnWrite{
		UserID: "alice", SessionID: key, Generation: session.Generation,
		UserText: "old prompt", AssistantText: "old answer",
		ChatID: "iMessage;-;+15550100001", ChatType: "dm", Platform: "imessage",
		SystemPromptHash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", SystemPromptText: "synthetic system prompt",
		Pressure: SessionPromptPressure{Tokens: 10, Limit: 100, Version: "synthetic-v1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MarkSessionTurnDelivered(ctx, "alice", open.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkSessionTurnsCompacted(ctx, "alice", key, session.Generation, []int64{open.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AppendPendingSessionTurn(ctx, SessionTurnWrite{
		UserID: "alice", SessionID: key, Generation: session.Generation,
		UserText: "pending prompt", AssistantText: "pending answer",
		ChatID: "iMessage;-;+15550100001", ChatType: "dm", Platform: "imessage",
		SystemPromptHash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", SystemPromptText: "synthetic system prompt",
		Pressure: SessionPromptPressure{Tokens: 10, Limit: 100, Version: "synthetic-v1"},
	}); err != nil {
		t.Fatal(err)
	}

	exported, found, err := s.ExportCurrentSession(ctx, "alice", key)
	if err != nil || !found {
		t.Fatalf("found=%t err=%v", found, err)
	}
	if exported.ID == "" || exported.Platform != "imessage" || exported.ChatType != "dm" || exported.ChatID != "iMessage;-;+15550100001" || exported.SystemPrompt != "synthetic system prompt" || exported.Generation != session.Generation {
		t.Fatalf("unexpected session metadata: %+v", exported)
	}
	if len(exported.Messages) != 2 {
		t.Fatalf("messages=%d, want 2 delivered rows", len(exported.Messages))
	}
	for _, message := range exported.Messages {
		if !message.Compacted {
			t.Fatalf("delivered message lost compacted marker: %+v", message)
		}
		if message.Content == "pending prompt" || message.Content == "pending answer" {
			t.Fatalf("pending exchange leaked: %+v", message)
		}
	}

	if err := s.NewSessionContext(ctx, "alice", key); err != nil {
		t.Fatal(err)
	}
	if _, found, err := s.ExportCurrentSession(ctx, "alice", key); err != nil || found {
		t.Fatalf("ended session exported: found=%t err=%v", found, err)
	}
}

func TestExportCurrentSessionDoesNotCreateSession(t *testing.T) {
	s, _ := newProfileStateFixture(t)
	key := "discord:dm:123"
	exported, found, err := s.ExportCurrentSession(context.Background(), "alice", key)
	if err != nil || found || exported.ID != "" {
		t.Fatalf("found=%t exported=%+v err=%v", found, exported, err)
	}
	var generations, sessions int
	if err := s.db.SQL().QueryRowContext(context.Background(), `SELECT COUNT(*) FROM conversation_generations`).Scan(&generations); err != nil {
		t.Fatal(err)
	}
	if err := s.db.SQL().QueryRowContext(context.Background(), `SELECT COUNT(*) FROM sessions`).Scan(&sessions); err != nil {
		t.Fatal(err)
	}
	if generations != 0 || sessions != 0 {
		t.Fatalf("export mutated sessions: generations=%d sessions=%d", generations, sessions)
	}
	if _, _, err := s.ExportCurrentSession(context.Background(), "bob", key); err == nil {
		t.Fatal("cross-profile export succeeded")
	}
}
