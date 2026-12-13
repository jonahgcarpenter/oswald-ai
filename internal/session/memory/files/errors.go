package files

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed file-memory failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errMissingUserDir   = config.NewCodedError("session_files_user_dir", "user directory missing")
	errOpsRange         = config.NewCodedError("session_files_ops_range", "operations must contain 1 to 20 items")
	errInvalidUTF8      = config.NewCodedError("session_files_utf8", "invalid UTF-8")
	errAddOldText       = config.NewCodedError("session_files_add_old_text", "add cannot specify old_text")
	errOldTextEmpty     = config.NewCodedError("session_files_old_text_empty", "old_text must be nonempty UTF-8")
	errOldTextAmbiguous = config.NewCodedError("session_files_old_text_ambiguous", "ambiguous old_text")
	errOldTextNotFound  = config.NewCodedError("session_files_old_text_not_found", "old_text not found")
	errRemoveContent    = config.NewCodedError("session_files_remove_content", "remove cannot specify content")
	errInvalidAction    = config.NewCodedError("session_files_action", "invalid action")
	errTarget           = config.NewCodedError("session_files_target", "target must be user or memory")
	errEntryEmpty       = config.NewCodedError("session_files_entry_empty", "entry must be nonempty UTF-8")
	errEntryDelimiter   = config.NewCodedError("session_files_entry_delimiter", "entry contains delimiter")
	errNotRegular       = config.NewCodedError("session_files_not_regular", "not a regular file")
	errOversized        = config.NewCodedError("session_files_oversized", "invalid or oversized file")
	errInvalidUserID    = config.NewCodedError("session_files_user_id", "invalid user ID")
	errRootEmpty        = config.NewCodedError("session_files_root_empty", "file store root is empty")
	errProfileMismatch  = config.NewCodedError("session_files_profile_mismatch", "file memory profile mismatch")
	errRootUnsafe       = config.NewCodedError("session_files_root_unsafe", "profile root is unavailable or unsafe")
	errStoreUnsafe      = config.NewCodedError("session_files_store_unsafe", "unsafe store directory")
	errStorePrivate     = config.NewCodedError("session_files_store_private", "store directory is not private")
	errLockUnsafe       = config.NewCodedError("session_files_lock_unsafe", "unsafe lock file")
)
