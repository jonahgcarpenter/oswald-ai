// Package upgrade owns automatic, ordered transitions of the persisted Oswald
// installation layout. The service runs every pending migration before it
// opens profile state or starts listeners; operators never run migration
// commands by hand.
package upgrade

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"syscall"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/layout"
	"github.com/jonahgcarpenter/oswald-ai/internal/workspace/ownership"
)

// CurrentVersion is the installation layout version this binary expects.
const CurrentVersion = 2

// LockFileName is the exclusive migration lock under the root-owned control
// directory. It is never an operator-facing interface.
const LockFileName = ".migrations.lock"

var (
	errRootRequired    = config.NewCodedError("upgrade_root_required", "oswald: installation migration requires root")
	errBusy            = config.NewCodedError("upgrade_busy", "oswald: another process is migrating the installation")
	errNewerInstall    = config.NewCodedError("upgrade_newer_installation", "oswald: installation layout is newer than this binary supports")
	errMigrationFailed = config.NewCodedError("upgrade_failed", "oswald: installation migration failed")
)

type migration struct {
	version int
	name    string
	apply   func(context.Context, string) error
}

func migrations() []migration {
	return []migration{
		{version: 1, name: "unix-profile-ownership", apply: applyOwnershipLayout},
		{version: 2, name: "service-user-ownership", apply: applyOwnershipLayout},
	}
}

// Ensure brings a fresh or existing installation to CurrentVersion. It
// acquires an exclusive process lock for all pending work and writes each
// version marker only after that migration has completed. Failures leave the
// previous version in place so the next start can safely retry.
func Ensure(ctx context.Context, globalRoot string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	abs, err := filepath.Abs(globalRoot)
	if err != nil {
		return fmt.Errorf("%w: resolve installation root", errMigrationFailed)
	}
	current := layout.VersionAt(abs)
	if current > CurrentVersion {
		return fmt.Errorf("%w: found version %d", errNewerInstall, current)
	}
	pending := pendingMigrations(current)
	if len(pending) == 0 {
		return Verify(abs)
	}
	if os.Geteuid() != 0 {
		return fmt.Errorf("%w: pending layout version %d", errRootRequired, current+1)
	}
	unlock, err := lockInstallation(abs)
	if err != nil {
		return err
	}
	defer unlock()

	// Another starter may have completed the migration while this process
	// waited for the lock.
	current = layout.VersionAt(abs)
	if current > CurrentVersion {
		return fmt.Errorf("%w: found version %d", errNewerInstall, current)
	}
	for _, step := range pendingMigrations(current) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := step.apply(ctx, abs); err != nil {
			return fmt.Errorf("%w at version %d: %w", errMigrationFailed, step.version, err)
		}
		if err := layout.WriteMarker(abs, step.version); err != nil {
			return fmt.Errorf("%w: record version %d", errMigrationFailed, step.version)
		}
	}
	if err := Verify(abs); err != nil {
		_ = os.Remove(layout.MarkerPath(abs))
		return err
	}
	return nil
}

func pendingMigrations(current int) []migration {
	all := migrations()
	sort.Slice(all, func(i, j int) bool { return all[i].version < all[j].version })
	out := make([]migration, 0, len(all))
	for _, step := range all {
		if step.version > current {
			out = append(out, step)
		}
	}
	return out
}

func lockInstallation(globalRoot string) (func(), error) {
	control := filepath.Join(globalRoot, layout.ControlDirName)
	if err := os.MkdirAll(control, 0700); err != nil {
		return nil, fmt.Errorf("%w: prepare control directory", errMigrationFailed)
	}
	if err := os.Chmod(control, 0700); err != nil {
		return nil, fmt.Errorf("%w: secure control directory", errMigrationFailed)
	}
	path := filepath.Join(control, LockFileName)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("%w: open migration lock", errMigrationFailed)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errBusy
		}
		return nil, fmt.Errorf("%w: lock installation", errMigrationFailed)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

func applyOwnershipLayout(ctx context.Context, globalRoot string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := ownership.MigrateLegacyDefault(globalRoot, true); err != nil {
		return err
	}
	names, err := profileNames(filepath.Join(globalRoot, "profiles"))
	if err != nil {
		return err
	}
	reg, err := ownership.LoadRegistry(globalRoot)
	if err != nil {
		return err
	}
	identities := make(map[string]ownership.Identity, len(names))
	changed := false
	for _, name := range names {
		id, allocated, err := reg.EnsureProfile(name)
		if err != nil {
			return err
		}
		identities[name] = id
		changed = changed || allocated
	}
	if _, err := ownership.PlanGlobal(globalRoot); err != nil {
		return err
	}
	for _, name := range names {
		if _, err := ownership.PlanProfile(globalRoot, name, identities[name]); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if changed {
		if err := ownership.SaveRegistry(globalRoot, reg); err != nil {
			return err
		}
	}
	if _, err := ownership.ApplyGlobal(globalRoot); err != nil {
		return err
	}
	for _, name := range names {
		if _, err := ownership.ApplyProfile(globalRoot, name, identities[name]); err != nil {
			return err
		}
	}
	return nil
}

func profileNames(profilesRoot string) ([]string, error) {
	entries, err := os.ReadDir(profilesRoot)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		info, err := os.Lstat(filepath.Join(profilesRoot, entry.Name()))
		if err != nil {
			return nil, err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || !ownership.ValidProfileName(entry.Name()) {
			return nil, errors.New("upgrade: unexpected profile directory entry")
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	return names, nil
}
