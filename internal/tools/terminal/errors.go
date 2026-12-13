package toolterminal

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed terminal failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errWorkspaceDown  = config.NewCodedError("tool_terminal_workspace", "workspace is unavailable")
	errAuthRequired   = config.NewCodedError("tool_terminal_auth", "workspace: authenticated principal required")
	errTimeoutShape   = config.NewCodedError("tool_terminal_timeout", "timeout must be an integer >= 1")
	errPtyMode        = config.NewCodedError("tool_terminal_pty", "pty requires background=true")
	errNotifyShape    = config.NewCodedError("tool_terminal_notify", "notify must be a boolean or string array")
	errHeartbeatShape = config.NewCodedError("tool_terminal_heartbeat", "heartbeat must be an integer >= 0")
	errCommandNeeded  = config.NewCodedError("tool_terminal_command", "command is required")
	errCommandLimit   = config.NewCodedError("tool_terminal_limit", "command exceeds size limit")
	errMustBeBool     = config.NewCodedError("tool_terminal_bool", "value must be a boolean")
	errMustBeInt      = config.NewCodedError("tool_terminal_integer", "value must be an integer")
	errUnknownArg     = config.NewCodedError("tool_terminal_argument", "unknown argument")
)
