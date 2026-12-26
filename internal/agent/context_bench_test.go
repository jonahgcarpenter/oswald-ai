package agent

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm"
	"github.com/jonahgcarpenter/oswald-ai/internal/session/memory"
)

func benchmarkTurns(count int) []memory.SessionTurn {
	turns := make([]memory.SessionTurn, 0, count)
	for i := 0; i < count; i++ {
		turns = append(turns, memory.SessionTurn{
			ID:            int64(i + 1),
			UserText:      fmt.Sprintf("Synthetic benchmark request %d: summarize the fixture state.", i+1),
			AssistantText: "Synthetic benchmark answer with enough repeated detail to exercise token estimation. " + strings.Repeat("detail ", 12),
			ToolNames:     []string{"synthetic.search"},
			ToolHistory: memory.ToolHistory{
				Version: memory.ToolHistoryVersion,
				Batches: []memory.ToolHistoryBatch{{Calls: []memory.ToolHistoryCall{{
					Name:      "synthetic.search",
					Arguments: map[string]interface{}{"query": "synthetic fixture"},
					Status:    "succeeded",
					Outcome:   "productive",
					Result:    strings.Repeat("synthetic tool output line ", 40),
				}}}},
			},
		})
	}
	return turns
}

func benchmarkTools() []llm.Tool {
	tools := make([]llm.Tool, 0, 12)
	for i := 0; i < 12; i++ {
		tools = append(tools, llm.Tool{
			Type: "function",
			Function: llm.ToolDefinition{
				Name:        fmt.Sprintf("synthetic.tool_%d", i),
				Description: strings.Repeat("synthetic tool description ", 8),
				Parameters: llm.ToolParameters{
					Type: "object",
					Properties: map[string]llm.ToolParameterProperty{
						"query": {Type: "string", Description: "synthetic query parameter"},
						"count": {Type: "integer", Description: "synthetic count parameter"},
					},
					Required: []string{"query"},
				},
			},
		})
	}
	return tools
}

func BenchmarkAssemblePromptContext(b *testing.B) {
	turns := benchmarkTurns(60)
	tools := benchmarkTools()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = AssemblePromptContext("synthetic deployment policy", "synthetic context block", "current synthetic prompt", nil, "", 0, turns, tools, 1_000_000)
	}
}
