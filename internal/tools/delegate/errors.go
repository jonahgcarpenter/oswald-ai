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
	errActionShape  = config.NewCodedError("tool_delegate_action", "delegate action is invalid")
	errTasksLimit   = config.NewCodedError("tool_delegate_tasks_limit", "too many tasks per call")
	errBgShape      = config.NewCodedError("tool_delegate_bg", "background must be a boolean")
	errGoalNeeded   = config.NewCodedError("tool_delegate_goal", "delegate goal is required")
	errSteerMsg     = config.NewCodedError("tool_delegate_steer", "delegate steer message is required")
	errRoleShape    = config.NewCodedError("tool_delegate_role", "delegate role is invalid")
	errSubagentID   = config.NewCodedError("tool_delegate_subagent", "subagent_id is required")
	errTasksShape   = config.NewCodedError("tool_delegate_tasks", "delegate tasks shape is invalid")
	errImagesLimit  = config.NewCodedError("tool_delegate_images_limit", "too many images per task")
	errTaskShape    = config.NewCodedError("tool_delegate_task_shape", "delegate task must be an object")
)
