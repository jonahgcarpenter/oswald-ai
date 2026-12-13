package writefile

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed write-file failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errFileDown      = config.NewCodedError("tool_write_unavailable", "file is unavailable")
	errVerifyFailed  = config.NewCodedError("tool_write_verify", "write verification failed")
	errReadFirst     = config.NewCodedError("tool_write_read_first", "write refused: read_file the full file first, merge, then retry")
	errWorkspaceDown = config.NewCodedError("tool_write_workspace", "workspace is unavailable")
	errDenied        = config.NewCodedError("tool_write_denied", "write denied by policy")
	errAuthRequired  = config.NewCodedError("tool_write_auth", "workspace: authenticated principal required")
	errPathRequired  = config.NewCodedError("tool_write_path", "path is required")
	errContentType   = config.NewCodedError("tool_write_content_type", "content must be a string")
	errContentLimit  = config.NewCodedError("tool_write_content_limit", "content exceeds size limit")
	errUnknownArg    = config.NewCodedError("tool_write_argument", "unknown argument")
)
