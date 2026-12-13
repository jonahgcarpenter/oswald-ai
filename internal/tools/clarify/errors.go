package clarify

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed clarify failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errTransport      = config.NewCodedError("tool_clarify_transport", "clarify requires an interactive transport with a user who can answer")
	errBadArgument    = config.NewCodedError("tool_clarify_argument", "unsupported clarify argument")
	errAlreadyPending = config.NewCodedError("tool_clarify_pending", "a clarify ask is already pending in this conversation; wait for the user's answer")
	errAuthRequired   = config.NewCodedError("tool_clarify_auth", "clarify requires an authenticated request")
	errQuestions      = config.NewCodedError("tool_clarify_questions", "clarify questions are invalid")
)
