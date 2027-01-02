// Package ownership assigns each profile a stable Unix identity and derives
// the kernel ownership/mode matrix for protected, system-managed, and
// agent-managed paths. It is the migration and permission-planning layer used
// by profile provisioning and the explicit ownership migration command.
package ownership

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/layout"
)

const (
	// ControlDirName is the root-owned control metadata directory.
	ControlDirName = "control"
	// RegistryFileName persists the stable profile -> UID/GID map.
	RegistryFileName = "profile-uids.json"
	// LayoutVersionFileName marks the applied permission layout version.
	LayoutVersionFileName = "layout-version"
	// CurrentLayoutVersion is the Unix ownership/permission layout version.
	CurrentLayoutVersion = 1

	// MediaUID/GID parses untrusted inbound media outside every profile and
	// outside the orchestrator identity.
	MediaUID = 19998
	MediaGID = 19998

	// UIDBase is the first allocatable profile UID/GID.
	UIDBase = 20000
	// UIDMax is the highest allocatable profile UID/GID.
	UIDMax = 59999
)

// ErrRootRequired is returned when an ownership mutation is attempted without
// root privileges.
var ErrRootRequired = errors.New("ownership mutation requires root")

// RoleIdentity is a stable Unix UID/GID for one profile helper role.
type RoleIdentity struct {
	UID int `json:"uid"`
	GID int `json:"gid"`
}

// Identity is the stable Unix UID/GID assigned to one profile, plus the
// dedicated browser and MCP helper roles that own protected same-profile state.
type Identity struct {
	UID     int           `json:"uid"`
	GID     int           `json:"gid"`
	Browser *RoleIdentity `json:"browser,omitempty"`
	MCP     *RoleIdentity `json:"mcp,omitempty"`
}

// Role identifies one helper process identity within a profile.
type Role string

const (
	RoleProfile Role = "profile"
	RoleBrowser Role = "browser"
	RoleMCP     Role = "mcp"
	RoleMedia   Role = "media"
)

// Registry is the persisted profile-to-UID/GID map.
type Registry struct {
	Version  int                 `json:"version"`
	Profiles map[string]Identity `json:"profiles"`
}

// NewRegistry returns an empty registry at the current version.
func NewRegistry() *Registry {
	return &Registry{Version: CurrentLayoutVersion, Profiles: map[string]Identity{}}
}

// ControlDir returns the control metadata directory for a global root.
func ControlDir(globalRoot string) string {
	return filepath.Join(globalRoot, ControlDirName)
}

// RegistryPath returns the persisted UID registry path.
func RegistryPath(globalRoot string) string {
	return filepath.Join(ControlDir(globalRoot), RegistryFileName)
}

// LayoutVersionPath returns the persisted layout marker path.
func LayoutVersionPath(globalRoot string) string {
	return filepath.Join(ControlDir(globalRoot), LayoutVersionFileName)
}

// LoadRegistry reads the registry. A missing file yields an empty registry.
func LoadRegistry(globalRoot string) (*Registry, error) {
	if globalRoot == "" {
		return nil, fmt.Errorf("ownership: global root is required")
	}
	data, err := os.ReadFile(RegistryPath(globalRoot))
	if errors.Is(err, os.ErrNotExist) {
		return NewRegistry(), nil
	}
	if err != nil {
		return nil, fmt.Errorf("ownership: read registry: %w", err)
	}
	var reg Registry
	if err := json.Unmarshal(data, &reg); err != nil {
		return nil, fmt.Errorf("ownership: invalid registry: %w", err)
	}
	if reg.Version == 0 {
		reg.Version = CurrentLayoutVersion
	}
	if reg.Version != CurrentLayoutVersion {
		return nil, fmt.Errorf("ownership: unsupported registry version %d", reg.Version)
	}
	if reg.Profiles == nil {
		reg.Profiles = map[string]Identity{}
	}
	return &reg, nil
}

// SaveRegistry atomically persists the registry under root-owned control dirs.
func SaveRegistry(globalRoot string, reg *Registry) error {
	if globalRoot == "" {
		return fmt.Errorf("ownership: global root is required")
	}
	if reg == nil {
		return fmt.Errorf("ownership: registry is required")
	}
	if reg.Version == 0 {
		reg.Version = CurrentLayoutVersion
	}
	if reg.Profiles == nil {
		reg.Profiles = map[string]Identity{}
	}
	dir := ControlDir(globalRoot)
	if err := os.MkdirAll(dir, modeControlDir); err != nil {
		return fmt.Errorf("ownership: create control dir: %w", err)
	}
	_ = os.Chown(dir, defaultControlOwner, ServiceGID)
	if err := os.Chmod(dir, modeControlDir); err != nil {
		return fmt.Errorf("ownership: chmod control dir: %w", err)
	}
	data, err := json.MarshalIndent(reg, "", "  ")
	if err != nil {
		return fmt.Errorf("ownership: encode registry: %w", err)
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".profile-uids-*.tmp")
	if err != nil {
		return fmt.Errorf("ownership: create temp registry: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0640); err != nil {
		tmp.Close()
		return fmt.Errorf("ownership: chmod temp registry: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("ownership: write temp registry: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("ownership: close temp registry: %w", err)
	}
	if err := os.Rename(tmpName, RegistryPath(globalRoot)); err != nil {
		return fmt.Errorf("ownership: install registry: %w", err)
	}
	return nil
}

// EnsureProfile returns the stable identity for profile, allocating one when
// absent. The returned allocated bool reports whether the registry changed.
func (r *Registry) EnsureProfile(profile string) (Identity, bool, error) {
	if !ValidProfileName(profile) {
		return Identity{}, false, fmt.Errorf("ownership: invalid profile name %q", profile)
	}
	if r.Profiles == nil {
		r.Profiles = map[string]Identity{}
	}
	if id, ok := r.Profiles[profile]; ok {
		if id.UID < UIDBase || id.UID > UIDMax || id.GID < UIDBase || id.GID > UIDMax {
			return Identity{}, false, fmt.Errorf("ownership: invalid stored identity for %q", profile)
		}
		allocated := false
		used := r.usedUIDs()
		if id.Browser == nil {
			role, err := allocateRole(used)
			if err != nil {
				return Identity{}, false, err
			}
			id.Browser = role
			allocated = true
		}
		if id.MCP == nil {
			role, err := allocateRole(used)
			if err != nil {
				return Identity{}, false, err
			}
			id.MCP = role
			allocated = true
		}
		if allocated {
			r.Profiles[profile] = id
		}
		return id, allocated, nil
	}
	used := r.usedUIDs()
	profileID, err := allocateRole(used)
	if err != nil {
		return Identity{}, false, err
	}
	browserID, err := allocateRole(used)
	if err != nil {
		return Identity{}, false, err
	}
	mcpID, err := allocateRole(used)
	if err != nil {
		return Identity{}, false, err
	}
	id := Identity{UID: profileID.UID, GID: profileID.GID, Browser: browserID, MCP: mcpID}
	r.Profiles[profile] = id
	return id, true, nil
}

func (r *Registry) usedUIDs() map[int]bool {
	used := map[int]bool{}
	for _, id := range r.Profiles {
		used[id.UID] = true
		used[id.GID] = true
		if id.Browser != nil {
			used[id.Browser.UID] = true
			used[id.Browser.GID] = true
		}
		if id.MCP != nil {
			used[id.MCP.UID] = true
			used[id.MCP.GID] = true
		}
	}
	return used
}

func allocateRole(used map[int]bool) (*RoleIdentity, error) {
	for uid := UIDBase; uid <= UIDMax; uid++ {
		if used[uid] {
			continue
		}
		used[uid] = true
		return &RoleIdentity{UID: uid, GID: uid}, nil
	}
	return nil, fmt.Errorf("ownership: profile UID range exhausted")
}

// ProfileNames returns the registered profile names in sorted order.
func (r *Registry) ProfileNames() []string {
	names := make([]string, 0, len(r.Profiles))
	for name := range r.Profiles {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// ProfileIDs returns a profile's identity when registered.
func (r *Registry) ProfileIDs(profile string) (Identity, bool) {
	if r == nil || r.Profiles == nil {
		return Identity{}, false
	}
	id, ok := r.Profiles[profile]
	return id, ok
}

// WriteLayoutVersion records that the ownership layout has been applied.
func WriteLayoutVersion(globalRoot string, version int) error {
	return layout.WriteMarker(globalRoot, version)
}

// ReadLayoutVersion reads the persisted layout marker.
func ReadLayoutVersion(globalRoot string) (int, error) {
	return layout.VersionAt(globalRoot), nil
}
