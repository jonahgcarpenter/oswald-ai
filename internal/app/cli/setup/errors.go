package setup

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed CLI failures. Each sentinel carries a fixed error_code so warn/error
// logs name the exact check instead of unknown_error. Only the code is ever
// emitted; the historical message text is preserved verbatim as a prefix.
var (
	errNotSafeDir        = config.NewCodedError("app_setup_dir_unsafe", "is not a safe directory")
	errNotDir            = config.NewCodedError("app_setup_not_dir", "is not a directory")
	errAlreadyConfigured = config.NewCodedError("app_setup_already_configured", "existing configuration found; setup never overwrites operator files")
	errInvalidBootstrap  = config.NewCodedError("app_setup_invalid_bootstrap", "invalid initial-setup environment")
)
