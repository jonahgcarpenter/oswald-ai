package ownership

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/layout"
	"github.com/jonahgcarpenter/oswald-ai/internal/workspace/policy"
)

// ErrRegistryMissing indicates a root control process found the new profile
// layout but no ownership registry. Running as root without the registry is a
// fail-closed condition: dropping to a guessed identity is unsafe.
var ErrRegistryMissing = errors.New("profile ownership registry is missing")

// GlobalAndProfile maps a profile root under <global>/profiles/<name> to its
// global root and profile name. Legacy roots outside profiles/ return false.
func GlobalAndProfile(profileRoot string) (globalRoot, profile string, ok bool) {
	global, ok := layout.GlobalForProfileRoot(profileRoot)
	if !ok {
		return "", "", false
	}
	abs, err := filepath.Abs(profileRoot)
	if err != nil {
		return "", "", false
	}
	name := filepath.Base(filepath.Clean(abs))
	if !validProfileDirName(name) {
		return "", "", false
	}
	return global, name, true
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
	return CredentialForRole(profileRoot, RoleProfile)
}

// CredentialForRole returns the credential for a profile role (profile,
// browser, or mcp). Non-root/legacy execution returns nil.
func CredentialForRole(profileRoot string, role Role) (*syscall.Credential, error) {
	if os.Geteuid() != 0 && os.Geteuid() != ServiceUID {
		return nil, nil
	}
	global, profile, ok := GlobalAndProfile(profileRoot)
	if !ok || !layout.Active(global) {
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
	uid, gid := id.UID, id.GID
	switch role {
	case RoleBrowser:
		if id.Browser == nil {
			return nil, fmt.Errorf("%w for profile %q browser role", ErrRegistryMissing, profile)
		}
		uid, gid = id.Browser.UID, id.Browser.GID
	case RoleMCP:
		if id.MCP == nil {
			return nil, fmt.Errorf("%w for profile %q MCP role", ErrRegistryMissing, profile)
		}
		uid, gid = id.MCP.UID, id.MCP.GID
	case RoleProfile:
	default:
		return nil, fmt.Errorf("ownership: unknown role %q", role)
	}
	return &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid), Groups: []uint32{uint32(gid)}}, nil
}

// IdentityForProfileRoot loads the full identity (profile + roles) for a root.
func IdentityForProfileRoot(profileRoot string) (Identity, bool, error) {
	global, profile, ok := GlobalAndProfile(profileRoot)
	if !ok {
		return Identity{}, false, nil
	}
	reg, err := LoadRegistry(global)
	if err != nil {
		return Identity{}, false, err
	}
	id, ok := reg.ProfileIDs(profile)
	return id, ok, nil
}

// SetProcessCredential installs the profile credential on a child process.
// It is a no-op outside root/new-layout execution.
func SetProcessCredential(profileRoot string, attr *syscall.SysProcAttr) error {
	return SetProcessCredentialRole(profileRoot, RoleProfile, attr)
}

// SetProcessCredentialRole installs the credential for one profile role.
func SetProcessCredentialRole(profileRoot string, role Role, attr *syscall.SysProcAttr) error {
	cred, err := CredentialForRole(profileRoot, role)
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
	if os.Geteuid() != 0 && os.Geteuid() != ServiceUID {
		return nil
	}
	cred, err := CredentialForProfileRoot(profileRoot)
	if err != nil {
		return err
	}
	if cred == nil {
		return nil
	}
	id, ok, err := IdentityForProfileRoot(profileRoot)
	if err != nil {
		return err
	}
	if !ok {
		id = Identity{UID: int(cred.Uid), GID: int(cred.Gid)}
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	entry := Entry{Path: path, Group: policy.Classify(path, profileRoot)}
	if info.Mode()&os.ModeSymlink != 0 {
		entry.Symlink = true
		entry.UID, entry.GID = ownerForPath(profileRoot, path, entry.Group, id)
		return applyEntries([]Entry{entry})
	}
	executable := info.Mode().Perm()&0111 != 0
	if info.IsDir() {
		entry.Dir = true
		switch {
		case filepath.Clean(path) == filepath.Clean(profileRoot):
			entry.Group = policy.GroupProtected
			entry.Mode = modeProfileRoot
			entry.UID = defaultControlOwner
			entry.GID = id.GID
		case filepath.Base(path) == "plugins" && filepath.Dir(path) == profileRoot:
			entry.Group = policy.GroupSystem
			entry.Mode = modeMixedContainer
			entry.UID = defaultControlOwner
			entry.GID = id.GID
		default:
			entry.Mode = dirMode(entry.Group)
			entry.UID, entry.GID = ownerForPath(profileRoot, path, entry.Group, id)
		}
	} else {
		if isStateDBBase(filepath.Base(path)) && entry.Group == policy.GroupSystem {
			entry.Mode = modeStateDBFile
			entry.UID = ServiceUID
			entry.GID = id.GID
		} else {
			entry.Mode = fileMode(entry.Group, executable)
			entry.UID, entry.GID = ownerForPath(profileRoot, path, entry.Group, id)
		}
	}
	return applyEntries([]Entry{entry})
}

// findProfileRoot locates the active-layout profile root containing abs.
// Paths outside profiles/ and legacy roots return ok=false.
func findProfileRoot(abs string) (string, bool) {
	cur := filepath.Clean(abs)
	for {
		if _, _, ok := GlobalAndProfile(cur); ok {
			global, _ := layout.GlobalForProfileRoot(cur)
			if layout.Active(global) {
				return cur, true
			}
			return "", false
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", false
		}
		cur = parent
	}
}

// FixPathForAbsolute locates the profile root containing abs and applies the
// ownership matrix. Paths outside active profiles/ or non-root execution are
// no-ops.
func FixPathForAbsolute(path string) error {
	if os.Geteuid() != 0 && os.Geteuid() != ServiceUID {
		return nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil
	}
	root, ok := findProfileRoot(abs)
	if !ok {
		return nil
	}
	return FixPath(root, abs)
}

// FixPathChainForAbsolute applies the ownership matrix to every existing
// component from the active profile root down to path. Control processes run
// as root and may create parent directories; this re-homes each component.
func FixPathChainForAbsolute(path string) error {
	if os.Geteuid() != 0 && os.Geteuid() != ServiceUID {
		return nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil
	}
	root, ok := findProfileRoot(abs)
	if !ok {
		return nil
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil
	}
	if err := FixPath(root, root); err != nil {
		return err
	}
	if rel == "." {
		return nil
	}
	current := root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		current = filepath.Join(current, part)
		if err := FixPath(root, current); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
	}
	return nil
}

// FixPathTreeForAbsolute applies the ownership matrix recursively to path.
// Symlinks are retargeted by ownership only and never followed.
func FixPathTreeForAbsolute(path string) error {
	if os.Geteuid() != 0 && os.Geteuid() != ServiceUID {
		return nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil
	}
	root, ok := findProfileRoot(abs)
	if !ok {
		return nil
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return FixPath(root, abs)
	}
	return filepath.WalkDir(abs, func(current string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		return FixPath(root, current)
	})
}

// ServiceCredential returns the orchestrator credential with supplementary
// groups for every profile home. Service-managed paths are group-owned by the
// service identity; profile-owned directories grant group write to their own
// profile GID so the trusted orchestrator can maintain caches and state.
func ServiceCredential(globalRoot string) (*syscall.Credential, error) {
	reg, err := LoadRegistry(globalRoot)
	if err != nil {
		return nil, err
	}
	groups := []uint32{uint32(ServiceGID)}
	seen := map[uint32]bool{uint32(ServiceGID): true}
	for _, id := range reg.Profiles {
		if id.GID >= UIDBase && id.GID <= UIDMax && !seen[uint32(id.GID)] {
			seen[uint32(id.GID)] = true
			groups = append(groups, uint32(id.GID))
		}
	}
	return &syscall.Credential{Uid: ServiceUID, Gid: ServiceGID, Groups: groups}, nil
}

// CredentialForGlobalRole returns a credential for a role that is not bound to
// one profile. The scanner role parses untrusted media without profile access.
func CredentialForGlobalRole(globalRoot string, role Role) (*syscall.Credential, error) {
	if os.Geteuid() != 0 && os.Geteuid() != ServiceUID {
		return nil, nil
	}
	if !layout.Active(globalRoot) {
		return nil, nil
	}
	if role != RoleMedia {
		return nil, fmt.Errorf("ownership: role %q is profile-scoped", role)
	}
	return &syscall.Credential{Uid: MediaUID, Gid: MediaGID, Groups: []uint32{MediaGID, ServiceGID}}, nil
}

// SetGlobalRoleCredential installs a global helper credential on a child.
func SetGlobalRoleCredential(globalRoot string, role Role, attr *syscall.SysProcAttr) error {
	cred, err := CredentialForGlobalRole(globalRoot, role)
	if err != nil || cred == nil {
		return err
	}
	if attr == nil {
		return fmt.Errorf("ownership: SysProcAttr is required")
	}
	attr.Credential = cred
	return nil
}

// ChownProfilePath transfers one staging path to the owning profile. The
// trusted service identity uses it before running package lifecycle tools so
// third-party install commands never run with the orchestrator identity.
func ChownProfilePath(profileRoot, path string) error {
	if os.Geteuid() != 0 && os.Geteuid() != ServiceUID {
		return nil
	}
	cred, err := CredentialForRole(profileRoot, RoleProfile)
	if err != nil || cred == nil {
		return err
	}
	return os.Lchown(path, int(cred.Uid), int(cred.Gid))
}

// ChownTreeToProfile transfers a staging/install tree to the owning profile so
// package tools run as that user. Callers restore policy ownership afterward.
func ChownTreeToProfile(profileRoot, path string) error {
	if os.Geteuid() != 0 && os.Geteuid() != ServiceUID {
		return nil
	}
	cred, err := CredentialForRole(profileRoot, RoleProfile)
	if err != nil || cred == nil {
		return err
	}
	return filepath.WalkDir(path, func(current string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		return os.Lchown(current, int(cred.Uid), int(cred.Gid))
	})
}
