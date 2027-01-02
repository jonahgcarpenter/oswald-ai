// Package cliipc mediates protected/system CLI operations from a profile shell
// to the root control process over per-profile Unix sockets. The profile UID is
// verified with SO_PEERCRED and the CLI is re-executed with the caller's
// OSWALD_HOME so existing profile-scope validation remains authoritative.
package cliipc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	maxRequestBytes  = 2 << 20
	maxResponseBytes = 4 << 20
	defaultTimeout   = 5 * time.Minute
)

// RunDir returns the global runtime socket directory.
func RunDir(globalRoot string) string { return filepath.Join(globalRoot, "run") }

// SocketPath returns the per-profile control socket.
func SocketPath(globalRoot, profile string) string {
	return filepath.Join(RunDir(globalRoot), profile+".sock")
}

// Entry describes one profile allowed to connect to its own socket.
type Entry struct {
	Profile     string
	ProfileRoot string
	UID         uint32
	GID         uint32
}

type request struct {
	Args  []string `json:"args"`
	Stdin string   `json:"stdin,omitempty"`
}

type response struct {
	ExitCode int    `json:"exit_code"`
	Stdout   string `json:"stdout,omitempty"`
	Stderr   string `json:"stderr,omitempty"`
}

// Server owns per-profile sockets for one running control process.
type Server struct {
	ctx         context.Context
	cancel      context.CancelFunc
	cliPath     string
	serviceCred *syscall.Credential
	mu          sync.Mutex
	listeners   []net.Listener
	wg          sync.WaitGroup
}

// Start opens per-profile sockets when running as root. Non-root callers get
// a no-op stop function so local tests and legacy installs are unaffected.
func Start(ctx context.Context, entries []Entry, cliPath string, serviceCred *syscall.Credential) (func(), error) {
	if os.Geteuid() != 0 {
		return func() {}, nil
	}
	if cliPath == "" {
		if exe, err := os.Executable(); err == nil {
			candidate := filepath.Join(filepath.Dir(exe), "oswald")
			if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
				cliPath = candidate
			}
		}
	}
	if cliPath == "" {
		if path, err := exec.LookPath("oswald"); err == nil {
			cliPath = path
		}
	}
	if cliPath == "" {
		return nil, fmt.Errorf("cliipc: oswald CLI binary is unavailable")
	}
	ctx, cancel := context.WithCancel(ctx)
	s := &Server{ctx: ctx, cancel: cancel, cliPath: cliPath, serviceCred: serviceCred}
	runDir := ""
	for _, entry := range entries {
		if entry.Profile == "" || entry.ProfileRoot == "" {
			continue
		}
		global, _, ok := splitProfileRoot(entry.ProfileRoot)
		if !ok {
			continue
		}
		runDir = RunDir(global)
		break
	}
	if runDir == "" {
		cancel()
		return func() {}, nil
	}
	if err := os.MkdirAll(runDir, 0755); err != nil {
		cancel()
		return nil, err
	}
	if err := os.Chmod(runDir, 0755); err != nil {
		cancel()
		return nil, err
	}
	if err := os.Chown(runDir, 0, 0); err != nil {
		cancel()
		return nil, err
	}
	for _, entry := range entries {
		if entry.Profile == "" || entry.ProfileRoot == "" {
			continue
		}
		global, _, ok := splitProfileRoot(entry.ProfileRoot)
		if !ok {
			continue
		}
		path := SocketPath(global, entry.Profile)
		if err := removeStaleSocket(path); err != nil {
			cancel()
			s.close()
			return nil, err
		}
		addr := &net.UnixAddr{Name: path, Net: "unix"}
		ln, err := net.ListenUnix("unix", addr)
		if err != nil {
			cancel()
			s.close()
			return nil, err
		}
		if err := os.Chmod(path, 0660); err != nil {
			ln.Close()
			cancel()
			s.close()
			return nil, err
		}
		if err := os.Chown(path, 0, int(entry.GID)); err != nil {
			ln.Close()
			cancel()
			s.close()
			return nil, err
		}
		s.mu.Lock()
		s.listeners = append(s.listeners, ln)
		s.mu.Unlock()
		s.wg.Add(1)
		go s.serve(ln, entry)
	}
	return func() {
		cancel()
		s.close()
		s.wg.Wait()
	}, nil
}

func splitProfileRoot(profileRoot string) (globalRoot, profile string, ok bool) {
	abs, err := filepath.Abs(profileRoot)
	if err != nil {
		return "", "", false
	}
	abs = filepath.Clean(abs)
	parent := filepath.Dir(abs)
	if filepath.Base(parent) != "profiles" {
		return "", "", false
	}
	return filepath.Dir(parent), filepath.Base(abs), true
}

func removeStaleSocket(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("cliipc: socket path is not a socket")
	}
	return os.Remove(path)
}

func (s *Server) close() {
	s.mu.Lock()
	listeners := s.listeners
	s.listeners = nil
	s.mu.Unlock()
	for _, ln := range listeners {
		if unixLn, ok := ln.(*net.UnixListener); ok {
			unixLn.SetUnlinkOnClose(true)
		}
		_ = ln.Close()
	}
}

func (s *Server) serve(ln net.Listener, entry Entry) {
	defer s.wg.Done()
	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-s.ctx.Done():
			default:
			}
			return
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.handle(conn, entry)
		}()
	}
}

func (s *Server) handle(conn net.Conn, entry Entry) {
	defer conn.Close()
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		return
	}
	cred, err := peerCredential(unixConn)
	if err != nil || cred == nil || cred.Uid != entry.UID {
		_ = json.NewEncoder(conn).Encode(response{ExitCode: 1, Stderr: "control mediation rejected caller\n"})
		return
	}
	var req request
	dec := json.NewDecoder(io.LimitReader(conn, maxRequestBytes))
	if err := dec.Decode(&req); err != nil || len(req.Args) == 0 {
		_ = json.NewEncoder(conn).Encode(response{ExitCode: 1, Stderr: "control mediation rejected request\n"})
		return
	}
	resp := s.runCLI(req, entry)
	_ = json.NewEncoder(conn).Encode(resp)
}

func (s *Server) runCLI(req request, entry Entry) response {
	ctx, cancel := context.WithTimeout(s.ctx, defaultTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.cliPath, req.Args...)
	cmd.Dir = entry.ProfileRoot
	path := os.Getenv("PATH")
	if path == "" {
		path = "/opt/oswald:/usr/local/bin:/usr/bin:/bin"
	}
	tmpDir := filepath.Join(entry.ProfileRoot, "cache", "scratch")
	if info, statErr := os.Stat(tmpDir); statErr != nil || !info.IsDir() {
		tmpDir = os.TempDir()
	}
	env := []string{
		"PATH=" + path,
		"HOME=" + entry.ProfileRoot,
		"LANG=C.UTF-8",
		"TMPDIR=" + tmpDir,
		"OSWALD_HOME=" + entry.ProfileRoot,
		"OSWALD_CONTROL_MEDIATED=1",
		"GIT_TERMINAL_PROMPT=0",
	}
	for _, name := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
		if value := os.Getenv(name); value != "" {
			env = append(env, name+"="+value)
		}
	}
	cmd.Env = env
	if len(req.Args) == 0 || req.Args[0] != "profile" {
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: s.serviceCred}
	}
	cmd.Stdin = strings.NewReader(req.Stdin)
	var stdout, stderr limitedBuffer
	stdout.limit = maxResponseBytes
	stderr.limit = maxResponseBytes
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			code = 1
			if stderr.String() == "" {
				_, _ = stderr.Write([]byte("control mediation failed\n"))
			}
		}
	}
	return response{ExitCode: code, Stdout: stdout.String(), Stderr: stderr.String()}
}

func peerCredential(conn *net.UnixConn) (*syscall.Ucred, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return nil, err
	}
	var cred *syscall.Ucred
	var callbackErr error
	if err := raw.Control(func(fd uintptr) {
		cred, callbackErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return nil, err
	}
	return cred, callbackErr
}

// Forward sends one CLI invocation to the control process for this profile.
// handled=false means no socket exists and the CLI may execute locally.
func Forward(ctx context.Context, globalRoot, profile string, args []string, stdin io.Reader, stdout, stderr io.Writer) (handled bool, code int, err error) {
	if os.Geteuid() == 0 || os.Getenv("OSWALD_CONTROL_MEDIATED") == "1" {
		return false, 0, nil
	}
	path := SocketPath(globalRoot, profile)
	if _, statErr := os.Lstat(path); errors.Is(statErr, os.ErrNotExist) {
		return false, 0, nil
	} else if statErr != nil {
		return false, 0, statErr
	}
	dialer := net.Dialer{Timeout: 5 * time.Second}
	conn, err := dialer.DialContext(ctx, "unix", path)
	if err != nil {
		return true, 1, fmt.Errorf("profile control socket unavailable")
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(defaultTimeout))
	var stdinData []byte
	if stdin != nil {
		shouldRead := true
		if file, ok := stdin.(*os.File); ok {
			if info, statErr := file.Stat(); statErr == nil && info.Mode()&os.ModeCharDevice != 0 {
				shouldRead = false
			}
		}
		if shouldRead {
			data, readErr := io.ReadAll(io.LimitReader(stdin, maxRequestBytes))
			if readErr != nil {
				return true, 1, readErr
			}
			stdinData = data
		}
	}
	if err := json.NewEncoder(conn).Encode(request{Args: args, Stdin: string(stdinData)}); err != nil {
		return true, 1, err
	}
	var resp response
	if err := json.NewDecoder(io.LimitReader(conn, maxResponseBytes)).Decode(&resp); err != nil {
		return true, 1, err
	}
	if resp.Stdout != "" {
		_, _ = io.WriteString(stdout, resp.Stdout)
	}
	if resp.Stderr != "" {
		_, _ = io.WriteString(stderr, resp.Stderr)
	}
	return true, resp.ExitCode, nil
}

type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	remaining := b.limit - b.buf.Len()
	if remaining <= 0 {
		return len(p), nil
	}
	if len(p) > remaining {
		p = p[:remaining]
	}
	return b.buf.Write(p)
}

func (b *limitedBuffer) String() string { return b.buf.String() }
