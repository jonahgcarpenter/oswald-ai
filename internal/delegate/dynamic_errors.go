package delegate

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed delegate dynamic failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Only the
// code is ever emitted; the historical message text is preserved verbatim as a
// prefix.
var (
	errBuildDown      = config.NewCodedError("delegate_build_down", "delegate tool is unavailable in this build")
	errAuthRequired   = config.NewCodedError("delegate_auth", "delegate requires an authenticated principal")
	errNested         = config.NewCodedError("delegate_nested", "nested delegation is not permitted here")
	errNestedSingle   = config.NewCodedError("delegate_nested_single", "nested delegation takes a single task")
	errTasksLimit     = config.NewCodedError("delegate_tasks_limit", "delegate accepts at most N tasks per call")
	errNoTasks        = config.NewCodedError("delegate_no_tasks", "delegate: no tasks to dispatch")
	errEmptyGoal      = config.NewCodedError("delegate_empty_goal", "delegate task has an empty goal")
	errImageLimit     = config.NewCodedError("delegate_image_limit", "delegate task exceeds the image limit")
	errNoConfig       = config.NewCodedError("delegate_no_config", "delegate: no configuration available")
	errNoEndpoint     = config.NewCodedError("delegate_no_endpoint", "delegate provider has no usable endpoint")
	errNoCredential   = config.NewCodedError("delegate_no_credential", "delegate provider has no credential configured")
	errNoModel        = config.NewCodedError("delegate_no_model", "delegate: no model configured")
	errNoEndpointCfg  = config.NewCodedError("delegate_no_endpoint_cfg", "delegate: no endpoint configured")
	errNoCredCfg      = config.NewCodedError("delegate_no_cred_cfg", "delegate: no credential configured")
	errClientDown     = config.NewCodedError("delegate_client", "delegate: client construction failed")
	errUnknownSub     = config.NewCodedError("delegate_unknown_subagent", "delegate: unknown subagent")
	errSubagentFailed = config.NewCodedError("delegate_subagent_failed", "delegate subagent failed")
)
