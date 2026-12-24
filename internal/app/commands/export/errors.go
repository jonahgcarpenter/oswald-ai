package export

import "github.com/jonahgcarpenter/oswald-ai/internal/platform/config"

var (
	errNotConfigured = config.NewCodedError("app_export_unconfigured", "session export is not configured")
	errToolCalls     = config.NewCodedError("app_export_tool_calls", "session export tool calls are invalid")
	errTooLarge      = config.NewCodedError("app_export_too_large", "session export exceeds attachment limit")
)
