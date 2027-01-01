package config

import (
	"errors"
	"os"
	"path/filepath"
)

// MaxConfigBytes bounds configuration and dotenv files, matching the runtime
// read limit.
const MaxConfigBytes = 256 * 1024

// LastKnownGoodPath returns the private undo target alongside a config or env
// file. It lives in the same directory so the writer's atomic rename keeps
// readers on a stable file either way.
func LastKnownGoodPath(path string) string { return path + ".last-known-good" }

// AtomicWritePrivateFile replaces path via a same-directory temp file, fsync,
// and rename so a watcher or concurrent reader never sees a partial file. An
// existing file must be a regular non-symlink; a missing file is created
// owner-only. Data is bounded to MaxConfigBytes.
func AtomicWritePrivateFile(path string, data []byte) error {
	if len(data) > MaxConfigBytes {
		return errManagedTooLarge
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return errManagedUnavailable
	}
	if info, err := os.Lstat(abs); err == nil {
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return errManagedUnavailable
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return errManagedUnavailable
	}
	dir := filepath.Dir(abs)
	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return errManagedUnavailable
	}
	tmpName := tmp.Name()
	defer func() {
		if tmpName != "" {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return errManagedUnavailable
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return errManagedUnavailable
	}
	if err := tmp.Close(); err != nil {
		return errManagedUnavailable
	}
	if err := os.Chmod(tmpName, 0600); err != nil {
		return errManagedUnavailable
	}
	if os.Geteuid() == 0 {
		// Protected config and env files stay root-owned even when the
		// containing active-layout profile root is setgid to the profile.
		if err := os.Chown(tmpName, 0, 0); err != nil {
			return errManagedUnavailable
		}
		if err := os.Chmod(tmpName, 0600); err != nil {
			return errManagedUnavailable
		}
	}
	if err := os.Rename(tmpName, abs); err != nil {
		return errManagedUnavailable
	}
	tmpName = ""
	return nil
}

// SaveLastKnownGood keeps the previous bytes as the undo target.
func SaveLastKnownGood(path string, data []byte) error {
	return AtomicWritePrivateFile(LastKnownGoodPath(path), data)
}

// CommitConfigCandidate stages a candidate document through the exact startup
// validation pipeline before touching disk. On success the previous bytes are
// kept as the last-known-good target and the candidate is atomically written.
// On failure nothing touches disk. This is the single mediated write path all
// CLI mutation groups must use so no edit can break the configuration.
func CommitConfigCandidate(root, targetPath string, candidate, orig []byte) error {
	if err := StageValidateConfig(root, targetPath, candidate); err != nil {
		return err
	}
	if len(orig) > 0 {
		if err := SaveLastKnownGood(targetPath, orig); err != nil {
			return errManagedUnavailable
		}
	}
	return AtomicWritePrivateFile(targetPath, candidate)
}

// ReadLastKnownGood returns the undo target, or os.ErrNotExist when no
// successful write has been recorded yet.
func ReadLastKnownGood(path string) ([]byte, error) {
	data, err := os.ReadFile(LastKnownGoodPath(path))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxConfigBytes+1 {
		return nil, errManagedTooLarge
	}
	return data, nil
}
