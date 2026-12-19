package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestAppendPersistsCompactHistoryAndHydratesFullTranscript(t *testing.T) {
	s, _ := newProfileStateFixture(t)
	ctx := context.Background()
	key := "discord:dm:321"
	session, err := s.ResolveSessionContext(ctx, "alice", key, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	history := ToolHistory{Version: ToolHistoryVersion, Batches: []ToolHistoryBatch{
		{
			AssistantContent:   "calling \"tools\" \\ slash",
			AssistantReasoning: "batch reasoning α",
			Calls: []ToolHistoryCall{
				{Name: "web_search", ProviderCallID: "provider-1", HistoryMode: "full", Arguments: map[string]interface{}{"query": "quotes \" and slash \\", "limit": float64(3)}, Status: "succeeded", Outcome: "productive", ExecutedAt: "2026-12-19T18:00:00Z", Result: "result with \"quotes\" \\ unicode α", SearchResult: true},
				{Name: "vision_analyze", HistoryMode: "metadata", Status: "failed", Outcome: "error", ReasonCode: "tool_vision_source", IsDegraded: true, ExecutedAt: "2026-12-19T18:00:01Z", Result: "Historical tool result omitted by policy.", SearchResult: false, ResultTruncated: true, ArgumentsTruncated: true},
			},
		},
		{
			Calls: []ToolHistoryCall{{Name: "tool_call", ResultName: "mcp__github__create_issue", HistoryMode: "full", Arguments: map[string]interface{}{"issue": float64(1)}, Status: "succeeded", Outcome: "productive", ExecutedAt: "2026-12-19T18:00:02Z", Result: "remote «result»", SearchResult: true}},
		},
	}}
	turn, err := s.AppendPendingSessionTurn(ctx, SessionTurnWrite{UserID: "alice", SessionID: key, Generation: session.Generation, UserText: "hello", AssistantText: "done", History: history, AssistantFinishReason: "stop", AssistantReasoning: "final reasoning", Pressure: SessionPromptPressure{Tokens: 1, Limit: 100, Version: "v1"}})
	if err != nil {
		t.Fatal(err)
	}
	var encoded string
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT value FROM state_meta WHERE key=?`, exchangeKey(mustSessionID(t, s, key, 1), turn.ID)).Scan(&encoded); err != nil {
		t.Fatal(err)
	}
	if len(encoded) > MaxProfileExchangeMetadataBytes {
		t.Fatalf("metadata bytes=%d", len(encoded))
	}
	state, err := decodeProfileExchange(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(state.History, `"version":2`) || strings.Contains(state.History, `"trimmed":true`) {
		t.Fatalf("compact history header = %s", state.History)
	}
	if strings.Contains(state.History, "result with") || strings.Contains(state.History, "query") || strings.Contains(state.History, "batch reasoning") {
		t.Fatalf("compact metadata duplicated full row content: %s", state.History)
	}
	decoded, err := s.StoredToolHistory(ctx, key, turn.ID, encoded)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Version != ToolHistoryVersion || len(decoded.Batches) != 2 {
		t.Fatalf("decoded history = %+v", decoded)
	}
	if !reflect.DeepEqual(decoded.Batches[0].Calls[0].Arguments, history.Batches[0].Calls[0].Arguments) ||
		decoded.Batches[0].AssistantContent != history.Batches[0].AssistantContent ||
		decoded.Batches[0].AssistantReasoning != history.Batches[0].AssistantReasoning ||
		decoded.Batches[0].Calls[0].Result != history.Batches[0].Calls[0].Result ||
		decoded.Batches[0].Calls[1].ProviderCallID != "" ||
		decoded.Batches[1].Calls[0].ResultName != "mcp__github__create_issue" ||
		decoded.Batches[1].Calls[0].Result != "remote «result»" {
		t.Fatalf("hydrated history mismatch: %+v", decoded)
	}
	var rowCount int
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM messages`).Scan(&rowCount); err != nil || rowCount != 7 {
		t.Fatalf("message rows=%d err=%v", rowCount, err)
	}
	if err := s.MarkSessionTurnDelivered(ctx, "alice", turn.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT value FROM state_meta WHERE key=?`, exchangeKey(mustSessionID(t, s, key, 1), turn.ID)).Scan(&encoded); err != nil {
		t.Fatal(err)
	}
	if len(encoded) > MaxProfileExchangeMetadataBytes || !strings.Contains(encoded, `\"version\":2`) {
		t.Fatalf("delivery rewrote metadata unexpectedly: bytes=%d", len(encoded))
	}
	turns, err := s.PageDeliveredSessionTurnsAfter(ctx, "alice", key, 1, 0, 10)
	if err != nil || len(turns) != 1 || len(turns[0].ToolHistory.Batches) != 2 {
		t.Fatalf("delivered turns=%+v err=%v", turns, err)
	}
	if !reflect.DeepEqual(turns[0].ToolHistory.Batches[0].Calls[0].Arguments, history.Batches[0].Calls[0].Arguments) {
		t.Fatalf("delivered hydration changed arguments: %+v", turns[0].ToolHistory)
	}
}

func TestAppendLargeToolTurnPersistsWithoutAggregateTrimming(t *testing.T) {
	s, _ := newProfileStateFixture(t)
	ctx := context.Background()
	key := "discord:dm:large"
	session, err := s.ResolveSessionContext(ctx, "alice", key, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	history := EmptyToolHistory()
	for index := 0; index < 111; index++ {
		history.Batches = append(history.Batches, ToolHistoryBatch{
			AssistantContent: fmt.Sprintf("step-%d", index),
			Calls: []ToolHistoryCall{{
				Name:           "terminal",
				ProviderCallID: fmt.Sprintf("call-%d", index),
				HistoryMode:    "full",
				Arguments:      map[string]interface{}{"command": fmt.Sprintf("printf ok-%d", index)},
				Status:         "succeeded",
				Outcome:        "productive",
				ExecutedAt:     "2026-12-19T18:00:00Z",
				Result:         strings.Repeat("r", 8000) + fmt.Sprintf("marker-%d", index),
				SearchResult:   true,
			}},
		})
	}
	turn, err := s.AppendPendingSessionTurn(ctx, SessionTurnWrite{UserID: "alice", SessionID: key, Generation: session.Generation, UserText: "very large turn", AssistantText: "done", History: history, Pressure: SessionPromptPressure{Tokens: 1, Limit: 100, Version: "v1"}})
	if err != nil {
		t.Fatalf("large turn failed to persist: %v", err)
	}
	sessionID := mustSessionID(t, s, key, session.Generation)
	var encoded string
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT value FROM state_meta WHERE key=?`, exchangeKey(sessionID, turn.ID)).Scan(&encoded); err != nil {
		t.Fatal(err)
	}
	if len(encoded) > MaxProfileExchangeMetadataBytes {
		t.Fatalf("compact metadata bytes=%d exceeds cap", len(encoded))
	}
	state, err := decodeProfileExchange(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(state.History, `"trimmed":true`) || strings.Contains(state.History, "marker-110") || strings.Contains(state.History, toolHistoryOmittedResult) {
		t.Fatalf("large turn compact metadata was unexpectedly trimmed: %.200s", state.History)
	}
	var resultRows, truncatedRows int
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*), SUM(CASE WHEN content LIKE '%marker-%' THEN 1 ELSE 0 END) FROM messages WHERE role='tool'`).Scan(&resultRows, &truncatedRows); err != nil || resultRows != 111 || truncatedRows != 111 {
		t.Fatalf("tool rows=%d full=%d err=%v", resultRows, truncatedRows, err)
	}
	decoded, err := s.StoredToolHistory(ctx, key, turn.ID, encoded)
	if err != nil {
		t.Fatal(err)
	}
	wantTailRunes := 8000 + len(fmt.Sprintf("marker-%d", 110))
	if len(decoded.Batches) != 111 || !strings.HasSuffix(decoded.Batches[110].Calls[0].Result, "marker-110") || len([]rune(decoded.Batches[110].Calls[0].Result)) != wantTailRunes {
		t.Fatalf("hydrated large history lost content: batches=%d tail=%q", len(decoded.Batches), decoded.Batches[110].Calls[0].Result[len(decoded.Batches[110].Calls[0].Result)-20:])
	}
	var msgCount, toolCount int
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT message_count,tool_call_count FROM sessions WHERE id=?`, sessionID).Scan(&msgCount, &toolCount); err != nil || msgCount != 224 || toolCount != 111 {
		t.Fatalf("session counters msg=%d tool=%d err=%v", msgCount, toolCount, err)
	}
}

func TestAppendToolRowLimitsTrimOnlyOversizedRowEntries(t *testing.T) {
	s, _ := newProfileStateFixture(t)
	ctx := context.Background()
	key := "discord:dm:limits"
	session, err := s.ResolveSessionContext(ctx, "alice", key, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	oversizedArgs := map[string]interface{}{"payload": strings.Repeat("a", MaxToolArgumentBytes+100)}
	oversizedResult := strings.Repeat("界", MaxToolResultRunes+50)
	history := ToolHistory{Version: ToolHistoryVersion, Batches: []ToolHistoryBatch{{Calls: []ToolHistoryCall{{
		Name: "terminal", ProviderCallID: "call-limit", HistoryMode: "full", Arguments: oversizedArgs,
		Status: "succeeded", Outcome: "productive", ExecutedAt: "2026-12-19T18:00:00Z", Result: oversizedResult, SearchResult: true,
	}}}}}
	turn, err := s.AppendPendingSessionTurn(ctx, SessionTurnWrite{UserID: "alice", SessionID: key, Generation: session.Generation, UserText: "limits", AssistantText: "done", History: history, Pressure: SessionPromptPressure{Tokens: 1, Limit: 100, Version: "v1"}})
	if err != nil {
		t.Fatal(err)
	}
	var encoded string
	sessionID := mustSessionID(t, s, key, session.Generation)
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT value FROM state_meta WHERE key=?`, exchangeKey(sessionID, turn.ID)).Scan(&encoded); err != nil {
		t.Fatal(err)
	}
	decoded, err := s.StoredToolHistory(ctx, key, turn.ID, encoded)
	if err != nil {
		t.Fatal(err)
	}
	call := decoded.Batches[0].Calls[0]
	if len(call.Arguments) != 0 || !call.ArgumentsTruncated || !call.ResultTruncated || !strings.HasSuffix(call.Result, toolResultTruncatedMarker) || len([]rune(call.Result)) != MaxToolResultRunes {
		t.Fatalf("oversized row bounds not reflected in hydrated call: args=%d truncated=%v/%v resultRunes=%d", len(call.Arguments), call.ArgumentsTruncated, call.ResultTruncated, len([]rune(call.Result)))
	}
	var storedResult, storedCalls string
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT content FROM messages WHERE role='tool'`).Scan(&storedResult); err != nil {
		t.Fatal(err)
	}
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT tool_calls FROM messages WHERE finish_reason='tool_calls'`).Scan(&storedCalls); err != nil {
		t.Fatal(err)
	}
	if len([]rune(storedResult)) > MaxToolResultRunes || strings.Contains(storedCalls, strings.Repeat("a", 100)) {
		t.Fatalf("oversized data reached message rows: resultRunes=%d calls=%d", len([]rune(storedResult)), len(storedCalls))
	}
}

func TestCompactMetadataTrimFallbackPreservesAllMessageRows(t *testing.T) {
	s, _ := newProfileStateFixture(t)
	ctx := context.Background()
	key := "discord:dm:fallback"
	session, err := s.ResolveSessionContext(ctx, "alice", key, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	history := EmptyToolHistory()
	for index := 0; index < 420; index++ {
		history.Batches = append(history.Batches, ToolHistoryBatch{Calls: []ToolHistoryCall{{
			Name: "tool", ProviderCallID: strings.Repeat("p", 600), HistoryMode: "full",
			Arguments: map[string]interface{}{"n": float64(index)}, Status: "failed", Outcome: "error", ReasonCode: "test_failure",
			ExecutedAt: "2026-12-19T18:00:00Z", Result: fmt.Sprintf("result-%d", index), SearchResult: true,
		}}})
	}
	turn, err := s.AppendPendingSessionTurn(ctx, SessionTurnWrite{UserID: "alice", SessionID: key, Generation: session.Generation, UserText: "fallback", AssistantText: "done", History: history, Pressure: SessionPromptPressure{Tokens: 1, Limit: 100, Version: "v1"}})
	if err != nil {
		t.Fatalf("fallback turn failed to persist: %v", err)
	}
	sessionID := mustSessionID(t, s, key, session.Generation)
	var encoded string
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT value FROM state_meta WHERE key=?`, exchangeKey(sessionID, turn.ID)).Scan(&encoded); err != nil {
		t.Fatal(err)
	}
	if len(encoded) > MaxProfileExchangeMetadataBytes {
		t.Fatalf("fallback metadata bytes=%d", len(encoded))
	}
	state, err := decodeProfileExchange(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(state.History, `"trimmed":true`) {
		t.Fatalf("oversized compact metadata was not marked trimmed: %.200s", state.History)
	}
	var rows int
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM messages WHERE role='tool'`).Scan(&rows); err != nil || rows != 420 {
		t.Fatalf("fallback lost message rows: rows=%d err=%v", rows, err)
	}
	decoded, err := s.StoredToolHistory(ctx, key, turn.ID, encoded)
	if err != nil {
		t.Fatal(err)
	}
	if len(decoded.Batches) != 420 {
		t.Fatalf("fallback hydration batches=%d", len(decoded.Batches))
	}
	for index, batch := range decoded.Batches {
		if len(batch.Calls) != 1 || batch.Calls[0].Result != fmt.Sprintf("result-%d", index) || batch.Calls[0].Name != "tool" {
			t.Fatalf("fallback hydration lost call %d: %+v", index, batch.Calls)
		}
	}
}

func TestLegacyFullToolHistoryRowsRemainReadable(t *testing.T) {
	s, _ := newProfileStateFixture(t)
	ctx := context.Background()
	key := "discord:dm:legacy"
	session, err := s.ResolveSessionContext(ctx, "alice", key, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	history := ToolHistory{Version: ToolHistoryVersion, Batches: []ToolHistoryBatch{{Calls: []ToolHistoryCall{{
		Name: "web_search", ProviderCallID: "legacy-1", HistoryMode: "full", Arguments: map[string]interface{}{"q": "legacy"},
		Status: "succeeded", Outcome: "productive", ExecutedAt: "2026-12-18T18:00:00Z", Result: "stored-row-result", SearchResult: true,
	}}}}}
	turn, err := s.AppendPendingSessionTurn(ctx, SessionTurnWrite{UserID: "alice", SessionID: key, Generation: session.Generation, UserText: "legacy question", AssistantText: "done", History: history, Pressure: SessionPromptPressure{Tokens: 1, Limit: 100, Version: "v1"}})
	if err != nil {
		t.Fatal(err)
	}
	legacy := ToolHistory{Version: ToolHistoryVersion, Batches: []ToolHistoryBatch{{AssistantContent: "legacy content", Calls: []ToolHistoryCall{{
		Name: "web_search", ProviderCallID: "legacy-1", Arguments: map[string]interface{}{"q": "legacy"}, Status: "succeeded",
		Result: "legacy-marker-result", ExecutedAt: "2026-12-18T18:00:00Z", SearchResult: true,
	}}}}}
	legacyEncoded, _, err := EncodeToolHistory(legacy)
	if err != nil {
		t.Fatal(err)
	}
	sessionID := mustSessionID(t, s, key, session.Generation)
	var raw string
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT value FROM state_meta WHERE key=?`, exchangeKey(sessionID, turn.ID)).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	state, err := decodeProfileExchange(raw)
	if err != nil {
		t.Fatal(err)
	}
	state.History = legacyEncoded
	rewritten, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.SQL().ExecContext(ctx, `UPDATE state_meta SET value=? WHERE key=?`, string(rewritten), exchangeKey(sessionID, turn.ID)); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkSessionTurnDelivered(ctx, "alice", turn.ID); err != nil {
		t.Fatal(err)
	}
	turns, err := s.PageDeliveredSessionTurnsAfter(ctx, "alice", key, session.Generation, 0, 10)
	if err != nil || len(turns) != 1 || turns[0].ToolHistory.Batches[0].Calls[0].Result != "legacy-marker-result" {
		t.Fatalf("legacy v1 history was not read directly: %+v err=%v", turns, err)
	}
	first, _, _, err := s.SessionTranscript(ctx, "alice", sessionID, 20, 10)
	if err != nil || len(first) == 0 || first[len(first)-1].History.Batches[0].Calls[0].Result != "legacy-marker-result" {
		t.Fatalf("legacy transcript history failed: %+v err=%v", first, err)
	}
	results, err := s.DiscoverySessions(ctx, "alice", SearchFilter{Query: `"legacy-marker-result"`, Roles: map[string]bool{"tool": true}})
	if err != nil || len(results) != 1 {
		t.Fatalf("legacy search projection failed: %+v err=%v", results, err)
	}
}

func TestCompactHistoryHydrationFailsClosedOnMissingRows(t *testing.T) {
	s, _ := newProfileStateFixture(t)
	ctx := context.Background()
	key := "discord:dm:tamper"
	session, err := s.ResolveSessionContext(ctx, "alice", key, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	history := ToolHistory{Version: ToolHistoryVersion, Batches: []ToolHistoryBatch{{Calls: []ToolHistoryCall{{Name: "terminal", Status: "succeeded", Result: "ok"}}}}}
	turn, err := s.AppendPendingSessionTurn(ctx, SessionTurnWrite{UserID: "alice", SessionID: key, Generation: session.Generation, UserText: "question", AssistantText: "done", History: history, Pressure: SessionPromptPressure{Tokens: 1, Limit: 100, Version: "v1"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MarkSessionTurnDelivered(ctx, "alice", turn.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.SQL().ExecContext(ctx, `DELETE FROM messages WHERE role='tool'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PageDeliveredSessionTurnsAfter(ctx, "alice", key, session.Generation, 0, 10); !errors.Is(err, errToolHistoryInvalid) {
		t.Fatalf("missing compact-history row err=%v", err)
	}
}

func mustSessionID(t *testing.T, s *ProfileStore, key string, generation int) string {
	t.Helper()
	id, err := s.ActiveSessionID(context.Background(), s.profile, key, generation)
	if err != nil || id == "" {
		t.Fatalf("active session id for %q generation %d: %q err=%v", key, generation, id, err)
	}
	return id
}
