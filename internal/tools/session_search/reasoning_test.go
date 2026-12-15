package session_search

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jonahgcarpenter/oswald-ai/internal/session/memory"
)

func deliverWithReasoning(t *testing.T, store *memory.ProfileStore, key, userText, answer, reasoning string) {
	t.Helper()
	session, err := store.ResolveSessionContext(context.Background(), store.Profile(), key, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	turn, err := store.AppendPendingSessionTurn(context.Background(), memory.SessionTurnWrite{
		UserID: store.Profile(), SessionID: key, Generation: session.Generation,
		UserText: userText, AssistantText: answer, AssistantReasoning: reasoning,
		AssistantFinishReason: "stop", Pressure: memory.SessionPromptPressure{Tokens: 1, Limit: 100, Version: "v1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkSessionTurnDelivered(context.Background(), store.Profile(), turn.ID); err != nil {
		t.Fatal(err)
	}
}

func assistantMessage(t *testing.T, envelope map[string]interface{}) map[string]interface{} {
	t.Helper()
	messages, _ := envelope["messages"].([]interface{})
	for _, raw := range messages {
		message, _ := raw.(map[string]interface{})
		if message["role"] == "assistant" {
			return message
		}
	}
	t.Fatalf("assistant message missing: %+v", envelope)
	return nil
}

func TestIncludeReasoningDefaultsOffAndOptsIn(t *testing.T) {
	store, ctx := newSearchFixture(t)
	deliverWithReasoning(t, store, "discord:dm:123", "fixture question", "fixture answer", "private reasoning trace")
	id := sessionIDForKey(t, store, "discord:dm:123")

	plain := run(t, store, ctx, map[string]interface{}{"session_id": id})
	message := assistantMessage(t, plain)
	if _, exists := message["reasoning"]; exists {
		t.Fatalf("reasoning leaked with default off: %+v", message)
	}

	withReasoning := run(t, store, ctx, map[string]interface{}{"session_id": id, "include_reasoning": true})
	message = assistantMessage(t, withReasoning)
	if message["reasoning"] != "private reasoning trace" {
		t.Fatalf("reasoning missing with flag on: %+v", message)
	}
	if _, exists := message["reasoning_truncated"]; exists {
		t.Fatalf("short reasoning marked truncated: %+v", message)
	}

	scroll := run(t, store, ctx, map[string]interface{}{"session_id": id, "around_message_id": message["id"], "window": float64(1), "include_reasoning": true})
	if got := assistantMessage(t, scroll)["reasoning"]; got != "private reasoning trace" {
		t.Fatalf("scroll reasoning = %v", got)
	}

	discover := run(t, store, ctx, map[string]interface{}{"query": "fixture", "include_reasoning": true})
	results, _ := discover["results"].([]interface{})
	if len(results) == 0 {
		t.Fatalf("discovery empty: %+v", discover)
	}
	top, _ := results[0].(map[string]interface{})
	if nested := assistantMessage(t, top); nested["reasoning"] != "private reasoning trace" {
		t.Fatalf("discover reasoning = %v", nested["reasoning"])
	}

	browse := run(t, store, ctx, map[string]interface{}{"include_reasoning": true})
	if browse["mode"] != "browse" {
		t.Fatalf("browse with flag failed: %+v", browse)
	}

	// A wrong type is rejected rather than coerced.
	if _, err := NewHandler(store)(ctx, map[string]interface{}{"session_id": id, "include_reasoning": "yes"}); err == nil {
		t.Fatal("non-boolean include_reasoning accepted")
	}
}

func TestReasoningTruncationAndDetailPagination(t *testing.T) {
	store, ctx := newSearchFixture(t)
	reasoning := strings.Repeat("界", 5000)
	deliverWithReasoning(t, store, "discord:dm:123", "long trace question", "long trace answer", reasoning)
	id := sessionIDForKey(t, store, "discord:dm:123")

	read := run(t, store, ctx, map[string]interface{}{"session_id": id, "include_reasoning": true})
	message := assistantMessage(t, read)
	if message["reasoning_truncated"] != true || message["original_reasoning_chars"] != float64(5000) {
		t.Fatalf("truncation markers missing: %+v", message)
	}
	if got := utf8.RuneCountInString(message["reasoning"].(string)); got != messageContentRunes {
		t.Fatalf("reasoning clamp = %d want %d", got, messageContentRunes)
	}
	messageID := int64(message["id"].(float64))

	if _, err := NewHandler(store)(ctx, map[string]interface{}{"message_id": messageID}); err == nil {
		t.Fatal("detail without session_id accepted")
	}
	if _, err := NewHandler(store)(ctx, map[string]interface{}{"session_id": id, "message_id": messageID, "query": "conflict"}); err == nil {
		t.Fatal("detail with conflicting query accepted")
	}
	if _, err := NewHandler(store)(ctx, map[string]interface{}{"session_id": id, "message_id": messageID, "reasoning_offset": float64(-1)}); err == nil {
		t.Fatal("negative reasoning_offset accepted")
	}

	var rebuilt strings.Builder
	offset := 0
	for {
		envelope := run(t, store, ctx, map[string]interface{}{
			"session_id": id, "message_id": float64(messageID),
			"reasoning_offset": float64(offset), "reasoning_limit": float64(4000),
		})
		if envelope["mode"] != "reasoning" || envelope["message_id"] != float64(messageID) || envelope["reasoning_total_chars"] != float64(5000) {
			t.Fatalf("reasoning envelope malformed: %+v", envelope)
		}
		chunk := envelope["reasoning"].(string)
		rebuilt.WriteString(chunk)
		if envelope["returned_chars"] != float64(utf8.RuneCountInString(chunk)) {
			t.Fatalf("returned_chars mismatch: %+v", envelope)
		}
		hasMore, _ := envelope["reasoning_has_more"].(bool)
		if !hasMore {
			break
		}
		next := int(envelope["next_reasoning_offset"].(float64))
		if next <= offset {
			t.Fatalf("pagination did not advance: %+v", envelope)
		}
		offset = next
	}
	if rebuilt.String() != reasoning {
		t.Fatalf("reconstructed reasoning length=%d want=%d", utf8.RuneCountInString(rebuilt.String()), utf8.RuneCountInString(reasoning))
	}

	// Non-assistant message ids cannot be fetched as reasoning.
	userID := int64(read["messages"].([]interface{})[0].(map[string]interface{})["id"].(float64))
	if _, err := NewHandler(store)(ctx, map[string]interface{}{"session_id": id, "message_id": userID}); err == nil {
		t.Fatal("user message accepted as reasoning detail")
	}
}

func TestSearchEnvelopeStaysBoundedWithReasoning(t *testing.T) {
	reasoning := strings.Repeat("reasoning-trace-", 500)
	messages := make([]messageJSON, 0, 10)
	for i := 0; i < 10; i++ {
		messages = append(messages, messageJSON{ID: int64(i + 1), Role: "assistant", Content: strings.Repeat("content ", 200), Reasoning: reasoning, ReasoningTruncated: true, OriginalReasoningChars: utf8.RuneCountInString(reasoning)})
	}
	encoded, err := marshalBounded(readEnvelope{Success: true, Mode: "read", SessionID: "ses_synthetic", Messages: messages})
	if err != nil {
		t.Fatal(err)
	}
	if utf8.RuneCountInString(encoded) > envelopeRunes {
		t.Fatalf("envelope size %d exceeds %d", utf8.RuneCountInString(encoded), envelopeRunes)
	}
	var decoded map[string]interface{}
	if err := json.Unmarshal([]byte(encoded), &decoded); err != nil {
		t.Fatalf("invalid JSON envelope: %v", err)
	}
}
