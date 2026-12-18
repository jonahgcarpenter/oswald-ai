package memory

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/requestctx"
)

func validTurnWrite(key string, generation int) SessionTurnWrite {
	return SessionTurnWrite{UserID: "alice", SessionID: key, Generation: generation, UserText: "hello", AssistantText: "done", Pressure: SessionPromptPressure{Tokens: 1, Limit: 100, Version: "v1"}}
}

func TestAppendPendingSessionTurnValidationCodes(t *testing.T) {
	s, _ := newProfileStateFixture(t)
	ctx := context.Background()
	key := "discord:dm:123"
	session, err := s.ResolveSessionContext(ctx, "alice", key, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	long513 := strings.Repeat("x", 513)
	long257 := strings.Repeat("y", 257)
	manyNames := make([]string, 51)
	for i := range manyNames {
		manyNames[i] = "tool"
	}
	cases := []struct {
		name   string
		mutate func(*SessionTurnWrite)
		want   string
	}{
		{"artifacts", func(w *SessionTurnWrite) {
			for i := 0; i < 5; i++ {
				w.Images = append(w.Images, requestctx.InputImage{ID: "a", ImageID: "b", Version: 1})
			}
		}, "session_turn_artifacts"},
		{"text", func(w *SessionTurnWrite) { w.AssistantText = "  " }, "session_turn_text"},
		{"pressure tokens", func(w *SessionTurnWrite) { w.Pressure.Tokens = -1 }, "session_turn_pressure"},
		{"pressure limit", func(w *SessionTurnWrite) { w.Pressure.Limit = 0 }, "session_turn_pressure"},
		{"pressure version", func(w *SessionTurnWrite) { w.Pressure.Version = "" }, "session_turn_pressure"},
		{"finish reason", func(w *SessionTurnWrite) { w.AssistantFinishReason = strings.Repeat("z", 65) }, "session_turn_finish_reason"},
		{"agent stop reason", func(w *SessionTurnWrite) { w.AssistantAgentStopReason = strings.Repeat("z", 65) }, "session_turn_agent_stop_reason"},
		{"reasoning", func(w *SessionTurnWrite) { w.AssistantReasoning = "\xff" }, "session_turn_reasoning"},
		{"token count", func(w *SessionTurnWrite) { w.AssistantTokenCount = -1 }, "session_turn_token_count"},
		{"platform message id", func(w *SessionTurnWrite) { w.UserPlatformMessageID = long513 }, "session_turn_platform_message_id"},
		{"model", func(w *SessionTurnWrite) { w.Model = strings.Repeat("m", 257) }, "session_turn_model"},
		{"billing scope", func(w *SessionTurnWrite) { w.BillingProvider = long513 }, "session_turn_billing_scope"},
		{"model config", func(w *SessionTurnWrite) { w.ModelConfig = "not-json" }, "session_turn_model_config"},
		{"chat identity", func(w *SessionTurnWrite) { w.ChatID = long513 }, "session_turn_chat_identity"},
		{"chat type", func(w *SessionTurnWrite) { w.ChatType = "party" }, "session_turn_chat_type"},
		{"chat display name", func(w *SessionTurnWrite) { w.ChatDisplayName = long257 }, "session_turn_chat_display_name"},
		{"platform", func(w *SessionTurnWrite) { w.Platform = strings.Repeat("p", 65) }, "session_turn_platform"},
		{"transport profile", func(w *SessionTurnWrite) { w.TransportProfile = "Bad Name!" }, "session_turn_transport_profile"},
		{"platform user id", func(w *SessionTurnWrite) { w.PlatformUserID = long513 }, "session_turn_platform_user_id"},
		{"platform display name", func(w *SessionTurnWrite) { w.PlatformDisplayName = long257 }, "session_turn_platform_display_name"},
		{"system prompt hash", func(w *SessionTurnWrite) { w.SystemPromptHash = "abc" }, "session_turn_system_prompt_hash"},
		{"system prompt text", func(w *SessionTurnWrite) {
			w.SystemPromptText = strings.Repeat("s", 1024*1024+1)
		}, "session_turn_system_prompt_text"},
		{"activity", func(w *SessionTurnWrite) { w.ActivityDescription = long257 }, "session_turn_activity"},
		{"tool content", func(w *SessionTurnWrite) {
			w.History = ToolHistory{Batches: []ToolHistoryBatch{{AssistantContent: strings.Repeat("c", 128*1024+1)}}}
		}, "session_turn_tool_content"},
		{"tool result", func(w *SessionTurnWrite) {
			w.History = ToolHistory{Batches: []ToolHistoryBatch{{Calls: []ToolHistoryCall{{Result: "\xff"}}}}}
		}, "session_turn_tool_result"},
		{"tool reasoning", func(w *SessionTurnWrite) {
			w.History = ToolHistory{Batches: []ToolHistoryBatch{{AssistantReasoning: "\xff", Calls: []ToolHistoryCall{{Name: "tool", Status: "succeeded"}}}}}
		}, "session_turn_reasoning"},
		{"tools", func(w *SessionTurnWrite) { w.ToolNames = manyNames }, "session_turn_tools"},
		{"tool name", func(w *SessionTurnWrite) { w.ToolNames = []string{strings.Repeat("n", 129)} }, "session_turn_tool_name"},
		{"image", func(w *SessionTurnWrite) {
			w.Images = []requestctx.InputImage{{ID: "a", ImageID: strings.Repeat("i", 65), Version: 1}}
		}, "session_turn_image"},
	}
	for _, tc := range cases {
		write := validTurnWrite(key, session.Generation)
		tc.mutate(&write)
		_, err := s.AppendPendingSessionTurn(ctx, write)
		if err == nil {
			t.Fatalf("%s: expected validation failure", tc.name)
		}
		if got := config.ErrorCode(err); got != tc.want {
			t.Fatalf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestDecodeProfileExchangeMetadataCode(t *testing.T) {
	if _, err := decodeProfileExchange("corrupt"); err == nil || config.ErrorCode(err) != "session_turn_metadata" {
		t.Fatalf("got %v", err)
	}
}
