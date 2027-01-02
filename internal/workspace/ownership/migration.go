package ownership

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
)

var profileDirNameRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

// ValidProfileName accepts ordinary profile directory names including
// "default", which is an ordinary profile on disk in the Unix layout.
func ValidProfileName(name string) bool {
	return profileDirNameRE.MatchString(name)
}

// LegacyDefaultMoves returns top-level legacy default-profile entries that
// belong under profiles/default once the Unix layout is active. Global config
// and control directories stay at the global root.
func LegacyDefaultMoves(globalRoot string) ([]string, error) {
	entries, err := os.ReadDir(globalRoot)
	if err != nil {
		return nil, err
	}
	var moves []string
	for _, entry := range entries {
		name := entry.Name()
		switch {
		case name == "config.yaml", name == "config.yaml.last-known-good",
			name == ".env", len(name) > 5 && name[:5] == ".env.",
			name == "profiles", name == ControlDirName, name == "run":
			continue
		}
		moves = append(moves, name)
	}
	sort.Strings(moves)
	return moves, nil
}

// MigrateLegacyDefault moves legacy default-profile files from the global
// root into profiles/default when apply is true. It fails closed on
// conflicting destination entries. Dry-run returns the planned names.
func MigrateLegacyDefault(globalRoot string, apply bool) ([]string, error) {
	moves, err := LegacyDefaultMoves(globalRoot)
	if err != nil {
		return nil, err
	}
	if len(moves) == 0 {
		if apply {
			if err := ensureDefaultProfileFiles(globalRoot); err != nil {
				return nil, err
			}
		}
		return nil, nil
	}
	destDir := ProfileRoot(globalRoot, "default")
	if apply {
		if os.Geteuid() != 0 {
			return nil, ErrRootRequired
		}
		if info, err := os.Lstat(destDir); errors.Is(err, os.ErrNotExist) {
			if err := os.MkdirAll(filepath.Dir(destDir), 0755); err != nil {
				return nil, err
			}
			if err := os.Mkdir(destDir, 0700); err != nil {
				return nil, err
			}
		} else if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("ownership: default profile destination is not a safe directory")
		}
	}
	for _, name := range moves {
		src := filepath.Join(globalRoot, name)
		dst := filepath.Join(destDir, name)
		if _, err := os.Lstat(dst); err == nil {
			return nil, fmt.Errorf("ownership: default profile destination already contains %q", name)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if apply {
			if err := os.Rename(src, dst); err != nil {
				return nil, fmt.Errorf("ownership: move legacy default entry: %w", err)
			}
		}
	}
	if apply {
		if err := ensureDefaultProfileFiles(globalRoot); err != nil {
			return nil, err
		}
	}
	return moves, nil
}

func ensureDefaultProfileFiles(globalRoot string) error {
	dir := ProfileRoot(globalRoot, "default")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	for name, content := range map[string]string{
		"config.yaml": "{}\n",
		".env":        "",
	} {
		path := filepath.Join(dir, name)
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			if err := os.WriteFile(path, []byte(content), 0600); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
	}
	// A migrated profile needs a state database; create only when absent.
	// The caller's migration command runs in the control process and opens
	// state through the normal database initializer.
	return nil
}
