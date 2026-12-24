package discord

import (
	"fmt"
	"strings"
	"testing"
)

func TestSplitMessageBalancesFencesAcrossChunks(t *testing.T) {
	var code []string
	for i := 0; i < 12; i++ {
		code = append(code, fmt.Sprintf("fmt.Println(\"line-%02d\")", i))
	}
	text := "Before\n```go\n" + strings.Join(code, "\n") + "\n```\nAfter"
	const limit = 60
	chunks := splitMessage(text, limit)
	if len(chunks) < 3 {
		t.Fatalf("expected multiple chunks, got %d: %q", len(chunks), chunks)
	}
	for i, chunk := range chunks {
		if discordContentLength(chunk) > limit {
			t.Fatalf("chunk %d exceeds limit %d: %d %q", i, limit, discordContentLength(chunk), chunk)
		}
		if strings.Count(chunk, "```")%2 != 0 {
			t.Fatalf("chunk %d has unbalanced fence: %q", i, chunk)
		}
	}
	if !strings.HasSuffix(chunks[0], "\n```") {
		t.Fatalf("first chunk did not close open fence: %q", chunks[0])
	}
	if !strings.HasPrefix(chunks[1], "```go\n") {
		t.Fatalf("continuation chunk did not reopen fence: %q", chunks[1])
	}
	joined := strings.Join(chunks, "\n")
	for _, line := range code {
		if !strings.Contains(joined, line) {
			t.Fatalf("code line missing from chunks: %q", line)
		}
	}
	if !strings.Contains(joined, "After") {
		t.Fatalf("text after fence missing: %q", joined)
	}

	closed := splitMessage("intro\n```go\nfmt.Println(\"hello\")", limit)
	if len(closed) != 1 || !strings.HasSuffix(closed[0], "\n```") || strings.Count(closed[0], "```")%2 != 0 {
		t.Fatalf("unclosed fence was not balanced: %q", closed)
	}
}

func TestDiscordPreviewTextBalancesLongFence(t *testing.T) {
	text := "```go\n" + strings.Repeat("fmt.Println(\"hello\")\n", 200) + "```"
	preview := discordPreviewText(text)
	if discordContentLength(preview) > 2000 || strings.Count(preview, "```")%2 != 0 || !strings.HasSuffix(preview, discordStreamCursor) {
		t.Fatalf("long fence preview unbalanced or oversized: units=%d text=%q", discordContentLength(preview), preview)
	}
}

func TestTruncateDiscordTextBalancesFence(t *testing.T) {
	openFence := "**Security review**\n```bash\n" + strings.Repeat("echo synthetic-payload\n", 300) + "```\nReply /approve"
	truncated := truncateDiscordText(openFence, 2000)
	if discordContentLength(truncated) > 2000 || strings.Count(truncated, "```")%2 != 0 || !strings.Contains(truncated, "\n...\n```") {
		t.Fatalf("open-fence truncation unbalanced or oversized: units=%d text=%q", discordContentLength(truncated), truncated)
	}

	closedFence := "```go\n" + strings.Repeat("x", 10) + "\n```\n" + strings.Repeat("y", 200)
	closed := truncateDiscordText(closedFence, 50)
	if discordContentLength(closed) > 50 || strings.Count(closed, "```")%2 != 0 || !strings.HasSuffix(closed, "...") {
		t.Fatalf("closed-fence truncation unbalanced or oversized: units=%d text=%q", discordContentLength(closed), closed)
	}
}
