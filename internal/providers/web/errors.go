package web

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed web-search failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errSearchFallback = config.NewCodedError("provider_web_fallback", "all web search providers failed")
	errQueryLength    = config.NewCodedError("provider_web_query_length", "search query exceeded 400 characters or was invalid UTF-8")
	errQueryControl   = config.NewCodedError("provider_web_query_control", "search query contains disallowed control characters")
	errQueryEmpty     = config.NewCodedError("provider_web_query_empty", "search query was empty")
	errQueryWords     = config.NewCodedError("provider_web_query_words", "search query exceeded 50 words")
)
