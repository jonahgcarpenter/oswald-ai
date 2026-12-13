package claude

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed Claude CLI failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errNotInstalled  = config.NewCodedError("provider_claude_installed", "claude CLI is not installed")
	errNotLoggedIn   = config.NewCodedError("provider_claude_login", "claude CLI is not logged in")
	errModelRequired = config.NewCodedError("provider_claude_model", "claude subscription requires a model")
	errRequestFailed = config.NewCodedError("provider_claude_request", "claude subscription request failed")
	errNoText        = config.NewCodedError("provider_claude_no_text", "claude subscription returned no text")
)
