package policy

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed pre-execution denial reasons. Each sentinel carries a fixed error_code
// so warn/error logs name the exact check instead of unknown_error. Messages
// stay identical to the historical literals; only the code is ever emitted.
var (
	errDetachForeground  = config.NewCodedError("policy_detach_foreground", "background detachment is not allowed on foreground calls; rerun with background=true and poll with process_manage")
	errDetachBackground  = config.NewCodedError("policy_detach_background", "shell backgrounding (&) is not allowed; rerun with background=true and poll with process_manage")
	errLongLivedServer   = config.NewCodedError("policy_long_lived_server", "long-lived servers must run with background=true and a separate health check via process_manage")
	errWorkdirBlocked    = config.NewCodedError("policy_workdir_blocked", "working directory contains blocked characters")
	errLifecycleGateway  = config.NewCodedError("policy_lifecycle_gateway", "service lifecycle targeting the agent gateway")
	errScriptUnscannable = config.NewCodedError("policy_script_unscannable", "referenced script cannot be scanned")
	errScriptGateway     = config.NewCodedError("policy_script_gateway", "referenced script targets the agent gateway")
	errScriptScope       = config.NewCodedError("policy_script_scope", "referenced script overrides the OSWALD_* profile scope")
	errGitMutation       = config.NewCodedError("policy_git_mutation", "git mutation of the live checkout")
	errScanUnscannable   = config.NewCodedError("policy_scan_unscannable", "unscannable")
)
