package tools

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed tool-registry failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errModelShape      = config.NewCodedError("tool_registry_model", "model must be {provider, model}")
	errProviderUnknown = config.NewCodedError("tool_registry_provider", "unknown model provider")
	errProviderDown    = config.NewCodedError("tool_registry_provider_down", "model provider is unavailable")
	errModelUnknown    = config.NewCodedError("tool_registry_model_unknown", "unknown model")
	errDupDefinition   = config.NewCodedError("tool_registry_duplicate", "tool definition already registered")
	errNoHandler       = config.NewCodedError("tool_registry_no_handler", "no handler registered for tool")
	errNoDefinition    = config.NewCodedError("tool_registry_no_definition", "no tool definition registered with that name")
	errDisableAfter    = config.NewCodedError("tool_registry_disable", "cannot disable builtin after registering its handler")
	errBrowserPolicy   = config.NewCodedError("tool_registry_browser_policy", "missing browser policy")
	errBrowserHandler  = config.NewCodedError("tool_registry_browser_handler", "missing browser handler")
)
