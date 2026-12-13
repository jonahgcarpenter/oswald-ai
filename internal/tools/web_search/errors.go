package web_search

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed web-search failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errDecodeTrailing = config.NewCodedError("tool_web_decode_trailing", "decode web search tool response: trailing data")
	errDecodeLimit    = config.NewCodedError("tool_web_decode_limit", "decode web search tool response: response exceeded size limit")
	errDecodeWrapper  = config.NewCodedError("tool_web_decode_wrapper", "decode web search tool response: invalid wrapper")
	errDecodePosition = config.NewCodedError("tool_web_decode_position", "decode web search tool response: invalid position")
	errDecodeResult   = config.NewCodedError("tool_web_decode_result", "decode web search tool response: incomplete result")
	errSearchFailed   = config.NewCodedError("tool_web_failed", "search failed")
	errMetaLimit      = config.NewCodedError("tool_web_meta_limit", "web search metadata exceeded response size limit")
	errResultLimit    = config.NewCodedError("tool_web_limit", "limit must be an integer between 1 and 100")
)
