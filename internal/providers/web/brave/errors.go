package brave

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed Brave failures. Each sentinel carries a fixed error_code so warn/error
// logs name the exact check instead of unknown_error. Messages stay identical
// to the historical literals; only the code is ever emitted.
var (
	errAPIKey       = config.NewCodedError("provider_brave_key", "Brave API key is required")
	errEndpoint     = config.NewCodedError("provider_brave_endpoint", "invalid Brave endpoint")
	errHTTPClient   = config.NewCodedError("provider_brave_client", "Brave HTTP client is required")
	errEncode       = config.NewCodedError("provider_brave_encode", "failed to encode Brave request")
	errBuildRequest = config.NewCodedError("provider_brave_build", "failed to build Brave request")
	errTransport    = config.NewCodedError("provider_brave_transport", "Brave transport request failed")
	errSearchFailed = config.NewCodedError("provider_brave_failed", "Brave search failed")
	errRead         = config.NewCodedError("provider_brave_read", "failed to read Brave response")
	errLimit        = config.NewCodedError("provider_brave_limit", "Brave response exceeded size limit")
	errParse        = config.NewCodedError("provider_brave_parse", "failed to parse Brave response")
)
