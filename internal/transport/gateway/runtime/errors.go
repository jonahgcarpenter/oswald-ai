package runtime

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// errAttachmentsUnsupported carries a fixed error_code so warn/error logs name
// the exact check instead of unknown_error. The message stays identical to the
// historical literal; only the code is ever emitted.
var errAttachmentsUnsupported = config.NewCodedError("transport_runtime_attachments", "attachments are not supported by this gateway")
