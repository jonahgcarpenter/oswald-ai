package patch

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed patch failures. Each sentinel carries a fixed error_code so warn/error
// logs name the exact check instead of unknown_error. Messages stay identical
// to the historical literals; only the code is ever emitted.
var (
	errWorkspaceDown = config.NewCodedError("tool_patch_workspace", "workspace is unavailable")
	errDenied        = config.NewCodedError("tool_patch_denied", "patch denied by policy")
	errAuthRequired  = config.NewCodedError("tool_patch_auth", "workspace: authenticated principal required")
	errPathRequired  = config.NewCodedError("tool_patch_path", "path is required")
	errOldNotFound   = config.NewCodedError("tool_patch_old_missing", "old_string not found")
	errOldRequired   = config.NewCodedError("tool_patch_old_required", "old_string is required")
	errNewDiffers    = config.NewCodedError("tool_patch_new_differs", "new_string must differ from old_string")
	errNewType       = config.NewCodedError("tool_patch_new_type", "new_string must be a string")
	errFileNotFound  = config.NewCodedError("tool_patch_not_found", "file not found")
	errFileDown      = config.NewCodedError("tool_patch_unavailable", "file is unavailable")
	errMustBeBool    = config.NewCodedError("tool_patch_bool", "value must be a boolean")
	errUnknownArg    = config.NewCodedError("tool_patch_argument", "unknown argument")
	errMultiMatch    = config.NewCodedError("tool_patch_multi", "old_string matches multiple locations")
	errClosestMatch  = config.NewCodedError("tool_patch_closest", "old_string not found")
)
