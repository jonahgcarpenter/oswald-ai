package chatgpt

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed ChatGPT credential failures. Each sentinel carries a fixed error_code
// so warn/error logs name the exact check instead of unknown_error. Messages
// stay identical to the historical literals; only the code is ever emitted.
var (
	errStoreName        = config.NewCodedError("provider_chatgpt_store_name", "invalid provider name")
	errTokenDir         = config.NewCodedError("provider_chatgpt_token_dir", "provider token directory is not a safe directory")
	errLockPrivate      = config.NewCodedError("provider_chatgpt_lock", "provider lock file is not private")
	errRefreshFence     = config.NewCodedError("provider_chatgpt_fence", "provider refresh fence timeout")
	errCredential       = config.NewCodedError("provider_chatgpt_credential", "provider credential is incomplete")
	errAuthPending      = config.NewCodedError("provider_chatgpt_auth_pending", "pending authorization is incomplete")
	errTokenExchange    = config.NewCodedError("provider_chatgpt_exchange", "token exchange failed")
	errTokenRefresh     = config.NewCodedError("provider_chatgpt_token_refresh", "token refresh failed")
	errFilePrivate      = config.NewCodedError("provider_chatgpt_file_private", "provider file is not private")
	errFileLimit        = config.NewCodedError("provider_chatgpt_file_limit", "provider file exceeds size limit")
	errFileInvalid      = config.NewCodedError("provider_chatgpt_file_invalid", "provider file is invalid")
	errRefreshRejected  = config.NewCodedError("provider_chatgpt_refresh_rejected", "refresh token rejected")
	errUnauthorized     = config.NewCodedError("provider_chatgpt_unauthorized", "chatgpt subscription is not authorized")
	errAuthEmpty        = config.NewCodedError("provider_chatgpt_auth_empty", "authorization response is empty")
	errAuthFormat       = config.NewCodedError("provider_chatgpt_auth_format", "authorization response is not a valid code or URL")
	errAuthDenied       = config.NewCodedError("provider_chatgpt_auth_denied", "authorization was denied in the browser")
	errAuthState        = config.NewCodedError("provider_chatgpt_auth_state", "authorization callback state mismatch")
	errAuthNoCode       = config.NewCodedError("provider_chatgpt_auth_no_code", "authorization response did not include a code")
	errAuthCallbackErr  = config.NewCodedError("provider_chatgpt_auth_callback", "authorization callback returned an error")
	errAuthCallbackCode = config.NewCodedError("provider_chatgpt_auth_callback_code", "authorization callback did not include a code")
	errRootsRequired    = config.NewCodedError("provider_chatgpt_roots", "provider and profile root are required")
	errNoAuthStarted    = config.NewCodedError("provider_chatgpt_no_auth", "no authorization was started for this provider")
	errHandoffExpired   = config.NewCodedError("provider_chatgpt_handoff", "authorization handoff expired; start again")
	errDeviceFailed     = config.NewCodedError("provider_chatgpt_device", "device authorization failed")
	errDeviceDisabled   = config.NewCodedError("provider_chatgpt_device_disabled", "device flow is not enabled for this provider")
	errCodexOversize    = config.NewCodedError("provider_chatgpt_codex_oversize", "codex models response oversize")
	errCodexMalformed   = config.NewCodedError("provider_chatgpt_codex_malformed", "codex models response malformed")
	errCodexNoInput     = config.NewCodedError("provider_chatgpt_codex_no_input", "codex chat requires at least one input message")
	errCodexUnknown     = config.NewCodedError("provider_chatgpt_codex_unknown", "codex model is not in the subscription catalog")
	errCodexFailed      = config.NewCodedError("provider_chatgpt_codex_failed", "codex chat failed")
	errCodexIncomplete  = config.NewCodedError("provider_chatgpt_codex_incomplete", "codex chat stream ended without completion")
)
