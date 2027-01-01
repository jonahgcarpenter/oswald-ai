package launcher

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

const (
	startupStderrLimit      = 4096
	startupStderrDrain      = 150 * time.Millisecond
	startupDiagnosticRunes  = 400
	defaultProcessTermGrace = 2 * time.Second
)

// processTermGrace bounds the SIGTERM grace before ReleaseProcess escalates to
// SIGKILL. Tests may shorten it to exercise escalation quickly.
var processTermGrace = defaultProcessTermGrace

// processExit watches one child and closes done exactly once after Wait
// reaps it.
type processExit struct {
	done chan struct{}
}

func watchProcess(cmd *exec.Cmd) *processExit {
	exit := &processExit{done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(exit.done)
	}()
	return exit
}

func (p *processExit) hasExited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

// startBrowserProcess starts cmd in its own process group with a bounded
// stderr capture pipe. The pipe is drained continuously so a verbose browser
// can never block on stderr; only a bounded tail is retained for startup
// diagnostics. Wait runs in a watcher goroutine so early exits are observed.
func startBrowserProcess(cmd *exec.Cmd) (*processExit, *stderrCapture, error) {
	read, write, err := os.Pipe()
	if err != nil {
		return nil, nil, fmt.Errorf("start browser: %w", err)
	}
	cmd.Stderr = write
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	if err := cmd.Start(); err != nil {
		_ = write.Close()
		_ = read.Close()
		return nil, nil, fmt.Errorf("start browser: %w", err)
	}
	_ = write.Close()
	capture := newStderrCapture(read)
	return watchProcess(cmd), capture, nil
}

func signalProcessGroup(pgid int, sig syscall.Signal) {
	if pgid > 0 {
		_ = syscall.Kill(-pgid, sig)
	}
}

// terminateGroup stops the direct child and every process in its group. A
// live child gets SIGTERM first so Chromium can close cleanly; after the grace
// period (or immediately for an already-dead child) the group is SIGKILLed so
// descendants cannot survive. The direct child is always reaped through its
// watcher.
func terminateGroup(pgid int, exit *processExit) {
	if pgid <= 0 {
		if exit != nil {
			<-exit.done
		}
		return
	}
	if exit != nil && !exit.hasExited() {
		signalProcessGroup(pgid, syscall.SIGTERM)
		select {
		case <-exit.done:
		case <-time.After(processTermGrace):
			signalProcessGroup(pgid, syscall.SIGKILL)
			<-exit.done
		}
	}
	// The direct child may have exited while descendants in the group are
	// still alive (for example an early crash leaving helpers behind).
	signalProcessGroup(pgid, syscall.SIGKILL)
}

func killProcessGroupNow(pgid int, exit *processExit) {
	signalProcessGroup(pgid, syscall.SIGKILL)
	if exit != nil {
		<-exit.done
	}
}

// stderrCapture drains a pipe into a bounded rolling tail. It never exposes
// raw bytes: callers get a sanitized diagnostic string only.
type stderrCapture struct {
	read      *os.File
	done      chan struct{}
	closeOnce sync.Once
	mu        sync.Mutex
	buf       []byte
}

func newStderrCapture(read *os.File) *stderrCapture {
	capture := &stderrCapture{read: read, done: make(chan struct{})}
	go capture.run()
	return capture
}

func (c *stderrCapture) run() {
	defer close(c.done)
	chunk := make([]byte, 1024)
	for {
		n, err := c.read.Read(chunk)
		if n > 0 {
			c.append(chunk[:n])
		}
		if err != nil {
			return
		}
	}
}

func (c *stderrCapture) append(chunk []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(chunk) >= startupStderrLimit {
		c.buf = append(c.buf[:0], chunk[len(chunk)-startupStderrLimit:]...)
		return
	}
	if over := len(c.buf) + len(chunk) - startupStderrLimit; over > 0 {
		copy(c.buf, c.buf[over:])
		c.buf = c.buf[:len(c.buf)-over]
	}
	c.buf = append(c.buf, chunk...)
}

func (c *stderrCapture) close() {
	c.closeOnce.Do(func() { _ = c.read.Close() })
	<-c.done
}

// finish waits briefly for the pipe to drain after the child/group is gone,
// then closes the read end so the reader goroutine cannot leak.
func (c *stderrCapture) finish() {
	select {
	case <-c.done:
	case <-time.After(startupStderrDrain):
	}
	c.close()
}

func (c *stderrCapture) sanitized() string {
	c.mu.Lock()
	raw := append([]byte(nil), c.buf...)
	c.mu.Unlock()
	return sanitizeDiagnostic(raw)
}

// sanitizeDiagnostic strips ANSI/control sequences, collapses whitespace,
// redacts common secret patterns, and bounds the result for error text. It is
// never logged as a structured field.
func sanitizeDiagnostic(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	text := strings.ToValidUTF8(string(raw), "")
	var clean strings.Builder
	const (
		escNone = iota
		escStart
		escCSI
		escOSC
		escOSCEscape
	)
	state := escNone
	for _, r := range text {
		switch state {
		case escNone:
			switch {
			case r == 0x1b:
				state = escStart
			case r == '\n' || r == '\r' || r == '\t':
				clean.WriteByte(' ')
			case r < 0x20 || r == 0x7f:
				// Drop other control characters.
			default:
				clean.WriteRune(r)
			}
		case escStart:
			switch r {
			case '[':
				state = escCSI
			case ']':
				state = escOSC
			default:
				state = escNone
			}
		case escCSI:
			if r >= 0x40 && r <= 0x7e {
				state = escNone
			}
		case escOSC:
			switch r {
			case 0x07:
				state = escNone
			case 0x1b:
				state = escOSCEscape
			}
		case escOSCEscape:
			if r == '\\' {
				state = escNone
			} else {
				state = escOSC
			}
		}
	}
	text = strings.Join(strings.Fields(clean.String()), " ")
	if text == "" {
		return ""
	}
	text = config.SafeText(text)
	runes := []rune(text)
	if len(runes) > startupDiagnosticRunes {
		text = string(runes[:startupDiagnosticRunes]) + "..."
	}
	return text
}

// clearStaleSingletons removes Chromium's transient singleton link files left
// by a previous container or crash. The caller must already hold the profile
// lock. If SingletonLock names a live process on this host, the profile is
// still owned elsewhere and the launch fails closed without touching anything.
// Cookies and all other user-data files are never removed here.
func clearStaleSingletons(dir string) error {
	if target, err := os.Readlink(filepath.Join(dir, "SingletonLock")); err == nil {
		if host, pid, ok := parseSingletonTarget(target); ok {
			if current, hostErr := os.Hostname(); hostErr == nil && host == current && processAlive(pid) {
				return errLaunchLocked
			}
		}
	}
	for _, name := range []string{"SingletonLock", "SingletonSocket", "SingletonCookie"} {
		path := filepath.Join(dir, name)
		info, err := os.Lstat(path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return fmt.Errorf("inspect browser singleton state: %w", err)
		}
		if info.IsDir() {
			return fmt.Errorf("browser singleton state is a directory")
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("clear stale browser singleton state: %w", err)
		}
	}
	return nil
}

func parseSingletonTarget(target string) (host string, pid int, ok bool) {
	target = strings.TrimSpace(target)
	index := strings.LastIndexByte(target, '-')
	if index <= 0 || index >= len(target)-1 {
		return "", 0, false
	}
	pid, err := strconv.Atoi(target[index+1:])
	if err != nil || pid <= 0 {
		return "", 0, false
	}
	return target[:index], pid, true
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
