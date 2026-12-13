package execcode

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed execute-code failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errWorkspaceDown = config.NewCodedError("tool_exec_workspace", "workspace is unavailable")
	errAuthRequired  = config.NewCodedError("tool_exec_auth", "workspace: authenticated principal required")
	errStartFailed   = config.NewCodedError("tool_exec_start", "python execution failed to start")
	errNoPython      = config.NewCodedError("tool_exec_python", "python3 is unavailable")
	errCodeRequired  = config.NewCodedError("tool_exec_code", "code is required")
	errCodeLimit     = config.NewCodedError("tool_exec_limit", "code exceeds size limit")
	errScanDenied    = config.NewCodedError("tool_exec_scan", "code denied by policy scan")
	errMustBeBool    = config.NewCodedError("tool_exec_bool", "value must be a boolean")
	errUnknownArg    = config.NewCodedError("tool_exec_argument", "unknown argument")
)
