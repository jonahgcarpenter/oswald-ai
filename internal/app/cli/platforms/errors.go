package platforms

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed platform-CLI failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errConfigRoot      = config.NewCodedError("app_platforms_config_root", "invalid configuration root")
	errYAML            = config.NewCodedError("app_platforms_yaml", "configuration file is not valid YAML")
	errTooLarge        = config.NewCodedError("app_platforms_too_large", "configuration file exceeds size limit")
	errNotFound        = config.NewCodedError("app_platforms_not_found", "configuration file not found")
	errUnavailable     = config.NewCodedError("app_platforms_unavailable", "configuration file unavailable")
	errUnknownPlatform = config.NewCodedError("app_platforms_unknown", "unknown platform")
	errNoEnabled       = config.NewCodedError("app_platforms_no_enabled", "platform has no enabled setting")
	errBoolValue       = config.NewCodedError("app_platforms_bool", "invalid boolean value")
	errBadURL          = config.NewCodedError("app_platforms_url", "invalid URL")
)
