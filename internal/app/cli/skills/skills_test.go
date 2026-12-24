package skills

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const skillsTestConfig = `providers:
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

func skillsTestRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte(skillsTestConfig), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"alice", "api"} {
		if err := os.MkdirAll(filepath.Join(root, "profiles", name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func skillsRun(t *testing.T, root string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), root, args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func skillSourceFixture(t *testing.T, name, extra string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	body := "---\nname: " + name + "\ndescription: synthetic test skill\n" + extra + "---\n\nBody text.\n"
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func cliGitSkill(t *testing.T, name string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	repo := filepath.Join(t.TempDir(), name)
	body := "---\nname: " + name + "\ndescription: synthetic test skill\n---\n\nBody.\n"
	if err := os.MkdirAll(repo, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "SKILL.md"), []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=synth", "GIT_AUTHOR_EMAIL=synth@example.com", "GIT_COMMITTER_NAME=synth", "GIT_COMMITTER_EMAIL=synth@example.com")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
	}
	runGit("init", "-q", "-b", "main")
	runGit("add", "SKILL.md")
	runGit("commit", "-qm", "synthetic")
	return repo
}

func cliCommitSkillUpdate(t *testing.T, repo, marker string) {
	t.Helper()
	file := filepath.Join(repo, "SKILL.md")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, append(data, []byte("\n"+marker+"\n")...), 0644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "add", "SKILL.md")
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git add: %v\n%s", err, output)
	}
	commit := exec.Command("git", "commit", "-qm", "synthetic update")
	commit.Dir = repo
	commit.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=synth", "GIT_AUTHOR_EMAIL=synth@example.com", "GIT_COMMITTER_NAME=synth", "GIT_COMMITTER_EMAIL=synth@example.com")
	if output, err := commit.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v\n%s", err, output)
	}
}

func TestGroupInstallAndUpdateSelectors(t *testing.T) {
	root := skillsTestRoot(t)
	repoA := cliGitSkill(t, "alpha")
	repoB := cliGitSkill(t, "beta")
	if code, out, stderr := skillsRun(t, root, "install", repoA, "--group", "oswald"); code != 0 {
		t.Fatalf("install alpha = %d %s %s", code, out, stderr)
	}
	if code, out, stderr := skillsRun(t, root, "install", repoB, "--group", "oswald"); code != 0 {
		t.Fatalf("install beta = %d %s %s", code, out, stderr)
	}
	if _, err := os.Stat(filepath.Join(root, "skills", "oswald", "alpha", "SKILL.md")); err != nil {
		t.Fatalf("grouped install missing: %v", err)
	}
	// Add a local install and manual skill under the same group; both are skipped.
	local := skillSourceFixture(t, "local-skill", "")
	if code, _, stderr := skillsRun(t, root, "install", local, "--group", "oswald"); code != 0 {
		t.Fatalf("install local = %d %s", code, stderr)
	}
	manual := filepath.Join(root, "skills", "oswald", "manual")
	if err := os.MkdirAll(manual, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(manual, "SKILL.md"), []byte("---\nname: manual\ndescription: synthetic manual\n---\n\nBody.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cliCommitSkillUpdate(t, repoA, "alpha update")
	cliCommitSkillUpdate(t, repoB, "beta update")
	code, out, stderr := skillsRun(t, root, "update", "--group", "oswald")
	if code != 0 {
		t.Fatalf("group update = %d %q %q", code, out, stderr)
	}
	for _, want := range []string{
		"updated oswald/alpha", "updated oswald/beta",
		"skipped oswald/manual (unmanaged)", "skipped oswald/local-skill (local install)",
		"summary: 2 updated, 0 up to date, 2 skipped, 0 failed",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("group update output missing %q: %q", want, out)
		}
	}
	if code, out, _ := skillsRun(t, root, "update"); code != 0 ||
		!strings.Contains(out, "already up to date oswald/alpha") || !strings.Contains(out, "already up to date oswald/beta") ||
		!strings.Contains(out, "summary: 0 updated, 2 up to date, 2 skipped, 0 failed") {
		t.Fatalf("all update = %d %q", code, out)
	}
	if code, out, _ := skillsRun(t, root, "update", "oswald/alpha"); code != 0 || !strings.Contains(out, "already up to date alpha") {
		t.Fatalf("group/name update = %d %q", code, out)
	}
	if code, _, _ := skillsRun(t, root, "update", "alpha", "--group", "oswald"); code != exitUsage {
		t.Fatal("name+group update accepted")
	}
	if code, _, _ := skillsRun(t, root, "update", "--group", "oswald", "--ref", "0123456789abcdef0123456789abcdef01234567"); code != exitUsage {
		t.Fatal("group+ref update accepted")
	}
	if code, out, _ := skillsRun(t, root, "info", "alpha"); code != 0 || !strings.Contains(out, "group: oswald") {
		t.Fatalf("group info = %d %q", code, out)
	}
	if code, _, stderr := skillsRun(t, root, "remove", "oswald/alpha"); code != 0 {
		t.Fatalf("grouped remove = %d %s", code, stderr)
	}
}

func TestListEmptyAndInstall(t *testing.T) {
	root := skillsTestRoot(t)
	if code, out, _ := skillsRun(t, root, "list"); code != 0 || !strings.Contains(out, "no skills") {
		t.Fatalf("list = %d %q", code, out)
	}
	src := skillSourceFixture(t, "demo", "required_env: [SYNTH_DEMO_VAR]\n")
	if code, out, stderr := skillsRun(t, root, "install", src); code != 0 {
		t.Fatalf("install = %d %s %s", code, out, stderr)
	}
	if code, out, _ := skillsRun(t, root, "list"); code != 0 || !strings.Contains(out, "demo") {
		t.Fatalf("list = %d %q", code, out)
	}
	code, out, _ := skillsRun(t, root, "info", "demo")
	if code != 0 || !strings.Contains(out, "installed_from: local unpinned") || !strings.Contains(out, "SYNTH_DEMO_VAR") {
		t.Fatalf("info = %d %q", code, out)
	}
	if code, out, _ := skillsRun(t, root, "install", src); code != 0 || !strings.Contains(out, "already installed") {
		t.Fatalf("idempotent reinstall = %d %q", code, out)
	}
}

func TestInstallRemoveRoundTrip(t *testing.T) {
	root := skillsTestRoot(t)
	src := skillSourceFixture(t, "victim", "")
	if code, _, stderr := skillsRun(t, root, "install", src, "--profile", "alice"); code != 0 {
		t.Fatalf("install = %d %s", code, stderr)
	}
	if _, err := os.Stat(filepath.Join(root, "profiles", "alice", "skills", "victim", "SKILL.md")); err != nil {
		t.Fatalf("per-profile install missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "skills", "victim")); !os.IsNotExist(err) {
		t.Fatal("install leaked into default profile")
	}
	if code, _, stderr := skillsRun(t, root, "remove", "victim", "--profile", "alice"); code != 0 {
		t.Fatalf("remove = %d %s", code, stderr)
	}
	if _, err := os.Stat(filepath.Join(root, "profiles", "alice", "skills", "victim")); !os.IsNotExist(err) {
		t.Fatal("skill survived remove")
	}
	if code, _, _ := skillsRun(t, root, "remove", "victim", "--profile", "alice"); code == 0 {
		t.Fatal("second remove accepted")
	}
}

func TestInstallValidation(t *testing.T) {
	root := skillsTestRoot(t)
	if code, _, _ := skillsRun(t, root, "install", "notaurl with spaces"); code == 0 {
		t.Fatal("bad source accepted")
	}
	src := skillSourceFixture(t, "pinned", "")
	if code, _, _ := skillsRun(t, root, "install", src, "--ref", "main"); code == 0 {
		t.Fatal("bad ref accepted")
	}
	if code, _, _ := skillsRun(t, root, "install", src, "--ref", "0123456789abcdef0123456789abcdef01234567"); code == 0 {
		t.Fatal("local ref accepted")
	}
	if code, _, _ := skillsRun(t, root, "update", "ghost"); code == 0 {
		t.Fatal("unknown update accepted")
	}
	if code, _, _ := skillsRun(t, root, "remove", "ghost"); code == 0 {
		t.Fatal("unknown remove accepted")
	}
}

func TestScopeFencing(t *testing.T) {
	root := skillsTestRoot(t)
	bob := filepath.Join(root, "profiles", "bob")
	if err := os.MkdirAll(bob, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OSWALD_HOME", bob)
	src := skillSourceFixture(t, "scoped", "")
	if code, _, _ := skillsRun(t, root, "install", src, "--profile", "default"); code == 0 {
		t.Fatal("contradicting profile install accepted")
	}
	if code, _, stderr := skillsRun(t, root, "install", src); code != 0 {
		t.Fatalf("own-scope install = %d %s", code, stderr)
	}
	if _, err := os.Stat(filepath.Join(bob, "skills", "scoped", "SKILL.md")); err != nil {
		t.Fatalf("calling-scope install misplaced: %v", err)
	}
}

func TestHelpPages(t *testing.T) {
	root := t.TempDir()
	for _, args := range [][]string{{"help"}, {"-h"}, {"--help"}} {
		code, out, _ := skillsRun(t, root, args...)
		if code != exitOK || !strings.Contains(out, "usage: oswald skills") {
			t.Fatalf("%s %v = %d %q, want exit 0 with group usage", "skills", args, code, out)
		}
	}
	for _, leaf := range []string{"list", "info", "install", "update", "remove"} {
		code, out, _ := skillsRun(t, root, leaf, "--help")
		if code != exitOK || !strings.Contains(out, "usage: oswald skills "+leaf) {
			t.Fatalf("skills %s --help = %d %q, want exit 0 with leaf usage", leaf, code, out)
		}
	}
}
