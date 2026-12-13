package startup

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed startup failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errSummarizerDown = config.NewCodedError("app_startup_summarizer", "markdown summarizer is unavailable")
	errProcessorDown  = config.NewCodedError("app_startup_processor", "profile processor is unavailable")
	errEmptyResponse  = config.NewCodedError("app_startup_empty_response", "empty agent response")
	errAgentFailed    = config.NewCodedError("app_startup_agent_failed", "agent response failed")
	errStoreDown      = config.NewCodedError("app_startup_store", "profile store is unavailable")
)
