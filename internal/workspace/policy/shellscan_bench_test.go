package policy

import "testing"

func BenchmarkScanUnrecoverable(b *testing.B) {
	commands := []string{
		"rm -rf /tmp/synthetic-build-tree",
		"find /tmp/synthetic-root -delete",
		"echo synthetic command with several tokens && ls -la /tmp",
		"rm -rf /etc && find / -delete",
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, command := range commands {
			_, _ = ScanUnrecoverable(command)
		}
	}
}
