package broker

import (
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Typed broker failures. Each sentinel carries a fixed error_code so warn/error
// logs name the exact check instead of unknown_error. Messages stay identical
// to the historical literals; only the code is ever emitted.
// errors.Is matching keeps working: these are the same pointers.
var (
	// ErrQueueFull indicates that the broker has reached its global work limit.
	ErrQueueFull = config.NewCodedError("broker_queue_full", "broker queue full")
	// ErrShuttingDown indicates that the broker no longer accepts new work.
	ErrShuttingDown = config.NewCodedError("broker_shutting_down", "broker is shutting down")
	// ErrAgentWorkCanceled indicates that a stop command canceled foreground agent work.
	ErrAgentWorkCanceled = config.NewCodedError("broker_work_canceled", "agent work canceled")
	// errCanonicalUser rejects lane operations without a canonical user ID.
	errCanonicalUser = config.NewCodedError("broker_fence_user", "broker exclusive operation requires a canonical user ID")
	// errLaneOp rejects empty lane operations.
	errLaneOp = config.NewCodedError("broker_fence_op", "broker lane operation is required")
)
