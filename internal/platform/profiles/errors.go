package profiles

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed routing failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errConfigInvalid   = config.NewCodedError("profiles_config_invalid", "invalid global profile configuration")
	errRouteDuplicate  = config.NewCodedError("profiles_route_duplicate", "duplicate profile route")
	errDirUnavailable  = config.NewCodedError("profiles_dir_unavailable", "profile directory is unavailable")
	errRouteTarget     = config.NewCodedError("profiles_route_target", "undefined profile route target")
	errAPIKeyDuplicate = config.NewCodedError("profiles_api_key_duplicate", "duplicate openai api key")
)
