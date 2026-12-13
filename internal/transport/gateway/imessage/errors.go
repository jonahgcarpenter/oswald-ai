package imessage

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed iMessage gateway failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errCronBinding    = config.NewCodedError("transport_imessage_cron_binding", "no live chat binding for origin session")
	errGatewayDown    = config.NewCodedError("transport_imessage_unavailable", "imessage gateway is unavailable")
	errAmbiguousReply = config.NewCodedError("transport_imessage_reply_ambiguous", "ambiguous reply lookup")
	errReplyProvider  = config.NewCodedError("transport_imessage_reply_provider", "reply lookup provider error")
)
