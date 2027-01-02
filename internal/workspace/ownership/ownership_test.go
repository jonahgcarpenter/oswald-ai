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
	if err != nil || !allocated || bob.UID != UIDBase || bob.GID != UIDBase || bob.Browser == nil || bob.Browser.UID != UIDBase+1 || bob.MCP == nil || bob.MCP.UID != UIDBase+2 {
		t.Fatalf("bob = %+v allocated=%t err=%v", bob, allocated, err)
	}
	alice, allocated, err := reg.EnsureProfile("alice")
	if err != nil || !allocated || alice.UID != UIDBase+3 || alice.GID != UIDBase+3 || alice.Browser == nil || alice.Browser.UID != UIDBase+4 || alice.MCP == nil || alice.MCP.UID != UIDBase+5 {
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
	if info.Mode().Perm() != 0640 {
		t.Fatalf("registry mode = %o, want 640", info.Mode().Perm())
	}
	loaded, err := LoadRegistry(root)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := loaded.ProfileIDs("alice"); !ok || got.UID != alice.UID || got.GID != alice.GID || got.Browser == nil || got.Browser.UID != alice.Browser.UID || got.MCP == nil || got.MCP.UID != alice.MCP.UID {
		t.Fatalf("loaded alice = %+v ok=%v", got, ok)
	}
	if id, allocated, err := loaded.EnsureProfile("default"); err != nil || !allocated || id.UID <= UIDBase {
		t.Fatalf("default profile identity = %+v allocated=%t err=%v", id, allocated, err)
	}
	if _, _, err := loaded.EnsureProfile("Bad"); err == nil {
		t.Fatal("invalid profile name accepted")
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
		"plugins/.bin", "plugins/demo/code", "mcp/gmail", "browser/user-data", "vault", "providers/acct",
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
		"providers/acct/auth.json", "config.yaml.last-known-good",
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
	browser := &RoleIdentity{UID: 20008, GID: 20008}
	mcp := &RoleIdentity{UID: 20009, GID: 20009}
	id := Identity{UID: 20007, GID: 20007, Browser: browser, MCP: mcp}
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
	assert("mcp", true, modeProtectedDir, 20009, ServiceGID)
	assert("browser", true, modeProtectedDir, 20008, ServiceGID)
	assert("vault", true, modeProtectedDir, 0, ServiceGID)
	assert(".env", false, modeProtectedFile, 0, ServiceGID)
	assert("config.yaml", false, modeProtectedFile, 0, ServiceGID)
	assert("config.yaml.last-known-good", false, modeProtectedFile, 0, ServiceGID)
	assert("providers", true, modeProtectedDir, 0, ServiceGID)
	assert("providers/acct/auth.json", false, modeProtectedFile, 0, ServiceGID)
	assert("mcp/gmail/token.json", false, modeProtectedFile, 20009, ServiceGID)
	assert("state.db", false, modeStateDBFile, ServiceUID, id.GID)
	assert("state.db-wal", false, modeStateDBFile, ServiceUID, id.GID)
	assert("skills/ops", true, modeSystemDir, 0, ServiceGID)
	assert("skills/ops/SKILL.md", false, modeSystemFile, 0, ServiceGID)
	assert("cron", true, modeSystemDir, 0, ServiceGID)
	assert("cron/jobs.json", false, modeSystemFile, 0, ServiceGID)
	assert("plugins/.bin", true, modeSystemDir, 0, ServiceGID)
	assert("plugins/.bin/launcher", false, modeSystemExec, 0, ServiceGID)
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
		if !ok || entry.Mode != modeGlobalConfig || entry.UID != 0 || entry.GID != ServiceGID {
			t.Fatalf("global config %s = %+v ok=%v", rel, entry, ok)
		}
	}
}
func TestLegacyDefaultRelocationPlan(t *testing.T) {
	global := filepath.Join(t.TempDir(), ".oswald")
	for _, d := range []string{"profiles", "cache/media", "browser"} {
		if err := os.MkdirAll(filepath.Join(global, d), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"config.yaml", ".env", "SOUL.md", "state.db", "cache/media/pic.png", "browser/Cookies"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(global, f)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(global, f), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	moves, err := MigrateLegacyDefault(global, false)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"SOUL.md": true, "state.db": true, "cache": true, "browser": true}
	if len(moves) != len(want) {
		t.Fatalf("moves = %v", moves)
	}
	for _, name := range moves {
		if !want[name] {
			t.Fatalf("unexpected move %q", name)
		}
	}
	if _, err := os.Stat(filepath.Join(global, "profiles", "default")); !os.IsNotExist(err) {
		t.Fatal("dry-run moved entries")
	}
	if os.Geteuid() != 0 {
		if _, err := MigrateLegacyDefault(global, true); !errors.Is(err, ErrRootRequired) {
			t.Fatalf("non-root apply error = %v", err)
		}
	}
}
