package budget

import (
	"encoding/json"
	"unicode/utf8"

	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm"
)

const (
	messageTokenOverhead = 12
	imageTokenEstimate   = 768
)

// EstimateCompletedRequest adds the completed exchange to the original prompt
// estimate without counting its current user text twice.
func EstimateCompletedRequest(promptTokens int, currentUserText string, exchange []llm.ChatMessage) int {
	userOnly := EstimateMessageTokens(llm.ChatMessage{Role: "user", Content: currentUserText})
	pressure := promptTokens + EstimateMessagesTokens(exchange) - userOnly
	if pressure < 0 {
		return 0
	}
	return pressure
}

// EstimateRequest estimates the input tokens consumed by messages and tool
// schemas in one model request.
func EstimateRequest(messages []llm.ChatMessage, tools []llm.Tool) int {
	return EstimateRequestWithToolTokens(messages, EstimateToolTokens(tools))
}

// EstimateRequestWithToolTokens estimates request input tokens using a tool
// schema token count already computed by EstimateToolTokens.
func EstimateRequestWithToolTokens(messages []llm.ChatMessage, toolTokens int) int {
	total := toolTokens
	for _, msg := range messages {
		total += estimateMessageTokens(msg)
	}
	return total
}

// EstimateMessagesTokens estimates the input tokens consumed by a message slice
// without a tool catalog.
func EstimateMessagesTokens(messages []llm.ChatMessage) int {
	return EstimateRequestWithToolTokens(messages, 0)
}

// EstimateMessageTokens estimates the input tokens consumed by one message.
func EstimateMessageTokens(msg llm.ChatMessage) int {
	return estimateMessageTokens(msg)
}

// EstimateToolTokens estimates the input tokens consumed by a tool catalog.
func EstimateToolTokens(tools []llm.Tool) int {
	return estimateToolTokens(tools)
}

func estimateMessageTokens(msg llm.ChatMessage) int {
	tokens := estimateTextTokens(msg.Role, msg.Content, msg.Thinking, msg.ToolName, msg.ToolCallID)
	for _, tc := range msg.ToolCalls {
		tokens += estimateTextTokens(tc.ID, tc.Function.Name, "function")
		if encoded, err := json.Marshal(tc.Function.Arguments); err == nil {
			tokens += estimateTextTokens(string(encoded))
		}
	}
	return tokens + messageTokenOverhead + len(msg.Images)*imageTokenEstimate
}

func estimateToolTokens(tools []llm.Tool) int {
	if len(tools) == 0 {
		return 0
	}
	encoded, err := json.Marshal(tools)
	if err != nil {
		return len(tools) * 64
	}
	return estimateTextTokens(string(encoded)) + 32
}

func estimateTextTokens(values ...string) int {
	asciiCount := 0
	nonASCIIcount := 0
	for _, value := range values {
		for i := 0; i < len(value); {
			if value[i] < utf8.RuneSelf {
				asciiCount++
				i++
				continue
			}
			_, size := utf8.DecodeRuneInString(value[i:])
			nonASCIIcount++
			i += size
		}
	}
	return (asciiCount+3)/4 + nonASCIIcount
}
