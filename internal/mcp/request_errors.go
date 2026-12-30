package mcp

import (
	"context"
	"errors"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	gomcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

// codeMissingRequiredClientCapability is Google Workspace MCP's JSON-RPC
// error when a tool call needs form elicitation the client did not declare.
const codeMissingRequiredClientCapability = -32021

// safeMCPRequestError classifies a CallTool failure without exposing the
// remote error text. Context wins over protocol codes so cancellation and
// deadlines keep their dedicated retry guidance.
func safeMCPRequestError(err error) error {
	switch {
	case errors.Is(err, context.Canceled):
		return errReqCanceled
	case errors.Is(err, context.DeadlineExceeded):
		return errReqTimeout
	case errors.Is(err, errReqApprovalUnsupported):
		return errReqApprovalUnsupported
	case errors.Is(err, errReqApprovalPending):
		return errReqApprovalPending
	case errors.Is(err, errReqApprovalTimeout):
		return errReqApprovalTimeout
	case errors.Is(err, errReqApprovalCanceled):
		return errReqApprovalCanceled
	case errors.Is(err, errReqProtocol):
		return errReqProtocol
	case errors.Is(err, errReqRejected):
		return errReqRejected
	case errors.Is(err, errLoginRequired), errors.Is(err, errRequestRejected):
		return errReqAuth
	}
	var rpcErr *jsonrpc.Error
	if errors.As(err, &rpcErr) && rpcErr != nil {
		switch rpcErr.Code {
		case codeMissingRequiredClientCapability, gomcp.CodeURLElicitationRequired:
			return errReqApprovalUnsupported
		case jsonrpc.CodeParseError, jsonrpc.CodeInvalidRequest, jsonrpc.CodeMethodNotFound, jsonrpc.CodeInvalidParams, gomcp.CodeHeaderMismatch:
			return errReqProtocol
		default:
			return errReqRejected
		}
	}
	return errReqFailed
}

// mcpRPCErrorCode returns the server's numeric JSON-RPC error code for safe
// diagnostics. It is never the remote message.
func mcpRPCErrorCode(err error) (int64, bool) {
	var rpcErr *jsonrpc.Error
	if errors.As(err, &rpcErr) && rpcErr != nil {
		return rpcErr.Code, true
	}
	return 0, false
}

// logMCPRequestFailure records a fixed event with only the classified error
// code and numeric RPC code. Raw remote messages and tool arguments never
// reach the log.
func logMCPRequestFailure(log *config.Logger, err, safe error) {
	if log == nil {
		return
	}
	fields := []config.Field{config.F("status", "degraded"), config.ErrorField(safe)}
	if code, ok := mcpRPCErrorCode(err); ok {
		fields = append(fields, config.F("rpc_code", code))
	}
	log.Warn("agent.tool.mcp.failed", "MCP tool execution failed", fields...)
}
