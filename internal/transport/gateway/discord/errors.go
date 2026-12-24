package discord

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed Discord gateway failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errOutboundCapacity = config.NewCodedError("transport_discord_capacity", "discord outbound capacity unavailable")
	errGatewayDown      = config.NewCodedError("transport_discord_unavailable", "discord gateway is unavailable")
	errCronBinding      = config.NewCodedError("transport_discord_cron_binding", "no live channel binding for origin session")
	errReactionTarget   = config.NewCodedError("transport_discord_reaction_target", "discord reaction target is missing")
	errReactionFailed   = config.NewCodedError("transport_discord_reaction_failed", "discord completion reaction failed")
	errResumeState      = config.NewCodedError("transport_discord_resume", "resume state unavailable")
	errDMNoUser         = config.NewCodedError("transport_discord_dm_user", "discord DM origin session has no user ID")
	errDMNoChannel      = config.NewCodedError("transport_discord_dm_channel", "discord DM channel lookup returned no channel ID")
)
