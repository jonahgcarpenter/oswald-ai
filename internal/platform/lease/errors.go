package lease

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// errHeartbeatDuration carries a fixed error_code so warn/error logs name the
// exact check instead of unknown_error. The message stays identical to the
// historical literal; only the code is ever emitted.
var errHeartbeatDuration = config.NewCodedError("lease_heartbeat_duration", "lease heartbeat requires a positive duration")
