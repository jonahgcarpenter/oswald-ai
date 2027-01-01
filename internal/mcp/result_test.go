package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/tools/governance"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	gomcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestSafeMCPRequestErrorCategoriesDoNotLeakRemoteText(t *testing.T) {
	for _, test := range []struct {
		err      error
		category string
		code     string
	}{
		{context.Canceled, "category: canceled", "mcp_req_canceled"},
		{context.DeadlineExceeded, "category: timeout", "mcp_req_timeout"},
		{fmt.Errorf("remote secret detail"), "category: transport", "mcp_req_failed"},
		{fmt.Errorf("wrap login: %w", errLoginRequired), "category: auth", "mcp_req_auth"},
		{fmt.Errorf("wrap rejected: %w", errRequestRejected), "category: auth", "mcp_req_auth"},
		{&jsonrpc.Error{Code: codeMissingRequiredClientCapability, Message: "remote secret detail"}, "category: approval", "mcp_req_approval_unsupported"},
		{&jsonrpc.Error{Code: gomcp.CodeURLElicitationRequired, Message: "remote secret detail"}, "category: approval", "mcp_req_approval_unsupported"},
		{&jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "remote secret detail"}, "category: protocol", "mcp_req_protocol"},
		{&jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "remote secret detail"}, "category: server", "mcp_req_rejected"},
		{&jsonrpc.Error{Code: -32000, Message: "remote secret detail"}, "category: server", "mcp_req_rejected"},
	} {
		safe := safeMCPRequestError(test.err)
		got := safe.Error()
		if !strings.Contains(got, test.category) || strings.Contains(got, "remote secret") {
			t.Fatalf("unsafe categorized error: %q", got)
		}
		if coded, ok := config.AsCodedError(safe); !ok || coded.Code != test.code {
			t.Fatalf("error code = %v, want %s", safe, test.code)
		}
	}
}

func TestMCPRequestFailureLogUsesSafeClassification(t *testing.T) {
	var output bytes.Buffer
	log := config.NewLogger(config.LevelDebug)
	log.SetOutput(&output)
	remote := &jsonrpc.Error{Code: codeMissingRequiredClientCapability, Message: "private_remote_prose token=secret", Data: json.RawMessage(`{"detail":"private_payload"}`)}
	safe := safeMCPRequestError(remote)
	logMCPRequestFailure(log, remote, safe)
	line := strings.TrimSpace(output.String())
	if line == "" {
		t.Fatal("missing failure log")
	}
	for _, private := range []string{"private_remote_prose", "private_payload", "token=secret"} {
		if strings.Contains(line, private) {
			t.Fatalf("private value logged: %s", line)
		}
	}
	var record map[string]any
	if err := json.Unmarshal([]byte(line), &record); err != nil {
		t.Fatal(err)
	}
	if record["event"] != "agent.tool.mcp.failed" {
		t.Fatalf("event = %v", record["event"])
	}
	details := logDetails(t, record)
	if details["error_code"] != "mcp_req_approval_unsupported" || details["rpc_code"] != float64(codeMissingRequiredClientCapability) {
		t.Fatalf("details = %#v", details)
	}
}

func TestFlattenToolResultTextStructuredErrorAndEmpty(t *testing.T) {
	text, err := flattenToolResult(&gomcp.CallToolResult{Content: []gomcp.Content{&gomcp.TextContent{Text: " hello "}}})
	if err != nil {
		t.Fatalf("flatten text returned error: %v", err)
	}
	if text.Outcome != governance.OutcomeProductive {
		t.Fatalf("flatten text outcome = %q, want productive", text.Outcome)
	}
	if text.Content != "hello" {
		t.Fatalf("flatten text = %q", text.Content)
	}

	structured, err := flattenToolResult(&gomcp.CallToolResult{StructuredContent: map[string]interface{}{"ok": true}})
	if err != nil {
		t.Fatalf("flatten structured returned error: %v", err)
	}
	if structured.Outcome != governance.OutcomeProductive {
		t.Fatalf("flatten structured outcome = %q, want productive", structured.Outcome)
	}
	if structured.Content != `{"ok":true}` {
		t.Fatalf("flatten structured = %q", structured.Content)
	}

	toolErr, err := flattenToolResult(&gomcp.CallToolResult{IsError: true})
	if err == nil || err.Error() != "MCP tool reported failure (category: remote_tool). Review the arguments before retrying" || toolErr.Content != "" || toolErr.Outcome != "" {
		t.Fatalf("flatten error result = %+v, %v", toolErr, err)
	}
	remoteErr, err := flattenToolResult(&gomcp.CallToolResult{IsError: true, Content: []gomcp.Content{&gomcp.TextContent{Text: `{"success":false,"error":{"code":"BPS_ACKNOWLEDGMENT_REQUIRED"}}`}}})
	if err != nil {
		t.Fatalf("flatten remote error returned error: %v", err)
	}
	if remoteErr.Content != `{"success":false,"error":{"code":"BPS_ACKNOWLEDGMENT_REQUIRED"}}` || remoteErr.Outcome != governance.OutcomeUnproductive || remoteErr.ReasonCode != remoteToolErrorReason {
		t.Fatalf("flatten remote error result = %+v", remoteErr)
	}

	empty, err := flattenToolResult(&gomcp.CallToolResult{})
	if err != nil {
		t.Fatalf("flatten empty returned error: %v", err)
	}
	if empty.Outcome != governance.OutcomeUnproductive {
		t.Fatalf("flatten empty outcome = %q, want unproductive", empty.Outcome)
	}
	if empty.Content != "MCP tool returned no content." {
		t.Fatalf("flatten empty = %q", empty.Content)
	}

	if _, err := flattenToolResult(nil); err == nil || !strings.Contains(err.Error(), "category: result_format") {
		t.Fatal("flatten nil result returned nil error")
	}
}

func TestFlattenToolResultTruncatesLongText(t *testing.T) {
	text, err := flattenToolResult(&gomcp.CallToolResult{Content: []gomcp.Content{&gomcp.TextContent{Text: strings.Repeat("x", maxToolResultChars+10)}}})
	if err != nil {
		t.Fatalf("flatten long text returned error: %v", err)
	}
	if text.Outcome != governance.OutcomeProductive {
		t.Fatalf("flatten long text outcome = %q, want productive", text.Outcome)
	}
	if len([]rune(text.Content)) > maxToolResultChars {
		t.Fatalf("truncated length = %d", len([]rune(text.Content)))
	}
	if !strings.HasSuffix(text.Content, "…[truncated]") {
		t.Fatalf("truncation marker missing")
	}
}

func TestFlattenToolResultTruncatesLongErrorText(t *testing.T) {
	text, err := flattenToolResult(&gomcp.CallToolResult{IsError: true, Content: []gomcp.Content{&gomcp.TextContent{Text: strings.Repeat("e", maxToolResultChars+10)}}})
	if err != nil {
		t.Fatalf("flatten long error returned error: %v", err)
	}
	if text.Outcome != governance.OutcomeUnproductive || text.ReasonCode != remoteToolErrorReason {
		t.Fatalf("flatten long error = %+v", text)
	}
	if len([]rune(text.Content)) > maxToolResultChars || !strings.HasSuffix(text.Content, "…[truncated]") {
		t.Fatalf("truncated error length = %d", len([]rune(text.Content)))
	}
}
