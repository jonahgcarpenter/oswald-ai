package browser

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/providers/browser/launcher"
)

func TestBackendLaunchHelperProcess(t *testing.T) {
	mode, rest, ok := backendHelperInvocation(os.Args)
	if !ok {
		t.Skip("backend launch helper child only")
	}
	pidFile, found := strings.CutPrefix(mode, "bad-ws:")
	if !found || pidFile == "" {
		os.Exit(2)
	}
	if err := os.WriteFile(pidFile, []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
		os.Exit(5)
	}
	port := 0
	for _, arg := range rest {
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

func backendHelperInvocation(args []string) (string, []string, bool) {
	for i, arg := range args {
		if arg != "--" || i+1 >= len(args) {
			continue
		}
		mode := args[i+1]
		if strings.HasPrefix(mode, "bad-ws:") {
			return mode, args[i+2:], true
		}
	}
	return "", nil, false
}

func backendHelperScript(t *testing.T, mode string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "chromium-helper")
	script := "#!/bin/sh\nexec " + shellQuoteForTest(os.Args[0]) +
		" -test.run='^TestBackendLaunchHelperProcess$' -- " + shellQuoteForTest(mode) + " \"$@\"\n"
	if err := os.WriteFile(path, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	return path
}

func shellQuoteForTest(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func backendProcessRunning(pid int) bool {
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

func waitBackendProcessGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if !backendProcessRunning(pid) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("helper process %d still running", pid)
}

func assertBackendProfileLockFree(t *testing.T, root string) {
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

func TestDefaultDialOpenPageFailurePreservesPersistentProfileAndReleasesLock(t *testing.T) {
	root := t.TempDir()
	pidFile := filepath.Join(t.TempDir(), "helper.pid")
	script := backendHelperScript(t, "bad-ws:"+pidFile)
	profileDir := launcher.PersistentProfileDir(root)
	marker := filepath.Join(profileDir, "Default", "Cookies")
	if err := os.MkdirAll(filepath.Dir(marker), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte("synthetic-cookie"), 0600); err != nil {
		t.Fatal(err)
	}
	backend := NewLocalBackend(Options{LaunchCommand: script}.Effective(), root)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := backend.Navigate(ctx, "alice", "https://example.com"); err == nil {
		t.Fatal("page open failure unexpectedly succeeded")
	}
	rawPID, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(rawPID)))
	if err != nil || pid <= 0 {
		t.Fatalf("helper pid = %q %v", rawPID, err)
	}
	waitBackendProcessGone(t, pid)
	if data, err := os.ReadFile(marker); err != nil || string(data) != "synthetic-cookie" {
		t.Fatalf("persistent cookies = %q %v", data, err)
	}
	if info, err := os.Stat(profileDir); err != nil || !info.IsDir() {
		t.Fatalf("persistent profile missing: %+v %v", info, err)
	}
	assertBackendProfileLockFree(t, root)
	if status := backend.SessionStatus("alice"); status.Running {
		t.Fatalf("failed session still reported running: %+v", status)
	}
}

func TestDefaultDialOpenPageFailureRemovesEphemeralProfile(t *testing.T) {
	root := t.TempDir()
	pidFile := filepath.Join(t.TempDir(), "helper.pid")
	script := backendHelperScript(t, "bad-ws:"+pidFile)
	backend := NewLocalBackend(Options{LaunchCommand: script, Ephemeral: true}.Effective(), root)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := backend.Navigate(ctx, "alice", "https://example.com"); err == nil {
		t.Fatal("page open failure unexpectedly succeeded")
	}
	rawPID, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(rawPID)))
	if err != nil || pid <= 0 {
		t.Fatalf("helper pid = %q %v", rawPID, err)
	}
	waitBackendProcessGone(t, pid)
	entries, err := os.ReadDir(launcher.SessionBaseDir(root))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("ephemeral profile survived failed page open: %v", entries)
	}
}
