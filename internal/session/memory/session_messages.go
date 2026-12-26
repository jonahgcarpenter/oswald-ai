package memory

import (
	"fmt"

	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm"
)

// SessionTurnMessages renders a complete exchange with correlated native tools.
// Long tool results are projected (head+tail with an explicit marker) so one
// turn cannot consume the window; the full text stays persisted and searchable.
func SessionTurnMessages(turn SessionTurn) []llm.ChatMessage {
	messages := []llm.ChatMessage{{Role: "user", Content: turn.UserText}}
	for batchIndex, batch := range turn.ToolHistory.Batches {
		assistant := llm.ChatMessage{Role: "assistant", Content: batch.AssistantContent}
		callIDs := make([]string, len(batch.Calls))
		for callIndex := range batch.Calls {
			callIDs[callIndex] = fmt.Sprintf("hist_%d_%d_%d", turn.ID, batchIndex+1, callIndex+1)
		}
		for callIndex, call := range batch.Calls {
			assistant.ToolCalls = append(assistant.ToolCalls, llm.ToolCall{ID: callIDs[callIndex], Function: llm.ToolFunction{Name: call.Name, Arguments: call.Arguments}})
		}
		messages = append(messages, assistant)
		for callIndex, call := range batch.Calls {
			content := ProjectToolResult(call.Result)
			if call.Name == "vision_analyze" {
				content = "[Historical image tool result; image bytes are omitted and are not loaded in this turn. Visibility and delivery statements below describe the original turn. Use vision_analyze with an available image source if needed.]\n\n" + content
			}
			messages = append(messages, llm.ChatMessage{Role: "tool", ToolName: call.ToolResultName(), ToolCallID: callIDs[callIndex], Content: content})
		}
	}
	return append(messages, llm.ChatMessage{Role: "assistant", Content: turn.AssistantText})
}
