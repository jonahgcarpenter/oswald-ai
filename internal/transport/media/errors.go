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
)
