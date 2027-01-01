package workspace

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	outputpkg "github.com/jonahgcarpenter/oswald-ai/internal/tools/output"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/workspace/ownership"
	"github.com/jonahgcarpenter/oswald-ai/internal/workspace/process"
)

// runShell executes one foreground shell command with the sandboxed child
// environment and a bounded output capture. Callers own timeout selection
// and retry policy; a negative code with an error means the command never
// started. A deadline kill is reported as code 124 with errShellTimeout so
// callers can mark it no-progress (issue 313); a real `exit 124` still
// returns nil error.
func runShell(ctx context.Context, command, dir, scratch, home string, timeoutSecs int) (string, int, error) {
	shell, err := shellPath()
	if err != nil {
		return "", -1, errShellUnavailable
	}
	// Timeout applies to the command only; the caller context still cancels.
	runCtx := ctx
	cancel := func() {}
	if timeoutSecs > 0 {
		runCtx, cancel = context.WithTimeout(ctx, secondsToDuration(timeoutSecs))
		defer cancel()
	}
	cmd := exec.CommandContext(runCtx, shell, "-c", command)
	cmd.SysProcAttr = &syscall.SysProcAttr{}
	if err := ownership.SetProcessCredential(home, cmd.SysProcAttr); err != nil {
		return "", -1, errShellStart
	}
	cmd.Dir = dir
	base := []string{
		"PATH=" + process.SandboxPath(home),
		"HOME=" + home,
		"LANG=C.UTF-8",
		"TMPDIR=" + scratch,
		"OSWALD_HOME=" + home,
		"npm_config_prefix=" + filepath.Join(home, ".local"),
	}
	cmd.Env = append(process.SandboxEnvForProfile(base, home), process.GitHubTokenEnv()...)
	var buf bytes.Buffer
	cmd.Stdout = &limitedWriter{buf: &buf, limit: maxTerminalOutput}
	cmd.Stderr = &limitedWriter{buf: &buf, limit: maxTerminalOutput}
	err = cmd.Run()
	_ = cancel
	output := outputpkg.Clean(buf.String())
	truncated := false
	if len(output) > maxTerminalOutput {
		output = output[:maxTerminalOutput]
		truncated = true
	}
	output = strings.TrimRight(output, "\n")
	if truncated {
		output += "\n[output truncated at 100KB]"
	}
	if output == "" {
		output = "(no output)"
	}
	if err != nil {
		// A deadline kill commonly surfaces as *ExitError (signal:
		// killed), so check the timeout first and mark it distinctly
		// from a real `exit 124` (issue 313).
		if runCtx.Err() == context.DeadlineExceeded {
			return output, 124, errShellTimeout
		}
		if exitErr, ok := err.(*exec.ExitError); ok {
			return output, exitErr.ExitCode(), nil
		}
		return output, -1, errShellStart
	}
	return output, 0, nil
}

// errShellTimeout marks a foreground deadline kill. It carries code 124 so
// the envelope matches the execute_code convention; callers must convert it
// to an unproductive result, not a start failure.
var errShellTimeout = config.NewCodedError("workspace_shell_timeout", "shell command timed out")

func shellPath() (string, error) {
	for _, candidate := range []string{"/bin/sh", "/usr/bin/sh"} {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", errNoShell
}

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
