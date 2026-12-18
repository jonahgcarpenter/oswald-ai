package retention

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testConfig = `providers:
  fake:
    api: http://127.0.0.1:9999/v1
model:
  provider: custom:fake
  default: fake/model
platforms:
  api:
    enabled: true
    extra:
      api_port: 12345
runtime:
  log_level: info
`

func writeConfig(t *testing.T, text string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	return root
}

func run(t *testing.T, root string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), root, args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestShowDefaultsWhenUnset(t *testing.T) {
	root := writeConfig(t, testConfig)
	code, out, stderr := run(t, root, "show")
	if code != exitOK || !strings.Contains(out, "defaults: inactivity 12h, prune 14d") {
		t.Fatalf("show = %d out=%q stderr=%q", code, out, stderr)
	}
}

func TestSetShowAndUnsetRoundTrip(t *testing.T) {
	root := writeConfig(t, testConfig)
	code, out, stderr := run(t, root, "set", "--inactivity", "6h")
	if code != exitOK {
		t.Fatalf("set inactivity = %d stderr=%s", code, stderr)
	}
	if !strings.Contains(out, "session_retention.inactivity") || !strings.Contains(out, "restart required - run `oswald restart` to apply") {
		t.Fatalf("set inactivity output = %q", out)
	}
	code, out, stderr = run(t, root, "set", "--prune", "14d")
	if code != exitOK {
		t.Fatalf("set prune = %d stderr=%s", code, stderr)
	}
	code, out, stderr = run(t, root, "show")
	if code != exitOK || !strings.Contains(out, "inactivity: 6h") || !strings.Contains(out, "prune: 14d") {
		t.Fatalf("show after set = %d out=%q stderr=%q", code, out, stderr)
	}
	code, out, stderr = run(t, root, "unset", "inactivity")
	if code != exitOK {
		t.Fatalf("unset inactivity = %d stderr=%s", code, stderr)
	}
	if !strings.Contains(out, "unset session_retention.inactivity") {
		t.Fatalf("unset output = %q", out)
	}
	code, out, _ = run(t, root, "show")
	if code != exitOK || strings.Contains(out, "inactivity: 6h") || !strings.Contains(out, "prune: 14d") {
		t.Fatalf("show after unset = %d out=%q", code, out)
	}
}

func TestSetRejectsInvalidInputWithoutMutation(t *testing.T) {
	root := writeConfig(t, testConfig)
	before, err := os.ReadFile(filepath.Join(root, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"set"},
		{"set", "--inactivity", "abc"},
		{"set", "--inactivity", "0"},
		{"set", "--inactivity", "-1h"},
		{"set", "--prune", "14days"},
		{"set", "--inactivity", "6h", "--prune", "7d"},
		{"set", "--inactivity", "6h", "extra"},
		{"unset"},
		{"unset", "bogus"},
		{"bogus"},
	} {
		if code, _, _ := run(t, root, args...); code != exitUsage {
			t.Fatalf("args %v = %d, want usage", args, code)
		}
		after, err := os.ReadFile(filepath.Join(root, "config.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(before, after) {
			t.Fatalf("config mutated by rejected args %v", args)
		}
	}
	if code, _, _ := run(t, root, "unset", "prune"); code == exitOK {
		t.Fatal("unset of absent leaf accepted")
	}
}

func TestProfileOverrideRoundTrip(t *testing.T) {
	root := writeConfig(t, testConfig)
	aliceRoot := filepath.Join(root, "profiles", "alice")
	if err := os.MkdirAll(aliceRoot, 0700); err != nil {
		t.Fatal(err)
	}
	code, out, stderr := run(t, root, "show", "--profile", "alice")
	if code != exitOK || !strings.Contains(out, "inherits root settings") {
		t.Fatalf("empty profile show = %d out=%q stderr=%q", code, out, stderr)
	}
	code, out, stderr = run(t, root, "set", "--prune", "30d", "--profile", "alice")
	if code != exitOK {
		t.Fatalf("profile set = %d stderr=%s", code, stderr)
	}
	if !strings.Contains(out, "session_retention.prune") {
		t.Fatalf("profile set output = %q", out)
	}
	rootData, err := os.ReadFile(filepath.Join(root, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if string(rootData) != testConfig {
		t.Fatalf("root config mutated by profile override:\n%s", rootData)
	}
	aliceData, err := os.ReadFile(filepath.Join(aliceRoot, "config.yaml"))
	if err != nil || !strings.Contains(string(aliceData), "prune: 30d") {
		t.Fatalf("alice config = %q err=%v", aliceData, err)
	}
	code, out, stderr = run(t, root, "show", "--profile", "alice")
	if code != exitOK || !strings.Contains(out, "prune: 30d") {
		t.Fatalf("profile show = %d out=%q stderr=%q", code, out, stderr)
	}
	code, out, stderr = run(t, root, "show")
	if code != exitOK || !strings.Contains(out, "defaults: inactivity 12h, prune 14d") {
		t.Fatalf("root show changed = %d out=%q stderr=%q", code, out, stderr)
	}
	if code, _, stderr := run(t, root, "unset", "prune", "--profile", "alice"); code != exitOK {
		t.Fatalf("profile unset = %d stderr=%s", code, stderr)
	}
	code, out, _ = run(t, root, "show", "--profile", "alice")
	if code != exitOK || strings.Contains(out, "30d") {
		t.Fatalf("profile show after unset = %d out=%q", code, out)
	}
}

func TestNamedScopeWritesOwnOverrideAndCannotMutateOthers(t *testing.T) {
	root := writeConfig(t, testConfig)
	bobRoot := filepath.Join(root, "profiles", "bob")
	if err := os.MkdirAll(bobRoot, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bobRoot, "config.yaml"), []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OSWALD_HOME", bobRoot)
	code, _, stderr := run(t, root, "show")
	if code != exitOK {
		t.Fatalf("named-scope show = %d stderr=%s", code, stderr)
	}
	code, _, stderr = run(t, root, "set", "--inactivity", "6h")
	if code != exitOK {
		t.Fatalf("named-scope own override rejected = %d stderr=%s", code, stderr)
	}
	bobData, err := os.ReadFile(filepath.Join(bobRoot, "config.yaml"))
	if err != nil || !strings.Contains(string(bobData), "inactivity: 6h") {
		t.Fatalf("bob override = %q err=%v", bobData, err)
	}
	rootBefore, _ := os.ReadFile(filepath.Join(root, "config.yaml"))
	if code, _, _ := run(t, root, "set", "--profile", "default", "--prune", "7d"); code == exitOK {
		t.Fatal("named scope mutated global config")
	}
	rootAfter, _ := os.ReadFile(filepath.Join(root, "config.yaml"))
	if !bytes.Equal(rootBefore, rootAfter) {
		t.Fatal("global config mutated by rejected named-scope command")
	}
	if code, _, _ := run(t, root, "show", "--profile", "default"); code == exitOK {
		t.Fatal("named scope read another profile")
	}
}

func TestHelpPages(t *testing.T) {
	root := t.TempDir()
	for _, args := range [][]string{{"help"}, {"-h"}, {"--help"}} {
		code, out, _ := run(t, root, args...)
		if code != exitOK || !strings.Contains(out, "usage: oswald retention") {
			t.Fatalf("%v = %d %q, want exit 0 with group usage", args, code, out)
		}
	}
	for _, leaf := range []string{"show", "set", "unset"} {
		code, out, _ := run(t, root, leaf, "--help")
		if code != exitOK || !strings.Contains(out, "usage: oswald retention "+leaf) {
			t.Fatalf("retention %s --help = %d %q, want exit 0 with leaf usage", leaf, code, out)
		}
	}
}
