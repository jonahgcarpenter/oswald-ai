package docache

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed document-cache failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errCachePrivate   = config.NewCodedError("transport_docache_private", "document cache directory is not private")
	errCacheRoot      = config.NewCodedError("transport_docache_root", "document cache root is empty")
	errCacheUser      = config.NewCodedError("transport_docache_user", "invalid user ID")
	errCacheProfile   = config.NewCodedError("transport_docache_profile", "document cache profile mismatch")
	errCacheSize      = config.NewCodedError("transport_docache_size", "file size out of bounds")
	errCacheMediaType = config.NewCodedError("transport_docache_media_type", "unsupported media type")
	errCacheDocType   = config.NewCodedError("transport_docache_doc_type", "unsupported document type")
	errCachePath      = config.NewCodedError("transport_docache_path", "path is not a user cache file")
	errCacheExpired   = config.NewCodedError("transport_docache_expired", "unsafe or expired document")
	errCacheInvalid   = config.NewCodedError("transport_docache_invalid", "invalid cached document")
)
