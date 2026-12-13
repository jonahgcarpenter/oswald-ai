package process

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed process-manager failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errManagerUnavailable = config.NewCodedError("process_manager_unavailable", "process manager is unavailable")
	errUnknownSession     = config.NewCodedError("process_unknown_session", "unknown session")
	errCommandRequired    = config.NewCodedError("process_command_required", "command is required")
	errShellUnavailable   = config.NewCodedError("process_shell_unavailable", "shell is unavailable")
	errCommandStart       = config.NewCodedError("process_command_start", "command failed to start")
	errSessionRequired    = config.NewCodedError("process_session_required", "session_id is required")
	errWaitTimeout        = config.NewCodedError("process_wait_timeout", "wait timed out")
	errNotRunning         = config.NewCodedError("process_not_running", "process is not running")
	errHandoffPurpose     = config.NewCodedError("process_handoff_purpose", "handoff requires a purpose sentence")
	errHandoffCap         = config.NewCodedError("process_handoff_cap", "handoff cap reached for this request")
	errNodeDir            = config.NewCodedError("process_node_dir", "node directory is unavailable")
	errAmbiguousPrefix    = config.NewCodedError("process_ambiguous_prefix", "ambiguous session prefix")
)
