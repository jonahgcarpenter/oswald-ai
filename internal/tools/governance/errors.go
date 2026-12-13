package governance

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed governance-limit failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errIterations = config.NewCodedError("tool_govern_iterations", "max tool iterations must be positive")
	errExecutions = config.NewCodedError("tool_govern_executions", "max executions must be positive")
	errHistMode   = config.NewCodedError("tool_govern_history_mode", "invalid history mode")
	errHistLimits = config.NewCodedError("tool_govern_history_limits", "history limits must not be negative")
)
