package delegate

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed delegate failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errSchemaShape  = config.NewCodedError("tool_delegate_schema", "output_schema must be a JSON object")
	errImagesShape  = config.NewCodedError("tool_delegate_images", "images must be an array of strings")
	errGoalRequired = config.NewCodedError("tool_delegate_goal", "goal is required")
	errUnavailable  = config.NewCodedError("tool_delegate_unavailable", "delegate tool is unavailable in this build")
)
