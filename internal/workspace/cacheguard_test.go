package workspace

import (
	"os"
	"testing"
)

func TestCacheIsAgentManaged(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	ws := NewWorkspace(root, "alice")
	allowWrite := []string{
		"cache",
		"cache/scratch/a.txt",
		"cache/scratch/nested/b.txt",
		"cache/scratch_go/x",
		"cache/processes/x",
		"cache/media/x",
		"cache/browser/scratch-abc.txt",
		"cache/browser/profile-abc",
	}
	for _, raw := range allowWrite {
		if _, _, err := ws.Resolve(raw); err != nil {
			t.Errorf("cache read denied %q: %v", raw, err)
		}
		if _, _, err := ws.ResolveWrite(raw); err != nil {
			t.Errorf("cache write rejected %q: %v", raw, err)
		}
	}
}
