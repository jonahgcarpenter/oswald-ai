package ownership

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/jonahgcarpenter/oswald-ai/internal/workspace/policy"
)

// ErrRegistryMissing indicates a root control process found the new profile
// layout but no ownership registry. Running as root without the registry is a
// fail-closed condition: dropping to a guessed identity is unsafe.
var ErrRegistryMissing = errors.New("profile ownership registry is missing")

// GlobalAndProfile maps a profile root under <global>/profiles/<name> to its
// global root and profile name. Legacy roots outside profiles/ return false.
func GlobalAndProfile(profileRoot string) (globalRoot, profile string, ok bool) {
	if profileRoot == "" {
		return "", "", false
	}
	abs, err := filepath.Abs(profileRoot)
	if err != nil {
		return "", "", false
	}
	abs = filepath.Clean(abs)
	parent := filepath.Dir(abs)
	if filepath.Base(parent) != "profiles" {
		return "", "", false
	}
	name := filepath.Base(abs)
	if !validProfileDirName(name) {
		return "", "", false
	}
	return filepath.Dir(parent), name, true
}

func validProfileDirName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return name[0] >= 'a' && name[0] <= 'z' && len(name) <= 64
}

// CredentialForProfileRoot returns the process credential for a profile root
// when running as root under the new layout. Non-root processes and legacy
// roots return nil so ordinary tests and runtime stay unchanged.
func CredentialForProfileRoot(profileRoot string) (*syscall.Credential, error) {
	if os.Geteuid() != 0 {
		return nil, nil
	}
	global, profile, ok := GlobalAndProfile(profileRoot)
	if !ok {
		return nil, nil
	}
	if _, err := os.Stat(RegistryPath(global)); errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w for profile %q", ErrRegistryMissing, profile)
	} else if err != nil {
		return nil, err
	}
	reg, err := LoadRegistry(global)
	if err != nil {
		return nil, err
	}
	id, ok := reg.ProfileIDs(profile)
	if !ok {
		return nil, fmt.Errorf("%w for profile %q", ErrRegistryMissing, profile)
	}
	return &syscall.Credential{Uid: uint32(id.UID), Gid: uint32(id.GID), Groups: []uint32{uint32(id.GID)}}, nil
}

// SetProcessCredential installs the profile credential on a child process.
// It is a no-op outside root/new-layout execution.
func SetProcessCredential(profileRoot string, attr *syscall.SysProcAttr) error {
	cred, err := CredentialForProfileRoot(profileRoot)
	if err != nil || cred == nil {
		return err
	}
	if attr == nil {
		return fmt.Errorf("ownership: SysProcAttr is required")
	}
	attr.Credential = cred
	return nil
}

// FixPath applies the planned owner/mode to one path inside a profile root.
// It is used after control writes a file into an agent-managed location so
// the owning profile, rather than root, owns what it may later edit.
func FixPath(profileRoot, path string) error {
	if os.Geteuid() != 0 {
		return nil
	}
	cred, err := CredentialForProfileRoot(profileRoot)
	if err != nil {
		return err
	}
	if cred == nil {
		return nil
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	entry := Entry{Path: path, Group: policy.Classify(path, profileRoot)}
	if info.Mode()&os.ModeSymlink != 0 {
		entry.Symlink = true
		entry.UID, entry.GID = ownerForGroup(entry.Group, Identity{UID: int(cred.Uid), GID: int(cred.Gid)})
		return applyEntries([]Entry{entry})
	}
	executable := info.Mode().Perm()&0111 != 0
	if info.IsDir() {
		entry.Dir = true
		if filepath.Base(path) == "plugins" && filepath.Dir(path) == profileRoot {
			entry.Group = policy.GroupSystem
			entry.Mode = modeMixedContainer
			entry.UID = defaultControlOwner
			entry.GID = int(cred.Gid)
		} else {
			entry.Mode = dirMode(entry.Group)
			entry.UID, entry.GID = ownerForGroup(entry.Group, Identity{UID: int(cred.Uid), GID: int(cred.Gid)})
		}
	} else {
		if isStateDBBase(filepath.Base(path)) && entry.Group == policy.GroupSystem {
			entry.Mode = modeStateDBFile
			entry.UID = defaultControlOwner
			entry.GID = int(cred.Gid)
		} else {
			entry.Mode = fileMode(entry.Group, executable)
			entry.UID, entry.GID = ownerForGroup(entry.Group, Identity{UID: int(cred.Uid), GID: int(cred.Gid)})
		}
	}
	return applyEntries([]Entry{entry})
}

// FixPathForAbsolute locates the profile root containing abs and applies the
// ownership matrix. Paths outside profiles/ or non-root execution are no-ops.
func FixPathForAbsolute(path string) error {
	if os.Geteuid() != 0 {
		return nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil
	}
	cur := filepath.Dir(abs)
	for cur != filepath.Dir(cur) {
		parent := filepath.Dir(cur)
		if filepath.Base(parent) == "profiles" {
			if _, _, ok := GlobalAndProfile(cur); ok {
				return FixPath(cur, abs)
			}
			return nil
		}
		cur = parent
	}
	return nil
}
