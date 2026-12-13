package agent

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed agent failures. Each sentinel carries a fixed error_code so warn/error
// logs name the exact check instead of unknown_error. Messages stay identical
// to the historical literals; only the code is ever emitted.
var (
	errExplicitOverrideUnavailable = config.NewCodedError("agent_override_unavailable", "explicit model override is unavailable")
	errNoToolsAvailable            = config.NewCodedError("agent_no_tools", "no_tools_available")
	errNamedToolMissing            = config.NewCodedError("agent_tool_missing", "named_tool_missing")
	errRouterUnavailable           = config.NewCodedError("agent_router_unavailable", "model router is unavailable")
	errModelReferenceInvalid       = config.NewCodedError("agent_model_reference_invalid", "explicit model reference is invalid")
	errModelsListUnavailable       = config.NewCodedError("agent_models_unavailable", "models list unavailable")
	errAttachmentNoWorkspace       = config.NewCodedError("agent_attachment_no_workspace", "workspace is unavailable")
	errAttachmentOutsideWorkspace  = config.NewCodedError("agent_attachment_outside", "path escapes the working directory")
	errAttachmentDeniedPath        = config.NewCodedError("agent_attachment_denied", "path is not accessible")
	errAttachmentImageBounds       = config.NewCodedError("agent_attachment_image_bounds", "image size out of bounds")
	errAttachmentMediaBounds       = config.NewCodedError("agent_attachment_media_bounds", "media size out of bounds")
	errAttachmentMediaType         = config.NewCodedError("agent_attachment_media_type", "unsupported media signature")
	errAttachmentFileBounds        = config.NewCodedError("agent_attachment_file_bounds", "file size out of bounds")
	errAttachmentImageType         = config.NewCodedError("agent_attachment_image_type", "unsupported image signature")
	errClientHistory               = config.NewCodedError("agent_client_history", "client history must contain only text")
	errImageURLPath                = config.NewCodedError("agent_image_url", "image_url must be an image path or HTTPS URL")
	errImageURLManaged             = config.NewCodedError("agent_image_url_managed", "image_url must be a managed image path or HTTPS URL")
	errImageLimit                  = config.NewCodedError("agent_image_limit", "at most four logical images can be generated per request; edit an existing generated image using its image_url path or ask for another request")
	errAttachmentsUnproductive     = config.NewCodedError("agent_attachments_unproductive", "tool returned attachments without a productive result")
	errProviderUnknownFmt          = config.NewCodedError("agent_provider_unknown_fmt", "unknown model provider")
	errProviderDown                = config.NewCodedError("agent_provider_down", "model provider is unavailable")
	errNoPrincipal                 = config.NewCodedError("agent_no_principal", "agent request has no authenticated principal")
	errHistoryMode                 = config.NewCodedError("agent_history_mode", "client history requires stateless mode")
	errImageCacheDown              = config.NewCodedError("agent_image_cache", "image cache is unavailable")
	errBadModelImages              = config.NewCodedError("agent_model_images", "tool returned unsupported model images")
	errGatewayAttachments          = config.NewCodedError("agent_gateway_attachments", "attachments are not supported by this gateway")
	errGenerationCount             = config.NewCodedError("agent_generation_count", "generation must return exactly one image")
	errGenerationMeta              = config.NewCodedError("agent_generation_meta", "invalid generated image metadata")
	errPersistImages               = config.NewCodedError("agent_persist_images", "persist generated images: session storage is unavailable")
	errPersistStored               = config.NewCodedError("agent_persist_stored", "persist generated images: session turn was not stored")
)
