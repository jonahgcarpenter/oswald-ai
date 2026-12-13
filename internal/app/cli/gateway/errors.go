package gateway

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed gateway-CLI failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errConfigRoot  = config.NewCodedError("app_gateway_config_root", "invalid configuration root")
	errYAML        = config.NewCodedError("app_gateway_yaml", "configuration file is not valid YAML")
	errNoSection   = config.NewCodedError("app_gateway_no_section", "configuration file has no gateway section")
	errTooLarge    = config.NewCodedError("app_gateway_too_large", "configuration file exceeds size limit")
	errNotFound    = config.NewCodedError("app_gateway_not_found", "configuration file not found")
	errUnavailable = config.NewCodedError("app_gateway_unavailable", "configuration file unavailable")
	errRouteExists = config.NewCodedError("app_gateway_route_exists", "route already exists")
)
