package launcher

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

func TestWithSandboxBypass(t *testing.T) {
	// An explicit operator flag is never duplicated.
	explicit := withSandboxBypass([]string{"--headless=new", "--no-sandbox"})
	for _, arg := range explicit {
		if arg == "--disable-dev-shm-usage" {
			t.Fatal("operator --no-sandbox gained bypass flags")
		}
	}
	got := withSandboxBypass([]string{"--headless=new"})
	hasBypass := false
	for _, arg := range got {
		if arg == "--no-sandbox" {
			hasBypass = true
		}
	}
	if hasBypass != NeedsSandboxBypass() {
		t.Fatalf("bypass = %v, need = %v", hasBypass, NeedsSandboxBypass())
	}
	if !hasBypass {
		if len(got) != 1 || got[0] != "--headless=new" {
			t.Fatalf("flags mutated without bypass: %q", got)
		}
	} else if len(got) != 3 {
		t.Fatalf("bypass flags = %q", got)
	}
	// Caller slices are never mutated in place.
	extra := []string{"--headless=new"}
	_ = withSandboxBypass(extra)
	if len(extra) != 1 {
		t.Fatalf("input slice mutated: %q", extra)
	}
}

func TestSessionDirLivesUnderCache(t *testing.T) {
	root := t.TempDir()
	dir, err := sessionDir(root)
	if err != nil {
		t.Fatal(err)
	}
	wantBase := filepath.Join(root, "cache", "browser") + string(filepath.Separator)
	if !strings.HasPrefix(dir, wantBase) {
		t.Fatalf("session dir = %q, want under %q", dir, wantBase)
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		t.Fatalf("session dir = %+v %v", info, err)
	}
	again, err := sessionDir(root)
	if err != nil || again == dir {
		t.Fatalf("session ids collide: %q %q %v", dir, again, err)
	}
}

func TestSweepStaleProfiles(t *testing.T) {
	root := t.TempDir()
	stale, err := sessionDir(root)
	if err != nil {
		t.Fatal(err)
	}
	browserBase := filepath.Join(root, "browser")
	staging := filepath.Join(browserBase, "staging-profile-old")
	previous := filepath.Join(browserBase, "previous-profile-old")
	unrelated := filepath.Join(browserBase, "notes")
	for _, dir := range []string{staging, previous, unrelated} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	persistent := PersistentProfileDir(root)
	cookies := filepath.Join(persistent, "Default", "Cookies")
	if err := os.MkdirAll(filepath.Dir(cookies), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cookies, []byte("synthetic-cookie"), 0600); err != nil {
		t.Fatal(err)
	}
	// A fresh session dir proves the sweeper only runs at startup: a live
	// backend session must never be reaped by age here.
	if got := SweepStaleProfiles(root); got != 3 {
		t.Fatalf("reaped %d, want 3", got)
	}
	for _, dir := range []string{stale, staging, previous} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("stale dir %s survived", dir)
		}
	}
	for _, path := range []string{unrelated, cookies} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("sweep removed %s: %v", path, err)
		}
	}
	if got := SweepStaleProfiles(root); got != 0 {
		t.Fatalf("empty sweep reaped %d", got)
	}
	if got := SweepStaleProfiles(""); got != 0 {
		t.Fatalf("empty root sweep reaped %d", got)
	}
}

func TestPersistentProfilePathsAndReleaseKeepDirectory(t *testing.T) {
	root := t.TempDir()
	dir := PersistentProfileDir(root)
	if want := filepath.Join(root, "browser", "user-data"); dir != want {
		t.Fatalf("persistent dir = %q, want %q", dir, want)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "Cookies")
	if err := os.WriteFile(marker, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	ReleaseProcess(&LaunchedBrowser{Dir: dir, Persistent: true}, true)
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("persistent directory removed by ReleaseProcess")
	}
	ephemeral := filepath.Join(root, "cache", "browser", "profile-test")
	if err := os.MkdirAll(ephemeral, 0700); err != nil {
		t.Fatal(err)
	}
	ReleaseProcess(&LaunchedBrowser{Dir: ephemeral}, true)
	if _, err := os.Stat(ephemeral); !os.IsNotExist(err) {
		t.Fatal("ephemeral directory survived ReleaseProcess")
	}
}

func TestPrepareReplacementAndRestore(t *testing.T) {
	root := t.TempDir()
	active := PersistentProfileDir(root)
	if err := os.MkdirAll(active, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(active, "old"), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	prev, err := PrepareReplacement(root)
	if err != nil {
		t.Fatal(err)
	}
	if prev == "" {
		t.Fatal("expected previous profile path")
	}
	if _, err := os.Stat(filepath.Join(active, "old")); !os.IsNotExist(err) {
		t.Fatal("old profile content survived swap")
	}
	if info, err := os.Stat(active); err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		t.Fatalf("fresh profile = %+v %v", info, err)
	}
	RestoreReplacement(root, prev)
	if data, err := os.ReadFile(filepath.Join(active, "old")); err != nil || string(data) != "old" {
		t.Fatalf("restored profile = %q %v", data, err)
	}
}

func TestLauncherHelperProcess(t *testing.T) {
	mode, rest, ok := launcherHelperInvocation(os.Args)
	if !ok {
		t.Skip("launcher helper child only")
	}
	switch {
	case mode == "early-exit":
		fmt.Fprint(os.Stderr, strings.Repeat("x", 10000)+"\n\x1b[31mpassword=supersecret\x1b[0m\n"+strings.Repeat("y", 3900))
		os.Exit(7)
	case strings.HasPrefix(mode, "early-exit-child:"):
		spawnSleepChild(mode[len("early-exit-child:"):])
		fmt.Fprint(os.Stderr, "synthetic early exit")
		os.Exit(7)
	case mode == "serve-ignore-term":
		signal.Ignore(syscall.SIGTERM)
		serveLauncherHelper(rest)
	case strings.HasPrefix(mode, "serve-child:"):
		spawnSleepChild(mode[len("serve-child:"):])
		serveLauncherHelper(rest)
	default:
		os.Exit(2)
	}
}

func launcherHelperInvocation(args []string) (string, []string, bool) {
	for i, arg := range args {
		if arg != "--" || i+1 >= len(args) {
			continue
		}
		mode := args[i+1]
		switch {
		case mode == "early-exit", mode == "serve-ignore-term",
			strings.HasPrefix(mode, "early-exit-child:"),
			strings.HasPrefix(mode, "serve-child:"):
			return mode, args[i+2:], true
		}
	}
	return "", nil, false
}

func spawnSleepChild(pidFile string) {
	cmd := exec.Command("/bin/sleep", "300")
	if err := cmd.Start(); err != nil {
		os.Exit(4)
	}
	if err := os.WriteFile(pidFile, []byte(strconv.Itoa(cmd.Process.Pid)), 0600); err != nil {
		os.Exit(5)
	}
}

func serveLauncherHelper(args []string) {
	port := 0
	for _, arg := range args {
		value, ok := strings.CutPrefix(arg, "--remote-debugging-port=")
		if !ok {
			continue
		}
		parsed, err := strconv.Atoi(value)
		if err != nil {
			os.Exit(2)
		}
		port = parsed
	}
	if port == 0 {
		os.Exit(2)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/json/list", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `[{"type":"page","webSocketDebuggerUrl":"ws://127.0.0.1:1/devtools/page/1"}]`)
	})
	server := &http.Server{Addr: "127.0.0.1:" + strconv.Itoa(port), Handler: mux}
	if err := server.ListenAndServe(); err != nil {
		os.Exit(3)
	}
}

func browserHelperScript(t *testing.T, mode string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "chromium-helper")
	script := "#!/bin/sh\nexec " + shellQuote(os.Args[0]) +
		" -test.run='^TestLauncherHelperProcess$' -- " + shellQuote(mode) + " \"$@\"\n"
	if err := os.WriteFile(path, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	return path
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func createSingletonLinks(t *testing.T, dir, lockTarget string) {
	t.Helper()
	if err := os.Symlink(lockTarget, filepath.Join(dir, "SingletonLock")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/tmp/.org.chromium.Chromium.test/SingletonSocket", filepath.Join(dir, "SingletonSocket")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("synthetic-cookie-token", filepath.Join(dir, "SingletonCookie")); err != nil {
		t.Fatal(err)
	}
}

func assertSingletonLinksAbsent(t *testing.T, dir string) {
	t.Helper()
	for _, name := range []string{"SingletonLock", "SingletonSocket", "SingletonCookie"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("%s survived stale cleanup: %v", name, err)
		}
	}
}

func assertProfileLockFree(t *testing.T, root string) {
	t.Helper()
	file, err := os.OpenFile(filepath.Join(root, "browser", "profile.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatalf("profile lock still held: %v", err)
	}
	_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
}

func unusedPID(t *testing.T) int {
	t.Helper()
	for pid := 100000; pid < 100500; pid++ {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return pid
		}
	}
	t.Fatal("could not find an unused pid")
	return 0
}

func processRunningForTest(pid int) bool {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	text := string(raw)
	index := strings.LastIndexByte(text, ')')
	if index < 0 {
		return false
	}
	fields := strings.Fields(text[index+1:])
	return len(fields) > 0 && fields[0] != "Z"
}

func waitProcessGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if !processRunningForTest(pid) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("process %d still running", pid)
}

func TestParseSingletonTarget(t *testing.T) {
	host, pid, ok := parseSingletonTarget("my-host-12345")
	if !ok || host != "my-host" || pid != 12345 {
		t.Fatalf("parse = %q %d %v", host, pid, ok)
	}
	for _, bad := range []string{"", "nohyphen", "-123", "host-", "host-abc", "host-0"} {
		if _, _, ok := parseSingletonTarget(bad); ok {
			t.Fatalf("parse %q accepted", bad)
		}
	}
}

func TestClearStaleSingletonsPreservesUserData(t *testing.T) {
	dir := t.TempDir()
	cookies := filepath.Join(dir, "Default", "Cookies")
	if err := os.MkdirAll(filepath.Dir(cookies), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cookies, []byte("synthetic-cookie"), 0600); err != nil {
		t.Fatal(err)
	}
	createSingletonLinks(t, dir, "previous-container.invalid-4242")
	if err := clearStaleSingletons(dir); err != nil {
		t.Fatal(err)
	}
	assertSingletonLinksAbsent(t, dir)
	if data, err := os.ReadFile(cookies); err != nil || string(data) != "synthetic-cookie" {
		t.Fatalf("cookies = %q %v", data, err)
	}

	// A dead PID on this host is stale too.
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	createSingletonLinks(t, dir, host+"-"+strconv.Itoa(unusedPID(t)))
	if err := clearStaleSingletons(dir); err != nil {
		t.Fatal(err)
	}
	assertSingletonLinksAbsent(t, dir)

	// A live process on this host owns the singleton; fail closed.
	createSingletonLinks(t, dir, host+"-"+strconv.Itoa(os.Getpid()))
	if err := clearStaleSingletons(dir); !errors.Is(err, errLaunchLocked) {
		t.Fatalf("live singleton error = %v", err)
	}
	for _, name := range []string{"SingletonLock", "SingletonSocket", "SingletonCookie"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("%s removed despite live owner: %v", name, err)
		}
	}
	if data, err := os.ReadFile(cookies); err != nil || string(data) != "synthetic-cookie" {
		t.Fatalf("cookies changed: %q %v", data, err)
	}
}

func TestLaunchPersistentClearsStaleSingletonsAndKeepsProfileOnFailure(t *testing.T) {
	root := t.TempDir()
	dir := PersistentProfileDir(root)
	cookies := filepath.Join(dir, "Default", "Cookies")
	if err := os.MkdirAll(filepath.Dir(cookies), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cookies, []byte("synthetic-cookie"), 0600); err != nil {
		t.Fatal(err)
	}
	createSingletonLinks(t, dir, "previous-container.invalid-4242")
	script := browserHelperScript(t, "early-exit")
	started := time.Now()
	launched, err := LaunchPersistent(context.Background(), script, nil, root)
	if err == nil || launched != nil {
		t.Fatalf("launch = %+v %v, want startup failure", launched, err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("startup failure took %v, want immediate", elapsed)
	}
	if config.ErrorCode(err) != "provider_browser_startup" || !errors.Is(err, errStartupExit) {
		t.Fatalf("error = %v (code %q)", err, config.ErrorCode(err))
	}
	assertSingletonLinksAbsent(t, dir)
	if data, err := os.ReadFile(cookies); err != nil || string(data) != "synthetic-cookie" {
		t.Fatalf("persistent cookies = %q %v", data, err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("persistent profile removed: %v", err)
	}
	assertProfileLockFree(t, root)
}

func TestLaunchPersistentRefusesLiveSingletonWithoutTouchingFiles(t *testing.T) {
	root := t.TempDir()
	dir := PersistentProfileDir(root)
	cookies := filepath.Join(dir, "Default", "Cookies")
	if err := os.MkdirAll(filepath.Dir(cookies), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cookies, []byte("synthetic-cookie"), 0600); err != nil {
		t.Fatal(err)
	}
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	createSingletonLinks(t, dir, host+"-"+strconv.Itoa(os.Getpid()))
	script := browserHelperScript(t, "early-exit")
	launched, err := LaunchPersistent(context.Background(), script, nil, root)
	if err == nil || launched != nil {
		t.Fatalf("launch = %+v %v, want locked", launched, err)
	}
	if config.ErrorCode(err) != "provider_browser_locked" || !errors.Is(err, errLaunchLocked) {
		t.Fatalf("error = %v (code %q)", err, config.ErrorCode(err))
	}
	for _, name := range []string{"SingletonLock", "SingletonSocket", "SingletonCookie"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("%s removed despite live singleton: %v", name, err)
		}
	}
	if data, err := os.ReadFile(cookies); err != nil || string(data) != "synthetic-cookie" {
		t.Fatalf("cookies changed: %q %v", data, err)
	}
	assertProfileLockFree(t, root)
}

func TestLaunchEarlyExitReturnsTypedErrorWithBoundedSanitizedDiagnostics(t *testing.T) {
	root := t.TempDir()
	script := browserHelperScript(t, "early-exit")
	started := time.Now()
	launched, err := LaunchChromium(context.Background(), script, nil, root)
	if err == nil || launched != nil {
		t.Fatalf("launch = %+v %v, want early exit", launched, err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("early exit took %v, want immediate", elapsed)
	}
	if config.ErrorCode(err) != "provider_browser_startup" || !errors.Is(err, errStartupExit) {
		t.Fatalf("error = %v (code %q)", err, config.ErrorCode(err))
	}
	text := err.Error()
	if strings.Contains(text, "supersecret") || strings.Contains(text, "\x1b") || strings.ContainsAny(text, "\r\n") {
		t.Fatalf("diagnostic was not sanitized: %q", text)
	}
	if !strings.Contains(text, "password=[redacted]") {
		t.Fatalf("diagnostic missing sanitized stderr: %q", text)
	}
	limit := len([]rune(errStartupExit.Error())) + 2 + startupDiagnosticRunes + 3
	if len([]rune(text)) > limit {
		t.Fatalf("diagnostic length %d exceeds bound %d", len([]rune(text)), limit)
	}
	entries, err := os.ReadDir(SessionBaseDir(root))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("ephemeral profile dir survived failed launch: %v", entries)
	}
}

func TestLaunchPersistentReleaseKillsProcessGroupAndIsIdempotent(t *testing.T) {
	root := t.TempDir()
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	script := browserHelperScript(t, "serve-child:"+pidFile)
	launched, err := LaunchPersistent(context.Background(), script, nil, root)
	if err != nil {
		t.Fatal(err)
	}
	rawPID, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	childPID, err := strconv.Atoi(strings.TrimSpace(string(rawPID)))
	if err != nil || childPID <= 0 {
		t.Fatalf("child pid = %q %v", rawPID, err)
	}
	if !processRunningForTest(childPID) {
		t.Fatalf("helper child %d not running", childPID)
	}
	if _, err := LaunchPersistent(context.Background(), script, nil, root); config.ErrorCode(err) != "provider_browser_locked" {
		t.Fatalf("second launch while locked = %v (code %q)", err, config.ErrorCode(err))
	}
	ReleaseProcess(launched, true)
	ReleaseProcess(launched, true)
	waitProcessGone(t, childPID)
	waitProcessGone(t, launched.Cmd.Process.Pid)
	if _, err := os.Stat(PersistentProfileDir(root)); err != nil {
		t.Fatalf("persistent profile removed on release: %v", err)
	}
	assertProfileLockFree(t, root)
}

func TestLaunchFailureKillsDescendantProcessGroup(t *testing.T) {
	root := t.TempDir()
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	script := browserHelperScript(t, "early-exit-child:"+pidFile)
	if _, err := LaunchChromium(context.Background(), script, nil, root); err == nil {
		t.Fatal("early exit with descendant succeeded")
	}
	rawPID, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	childPID, err := strconv.Atoi(strings.TrimSpace(string(rawPID)))
	if err != nil || childPID <= 0 {
		t.Fatalf("child pid = %q %v", rawPID, err)
	}
	waitProcessGone(t, childPID)
}

func TestReleaseProcessEscalatesToSIGKILL(t *testing.T) {
	oldGrace := processTermGrace
	processTermGrace = 100 * time.Millisecond
	defer func() { processTermGrace = oldGrace }()
	root := t.TempDir()
	script := browserHelperScript(t, "serve-ignore-term")
	launched, err := LaunchPersistent(context.Background(), script, nil, root)
	if err != nil {
		t.Fatal(err)
	}
	pid := launched.Cmd.Process.Pid
	started := time.Now()
	ReleaseProcess(launched, true)
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("release took %v, want bounded escalation", elapsed)
	}
	waitProcessGone(t, pid)
	if _, err := os.Stat(PersistentProfileDir(root)); err != nil {
		t.Fatalf("persistent profile removed on release: %v", err)
	}
	assertProfileLockFree(t, root)
}

func TestLaunchPersistentCancellationReleasesLock(t *testing.T) {
	root := t.TempDir()
	script := browserHelperScript(t, "serve-ignore-term")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	launched, err := LaunchPersistent(ctx, script, nil, root)
	if err == nil || launched != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("launch = %+v %v, want context cancellation", launched, err)
	}
	if _, err := os.Stat(PersistentProfileDir(root)); err != nil {
		t.Fatalf("persistent profile removed on cancellation: %v", err)
	}
	assertProfileLockFree(t, root)
}
