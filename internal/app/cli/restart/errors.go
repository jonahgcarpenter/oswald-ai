package restart

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// errNoServer carries a fixed error_code so warn/error logs name the exact
// check instead of unknown_error. The message stays identical to the
// historical literal; only the code is ever emitted.
var errNoServer = config.NewCodedError("app_restart_no_server", "server not found in local PID namespace")
