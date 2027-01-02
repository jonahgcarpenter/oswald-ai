package ownership

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/jonahgcarpenter/oswald-ai/internal/workspace/policy"
)

const (
	modeGlobalRoot      = 0771
	modeProfilesDir     = 0755
	modeControlDir      = os.ModeSetgid | 0710
	modeRunDir          = 0755
	modeProtectedDir    = 0770
	modeProtectedFile   = 0660
	modeProtectedExec   = 0770
	modeSystemDir       = 0775
	modeSystemFile      = 0664
	modeSystemExec      = 0755
	modeAgentDir        = os.ModeSetgid | 0775
	modeAgentFile       = 0664
	modeAgentExec       = 0775
	modeStateDBFile     = 0640
	modeProfileRoot     = os.ModeSetgid | os.ModeSticky | 0775
	modeMixedContainer  = os.ModeSetgid | os.ModeSticky | 0775
	modeGlobalConfig    = 0660
	defaultControlOwner = 0
	// ServiceUID/GID is the unprivileged orchestrator identity. It is outside
	// the profile allocation range and owns service-managed state.
	ServiceUID          = 19999
	ServiceGID          = 19999
	defaultControlGroup = ServiceGID
)

// Entry is one planned ownership/mode change.
type Entry struct {
	Path    string
	Rel     string
	Dir     bool
	Symlink bool
	Group   policy.Group
	Mode    os.FileMode
	UID     int
	GID     int
	// Special labels entries that do not come from the ordinary group matrix.
	Special string
}

// Action reports a safe summary of one applied change without paths.
type Action struct {
	Dir     bool
	Special string
	Group   policy.Group
	Changed bool
}

// Report is a deterministic ownership plan and its safe summary counts.
type Report struct {
	GlobalRoot string
	Profile    string
	Identity   Identity
	Entries    []Entry
}

// Counts summarizes planned entries by kind and group.
func (r *Report) Counts() map[string]int {
	counts := map[string]int{}
	for _, entry := range r.Entries {
		kind := "file"
		if entry.Dir {
			kind = "dir"
		} else if entry.Symlink {
			kind = "symlink"
		}
		if entry.Special != "" {
			kind = entry.Special
		}
		counts[kind]++
	}
	return counts
}

// ApplyGlobal applies the root/global directory mode matrix.
func ApplyGlobal(globalRoot string) ([]Entry, error) {
	if os.Geteuid() != 0 {
		return nil, ErrRootRequired
	}
	entries, err := PlanGlobal(globalRoot)
	if err != nil {
		return nil, err
	}
	if err := applyEntries(entries); err != nil {
		return nil, err
	}
	return entries, nil
}

// PlanGlobal describes the global root and its control directories. Global
// config files are included when present.
func PlanGlobal(globalRoot string) ([]Entry, error) {
	abs, err := filepath.Abs(globalRoot)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("ownership: global root is not a real directory")
	}
	entries := []Entry{{
		Path: abs, Rel: ".", Dir: true, Group: policy.GroupProtected,
		Mode: modeGlobalRoot, UID: defaultControlOwner, GID: defaultControlGroup, Special: "global-root",
	}}
	addDir := func(name string, mode os.FileMode, special string) error {
		path := filepath.Join(abs, name)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("ownership: %s is not a real directory", name)
		}
		entries = append(entries, Entry{Path: path, Rel: name, Dir: true, Group: policy.GroupProtected, Mode: mode, UID: defaultControlOwner, GID: defaultControlGroup, Special: special})
		return nil
	}
	if err := addDir("profiles", modeProfilesDir, "profiles-dir"); err != nil {
		return nil, err
	}
	if err := addDir(ControlDirName, modeControlDir, "control-dir"); err != nil {
		return nil, err
	}
	if err := addDir("run", modeRunDir, "run-dir"); err != nil {
		return nil, err
	}
	// Global operator config files are protected root-only files.
	top, err := os.ReadDir(abs)
	if err != nil {
		return nil, err
	}
	for _, item := range top {
		rel := item.Name()
		if rel != ".env" && !strings.HasPrefix(rel, ".env.") && rel != "config.yaml" && rel != "config.yaml.last-known-good" {
			continue
		}
		path := filepath.Join(abs, rel)
		info, err := os.Lstat(path)
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("ownership: global config %s is a symlink", rel)
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("ownership: global config %s is not regular", rel)
		}
		entries = append(entries, Entry{Path: path, Rel: rel, Group: policy.GroupProtected, Mode: modeGlobalConfig, UID: defaultControlOwner, GID: defaultControlGroup, Special: "global-config"})
	}
	return entries, nil
}

// PlanProfile computes the complete ownership/mode plan for one profile root.
func PlanProfile(globalRoot, profile string, identity Identity) (*Report, error) {
	if identity.UID < UIDBase || identity.UID > UIDMax || identity.GID < UIDBase || identity.GID > UIDMax {
		return nil, fmt.Errorf("ownership: invalid identity for %q", profile)
	}
	root := ProfileRoot(globalRoot, profile)
	info, err := os.Lstat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("ownership: profile root is not a real directory")
	}
	report := &Report{GlobalRoot: globalRoot, Profile: profile, Identity: identity}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		entry := Entry{Path: path, Rel: rel}
		if info.Mode()&os.ModeSymlink != 0 {
			entry.Symlink = true
			entry.Group = policy.Classify(path, root)
			entry.UID, entry.GID = ownerForPath(root, path, entry.Group, identity)
			report.Entries = append(report.Entries, entry)
			return nil
		}
		if info.IsDir() {
			entry.Dir = true
			switch {
			case rel == ".":
				entry.Group = policy.GroupProtected
				entry.Mode = modeProfileRoot
				entry.UID = defaultControlOwner
				entry.GID = identity.GID
				entry.Special = "profile-root"
			case rel == "plugins":
				entry.Group = policy.GroupSystem
				entry.Mode = modeMixedContainer
				entry.UID = defaultControlOwner
				entry.GID = identity.GID
				entry.Special = "mixed-plugins"
			default:
				entry.Group = policy.Classify(path, root)
				entry.Mode = dirMode(entry.Group)
				entry.UID, entry.GID = ownerForPath(root, path, entry.Group, identity)
			}
			report.Entries = append(report.Entries, entry)
			return nil
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("ownership: unsupported file type at %s", path)
		}
		entry.Group = policy.Classify(path, root)
		executable := info.Mode().Perm()&0111 != 0
		if isStateDBBase(filepath.Base(path)) && entry.Group == policy.GroupSystem {
			entry.Mode = modeStateDBFile
			entry.UID = ServiceUID
			entry.GID = identity.GID
			entry.Special = "state-db"
		} else {
			entry.Mode = fileMode(entry.Group, executable)
			entry.UID, entry.GID = ownerForPath(root, path, entry.Group, identity)
		}
		report.Entries = append(report.Entries, entry)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return report, nil
}

// ApplyProfile applies a profile ownership plan. It is root-only and safe to
// re-run.
func ApplyProfile(globalRoot, profile string, identity Identity) (*Report, error) {
	if os.Geteuid() != 0 {
		return nil, ErrRootRequired
	}
	report, err := PlanProfile(globalRoot, profile, identity)
	if err != nil {
		return nil, err
	}
	if err := applyEntries(report.Entries); err != nil {
		return nil, err
	}
	return report, nil
}

func applyEntries(entries []Entry) error {
	for _, entry := range entries {
		if entry.Symlink {
			if err := os.Lchown(entry.Path, entry.UID, entry.GID); err != nil {
				return fmt.Errorf("ownership: chown symlink %s: %w", entry.Rel, err)
			}
			continue
		}
		if err := os.Chown(entry.Path, entry.UID, entry.GID); err != nil {
			return fmt.Errorf("ownership: chown %s: %w", entry.Rel, err)
		}
		// Chown clears setgid/setuid; apply mode afterwards.
		if err := os.Chmod(entry.Path, entry.Mode); err != nil {
			return fmt.Errorf("ownership: chmod %s: %w", entry.Rel, err)
		}
	}
	return nil
}

func ownerForPath(root, path string, group policy.Group, identity Identity) (int, int) {
	if group != policy.GroupProtected {
		return ownerForGroup(group, identity)
	}
	rel, err := filepath.Rel(root, path)
	if err == nil {
		first := strings.Split(filepath.ToSlash(rel), "/")[0]
		switch first {
		case "browser":
			if identity.Browser != nil {
				return identity.Browser.UID, ServiceGID
			}
		case "mcp":
			if identity.MCP != nil {
				return identity.MCP.UID, ServiceGID
			}
		}
	}
	return defaultControlOwner, defaultControlGroup
}

func ownerForGroup(group policy.Group, identity Identity) (int, int) {
	if group == policy.GroupAgent {
		return identity.UID, identity.GID
	}
	return defaultControlOwner, ServiceGID
}

func dirMode(group policy.Group) os.FileMode {
	switch group {
	case policy.GroupProtected:
		return modeProtectedDir
	case policy.GroupSystem:
		return modeSystemDir
	default:
		return modeAgentDir
	}
}

func fileMode(group policy.Group, executable bool) os.FileMode {
	switch group {
	case policy.GroupProtected:
		if executable {
			return modeProtectedExec
		}
		return modeProtectedFile
	case policy.GroupSystem:
		if executable {
			return modeSystemExec
		}
		return modeSystemFile
	default:
		if executable {
			return modeAgentExec
		}
		return modeAgentFile
	}
}

func isStateDBBase(base string) bool {
	switch base {
	case "state.db", "state.db-wal", "state.db-shm", "state.db-journal", "state.db-journal-mode":
		return true
	}
	return false
}

// ProfileRoot returns the profile directory for a named profile.
func ProfileRoot(globalRoot, profile string) string {
	return filepath.Join(globalRoot, "profiles", profile)
}
