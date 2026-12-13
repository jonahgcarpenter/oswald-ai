package openai

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// errAlreadySent carries a fixed error_code so warn/error logs name the exact
// check instead of unknown_error. The message stays identical to the
// historical literal; only the code is ever emitted.
var (
	errOpenAIHost = config.NewCodedError("transport_openai_host", "openai host must be 127.0.0.1 or 0.0.0.0")
	errOpenAIPort = config.NewCodedError("transport_openai_port", "openai port must be an integer from 1 through 65535")
	errOpenAIDeps = config.NewCodedError("transport_openai_deps", "openai gateway dependencies are incomplete")

	errAlreadySent = config.NewCodedError("transport_openai_already_sent", "response already sent")
)
