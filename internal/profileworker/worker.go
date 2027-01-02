package profileworker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/identity"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/requestctx"
	toolexec "github.com/jonahgcarpenter/oswald-ai/internal/tools/execute_code"
	"github.com/jonahgcarpenter/oswald-ai/internal/tools/governance"
	toolpatch "github.com/jonahgcarpenter/oswald-ai/internal/tools/patch"
	toolprocess "github.com/jonahgcarpenter/oswald-ai/internal/tools/process_manage"
	toolread "github.com/jonahgcarpenter/oswald-ai/internal/tools/read_file"
	toolsearch "github.com/jonahgcarpenter/oswald-ai/internal/tools/search_files"
	toolterm "github.com/jonahgcarpenter/oswald-ai/internal/tools/terminal"
	videonalyze "github.com/jonahgcarpenter/oswald-ai/internal/tools/video_analyze"
	toolwrite "github.com/jonahgcarpenter/oswald-ai/internal/tools/write_file"
	"github.com/jonahgcarpenter/oswald-ai/internal/transport/media/docache"
	"github.com/jonahgcarpenter/oswald-ai/internal/transport/media/imagecache"
	"github.com/jonahgcarpenter/oswald-ai/internal/workspace"
	"github.com/jonahgcarpenter/oswald-ai/internal/workspace/process"
)

// OSToolNames lists the builtin tools whose filesystem or process effects must
// run under the profile identity. The orchestrator keeps their definitions and
// policy but delegates execution to the worker.
func OSToolNames() []string {
	return []string{
		toolread.Name, toolwrite.Name, toolpatch.Name, toolsearch.Name,
		toolterm.Name, toolexec.Name, toolprocess.Name, videonalyze.Name,
	}
}

const (
	methodInit               = "init"
	methodExecute            = "execute"
	methodAuthorizeDangerous = "authorize_dangerous"
	methodRunScript          = "run_script"
)

type toolHandler func(context.Context, map[string]interface{}) (governance.Result, error)

type worker struct {
	root    string
	profile string
	tools   map[string]toolHandler
	peer    atomic.Pointer[rpcPeer]
}

// Serve runs the profile worker protocol on the inherited local stream. It is
// called by the oswald-worker entry point; it has no network listener.
func Serve(ctx context.Context, profileRoot, profile string, in io.Reader, out io.Writer) error {
	rwc, ok := out.(interface{ Close() error })
	if !ok {
		return errors.New("profile worker output is not closable")
	}
	reader, readerOK := in.(io.ReadCloser)
	if !readerOK {
		reader = io.NopCloser(in)
	}
	stream := &readWriteCloser{Reader: reader, Writer: out, writers: []io.Closer{rwc}}
	return ServeStream(ctx, profileRoot, profile, stream)
}

// ServeStream runs the worker protocol over one full-duplex local stream.
func ServeStream(ctx context.Context, profileRoot, profile string, stream io.ReadWriteCloser) error {
	worker := &worker{root: profileRoot, profile: profile}
	peer := newRPCPeer(stream, worker.handle)
	worker.peer.Store(peer)
	select {
	case <-ctx.Done():
		peer.close()
		return ctx.Err()
	case <-peer.closed:
		return nil
	}
}

func (w *worker) handle(ctx context.Context, method string, requestID, _ uint64, params json.RawMessage) (json.RawMessage, error) {
	switch method {
	case methodInit:
		var init InitRequest
		if err := decodeParams(params, &init); err != nil {
			return nil, err
		}
		if init.ProtocolVersion != protocolVersion {
			return nil, errors.New("profile worker: protocol mismatch")
		}
		if filepath.Clean(init.ProfileRoot) != filepath.Clean(w.root) || init.Profile != w.profile {
			return nil, errors.New("profile worker: identity mismatch")
		}
		process.SetProfileEnvPassthrough(w.root, init.EnvPassthrough)
		if err := w.initialize(); err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"protocol_version": protocolVersion})
	case methodExecute:
		var req ExecuteRequest
		if err := decodeParams(params, &req); err != nil {
			return nil, err
		}
		handler, ok := w.tools[req.Tool]
		if !ok {
			return nil, config.NewCodedError("profile_worker_unknown_tool", "tool is not available in the profile worker")
		}
		callCtx := requestctx.WithPrincipal(ctx, req.Context.Principal)
		callCtx = requestctx.WithMetadata(callCtx, req.Context.Metadata)
		callCtx = workspace.WithDangerousAuthorizer(callCtx, &remoteAuthorizer{ctx: ctx, peer: w.peer.Load(), parent: requestID})
		result, err := handler(callCtx, req.Args)
		if err != nil {
			return nil, err
		}
		return json.Marshal(encodeResult(result))
	case methodRunScript:
		var req ScriptRequest
		if err := decodeParams(params, &req); err != nil {
			return nil, err
		}
		return json.Marshal(w.runScript(ctx, req))
	default:
		return nil, config.NewCodedError("profile_worker_unknown_method", "profile worker method is unsupported")
	}
}

func (w *worker) runScript(ctx context.Context, req ScriptRequest) ScriptResponse {
	abs, err := filepath.Abs(req.Script)
	if err != nil {
		return ScriptResponse{ExitCode: 1}
	}
	rel, err := filepath.Rel(filepath.Join(w.root, "scripts"), abs)
	if err != nil || rel == ".." || len(rel) >= 3 && rel[:3] == "../" || filepath.IsAbs(rel) {
		return ScriptResponse{ExitCode: 1}
	}
	bound := req.Bound
	if bound <= 0 {
		bound = 30
	}
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(bound)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(runCtx, "/bin/sh", abs)
	cmd.Dir = w.root
	env := []string{
		"PATH=" + process.SandboxPath(w.root), "HOME=" + w.root, "LANG=C.UTF-8",
		"OSWALD_HOME=" + w.root, "TMPDIR=" + filepath.Join(w.root, "cache", "scratch"),
		"npm_config_prefix=" + filepath.Join(w.root, ".local"),
	}
	cmd.Env = append(process.SandboxEnvForProfile(env, w.root), process.GitHubTokenEnv()...)
	var buf limitedBuffer
	buf.limit = 64 << 10
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err = cmd.Run()
	code := 0
	if err != nil {
		code = 1
		if exitErr, ok := err.(*exec.ExitError); ok {
			code = exitErr.ExitCode()
		}
	}
	return ScriptResponse{Output: strings.TrimRight(buf.String(), "\n"), ExitCode: code}
}

type limitedBuffer struct {
	buf   strings.Builder
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	original := len(p)
	if b.buf.Len() < b.limit {
		remaining := b.limit - b.buf.Len()
		if len(p) > remaining {
			p = p[:remaining]
		}
		b.buf.Write(p)
	}
	return original, nil
}

func (b *limitedBuffer) String() string { return b.buf.String() }

func (w *worker) initialize() error {
	ws := workspace.NewWorkspace(w.root, w.profile)
	pm := process.NewManager(w.root)
	docs := docache.NewProfileCache(w.root, w.profile)
	mediaCache := docache.NewProfileMediaCache(w.root, w.profile)
	images := imagecache.NewProfileCache(w.root, w.profile)
	w.tools = map[string]toolHandler{
		toolread.Name:    toolread.NewReadFileHandlerWithDocCache(ws, docs),
		toolwrite.Name:   toolwrite.NewWriteFileHandler(ws),
		toolpatch.Name:   toolpatch.NewPatchHandler(ws),
		toolsearch.Name:  toolsearch.NewSearchFilesHandler(ws),
		toolterm.Name:    toolterm.NewTerminalHandler(ws, pm),
		toolexec.Name:    toolexec.NewExecuteCodeHandler(ws),
		toolprocess.Name: toolprocess.NewProcessManageHandler(ws, pm),
	}
	if ffmpeg, err := exec.LookPath("ffmpeg"); err == nil {
		if ffprobe, err := exec.LookPath("ffprobe"); err == nil {
			w.tools[videonalyze.Name] = videonalyze.NewHandlerWithWorkspace(mediaCache, images, ws, ffmpeg, ffprobe)
		}
	}
	return nil
}

type remoteAuthorizer struct {
	ctx    context.Context
	peer   *rpcPeer
	parent uint64
}

func (a *remoteAuthorizer) AuthorizeDangerous(ctx context.Context, _ identity.Principal, req workspace.AuthorizationRequest) (workspace.Authorization, error) {
	if a.peer == nil {
		return workspace.Authorization{}, errors.New("profile worker: review connection unavailable")
	}
	raw, err := a.peer.call(a.parent, a.ctx, methodAuthorizeDangerous, req)
	if err != nil {
		return workspace.Authorization{}, err
	}
	var response workspace.Authorization
	if err := json.Unmarshal(raw, &response); err != nil {
		return workspace.Authorization{}, err
	}
	return response, nil
}

type readWriteCloser struct {
	io.Reader
	io.Writer
	writers []io.Closer
}

func (r *readWriteCloser) Close() error {
	var first error
	for _, writer := range r.writers {
		if err := writer.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}
