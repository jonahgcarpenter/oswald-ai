package media

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed vision-normalization failures. Each sentinel carries a fixed
// error_code so warn/error logs name the exact check instead of
// unknown_error. Messages stay identical to the historical literals; only the
// code is ever emitted.
var (
	errVisionByteLimit  = config.NewCodedError("transport_media_vision_bytes", "vision image exceeds the source byte limit")
	errVisionDimensions = config.NewCodedError("transport_media_vision_dimensions", "vision image has unsupported dimensions")
	errVisionType       = config.NewCodedError("transport_media_vision_type", "vision image type is unsupported or mismatched")
	errVisionDecode     = config.NewCodedError("transport_media_vision_decode", "vision image could not be decoded")
	errVisionRegion     = config.NewCodedError("transport_media_vision_region", "region must be a nonempty rectangle within the source image")
	errAttachNameReq    = config.NewCodedError("transport_media_name_required", "attachment filename is required")
	errAttachNameSpace  = config.NewCodedError("transport_media_name_space", "attachment filename has leading or trailing whitespace")
	errAttachNameBase   = config.NewCodedError("transport_media_name_base", "attachment filename must be a base name")
	errAttachNameLong   = config.NewCodedError("transport_media_name_long", "attachment filename exceeds 255 bytes")
	errAttachNameCtrl   = config.NewCodedError("transport_media_name_control", "attachment filename contains control characters")
	errAttachMIME       = config.NewCodedError("transport_media_mime", "attachment MIME type is invalid")
	errAttachData       = config.NewCodedError("transport_media_data", "attachment data is required")
	errAttachSize       = config.NewCodedError("transport_media_size", "attachment exceeds the size limit")
	errAttachCount      = config.NewCodedError("transport_media_count", "response exceeds the attachment limit")
	errAttachDup        = config.NewCodedError("transport_media_dup", "response contains duplicate filename")
	errAttachTotal      = config.NewCodedError("transport_media_total", "response attachments exceed total size limit")
	errMediaSize        = config.NewCodedError("transport_media_media_size", "media size out of bounds")
	errMediaType        = config.NewCodedError("transport_media_media_type", "unsupported media type")
	errDocSize          = config.NewCodedError("transport_media_doc_size", "attachment size out of bounds")
	errImageEmpty       = config.NewCodedError("transport_media_image_empty", "image payload is empty")
	errImageSize        = config.NewCodedError("transport_media_image_size", "image payload exceeds the size limit")
	errImageFormat      = config.NewCodedError("transport_media_image_format", "unsupported or unknown image format")
	errImageDims        = config.NewCodedError("transport_media_image_dims", "image payload has invalid dimensions")
	errImageScale       = config.NewCodedError("transport_media_image_scale", "image scale must be greater than 0 and at most 1")
	errImageMin         = config.NewCodedError("transport_media_image_min", "normalized image exceeds size limit at minimum dimensions")
	errDocSize2         = config.NewCodedError("transport_media_document_size", "document size out of bounds")
	errDocMediaType     = config.NewCodedError("transport_media_document_media_type", "unsupported document media type")
	errDocType          = config.NewCodedError("transport_media_document_type", "unsupported document type")
)
