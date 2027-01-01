// Package files stores bounded private user and memory notes on disk.
package files

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/layout"
)

const separator = "§"

var safeID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// Operation changes one delimiter-separated entry. Replace and remove select
// exactly one entry containing OldText.
type Operation struct {
	Action  string
	Content string
	OldText string
}

// Store owns per-user files below root/<userID>/memories.
type Store struct{ root, profile string }

// NewStore creates a store rooted at the supplied data directory.
func NewStore(root string) *Store { return &Store{root: root} }

// NewProfileStore binds private memory directly to one existing profile root.
// Every operation must carry the same trusted profile identity.
func NewProfileStore(root, profile string) *Store { return &Store{root: root, profile: profile} }

// Read returns the private USER.md and MEMORY.md contents; missing files are empty.
// Each file is read independently without a lock because writes replace files atomically.
func (s *Store) Read(ctx context.Context, userID string) (string, string, error) {
	var user, memory string
	err := s.withDir(ctx, userID, false, func(dir string) error {
		var err error
		user, err = readFile(dir, "USER.md", 1375)
		if err != nil {
			return err
		}
		memory, err = readFile(dir, "MEMORY.md", 2200)
		return err
	})
	if errors.Is(err, errMissingUserDir) {
		return "", "", nil
	}
	return user, memory, err
}

// Apply atomically replaces one target file after validating all operations.
// No changes are written if any operation fails.
func (s *Store) Apply(ctx context.Context, userID, target string, ops []Operation) (string, error) {
	name, limit, err := targetFile(target)
	if err != nil {
		return "", err
	}
	if len(ops) == 0 || len(ops) > 20 {
		return "", errOpsRange
	}
	var result string
	err = s.locked(ctx, userID, true, []string{name + ".lock"}, func(dir string) error {
		current, err := readFile(dir, name, limit)
		if err != nil {
			return err
		}
		entries, err := split(current)
		if err != nil {
			return err
		}
		for _, op := range ops {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !utf8.ValidString(op.Content) || !utf8.ValidString(op.OldText) {
				return errInvalidUTF8
			}
			switch op.Action {
			case "add":
				if op.OldText != "" {
					return errAddOldText
				}
				content := strings.TrimSpace(op.Content)
				if err := validEntry(content); err != nil {
					return err
				}
				entries = append(entries, content)
			case "replace", "remove":
				if !utf8.ValidString(op.OldText) || strings.TrimSpace(op.OldText) == "" {
					return errOldTextEmpty
				}
				index := -1
				for i, entry := range entries {
					if strings.Contains(entry, op.OldText) {
						if index != -1 {
							return errOldTextAmbiguous
						}
						index = i
					}
				}
				if index == -1 {
					return errOldTextNotFound
				}
				if op.Action == "replace" {
					content := strings.TrimSpace(op.Content)
					if err := validEntry(content); err != nil {
						return err
					}
					entries[index] = content
				} else {
					if op.Content != "" {
						return errRemoveContent
					}
					entries = append(entries[:index], entries[index+1:]...)
				}
			default:
				return errInvalidAction
			}
		}
		result = strings.Join(entries, "\n§\n")
		if utf8.RuneCountInString(result) > limit {
			return fmt.Errorf("target exceeds %d runes; current entries (%d/%d chars): %s: %w", limit, utf8.RuneCountInString(current), limit, current, errTarget)
		}
		return writeFile(ctx, dir, name, result)
	})
	return result, err
}

// Delete removes both private files while holding both writer locks. The lock
// files and directory remain to preserve cross-process lock identity.
func (s *Store) Delete(ctx context.Context, userID string) error {
	err := s.locked(ctx, userID, false, []string{"USER.md.lock", "MEMORY.md.lock"}, func(dir string) (removeErr error) {
		for _, name := range []string{"USER.md", "MEMORY.md"} {
			if _, err := readFile(dir, name, 2200); err != nil {
				return err
			}
		}
		d, err := os.Open(dir)
		if err != nil {
			return err
		}
		defer d.Close()
		removed := false
		defer func() {
			if removed {
				removeErr = errors.Join(removeErr, d.Sync())
			}
		}()
		for _, name := range []string{"USER.md", "MEMORY.md"} {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			} else if err == nil {
				removed = true
			}
		}
		return nil
	})
	if errors.Is(err, errMissingUserDir) {
		return nil
	}
	return err
}

func targetFile(target string) (string, int, error) {
	switch target {
	case "user":
		return "USER.md", 1375, nil
	case "memory":
		return "MEMORY.md", 2200, nil
	default:
		return "", 0, errTarget
	}
}

func validEntry(entry string) error {
	if !utf8.ValidString(entry) || strings.TrimSpace(entry) == "" {
		return errEntryEmpty
	}
	for _, line := range strings.Split(entry, "\n") {
		if strings.TrimSuffix(line, "\r") == separator {
			return errEntryDelimiter
		}
	}
	return nil
}

func split(content string) ([]string, error) {
	if content == "" {
		return nil, nil
	}
	entries := strings.Split(content, "\n§\n")
	for i, entry := range entries {
		entries[i] = strings.TrimSpace(entry)
		if err := validEntry(entries[i]); err != nil {
			return nil, err
		}
	}
	return entries, nil
}

func readFile(dir, name string, limit int) (string, error) {
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || memoryModeUnsafe(filepath.Join(dir, name), info.Mode()) {
		return "", errNotRegular
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(limit*4+1)))
	if err != nil {
		return "", err
	}
	if len(data) > limit*4 || !utf8.Valid(data) || utf8.RuneCount(data) > limit {
		return "", errOversized
	}
	return string(data), nil
}

func writeFile(ctx context.Context, dir, name, content string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".memory-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	fileMode := os.FileMode(0600)
	if layout.ActiveForPath(filepath.Join(dir, name)) {
		fileMode = 0644
	}
	if err := f.Chmod(fileMode); err != nil {
		f.Close()
		return err
	}
	if _, err := f.WriteString(content); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), filepath.Join(dir, name)); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// RepairProfile tightens permissions on existing profile memory paths without
// creating anything. Missing paths stay missing so creation remains lazy;
// symlinks and foreign-owned paths are left for the fail-closed checks.
func RepairProfile(root, profile string) {
	if layout.ActiveForProfileRoot(root) {
		return
	}
	if root == "" || profile == "" || !safeID.MatchString(profile) {
		return
	}
	repairMemoryDir(root, "files_root_dir", profile)
	dir := filepath.Join(root, "memories")
	repairMemoryDir(dir, "files_memories_dir", profile)
	for _, name := range []string{"USER.md", "MEMORY.md", "USER.md.lock", "MEMORY.md.lock"} {
		repairMemoryFile(filepath.Join(dir, name), "memories/"+name, profile)
	}
}

func logFilesRepair(artifact string, before os.FileMode, profile string) {
	config.NewLogger(config.LevelWarn).Server("files").Warn("files.perms.repaired", "repaired private permissions", config.F("config_source", artifact), config.F("old_mode", int(before.Perm())), config.F("profile", profile))
}

func repairMemoryDir(path, artifact, profile string) {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return
	}
	if info.Mode().Perm()&0077 == 0 {
		return
	}
	before := info.Mode()
	if err := os.Chmod(path, 0700); err != nil {
		return
	}
	logFilesRepair(artifact, before, profile)
}

func repairMemoryFile(path, artifact, profile string) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return
	}
	if info.Mode().Perm()&0077 == 0 {
		return
	}
	before := info.Mode()
	if err := os.Chmod(path, 0600); err != nil {
		return
	}
	logFilesRepair(artifact, before, profile)
}

func (s *Store) withDir(ctx context.Context, userID string, create bool, fn func(string) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !safeID.MatchString(userID) {
		return errInvalidUserID
	}
	if s == nil || s.root == "" {
		return errRootEmpty
	}
	root, err := filepath.Abs(s.root)
	if err != nil {
		return err
	}
	dir := filepath.Join(root, userID, "memories")
	if s.profile != "" {
		if userID != s.profile {
			return errProfileMismatch
		}
		info, err := os.Lstat(root)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return errRootUnsafe
		}
		dir = filepath.Join(root, "memories")
	}
	// Reject symlinks at every ancestor, including a configured root symlink.
	path := string(filepath.Separator)
	for _, part := range strings.Split(strings.TrimPrefix(dir, path), path) {
		if part == "" {
			continue
		}
		path = filepath.Join(path, part)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			if !create {
				return errMissingUserDir
			}
			createMode := os.FileMode(0700)
			if layout.ActiveForProfileRoot(s.root) {
				createMode = 0755
			}
			if err := os.Mkdir(path, createMode); err != nil && !errors.Is(err, os.ErrExist) {
				return err
			}
			info, err = os.Lstat(path)
		}
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return errStoreUnsafe
		}
		if path == dir && memoryModeUnsafe(path, info.Mode()) {
			return errStorePrivate
		}
		if path == filepath.Dir(dir) && memoryParentUnsafe(path, info.Mode()) {
			return errStorePrivate
		}
	}
	return fn(dir)
}

func (s *Store) locked(ctx context.Context, userID string, create bool, names []string, fn func(string) error) error {
	return s.withDir(ctx, userID, create, func(dir string) error {
		for _, name := range names {
			lock, err := acquireLock(ctx, dir, name)
			if err != nil {
				return err
			}
			defer func() {
				syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
				lock.Close()
			}()
		}
		return fn(dir)
	})
}

func acquireLock(ctx context.Context, dir, name string) (*os.File, error) {
	lockMode := os.FileMode(0600)
	if layout.ActiveForPath(dir) {
		lockMode = 0644
	}
	lock, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, lockMode)
	if err != nil {
		return nil, err
	}
	info, err := lock.Stat()
	if err != nil {
		lock.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() || memoryModeUnsafe(filepath.Join(dir, name), info.Mode()) {
		lock.Close()
		return nil, errLockUnsafe
	}
	for {
		if err := ctx.Err(); err != nil {
			lock.Close()
			return nil, err
		}
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return lock, nil
		}
		if err != syscall.EWOULDBLOCK && err != syscall.EAGAIN {
			lock.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			lock.Close()
			return nil, ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func memoryModeUnsafe(path string, mode os.FileMode) bool {
	if layout.ActiveForPath(path) {
		return mode.Perm()&0022 != 0
	}
	return mode.Perm()&0077 != 0
}

func memoryParentUnsafe(path string, mode os.FileMode) bool {
	if layout.ActiveForPath(path) {
		return mode.Perm()&0002 != 0
	}
	return mode.Perm()&0077 != 0
}
