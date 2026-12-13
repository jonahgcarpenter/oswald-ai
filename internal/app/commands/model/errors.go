package model

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// errNotConfigured carries a fixed error_code so warn/error logs name the
// exact check instead of unknown_error. The message stays identical to the
// historical literal; only the code is ever emitted.
var errNotConfigured = config.NewCodedError("app_model_unconfigured", "model command is not configured")
