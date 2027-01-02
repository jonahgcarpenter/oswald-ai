package profileworker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/requestctx"
	"github.com/jonahgcarpenter/oswald-ai/internal/tools/governance"
	"github.com/jonahgcarpenter/oswald-ai/internal/workspace"
	"github.com/jonahgcarpenter/oswald-ai/internal/workspace/ownership"
	"github.com/jonahgcarpenter/oswald-ai/internal/workspace/process"
)

// StartConfig binds one worker process to a profile. Executable defaults to
// the oswald-worker binary beside the running server.
type StartConfig struct {
	Executable     string
	Profile        string
	ProfileRoot    string
	EnvPassthrough []string
}

// Client is the orchestrator side of one profile worker connection. It
// keeps the worker alive across tool calls and starts a fresh process after a
// crash; a failed call is never retried because it may already have produced
// an effect.
type Client struct {
	root   string
	spec   StartConfig
	parent context.Context

	mu      sync.Mutex
	stopped bool
	cmd     *exec.Cmd
	peer    *rpcPeer
}

// StartProcess launches a worker under the profile's Unix identity and
// completes the protocol handshake. In the legacy layout this is a child of
// the same user; under the active ownership layout the kernel switches it to
// the profile UID before worker code runs.
func StartProcess(parent context.Context, spec StartConfig) (*Client, error) {
	if parent == nil {
		parent = context.Background()
	}
	root, err := filepath.Abs(spec.ProfileRoot)
	if err != nil {
		return nil, err
	}
	client := &Client{root: root, spec: spec, parent: parent}
	client.mu.Lock()
	err = client.ensureLocked()
	client.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return client, nil
}

func (c *Client) ensureLocked() error {
	if c.stopped {
		return errors.New("profile worker stopped")
	}
	if err := c.parent.Err(); err != nil {
		return err
	}
	if c.peer != nil {
		select {
		case <-c.peer.closed:
			c.peer = nil
		default:
			return nil
		}
	}
	executable := c.spec.Executable
	if executable == "" {
		executable = resolveWorkerExecutable()
	}
	if executable == "" {
		return errors.New("profile worker: executable not found")
	}
	cmd := exec.CommandContext(c.parent, executable, "--profile-root", c.root, "--profile", c.spec.Profile)
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return cmd.Process.Signal(syscall.SIGTERM)
	}
	cmd.WaitDelay = 5 * time.Second
	cmd.Dir = c.root
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	if err := ownership.SetProcessCredential(c.root, cmd.SysProcAttr); err != nil {
		return fmt.Errorf("profile worker credential: %w", err)
	}
	cmd.Env = []string{
		"HOME=" + c.root,
		"PATH=" + process.SandboxPath(c.root),
		"LANG=C.UTF-8",
		"TMPDIR=" + filepath.Join(c.root, "cache", "scratch"),
		"OSWALD_HOME=" + c.root,
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return err
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return err
	}
	stream := &pipeStream{Reader: stdout, Writer: stdin, closers: []io.Closer{stdin}}
	peer := newRPCPeer(stream, c.handle)
	go func() {
		_ = cmd.Wait()
		peer.close()
	}()
	initResp, err := peer.call(0, c.parent, methodInit, InitRequest{
		Profile: c.spec.Profile, ProfileRoot: c.root, EnvPassthrough: c.spec.EnvPassthrough,
		ProtocolVersion: protocolVersion,
	})
	if err != nil {
		peer.close()
		return err
	}
	var handshake struct {
		ProtocolVersion int `json:"protocol_version"`
	}
	if err := json.Unmarshal(initResp, &handshake); err != nil || handshake.ProtocolVersion != protocolVersion {
		peer.close()
		return errors.New("profile worker: incompatible protocol")
	}
	c.cmd = cmd
	c.peer = peer
	return nil
}

func resolveWorkerExecutable() string {
	if override := os.Getenv("OSWALD_WORKER_BINARY"); override != "" {
		return override
	}
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	candidate := filepath.Join(filepath.Dir(exe), "oswald-worker")
	if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
		return candidate
	}
	return ""
}

// Handler returns a registry-compatible function that forwards one tool call
// to this profile worker.
func (c *Client) Handler(tool string) func(context.Context, map[string]interface{}) (governance.Result, error) {
	return func(ctx context.Context, args map[string]interface{}) (governance.Result, error) {
		return c.Execute(ctx, tool, args)
	}
}

// Execute runs one tool call in the worker using request identity and metadata
// from ctx. Only registered OS-effecting tools are exposed by the worker.
func (c *Client) Execute(ctx context.Context, tool string, args map[string]interface{}) (governance.Result, error) {
	if c == nil {
		return governance.Result{}, errors.New("profile worker unavailable")
	}
	c.mu.Lock()
	err := c.ensureLocked()
	peer := c.peer
	c.mu.Unlock()
	if err != nil {
		return governance.Result{}, err
	}
	principal, ok := requestctx.PrincipalFromContext(ctx)
	if !ok {
		return governance.Result{}, errors.New("profile worker: request identity missing")
	}
	meta := requestctx.MetadataFromContext(ctx)
	raw, err := peer.call(0, ctx, methodExecute, ExecuteRequest{
		Tool: tool, Args: args,
		Context: CallContext{Principal: principal, Metadata: meta},
	})
	if err != nil {
		return governance.Result{}, err
	}
	var wire wireResult
	if err := json.Unmarshal(raw, &wire); err != nil {
		return governance.Result{}, err
	}
	return decodeResult(wire), nil
}

// RunScript executes one validated cron script inside this profile worker.
func (c *Client) RunScript(ctx context.Context, script string, bound int) (string, error) {
	if c == nil {
		return "", errors.New("profile worker unavailable")
	}
	c.mu.Lock()
	err := c.ensureLocked()
	peer := c.peer
	c.mu.Unlock()
	if err != nil {
		return "", err
	}
	raw, err := peer.call(0, ctx, methodRunScript, ScriptRequest{Script: script, Bound: bound})
	if err != nil {
		return "", err
	}
	var resp ScriptResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return "", err
	}
	if resp.ExitCode != 0 {
		return resp.Output, fmt.Errorf("cron script exited with status %d", resp.ExitCode)
	}
	return resp.Output, nil
}

func (c *Client) handle(ctx context.Context, method string, _, _ uint64, params json.RawMessage) (json.RawMessage, error) {
	switch method {
	case methodAuthorizeDangerous:
		var req workspace.AuthorizationRequest
		if err := decodeParams(params, &req); err != nil {
			return nil, err
		}
		principal, ok := requestctx.PrincipalFromContext(ctx)
		if !ok {
			return nil, config.NewCodedError("profile_worker_auth_required", "profile worker authorization requires an authenticated request")
		}
		auth, err := workspace.AuthorizeDangerous(ctx, principal, req)
		if err != nil {
			return nil, err
		}
		return json.Marshal(auth)
	default:
		return nil, config.NewCodedError("profile_worker_unknown_method", "profile worker callback is unsupported")
	}
}

// Close stops the worker and prevents automatic restart.
func (c *Client) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.stopped = true
	peer := c.peer
	cmd := c.cmd
	c.peer = nil
	c.cmd = nil
	c.mu.Unlock()
	if peer != nil {
		peer.close()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Signal(syscall.SIGTERM)
	}
}

// Root returns the absolute profile root bound to this worker.
func (c *Client) Root() string {
	if c == nil {
		return ""
	}
	return c.root
}

type pipeStream struct {
	io.Reader
	io.Writer
	closers []io.Closer
}

func (p *pipeStream) Close() error {
	var first error
	for _, closer := range p.closers {
		if err := closer.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}
