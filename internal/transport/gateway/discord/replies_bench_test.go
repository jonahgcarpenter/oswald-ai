package discord

import (
	"fmt"
	"testing"
	"time"
)

func BenchmarkLookupReply(b *testing.B) {
	index := make(map[string]replyContext, 2000)
	now := time.Now()
	for i := 0; i < 2000; i++ {
		index[fmt.Sprintf("synthetic-msg-%04d", i)] = replyContext{CreatedAt: now}
	}
	dg := &Gateway{replyIndex: index}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, ok := dg.lookupReply("synthetic-msg-0000"); !ok {
			b.Fatal("missing reply entry")
		}
	}
}
