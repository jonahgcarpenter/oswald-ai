package imagecache

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed image/media-cache failures. Each sentinel carries a fixed error_code
// so warn/error logs name the exact check instead of unknown_error. Messages
// stay identical to the historical literals; only the code is ever emitted.
var (
	errCachePrivate     = config.NewCodedError("transport_imagecache_private", "image cache directory is not private")
	errCacheRoot        = config.NewCodedError("transport_imagecache_root", "image cache root is empty")
	errCacheUser        = config.NewCodedError("transport_imagecache_user", "invalid user ID")
	errCacheProfile     = config.NewCodedError("transport_imagecache_profile", "image cache profile mismatch")
	errCacheSize        = config.NewCodedError("transport_imagecache_size", "image size out of bounds")
	errCacheSignature   = config.NewCodedError("transport_imagecache_signature", "unsupported image signature")
	errCacheMIME        = config.NewCodedError("transport_imagecache_mime", "image MIME mismatch")
	errCacheDimensions  = config.NewCodedError("transport_imagecache_dimensions", "invalid image dimensions or encoding")
	errCacheAsset       = config.NewCodedError("transport_imagecache_asset", "invalid asset ID")
	errCacheUnsafe      = config.NewCodedError("transport_imagecache_unsafe", "unsafe cached asset")
	errCachePath        = config.NewCodedError("transport_imagecache_path", "path is not a user cache image")
	errCacheExpired     = config.NewCodedError("transport_imagecache_expired", "unsafe or expired image")
	errCacheInvalid     = config.NewCodedError("transport_imagecache_invalid", "invalid cached image")
	errImageURL         = config.NewCodedError("transport_imagecache_url", "invalid image URL")
	errImageURLPort     = config.NewCodedError("transport_imagecache_url_port", "invalid image URL port")
	errVideoURL         = config.NewCodedError("transport_imagecache_video_url", "invalid video URL")
	errVideoURLPort     = config.NewCodedError("transport_imagecache_video_url_port", "invalid video URL port")
	errVideoResolve     = config.NewCodedError("transport_imagecache_video_resolve", "video hostname resolution failed")
	errVideoDestination = config.NewCodedError("transport_imagecache_video_destination", "video destination is not public")
	errVideoRedirects   = config.NewCodedError("transport_imagecache_video_redirects", "too many video redirects")
	errVideoHTTPS       = config.NewCodedError("transport_imagecache_video_https", "video redirect requires HTTPS")
	errVideoDownload    = config.NewCodedError("transport_imagecache_video_download", "video download rejected")
	errVideoNotVideo    = config.NewCodedError("transport_imagecache_video_not_video", "video download did not return a video")
	errImageResolve     = config.NewCodedError("transport_imagecache_image_resolve", "image hostname resolution failed")
	errImageDestination = config.NewCodedError("transport_imagecache_image_destination", "image destination is not public")
	errImageRedirects   = config.NewCodedError("transport_imagecache_image_redirects", "too many image redirects")
	errImageHTTPS       = config.NewCodedError("transport_imagecache_image_https", "image redirect requires HTTPS")
	errImageDowngrade   = config.NewCodedError("transport_imagecache_image_downgrade", "image redirect cannot downgrade HTTPS")
	errImageDownload    = config.NewCodedError("transport_imagecache_image_download", "image download rejected")
)
