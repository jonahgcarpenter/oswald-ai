package web_search

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jonahgcarpenter/oswald-ai/internal/providers/web"
)

func BenchmarkBoundToolResponse(b *testing.B) {
	results := make([]web.SearchResult, 0, 100)
	for i := 0; i < 100; i++ {
		results = append(results, web.SearchResult{
			Title:   fmt.Sprintf("Synthetic result %d", i+1),
			URL:     fmt.Sprintf("https://example.com/result/%d", i+1),
			Snippet: strings.Repeat("synthetic search snippet text ", 12),
		})
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		response, _, err := boundToolResponse(web.SearchResponse{Results: results})
		if err != nil || len(response.Results) == 0 {
			b.Fatal("bound failed")
		}
	}
}
