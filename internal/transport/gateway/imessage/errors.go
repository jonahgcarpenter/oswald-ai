package imessage

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed iMessage gateway failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errCronBinding     = config.NewCodedError("transport_imessage_cron_binding", "no live chat binding for origin session")
	errGatewayDown     = config.NewCodedError("transport_imessage_unavailable", "imessage gateway is unavailable")
	errAmbiguousReply  = config.NewCodedError("transport_imessage_reply_ambiguous", "ambiguous reply lookup")
	errReplyProvider   = config.NewCodedError("transport_imessage_reply_provider", "reply lookup provider error")
	errAttachGUID      = config.NewCodedError("transport_imessage_attach_guid", "attachment GUID is empty")
	errAttachDownload  = config.NewCodedError("transport_imessage_attach_download", "download BlueBubbles attachment failed")
	errAttachTooLarge  = config.NewCodedError("transport_imessage_attach_limit", "attachment exceeds size limit")
	errAttachEmpty     = config.NewCodedError("transport_imessage_attach_empty", "attachment is empty")
	errAttachSend      = config.NewCodedError("transport_imessage_attach_send", "BlueBubbles attachment send failed")
	errContactQuery    = config.NewCodedError("transport_imessage_contact", "BlueBubbles contact query failed")
	errTypingReq       = config.NewCodedError("transport_imessage_typing", "BlueBubbles typing request failed")
	errSendFailed      = config.NewCodedError("transport_imessage_send", "BlueBubbles send failed")
	errMultipartSend   = config.NewCodedError("transport_imessage_multipart", "BlueBubbles multipart send failed")
	errWebhookList     = config.NewCodedError("transport_imessage_webhook_list", "list BlueBubbles webhooks failed")
	errWebhookLimit    = config.NewCodedError("transport_imessage_webhook_limit", "BlueBubbles webhook list exceeds body limit")
	errWebhookRegister = config.NewCodedError("transport_imessage_webhook_register", "register BlueBubbles webhook failed")
	errReplyStatus     = config.NewCodedError("transport_imessage_reply_status", "reply lookup HTTP status")
)
