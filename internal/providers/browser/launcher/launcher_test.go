package launcher

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWithSandboxBypass(t *testing.T) {
	// An explicit operator flag is never duplicated.
	explicit := withSandboxBypass([]string{"--headless=new", "--no-sandbox"})
	for _, arg := range explicit {
		if arg == "--disable-dev-shm-usage" {
			t.Fatal("operator --no-sandbox gained bypass flags")
		}
	}
	got := withSandboxBypass([]string{"--headless=new"})
	hasBypass := false
	for _, arg := range got {
		if arg == "--no-sandbox" {
			hasBypass = true
		}
	}
	if hasBypass != NeedsSandboxBypass() {
		t.Fatalf("bypass = %v, need = %v", hasBypass, NeedsSandboxBypass())
	}
	if !hasBypass {
		if len(got) != 1 || got[0] != "--headless=new" {
			t.Fatalf("flags mutated without bypass: %q", got)
		}
	} else if len(got) != 3 {
		t.Fatalf("bypass flags = %q", got)
	}
	// Caller slices are never mutated in place.
	extra := []string{"--headless=new"}
	_ = withSandboxBypass(extra)
	if len(extra) != 1 {
		t.Fatalf("input slice mutated: %q", extra)
	}
}

func TestSessionDirLivesUnderCache(t *testing.T) {
	root := t.TempDir()
	dir, err := sessionDir(root)
	if err != nil {
		t.Fatal(err)
	}
	wantBase := filepath.Join(root, "cache", "browser") + string(filepath.Separator)
	if !strings.HasPrefix(dir, wantBase) {
		t.Fatalf("session dir = %q, want under %q", dir, wantBase)
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		t.Fatalf("session dir = %+v %v", info, err)
	}
	again, err := sessionDir(root)
	if err != nil || again == dir {
		t.Fatalf("session ids collide: %q %q %v", dir, again, err)
	}
}

func TestSweepStaleProfiles(t *testing.T) {
	root := t.TempDir()
	stale, err := sessionDir(root)
	if err != nil {
		t.Fatal(err)
	}
	// A fresh session dir proves the sweeper only runs at startup: a live
	// backend session must never be reaped by age here.
	if got := SweepStaleProfiles(root); got != 1 {
		t.Fatalf("reaped %d, want 1", got)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatal("stale session dir survived")
	}
	if got := SweepStaleProfiles(root); got != 0 {
		t.Fatalf("empty sweep reaped %d", got)
	}
	if got := SweepStaleProfiles(""); got != 0 {
		t.Fatalf("empty root sweep reaped %d", got)
	}
}

func TestPersistentProfilePathsAndReleaseKeepDirectory(t *testing.T) {
	root := t.TempDir()
	dir := PersistentProfileDir(root)
	if want := filepath.Join(root, "browser", "user-data"); dir != want {
		t.Fatalf("persistent dir = %q, want %q", dir, want)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "Cookies")
	if err := os.WriteFile(marker, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	ReleaseProcess(&LaunchedBrowser{Dir: dir, Persistent: true}, true)
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("persistent directory removed by ReleaseProcess")
	}
	ephemeral := filepath.Join(root, "cache", "browser", "profile-test")
	if err := os.MkdirAll(ephemeral, 0700); err != nil {
		t.Fatal(err)
	}
	ReleaseProcess(&LaunchedBrowser{Dir: ephemeral}, true)
	if _, err := os.Stat(ephemeral); !os.IsNotExist(err) {
		t.Fatal("ephemeral directory survived ReleaseProcess")
	}
}

func TestPrepareReplacementAndRestore(t *testing.T) {
	root := t.TempDir()
	active := PersistentProfileDir(root)
	if err := os.MkdirAll(active, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(active, "old"), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	prev, err := PrepareReplacement(root)
	if err != nil {
		t.Fatal(err)
	}
	if prev == "" {
		t.Fatal("expected previous profile path")
	}
	if _, err := os.Stat(filepath.Join(active, "old")); !os.IsNotExist(err) {
		t.Fatal("old profile content survived swap")
	}
	if info, err := os.Stat(active); err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		t.Fatalf("fresh profile = %+v %v", info, err)
	}
	RestoreReplacement(root, prev)
	if data, err := os.ReadFile(filepath.Join(active, "old")); err != nil || string(data) != "old" {
		t.Fatalf("restored profile = %q %v", data, err)
	}
}
