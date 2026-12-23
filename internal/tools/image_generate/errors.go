package image_generate

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed image-generation failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errImageURL       = config.NewCodedError("tool_image_url", "image_url must be a public HTTPS URL or an absolute readable image path")
	errSourceInvalid  = config.NewCodedError("tool_image_source_invalid", "source image is invalid or exceeds the input size limit")
	errSourceTooLarge = config.NewCodedError("tool_image_source_large", "source image exceeds the PNG upload size limit")
	errSourceDecode   = config.NewCodedError("tool_image_source_decode", "source image could not be decoded")
	errPromptLength   = config.NewCodedError("tool_image_prompt", "prompt must contain 1 to 2000 characters")
	errSourceURL      = config.NewCodedError("tool_image_source_url", "image_url is unavailable or not readable")
	errAuthRequired   = config.NewCodedError("tool_image_auth", "image generation requires an authenticated request")
	errGenerationFail = config.NewCodedError("tool_image_failed", "image generation failed")
	errEncodeMeta     = config.NewCodedError("tool_image_encode", "encode image result metadata")
	errComfyType      = config.NewCodedError("tool_image_comfy_type", "ComfyUI returned an unsupported image type")
	errAspectRatio    = config.NewCodedError("tool_image_aspect", "aspect_ratio must be landscape, square, or portrait")
	errBadArgument    = config.NewCodedError("tool_image_argument", "unsupported image generation argument")
)
