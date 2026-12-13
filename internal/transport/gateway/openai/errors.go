package openai

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// errAlreadySent carries a fixed error_code so warn/error logs name the exact
// check instead of unknown_error. The message stays identical to the
// historical literal; only the code is ever emitted.
var errAlreadySent = config.NewCodedError("transport_openai_already_sent", "response already sent")
