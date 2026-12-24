package platforms

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writePlatformProfile(t *testing.T, root, name string) string {
	t.Helper()
	dir := filepath.Join(root, "profiles", name)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestToolDisplayCLIProfileAndGlobal(t *testing.T) {
	root := writeConfig(t, testConfig)
	code, out, stderr := run(t, root, "tool-display", "show")
	if code != exitOK || !strings.Contains(out, "unset (effective: full)") {
		t.Fatalf("default show code=%d out=%q stderr=%q", code, out, stderr)
	}
	code, out, stderr = run(t, root, "tool-display", "set", "minimal")
	if code != exitOK || !strings.Contains(out, "set platforms.discord.tool_display (applied live)") {
		t.Fatalf("global set code=%d out=%q stderr=%q", code, out, stderr)
	}
	code, out, stderr = run(t, root, "tool-display", "show")
	if code != exitOK || !strings.Contains(out, "platforms.discord.tool_display: minimal") {
		t.Fatalf("global show code=%d out=%q stderr=%q", code, out, stderr)
	}

	writePlatformProfile(t, root, "alice")
	code, out, stderr = run(t, root, "tool-display", "set", "full", "--profile", "alice")
	if code != exitOK || !strings.Contains(out, "for profile alice (applied live)") {
		t.Fatalf("profile set code=%d out=%q stderr=%q", code, out, stderr)
	}
	code, out, stderr = run(t, root, "tool-display", "show", "--profile", "alice")
	if code != exitOK || !strings.Contains(out, "platforms.discord.tool_display: full") {
		t.Fatalf("profile show code=%d out=%q stderr=%q", code, out, stderr)
	}
	code, out, stderr = run(t, root, "tool-display", "unset", "--profile", "alice")
	if code != exitOK || !strings.Contains(out, "unset platforms.discord.tool_display for profile alice (applied live)") {
		t.Fatalf("profile unset code=%d out=%q stderr=%q", code, out, stderr)
	}
	code, out, stderr = run(t, root, "tool-display", "show", "--profile", "alice")
	if code != exitOK || !strings.Contains(out, "unset (effective: minimal)") {
		t.Fatalf("profile inherited show code=%d out=%q stderr=%q", code, out, stderr)
	}
}

func TestToolDisplayCLIScopeFencingFromProfileHome(t *testing.T) {
	root := writeConfig(t, testConfig)
	profileDir := writePlatformProfile(t, root, "alice")
	t.Setenv("OSWALD_HOME", profileDir)
	code, out, stderr := run(t, root, "tool-display", "set", "minimal")
	if code != exitOK || !strings.Contains(out, "for profile alice (applied live)") {
		t.Fatalf("profile home set code=%d out=%q stderr=%q", code, out, stderr)
	}
	code, _, stderr = run(t, root, "tool-display", "set", "full", "--profile", "default")
	if code != exitError || !strings.Contains(stderr, "does not match current profile") {
		t.Fatalf("cross-scope set code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = run(t, root, "tool-display", "set", "verbose")
	if code != exitUsage || !strings.Contains(stderr, "want minimal or full") {
		t.Fatalf("invalid mode code=%d stderr=%q", code, stderr)
	}
	code, out, stderr = run(t, root, "tool-display", "set", "--help")
	if code != exitOK || !strings.Contains(out, toolDisplaySetUsage) {
		t.Fatalf("help code=%d out=%q stderr=%q", code, out, stderr)
	}
}
