package searchfiles

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed search-files failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errSearchFailed  = config.NewCodedError("tool_search_failed", "search failed")
	errBadRegex      = config.NewCodedError("tool_search_regex", "pattern is not a valid regex")
	errResultCap     = config.NewCodedError("tool_search_cap", "search exceeds result cap")
	errWorkspaceDown = config.NewCodedError("tool_search_workspace", "workspace is unavailable")
	errDenied        = config.NewCodedError("tool_search_denied", "search denied by policy")
	errAuthRequired  = config.NewCodedError("tool_search_auth", "workspace: authenticated principal required")
	errTargetShape   = config.NewCodedError("tool_search_target", "target must be content or files")
	errPatternNeeded = config.NewCodedError("tool_search_pattern", "pattern is required")
	errPatternLimit  = config.NewCodedError("tool_search_pattern_limit", "pattern exceeds size limit")
	errOutputMode    = config.NewCodedError("tool_search_output", "output_mode must be content, files_only, or count")
	errOrderShape    = config.NewCodedError("tool_search_order", "order must be discovery or modified")
	errOffsetRange   = config.NewCodedError("tool_search_offset", "offset must be an integer >= 0")
	errLimitRange    = config.NewCodedError("tool_search_limit", "limit must be an integer between 1 and 500")
	errFileDown      = config.NewCodedError("tool_search_unavailable", "file is unavailable")
	errContextRange  = config.NewCodedError("tool_search_context", "context must be an integer between 0 and 10")
	errMustBeInt     = config.NewCodedError("tool_search_integer", "value must be an integer")
	errUnknownArg    = config.NewCodedError("tool_search_argument", "unknown argument")
)
