// Package layout reports whether a global root has been migrated to the
// Unix per-profile ownership layout. The marker lives in the root-owned
// control directory and is shared by config, startup, ownership, and CLI code
// without introducing package cycles.
package layout

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	// Version is the current Unix ownership layout version.
	Version = 1
	// ServiceGID owns the unprivileged orchestrator identity and its group-
	// readable/writable protected and system state.
	ServiceGID = 19999
	// ControlDirName is the root-owned control metadata directory.
	ControlDirName = "control"
	// MarkerFileName records the applied layout version.
	MarkerFileName = "layout-version"
)

// MarkerPath returns the layout marker path for a global root.
func MarkerPath(globalRoot string) string {
	return filepath.Join(globalRoot, ControlDirName, MarkerFileName)
}

// VersionAt reads the marker version. Missing or malformed markers report 0.
func VersionAt(globalRoot string) int {
	data, err := os.ReadFile(MarkerPath(globalRoot))
	if err != nil {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// Active reports whether the Unix ownership layout is active for globalRoot.
func Active(globalRoot string) bool {
	return VersionAt(globalRoot) >= Version
}

// ActiveForProfileRoot reports whether the profile root belongs to a global
// root with the layout marker active.
func ActiveForProfileRoot(profileRoot string) bool {
	global, ok := GlobalForProfileRoot(profileRoot)
	if !ok {
		return false
	}
	return Active(global)
}

// GlobalForProfileRoot maps <global>/profiles/<name> to <global>.
func GlobalForProfileRoot(profileRoot string) (string, bool) {
	if strings.TrimSpace(profileRoot) == "" {
		return "", false
	}
	abs, err := filepath.Abs(profileRoot)
	if err != nil {
		return "", false
	}
	abs = filepath.Clean(abs)
	parent := filepath.Dir(abs)
	if filepath.Base(parent) != "profiles" {
		return "", false
	}
	return filepath.Dir(parent), true
}

// WriteMarker writes the layout version marker atomically.
func WriteMarker(globalRoot string, version int) error {
	if version <= 0 {
		return fmt.Errorf("layout: invalid version %d", version)
	}
	dir := filepath.Join(globalRoot, ControlDirName)
	if err := os.MkdirAll(dir, 0710); err != nil {
		return err
	}
	if err := os.Chmod(dir, os.ModeSetgid|0710); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".layout-version-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0640); err != nil {
		tmp.Close()
		return err
	}
	if _, err := fmt.Fprintf(tmp, "%d\n", version); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, MarkerPath(globalRoot))
}

// ActiveForPath reports whether path lies inside a migrated profile tree.
func ActiveForPath(path string) bool {
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	cur := filepath.Clean(abs)
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return false
		}
		if filepath.Base(parent) == "profiles" {
			return Active(filepath.Dir(parent))
		}
		cur = parent
	}
}

// ActiveForTree reports whether path or any ancestor is an active global root.
func ActiveForTree(path string) bool {
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	cur := filepath.Clean(abs)
	for {
		if Active(cur) {
			return true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return false
		}
		cur = parent
	}
}
