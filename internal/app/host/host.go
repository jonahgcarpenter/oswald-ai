// Package host is the minimal root supervisor for one Oswald installation. It
// runs automatic migrations, owns privileged identity and CLI mediation, starts
// the unprivileged orchestrator, and supervises one profile worker per profile.
// It contains no model, gateway, or tool code.
package host

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/cliipc"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/upgrade"
	"github.com/jonahgcarpenter/oswald-ai/internal/profileworker"
	"github.com/jonahgcarpenter/oswald-ai/internal/workspace/ownership"
	"github.com/jonahgcarpenter/oswald-ai/internal/workspace/process"
)

// Run owns the installation until ctx is cancelled or the orchestrator exits.
func Run(ctx context.Context, root string) error {
	abs, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	if err := upgrade.Ensure(ctx, abs); err != nil {
		return err
	}
	if err := upgrade.Verify(abs); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	reg, err := ownership.LoadRegistry(abs)
	if err != nil {
		return err
	}
	serviceCred, err := ownership.ServiceCredential(abs)
	if err != nil {
		return err
	}
	socketDir := filepath.Join(abs, "run", "workers")
	if err := os.MkdirAll(socketDir, 0711); err != nil {
		return err
	}
	if err := os.Chmod(socketDir, 0711); err != nil {
		return err
	}
	if err := os.Chown(socketDir, ownership.ServiceUID, ownership.ServiceGID); err != nil {
		return err
	}
	socketPath := filepath.Join(socketDir, "workers.sock")
	_ = os.Remove(socketPath)

	entries := make([]cliipc.Entry, 0, len(reg.Profiles))
	names := reg.ProfileNames()
	for _, name := range names {
		id, _ := reg.ProfileIDs(name)
		entries = append(entries, cliipc.Entry{
			Profile: name, ProfileRoot: ownership.ProfileRoot(abs, name),
			UID: uint32(id.UID), GID: uint32(id.GID),
		})
	}
	stopIPC, err := cliipc.Start(ctx, entries, "", serviceCred)
	if err != nil {
		return err
	}
	defer stopIPC()

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	orch, err := startOrchestrator(runCtx, abs, socketPath, serviceCred)
	if err != nil {
		return err
	}
	var workers sync.WaitGroup
	for _, name := range names {
		id, _ := reg.ProfileIDs(name)
		workers.Add(1)
		go func(name string, id ownership.Identity) {
			defer workers.Done()
			runWorker(runCtx, abs, name, id, socketPath)
		}(name, id)
	}
	orchErr := orch.Wait()
	cancel()
	workers.Wait()
	if err := ctx.Err(); err != nil {
		return nil
	}
	if orchErr != nil {
		return fmt.Errorf("host: orchestrator exited: %w", orchErr)
	}
	return nil
}

func startOrchestrator(ctx context.Context, root, socketPath string, cred *syscall.Credential) (*exec.Cmd, error) {
	executable, err := siblingBinary("oswald-server")
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, executable, "--root", root)
	cmd.Env = append(os.Environ(), profileworker.WorkerSocketEnv+"="+socketPath)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Dir = root
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: cred, Pdeathsig: syscall.SIGTERM, AmbientCaps: []uintptr{0, 6, 7}}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return cmd.Process.Signal(syscall.SIGTERM)
	}
	cmd.WaitDelay = 10 * time.Second
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return cmd, nil
}

func runWorker(ctx context.Context, root, name string, id ownership.Identity, socketPath string) {
	executable, err := siblingBinary("oswald-worker")
	if err != nil {
		return
	}
	for {
		if ctx.Err() != nil {
			return
		}
		profileRoot := ownership.ProfileRoot(root, name)
		cmd := exec.CommandContext(ctx, executable, "--profile-root", profileRoot, "--profile", name, "--socket", socketPath)
		cmd.Dir = profileRoot
		cmd.Env = []string{
			"HOME=" + profileRoot,
			"PATH=" + process.SandboxPath(profileRoot),
			"LANG=C.UTF-8",
			"TMPDIR=" + filepath.Join(profileRoot, "cache", "scratch"),
			"OSWALD_HOME=" + profileRoot,
		}
		cmd.Stdout = io.Discard
		cmd.Stderr = io.Discard
		cmd.SysProcAttr = &syscall.SysProcAttr{
			Credential: &syscall.Credential{Uid: uint32(id.UID), Gid: uint32(id.GID), Groups: []uint32{uint32(id.GID)}},
			Pdeathsig:  syscall.SIGTERM,
		}
		cmd.Cancel = func() error {
			if cmd.Process == nil {
				return nil
			}
			return cmd.Process.Signal(syscall.SIGTERM)
		}
		cmd.WaitDelay = 5 * time.Second
		if err := cmd.Start(); err != nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(250 * time.Millisecond):
				continue
			}
		}
		_ = cmd.Wait()
		select {
		case <-ctx.Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func siblingBinary(name string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	candidate := filepath.Join(filepath.Dir(exe), name)
	info, err := os.Stat(candidate)
	if err != nil || info.IsDir() {
		return "", errors.New("host: sibling binary is unavailable")
	}
	return candidate, nil
}

// ServiceIdentity reports the registry metadata used by startup checks.
func ServiceIdentity() int { return ownership.ServiceUID }
