package memory

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed turn-validation failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errTurnArtifacts           = config.NewCodedError("session_turn_artifacts", "unsupported profile turn artifacts")
	errTurnText                = config.NewCodedError("session_turn_text", "invalid profile exchange text")
	errTurnPressure            = config.NewCodedError("session_turn_pressure", "invalid profile exchange pressure")
	errTurnFinishReason        = config.NewCodedError("session_turn_finish_reason", "invalid profile exchange finish reason")
	errTurnAgentStopReason     = config.NewCodedError("session_turn_agent_stop_reason", "invalid profile exchange agent stop reason")
	errTurnReasoning           = config.NewCodedError("session_turn_reasoning", "invalid profile exchange reasoning")
	errTurnTokenCount          = config.NewCodedError("session_turn_token_count", "invalid profile exchange token count")
	errTurnPlatformMessageID   = config.NewCodedError("session_turn_platform_message_id", "invalid profile exchange platform message id")
	errTurnModel               = config.NewCodedError("session_turn_model", "invalid profile exchange model")
	errTurnBillingScope        = config.NewCodedError("session_turn_billing_scope", "invalid profile exchange billing scope")
	errTurnModelConfig         = config.NewCodedError("session_turn_model_config", "invalid profile exchange model config")
	errTurnChatIdentity        = config.NewCodedError("session_turn_chat_identity", "invalid profile exchange chat identity")
	errTurnChatType            = config.NewCodedError("session_turn_chat_type", "invalid profile exchange chat type")
	errTurnChatDisplayName     = config.NewCodedError("session_turn_chat_display_name", "invalid profile exchange chat display name")
	errTurnPlatform            = config.NewCodedError("session_turn_platform", "invalid profile exchange platform")
	errTurnTransportProfile    = config.NewCodedError("session_turn_transport_profile", "invalid profile exchange transport profile")
	errTurnPlatformUserID      = config.NewCodedError("session_turn_platform_user_id", "invalid profile exchange platform user id")
	errTurnPlatformDisplayName = config.NewCodedError("session_turn_platform_display_name", "invalid profile exchange platform display name")
	errTurnSystemPromptHash    = config.NewCodedError("session_turn_system_prompt_hash", "invalid profile exchange system prompt hash")
	errTurnSystemPromptText    = config.NewCodedError("session_turn_system_prompt_text", "invalid profile exchange system prompt text")
	errTurnActivity            = config.NewCodedError("session_turn_activity", "invalid profile exchange activity description")
	errTurnToolContent         = config.NewCodedError("session_turn_tool_content", "invalid profile exchange tool content")
	errTurnToolResult          = config.NewCodedError("session_turn_tool_result", "invalid profile exchange tool result")
	errTurnTools               = config.NewCodedError("session_turn_tools", "too many profile exchange tools")
	errTurnToolName            = config.NewCodedError("session_turn_tool_name", "invalid profile exchange tool name")
	errTurnImage               = config.NewCodedError("session_turn_image", "invalid profile image")
	errTurnMetadataSize        = config.NewCodedError("session_turn_metadata_size", "profile exchange metadata exceeds limit")
	errTurnMetadata            = config.NewCodedError("session_turn_metadata", "invalid profile exchange metadata")
)
