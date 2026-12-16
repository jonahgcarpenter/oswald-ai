package browser

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed browser-backend failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Only the
// code is ever emitted; the historical message text is preserved verbatim as a
// prefix.
var (
	errEvalText       = config.NewCodedError("provider_browser_eval_text", "browser evaluation returned text")
	errNoTarget       = config.NewCodedError("provider_browser_no_target", "no browser page target")
	errNoDialog       = config.NewCodedError("provider_browser_no_dialog", "no dialog is currently open")
	errCommandFailed  = config.NewCodedError("provider_browser_cmd_failed", "browser command failed")
	errBadKey         = config.NewCodedError("provider_browser_key", "unsupported key")
	errKeyEmpty       = config.NewCodedError("provider_browser_key_empty", "key must not be empty")
	errDirection      = config.NewCodedError("provider_browser_direction", "direction must be up or down")
	errDialogMissing  = config.NewCodedError("provider_browser_dialog_missing", "dialog not found")
	errSnapshotFailed = config.NewCodedError("provider_browser_snapshot", "browser snapshot failed; call browser_navigate again")
	errDialogAction   = config.NewCodedError("provider_browser_dialog_action", "action must be accept or dismiss")
	errSessionReady   = config.NewCodedError("provider_browser_session", "browser session is not ready")
	errNoSpillRoot    = config.NewCodedError("provider_browser_spill", "no profile root for snapshot spill")
	errSessionExpired = config.NewCodedError("provider_browser_expired", "browser session expired; call browser_navigate again")
	errNotQuoted      = config.NewCodedError("provider_browser_quoted", "not a quoted string")
	errTextEmpty      = config.NewCodedError("provider_browser_text_empty", "text must not be empty")
	errTextInvalid    = config.NewCodedError("provider_browser_text_invalid", "text must be valid text")
	errTextLong       = config.NewCodedError("provider_browser_text_long", "text exceeds 4000 characters")
	errEvalWithheld   = config.NewCodedError("provider_browser_eval_withheld", "evaluation landed on a blocked URL; result withheld")
	errEvalPrimitive  = config.NewCodedError("provider_browser_eval_primitive", "expression uses a sensitive browser primitive blocked by restrict_evaluate; use browser_snapshot or browser_console without expression for normal inspection")
	errEvalBlocked    = config.NewCodedError("provider_browser_eval_blocked", "expression targets a blocked URL")
	errEvalChars      = config.NewCodedError("provider_browser_eval_chars", "expression must contain 1 to 8000 valid characters")
	errBadRef         = config.NewCodedError("provider_browser_ref", "unknown element ref")
	// errPageNotReady is the internal readiness signal; Navigate and GoBack
	// translate it into a *PartialPageError carrying page state.
	errPageNotReady     = config.NewCodedError("provider_browser_not_ready", "browser page did not finish loading")
	errNavigationFailed = config.NewCodedError("provider_browser_navigation", "browser navigation failed")
	errSessionReset     = config.NewCodedError("provider_browser_reset", "prior browser page was closed")
	errExternalProfile  = config.NewCodedError("provider_browser_external", "browser profile is managed by the configured endpoint; clear it in that browser")
	errRefShape         = config.NewCodedError("provider_browser_ref_shape", "ref must look like @e5 or e5")
	errNavRequired      = config.NewCodedError("provider_browser_nav", "browser_navigate must be called first")
)
