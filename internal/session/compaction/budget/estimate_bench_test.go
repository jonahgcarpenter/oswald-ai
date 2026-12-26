package budget

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm"
)

func BenchmarkEstimateRequestMixedContent(b *testing.B) {
	messages := make([]llm.ChatMessage, 0, 200)
	for i := 0; i < 200; i++ {
		messages = append(messages, llm.ChatMessage{
			Role:    "user",
			Content: fmt.Sprintf("synthetic message %d ", i) + strings.Repeat("alpha beta gamma delta ", 20),
			ToolCalls: []llm.ToolCall{{
				ID:       fmt.Sprintf("call_%d", i),
				Function: llm.ToolFunction{Name: "synthetic.search", Arguments: map[string]interface{}{"query": "synthetic fixture", "limit": 5}},
			}},
		})
	}
	tools := make([]llm.Tool, 0, 16)
	for i := 0; i < 16; i++ {
		tools = append(tools, llm.Tool{Type: "function", Function: llm.ToolDefinition{
			Name:        fmt.Sprintf("synthetic.tool_%d", i),
			Description: strings.Repeat("synthetic description ", 10),
			Parameters:  llm.ToolParameters{Type: "object", Properties: map[string]llm.ToolParameterProperty{"query": {Type: "string"}}},
		}})
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = EstimateRequest(messages, tools)
	}
}
