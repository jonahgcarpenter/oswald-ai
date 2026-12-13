package memory

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed domain failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errStoreOwner         = config.NewCodedError("session_store_owner", "invalid profile store owner")
	errStorePrivate       = config.NewCodedError("session_store_private", "profile state directory is not private")
	errStoreOwnership     = config.NewCodedError("session_store_ownership", "profile database ownership mismatch")
	errSessionScope       = config.NewCodedError("session_scope", "invalid active profile session scope")
	errSessionScopeBare   = config.NewCodedError("session_scope_bare", "invalid profile session scope")
	errSessionSource      = config.NewCodedError("session_source", "invalid profile session source")
	errSessionGeneration  = config.NewCodedError("session_generation", "invalid profile session generation")
	errFileSnapshot       = config.NewCodedError("session_file_snapshot", "invalid profile file snapshot")
	errOriginRecord       = config.NewCodedError("session_origin_record", "invalid session origin record")
	errGroupScope         = config.NewCodedError("session_group_scope", "invalid group scope")
	errDeliveryScope      = config.NewCodedError("session_delivery_scope", "invalid profile delivery scope")
	errDeliveryIncomplete = config.NewCodedError("session_delivery_incomplete", "incomplete profile exchange")
	errHistoryBoundary    = config.NewCodedError("session_history_boundary", "invalid profile history boundary")
	errSearchScope        = config.NewCodedError("session_search_scope", "invalid profile search scope")
	errSearchQuery        = config.NewCodedError("session_search_query", "search query is required")
	errSearchWindow       = config.NewCodedError("session_search_window", "invalid profile search window")
	errSessionNotFound    = config.NewCodedError("session_not_found", "session not found in this profile")
	errAnchorRequired     = config.NewCodedError("session_anchor_required", "anchor message is required")
	errAnchorNotFound     = config.NewCodedError("session_anchor_not_found", "anchor message not found in this profile")
	errWindowBoundaries   = config.NewCodedError("session_window_boundaries", "window boundaries not found in session")
	errTranscriptBounds   = config.NewCodedError("session_transcript_bounds", "invalid transcript bounds")
	errModelProvider      = config.NewCodedError("session_model_provider", "invalid profile session model provider")
	errModelName          = config.NewCodedError("session_model_name", "invalid profile session model name")
	errModelPinLimit      = config.NewCodedError("session_model_pin_limit", "profile session model pin exceeds limit")
	errImageVersion       = config.NewCodedError("session_image_version", "invalid profile image version")
	errImageExhausted     = config.NewCodedError("session_image_exhausted", "profile image version exhausted")
	errUsageScope         = config.NewCodedError("session_usage_scope", "invalid profile usage scope")
	errUsageGeneration    = config.NewCodedError("session_usage_generation", "invalid profile usage generation")
	errUsageModel         = config.NewCodedError("session_usage_model", "invalid profile usage model")
	errUsageBillingScope  = config.NewCodedError("session_usage_billing_scope", "invalid profile usage billing scope")
	errUsageTask          = config.NewCodedError("session_usage_task", "invalid profile usage task")
	errUsageCounters      = config.NewCodedError("session_usage_counters", "invalid profile usage counters")
	errDelegationStore    = config.NewCodedError("session_delegation_store", "profile store is unavailable")
	errDelegationScope    = config.NewCodedError("session_delegation_scope", "invalid delegation scope")
	errDelegationState    = config.NewCodedError("session_delegation_state", "invalid delegation state")
)
