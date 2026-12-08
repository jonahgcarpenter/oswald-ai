package workspace

import (
	"context"
	"errors"
	"fmt"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/identity"
	"github.com/jonahgcarpenter/oswald-ai/internal/tools/governance"
	"github.com/jonahgcarpenter/oswald-ai/internal/workspace/policy"
	"github.com/jonahgcarpenter/oswald-ai/internal/workspace/process"
)

const (
	defaultTerminalTimeout = 180
	maxTerminalTimeout     = 600
	maxTerminalOutput      = 100 << 10
)

// CommandRequest carries a validated terminal invocation to guarded
// execution. Arg parsing and the model-facing contract live with the tool
// surface in tools/terminal; the security chain, escalation, and spawning
// stay here next to the scans, reviewer, and process manager they share.
type CommandRequest struct {
	Principal  identity.Principal
	Command    string
	Workdir    string
	Scratch    string
	Timeout    int
	Background bool
	Persist    bool
	Heartbeat  int
	NotifyNote string
}

// ExecuteCommand runs the guarded execution chain for a validated request:
// lifecycle and self-repo checks, confined-write and protected-read
// containment, detachable-foreground guidance, the unrecoverable/fetch/store/
// secret/hidden/recoverable/dangerous screens (denying or escalating to
// review as each rule directs), then tracked background, promoted, or
// foreground execution.
func (ws *Workspace) ExecuteCommand(ctx context.Context, pm *process.Manager, req CommandRequest) (governance.Result, error) {
	if ws == nil || ws.Root() == "" {
		return governance.Result{}, errors.New("workspace is unavailable")
	}
	command, workdir := req.Command, req.Workdir
	// Security chain: lifecycle first (force cannot bypass), then
	// self-repo, then confined-write containment, then foreground
	// guidance, then the normalized semantic layer (unrecoverable deny,
	// fetch policy, store/config scans, recoverable escalations), then
	// destructive-pattern review.
	// The LLM reviewer from step 5 runs only on escalated ambiguity.
	if err := policy.ScanLifecycle(command, workdir); err != nil {
		return governance.Result{}, err
	}
	if err := policy.BlockSelfRepo(command, workdir); err != nil {
		return governance.Result{}, err
	}
	if reason, blocked := policy.ScanConfinedWrite(command, workdir, ws.Root(), true); blocked {
		return policy.DeniedResult(reason), nil
	}
	if reason, blocked := policy.ScanProtectedRead(command, workdir, ws.Root(), true); blocked {
		return policy.DeniedResult(reason), nil
	}
	if reason, blocked := policy.ScanEnvRetarget(command, true); blocked {
		return policy.DeniedResult(reason), nil
	}
	if !req.Background {
		if err := policy.RefuseDetachableForeground(command); err != nil {
			return governance.Result{}, err
		}
	}
	live := policy.StripInert(command)
	quoted := policy.ProseBlanked(policy.NormalizeCommand(command))
	if reason, blocked := policy.ScanUnrecoverable(live); blocked {
		return policy.DeniedResult(reason), nil
	}
	if verdict, reason := policy.ClassifyFetch(command, live, workdir); verdict == policy.FetchDeny {
		return policy.DeniedResult(reason), nil
	}
	if policy.ScanStoreAccess(quoted) {
		return reviewDangerous(ctx, ws, pm, req.Principal, command, workdir, req.Scratch, req.Timeout, req.Background, req.Persist, req.Heartbeat, req.NotifyNote, "direct store access")
	}
	if policy.ScanSecretRead(quoted) {
		return reviewDangerous(ctx, ws, pm, req.Principal, command, workdir, req.Scratch, req.Timeout, req.Background, req.Persist, req.Heartbeat, req.NotifyNote, "read secrets")
	}
	if policy.DetectHiddenUnicode(command) {
		return reviewDangerous(ctx, ws, pm, req.Principal, command, workdir, req.Scratch, req.Timeout, req.Background, req.Persist, req.Heartbeat, req.NotifyNote, "hidden unicode content")
	}
	if reason, hit := policy.ScanRecoverable(live); hit {
		return reviewDangerous(ctx, ws, pm, req.Principal, command, workdir, req.Scratch, req.Timeout, req.Background, req.Persist, req.Heartbeat, req.NotifyNote, reason)
	}
	if dangerous, reason := policy.DetectDangerous(command); dangerous {
		return reviewDangerous(ctx, ws, pm, req.Principal, command, workdir, req.Scratch, req.Timeout, req.Background, req.Persist, req.Heartbeat, req.NotifyNote, reason)
	}
	return executeTerminalCommand(ctx, pm, requestID(ctx), command, workdir, req.Scratch, ws.Root(), req.Timeout, req.Background, req.Persist, req.Heartbeat, req.NotifyNote)
}

// executeTerminalCommand runs the background, promotion, and foreground
// execution paths shared by direct calls and reviewer-approved replays.
func executeTerminalCommand(ctx context.Context, pm *process.Manager, ownerRequest, command, workdir, scratch, home string, timeout int, background, persist bool, heartbeat int, notifyNote string) (governance.Result, error) {
	if background {
		if pm == nil {
			return governance.Result{}, errors.New("process manager is unavailable")
		}
		if timeout > maxTerminalTimeout {
			// Over-cap background keeps the requested bound; note it.
			notifyNote = appendNote(notifyNote, fmt.Sprintf("note: timeout %ds exceeds foreground max; running tracked", timeout))
		}
		info, serr := pm.Spawn(ownerRequest, command, workdir, scratch, timeout)
		if serr != nil {
			return governance.Result{}, serr
		}
		if persist {
			_ = pm.SetPersist(info.ID, true)
		}
		content := fmt.Sprintf("session_id: %s\npid: %d\nexit_code: 0\nstatus: running\nPoll with process_manage (poll/log/wait).", info.ID, info.PID)
		if heartbeat > 0 {
			content += "\nnote: heartbeat recorded; poll with process_manage (no live push in this deployment)"
		}
		if notifyNote != "" {
			content += "\n" + notifyNote
		}
		return governance.Result{Content: content, Outcome: governance.OutcomeProductive}, nil
	}
	if timeout > maxTerminalTimeout {
		// Over-cap foreground promotes to tracked background.
		if pm == nil {
			return governance.Result{}, errors.New("process manager is unavailable")
		}
		info, serr := pm.Spawn(ownerRequest, command, workdir, scratch, timeout)
		if serr != nil {
			return governance.Result{}, serr
		}
		return governance.Result{Content: fmt.Sprintf("session_id: %s\npid: %d\nexit_code: 0\nstatus: running\nnote: foreground timeout over cap; promoted to tracked background. Poll with process_manage.", info.ID, info.PID), Outcome: governance.OutcomeProductive}, nil
	}
	var output string
	var code int
	var runErr error
	for attempt := 0; attempt < 3; attempt++ {
		output, code, runErr = runShell(ctx, command, workdir, scratch, home, timeout)
		if runErr == nil || code >= 0 {
			break
		}
		if ctx.Err() != nil {
			break
		}
	}
	content := fmt.Sprintf("exit_code: %d\n%s", code, output)
	if errors.Is(runErr, errShellTimeout) {
		// Foreground deadline kill is no-progress, not a productive
		// result, or the model retries the same hanging command forever
		// (issue 313). Content keeps the exit_code: 124 shape with an
		// explicit marker; a real `exit 124` stays productive below.
		return governance.Result{
			Content: fmt.Sprintf("exit_code: 124\n%s\n[timed out after %ds]", output, timeout),
			Outcome: governance.OutcomeUnproductive,
		}, nil
	}
	if runErr != nil && code < 0 {
		return governance.Result{}, runErr
	}
	return governance.Result{Content: content, Outcome: governance.OutcomeProductive}, nil
}
