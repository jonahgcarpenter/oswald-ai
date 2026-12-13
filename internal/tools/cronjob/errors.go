package cronjob

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed cronjob failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errModelShape        = config.NewCodedError("tool_cron_model_shape", "model must be {provider, model} or null")
	errWorkspaceDown     = config.NewCodedError("tool_cron_workspace", "workspace is unavailable")
	errAuthRequired      = config.NewCodedError("tool_cron_auth", "workspace: authenticated principal required")
	errRepeatShape       = config.NewCodedError("tool_cron_repeat_shape", "repeat_times must be an integer >= 0")
	errProviderOwned     = config.NewCodedError("tool_cron_provider_owned", "provider override is user-owned; omit unless the user explicitly asked")
	errBaseURLOwned      = config.NewCodedError("tool_cron_url_owned", "base_url override is user-owned; omit unless the user explicitly asked")
	errActionShape       = config.NewCodedError("tool_cron_action", "action must be create|list|update|pause|resume|remove|run")
	errToolsetUnknown    = config.NewCodedError("tool_cron_toolset", "unknown toolset")
	errScriptInside      = config.NewCodedError("tool_cron_script_inside", "script path must exist inside the scripts directory")
	errPromptRequired    = config.NewCodedError("tool_cron_prompt", "prompt is required")
	errNoAgentScript     = config.NewCodedError("tool_cron_no_agent_script", "no_agent requires script")
	errModelAgent        = config.NewCodedError("tool_cron_model_agent", "model requires agent")
	errMCPServers        = config.NewCodedError("tool_cron_mcp_servers", "mcp_servers must be an array of server names")
	errScheduleNeeded    = config.NewCodedError("tool_cron_schedule", "schedule is required")
	errDeliverTarget     = config.NewCodedError("tool_cron_deliver", "deliver target is required: pass deliver_platform and deliver_chat_id")
	errMustBeInt         = config.NewCodedError("tool_cron_integer", "value must be an integer")
	errMustBeBool        = config.NewCodedError("tool_cron_bool", "value must be a boolean")
	errDeliverUnconfig   = config.NewCodedError("tool_cron_deliver_unconfig", "deliver platform is not configured")
	errUnknownArg        = config.NewCodedError("tool_cron_argument", "unknown argument")
	errUnknownModelField = config.NewCodedError("tool_cron_model_field", "unknown model field")
)
