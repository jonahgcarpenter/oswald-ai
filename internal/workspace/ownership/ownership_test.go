package ownership

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRegistryAllocatesStableUniqueIDsAndPersists(t *testing.T) {
	root := t.TempDir()
	reg, err := LoadRegistry(root)
	if err != nil {
		t.Fatal(err)
	}
	bob, allocated, err := reg.EnsureProfile("bob")
	if err != nil || !allocated || bob.UID != UIDBase || bob.GID != UIDBase {
		t.Fatalf("bob = %+v allocated=%t err=%v", bob, allocated, err)
	}
	alice, allocated, err := reg.EnsureProfile("alice")
	if err != nil || !allocated || alice.UID != UIDBase+1 || alice.GID != UIDBase+1 {
		t.Fatalf("alice = %+v allocated=%t err=%v", alice, allocated, err)
	}
	again, allocated, err := reg.EnsureProfile("bob")
	if err != nil || allocated || again != bob {
		t.Fatalf("bob again = %+v allocated=%t err=%v", again, allocated, err)
	}
	if err := SaveRegistry(root, reg); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(RegistryPath(root))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("registry mode = %o, want 600", info.Mode().Perm())
	}
	loaded, err := LoadRegistry(root)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := loaded.ProfileIDs("alice"); !ok || got != alice {
		t.Fatalf("loaded alice = %+v ok=%v", got, ok)
	}
	if _, _, err := loaded.EnsureProfile("default"); err == nil {
		t.Fatal("reserved default name accepted")
	}
	if err := WriteLayoutVersion(root, CurrentLayoutVersion); err != nil {
		t.Fatal(err)
	}
	version, err := ReadLayoutVersion(root)
	if err != nil || version != CurrentLayoutVersion {
		t.Fatalf("layout version = %d err=%v", version, err)
	}
}

func TestPlanProfileMapsThreeGroupsAndStateDBException(t *testing.T) {
	global := filepath.Join(t.TempDir(), ".oswald")
	root := ProfileRoot(global, "bob")
	dirs := []string{
		"cache/media", "cache/scratch", ".local/bin", "skills/ops", "memories", "cron",
		"plugins/.bin", "plugins/demo/code", "mcp/gmail", "browser/user-data", "vault",
	}
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(root, d), 0700); err != nil {
			t.Fatal(err)
		}
	}
	files := []string{
		".env", "config.yaml", "SOUL.md", "state.db", "state.db-wal",
		"skills/ops/SKILL.md", "memories/USER.md", "cron/jobs.json",
		"cache/media/pic.png", "cache/scratch/note.txt",
		"mcp/gmail/token.json", "browser/user-data/Cookies", "vault/vault.lock",
		"plugins/.bin/launcher", "plugins/demo/code/plugin.yaml", ".local/bin/tool",
	}
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(root, f), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(root, "plugins/.bin/launcher"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(root, ".local/bin/tool"), 0755); err != nil {
		t.Fatal(err)
	}
	id := Identity{UID: 20007, GID: 20007}
	report, err := PlanProfile(global, "bob", id)
	if err != nil {
		t.Fatal(err)
	}
	byRel := map[string]Entry{}
	for _, entry := range report.Entries {
		byRel[entry.Rel] = entry
	}
	assert := func(rel string, dir bool, mode os.FileMode, uid, gid int) {
		t.Helper()
		entry, ok := byRel[rel]
		if !ok {
			t.Fatalf("missing plan entry %q", rel)
		}
		if entry.Dir != dir || entry.Mode != mode || entry.UID != uid || entry.GID != gid {
			t.Fatalf("%s = dir=%t mode=%v uid=%d gid=%d, want dir=%t mode=%v uid=%d gid=%d", rel, entry.Dir, entry.Mode, entry.UID, entry.GID, dir, mode, uid, gid)
		}
	}
	assert(".", true, modeProfileRoot, 0, id.GID)
	assert("plugins", true, modeMixedContainer, 0, id.GID)
	assert("mcp", true, modeProtectedDir, 0, 0)
	assert("browser", true, modeProtectedDir, 0, 0)
	assert("vault", true, modeProtectedDir, 0, 0)
	assert(".env", false, modeProtectedFile, 0, 0)
	assert("config.yaml", false, modeProtectedFile, 0, 0)
	assert("mcp/gmail/token.json", false, modeProtectedFile, 0, 0)
	assert("state.db", false, modeStateDBFile, 0, id.GID)
	assert("state.db-wal", false, modeStateDBFile, 0, id.GID)
	assert("skills/ops", true, modeSystemDir, 0, 0)
	assert("skills/ops/SKILL.md", false, modeSystemFile, 0, 0)
	assert("cron", true, modeSystemDir, 0, 0)
	assert("cron/jobs.json", false, modeSystemFile, 0, 0)
	assert("plugins/.bin", true, modeSystemDir, 0, 0)
	assert("plugins/.bin/launcher", false, modeSystemExec, 0, 0)
	assert("cache/media", true, modeAgentDir, id.UID, id.GID)
	assert("cache/media/pic.png", false, modeAgentFile, id.UID, id.GID)
	assert("plugins/demo", true, modeAgentDir, id.UID, id.GID)
	assert("SOUL.md", false, modeAgentFile, id.UID, id.GID)
	assert(".local/bin/tool", false, modeAgentExec, id.UID, id.GID)

	if os.Geteuid() != 0 {
		if _, err := ApplyProfile(global, "bob", id); !errors.Is(err, ErrRootRequired) {
			t.Fatalf("non-root apply error = %v, want ErrRootRequired", err)
		}
	}
}

func TestPlanGlobalSelectsOnlyGlobalConfigAsProtected(t *testing.T) {
	global := filepath.Join(t.TempDir(), ".oswald")
	for _, d := range []string{"profiles", "control", "run"} {
		if err := os.MkdirAll(filepath.Join(global, d), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"config.yaml", "config.yaml.last-known-good", ".env", ".env.local", "profiles/bob"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(global, f)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(global, f), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := PlanGlobal(global)
	if err != nil {
		t.Fatal(err)
	}
	byRel := map[string]Entry{}
	for _, entry := range entries {
		byRel[entry.Rel] = entry
	}
	if byRel["."].Mode != modeGlobalRoot || byRel["profiles"].Mode != modeProfilesDir || byRel["control"].Mode != modeControlDir || byRel["run"].Mode != modeRunDir {
		t.Fatalf("global dir modes = %+v", byRel)
	}
	for _, rel := range []string{".env", ".env.local", "config.yaml", "config.yaml.last-known-good"} {
		entry, ok := byRel[rel]
		if !ok || entry.Mode != modeGlobalConfig || entry.UID != 0 || entry.GID != 0 {
			t.Fatalf("global config %s = %+v ok=%v", rel, entry, ok)
		}
	}
}
