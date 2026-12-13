package profiles

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed profile-CLI failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errPathEscape   = config.NewCodedError("app_profiles_path_escape", "profile path escapes the configuration root")
	errNotRegular   = config.NewCodedError("app_profiles_not_regular", "not a regular file")
	errTooLarge     = config.NewCodedError("app_profiles_too_large", "file exceeds size limit")
	errExists       = config.NewCodedError("app_profiles_exists", "profile already exists")
	errRouted       = config.NewCodedError("app_profiles_routed", "profile is still routed")
	errNameInvalid  = config.NewCodedError("app_profiles_name", "invalid profile name")
	errNotSafeDir   = config.NewCodedError("app_profiles_unsafe", "is not a safe directory")
	errRenameRouted = config.NewCodedError("app_profiles_rename_routed", "profile is still routed")
)
