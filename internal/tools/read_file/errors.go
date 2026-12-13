package readfile

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed read-file failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errWorkspaceDown     = config.NewCodedError("tool_read_workspace", "workspace is unavailable")
	errDenied            = config.NewCodedError("tool_read_denied", "read denied by policy")
	errPathRequired      = config.NewCodedError("tool_read_path", "path is required")
	errOffsetRange       = config.NewCodedError("tool_read_offset", "offset must be an integer >= 1")
	errLimitRange        = config.NewCodedError("tool_read_limit", "limit must be an integer between 1 and 2000")
	errFileNotFound      = config.NewCodedError("tool_read_not_found", "file not found")
	errFileDown          = config.NewCodedError("tool_read_unavailable", "file is unavailable")
	errDocExtract        = config.NewCodedError("tool_read_docextract", "document extraction failed")
	errVideoRedirect     = config.NewCodedError("tool_read_video", "cannot read video — use video_analyze, which samples frames for you")
	errImageRedirect     = config.NewCodedError("tool_read_image", "cannot read images/binary — use vision_analyze for images")
	errGIFRedirect       = config.NewCodedError("tool_read_gif", "cannot read GIFs — vision_analyze loads the first frame")
	errAudioRedirect     = config.NewCodedError("tool_read_audio", "cannot read audio — use ffprobe for metadata and ffmpeg to trim or transcode; you cannot listen to audio or transcribe it")
	errMustBeInt         = config.NewCodedError("tool_read_integer", "value must be an integer")
	errUnknownArg        = config.NewCodedError("tool_read_argument", "unknown argument")
	errFileSuggest       = config.NewCodedError("tool_read_suggest", "file not found")
	errOffsetRange2      = config.NewCodedError("tool_read_offset_range", "offset exceeds file length")
	errOffsetRangeDetail = config.NewCodedError("tool_read_offset_range", "offset exceeds file length")
)
