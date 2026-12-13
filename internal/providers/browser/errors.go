package browser

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// errPageNotReady is the internal readiness signal; Navigate and GoBack
// translate it into a *PartialPageError carrying page state. It carries a
// fixed error_code so warn/error logs name the exact check instead of
// unknown_error. The message stays identical to the historical literal; only
// the code is ever emitted.
var errPageNotReady = config.NewCodedError("provider_browser_not_ready", "browser page did not finish loading")
