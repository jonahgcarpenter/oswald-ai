package video_analyze

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed video-analysis failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errWorkspaceDown  = config.NewCodedError("tool_video_workspace", "video workspace is unavailable")
	errDownloadWS     = config.NewCodedError("tool_video_download_ws", "video download workspace is unavailable")
	errURLInvalid     = config.NewCodedError("tool_video_url", "video URL is unavailable or invalid")
	errFrameWS        = config.NewCodedError("tool_video_frame_ws", "frame workspace is unavailable")
	errStillRedirect  = config.NewCodedError("tool_video_still", "still images belong to vision_analyze")
	errGIFRedirect    = config.NewCodedError("tool_video_gif", "GIFs load their first frame with vision_analyze")
	errAudioRedirect  = config.NewCodedError("tool_video_audio", "audio keeps the terminal recipe — use ffprobe for metadata and ffmpeg to trim or transcode; you cannot listen to audio or transcribe it")
	errStampsRange    = config.NewCodedError("tool_video_stamps", "timestamps must contain 1 to 8 numbers")
	errFramesRange    = config.NewCodedError("tool_video_frames", "frames must be an integer between 1 and 8")
	errDenied         = config.NewCodedError("tool_video_denied", "video read denied by policy")
	errHTTPS          = config.NewCodedError("tool_video_https", "video URL must use HTTPS")
	errNotVideo       = config.NewCodedError("tool_video_not_video", "video URL did not return a video")
	errPathInvalid    = config.NewCodedError("tool_video_path", "video path is unavailable or invalid")
	errNotVideoFile   = config.NewCodedError("tool_video_file_type", "video path is not a video file")
	errDataURL        = config.NewCodedError("tool_video_data_url", "video data URLs are not accepted — use a file path or URL")
	errSourceType     = config.NewCodedError("tool_video_source", "unsupported video source")
	errDownloadLimit  = config.NewCodedError("tool_video_download_limit", "downloaded video exceeds the size limit")
	errCacheLimit     = config.NewCodedError("tool_video_cache_limit", "cached video exceeds the size limit")
	errFrameCache     = config.NewCodedError("tool_video_frame_cache", "frame cache is unavailable")
	errVideoEmpty     = config.NewCodedError("tool_video_empty", "video file is empty")
	errVideoTooLarge  = config.NewCodedError("tool_video_too_large", "video file exceeds the size limit")
	errNotRegular     = config.NewCodedError("tool_video_not_regular", "not a regular file")
	errUnreadable     = config.NewCodedError("tool_video_unreadable", "video is unreadable or has no picture track")
	errAuthRequired   = config.NewCodedError("tool_video_auth", "video analysis requires an image-capable request")
	errBadArgument    = config.NewCodedError("tool_video_argument", "unsupported video analysis argument")
	errSourceShape    = config.NewCodedError("tool_video_source_shape", "source must be a managed media path, absolute workspace video path, or public HTTPS video URL")
	errSourceLimit    = config.NewCodedError("tool_video_source_limit", "source exceeds the URL/path limit")
	errQuestionLength = config.NewCodedError("tool_video_question", "question must contain 1 to 2000 characters")
	errFrameCount     = config.NewCodedError("tool_video_frame_count", "frame extraction produced an unexpected frame count")
	errVideoType      = config.NewCodedError("tool_video_type", "unsupported video file type")
)
