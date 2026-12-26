package memory

import (
	"strings"
	"testing"
)

func BenchmarkProjectToolResult(b *testing.B) {
	short := strings.Repeat("a", 1000)
	long := strings.Repeat("b", 12000)
	b.Run("short", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = ProjectToolResult(short)
		}
	})
	b.Run("long", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = ProjectToolResult(long)
		}
	})
}
