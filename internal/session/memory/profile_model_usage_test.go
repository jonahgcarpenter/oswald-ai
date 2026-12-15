package memory

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"
)

func TestRecordModelUsageAccumulatesCalls(t *testing.T) {
	s, _ := newProfileStateFixture(t)
	ctx := context.Background()
	key := "discord:dm:123"
	session, err := s.ResolveSessionContext(ctx, "alice", key, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	chat := ModelUsageRecord{SessionID: key, UserID: "alice", Generation: session.Generation, Model: "test-model", BillingProvider: "custom", Task: "", ApiCalls: 1, PromptTokens: 100, CompletionTokens: 10, CacheReadTokens: 40, CacheWriteTokens: 5, ReasoningTokens: 2, UsageReportedCalls: 1, UsageCompleteCalls: 1}
	if err := s.RecordModelUsage(ctx, chat); err != nil {
		t.Fatal(err)
	}
	chat.PromptTokens, chat.CompletionTokens = 50, 5
	if err := s.RecordModelUsage(ctx, chat); err != nil {
		t.Fatal(err)
	}
	compression := chat
	compression.Task = "compression"
	compression.PromptTokens, compression.CompletionTokens = 200, 20
	if err := s.RecordModelUsage(ctx, compression); err != nil {
		t.Fatal(err)
	}
	usage, err := s.SessionModelUsage(ctx, "alice", key, session.Generation)
	if err != nil || len(usage) != 2 {
		t.Fatalf("usage=%+v err=%v", usage, err)
	}
	var main, task *ModelUsageRow
	for i := range usage {
		if usage[i].Task == "" {
			main = &usage[i]
		} else {
			task = &usage[i]
		}
	}
	if main == nil || task == nil {
		t.Fatalf("task rows not separated: %+v", usage)
	}
	if main.ApiCalls != 2 || main.PromptTokens != 150 || main.CompletionTokens != 15 || main.CacheReadTokens != 80 || main.CacheWriteTokens != 10 || main.ReasoningTokens != 4 || main.UsageReportedCalls != 2 || main.UsageCompleteCalls != 2 {
		t.Fatalf("chat counters did not accumulate: %+v", main)
	}
	if main.FirstSeen <= 0 || main.LastSeen < main.FirstSeen {
		t.Fatalf("usage window malformed: %+v", main)
	}
	if task.ApiCalls != 1 || task.PromptTokens != 200 || task.Model != "test-model" {
		t.Fatalf("compression row malformed: %+v", task)
	}
}

func TestRecordModelUsageRejectsInvalidScope(t *testing.T) {
	s, _ := newProfileStateFixture(t)
	ctx := context.Background()
	key := "discord:dm:123"
	session, err := s.ResolveSessionContext(ctx, "alice", key, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	valid := ModelUsageRecord{SessionID: key, UserID: "alice", Generation: session.Generation, Model: "m", ApiCalls: 1}
	stale := valid
	stale.Generation = session.Generation + 100
	if err := s.RecordModelUsage(ctx, stale); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("stale generation recorded: %v", err)
	}
	foreign := valid
	foreign.UserID = "bob"
	if err := s.RecordModelUsage(ctx, foreign); err == nil {
		t.Fatal("cross-profile usage accepted")
	}
	nameless := valid
	nameless.Model = ""
	if err := s.RecordModelUsage(ctx, nameless); err == nil {
		t.Fatal("model-less usage accepted")
	}
	negative := valid
	negative.PromptTokens = -1
	if err := s.RecordModelUsage(ctx, negative); err == nil {
		t.Fatal("negative usage accepted")
	}
	overReported := valid
	overReported.UsageReportedCalls = 2
	if err := s.RecordModelUsage(ctx, overReported); err == nil {
		t.Fatal("reported calls above api calls accepted")
	}
	var count int
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM session_model_usage`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("rejected usage persisted: count=%d err=%v", count, err)
	}
}

func TestChatModelUsageAggregatesSessionsInSameChat(t *testing.T) {
	s, _ := newProfileStateFixture(t)
	ctx := context.Background()
	key := "discord:dm:555000111"
	session, err := s.ResolveSessionContext(ctx, "alice", key, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.SQL().ExecContext(ctx, `UPDATE sessions SET chat_id='dm-555000111',chat_type='dm',source='discord' WHERE profile_name='alice' AND session_key=?`, key); err != nil {
		t.Fatal(err)
	}
	record := ModelUsageRecord{SessionID: key, UserID: "alice", Generation: session.Generation, Model: "example/model-a", BillingProvider: "example", ApiCalls: 1, PromptTokens: 100, CompletionTokens: 10, CacheReadTokens: 40, CacheWriteTokens: 5, ReasoningTokens: 2, UsageReportedCalls: 1, UsageCompleteCalls: 1}
	if err := s.RecordModelUsage(ctx, record); err != nil {
		t.Fatal(err)
	}
	record.PromptTokens, record.CompletionTokens, record.CacheReadTokens, record.CacheWriteTokens, record.ReasoningTokens = 50, 5, 20, 0, 1
	if err := s.RecordModelUsage(ctx, record); err != nil {
		t.Fatal(err)
	}
	// A new generation in the same chat contributes to the same chat rollup.
	if err := s.NewSessionContext(ctx, "alice", key); err != nil {
		t.Fatal(err)
	}
	next, err := s.ResolveSessionContext(ctx, "alice", key, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.SQL().ExecContext(ctx, `UPDATE sessions SET chat_id='dm-555000111',chat_type='dm',source='discord' WHERE profile_name='alice' AND session_key=? AND json_extract(origin_json,'$.generation')=?`, key, next.Generation); err != nil {
		t.Fatal(err)
	}
	record.Generation = next.Generation
	if err := s.RecordModelUsage(ctx, record); err != nil {
		t.Fatal(err)
	}
	rows, err := s.ChatModelUsage(ctx, "alice", "discord", "dm", "dm-555000111")
	if err != nil || len(rows) != 1 {
		t.Fatalf("chat usage=%+v err=%v", rows, err)
	}
	row := rows[0]
	if row.ApiCalls != 3 || row.PromptTokens != 200 || row.CompletionTokens != 20 || row.CacheReadTokens != 80 || row.CacheWriteTokens != 5 || row.ReasoningTokens != 4 || row.UsageReportedCalls != 3 || row.UsageCompleteCalls != 3 {
		t.Fatalf("chat rollup mismatch: %+v", row)
	}
	if _, err := s.ChatModelUsage(ctx, "alice", "discord", "party", "dm-555000111"); err == nil {
		t.Fatal("invalid chat type accepted")
	}
	if _, err := s.ChatModelUsage(ctx, "bob", "discord", "dm", "dm-555000111"); !errors.Is(err, errUsageScope) {
		t.Fatalf("foreign chat scope err=%v", err)
	}
}
