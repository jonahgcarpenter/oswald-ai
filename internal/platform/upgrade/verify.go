package upgrade

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/layout"
	"github.com/jonahgcarpenter/oswald-ai/internal/workspace/ownership"
)

// Verify checks the invariants the active ownership boundary depends on
// before the service opens profile state or starts listeners.
func Verify(globalRoot string) error {
	if os.Geteuid() != 0 {
		return errRootRequired
	}
	if layout.VersionAt(globalRoot) != CurrentVersion {
		return errMigrationFailed
	}
	control := filepath.Join(globalRoot, layout.ControlDirName)
	if info, err := os.Lstat(control); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0710 {
		return errMigrationFailed
	}
	if info, err := os.Lstat(globalRoot); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0771 {
		return errMigrationFailed
	}
	profilesRoot := filepath.Join(globalRoot, "profiles")
	if info, err := os.Lstat(profilesRoot); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm() != 0755 {
		return errMigrationFailed
	}
	reg, err := ownership.LoadRegistry(globalRoot)
	if err != nil {
		return errMigrationFailed
	}
	names, err := profileNames(profilesRoot)
	if err != nil {
		return errMigrationFailed
	}
	for _, name := range names {
		id, ok := reg.ProfileIDs(name)
		if !ok || id.UID == 0 || id.GID == 0 || id.Browser == nil || id.MCP == nil {
			return errMigrationFailed
		}
		root := ownership.ProfileRoot(globalRoot, name)
		info, err := os.Lstat(root)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return errMigrationFailed
		}
		if info.Sys() == nil || info.Mode().Perm()&0002 != 0 || info.Mode()&os.ModeSetgid == 0 || info.Mode()&os.ModeSticky == 0 {
			return errMigrationFailed
		}
	}
	if len(names) == 0 {
		return errors.New("upgrade: active layout has no profile")
	}
	return nil
}

// VerifyService is the orchestrator-side startup check. The root supervisor
// already applied migrations; the unprivileged service only proves that it is
// the configured service identity and that the active layout matches this
// binary before opening profile state.
func VerifyService(globalRoot string) error {
	if os.Geteuid() != ownership.ServiceUID {
		return errRootRequired
	}
	if layout.VersionAt(globalRoot) != CurrentVersion {
		return errMigrationFailed
	}
	return nil
}
