package processmanage

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed process-manage failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errWorkspaceDown = config.NewCodedError("tool_process_workspace", "workspace is unavailable")
	errAuthRequired  = config.NewCodedError("tool_process_auth", "workspace: authenticated principal required")
	errListFailed    = config.NewCodedError("tool_process_list", "process list failed")
	errOffsetRange   = config.NewCodedError("tool_process_offset", "offset must be an integer >= 0")
	errLimitRange    = config.NewCodedError("tool_process_limit", "limit must be an integer between 1 and 2000")
	errActionShape   = config.NewCodedError("tool_process_action", "action must be list|poll|log|wait|kill|write|submit|close|handoff")
	errMustBeInt     = config.NewCodedError("tool_process_integer", "value must be an integer")
	errUnknownArg    = config.NewCodedError("tool_process_argument", "unknown argument")
	errScanDenied    = config.NewCodedError("tool_process_scan", "process input denied by policy scan")
)
