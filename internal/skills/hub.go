package skills

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/layout"
	"github.com/jonahgcarpenter/oswald-ai/internal/workspace/ownership"
)

// Hub install bounds. Skill bundles install per profile; shared code stays
// with plugins. Sizes mirror the scan caps so installed skills always load.
const (
	hubCloneTimeout    = 5 * time.Minute
	hubRevTimeout      = time.Minute
	maxHubFileBytes    = 1 << 20
	maxHubFiles        = 128
	maxInstallMetadata = 16 * 1024
	hubBackupDirName   = "skills-backup"
	metadataFileName   = ".install-metadata.json"
	hubFullSHARE       = `^[0-9a-f]{40}$`
)

var (
	hubSHARE     = regexp.MustCompile(hubFullSHARE)
	hubOwnerRE   = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	hubTimestamp = func() string { return time.Now().UTC().Format("20060102T150405Z") }
)

// InstallMetadata is the provenance record for one installed skill, stored
// beside the installed code. Secrets never appear here: only source identity
// and revisions.
type InstallMetadata struct {
	Source      string `json:"source"`
	URL         string `json:"url"`
	Ref         string `json:"ref,omitempty"`
	Revision    string `json:"revision,omitempty"`
	Subdir      string `json:"subdir,omitempty"`
	Group       string `json:"group,omitempty"`
	Pinned      bool   `json:"pinned"`
	InstalledAt string `json:"installed_at"`
}

// InstallSource is a parsed `skills install` argument.
type InstallSource struct {
	// Kind is git or local.
	Kind string
	// URL is the normalized git URL or absolute local path.
	URL string
}

// ParseInstallSource normalizes a skill install argument: owner/repo
// shorthand, https git URLs, file:// URLs, and absolute local paths.
func ParseInstallSource(raw string) (InstallSource, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 1024 || strings.ContainsAny(trimmed, "\r\n\x00") || strings.ContainsAny(trimmed, " \t") {
		return InstallSource{}, errSrcInvalid
	}
	if hubOwnerRE.MatchString(trimmed) && !strings.Contains(trimmed, ":") {
		owner, repo, _ := strings.Cut(trimmed, "/")
		if owner == "." || owner == ".." || repo == "." || repo == ".." {
			return InstallSource{}, errSrcInvalid
		}
		return InstallSource{Kind: "git", URL: "https://github.com/" + trimmed + ".git"}, nil
	}
	lowered := strings.ToLower(trimmed)
	if strings.HasPrefix(lowered, "https://") {
		return InstallSource{Kind: "git", URL: trimmed}, nil
	}
	if strings.HasPrefix(lowered, "http://") {
		return InstallSource{}, errSrcGit
	}
	path := trimmed
	if strings.HasPrefix(lowered, "file://") {
		path = strings.TrimPrefix(trimmed, "file://")
	}
	if !filepath.IsAbs(path) {
		return InstallSource{}, errSrcPaths
	}
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return InstallSource{}, errSrcDir
	}
	return InstallSource{Kind: "local", URL: filepath.Clean(path)}, nil
}

// ValidateInstallRef accepts only a full 40-hex commit SHA (or empty for
// unpinned installs). Tags and branches are never accepted.
func ValidateInstallRef(ref string) error {
	if strings.TrimSpace(ref) == "" {
		return nil
	}
	if !hubSHARE.MatchString(strings.TrimSpace(ref)) {
		return errRefSHA
	}
	return nil
}

// ValidateInstallSubdir rejects absolute paths and escapes so monorepo
// installs stay inside the cloned tree.
func ValidateInstallSubdir(subdir string) (string, error) {
	trimmed := strings.TrimSpace(subdir)
	if trimmed == "" {
		return "", nil
	}
	if filepath.IsAbs(trimmed) || strings.Contains(trimmed, "..") || strings.ContainsRune(trimmed, 0) || len(trimmed) > 512 {
		return "", errSubdir
	}
	return filepath.Clean(trimmed), nil
}

// ValidateInstallGroup normalizes an optional single-level install group
// (the profile skills category directory). Empty installs stay top-level.
func ValidateInstallGroup(raw string) (string, error) {
	group := strings.ToLower(strings.TrimSpace(raw))
	if group == "" {
		return "", nil
	}
	if !skillNameRE.MatchString(group) {
		return "", errGroupShape
	}
	return group, nil
}

// MetadataPath returns the provenance file for one installed skill,
// inside the installed skill tree.
func MetadataPath(profileRoot, name string) (string, error) {
	key, err := validateNewName(name)
	if err != nil {
		return "", fmt.Errorf("invalid skill name %q: %w", name, errNameShape)
	}
	if strings.TrimSpace(profileRoot) == "" {
		return "", errRootDown
	}
	return filepath.Join(profileRoot, "skills", key, metadataFileName), nil
}

// WriteInstallMetadata records provenance beside installed code, owner-only.
func WriteInstallMetadata(dest string, meta InstallMetadata) error {
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return fmt.Errorf("encode skill metadata: %w", err)
	}
	if len(data) > maxInstallMetadata {
		return errMetaLimit
	}
	metaPath := filepath.Join(dest, metadataFileName)
	if err := os.WriteFile(metaPath, append(data, '\n'), skillFileMode(metaPath)); err != nil {
		return fmt.Errorf("write skill metadata: %w", err)
	}
	return nil
}

// ReadInstallMetadataAt loads provenance from one installed skill directory.
// Hand-placed skill trees (no metadata file) report os.ErrNotExist.
func ReadInstallMetadataAt(dir string) (InstallMetadata, error) {
	data, err := os.ReadFile(filepath.Join(dir, metadataFileName))
	if err != nil {
		return InstallMetadata{}, err
	}
	if len(data) > maxInstallMetadata+1 {
		return InstallMetadata{}, errMetaLimit
	}
	var meta InstallMetadata
	if err := json.Unmarshal(data, &meta); err != nil {
		return InstallMetadata{}, errMetaInvalid
	}
	return meta, nil
}

// ReadInstallMetadata loads provenance for one installed skill by canonical
// name. Top-level installs resolve directly; grouped installs are found by a
// bounded walk of the profile skills tree. Duplicate names fail closed.
func ReadInstallMetadata(profileRoot, name string) (InstallMetadata, error) {
	path, err := MetadataPath(profileRoot, name)
	if err != nil {
		return InstallMetadata{}, err
	}
	key, _ := validateNewName(name)
	data, readErr := os.ReadFile(path)
	if readErr == nil {
		if len(data) > maxInstallMetadata+1 {
			return InstallMetadata{}, errMetaLimit
		}
		var meta InstallMetadata
		if err := json.Unmarshal(data, &meta); err != nil {
			return InstallMetadata{}, errMetaInvalid
		}
		return meta, nil
	}
	if !os.IsNotExist(readErr) {
		return InstallMetadata{}, readErr
	}
	root := filepath.Join(profileRoot, "skills")
	var matches []string
	_ = filepath.WalkDir(root, func(entryPath string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if entry.IsDir() {
			if entryPath != root && strings.HasPrefix(entry.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Name() == metadataFileName && filepath.Base(filepath.Dir(entryPath)) == key {
			matches = append(matches, filepath.Dir(entryPath))
		}
		return nil
	})
	if len(matches) == 0 {
		return InstallMetadata{}, readErr
	}
	if len(matches) > 1 {
		return InstallMetadata{}, fmt.Errorf("skill %q has multiple grouped installs; use group/name: %w", key, errAmbiguous)
	}
	return ReadInstallMetadataAt(matches[0])
}

// ValidateBundle checks that dir holds one installable SKILL.md and returns
// its canonical skill name (declared frontmatter name, else directory base).
// Validation warns nothing and logs nothing: it fails closed with a reason.
func ValidateBundle(dir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if err != nil || len(data) == 0 || len(data) > maxSkillFileBytes {
		return "", errBundleSKILL
	}
	front, _, ok := parseFrontmatter(string(data))
	if !ok {
		return "", errMetaInvalid
	}
	name := strings.ToLower(strings.TrimSpace(front.name))
	if name == "" {
		name = strings.ToLower(filepath.Base(dir))
	}
	if name, err = validateNewName(name); err != nil {
		return "", fmt.Errorf("skill bundle names an invalid skill: %w", err)
	}
	return name, nil
}

// InstallResult reports a completed skill install or update.
type InstallResult struct {
	// Name is the canonical installed skill name.
	Name string
	// Revision is the resolved git HEAD SHA, empty for local installs.
	Revision string
	// Pinned reports whether --ref pinned the install.
	Pinned bool
	// AlreadyInstalled reports an idempotent no-op.
	AlreadyInstalled bool
	// UpToDate reports an update preflight that matched the recorded revision.
	UpToDate bool
}

// InstallSkill validates a skill bundle from a git or local source and
// publishes it into the profile skills tree, recording provenance in the
// per-skill metadata file. Group places the skill under that category
// directory. Force replaces an existing install, backing it up first.
func InstallSkill(ctx context.Context, profileRoot, raw, ref, subdir, group string, force bool) (InstallResult, error) {
	source, err := ParseInstallSource(raw)
	if err != nil {
		return InstallResult{}, err
	}
	if err := ValidateInstallRef(ref); err != nil {
		return InstallResult{}, err
	}
	cleanSubdir, err := ValidateInstallSubdir(subdir)
	if err != nil {
		return InstallResult{}, err
	}
	cleanGroup, err := ValidateInstallGroup(group)
	if err != nil {
		return InstallResult{}, err
	}
	ref = strings.TrimSpace(ref)
	if source.Kind == "local" {
		if _, err := os.Stat(filepath.Join(source.URL, ".git")); err == nil {
			// Local git checkout: clone it so the install records a
			// revision and supports update. File clones need no network.
			source = InstallSource{Kind: "git", URL: source.URL}
		} else if ref != "" {
			return InstallResult{}, errRefScope
		}
	}
	staging, err := os.MkdirTemp("", "oswald-skill-*")
	if err != nil {
		return InstallResult{}, fmt.Errorf("stage skill install: %w", err)
	}
	if err := prepareSkillStage(profileRoot, staging); err != nil {
		_ = os.RemoveAll(staging)
		return InstallResult{}, fmt.Errorf("stage skill install: %w", err)
	}
	defer func() { _ = os.RemoveAll(staging) }()
	checkout := staging
	var revision string
	switch source.Kind {
	case "git":
		cloneDir := filepath.Join(staging, "repo")
		if err := hubGitClone(ctx, profileRoot, source.URL, cloneDir); err != nil {
			return InstallResult{}, err
		}
		revision, err = hubGitCheckoutPin(ctx, profileRoot, cloneDir, ref)
		if err != nil {
			return InstallResult{}, err
		}
		checkout = cloneDir
	case "local":
		checkout = source.URL
	default:
		return InstallResult{}, errSrcInvalid
	}
	bundleDir := checkout
	if cleanSubdir != "" {
		bundleDir = filepath.Join(checkout, filepath.FromSlash(cleanSubdir))
	}
	name, err := ValidateBundle(bundleDir)
	if err != nil {
		return InstallResult{}, err
	}
	skillsRoot := filepath.Join(profileRoot, "skills")
	dest := filepath.Join(skillsRoot, name)
	if cleanGroup != "" {
		dest = filepath.Join(skillsRoot, cleanGroup, name)
	}
	if _, err := os.Lstat(dest); err == nil {
		if !force {
			if result, done, err := existingSkillState(dest, name, source, cleanSubdir, cleanGroup, ref); err != nil {
				return InstallResult{}, err
			} else if done {
				return result, nil
			}
		}
		backup, err := backupSkill(profileRoot, name, dest)
		if err != nil {
			return InstallResult{}, err
		}
		_ = backup
		if err := os.RemoveAll(dest); err != nil {
			return InstallResult{}, fmt.Errorf("replace skill install: %w", err)
		}
	}
	if err := copySkillTree(bundleDir, dest); err != nil {
		return InstallResult{}, err
	}
	meta := InstallMetadata{
		Source: source.Kind, URL: source.URL, Ref: ref, Revision: revision,
		Subdir: cleanSubdir, Group: cleanGroup, Pinned: ref != "",
		InstalledAt: time.Now().UTC().Format(time.RFC3339),
	}
	if err := WriteInstallMetadata(dest, meta); err != nil {
		_ = os.RemoveAll(dest)
		return InstallResult{}, err
	}
	return InstallResult{Name: name, Revision: revision, Pinned: ref != ""}, nil
}

// existingSkillState mirrors the plugin install gate: same source is a no-op
// (pins never move without update), anything else guides to --force/update.
func existingSkillState(dest, name string, source InstallSource, subdir, group, ref string) (InstallResult, bool, error) {
	meta, err := ReadInstallMetadataAt(dest)
	if err != nil {
		return InstallResult{}, false, fmt.Errorf("skill %q is already installed but unmanaged (use --force to replace): %w", name, errUnmanaged)
	}
	if meta.Source != source.Kind || meta.URL != source.URL || meta.Subdir != subdir || meta.Group != group {
		return InstallResult{}, false, fmt.Errorf("skill %q is already installed from a different source (use --force to replace): %w", name, errSourceConflict)
	}
	if ref != "" && ref != meta.Revision {
		return InstallResult{}, false, fmt.Errorf("skill %q is installed at another revision (use skills update to move it): %w", name, errVersionConflict)
	}
	return InstallResult{Name: name, Revision: meta.Revision, Pinned: meta.Pinned, AlreadyInstalled: true}, true, nil
}

// parseSkillSelector accepts a canonical skill name or "<group>/<name>".
func parseSkillSelector(raw string) (group, name string, err error) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return "", "", fmt.Errorf("invalid skill name %q: %w", raw, errNameShape)
	}
	if strings.Contains(trimmed, "/") {
		parts := strings.Split(trimmed, "/")
		if len(parts) != 2 {
			return "", "", fmt.Errorf("invalid skill name %q: %w", raw, errNameShape)
		}
		group, err = ValidateInstallGroup(parts[0])
		if err != nil || group == "" {
			if err == nil {
				err = errGroupShape
			}
			return "", "", fmt.Errorf("invalid skill selector %q: %w", raw, err)
		}
		name, err = validateNewName(parts[1])
		if err != nil {
			return "", "", fmt.Errorf("invalid skill name %q: %w", parts[1], errNameShape)
		}
		return group, name, nil
	}
	name, err = validateNewName(trimmed)
	if err != nil {
		return "", "", fmt.Errorf("invalid skill name %q: %w", raw, errNameShape)
	}
	return "", name, nil
}

// resolveSkillInstall finds one metadata-bearing skill directory under the
// profile skills tree. Returned group is the directory path relative to the
// skills root (empty when installed top-level).
func resolveSkillInstall(profileRoot, selector string) (dir, group, name string, meta InstallMetadata, err error) {
	wantGroup, wantName, err := parseSkillSelector(selector)
	if err != nil {
		return "", "", "", InstallMetadata{}, err
	}
	root := filepath.Join(profileRoot, "skills")
	var matches []string
	_ = filepath.WalkDir(root, func(entryPath string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if entry.IsDir() {
			if entryPath != root && strings.HasPrefix(entry.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Name() != metadataFileName {
			return nil
		}
		skillDir := filepath.Dir(entryPath)
		if filepath.Base(skillDir) != wantName {
			return nil
		}
		rel, relErr := filepath.Rel(root, skillDir)
		if relErr != nil {
			return nil
		}
		derivedGroup := ""
		if parent := filepath.ToSlash(filepath.Dir(rel)); parent != "." && parent != "" {
			derivedGroup = parent
		}
		if wantGroup != "" && derivedGroup != wantGroup {
			return nil
		}
		matches = append(matches, skillDir)
		return nil
	})
	if len(matches) == 0 {
		return "", "", "", InstallMetadata{}, fmt.Errorf("skill %q is not a managed install: %w", selector, errNotManaged)
	}
	if len(matches) > 1 {
		return "", "", "", InstallMetadata{}, fmt.Errorf("skill %q is ambiguous; use group/name: %w", selector, errAmbiguous)
	}
	dir = matches[0]
	rel, err := filepath.Rel(root, dir)
	if err != nil {
		return "", "", "", InstallMetadata{}, err
	}
	if parent := filepath.ToSlash(filepath.Dir(rel)); parent != "." && parent != "" {
		group = parent
	}
	meta, err = ReadInstallMetadataAt(dir)
	if err != nil {
		return "", "", "", InstallMetadata{}, err
	}
	return dir, group, wantName, meta, nil
}

// UpdateSkill refreshes one managed install by checking its recorded git
// source revision first and only cloning when the remote SHA moved. Installed
// trees carry no git metadata (only the metadata file), so in-place fetch is
// impossible. Pinned installs need an explicit --ref; unpinned installs follow
// the remote HEAD.
func UpdateSkill(ctx context.Context, profileRoot, name, ref string, force bool) (InstallResult, error) {
	if err := ValidateInstallRef(ref); err != nil {
		return InstallResult{}, err
	}
	dir, group, key, meta, err := resolveSkillInstall(profileRoot, name)
	if err != nil {
		return InstallResult{}, err
	}
	return updateSkillInstall(ctx, profileRoot, dir, group, key, meta, strings.TrimSpace(ref), force)
}

func updateSkillInstall(ctx context.Context, profileRoot, dest, group, name string, meta InstallMetadata, ref string, force bool) (InstallResult, error) {
	_ = force
	if meta.Pinned && ref == "" {
		return InstallResult{}, fmt.Errorf("skill %q is pinned; choose a new commit explicitly: %w", name, errPinned)
	}
	if meta.Source != "git" {
		return InstallResult{}, fmt.Errorf("skill %q is not a git install; reinstall it to refresh: %w", name, errNotGit)
	}
	target := ref
	var err error
	if target == "" {
		target, err = hubGitLsRemote(ctx, profileRoot, meta.URL)
		if err != nil {
			return InstallResult{}, err
		}
	}
	if target == meta.Revision {
		if ref != "" && (!meta.Pinned || meta.Ref != ref) {
			meta.Ref = ref
			meta.Pinned = true
			meta.Group = group
			meta.InstalledAt = time.Now().UTC().Format(time.RFC3339)
			if err := WriteInstallMetadata(dest, meta); err != nil {
				return InstallResult{}, err
			}
			return InstallResult{Name: name, Revision: meta.Revision, Pinned: true}, nil
		}
		return InstallResult{Name: name, Revision: meta.Revision, Pinned: meta.Pinned, UpToDate: true}, nil
	}
	staging, err := os.MkdirTemp("", "oswald-skill-*")
	if err != nil {
		return InstallResult{}, fmt.Errorf("stage skill update: %w", err)
	}
	if err := prepareSkillStage(profileRoot, staging); err != nil {
		_ = os.RemoveAll(staging)
		return InstallResult{}, fmt.Errorf("stage skill update: %w", err)
	}
	defer func() { _ = os.RemoveAll(staging) }()
	cloneDir := filepath.Join(staging, "repo")
	if err := hubGitClone(ctx, profileRoot, meta.URL, cloneDir); err != nil {
		return InstallResult{}, err
	}
	revision, err := hubGitCheckoutPin(ctx, profileRoot, cloneDir, ref)
	if err != nil {
		return InstallResult{}, err
	}
	bundleDir := cloneDir
	if meta.Subdir != "" {
		bundleDir = filepath.Join(cloneDir, filepath.FromSlash(meta.Subdir))
	}
	if _, err := ValidateBundle(bundleDir); err != nil {
		return InstallResult{}, err
	}
	fresh, err := os.MkdirTemp(filepath.Join(profileRoot, "skills"), ".skill-update-*.tmp")
	if err != nil {
		return InstallResult{}, fmt.Errorf("stage skill update: %w", err)
	}
	defer func() { _ = os.RemoveAll(fresh) }()
	if err := os.Chmod(fresh, skillDirMode(fresh)); err != nil {
		return InstallResult{}, fmt.Errorf("stage skill update: %w", err)
	}
	if err := copySkillTree(bundleDir, fresh); err != nil {
		return InstallResult{}, err
	}
	meta.Revision = revision
	meta.Group = group
	meta.InstalledAt = time.Now().UTC().Format(time.RFC3339)
	if ref != "" {
		meta.Ref = ref
		meta.Pinned = true
	} else {
		meta.Ref = ""
		meta.Pinned = false
	}
	if err := WriteInstallMetadata(fresh, meta); err != nil {
		return InstallResult{}, err
	}
	if err := os.RemoveAll(dest); err != nil {
		return InstallResult{}, fmt.Errorf("skill update failed: %w", err)
	}
	if err := os.Rename(fresh, dest); err != nil {
		return InstallResult{}, fmt.Errorf("skill update failed: %w", err)
	}
	return InstallResult{Name: name, Revision: revision, Pinned: meta.Pinned}, nil
}

// Update statuses reported by batch (all/group) skill updates.
const (
	UpdateStatusUpdated  = "updated"
	UpdateStatusUpToDate = "up-to-date"
	UpdateStatusSkipped  = "skipped"
	UpdateStatusFailed   = "failed"
)

// UpdateOutcome reports one skill considered by UpdateManagedSkills.
type UpdateOutcome struct {
	Name     string
	Group    string
	Status   string
	Revision string
	Pinned   bool
	Reason   string
	Err      error
}

// UpdateManagedSkills checks every skill in the profile skills tree, or only
// those under group when non-empty. Top-level and grouped remote git installs
// update; local installs, pinned installs, and unmanaged/manual skills are
// reported as skipped. Individual failures do not stop the batch.
func UpdateManagedSkills(ctx context.Context, profileRoot, group string, force bool) []UpdateOutcome {
	cleanGroup, err := ValidateInstallGroup(group)
	if err != nil {
		return []UpdateOutcome{{Status: UpdateStatusFailed, Reason: "invalid group", Err: err}}
	}
	root := filepath.Join(profileRoot, "skills")
	entries := scanRoots(root)
	out := make([]UpdateOutcome, 0, len(entries))
	for _, entry := range entries {
		rel, relErr := filepath.Rel(root, entry.Dir)
		if relErr != nil {
			continue
		}
		derivedGroup := ""
		if parent := filepath.ToSlash(filepath.Dir(rel)); parent != "." && parent != "" {
			derivedGroup = parent
		}
		if cleanGroup != "" && derivedGroup != cleanGroup {
			continue
		}
		outcome := UpdateOutcome{Name: entry.Name, Group: derivedGroup}
		meta, err := ReadInstallMetadataAt(entry.Dir)
		if err != nil {
			if os.IsNotExist(err) {
				outcome.Status = UpdateStatusSkipped
				outcome.Reason = "unmanaged"
			} else {
				outcome.Status = UpdateStatusFailed
				outcome.Err = err
			}
			out = append(out, outcome)
			continue
		}
		if meta.Source != "git" {
			outcome.Status = UpdateStatusSkipped
			outcome.Reason = "local install"
			out = append(out, outcome)
			continue
		}
		if meta.Pinned {
			outcome.Status = UpdateStatusSkipped
			outcome.Reason = "pinned"
			out = append(out, outcome)
			continue
		}
		result, err := updateSkillInstall(ctx, profileRoot, entry.Dir, derivedGroup, entry.Name, meta, "", force)
		if err != nil {
			outcome.Status = UpdateStatusFailed
			outcome.Err = err
			out = append(out, outcome)
			continue
		}
		outcome.Revision = result.Revision
		outcome.Pinned = result.Pinned
		if result.UpToDate {
			outcome.Status = UpdateStatusUpToDate
		} else {
			outcome.Status = UpdateStatusUpdated
		}
		out = append(out, outcome)
	}
	return out
}

// RemoveSkill deletes one installed skill. Skills are per-profile data, so
// no cross-profile guard is needed; --full also removes that skill's backups.
func RemoveSkill(profileRoot, name string, full bool) error {
	group, key, err := parseSkillSelector(name)
	if err != nil {
		return err
	}
	skillsRoot := filepath.Join(profileRoot, "skills")
	dest := filepath.Join(skillsRoot, key)
	if group != "" {
		dest = filepath.Join(skillsRoot, group, key)
	} else if _, statErr := os.Lstat(dest); statErr != nil {
		entries := scanRoots(skillsRoot)
		var matches []string
		for _, entry := range entries {
			if filepath.Base(entry.Dir) == key {
				matches = append(matches, entry.Dir)
			}
		}
		if len(matches) == 1 {
			dest = matches[0]
		} else if len(matches) > 1 {
			return fmt.Errorf("skill %q is ambiguous; use group/name: %w", name, errAmbiguous)
		}
	}
	if _, err := os.Lstat(dest); err != nil {
		return fmt.Errorf("unknown skill %q: %w", name, errUnknownSkill)
	}
	if err := os.RemoveAll(dest); err != nil {
		return fmt.Errorf("remove skill: %w", err)
	}
	if full {
		matches, _ := filepath.Glob(filepath.Join(profileRoot, hubBackupDirName, key+"-*"))
		for _, match := range matches {
			_ = os.RemoveAll(match)
		}
	}
	return nil
}

// backupSkill moves the previous tree aside before a forced replace.
func backupSkill(profileRoot, name, dest string) (string, error) {
	backupRoot := filepath.Join(profileRoot, hubBackupDirName)
	if err := os.MkdirAll(backupRoot, skillDirMode(backupRoot)); err != nil {
		return "", fmt.Errorf("prepare skill backup: %w", err)
	}
	backup := filepath.Join(backupRoot, name+"-"+hubTimestamp())
	if err := os.Rename(dest, backup); err != nil {
		return "", fmt.Errorf("back up skill install: %w", err)
	}
	return backup, nil
}

// copySkillTree copies a validated skill bundle, skipping .git and the
// install metadata file. Symlinks fail closed; files are bounded to the scan cap.
func copySkillTree(src, dest string) error {
	var count int
	err := filepath.WalkDir(src, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil || rel == "." {
			if err == nil {
				return os.MkdirAll(dest, skillDirMode(dest))
			}
			return err
		}
		if rel == ".git" || strings.HasPrefix(rel, ".git"+string(filepath.Separator)) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if rel == metadataFileName {
			return nil
		}
		target := filepath.Join(dest, rel)
		if entry.IsDir() {
			return os.MkdirAll(target, skillDirMode(target))
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return errBundleSymlink
		}
		if !entry.Type().IsRegular() {
			return errBundleRegular
		}
		count++
		if count > maxHubFiles {
			return errBundleLimit
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if len(data) > maxHubFileBytes {
			return errBundleSize
		}
		return os.WriteFile(target, data, skillFileMode(target))
	})
	if err != nil {
		_ = os.RemoveAll(dest)
		return err
	}
	return nil
}

// hubGitEnv is the minimal non-interactive git environment for hub fetches.
// No credentials pass through: ambient helpers and agents own auth, and
// prompting is disabled so installs fail closed instead of hanging.
func hubGitEnv(tmp string) []string {
	return []string{
		"PATH=/usr/bin:/bin:/usr/local/bin",
		"LANG=C.UTF-8",
		"TMPDIR=" + tmp,
		"GIT_TERMINAL_PROMPT=0",
		"GCM_INTERACTIVE=never",
	}
}

func hubGitRun(ctx context.Context, profileRoot, dir string, timeout time.Duration, args ...string) (string, error) {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	tmp, err := os.MkdirTemp("", "oswald-skill-*")
	if err != nil {
		return "", fmt.Errorf("stage skill fetch: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	if err := prepareSkillStage(profileRoot, tmp); err != nil {
		return "", err
	}
	cmd := exec.CommandContext(runCtx, "git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = hubGitEnv(tmp)
	cmd.SysProcAttr = &syscall.SysProcAttr{}
	if err := ownership.SetProcessCredential(profileRoot, cmd.SysProcAttr); err != nil {
		return "", err
	}
	output, err := cmd.CombinedOutput()
	if err != nil {
		_ = output
		if runCtx.Err() == context.DeadlineExceeded {
			return "", errFetchTimeout
		}
		return "", errFetchFailed
	}
	return strings.TrimSpace(string(output)), nil
}

func hubGitClone(ctx context.Context, profileRoot, url, dest string) error {
	if _, err := hubGitRun(ctx, profileRoot, "", hubCloneTimeout, "clone", "--depth", "1", url, dest); err != nil {
		return err
	}
	return nil
}

func hubGitCheckoutPin(ctx context.Context, profileRoot, dir, ref string) (string, error) {
	if ref != "" {
		if _, err := hubGitRun(ctx, profileRoot, dir, hubRevTimeout, "fetch", "origin", ref); err != nil {
			return "", errRefUnavailable
		}
		if _, err := hubGitRun(ctx, profileRoot, dir, hubRevTimeout, "checkout", "--detach", ref); err != nil {
			return "", errRefUnavailable
		}
	}
	head, err := hubGitRun(ctx, profileRoot, dir, hubRevTimeout, "rev-parse", "HEAD")
	if err != nil || !hubSHARE.MatchString(head) {
		return "", errFetchFailed
	}
	if ref != "" && head != ref {
		return "", errRefMismatch
	}
	return head, nil
}

// hubGitLsRemote resolves the remote HEAD SHA without cloning. It needs the
// network for remote URLs but works offline for local paths.
func hubGitLsRemote(ctx context.Context, profileRoot, url string) (string, error) {
	runCtx, cancel := context.WithTimeout(ctx, hubRevTimeout)
	defer cancel()
	tmp, err := os.MkdirTemp("", "oswald-skill-*")
	if err != nil {
		return "", fmt.Errorf("stage skill fetch: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	if err := prepareSkillStage(profileRoot, tmp); err != nil {
		return "", err
	}
	cmd := exec.CommandContext(runCtx, "git", "ls-remote", url, "HEAD")
	cmd.Env = hubGitEnv(tmp)
	cmd.SysProcAttr = &syscall.SysProcAttr{}
	if err := ownership.SetProcessCredential(profileRoot, cmd.SysProcAttr); err != nil {
		return "", err
	}
	output, err := cmd.Output()
	if err != nil {
		return "", errFetchFailed
	}
	fields := strings.Fields(string(output))
	if len(fields) == 0 || !hubSHARE.MatchString(fields[0]) {
		return "", errFetchFailed
	}
	return fields[0], nil
}

func prepareSkillStage(profileRoot, dir string) error {
	if layout.ActiveForProfileRoot(profileRoot) {
		if err := ownership.ChownProfilePath(profileRoot, dir); err != nil {
			return err
		}
		return os.Chmod(dir, 0750)
	}
	return nil
}
