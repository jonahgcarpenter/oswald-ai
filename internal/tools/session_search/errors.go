package session_search

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed session-search failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errBoundaryUnsupported = config.NewCodedError("tool_search_boundary", "unsupported boundary")
	errBoundaryEmpty       = config.NewCodedError("tool_search_boundary_empty", "empty boundary")
	errExcludeLimit        = config.NewCodedError("tool_search_exclude_limit", "session_search: too many exclude_session_ids")
	errSortShape           = config.NewCodedError("tool_search_sort", "session_search: sort must be newest or oldest")
	errQueryBlank          = config.NewCodedError("tool_search_query", "session_search: query must not be blank")
	errExcludeType         = config.NewCodedError("tool_search_exclude_type", "session_search: exclude_session_ids must be an array")
	errExcludeEntry        = config.NewCodedError("tool_search_exclude_entry", "session_search: exclude_session_ids must be nonempty strings")
	errDetailShape         = config.NewCodedError("tool_search_detail", "session_search: detail must be adaptive or full")
	errAfterBefore         = config.NewCodedError("tool_search_after_before", "session_search: after must precede before")
	errQueryXorID          = config.NewCodedError("tool_search_xor", "session_search: use either query or session_id, not both")
	errScrollLineage       = config.NewCodedError("tool_search_scroll_lineage", "session_search: scroll rejected: anchor lives in the current session lineage (already in your active context)")
	errReadLineage         = config.NewCodedError("tool_search_read_lineage", "session_search: read rejected: session is the current lineage (already in your active context)")
	errStoreDown           = config.NewCodedError("tool_search_store", "session_search: profile store unavailable")
	errAuthRequired        = config.NewCodedError("tool_search_auth", "session_search: authenticated principal required")
	errAroundNeedsID       = config.NewCodedError("tool_search_around", "session_search: around_message_id requires session_id")
	errSessionBlank        = config.NewCodedError("tool_search_session_blank", "session_search: session_id must not be blank")
	errRoleFilter          = config.NewCodedError("tool_search_role", "session_search: role_filter must contain user, assistant, or tool")
	errGroupNotFound       = config.NewCodedError("tool_search_group", "session_search: session not found in this group")
	errSessionNotFound     = config.NewCodedError("tool_search_missing", "session_search: session not found")
	errMustBeInt           = config.NewCodedError("tool_search_integer", "value must be an integer")
	errMustBeString        = config.NewCodedError("tool_search_string", "value must be a string")
	errMustBeBool          = config.NewCodedError("tool_search_boolean", "value must be a boolean")
	errUnknownArg          = config.NewCodedError("tool_search_argument", "unknown argument")
	errReasoningScope      = config.NewCodedError("tool_search_reasoning_scope", "message_id requires session_id and conflicts with query, around_message_id, window, and role_filter")
	errReasoningMissing    = config.NewCodedError("tool_search_reasoning_missing", "assistant reasoning not found for message")
	errReasoningOffset     = config.NewCodedError("tool_search_reasoning_offset", "reasoning_offset must be non-negative")
	errAfterValue          = config.NewCodedError("tool_search_after", "invalid after value")
	errBeforeValue         = config.NewCodedError("tool_search_before", "invalid before value")
	errAnchorMissing       = config.NewCodedError("tool_search_anchor_missing", "session_search: anchor message not found")
)
