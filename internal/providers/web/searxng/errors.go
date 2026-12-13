package searxng

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed SearXNG failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errBaseURL       = config.NewCodedError("provider_searxng_url", "invalid SearXNG base URL: absolute HTTP(S) URL with host required")
	errBaseURLParts  = config.NewCodedError("provider_searxng_url_parts", "invalid SearXNG base URL: userinfo, query, and fragment are not allowed")
	errBuildRequest  = config.NewCodedError("provider_searxng_build", "failed to build SearXNG request")
	errTransport     = config.NewCodedError("provider_searxng_transport", "SearXNG transport request failed")
	errReadResponse  = config.NewCodedError("provider_searxng_read", "failed to read SearXNG response")
	errResponseLimit = config.NewCodedError("provider_searxng_limit", "SearXNG response exceeded size limit")
	errParseResponse = config.NewCodedError("provider_searxng_parse", "failed to parse SearXNG response")
)
