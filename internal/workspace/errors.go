package workspace

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed workspace failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errWorkspaceUnavailable = config.NewCodedError("workspace_unavailable", "workspace is unavailable")
	errWorkspaceRoot        = config.NewCodedError("workspace_root", "workspace root is unavailable")
	errWorkspaceDirUnsafe   = config.NewCodedError("workspace_dir_unsafe", "workspace directory is unsafe")
	errWorkspaceDirMissing  = config.NewCodedError("workspace_dir_missing", "working directory does not exist")
	errWorkspaceDirNotDir   = config.NewCodedError("workspace_dir_not_dir", "working directory is not a directory")
	errPathRequired         = config.NewCodedError("workspace_path_required", "path is required")
	errPathInvalid          = config.NewCodedError("workspace_path_invalid", "path is invalid")
	errPathEscape           = config.NewCodedError("workspace_path_escape", "path escapes the working directory")
	errPathUnavailable      = config.NewCodedError("workspace_path_unavailable", "path is unavailable")
	errRefuseSpecial        = config.NewCodedError("workspace_refuse_special", "refuses to overwrite special file")
	errNotRegular           = config.NewCodedError("workspace_not_regular", "not a regular file")
	errFileTooLarge         = config.NewCodedError("workspace_file_too_large", "file exceeds size limit")
	errProcessManager       = config.NewCodedError("workspace_process_manager", "process manager is unavailable")
	errShellUnavailable     = config.NewCodedError("workspace_shell_unavailable", "shell is unavailable")
	errShellStart           = config.NewCodedError("workspace_shell_start", "command failed to start")
	errNoShell              = config.NewCodedError("workspace_no_shell", "no shell")
	errScratchUnsafe        = config.NewCodedError("workspace_scratch_unsafe", "scratch directory is unsafe")
	errJSONSyntax           = config.NewCodedError("workspace_json_syntax", "json syntax error")
	errPythonSyntax         = config.NewCodedError("workspace_python_syntax", "python syntax error")
	errReviewUnavailable    = config.NewCodedError("workspace_review_unavailable", "security review is unavailable")
	errReviewDenied         = config.NewCodedError("workspace_review_denied", "dangerous command denied by security review")
	errReviewNoTransport    = config.NewCodedError("workspace_review_no_transport", "dangerous command requires interactive approval, unavailable on this transport")
	errApprovalPending      = config.NewCodedError("workspace_approval_pending", "approval already pending in this conversation; reply /approve or /deny")
	errApproveEmpty         = config.NewCodedError("workspace_approve_empty", "approved command is empty")
	errApproveDirEscape     = config.NewCodedError("workspace_approve_dir_escape", "approved working directory escapes the workspace")
	errApproveRescanRefused = config.NewCodedError("workspace_approve_rescan", "approved command refused on re-scan")
	errJSONSyntaxDetail     = config.NewCodedError("workspace_json_detail", "json syntax error")
	errYAMLSyntaxDetail     = config.NewCodedError("workspace_yaml_detail", "yaml syntax error")
	errPythonSyntaxDetail   = config.NewCodedError("workspace_python_detail", "python syntax error")
)
