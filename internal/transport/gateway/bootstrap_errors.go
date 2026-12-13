package gateway

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed gateway-bootstrap failures. Each sentinel carries a fixed error_code
// so warn/error logs name the exact check instead of unknown_error. Only the
// code is ever emitted; the historical message text is preserved verbatim as a
// prefix.
var (
	errNoGateways     = config.NewCodedError("transport_bootstrap_none", "no gateways are configured correctly")
	errListenPort     = config.NewCodedError("transport_bootstrap_port", "BLUEBUBBLES_LISTEN_PORT must be an integer from 1 through 65535")
	errBluebubblesURL = config.NewCodedError("transport_bootstrap_url", "BLUEBUBBLES_URL must be an absolute HTTP or HTTPS URL without credentials, query, or fragment")
)
