package launcher

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/layout"
	"github.com/jonahgcarpenter/oswald-ai/internal/workspace/ownership"
)

// LaunchedBrowser owns a Chromium child process, its process group, and its
// DevTools endpoint. ReleaseProcess is idempotent and reaps the child through
// the launch watcher; callers never call Process.Wait directly.
type LaunchedBrowser struct {
	Cmd        *exec.Cmd
	Dir        string
	URL        string
	Persistent bool
	lockFile   *os.File
	linkPath   string

	pgid        int
	exit        *processExit
	capture     *stderrCapture
	releaseOnce sync.Once
}

// sandboxBypassArgs are required when Chromium's own sandbox cannot work:
// root, containers, or hosts denying unprivileged user namespaces.
var sandboxBypassArgs = []string{"--no-sandbox", "--disable-dev-shm-usage"}

// NeedsSandboxBypass reports whether Chromium needs its sandbox disabled to
// start reliably. It performs no network I/O.
func NeedsSandboxBypass() bool {
	if os.Geteuid() == 0 {
		return true
	}
	for _, marker := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(marker); err == nil {
			return true
		}
	}
	if data, err := os.ReadFile("/proc/sys/kernel/apparmor_restrict_unprivileged_userns"); err == nil {
		return strings.TrimSpace(string(data)) == "1"
	}
	return false
}

// withSandboxBypass appends the bypass flags unless the operator already set
// --no-sandbox explicitly. Operator flags are never overridden.
func withSandboxBypass(extra []string) []string {
	for _, arg := range extra {
		if arg == "--no-sandbox" {
			return extra
		}
	}
	if !NeedsSandboxBypass() {
		return extra
	}
	return append(append([]string{}, extra...), sandboxBypassArgs...)
}

// findChromium resolves the browser binary: explicit launch command first,
// then PATH lookup. Missing installs surface install guidance, never a
// retry-download loop.
func FindChromium(launchCommand string) (string, []string, error) {
	if strings.TrimSpace(launchCommand) != "" {
		fields := strings.Fields(launchCommand)
		if len(fields) == 0 {
			return "", nil, errLaunchCmd
		}
		if _, err := exec.LookPath(fields[0]); err != nil {
			if _, statErr := os.Stat(fields[0]); statErr != nil {
				return "", nil, fmt.Errorf("browser unavailable: launch command %q not found: %w", fields[0], errCmdNotFound)
			}
		}
		return fields[0], fields[1:], nil
	}
	for _, candidate := range []string{"chromium", "chromium-browser", "google-chrome", "google-chrome-stable"} {
		if path, err := exec.LookPath(candidate); err == nil {
			return path, nil, nil
		}
	}
	return "", nil, errNoChromium
}

// LaunchChromium starts headless Chromium with a private user-data dir and a
// scrubbed environment, then waits for the DevTools endpoint.
func LaunchChromium(ctx context.Context, binary string, extraArgs []string, profileRoot string) (*LaunchedBrowser, error) {
	dir, err := sessionDir(profileRoot)
	if err != nil {
		return nil, err
	}
	launched, err := launchAt(ctx, binary, extraArgs, dir, profileRoot, false)
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	return launched, nil
}

// PersistentProfileDir returns the single persistent Chromium profile slot
// for one Oswald profile. The browser backend owns this directory; agent
// file tools are denied access through workspace policy.
func PersistentProfileDir(profileRoot string) string {
	return filepath.Join(profileRoot, "browser", "user-data")
}

// LaunchPersistent starts Chromium against the profile's persistent slot
// while holding an exclusive lock. Closing the process never deletes the
// profile directory.
func LaunchPersistent(ctx context.Context, binary string, extraArgs []string, profileRoot string) (*LaunchedBrowser, error) {
	if strings.TrimSpace(profileRoot) == "" {
		return nil, errNoProfileRoot
	}
	base := filepath.Join(profileRoot, "browser")
	if err := os.MkdirAll(base, 0700); err != nil {
		return nil, fmt.Errorf("create browser state: %w", err)
	}
	_ = os.Chmod(base, 0700)
	if err := ownership.FixPathChainForAbsolute(base); err != nil {
		return nil, fmt.Errorf("create browser state: %w", err)
	}
	lockPath := filepath.Join(base, "profile.lock")
	lock, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("open browser profile lock: %w", err)
	}
	if err := ownership.FixPathForAbsolute(lockPath); err != nil {
		lock.Close()
		return nil, fmt.Errorf("open browser profile lock: %w", err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, fmt.Errorf("browser profile is already in use: %w", errLaunchLocked)
	}
	dir := PersistentProfileDir(profileRoot)
	if err := os.MkdirAll(dir, 0700); err != nil {
		lock.Close()
		return nil, fmt.Errorf("create browser profile: %w", err)
	}
	_ = os.Chmod(dir, 0700)
	if err := ownership.FixPathChainForAbsolute(dir); err != nil {
		lock.Close()
		return nil, fmt.Errorf("create browser profile: %w", err)
	}
	// We hold the exclusive profile lock, so singleton links pointing at a
	// missing host/socket from a previous container or crash are stale.
	if err := clearStaleSingletons(dir); err != nil {
		lock.Close()
		return nil, err
	}
	launched, err := launchAt(ctx, binary, extraArgs, dir, profileRoot, true)
	if err != nil {
		lock.Close()
		return nil, err
	}
	launched.lockFile = lock
	return launched, nil
}

// ReleaseProcess stops the Chromium process group, reaps the direct child,
// closes diagnostics, and releases any profile lock. It is idempotent.
// Ephemeral profile directories are removed when removeDir is true; persistent
// directories are always retained.
func ReleaseProcess(launched *LaunchedBrowser, removeDir bool) {
	if launched == nil {
		return
	}
	launched.releaseOnce.Do(func() {
		if launched.Cmd != nil && launched.Cmd.Process != nil {
			if launched.pgid > 0 {
				terminateGroup(launched.pgid, launched.exit)
				if launched.exit != nil {
					<-launched.exit.done
				}
			} else {
				_ = launched.Cmd.Process.Kill()
				if launched.exit != nil {
					<-launched.exit.done
				} else {
					_, _ = launched.Cmd.Process.Wait()
				}
			}
		}
		if launched.capture != nil {
			launched.capture.close()
		}
		if launched.lockFile != nil {
			_ = syscall.Flock(int(launched.lockFile.Fd()), syscall.LOCK_UN)
			_ = launched.lockFile.Close()
			launched.lockFile = nil
		}
		if removeDir && !launched.Persistent && launched.Dir != "" {
			_ = os.RemoveAll(launched.Dir)
		}
		if launched.linkPath != "" {
			_ = os.Remove(launched.linkPath)
			launched.linkPath = ""
		}
	})
}

// PrepareReplacement stages a fresh persistent profile and swaps it into the
// active slot. It returns the previous directory path so the caller can
// restore it if Chromium fails to start. The caller must close any live
// browser before calling this.
func PrepareReplacement(profileRoot string) (previous string, err error) {
	if strings.TrimSpace(profileRoot) == "" {
		return "", errNoProfileRoot
	}
	base := filepath.Join(profileRoot, "browser")
	if err := os.MkdirAll(base, 0700); err != nil {
		return "", fmt.Errorf("create browser state: %w", err)
	}
	if err := ownership.FixPathChainForAbsolute(base); err != nil {
		return "", fmt.Errorf("create browser state: %w", err)
	}
	dir, err := sessionDir(profileRoot)
	if err != nil {
		return "", err
	}
	staged := filepath.Join(base, "staging-"+filepath.Base(dir))
	if err := os.Rename(dir, staged); err != nil {
		_ = os.RemoveAll(dir)
		return "", fmt.Errorf("stage browser profile: %w", err)
	}
	if err := ownership.FixPathTreeForAbsolute(staged); err != nil {
		_ = os.RemoveAll(staged)
		return "", fmt.Errorf("stage browser profile: %w", err)
	}
	active := PersistentProfileDir(profileRoot)
	if _, statErr := os.Stat(active); statErr == nil {
		previous = filepath.Join(base, "previous-"+filepath.Base(dir))
		if err := os.Rename(active, previous); err != nil {
			_ = os.RemoveAll(staged)
			return "", fmt.Errorf("backup browser profile: %w", err)
		}
	}
	if err := os.Rename(staged, active); err != nil {
		if previous != "" {
			_ = os.Rename(previous, active)
		}
		_ = os.RemoveAll(staged)
		return "", fmt.Errorf("activate browser profile: %w", err)
	}
	return previous, nil
}

// RestoreReplacement rolls back a failed profile replacement.
func RestoreReplacement(profileRoot, previous string) {
	active := PersistentProfileDir(profileRoot)
	_ = os.RemoveAll(active)
	if previous != "" {
		_ = os.Rename(previous, active)
	}
}

// browserProfilePath returns the path passed to Chromium. Chromium places a
// process-singleton Unix socket below the user-data directory; long active-
// layout profile paths can exceed sun_path, so a short symlink is used when
// needed. The target directory is unchanged and the link is removed on exit.
func browserProfilePath(dir string) (string, string, error) {
	const singletonSuffix = "/org.chromium.Chromium.XXXXXX/SingletonSocket"
	if len(filepath.Join(dir, singletonSuffix)) <= 100 {
		return dir, "", nil
	}
	for range 8 {
		var raw [8]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return "", "", fmt.Errorf("allocate browser profile link: %w", err)
		}
		link := filepath.Join(os.TempDir(), "oswald-b-"+hex.EncodeToString(raw[:]))
		err := os.Symlink(dir, link)
		if err == nil {
			return link, link, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", "", fmt.Errorf("allocate browser profile link: %w", err)
		}
	}
	return "", "", errProfileCollide
}

func launchAt(ctx context.Context, binary string, extraArgs []string, dir, profileRoot string, persistent bool) (*LaunchedBrowser, error) {
	port, err := freePort()
	if err != nil {
		return nil, err
	}
	profilePath, linkPath, err := browserProfilePath(dir)
	if err != nil {
		return nil, err
	}
	cleanupLink := func() {
		if linkPath != "" {
			_ = os.Remove(linkPath)
		}
	}
	args := []string{
		"--headless=new",
		"--disable-gpu",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-dev-shm-usage",
		"--window-size=1366,768",
		// Bound on-machine disk use; the profile dir is still bounded by
		// operator reset rather than by assuming a total quota.
		"--disk-cache-size=67108864",
		fmt.Sprintf("--remote-debugging-port=%d", port),
		fmt.Sprintf("--user-data-dir=%s", profilePath),
		"about:blank",
	}
	args = append(args, withSandboxBypass(extraArgs)...)
	cmd := exec.Command(binary, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{}
	role := ownership.RoleProfile
	if persistent {
		role = ownership.RoleBrowser
	}
	if err := ownership.SetProcessCredentialRole(profileRoot, role, cmd.SysProcAttr); err != nil {
		cleanupLink()
		return nil, err
	}
	cmd.Env = browserProcessEnv(profilePath)
	cmd.Stdout = nil
	exit, capture, err := startBrowserProcess(cmd)
	if err != nil {
		cleanupLink()
		return nil, err
	}
	pgid := cmd.Process.Pid
	endpoint := fmt.Sprintf("http://127.0.0.1:%d", port)
	if err := waitForEndpoint(ctx, endpoint, exit); err != nil {
		killProcessGroupNow(pgid, exit)
		capture.finish()
		cleanupLink()
		if errors.Is(err, errStartupExit) {
			if diagnostic := capture.sanitized(); diagnostic != "" {
				return nil, fmt.Errorf("%w: %s", errStartupExit, diagnostic)
			}
		}
		return nil, err
	}
	return &LaunchedBrowser{
		Cmd:        cmd,
		Dir:        dir,
		URL:        endpoint,
		Persistent: persistent,
		linkPath:   linkPath,
		pgid:       pgid,
		exit:       exit,
		capture:    capture,
	}, nil
}

func waitForEndpoint(ctx context.Context, endpoint string, exit *processExit) error {
	var exitDone <-chan struct{}
	if exit != nil {
		exitDone = exit.done
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if exitDone != nil {
			select {
			case <-exitDone:
				return errStartupExit
			default:
			}
		}
		reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		targets, err := ListTargets(reqCtx, endpoint)
		cancel()
		if err == nil && len(targets) > 0 {
			if exitDone != nil {
				select {
				case <-exitDone:
					return errStartupExit
				default:
				}
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-exitDone:
			return errStartupExit
		case <-time.After(250 * time.Millisecond):
		}
	}
	return fmt.Errorf("browser debugger did not respond at %s: %w", endpoint, errNoDebugger)
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("allocate browser port: %w", err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// SessionBaseDir owns per-session Chromium user-data dirs and snapshot
// spills below the profile cache, so the prune worker (not the profile
// root) owns their lifecycle.
func SessionBaseDir(profileRoot string) string {
	return filepath.Join(profileRoot, "cache", "browser")
}

// sessionDir provisions one owner-only session directory as
// cache/browser/profile-<id>.
func sessionDir(profileRoot string) (string, error) {
	base := SessionBaseDir(profileRoot)
	unixLayout := layout.ActiveForProfileRoot(profileRoot)
	dirMode := os.FileMode(0700)
	if unixLayout {
		dirMode = 0755
	}
	if err := os.MkdirAll(base, dirMode); err != nil {
		return "", fmt.Errorf("create browser profile base: %w", err)
	}
	if unixLayout {
		if err := ownership.FixPathChainForAbsolute(base); err != nil {
			return "", fmt.Errorf("create browser profile base: %w", err)
		}
	}
	for range 5 {
		var id [16]byte
		if _, err := rand.Read(id[:]); err != nil {
			return "", fmt.Errorf("create browser profile id: %w", err)
		}
		dir := filepath.Join(base, "profile-"+hex.EncodeToString(id[:]))
		if err := os.Mkdir(dir, dirMode); err == nil {
			if unixLayout {
				if err := ownership.FixPathForAbsolute(dir); err != nil {
					_ = os.RemoveAll(dir)
					return "", fmt.Errorf("create browser profile dir: %w", err)
				}
			}
			return dir, nil
		} else if !errors.Is(err, os.ErrExist) {
			return "", fmt.Errorf("create browser profile dir: %w", err)
		}
	}
	return "", errProfileCollide
}

// SweepStaleProfiles removes orphaned Chromium user-data dirs under
// cache/browser and stale reset staging/previous copies under browser/. Call at
// process start, when no live session can exist in this process. The active
// persistent user-data slot is never touched. Best-effort; missing roots are a
// no-op. It returns the number of removed directories.
func SweepStaleProfiles(profileRoot string) int {
	reaped := 0
	if strings.TrimSpace(profileRoot) != "" {
		base := SessionBaseDir(profileRoot)
		entries, err := os.ReadDir(base)
		if err == nil {
			for _, e := range entries {
				if !e.IsDir() || !strings.HasPrefix(e.Name(), "profile-") {
					continue
				}
				if err := os.RemoveAll(filepath.Join(base, e.Name())); err == nil {
					reaped++
				}
			}
		}
		browserBase := filepath.Join(profileRoot, "browser")
		entries, err = os.ReadDir(browserBase)
		if err == nil {
			for _, e := range entries {
				name := e.Name()
				if !e.IsDir() || (!strings.HasPrefix(name, "staging-") && !strings.HasPrefix(name, "previous-")) {
					continue
				}
				if err := os.RemoveAll(filepath.Join(browserBase, name)); err == nil {
					reaped++
				}
			}
		}
	}
	return reaped
}

// browserProcessEnv returns the browser environment with HOME and TMPDIR
// pointed at the process-writable browser user-data directory. The browser
// runs under its dedicated role UID (or the profile UID for ephemeral
// sessions), so it cannot rely on the service user's HOME.
func browserProcessEnv(dir string) []string {
	base := ScrubBrowserEnv()
	out := make([]string, 0, len(base)+2)
	for _, kv := range base {
		if strings.HasPrefix(kv, "HOME=") || strings.HasPrefix(kv, "TMPDIR=") {
			continue
		}
		out = append(out, kv)
	}
	out = append(out, "HOME="+dir, "TMPDIR="+dir)
	return out
}

// ScrubBrowserEnv keeps a minimal environment: sane PATH/HOME/TMPDIR plus
// loopback proxy bypass. Only browser backend configuration flows through
// options, never ambient secrets.
func ScrubBrowserEnv() []string {
	keep := map[string]bool{"PATH": true, "HOME": true, "TMPDIR": true, "LANG": true, "LC_ALL": true}
	out := make([]string, 0, len(keep)+2)
	for _, kv := range os.Environ() {
		if idx := strings.IndexByte(kv, '='); idx > 0 {
			if keep[kv[:idx]] {
				out = append(out, kv)
			}
		}
	}
	out = append(out, "NO_PROXY=localhost,127.0.0.1,::1")
	out = append(out, "no_proxy=localhost,127.0.0.1,::1")
	if !hasPath(out) {
		out = append(out, "PATH=/usr/bin:/bin:/usr/local/bin")
	}
	return out
}

func hasPath(env []string) bool {
	for _, kv := range env {
		if strings.HasPrefix(kv, "PATH=") {
			return true
		}
	}
	return false
}

// ListTargets returns page WebSocket debugger URLs for a DevTools endpoint.
func ListTargets(ctx context.Context, endpointURL string) ([]string, error) {
	base := endpointURL
	for len(base) > 0 && base[len(base)-1] == '/' {
		base = base[:len(base)-1]
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/json/list", nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("list browser targets: %w", err)
	}
	defer resp.Body.Close()
	var targets []struct {
		Type                 string `json:"type"`
		WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&targets); err != nil {
		return nil, fmt.Errorf("decode browser targets: %w", err)
	}
	out := make([]string, 0, len(targets))
	for _, t := range targets {
		if t.Type == "page" && t.WebSocketDebuggerURL != "" {
			out = append(out, t.WebSocketDebuggerURL)
		}
	}
	return out, nil
}
