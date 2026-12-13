package skill_manage

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed skill-manage failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errAuthRequired  = config.NewCodedError("tool_skill_auth", "skill_manage: authenticated principal required")
	errActionShape   = config.NewCodedError("tool_skill_action", "skill_manage: action must be list, view, create, update or remove")
	errUnknownArg    = config.NewCodedError("tool_skill_argument", "unknown argument")
	errCategoryScope = config.NewCodedError("tool_skill_category", "skill category scope is invalid")
)
