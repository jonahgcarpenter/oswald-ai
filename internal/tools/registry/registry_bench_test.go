package registry

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm"
)

func BenchmarkLLMToolsForVisibility(b *testing.B) {
	r := New(config.NewLogger(config.LevelError))
	for i := 0; i < 40; i++ {
		if err := r.RegisterDefinition(llm.ToolDefinition{
			Name:        fmt.Sprintf("synthetic.tool_%02d", i),
			Description: strings.Repeat("synthetic description ", 6),
			Parameters:  llm.ToolParameters{Type: "object", Properties: map[string]llm.ToolParameterProperty{"query": {Type: "string"}}},
		}); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = r.LLMToolsForVisibility(ToolVisibility{})
	}
}
