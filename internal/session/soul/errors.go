package soul

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed soul failures. Each sentinel carries a fixed error_code so warn/error
// logs name the exact check instead of unknown_error. Messages stay identical
// to the historical literals; only the code is ever emitted.
var (
	errProfileMismatch = config.NewCodedError("soul_profile_mismatch", "soul profile mismatch")
	errUnsafeDir       = config.NewCodedError("soul_unsafe_dir", "unsafe profile soul directory")
	errUnsafeFile      = config.NewCodedError("soul_unsafe_file", "unsafe soul file")
	errFileTooLarge    = config.NewCodedError("soul_file_too_large", "soul file exceeds size limit")
)
