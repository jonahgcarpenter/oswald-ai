package execcode

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/requestctx"
	"github.com/jonahgcarpenter/oswald-ai/internal/tools/governance"
	outputpkg "github.com/jonahgcarpenter/oswald-ai/internal/tools/output"
	"github.com/jonahgcarpenter/oswald-ai/internal/workspace"
	"github.com/jonahgcarpenter/oswald-ai/internal/workspace/ownership"
	"github.com/jonahgcarpenter/oswald-ai/internal/workspace/process"
)

const (
	executeCodeTimeoutSecs = 300
	maxExecuteCodeOutput   = 50 << 10
)

// NewExecuteCodeHandler returns the stateless Python runner. Each call runs
// fresh with python3 in the profile working directory; state does not
// persist across calls unless written to workspace files.
func NewExecuteCodeHandler(ws *workspace.Workspace) func(context.Context, map[string]interface{}) (governance.Result, error) {
	return func(ctx context.Context, args map[string]interface{}) (governance.Result, error) {
		if err := ctx.Err(); err != nil {
			return governance.Result{}, err
		}
		if ws == nil || ws.Root() == "" {
			return governance.Result{}, errWorkspaceDown
		}
		if _, ok := requestctx.PrincipalFromContext(ctx); !ok {
			return governance.Result{}, errAuthRequired
		}
		if err := rejectUnknown(args, "code", "reset"); err != nil {
			return governance.Result{}, err
		}
		code, ok := stringArg(args, "code")
		if !ok || strings.TrimSpace(code) == "" {
			return governance.Result{}, errCodeRequired
		}
		if len(code) > 200<<10 {
			return governance.Result{}, errCodeLimit
		}
		if reason, blocked := workspace.ScanConfinedWrite(code, ws.Root(), ws.Root(), false); blocked {
			return governance.Result{}, fmt.Errorf("%s: %w", reason, errScanDenied)
		}
		if reason, blocked := workspace.ScanProtectedRead(code, ws.Root(), ws.Root(), false); blocked {
			return governance.Result{}, fmt.Errorf("%s: %w", reason, errScanDenied)
		}
		if reason, blocked := workspace.ScanEnvRetarget(code, false); blocked {
			return governance.Result{}, fmt.Errorf("%s: %w", reason, errScanDenied)
		}
		reset, err := boolArg(args, "reset", false)
		if err != nil {
			return governance.Result{}, err
		}
		scratch, serr := ws.EnsureScratch()
		if serr != nil {
			return governance.Result{}, errWorkspaceDown
		}
		if reset {
			_ = os.RemoveAll(filepath.Join(scratch, "__pycache__"))
		}
		python, err := exec.LookPath("python3")
		if err != nil {
			return governance.Result{}, errNoPython
		}
		tmp, err := os.CreateTemp(scratch, "execute-*.py")
		if err != nil {
			return governance.Result{}, errWorkspaceDown
		}
		name := tmp.Name()
		defer os.Remove(name)
		if _, err := tmp.WriteString(code); err != nil {
			tmp.Close()
			return governance.Result{}, errWorkspaceDown
		}
		tmp.Close()
		if err := os.Chmod(name, 0600); err != nil {
			return governance.Result{}, errWorkspaceDown
		}
		if err := ownership.FixPathForAbsolute(name); err != nil {
			return governance.Result{}, errWorkspaceDown
		}
		runCtx, cancel := context.WithTimeout(ctx, secondsToDuration(executeCodeTimeoutSecs))
		defer cancel()
		cmd := exec.CommandContext(runCtx, python, name)
		cmd.SysProcAttr = &syscall.SysProcAttr{}
		if err := ownership.SetProcessCredential(ws.Root(), cmd.SysProcAttr); err != nil {
			return governance.Result{}, errStartFailed
		}
		cmd.Dir = ws.Root()
		base := []string{
			"PATH=" + process.SandboxPath(ws.Root()),
			"HOME=" + ws.Root(),
			"LANG=C.UTF-8",
			"TMPDIR=" + scratch,
			"OSWALD_HOME=" + ws.Root(),
			"npm_config_prefix=" + filepath.Join(ws.Root(), ".local"),
			"PYTHONDONTWRITEBYTECODE=1",
		}
		cmd.Env = append(process.SandboxEnvForProfile(base, ws.Root()), process.GitHubTokenEnv()...)
		var buf bytes.Buffer
		cmd.Stdout = &limitedWriter{buf: &buf, limit: maxExecuteCodeOutput}
		cmd.Stderr = &limitedWriter{buf: &buf, limit: maxExecuteCodeOutput}
		runErr := cmd.Run()
		output := outputpkg.Clean(buf.String())
		output = strings.TrimRight(output, "\n")
		if output == "" {
			output = "(no output)"
		}
		if len(output) >= maxExecuteCodeOutput {
			output += "\n[stdout truncated at 50KB]"
		}
		if runErr != nil {
			// A deadline kill commonly surfaces as *ExitError (signal:
			// killed), so check the timeout first: a timeout is
			// no-progress, not a productive result, or the model retries
			// the same non-terminating code forever (issue 313).
			if runCtx.Err() == context.DeadlineExceeded {
				return timeoutResult(output), nil
			}
			if exitErr, ok := runErr.(*exec.ExitError); ok {
				return exitCodeResult(exitErr.ExitCode(), output), nil
			}
			return governance.Result{}, errStartFailed
		}
		return governance.Result{
			Content: fmt.Sprintf("exit_code: 0\n%s", output),
			Outcome: governance.OutcomeProductive,
		}, nil
	}
}

// timeoutResult builds the no-progress timeout envelope. Content shape is
// unchanged (exit_code: 124 plus the timed-out marker); only the outcome
// flips to unproductive so governance advances the no-progress window
// instead of resetting it on every retry.
func timeoutResult(output string) governance.Result {
	return governance.Result{
		Content: fmt.Sprintf("exit_code: 124\n%s\n[timed out after 300s]", output),
		Outcome: governance.OutcomeUnproductive,
	}
}

// exitCodeResult builds the productive non-zero-exit envelope. A traceback
// is useful signal for the model, so it stays productive; only timeouts
// are no-progress.
func exitCodeResult(code int, output string) governance.Result {
	return governance.Result{
		Content: fmt.Sprintf("exit_code: %d\n%s", code, output),
		Outcome: governance.OutcomeProductive,
	}
}

// The helpers below are intentionally local: every tools/* package owns
// its own small copies instead of a shared generic helper package.

func rejectUnknown(args map[string]interface{}, allowed ...string) error {
	for k := range args {
		known := false
		for _, candidate := range allowed {
			if k == candidate {
				known = true
				break
			}
		}
		if !known {
			return fmt.Errorf("unknown argument %q: %w", k, errUnknownArg)
		}
	}
	return nil
}

func stringArg(args map[string]interface{}, key string) (string, bool) {
	v, ok := args[key].(string)
	return v, ok
}

func boolArg(args map[string]interface{}, key string, def bool) (bool, error) {
	raw, ok := args[key]
	if !ok || raw == nil {
		return def, nil
	}
	v, ok := raw.(bool)
	if !ok {
		return false, fmt.Errorf("%s must be a boolean: %w", key, errMustBeBool)
	}
	return v, nil
}

func secondsToDuration(secs int) (d time.Duration) {
	return time.Duration(secs) * time.Second
}

// limitedWriter caps captured child output at a byte budget.
type limitedWriter struct {
	buf   *bytes.Buffer
	limit int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	remaining := w.limit - w.buf.Len()
	if remaining <= 0 {
		return len(p), nil
	}
	if len(p) > remaining {
		p = p[:remaining]
	}
	return w.buf.Write(p)
}
