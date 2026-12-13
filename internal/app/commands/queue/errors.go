package queue

import (
	"context"
	"errors"

	"github.com/jonahgcarpenter/oswald-ai/internal/broker"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

var errUnavailable = config.NewCodedError("app_queue_unavailable", "queue command is unavailable")

func queueReason(err error) string {
	switch {
	case errors.Is(err, broker.ErrQueueFull):
		return "queue_full"
	case errors.Is(err, broker.ErrShuttingDown):
		return "shutting_down"
	case errors.Is(err, broker.ErrAgentWorkCanceled):
		return "request_canceled"
	case errors.Is(err, context.Canceled):
		return "request_canceled"
	default:
		return "operation_failed"
	}
}
