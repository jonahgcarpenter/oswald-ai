package profiles

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// profileRoot builds a minimal valid global root plus the API profile required
// by the enabled API platform, so created profiles can be validated by the real
// configuration loader.
func profileRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "SOUL.md"), []byte("default soul policy"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte(globalConfig), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "profiles", "api"), 0700); err != nil {
		t.Fatal(err)
	}
	return root
}

const globalConfig = `providers:
  fake:
    api: "http://127.0.0.1:9999/v1"
model:
  provider: custom:fake
  default: fake/model
platforms:
  api:
    enabled: true
    extra:
      api_port: 12345
`

func TestCreateProvisionsPrivateProfile(t *testing.T) {
	root := profileRoot(t)
	var stdout, stderr bytes.Buffer
	if code := create(context.Background(), root, []string{"alice"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("create = %d, stderr=%s", code, stderr.String())
	}
	dir := filepath.Join(root, "profiles", "alice")
	for _, tc := range []struct {
		name string
		mode os.FileMode
	}{
		{"", 0700},
		{".env", 0600},
		{"config.yaml", 0600},
		{"SOUL.md", 0600},
		{"state.db", 0600},
	} {
		info, err := os.Stat(filepath.Join(dir, tc.name))
		if err != nil {
			t.Fatalf("stat %q: %v", tc.name, err)
		}
		if info.Mode().Perm() != tc.mode {
			t.Fatalf("%q mode = %v, want %v", tc.name, info.Mode().Perm(), tc.mode)
		}
	}
	soul, err := os.ReadFile(filepath.Join(dir, "SOUL.md"))
	if err != nil || string(soul) != "default soul policy" {
		t.Fatalf("soul copy = %q err=%v", soul, err)
	}
	// A route makes the loader resolve the new profile, proving its scaffolded
	// config.yaml is valid and its directory is private.
	routed := globalConfig + "gateway:\n  multiplex_profiles: true\n  profile_routes:\n    - platform: discord\n      user_id: \"123\"\n      profile: alice\n"
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte(routed), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadProfiles(root)
	if err != nil {
		t.Fatalf("load after create: %v", err)
	}
	if cfg.Profiles["alice"] == nil {
		t.Fatal("created profile was not discovered by the loader")
	}
}

func TestCreateAcceptsExistingPublicProfilesContainer(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "SOUL.md"), []byte("soul"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte(globalConfig), 0600); err != nil {
		t.Fatal(err)
	}
	// A group/other-readable profiles container is valid at runtime because each
	// profile directory is private; create must not reject it.
	if err := os.MkdirAll(filepath.Join(root, "profiles", "api"), 0755); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := create(context.Background(), root, []string{"alice"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("create with 0755 profiles container = %d: %s", code, stderr.String())
	}
	info, err := os.Stat(filepath.Join(root, "profiles", "alice"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0700 {
		t.Fatalf("profile dir mode = %v, want 0700", info.Mode().Perm())
	}
}

func TestCreateRejectsInvalidNamesAndExistingProfile(t *testing.T) {
	root := profileRoot(t)
	var stdout, stderr bytes.Buffer
	for _, name := range []string{"default", "../escape", "Upper", "", "has space"} {
		if code := create(context.Background(), root, []string{name}, &stdout, &stderr); code != exitUsage {
			t.Fatalf("create(%q) = %d, want usage error", name, code)
		}
	}
	if code := create(context.Background(), root, []string{"alice"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("initial create = %d", code)
	}
	if code := create(context.Background(), root, []string{"alice"}, &stdout, &stderr); code != exitError {
		t.Fatalf("duplicate create = %d, want error", code)
	}
}

func TestCreateRequiresDefaultSoul(t *testing.T) {
	root := profileRoot(t)
	if err := os.Remove(filepath.Join(root, "SOUL.md")); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := create(context.Background(), root, []string{"alice"}, &stdout, &stderr); code != exitError {
		t.Fatalf("create without default soul = %d, want error", code)
	}
	if _, err := os.Stat(filepath.Join(root, "profiles", "alice")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed create left a partial profile directory")
	}
}

func TestCreateRollsBackOnDatabaseFailure(t *testing.T) {
	root := profileRoot(t)
	original := openProfileState
	openProfileState = func(context.Context, string) error { return errors.New("synthetic database failure") }
	defer func() { openProfileState = original }()

	var stdout, stderr bytes.Buffer
	if code := create(context.Background(), root, []string{"alice"}, &stdout, &stderr); code != exitError {
		t.Fatalf("create with failing database = %d, want error", code)
	}
	if _, err := os.Stat(filepath.Join(root, "profiles", "alice")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("partial profile directory was not rolled back")
	}
}

func TestDeleteRemovesProfileAfterConfirmation(t *testing.T) {
	root := profileRoot(t)
	dir := filepath.Join(root, "profiles", "alice")
	var stdout, stderr bytes.Buffer
	if code := create(context.Background(), root, []string{"alice"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("create = %d", code)
	}
	if code := deleteProfile(context.Background(), root, []string{"alice"}, strings.NewReader("y\n"), &stdout, &stderr); code != exitOK {
		t.Fatalf("delete = %d, stderr=%s", code, stderr.String())
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("profile was not deleted")
	}
}

func TestDeleteAbortsWithoutConfirmation(t *testing.T) {
	root := profileRoot(t)
	dir := filepath.Join(root, "profiles", "alice")
	var stdout, stderr bytes.Buffer
	if code := create(context.Background(), root, []string{"alice"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("create = %d", code)
	}
	for _, answer := range []string{"n\n", "\n", "", "maybe\n"} {
		if code := deleteProfile(context.Background(), root, []string{"alice"}, strings.NewReader(answer), &stdout, &stderr); code != exitError {
			t.Fatalf("delete with %q = %d, want error", answer, code)
		}
		if _, err := os.Stat(dir); err != nil {
			t.Fatalf("profile deleted despite answer %q", answer)
		}
	}
}

func TestDeleteRejectsInvalidAndMissing(t *testing.T) {
	root := profileRoot(t)
	var stdout, stderr bytes.Buffer
	if code := deleteProfile(context.Background(), root, []string{"default"}, strings.NewReader("y\n"), &stdout, &stderr); code != exitUsage {
		t.Fatalf("delete default = %d, want usage error", code)
	}
	if code := deleteProfile(context.Background(), root, []string{"ghost"}, strings.NewReader("y\n"), &stdout, &stderr); code != exitError {
		t.Fatalf("delete missing = %d, want error", code)
	}
}

func TestDeleteWarnsAboutDanglingRoute(t *testing.T) {
	root := profileRoot(t)
	var stdout, stderr bytes.Buffer
	if code := create(context.Background(), root, []string{"alice"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("create = %d", code)
	}
	routed := globalConfig + "gateway:\n  multiplex_profiles: true\n  profile_routes:\n    - name: alice-discord\n      platform: discord\n      user_id: \"123\"\n      profile: alice\n"
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte(routed), 0600); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	if code := deleteProfile(context.Background(), root, []string{"alice"}, strings.NewReader("n\n"), &stdout, &stderr); code != exitError {
		t.Fatalf("delete abort = %d, want error", code)
	}
	if !strings.Contains(stdout.String(), "alice-discord") || !strings.Contains(stdout.String(), "startup fails") {
		t.Fatalf("dangling route warning missing: %q", stdout.String())
	}
}

func TestRenameMovesProfileIntact(t *testing.T) {
	root := profileRoot(t)
	var stdout, stderr bytes.Buffer
	if code := create(context.Background(), root, []string{"alice"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("create = %d", code)
	}
	oldDir := filepath.Join(root, "profiles", "alice")
	newDir := filepath.Join(root, "profiles", "bob")
	sentinel := []byte("operator soul")
	if err := os.WriteFile(filepath.Join(oldDir, "SOUL.md"), sentinel, 0600); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	if code := renameProfile(context.Background(), root, []string{"alice", "bob"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("rename = %d, stderr=%s", code, stderr.String())
	}
	if _, err := os.Stat(oldDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("old profile directory still exists")
	}
	for _, want := range []string{".env", "config.yaml", "SOUL.md", "state.db"} {
		info, err := os.Stat(filepath.Join(newDir, want))
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("renamed file %s missing or wrong perms: %v", want, err)
		}
	}
	if got, err := os.ReadFile(filepath.Join(newDir, "SOUL.md")); err != nil || !bytes.Equal(got, sentinel) {
		t.Fatal("renamed SOUL.md contents changed")
	}
	if !strings.Contains(stdout.String(), `"alice" to "bob"`) {
		t.Fatalf("rename output = %q", stdout.String())
	}
}

func TestRenameRejectsBadNamesAndCollisions(t *testing.T) {
	root := profileRoot(t)
	var stdout, stderr bytes.Buffer
	if code := create(context.Background(), root, []string{"alice"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("create = %d", code)
	}
	if code := create(context.Background(), root, []string{"bob"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("create = %d", code)
	}
	for _, tc := range []struct {
		name string
		args []string
		want int
	}{
		{"no args", nil, exitUsage},
		{"one arg", []string{"alice"}, exitUsage},
		{"three args", []string{"a", "b", "c"}, exitUsage},
		{"invalid old", []string{"Bad Name!", "bob"}, exitUsage},
		{"invalid new", []string{"alice", "Bad Name!"}, exitUsage},
		{"default old", []string{"default", "bob"}, exitUsage},
		{"default new", []string{"alice", "default"}, exitUsage},
		{"missing old", []string{"ghost", "bob"}, exitError},
		{"existing new", []string{"alice", "bob"}, exitError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := renameProfile(context.Background(), root, tc.args, &stdout, &stderr); code != tc.want {
				t.Fatalf("rename %v = %d, want %d (stderr=%s)", tc.args, code, tc.want, stderr.String())
			}
		})
	}
	if _, err := os.Stat(filepath.Join(root, "profiles", "alice")); err != nil {
		t.Fatal("refused rename moved the source")
	}
}

func TestRenameRefusesRoutedProfile(t *testing.T) {
	root := profileRoot(t)
	var stdout, stderr bytes.Buffer
	if code := create(context.Background(), root, []string{"alice"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("create = %d", code)
	}
	routed := globalConfig + "gateway:\n  multiplex_profiles: true\n  profile_routes:\n    - name: alice-discord\n      platform: discord\n      user_id: \"123\"\n      profile: alice\n"
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte(routed), 0600); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := renameProfile(context.Background(), root, []string{"alice", "bob"}, &stdout, &stderr); code != exitError {
		t.Fatalf("rename routed = %d, want error", code)
	}
	if !strings.Contains(stderr.String(), "alice-discord") || !strings.Contains(stderr.String(), "gateway.profile_routes") {
		t.Fatalf("route refusal missing: %q", stderr.String())
	}
	if _, err := os.Stat(filepath.Join(root, "profiles", "alice")); err != nil {
		t.Fatal("refused rename moved the source")
	}
	if _, err := os.Stat(filepath.Join(root, "profiles", "bob")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("refused rename created the target")
	}
}

func TestRenameSucceedsAfterUnrouting(t *testing.T) {
	root := profileRoot(t)
	var stdout, stderr bytes.Buffer
	if code := create(context.Background(), root, []string{"alice"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("create = %d", code)
	}
	// Operator strips the route entries first (direct config edit — routes
	// must reference existing directories, so repoint-first cannot validate),
	// renames, then re-adds them for the new name.
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte(globalConfig), 0600); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	if code := renameProfile(context.Background(), root, []string{"alice", "bob"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("rename after unrouting = %d, stderr=%s", code, stderr.String())
	}
	if _, err := os.Stat(filepath.Join(root, "profiles", "bob", "config.yaml")); err != nil {
		t.Fatalf("renamed profile incomplete: %v", err)
	}
}

func TestLifecycleDeniedFromNamedScope(t *testing.T) {
	root := profileRoot(t)
	if err := os.MkdirAll(filepath.Join(root, "profiles", "bob"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OSWALD_HOME", filepath.Join(root, "profiles", "bob"))
	var stdout, stderr bytes.Buffer
	stdin := strings.NewReader("")
	if code := Run(context.Background(), root, []string{"create", "charlie"}, stdin, &stdout, &stderr); code == 0 {
		t.Fatal("named-scope profile create accepted")
	}
	if _, err := os.Stat(filepath.Join(root, "profiles", "charlie")); !os.IsNotExist(err) {
		t.Fatal("charlie profile created by rejected command")
	}
}

func TestHelpPages(t *testing.T) {
	root := t.TempDir()
	dispatch := func(args ...string) (int, string, string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		code := Run(context.Background(), root, args, strings.NewReader(""), &stdout, &stderr)
		return code, stdout.String(), stderr.String()
	}
	for _, args := range [][]string{{"help"}, {"-h"}, {"--help"}} {
		code, out, _ := dispatch(args...)
		if code != exitOK || !strings.Contains(out, "usage: oswald profile") {
			t.Fatalf("profile %v = %d %q, want exit 0 with group usage", args, code, out)
		}
	}
	for _, leaf := range []string{"create", "rename", "delete", "migrate-perms"} {
		code, out, _ := dispatch(leaf, "--help")
		if code != exitOK || !strings.Contains(out, "usage: oswald profile "+leaf) {
			t.Fatalf("profile %s --help = %d %q, want exit 0 with leaf usage", leaf, code, out)
		}
	}
}
func TestMigratePermsDryRunDoesNotMutate(t *testing.T) {
	root := profileRoot(t)
	dir := filepath.Join(root, "profiles", "bob")
	if err := os.MkdirAll(filepath.Join(dir, "cache", "scratch"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.db"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := Run(context.Background(), root, []string{"migrate-perms"}, strings.NewReader(""), &stdout, &stderr); code != exitOK {
		t.Fatalf("dry-run = %d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "dry-run: 2 profile(s) planned") {
		t.Fatalf("dry-run output = %q", stdout.String())
	}
	if _, err := os.Stat(filepath.Join(root, "control", "profile-uids.json")); !os.IsNotExist(err) {
		t.Fatal("dry-run wrote registry")
	}
	info, err := os.Stat(filepath.Join(dir, "state.db"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("dry-run changed mode: info=%v err=%v", info, err)
	}
}
