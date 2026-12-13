package discord

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed Discord attachment/stream failures. Each sentinel carries a fixed
// error_code so warn/error logs name the exact check instead of
// unknown_error. Only the code is ever emitted; the historical message text is
// preserved verbatim as a prefix.
var (
	errDocURLEmpty    = config.NewCodedError("transport_discord_doc_url", "document URL is empty")
	errDocDownload    = config.NewCodedError("transport_discord_doc_download", "download document: unexpected status")
	errDocTooLarge    = config.NewCodedError("transport_discord_doc_limit", "document exceeds size limit")
	errDocEmpty       = config.NewCodedError("transport_discord_doc_empty", "document is empty")
	errMediaURLEmpty  = config.NewCodedError("transport_discord_media_url", "media URL is empty")
	errMediaDownload  = config.NewCodedError("transport_discord_media_download", "download media: unexpected status")
	errMediaTooLarge  = config.NewCodedError("transport_discord_media_limit", "media exceeds size limit")
	errMediaEmpty     = config.NewCodedError("transport_discord_media_empty", "media is empty")
	errCacheDown      = config.NewCodedError("transport_discord_cache", "media cache unavailable")
	errAttachDownload = config.NewCodedError("transport_discord_attach_download", "download attachment: unexpected status")
	errAttachTooLarge = config.NewCodedError("transport_discord_attach_limit", "attachment exceeds size limit")
	errStreamCount    = config.NewCodedError("transport_discord_stream_count", "streamed attachment count exceeds final attachment count")
	errStatusCode     = config.NewCodedError("transport_discord_status", "unexpected status code")
	errRetries        = config.NewCodedError("transport_discord_retries", "discord request exhausted retries")
)
