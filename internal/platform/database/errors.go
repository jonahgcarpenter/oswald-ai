package database

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed state-handle failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errDirUnsafe     = config.NewCodedError("database_dir_unsafe", "unsafe profile database directory")
	errFileUnsafe    = config.NewCodedError("database_file_unsafe", "unsafe profile database file")
	errSidecarUnsafe = config.NewCodedError("database_sidecar_unsafe", "unsafe profile database sidecar")
)
