package skills

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func hubFixture(t *testing.T, dir, name, extra string) {
	t.Helper()
	body := "---\nname: " + name + "\ndescription: synthetic test skill\n" + extra + "---\n\nBody text.\n"
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestParseInstallSource(t *testing.T) {
	git, err := ParseInstallSource("acme/widgets")
	if err != nil || git.Kind != "git" {
		t.Fatalf("shorthand = %+v %v", git, err)
	}
	if _, err := ParseInstallSource("https://example.com/org/repo.git"); err != nil {
		t.Fatalf("https: %v", err)
	}
	if _, err := ParseInstallSource("http://example.com/org/repo.git"); err == nil {
		t.Fatal("http accepted")
	}
	dir := t.TempDir()
	if _, err := ParseInstallSource("file://" + dir); err != nil {
		t.Fatalf("file: %v", err)
	}
	for _, bad := range []string{"", "a/b/c", "../escape", "has space"} {
		if _, err := ParseInstallSource(bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func TestValidateInstallRefSubdir(t *testing.T) {
	if err := ValidateInstallRef(""); err != nil {
		t.Fatal(err)
	}
	if err := ValidateInstallRef("0123456789abcdef0123456789abcdef01234567"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateInstallRef("main"); err == nil {
		t.Fatal("tag accepted")
	}
	if _, err := ValidateInstallSubdir(""); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateInstallSubdir("../escape"); err == nil {
		t.Fatal("escape accepted")
	}
	if _, err := ValidateInstallSubdir("/abs"); err == nil {
		t.Fatal("absolute accepted")
	}
}

func TestValidateBundle(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "review")
	hubFixture(t, dir, "review", "required_env: [SYNTH_A_VAR]\n")
	name, err := ValidateBundle(dir)
	if err != nil || name != "review" {
		t.Fatalf("got %q %v", name, err)
	}
	bad := filepath.Join(t.TempDir(), "bad")
	if err := os.MkdirAll(bad, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateBundle(bad); err == nil {
		t.Fatal("missing SKILL.md accepted")
	}
	unclosed := filepath.Join(t.TempDir(), "unclosed")
	if err := os.MkdirAll(unclosed, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(unclosed, "SKILL.md"), []byte("---\nname: broken\nbody"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateBundle(unclosed); err == nil {
		t.Fatal("unclosed fence accepted")
	}
}

func TestMetadataRoundTrip(t *testing.T) {
	root := t.TempDir()
	if _, err := ReadInstallMetadata(root, "demo"); !os.IsNotExist(err) {
		t.Fatalf("empty metadata = %v", err)
	}
	dest := filepath.Join(root, "skills", "demo")
	if err := os.MkdirAll(dest, 0700); err != nil {
		t.Fatal(err)
	}
	want := InstallMetadata{Source: "local", URL: "/tmp/synth-demo", InstalledAt: "2026-01-01T00:00:00Z"}
	if err := WriteInstallMetadata(dest, want); err != nil {
		t.Fatal(err)
	}
	got, err := ReadInstallMetadata(root, "demo")
	if err != nil || got.URL != "/tmp/synth-demo" {
		t.Fatalf("got %+v %v", got, err)
	}
	info, err := os.Stat(filepath.Join(dest, ".install-metadata.json"))
	if err != nil || info.Mode().Perm()&0077 != 0 {
		t.Fatalf("metadata perms = %+v %v", info, err)
	}
	if err := os.WriteFile(filepath.Join(dest, ".install-metadata.json"), []byte("{nope"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadInstallMetadata(root, "demo"); err == nil {
		t.Fatal("corrupt metadata accepted")
	}
}

func TestInstallSkillLocal(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(t.TempDir(), "src-skill")
	hubFixture(t, src, "shipped", "")
	result, err := InstallSkill(t.Context(), root, src, "", "", "", false)
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if result.Name != "shipped" || result.AlreadyInstalled {
		t.Fatalf("result = %+v", result)
	}
	if _, err := os.Stat(filepath.Join(root, "skills", "shipped", "SKILL.md")); err != nil {
		t.Fatalf("published files missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "skills", "shipped", ".install-metadata.json")); err != nil {
		t.Fatalf("metadata missing: %v", err)
	}
	if got := scanRoots(filepath.Join(root, "skills")); len(got) != 1 || got[0].Name != "shipped" {
		t.Fatalf("scan with metadata = %+v", got)
	}
	again, err := InstallSkill(t.Context(), root, src, "", "", "", false)
	if err != nil || !again.AlreadyInstalled {
		t.Fatalf("idempotent = %+v %v", again, err)
	}
	other := filepath.Join(t.TempDir(), "other-src")
	hubFixture(t, other, "shipped", "")
	if _, err := InstallSkill(t.Context(), root, other, "", "", "", false); err == nil {
		t.Fatal("conflicting source accepted")
	} else if !strings.Contains(err.Error(), "different source") {
		t.Fatalf("wrong conflict: %v", err)
	}
	if _, err := InstallSkill(t.Context(), root, other, "", "", "", true); err != nil {
		t.Fatalf("force reinstall: %v", err)
	}
	if _, err := InstallSkill(t.Context(), root, src, "0123456789abcdef0123456789abcdef01234567", "", "", false); err == nil {
		t.Fatal("local ref accepted")
	}
}

func TestInstallSkillRejects(t *testing.T) {
	root := t.TempDir()
	if _, err := InstallSkill(t.Context(), root, "notaurl with spaces", "", "", "", false); err == nil {
		t.Fatal("bad source accepted")
	}
	empty := t.TempDir()
	if _, err := InstallSkill(t.Context(), root, empty, "", "", "", false); err == nil {
		t.Fatal("empty bundle accepted")
	}
}

func gitAvailable() bool {
	_, err := exec.LookPath("git")
	return err == nil
}

func gitRepo(t *testing.T, name, extra string) (repo, sha string) {
	return gitRepoSkill(t, name, "gitskill", extra)
}

func gitRepoSkill(t *testing.T, name, skillName, extra string) (repo, sha string) {
	t.Helper()
	if !gitAvailable() {
		t.Skip("git unavailable")
	}
	repo = filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(repo, 0755); err != nil {
		t.Fatal(err)
	}
	hubFixture(t, repo, skillName, extra)
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=synth", "GIT_AUTHOR_EMAIL=synth@example.com", "GIT_COMMITTER_NAME=synth", "GIT_COMMITTER_EMAIL=synth@example.com")
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	runGit("init", "-q", "-b", "main")
	runGit("add", "SKILL.md")
	runGit("commit", "-qm", "synthetic")
	return repo, runGit("rev-parse", "HEAD")
}

func commitSkillUpdate(t *testing.T, repo, skillName, suffix string) string {
	t.Helper()
	file := filepath.Join(repo, "SKILL.md")
	body, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, append(body, []byte("\n"+suffix+"\n")...), 0644); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=synth", "GIT_AUTHOR_EMAIL=synth@example.com", "GIT_COMMITTER_NAME=synth", "GIT_COMMITTER_EMAIL=synth@example.com")
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	runGit("add", "SKILL.md")
	runGit("commit", "-qm", "synthetic update: "+skillName)
	return runGit("rev-parse", "HEAD")
}

func TestUpdateSkillLocalGit(t *testing.T) {
	repo, first := gitRepo(t, "repo", "")
	root := t.TempDir()
	result, err := InstallSkill(t.Context(), root, repo, "", "", "", false)
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if result.Revision != first {
		t.Fatalf("revision = %+v want %s", result, first)
	}
	// Second run without changes resolves the new HEAD.
	secondFile := filepath.Join(repo, "SKILL.md")
	body, err := os.ReadFile(secondFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secondFile, append(body, "\nMore.\n"...), 0644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "add", "SKILL.md")
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git add: %v\n%s", err, output)
	}
	commit := exec.Command("git", "commit", "-qm", "synthetic two")
	commit.Dir = repo
	commit.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=synth", "GIT_AUTHOR_EMAIL=synth@example.com", "GIT_COMMITTER_NAME=synth", "GIT_COMMITTER_EMAIL=synth@example.com")
	if output, err := commit.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v\n%s", err, output)
	}
	revCmd := exec.Command("git", "rev-parse", "HEAD")
	revCmd.Dir = repo
	secondBytes, err := revCmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	second := strings.TrimSpace(string(secondBytes))
	updated, err := UpdateSkill(t.Context(), root, "gitskill", "", false)
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if updated.Revision != second || updated.AlreadyInstalled || updated.UpToDate {
		t.Fatalf("updated = %+v want %s", updated, second)
	}
	again, err := UpdateSkill(t.Context(), root, "gitskill", "", false)
	if err != nil || !again.UpToDate || again.Revision != second {
		t.Fatalf("up-to-date preflight = %+v %v", again, err)
	}
	// Pinned without explicit --ref refuses.
	if pinned, err := UpdateSkill(t.Context(), root, "gitskill", second, false); err != nil || !pinned.Pinned {
		t.Fatalf("pin = %+v %v", pinned, err)
	}
	if _, err := UpdateSkill(t.Context(), root, "gitskill", "", false); err == nil {
		t.Fatal("pinned update without ref accepted")
	} else if !strings.Contains(err.Error(), "pinned") {
		t.Fatalf("wrong pinned error: %v", err)
	}
	// Edited SKILL.md is overwritten like plugins: no drift guard.
	installed := filepath.Join(root, "skills", "gitskill", "SKILL.md")
	data, err := os.ReadFile(installed)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(installed, append(data, "operator edit\n"...), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := UpdateSkill(t.Context(), root, "gitskill", second, true); err != nil {
		t.Fatalf("force update: %v", err)
	}
}

func TestUpdateSkillGates(t *testing.T) {
	root := t.TempDir()
	if _, err := UpdateSkill(t.Context(), root, "ghost", "", false); err == nil {
		t.Fatal("unknown update accepted")
	}
	if _, err := UpdateSkill(t.Context(), root, "Bad Name!", "", false); err == nil {
		t.Fatal("bad name accepted")
	}
}

func TestUpdateSkillOverwritesSupportingFileEdit(t *testing.T) {
	if !gitAvailable() {
		t.Skip("git unavailable")
	}
	repo := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(filepath.Join(repo, "references"), 0755); err != nil {
		t.Fatal(err)
	}
	hubFixture(t, repo, "gitskill", "")
	if err := os.WriteFile(filepath.Join(repo, "references", "api.md"), []byte("# API\nv1.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=synth", "GIT_AUTHOR_EMAIL=synth@example.com", "GIT_COMMITTER_NAME=synth", "GIT_COMMITTER_EMAIL=synth@example.com")
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	run("init", "-q", "-b", "main")
	run("add", "-A")
	run("commit", "-qm", "synthetic")
	root := t.TempDir()
	if _, err := InstallSkill(t.Context(), root, repo, "", "", "", false); err != nil {
		t.Fatalf("install: %v", err)
	}
	installed := filepath.Join(root, "skills", "gitskill", "references", "api.md")
	data, err := os.ReadFile(installed)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(installed, append(data, "operator edit\n"...), 0600); err != nil {
		t.Fatal(err)
	}
	// Same remote revision is a no-op: no clone and no replacement.
	if upToDate, err := UpdateSkill(t.Context(), root, "gitskill", "", false); err != nil || !upToDate.UpToDate {
		t.Fatalf("same revision update = %+v %v", upToDate, err)
	}
	if kept, err := os.ReadFile(installed); err != nil || !strings.Contains(string(kept), "operator edit") {
		t.Fatalf("same revision replaced the installed tree: %v", err)
	}
	// A moved remote revision replaces the tree, including local edits.
	remoteFile := filepath.Join(repo, "references", "api.md")
	remoteBody, err := os.ReadFile(remoteFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(remoteFile, append(remoteBody, "\nremote update\n"...), 0644); err != nil {
		t.Fatal(err)
	}
	run("add", "-A")
	run("commit", "-qm", "synthetic remote update")
	if _, err := UpdateSkill(t.Context(), root, "gitskill", "", false); err != nil {
		t.Fatalf("update over edit: %v", err)
	}
	refreshed, err := os.ReadFile(installed)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(refreshed), "operator edit") {
		t.Fatal("update kept the operator edit")
	}
}

func TestInstallGroupAndManagedUpdates(t *testing.T) {
	repoA, _ := gitRepoSkill(t, "repoA", "alpha", "")
	repoB, _ := gitRepoSkill(t, "repoB", "beta", "")
	repoC, _ := gitRepoSkill(t, "repoC", "outside", "")
	root := t.TempDir()
	if _, err := InstallSkill(t.Context(), root, repoA, "", "", "oswald", false); err != nil {
		t.Fatalf("install alpha: %v", err)
	}
	if _, err := InstallSkill(t.Context(), root, repoB, "", "", "oswald", false); err != nil {
		t.Fatalf("install beta: %v", err)
	}
	if _, err := InstallSkill(t.Context(), root, repoC, "", "", "", false); err != nil {
		t.Fatalf("install outside: %v", err)
	}
	// Manual (unmanaged) and local installs are reported skipped in batch mode.
	manual := filepath.Join(root, "skills", "oswald", "manual")
	hubFixture(t, manual, "manual", "")
	localSrc := filepath.Join(t.TempDir(), "local-skill")
	hubFixture(t, localSrc, "local-skill", "")
	if _, err := InstallSkill(t.Context(), root, localSrc, "", "", "oswald", false); err != nil {
		t.Fatalf("install local: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "skills", "oswald", "alpha", "SKILL.md")); err != nil {
		t.Fatalf("grouped skill missing: %v", err)
	}
	meta, err := ReadInstallMetadata(root, "alpha")
	if err != nil || meta.Group != "oswald" {
		t.Fatalf("group metadata = %+v %v", meta, err)
	}
	if _, err := InstallSkill(t.Context(), root, repoA, "", "", "oswald", false); err != nil {
		t.Fatalf("grouped idempotent reinstall: %v", err)
	}
	newA := commitSkillUpdate(t, repoA, "alpha", "alpha update")
	newB := commitSkillUpdate(t, repoB, "beta", "beta update")
	// Group update touches only oswald managed git installs; local/manual skip.
	groupOutcomes := UpdateManagedSkills(t.Context(), root, "oswald", false)
	statuses := map[string]UpdateOutcome{}
	for _, outcome := range groupOutcomes {
		statuses[outcome.Group+"/"+outcome.Name] = outcome
	}
	if got := statuses["oswald/alpha"]; got.Status != UpdateStatusUpdated || got.Revision != newA {
		t.Fatalf("alpha outcome = %+v", got)
	}
	if got := statuses["oswald/beta"]; got.Status != UpdateStatusUpdated || got.Revision != newB {
		t.Fatalf("beta outcome = %+v", got)
	}
	if got := statuses["oswald/manual"]; got.Status != UpdateStatusSkipped || got.Reason != "unmanaged" {
		t.Fatalf("manual outcome = %+v", got)
	}
	if got := statuses["oswald/local-skill"]; got.Status != UpdateStatusSkipped || got.Reason != "local install" {
		t.Fatalf("local outcome = %+v", got)
	}
	if _, ok := statuses["/outside"]; ok {
		t.Fatalf("group update touched outside skill: %+v", groupOutcomes)
	}
	// All update also seals grouped single selector and remove behavior.
	updated, err := UpdateSkill(t.Context(), root, "oswald/alpha", "", false)
	if err != nil || !updated.UpToDate {
		t.Fatalf("group/name up-to-date = %+v %v", updated, err)
	}
	if _, err := os.Stat(filepath.Join(root, "skills", "oswald", "alpha", ".install-metadata.json")); err != nil {
		t.Fatalf("grouped update moved metadata: %v", err)
	}
	if err := RemoveSkill(root, "oswald/beta", false); err != nil {
		t.Fatalf("grouped remove: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "skills", "oswald", "beta")); !os.IsNotExist(err) {
		t.Fatal("grouped remove kept skill")
	}
	if err := RemoveSkill(root, "alpha", false); err != nil {
		t.Fatalf("unique grouped remove: %v", err)
	}
}

func TestUpdateManagedSkillsAllAndPinnedSkip(t *testing.T) {
	repoA, _ := gitRepoSkill(t, "repoA", "alpha", "")
	repoB, firstB := gitRepoSkill(t, "repoB", "beta", "")
	root := t.TempDir()
	if _, err := InstallSkill(t.Context(), root, repoA, "", "", "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallSkill(t.Context(), root, repoB, firstB, "", "", false); err != nil {
		t.Fatal(err)
	}
	newA := commitSkillUpdate(t, repoA, "alpha", "alpha update")
	outcomes := UpdateManagedSkills(t.Context(), root, "", false)
	if len(outcomes) != 2 {
		t.Fatalf("outcomes = %+v", outcomes)
	}
	if outcomes[0].Status != UpdateStatusUpdated || outcomes[0].Revision != newA || outcomes[0].Name != "alpha" {
		t.Fatalf("alpha outcome = %+v", outcomes[0])
	}
	if outcomes[1].Status != UpdateStatusSkipped || outcomes[1].Reason != "pinned" || outcomes[1].Name != "beta" {
		t.Fatalf("beta outcome = %+v", outcomes[1])
	}
}
