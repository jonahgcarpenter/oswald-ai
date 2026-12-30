package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/identity"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/requestctx"
	gomcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

func elicitationPrincipal(gateway string) identity.Principal {
	if gateway == "openai" {
		return identity.Principal{CanonicalUserID: "alice", Gateway: gateway, ExternalID: identity.LocalOpenAIIdentifier, Assurance: identity.AssuranceLocalLoopback}
	}
	return identity.Principal{CanonicalUserID: "alice", Gateway: gateway, ExternalID: "alice", Assurance: identity.AssuranceDiscordGateway}
}

func elicitationParams() *gomcp.ElicitParams {
	return &gomcp.ElicitParams{
		Mode:    "form",
		Message: "Allow sending email to alice@example.com?",
		RequestedSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"approval_choice": map[string]any{
					"type":      "string",
					"title":     "Approve send?",
					"enum":      []string{"ALLOW_ONCE", "DENY_ONCE"},
					"enumNames": []string{"Allow once", "Don't allow"},
				},
			},
			"required": []string{"approval_choice"},
		},
	}
}

func TestParseElicitationFormAndReply(t *testing.T) {
	parsed, err := parseElicitationForm(elicitationParams())
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Fields) != 1 || parsed.Fields[0].Name != "approval_choice" || len(parsed.Fields[0].EnumNames) != 2 {
		t.Fatalf("parsed form = %+v", parsed)
	}
	for _, test := range []struct {
		reply string
		value string
		ok    bool
	}{
		{"A", "ALLOW_ONCE", true},
		{"b", "DENY_ONCE", true},
		{"Allow once", "ALLOW_ONCE", true},
		{"DENY_ONCE", "DENY_ONCE", true},
		{"C", "", false},
	} {
		result, ok := parseElicitationReply(parsed.Fields[0], test.reply)
		if ok != test.ok || (ok && fmt.Sprint(result.Value) != test.value) {
			t.Fatalf("reply %q => %+v, ok=%t", test.reply, result, ok)
		}
	}
	if result, ok := parseElicitationReply(parsed.Fields[0], "cancel"); !ok || result.Action != "cancel" {
		t.Fatalf("cancel => %+v ok=%t", result, ok)
	}

	for _, test := range []struct {
		name string
		edit func(*gomcp.ElicitParams)
	}{
		{"url mode", func(p *gomcp.ElicitParams) { p.Mode = "url"; p.URL = "https://example.com" }},
		{"empty message", func(p *gomcp.ElicitParams) { p.Message = " " }},
		{"no fields", func(p *gomcp.ElicitParams) {
			p.RequestedSchema = map[string]any{"type": "object", "properties": map[string]any{}}
		}},
		{"array field", func(p *gomcp.ElicitParams) {
			p.RequestedSchema = map[string]any{"type": "object", "properties": map[string]any{"items": map[string]any{"type": "array"}}}
		}},
		{"too many enum values", func(p *gomcp.ElicitParams) {
			p.RequestedSchema = map[string]any{"type": "object", "properties": map[string]any{"choice": map[string]any{
				"type": "string",
				"enum": []string{"a", "b", "c", "d", "e", "f", "g", "h", "i"},
			}}}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			params := elicitationParams()
			test.edit(params)
			if _, err := parseElicitationForm(params); err == nil {
				t.Fatal("expected rejection")
			}
		})
	}
}

func TestElicitationPendingSingleFlightFulfillExpireDeny(t *testing.T) {
	ResetElicitations()
	defer ResetElicitations()
	answer := make(chan ElicitationAnswer, 1)
	pending := ElicitationPending{Profile: "alice", SessionKey: "session-1", Fields: []ElicitationField{{Name: "approval_choice"}}, Answer: answer}
	if !RequestElicitation(pending) {
		t.Fatal("first request rejected")
	}
	if RequestElicitation(pending) {
		t.Fatal("duplicate request accepted")
	}
	if !HasElicitation("alice", "session-1") || HasElicitation("alice", "other") {
		t.Fatal("pending ownership wrong")
	}
	if !FulfillElicitation("alice", "session-1", "A") {
		t.Fatal("fulfill rejected")
	}
	if got := <-answer; got.Text != "A" {
		t.Fatalf("answer = %q", got.Text)
	}
	if FulfillElicitation("alice", "other", "A") {
		t.Fatal("foreign session fulfilled")
	}
	if _, ok := TakeElicitation("alice", "session-1"); !ok {
		t.Fatal("take failed")
	}
	if FulfillElicitation("alice", "session-1", "late") {
		t.Fatal("late answer accepted after take")
	}

	oldWindow := ElicitationWindow
	ElicitationWindow = 20 * time.Millisecond
	defer func() { ElicitationWindow = oldWindow }()
	expiring := make(chan ElicitationAnswer, 1)
	if !RequestElicitation(ElicitationPending{Profile: "alice", SessionKey: "expiring", Answer: expiring}) {
		t.Fatal("expiring request rejected")
	}
	time.Sleep(40 * time.Millisecond)
	if FulfillElicitation("alice", "expiring", "A") {
		t.Fatal("expired ask fulfilled")
	}

	ElicitationWindow = oldWindow
	deny := make(chan ElicitationAnswer, 1)
	if !RequestElicitation(ElicitationPending{Profile: "alice", SessionKey: "deny", Answer: deny}) {
		t.Fatal("deny request rejected")
	}
	if !DenyElicitationSession("alice", "deny") {
		t.Fatal("deny failed")
	}
	if _, ok := <-deny; ok {
		t.Fatal("deny did not close answer channel")
	}
}

func TestElicitationAskAcceptDeclineCancelNonInteractiveAndTimeout(t *testing.T) {
	ResetElicitations()
	defer ResetElicitations()
	req := &gomcp.ElicitRequest{Params: elicitationParams()}
	base := func(gateway string, reply string, notices *[]ElicitationNotice) context.Context {
		ctx := context.Background()
		ctx = requestctx.WithPrincipal(ctx, elicitationPrincipal(gateway))
		ctx = requestctx.WithMetadata(ctx, requestctx.Metadata{RequestID: "req-1", SessionID: "session-1"})
		return WithElicitationNotifier(ctx, func(notice ElicitationNotice) error {
			*notices = append(*notices, notice)
			if notice.Expired || notice.Field == nil || reply == "" {
				return nil
			}
			if !FulfillElicitation("alice", "session-1", reply) {
				return errors.New("no pending ask")
			}
			return nil
		})
	}
	var notices []ElicitationNotice
	result, err := handleElicitationAsk(base("discord", "A", &notices), req, nil)
	if err != nil || result.Action != "accept" || result.Content["approval_choice"] != "ALLOW_ONCE" {
		t.Fatalf("accept = %+v, %v", result, err)
	}
	if len(notices) != 1 || notices[0].Field == nil || notices[0].Message == "" {
		t.Fatalf("notices = %+v", notices)
	}
	if text := RenderElicitationNotice(notices[0]); !strings.Contains(text, "Allow once") || !strings.Contains(text, "alice@example.com") {
		t.Fatalf("rendered = %q", text)
	}

	notices = nil
	result, err = handleElicitationAsk(base("discord", "B", &notices), req, nil)
	if err != nil || result.Action != "accept" || result.Content["approval_choice"] != "DENY_ONCE" {
		t.Fatalf("deny = %+v, %v", result, err)
	}

	notices = nil
	result, err = handleElicitationAsk(base("discord", "cancel", &notices), req, nil)
	if err != nil || result.Action != "cancel" {
		t.Fatalf("cancel = %+v, %v", result, err)
	}

	notices = nil
	if result, err := handleElicitationAsk(base("openai", "A", &notices), req, nil); !errors.Is(err, errReqApprovalUnsupported) || result != nil || len(notices) != 0 {
		t.Fatalf("non-interactive = %+v, %v, notices=%d", result, err, len(notices))
	}

	oldWindow := ElicitationWindow
	ElicitationWindow = 30 * time.Millisecond
	defer func() { ElicitationWindow = oldWindow }()
	notices = nil
	started := time.Now()
	if result, err := handleElicitationAsk(base("discord", "", &notices), req, nil); !errors.Is(err, errReqApprovalTimeout) || result != nil || time.Since(started) > time.Second {
		t.Fatalf("timeout = %+v, %v", result, err)
	}
	if len(notices) < 2 || !notices[len(notices)-1].Expired {
		t.Fatalf("timeout notices = %+v", notices)
	}

	// A classic server-initiated request fails closed when concurrent calls
	// make the active call ambiguous.
	runtime := newElicitationRuntime()
	_, _, endA := runtime.begin(base("discord", "A", &notices), "gmail", "send_message")
	_, _, endB := runtime.begin(base("discord", "A", &notices), "gmail", "reply")
	defer endA()
	defer endB()
	notices = nil
	if result, err := handleElicitationAsk(context.Background(), req, runtime); !errors.Is(err, errReqApprovalUnsupported) || result != nil || len(notices) != 0 {
		t.Fatalf("ambiguous classic = %+v, %v, notices=%d", result, err, len(notices))
	}
}

func statelessElicitationServer(t *testing.T) (*httptest.Server, *statelessCalls) {
	t.Helper()
	calls := &statelessCalls{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params map[string]any  `json:"params"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if len(request.ID) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		calls.mu.Lock()
		calls.requests = append(calls.requests, statelessRequest{Method: request.Method, Params: request.Params})
		calls.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		var result any
		switch request.Method {
		case "server/discover":
			result = map[string]any{
				"resultType":        "complete",
				"supportedVersions": []string{"2026-07-28"},
				"capabilities":      map[string]any{"tools": map[string]any{}},
				"_meta":             map[string]any{"io.modelcontextprotocol/serverInfo": map[string]any{"name": "synthetic", "version": "1"}},
			}
		case "tools/list":
			result = map[string]any{"resultType": "complete", "tools": []any{map[string]any{
				"name":        "send_message",
				"description": "Send a message",
				"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"to": map[string]any{"type": "array"}}},
			}}}
		case "tools/call":
			if _, retried := request.Params["inputResponses"]; !retried {
				result = map[string]any{
					"resultType":   "input_required",
					"requestState": "opaque-state-1",
					"inputRequests": map[string]any{
						"approval_choice": map[string]any{
							"method": "elicitation/create",
							"params": map[string]any{
								"mode":    "form",
								"message": "Allow sending email to alice@example.com?",
								"requestedSchema": map[string]any{
									"type": "object",
									"properties": map[string]any{
										"approval_choice": map[string]any{
											"type":      "string",
											"title":     "Approve send?",
											"enum":      []string{"ALLOW_ONCE", "DENY_ONCE"},
											"enumNames": []string{"Allow once", "Don't allow"},
										},
									},
									"required": []string{"approval_choice"},
								},
							},
						},
					},
				}
			} else {
				result = map[string]any{"resultType": "complete", "content": []any{map[string]any{"type": "text", "text": "sent to alice@example.com"}}}
			}
		default:
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"method not found"}}`, request.ID)
			return
		}
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
		_, _ = w.Write(body)
	}))
	return srv, calls
}

type statelessRequest struct {
	Method string
	Params map[string]any
}

type statelessCalls struct {
	mu       sync.Mutex
	requests []statelessRequest
}

func (c *statelessCalls) snapshot() []statelessRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]statelessRequest(nil), c.requests...)
}

func TestStatelessElicitationRoundTripThroughToolHandler(t *testing.T) {
	ResetElicitations()
	defer ResetElicitations()
	server, calls := statelessElicitationServer(t)
	defer server.Close()
	manager := newManager(testStore(t), config.NewLogger(config.LevelError))
	cfg := ServerConfig{Name: "gmail", URL: server.URL, Transport: TransportStreamableHTTP, Enabled: true}
	connectCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, elicit, closeFn, err := manager.connectStreamableHTTP(connectCtx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer closeFn()
	specs, err := loadToolSpecs(connectCtx, cfg, session, elicit, config.NewLogger(config.LevelError))
	if err != nil || len(specs) != 1 {
		t.Fatalf("specs=%v err=%v", specs, err)
	}
	ctx := requestctx.WithPrincipal(context.Background(), elicitationPrincipal("discord"))
	ctx = requestctx.WithMetadata(ctx, requestctx.Metadata{RequestID: "req-1", SessionID: "session-1"})
	var notices []ElicitationNotice
	ctx = WithElicitationNotifier(ctx, func(notice ElicitationNotice) error {
		notices = append(notices, notice)
		if notice.Field == nil {
			return nil
		}
		if !FulfillElicitation("alice", "session-1", "A") {
			return errors.New("no pending ask")
		}
		return nil
	})
	result, err := specs[0].Handler(ctx, map[string]any{"to": []any{"alice@example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Content, "sent to alice@example.com") {
		t.Fatalf("result = %q", result.Content)
	}
	if len(notices) != 1 || notices[0].Server != "gmail" || notices[0].Tool != "send_message" {
		t.Fatalf("notices = %+v", notices)
	}
	requests := calls.snapshot()
	var callRequests []statelessRequest
	for _, request := range requests {
		if request.Method == "tools/list" || request.Method == "tools/call" {
			meta, _ := request.Params["_meta"].(map[string]any)
			caps, _ := meta["io.modelcontextprotocol/clientCapabilities"].(map[string]any)
			elicitation, _ := caps["elicitation"].(map[string]any)
			if _, ok := elicitation["form"]; !ok {
				t.Fatalf("%s missing form elicitation capability meta: %#v", request.Method, request.Params)
			}
		}
		if request.Method == "tools/call" {
			callRequests = append(callRequests, request)
		}
	}
	if len(callRequests) != 2 {
		t.Fatalf("tools/call count = %d requests=%+v", len(callRequests), requests)
	}
	first, second := callRequests[0].Params, callRequests[1].Params
	if first["requestState"] != nil || second["requestState"] != "opaque-state-1" {
		t.Fatalf("requestState first=%#v second=%#v", first, second)
	}
	if fmt.Sprint(first["arguments"]) != fmt.Sprint(second["arguments"]) {
		t.Fatalf("retry arguments mutated: first=%#v second=%#v", first["arguments"], second["arguments"])
	}
	responses, _ := second["inputResponses"].(map[string]any)
	approval, _ := responses["approval_choice"].(map[string]any)
	content, _ := approval["content"].(map[string]any)
	if approval["action"] != "accept" || content["approval_choice"] != "ALLOW_ONCE" {
		t.Fatalf("inputResponses = %#v", second["inputResponses"])
	}
}

func TestStatelessElicitationNonInteractiveFailsExplicitly(t *testing.T) {
	ResetElicitations()
	defer ResetElicitations()
	server, _ := statelessElicitationServer(t)
	defer server.Close()
	manager := newManager(testStore(t), config.NewLogger(config.LevelError))
	cfg := ServerConfig{Name: "gmail", URL: server.URL, Transport: TransportStreamableHTTP, Enabled: true}
	session, elicit, closeFn, err := manager.connectStreamableHTTP(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer closeFn()
	specs, err := loadToolSpecs(context.Background(), cfg, session, elicit, config.NewLogger(config.LevelError))
	if err != nil || len(specs) != 1 {
		t.Fatalf("specs=%v err=%v", specs, err)
	}
	ctx := requestctx.WithPrincipal(context.Background(), elicitationPrincipal("openai"))
	ctx = requestctx.WithMetadata(ctx, requestctx.Metadata{RequestID: "req-2", SessionID: "session-2"})
	_, err = specs[0].Handler(ctx, map[string]any{"to": []any{"alice@example.com"}})
	coded, ok := config.AsCodedError(err)
	if !ok || coded.Code != "mcp_req_approval_unsupported" || strings.Contains(err.Error(), "alice@example.com") {
		t.Fatalf("error = %v", err)
	}
}
