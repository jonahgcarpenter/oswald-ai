package api

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed model-listing failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errModelsListUnavailable = config.NewCodedError("provider_models_unavailable", "models list unavailable")
	errModelsListOversize    = config.NewCodedError("provider_models_oversize", "models list response oversize")
	errModelsListMalformed   = config.NewCodedError("provider_models_malformed", "models list response malformed")
)
