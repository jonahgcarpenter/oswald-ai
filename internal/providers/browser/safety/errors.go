package safety

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed browser-safety failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Only the
// code is ever emitted; the historical message text is preserved verbatim as a
// prefix.
var (
	errInvalidURL    = config.NewCodedError("provider_browser_bad_url", "invalid URL")
	errBlocked       = config.NewCodedError("provider_browser_blocked", "URL is blocked")
	errBlockedDetail = config.NewCodedError("provider_browser_blocked_detail", "URL is blocked by policy")
	errScheme        = config.NewCodedError("provider_browser_scheme", "unsupported URL scheme")
	errSecretParam   = config.NewCodedError("provider_browser_secret", "navigation landed on a URL with a secret parameter")
	errPageScheme    = config.NewCodedError("provider_browser_page_scheme", "navigation landed on an unsupported page")
	errPageInvalid   = config.NewCodedError("provider_browser_page_invalid", "navigation landed on an invalid URL")
	errPageHTTP      = config.NewCodedError("provider_browser_page_http", "navigation landed on an http URL (set tools.browser.allow_insecure_urls to allow)")
	errPageBlocked   = config.NewCodedError("provider_browser_page_blocked", "navigation landed on a blocked destination")
	errMetaBlocked   = config.NewCodedError("provider_browser_meta_blocked", "navigation landed on a blocked metadata destination")
	errHTTPBlocked   = config.NewCodedError("provider_browser_http_blocked", "http URLs are blocked (set tools.browser.allow_insecure_urls to allow)")
)
