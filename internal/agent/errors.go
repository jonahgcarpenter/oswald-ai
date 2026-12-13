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
)
