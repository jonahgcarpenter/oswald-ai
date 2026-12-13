package memory

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed memory-tool failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error. Messages stay
// identical to the historical literals; only the code is ever emitted.
var (
	errUnknownField  = config.NewCodedError("tool_memory_field", "memory: unknown operation field")
	errReplaceShape  = config.NewCodedError("tool_memory_replace", "memory: replace requires old_text and content or new_text")
	errRemoveShape   = config.NewCodedError("tool_memory_remove", "memory: remove requires old_text only")
	errTextType      = config.NewCodedError("tool_memory_text", "memory: operation text must be a string")
	errActionInvalid = config.NewCodedError("tool_memory_action", "memory: invalid action")
	errAddShape      = config.NewCodedError("tool_memory_add", "memory: add requires content only")
	errActionShape   = config.NewCodedError("tool_memory_action_shape", "memory: action must be add, replace or remove")
	errTargetShape   = config.NewCodedError("tool_memory_target", "memory: target must be user or memory")
	errStoreDown     = config.NewCodedError("tool_memory_store", "memory: store unavailable")
	errMixedOps      = config.NewCodedError("tool_memory_mixed", "memory: operations cannot be combined with single-operation fields")
	errOpsInvalid    = config.NewCodedError("tool_memory_ops", "memory: invalid operations")
	errOpInvalid     = config.NewCodedError("tool_memory_op", "memory: invalid operation")
	errAuthRequired  = config.NewCodedError("tool_memory_auth", "memory: authenticated principal required")
)
