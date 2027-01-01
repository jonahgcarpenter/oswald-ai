package policy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// profileTree builds a fake .oswald data tree: <tmp>/.oswald with global
// operator files and two named profiles. It returns the tree root and the
// two profile roots.
func profileTree(t *testing.T) (tree, alice, bob string) {
	t.Helper()
	tree = filepath.Join(t.TempDir(), ".oswald")
	alice = filepath.Join(tree, "profiles", "alice")
	bob = filepath.Join(tree, "profiles", "bob")
	for _, d := range []string{tree, alice, bob} {
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(bob, "SOUL.md"), []byte("bob soul\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, "config.yaml"), []byte("x: 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return tree, alice, bob
}

func TestScanConfinedWriteShell(t *testing.T) {
	_, alice, bob := profileTree(t)
	bobSoul := filepath.Join(bob, "SOUL.md")
	root := alice

	deny := map[string]string{
		"echo x > " + bobSoul:                           "system-managed",
		"echo x > " + filepath.Join(bob, ".env"):        "protected",
		"echo x > /tmp/outside.txt":                     "system-managed",
		"echo x > config.yaml":                          "oswald providers",
		"echo x > " + filepath.Join(bob, "config.yaml"): "oswald providers",
		"echo x > skills/review/SKILL.md":               "skill_manage tool",
		"sed -i s/a/b/ config.yaml":                     "oswald providers",
		"cp new.yaml config.yaml":                       "oswald providers",
		"cat config.yaml > /tmp/out.txt":                "system-managed",
		"echo x > .env":                                 "protected",
	}
	for cmd, want := range deny {
		if reason, blocked := ScanConfinedWrite(cmd, alice, root, true); !blocked {
			t.Errorf("shell allowed confined write: %q", cmd)
		} else if !strings.Contains(reason, want) {
			t.Errorf("shell deny %q = %q, want %q", cmd, reason, want)
		}
	}

	allow := []string{
		"echo hi",
		"ls /tmp",
		"cat " + bobSoul,
		"cat config.yaml",
		"cat /etc/hostname",
		"cat /proc/cpuinfo",
		"cat ../alice/notes.md",
		`echo "echo x > /tmp/outside.txt"`,
		"echo hi > /dev/null",
		"mkdir cache/scratch/exp1",
		"touch cache/scratch/out.txt",
		"echo x | tee cache/foo",
		"rm -rf cache/media",
		"mkdir cache/scratch_go",
		"go test ./...",
		"curl -sSL https://example.com/f | head -5",
	}
	for _, cmd := range allow {
		if reason, blocked := ScanConfinedWrite(cmd, alice, root, true); blocked {
			t.Errorf("shell denied safe command %q: %q", cmd, reason)
		}
	}
}

func TestScanConfinedWriteDefault(t *testing.T) {
	tree, _, bob := profileTree(t)
	// Reads roam, including cross-profile and outside.
	for _, cmd := range []string{"cat profiles/bob/SOUL.md", "cat " + filepath.Join(bob, "SOUL.md"), "cat config.yaml"} {
		if reason, blocked := ScanConfinedWrite(cmd, tree, tree, true); blocked {
			t.Errorf("default shell denied read %q: %q", cmd, reason)
		}
	}
	// Writes stay confined.
	for _, cmd := range []string{"echo x > profiles/bob/notes.md", "cat x > /tmp/out.txt", "sed -i s/a/b/ config.yaml"} {
		if _, blocked := ScanConfinedWrite(cmd, tree, tree, true); !blocked {
			t.Errorf("default shell allowed write: %q", cmd)
		}
	}
}

func TestScanConfinedWriteCode(t *testing.T) {
	tree, alice, bob := profileTree(t)
	bobSoul := filepath.Join(bob, "SOUL.md")

	deny := map[string]string{
		"open('" + bobSoul + "', 'w').write('x')":               "system-managed",
		"open('" + filepath.Join(bob, "state.db") + "').read()": "protected",
		"open('" + filepath.Join(tree, ".env") + "').read()":    "protected",
		"open('/tmp/outside.txt', 'w').write('x')":              "system-managed",
	}
	for code, want := range deny {
		if reason, blocked := ScanConfinedWrite(code, alice, tree, false); !blocked {
			t.Errorf("code allowed confined write: %q", code)
		} else if !strings.Contains(reason, want) {
			t.Errorf("code deny %q = %q, want %q", code, reason, want)
		}
	}

	allow := []string{
		"print(40+2)",
		"open('" + bobSoul + "').read()",
		"open('notes.md').read()",
		"open('" + filepath.Join(tree, "cache", "scratch", "exp", "out.txt") + "').read()",
		"open('" + filepath.Join(tree, "cache", "foo") + "', 'w').write('x')",
		"import os; os.makedirs('" + filepath.Join(tree, "cache", "foo") + "')",
		"import urllib.request; print(urllib.request.urlopen('https://example.com').status)",
	}
	for _, code := range allow {
		if reason, blocked := ScanConfinedWrite(code, alice, tree, false); blocked {
			t.Errorf("code denied safe snippet %q: %q", code, reason)
		}
	}
}

func TestScanProtectedReadShell(t *testing.T) {
	_, alice, bob := profileTree(t)
	bobState := filepath.Join(bob, "state.db")

	deny := map[string]string{
		"cd " + bob + " && sqlite3 state.db \"SELECT id FROM sessions;\"": "session_search",
		"sqlite3 " + bobState + " \"SELECT id FROM sessions;\"":           "session_search",
		"cat " + bobState:                          "session_search",
		"cat .env":                                 "protected",
		"cat " + filepath.Join(bob, ".env"):        "protected",
		"cat config.yaml":                          "oswald config",
		"cat " + filepath.Join(bob, "config.yaml"): "oswald config",
		"cat /proc/self/environ":                   "protected",
		"cat " + filepath.Join(alice, "browser", "user-data", "Default", "Cookies"): "protected",
		"cat " + filepath.Join(bob, "browser", "user-data", "Default", "Cookies"):   "protected",
	}
	for cmd, want := range deny {
		if reason, blocked := ScanProtectedRead(cmd, alice, alice, true); !blocked {
			t.Errorf("shell allowed protected read: %q", cmd)
		} else if !strings.Contains(reason, want) {
			t.Errorf("shell deny %q = %q, want %q", cmd, reason, want)
		}
	}

	allow := []string{
		"cat " + filepath.Join(bob, "SOUL.md"),
		"cat /etc/hostname",
		"sqlite3 state.db \"SELECT id FROM sessions;\"",
		`echo "cat .env"`,
		"grep -r credentials docs/",
		"env | head -5",
		"cmd < /dev/null",
		"ls",
		"go test ./...",
	}
	for _, cmd := range allow {
		if reason, blocked := ScanProtectedRead(cmd, alice, alice, true); blocked {
			t.Errorf("shell denied safe command %q: %q", cmd, reason)
		}
	}
}

func TestScanProtectedReadCode(t *testing.T) {
	_, alice, bob := profileTree(t)

	deny := map[string]string{
		"open('.env').read()":                                                                     "protected",
		"open('config.yaml').read()":                                                              "oswald config",
		"open('" + filepath.Join(bob, "config.yaml") + "').read()":                                "oswald config",
		"open('" + filepath.Join(bob, "state.db") + "').read()":                                   "session_search",
		"open('" + filepath.Join(alice, ".env") + "').read()":                                     "protected",
		"open('credentials.json').read()":                                                         "protected",
		"open('browser/user-data/Default/Cookies').read()":                                        "protected",
		"open('" + filepath.Join(bob, "browser", "user-data", "Default", "Cookies") + "').read()": "protected",
	}
	for code, want := range deny {
		if reason, blocked := ScanProtectedRead(code, alice, alice, false); !blocked {
			t.Errorf("code allowed protected read: %q", code)
		} else if !strings.Contains(reason, want) {
			t.Errorf("code deny %q = %q, want %q", code, reason, want)
		}
	}

	allow := []string{
		"open('notes.md').read()",
		"open('" + filepath.Join(bob, "SOUL.md") + "').read()",
		"open('/etc/passwd').read()",
		"print('v1.2 done')",
		"open('state.db').read()",
		"open('cache/browser/scratch-abc.txt').read()",
	}
	for _, code := range allow {
		if reason, blocked := ScanProtectedRead(code, alice, alice, false); blocked {
			t.Errorf("code denied safe snippet %q: %q", code, reason)
		}
	}
}

// TestTildeResolvesAgainstWorkspaceRoot keeps the scan layer honest about
// HOME: children get the profile root, so ~ must classify against it too.
func TestTildeResolvesAgainstWorkspaceRoot(t *testing.T) {
	_, alice, _ := profileTree(t)

	for _, cmd := range []string{
		"echo x > ~/notes.md",
		"echo x > ~/sub/dir/notes.md",
		"echo x > $HOME/notes.md",
		"mkdir -p ~/work",
		"rm -rf ~/build",
	} {
		if reason, blocked := ScanConfinedWrite(cmd, alice, alice, true); blocked {
			t.Errorf("tilde write inside own home denied: %q: %s", cmd, reason)
		}
	}

	deny := map[string]string{
		"echo x > ~/.env":     "protected",
		"echo x > $HOME/.env": "protected",
		"echo x > ~/state.db": "system-managed",
	}
	for cmd, want := range deny {
		if reason, blocked := ScanConfinedWrite(cmd, alice, alice, true); !blocked {
			t.Errorf("tilde write outside agent scope allowed: %q", cmd)
		} else if !strings.Contains(reason, want) {
			t.Errorf("tilde deny %q = %q, want %q", cmd, reason, want)
		}
	}

	if _, blocked := ScanProtectedRead("cat ~/.env", alice, alice, true); !blocked {
		t.Error("tilde secret read allowed")
	}
	if _, blocked := ScanProtectedRead("cat ~/state.db", alice, alice, true); blocked {
		t.Error("same-profile state.db tilde read denied")
	}
	if _, blocked := ScanProtectedRead("cat ~/../bob/state.db", alice, alice, true); !blocked {
		t.Error("cross-profile state.db tilde read allowed")
	}
}

func TestBrowserProfileStatePathsAreProtected(t *testing.T) {
	root := t.TempDir()
	alice := filepath.Join(root, "alice")
	bob := filepath.Join(root, "profiles", "bob")
	for _, path := range []string{
		filepath.Join(alice, "browser"),
		filepath.Join(alice, "browser", "user-data", "Default", "Cookies"),
		filepath.Join(alice, "browser", "profile.lock"),
		filepath.Join(alice, "browser", "previous-123"),
		filepath.Join(bob, "browser", "user-data", "Default", "Cookies"),
	} {
		if got := Classify(path, alice); got != GroupProtected {
			t.Errorf("Classify(%q) = %v, want protected", path, got)
		}
	}
	if got := Classify(filepath.Join(alice, "cache", "browser", "scratch-abc.txt"), alice); got != GroupAgent {
		t.Errorf("snapshot spill class = %v, want agent", got)
	}
	if reason, blocked := ScanConfinedWrite("rm -rf browser", alice, alice, true); !blocked || !strings.Contains(reason, "protected") {
		t.Errorf("rm -rf browser not blocked: %q %v", reason, blocked)
	}
}

func TestProviderCredentialsAndConfigBackupsAreProtected(t *testing.T) {
	root := t.TempDir()
	alice := filepath.Join(root, "profiles", "alice")
	paths := []string{
		filepath.Join(alice, "providers", "acct", "auth.json"),
		filepath.Join(alice, "providers", "acct", "pending.json"),
		filepath.Join(alice, "config.yaml.last-known-good"),
		filepath.Join(root, "profiles", "bob", "providers", "acct", "auth.json"),
		filepath.Join(root, "profiles", "bob", "config.yaml.last-known-good"),
	}
	for _, path := range paths {
		if got := Classify(path, alice); got != GroupProtected {
			t.Errorf("Classify(%q) = %v, want protected", path, got)
		}
	}
}
