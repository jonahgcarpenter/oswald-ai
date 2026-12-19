package restart

import (
	"bytes"
	"errors"
	"strings"
	"syscall"
	"testing"
)

func stubResolve(pid int, err error) func() (int, error) {
	return func() (int, error) {
		return pid, err
	}
}

func TestRestartServerNotFound(t *testing.T) {
	old := resolveServerPID
	defer func() { resolveServerPID = old }()
	resolveServerPID = stubResolve(0, errors.New("server not found in local PID namespace"))
	var stdout, stderr bytes.Buffer
	if code := Run(t.Context(), t.TempDir(), nil, &stdout, &stderr); code != 1 {
		t.Fatalf("missing server = %d, want 1", code)
	}
	if out := stderr.String(); !strings.Contains(out, "oswald: server is not running") {
		t.Fatalf("stderr = %q, want not-running", out)
	}
}

func TestRestartSignalsServer(t *testing.T) {
	oldResolve := resolveServerPID
	defer func() { resolveServerPID = oldResolve }()
	resolveServerPID = stubResolve(4321, nil)
	old := killFunc
	defer func() { killFunc = old }()
	var gotPID int
	var gotSig syscall.Signal
	killFunc = func(pid int, sig syscall.Signal) error {
		gotPID, gotSig = pid, sig
		return nil
	}
	var stdout, stderr bytes.Buffer
	if code := Run(t.Context(), t.TempDir(), nil, &stdout, &stderr); code != 0 {
		t.Fatalf("restart = %d, want 0: %s", code, stderr.String())
	}
	if gotPID != 4321 || gotSig != syscall.SIGTERM {
		t.Fatalf("signal = pid %d sig %v, want pid 4321 SIGTERM", gotPID, gotSig)
	}
	if out := stdout.String(); !strings.Contains(out, "after all responses have been sent") {
		t.Fatalf("restart output = %q, want the drain message", out)
	}
}

func TestRestartForceSendsSIGKILL(t *testing.T) {
	oldResolve := resolveServerPID
	defer func() { resolveServerPID = oldResolve }()
	resolveServerPID = stubResolve(99, nil)
	old := killFunc
	defer func() { killFunc = old }()
	var gotSig syscall.Signal
	killFunc = func(pid int, sig syscall.Signal) error {
		gotSig = sig
		return nil
	}
	var stdout, stderr bytes.Buffer
	if code := Run(t.Context(), t.TempDir(), []string{"--force"}, &stdout, &stderr); code != 0 {
		t.Fatalf("force restart = %d, want 0", code)
	}
	if gotSig != syscall.SIGKILL {
		t.Fatalf("signal = %v, want SIGKILL", gotSig)
	}
}

func TestRestartKillFailureReportsNotRunning(t *testing.T) {
	oldResolve := resolveServerPID
	defer func() { resolveServerPID = oldResolve }()
	resolveServerPID = stubResolve(4321, nil)
	old := killFunc
	defer func() { killFunc = old }()
	killFunc = func(pid int, sig syscall.Signal) error {
		return errors.New("no such process")
	}
	var stdout, stderr bytes.Buffer
	if code := Run(t.Context(), t.TempDir(), nil, &stdout, &stderr); code != 1 {
		t.Fatalf("dead server = %d, want 1", code)
	}
	if out := stderr.String(); !strings.Contains(out, "oswald: server is not running") {
		t.Fatalf("stderr = %q, want not-running", out)
	}
}

func TestRestartBadFlag(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := Run(t.Context(), t.TempDir(), []string{"--delay", "abc"}, &stdout, &stderr); code != 2 {
		t.Fatalf("bad delay = %d, want 2", code)
	}
}

func TestHelpPages(t *testing.T) {
	root := t.TempDir()
	for _, args := range [][]string{{"help"}, {"-h"}, {"--help"}} {
		var stdout, stderr bytes.Buffer
		if code := Run(t.Context(), root, args, &stdout, &stderr); code != 0 {
			t.Fatalf("restart %v = %d, want exit 0", args, code)
		} else if out := stdout.String(); out == "" || !strings.Contains(out, "usage: oswald restart") {
			t.Fatalf("restart %v missing usage: %q", args, out)
		}
	}
}

func TestLocateServerPIDOrder(t *testing.T) {
	self := 100
	t.Run("ancestor wins", func(t *testing.T) {
		calledRoot, calledChild := false, false
		pid, err := locateServerPID(self,
			func(id int) (int, bool) {
				if id != self {
					t.Fatalf("ancestor self = %d, want %d", id, self)
				}
				return 222, true
			},
			func() (int, bool) { calledRoot = true; return 1, true },
			func(int) (int, bool) { calledChild = true; return 4321, true },
		)
		if err != nil || pid != 222 {
			t.Fatalf("locate = %d %v, want 222", pid, err)
		}
		if calledRoot || calledChild {
			t.Fatalf("fallbacks called: root=%v child=%v", calledRoot, calledChild)
		}
	})
	t.Run("PID 1 server", func(t *testing.T) {
		calledChild := false
		pid, err := locateServerPID(self,
			func(int) (int, bool) { return 0, false },
			func() (int, bool) { return 1, true },
			func(int) (int, bool) { calledChild = true; return 4321, true },
		)
		if err != nil || pid != 1 {
			t.Fatalf("locate = %d %v, want 1", pid, err)
		}
		if calledChild {
			t.Fatal("child fallback called after PID 1 server match")
		}
	})
	t.Run("server child of PID 1", func(t *testing.T) {
		childParent := -1
		pid, err := locateServerPID(self,
			func(int) (int, bool) { return 0, false },
			func() (int, bool) { return 0, false },
			func(parent int) (int, bool) { childParent = parent; return 4321, true },
		)
		if err != nil || pid != 4321 {
			t.Fatalf("locate = %d %v, want 4321", pid, err)
		}
		if childParent != 1 {
			t.Fatalf("child parent = %d, want 1", childParent)
		}
	})
	t.Run("not running", func(t *testing.T) {
		pid, err := locateServerPID(self,
			func(int) (int, bool) { return 0, false },
			func() (int, bool) { return 0, false },
			func(int) (int, bool) { return 0, false },
		)
		if pid != 0 || !errors.Is(err, errNoServer) {
			t.Fatalf("locate = %d %v, want errNoServer", pid, err)
		}
	})
}

func TestMatchChildServerSelectsDirectServerChild(t *testing.T) {
	parents := map[int]int{200: 1, 201: 200, 202: 1, 300: 1}
	servers := map[int]bool{200: false, 201: true, 202: true, 300: true}
	pid, ok := matchChildServer(1, []int{300, 200, 201, 202}, func(id int) int { return parents[id] }, func(id int) bool { return servers[id] })
	if !ok || pid != 202 {
		t.Fatalf("child server = %d %v, want 202", pid, ok)
	}
	if pid, ok := matchChildServer(1, []int{200, 201}, func(id int) int { return parents[id] }, func(id int) bool { return servers[id] }); ok || pid != 0 {
		t.Fatalf("unexpected direct server child = %d %v", pid, ok)
	}
	if pid, ok := matchChildServer(1, []int{1, 0, -1}, func(int) int { return 1 }, func(int) bool { return true }); ok || pid != 0 {
		t.Fatalf("parent/self should not match = %d %v", pid, ok)
	}
}
