package browser

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed browser failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errEnvelopeLimit    = config.NewCodedError("tool_browser_envelope", "browser response exceeded size limit")
	errCodeUnentered    = config.NewCodedError("tool_browser_code", "the code could not be entered on this page")
	errCardDisabled     = config.NewCodedError("tool_browser_card", "payment card fill is disabled: card entry needs an interactive confirmation this session cannot provide, so nothing was written; enter the card manually")
	errPasswordNeeded   = config.NewCodedError("tool_browser_password", "password is required; ask the user for the password in chat")
	errNoCodeField      = config.NewCodedError("tool_browser_code_field", "no one-time-code field on the current page; tell the user to complete the step on their device and wait for the page to move on")
	errNoLoginForm      = config.NewCodedError("tool_browser_login_form", "no login form fields were found on the current page")
	errNoPasswordField  = config.NewCodedError("tool_browser_password_field", "no fillable password field matched the saved login on this page")
	errNoAddressField   = config.NewCodedError("tool_browser_address_field", "no fillable address field matched the saved item on this page")
	errIdentifierNeeded = config.NewCodedError("tool_browser_identifier", "identifier is required; ask the user for the login identifier in chat")
	errBadHandle        = config.NewCodedError("tool_browser_handle", "handle must be an exact vault handle from browser_vault_list")
	errNoOrigin         = config.NewCodedError("tool_browser_origin", "could not determine the current page origin; navigate to the login page first")
	errURLShape         = config.NewCodedError("tool_browser_url", "url must be a non-empty string up to 2048 characters")
	errTextType         = config.NewCodedError("tool_browser_text", "text must be a string")
	errQuestionLength   = config.NewCodedError("tool_browser_question", "question must contain 1 to 2000 characters")
	errPromptText       = config.NewCodedError("tool_browser_prompt", "prompt_text must be a string")
	errKeyShape         = config.NewCodedError("tool_browser_key", "key must be a non-empty key name")
	errExprShape        = config.NewCodedError("tool_browser_expr", "expression must be a non-empty string")
	errDirectionShape   = config.NewCodedError("tool_browser_direction", "direction must be up or down")
	errDialogShape      = config.NewCodedError("tool_browser_dialog", "dialog_id must be a string")
	errVisionAuth       = config.NewCodedError("tool_browser_vision_auth", "browser vision requires an authenticated image-capable request")
	errVisionStore      = config.NewCodedError("tool_browser_vision_store", "browser vision image could not be stored")
	errVisionCache      = config.NewCodedError("tool_browser_vision_cache", "browser vision cache is unavailable")
	errDialogAction     = config.NewCodedError("tool_browser_dialog_action", "action must be accept or dismiss")
	errRefShape         = config.NewCodedError("tool_browser_ref", "ref must be a non-empty element reference")
	errAuthRequired     = config.NewCodedError("tool_browser_auth", "browser tools require an authenticated request")
	errMustBeBool       = config.NewCodedError("tool_browser_bool", "value must be a boolean")
	errUnknownArg       = config.NewCodedError("tool_browser_argument", "unsupported browser argument")
	errUnknownAction    = config.NewCodedError("tool_browser_action", "unsupported browser action")
	errActionShape      = config.NewCodedError("tool_browser_action_shape", "action must be click, type, press, scroll, back, or dialog")
	errNoTotpKey        = config.NewCodedError("tool_browser_totp", "no authenticator key saved for this login")
	errOriginMoved      = config.NewCodedError("tool_browser_origin_moved", "page navigated away from the bound origin")
	errAddressField     = config.NewCodedError("tool_browser_address_field", "address field is required")
	errItemKind         = config.NewCodedError("tool_browser_item_kind", "vault item has an unknown kind")
	errUnknownItem      = config.NewCodedError("tool_browser_item", "no vault item with handle")
)
