package vision_analyze

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed vision-analysis failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errImageEmpty     = config.NewCodedError("tool_vision_empty", "workspace image is empty")
	errImageTooLarge  = config.NewCodedError("tool_vision_too_large", "workspace image exceeds the size limit")
	errImageType      = config.NewCodedError("tool_vision_type", "unsupported workspace image type")
	errDataURLType    = config.NewCodedError("tool_vision_data_url_type", "unsupported image data URL type")
	errRegionShape    = config.NewCodedError("tool_vision_region_shape", "region must have positive width and height")
	errRegionCount    = config.NewCodedError("tool_vision_region_count", "region must contain exactly four integers")
	errRegionRange    = config.NewCodedError("tool_vision_region_range", "region coordinates must be integers between 0 and 8192")
	errNotRegular     = config.NewCodedError("tool_vision_not_regular", "not a regular file")
	errDataURLInvalid = config.NewCodedError("tool_vision_data_url", "invalid image data URL")
	errDataURLBase64  = config.NewCodedError("tool_vision_base64", "image data URL must use base64")
	errDataURLLimit   = config.NewCodedError("tool_vision_data_limit", "data URL exceeds the image size limit")
	errDenied         = config.NewCodedError("tool_vision_denied", "vision read denied by policy")
	errAuthRequired   = config.NewCodedError("tool_vision_auth", "vision analysis requires an authenticated image-capable request")
	errBadArgument    = config.NewCodedError("tool_vision_argument", "unsupported vision analysis argument")
	errQuestionLength = config.NewCodedError("tool_vision_question", "question must contain 1 to 2000 characters")
	errImageURL       = config.NewCodedError("tool_vision_url", "image_url must be a public URL, managed image path, absolute workspace image path, or base64 data URL")
	errSourceDown     = config.NewCodedError("tool_vision_source", "image_url is unavailable or invalid")
	errSourceType     = config.NewCodedError("tool_vision_source_type", "unsupported image source")
	errSourceLimit    = config.NewCodedError("tool_vision_source_limit", "image_url exceeds the URL/path limit")
)
