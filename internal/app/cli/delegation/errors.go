package delegation

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed CLI failures. Each sentinel carries a fixed error_code so warn/error
// logs name the exact check instead of unknown_error. Only the code is ever
// emitted; the historical message text is preserved verbatim as a prefix.
var (
	errConfigRoot = config.NewCodedError("app_delegation_config_root", "invalid configuration root")
	errRangeValue = config.NewCodedError("app_delegation_range", "invalid delegation value")
)
