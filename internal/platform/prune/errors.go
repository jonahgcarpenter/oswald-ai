package prune

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed prune failures. Each sentinel carries a fixed error_code so warn/error
// logs name the exact check instead of unknown_error. Messages stay identical
// to the historical literals; only the code is ever emitted.
var (
	errTTLPositive = config.NewCodedError("prune_ttl", "prune TTL must be positive")
	errDirInvalid  = config.NewCodedError("prune_dir_invalid", "prune directory is invalid")
	errDirUnsafe   = config.NewCodedError("prune_dir_unsafe", "prune directory is unsafe")
)
