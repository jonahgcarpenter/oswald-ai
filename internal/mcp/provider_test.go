package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/identity"
	"github.com/jonahgcarpenter/oswald-ai/internal/tools/governance"
	"github.com/jonahgcarpenter/oswald-ai/internal/tools/registry"
)

func testPrincipal(userID string) identity.Principal {
	return identity.Principal{CanonicalUserID: userID, Gateway: "imessage", ExternalID: userID, Assurance: identity.AssuranceBlueBubblesWebhook}
}

func fixtureHandler(content string) func(context.Context, map[string]interface{}) (governance.Result, error) {
	return func(context.Context, map[string]interface{}) (governance.Result, error) {
		return governance.Result{Content: content, Outcome: governance.OutcomeProductive}, nil
	}
}

func bridgeTestManager(t *testing.T, owner string) *Manager {
	t.Helper()
	store := testStore(t)
	addTestUsers(t, store, owner)
	ctx := context.Background()
	cfg, err := store.Save(ctx, ServerConfig{Scope: ScopeUser, OwnerUserID: owner, Name: "home", Transport: TransportStreamableHTTP, URL: "https://example.com/home", Enabled: true})
	if err != nil {
		t.Fatalf("save home: %v", err)
	}
	manager := newManager(store, config.NewLogger(config.LevelError))
	manager.sessions[scopeKey(cfg)] = &server{config: cfg, tools: []ToolSpec{
		{Name: "mcp__home__turn_on", Server: "home", RemoteName: "turn_on", Description: "Turn on a light", Parameters: []ParamSpec{{Name: "entity", Type: "string", Required: true}}, Handler: fixtureHandler("light turned on")},
		{Name: "mcp__home__weather", Server: "home", RemoteName: "weather", Description: "Read weather", Handler: fixtureHandler("sunny")},
	}}
	return manager
}

func twoServerBridgeManager(t *testing.T, owner string) *Manager {
	t.Helper()
	store := testStore(t)
	addTestUsers(t, store, owner)
	ctx := context.Background()
	manager := newManager(store, config.NewLogger(config.LevelError))
	addServer := func(name, tool, remote, description string) {
		cfg, err := store.Save(ctx, ServerConfig{Scope: ScopeUser, OwnerUserID: owner, Name: name, Transport: TransportStreamableHTTP, URL: "https://example.com/" + name, Enabled: true})
		if err != nil {
			t.Fatalf("save %s: %v", name, err)
		}
		manager.sessions[scopeKey(cfg)] = &server{config: cfg, tools: []ToolSpec{
			{Name: tool, Server: name, RemoteName: remote, Description: description, Handler: fixtureHandler("ok-" + name)},
		}}
	}
	addServer("home", "mcp__home__turn_on", "turn_on", "Turn on a light")
	addServer("spotify", "mcp__spotify__play", "play", "Play a track")
	return manager
}

func TestBridgeWithServersScopesSearch(t *testing.T) {
	provider := NewProvider(twoServerBridgeManager(t, "user_1"))
	view := provider.WithServers([]string{"spotify"})
	result, handled, err := view.Execute(context.Background(), testPrincipal("user_1"), ToolSearch, map[string]interface{}{"queries": []interface{}{"play"}})
	if err != nil || !handled {
		t.Fatalf("search handled=%t err=%v", handled, err)
	}
	var envelope struct {
		Data bridgeSearchData `json:"data"`
	}
	if err := json.Unmarshal([]byte(result.Content), &envelope.Data); err != nil {
		t.Fatal(err)
	}
	for name := range envelope.Data.Tools {
		if !strings.HasPrefix(name, "mcp__spotify__") {
			t.Fatalf("out-of-scope tool advertised: %q", name)
		}
	}
	if _, ok := envelope.Data.Tools["mcp__spotify__play"]; !ok {
		t.Fatalf("scoped tool missing: %+v", envelope.Data.Tools)
	}
}

func TestBridgeWithServersEmptySearchSourcesAreScoped(t *testing.T) {
	provider := NewProvider(twoServerBridgeManager(t, "user_1"))
	view := provider.WithServers([]string{"home"})
	result, _, err := view.Execute(context.Background(), testPrincipal("user_1"), ToolSearch, map[string]interface{}{"queries": "zxqyblorp"})
	if err != nil {
		t.Fatal(err)
	}
	var envelope struct {
		Data bridgeSearchData `json:"data"`
	}
	if err := json.Unmarshal([]byte(result.Content), &envelope.Data); err != nil {
		t.Fatal(err)
	}
	if len(envelope.Data.AvailableSources) != 1 || envelope.Data.AvailableSources[0] != "home" {
		t.Fatalf("available sources leaked scope: %+v", envelope.Data.AvailableSources)
	}
}

func TestBridgeWithServersRejectsOutOfScopeCallAndDescribe(t *testing.T) {
	provider := NewProvider(twoServerBridgeManager(t, "user_1"))
	view := provider.WithServers([]string{"home"})
	described, _, err := view.Execute(context.Background(), testPrincipal("user_1"), ToolDescribe, map[string]interface{}{"names": "mcp__spotify__play"})
	if err != nil {
		t.Fatal(err)
	}
	var describeEnvelope struct {
		Data bridgeDescribeData `json:"data"`
	}
	if err := json.Unmarshal([]byte(described.Content), &describeEnvelope.Data); err != nil {
		t.Fatal(err)
	}
	if len(describeEnvelope.Data.NotFound) != 1 {
		t.Fatalf("out-of-scope describe = %+v", describeEnvelope.Data)
	}
	called, _, err := view.Execute(context.Background(), testPrincipal("user_1"), ToolCall, map[string]interface{}{"calls": []interface{}{
		map[string]interface{}{"name": "mcp__spotify__play", "arguments": map[string]interface{}{}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	var callEnvelope struct {
		Data bridgeCallData `json:"data"`
	}
	if err := json.Unmarshal([]byte(called.Content), &callEnvelope.Data); err != nil {
		t.Fatal(err)
	}
	if len(callEnvelope.Data.Results) != 1 || !strings.Contains(callEnvelope.Data.Results[0].Error, "not in scope") {
		t.Fatalf("out-of-scope call = %+v", callEnvelope.Data.Results)
	}
	// The allowlisted server still executes.
	allowed, _, err := view.Execute(context.Background(), testPrincipal("user_1"), ToolCall, map[string]interface{}{"calls": []interface{}{
		map[string]interface{}{"name": "mcp__home__turn_on", "arguments": map[string]interface{}{"entity": "lamp"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(allowed.Content, "ok-home") {
		t.Fatalf("scoped call failed: %s", allowed.Content)
	}
}

func TestBridgeWithServersNilExposesAll(t *testing.T) {
	provider := NewProvider(twoServerBridgeManager(t, "user_1"))
	view := provider.WithServers(nil)
	result, _, err := view.Execute(context.Background(), testPrincipal("user_1"), ToolSearch, map[string]interface{}{"queries": []interface{}{"turn", "play"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Content, "mcp__home__turn_on") || !strings.Contains(result.Content, "mcp__spotify__play") {
		t.Fatalf("nil scope hid servers: %s", result.Content)
	}
}

func TestBridgeToolsAdvertiseThreeTools(t *testing.T) {
	provider := NewProvider(bridgeTestManager(t, "user_1"))
	tools := provider.BridgeTools(context.Background(), testPrincipal("user_1"))
	if len(tools) != 3 {
		t.Fatalf("bridge tools = %d, want 3", len(tools))
	}
	names := map[string]bool{}
	for _, tool := range tools {
		names[tool.Function.Name] = true
	}
	if !names[ToolSearch] || !names[ToolDescribe] || !names[ToolCall] {
		t.Fatalf("bridge tools = %+v", names)
	}
	for _, tool := range tools {
		if tool.Function.Name == ToolSearch {
			if _, ok := tool.Function.Parameters.Properties["queries"]; !ok {
				t.Fatal("tool_search schema missing queries parameter")
			}
			if _, ok := tool.Function.Parameters.Properties["limit"]; !ok {
				t.Fatal("tool_search schema missing limit parameter")
			}
			if len(tool.Function.Parameters.Required) != 1 || tool.Function.Parameters.Required[0] != "queries" {
				t.Fatalf("tool_search required = %+v", tool.Function.Parameters.Required)
			}
			if !strings.Contains(tool.Function.Description, "2 additional tools") {
				t.Fatalf("tool_search description missing live count: %q", tool.Function.Description)
			}
		}
		if tool.Function.Name == ToolDescribe {
			if _, ok := tool.Function.Parameters.Properties["names"]; !ok {
				t.Fatal("tool_describe schema missing names parameter")
			}
		}
		if tool.Function.Name == ToolCall {
			if _, ok := tool.Function.Parameters.Properties["calls"]; !ok {
				t.Fatal("tool_call schema missing calls parameter")
			}
		}
	}
}

func TestBridgeToolsRejectUnauthenticatedPrincipal(t *testing.T) {
	provider := NewProvider(bridgeTestManager(t, "user_1"))
	principal := testPrincipal("user_1")
	principal.Assurance = identity.AssuranceSelfAsserted
	if tools := provider.BridgeTools(context.Background(), principal); len(tools) != 0 {
		t.Fatalf("unauthenticated bridge tools: %+v", tools)
	}
	if _, handled, _ := provider.Execute(context.Background(), principal, ToolSearch, map[string]interface{}{"queries": "light"}); handled {
		t.Fatal("unauthenticated search was handled")
	}
}

func TestBridgeSearchFindsByKeywordAcrossServers(t *testing.T) {
	provider := NewProvider(bridgeTestManager(t, "user_1"))
	result, handled, err := provider.Execute(context.Background(), testPrincipal("user_1"), ToolSearch, map[string]interface{}{"queries": []interface{}{"light turn"}})
	if err != nil || !handled {
		t.Fatalf("search handled=%t err=%v", handled, err)
	}
	if result.Outcome != governance.OutcomeProductive {
		t.Fatalf("search outcome = %q: %s", result.Outcome, result.Content)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(result.Content), &fields); err != nil || fields["data"] != nil || fields["untrusted"] != nil || fields["queries"] == nil {
		t.Fatal("search did not return plain discovery JSON")
	}
	var envelope struct {
		Data bridgeSearchData `json:"data"`
	}
	if err := json.Unmarshal([]byte(result.Content), &envelope.Data); err != nil {
		t.Fatalf("search result is not JSON: %v", err)
	}
	if envelope.Data.TotalAvailable != 2 {
		t.Fatalf("total_available = %d, want 2", envelope.Data.TotalAvailable)
	}
	if len(envelope.Data.Results) != 1 || len(envelope.Data.Results[0].Matches) != 1 || envelope.Data.Results[0].Matches[0] != "mcp__home__turn_on" {
		t.Fatalf("search results = %+v", envelope.Data.Results)
	}
	summary, ok := envelope.Data.Tools["mcp__home__turn_on"]
	if !ok || summary.Source != "mcp" || summary.SourceName != "home" || len(summary.Required) != 1 || summary.Required[0] != "entity" {
		t.Fatalf("search tool summary = %+v", envelope.Data.Tools)
	}
}

func TestBridgeSearchUnknownWordReturnsHintNotMissing(t *testing.T) {
	provider := NewProvider(bridgeTestManager(t, "user_1"))
	result, _, err := provider.Execute(context.Background(), testPrincipal("user_1"), ToolSearch, map[string]interface{}{"queries": "zxqyblorp"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != governance.OutcomeUnproductive || result.ReasonCode != "no_results" {
		t.Fatalf("empty search outcome = %q reason = %q", result.Outcome, result.ReasonCode)
	}
	var envelope struct {
		Data bridgeSearchData `json:"data"`
	}
	if err := json.Unmarshal([]byte(result.Content), &envelope.Data); err != nil {
		t.Fatal(err)
	}
	if len(envelope.Data.AvailableSources) != 1 || envelope.Data.AvailableSources[0] != "home" {
		t.Fatalf("available sources = %+v", envelope.Data.AvailableSources)
	}
	if !strings.Contains(envelope.Data.Hint, "Retry") {
		t.Fatalf("empty search hint = %q", envelope.Data.Hint)
	}
}

func TestBridgeSearchEnforcesQueryCapAndLimit(t *testing.T) {
	provider := NewProvider(bridgeTestManager(t, "user_1"))
	many := make([]interface{}, 0, 10)
	for i := 0; i < 10; i++ {
		many = append(many, "light")
	}
	result, _, err := provider.Execute(context.Background(), testPrincipal("user_1"), ToolSearch, map[string]interface{}{"queries": many, "limit": 1})
	if err != nil {
		t.Fatal(err)
	}
	var envelope struct {
		Data bridgeSearchData `json:"data"`
	}
	if err := json.Unmarshal([]byte(result.Content), &envelope.Data); err != nil {
		t.Fatal(err)
	}
	if len(envelope.Data.Queries) != maxSearchQueries {
		t.Fatalf("query count = %d, want %d", len(envelope.Data.Queries), maxSearchQueries)
	}
	if _, _, err := provider.Execute(context.Background(), testPrincipal("user_1"), ToolSearch, map[string]interface{}{}); err == nil {
		t.Fatal("missing queries accepted")
	}
}

func TestBridgeSearchIsScopedToPrincipal(t *testing.T) {
	provider := NewProvider(bridgeTestManager(t, "user_1"))
	result, _, err := provider.Execute(context.Background(), testPrincipal("user_2"), ToolSearch, map[string]interface{}{"queries": "light"})
	if err != nil {
		t.Fatal(err)
	}
	var envelope struct {
		Data bridgeSearchData `json:"data"`
	}
	if err := json.Unmarshal([]byte(result.Content), &envelope.Data); err != nil {
		t.Fatal(err)
	}
	if envelope.Data.TotalAvailable != 0 || len(envelope.Data.Tools) != 0 {
		t.Fatalf("another user's catalog leaked: %+v", envelope.Data)
	}
}

func TestBridgeDescribeReturnsSchemasNotFoundAndErrors(t *testing.T) {
	provider := NewProvider(bridgeTestManager(t, "user_1"), "memory")
	result, handled, err := provider.Execute(context.Background(), testPrincipal("user_1"), ToolDescribe, map[string]interface{}{"names": []interface{}{"mcp__home__turn_on", "mcp__home__missing", "memory", "tool_search"}})
	if err != nil || !handled {
		t.Fatalf("describe handled=%t err=%v", handled, err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(result.Content), &fields); err != nil || fields["data"] != nil || fields["untrusted"] != nil || fields["tools"] == nil {
		t.Fatal("describe did not return plain schema JSON")
	}
	var envelope struct {
		Data bridgeDescribeData `json:"data"`
	}
	if err := json.Unmarshal([]byte(result.Content), &envelope.Data); err != nil {
		t.Fatal(err)
	}
	schema, ok := envelope.Data.Tools["mcp__home__turn_on"]
	if !ok {
		t.Fatalf("describe tools = %+v", envelope.Data.Tools)
	}
	props, ok := schema.Parameters["properties"].(map[string]any)
	if !ok {
		t.Fatalf("describe parameters = %+v", schema.Parameters)
	}
	if _, ok := props["entity"]; !ok {
		t.Fatalf("describe properties = %+v", props)
	}
	if len(envelope.Data.NotFound) != 1 || envelope.Data.NotFound[0] != "mcp__home__missing" {
		t.Fatalf("not_found = %+v", envelope.Data.NotFound)
	}
	if len(envelope.Data.Errors) != 2 {
		t.Fatalf("errors = %+v", envelope.Data.Errors)
	}
}

func TestBridgeDescribeAllUnknownIsUnproductive(t *testing.T) {
	provider := NewProvider(bridgeTestManager(t, "user_1"))
	result, _, err := provider.Execute(context.Background(), testPrincipal("user_1"), ToolDescribe, map[string]interface{}{"names": "mcp__home__missing"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != governance.OutcomeUnproductive {
		t.Fatalf("describe outcome = %q", result.Outcome)
	}
}

func TestBridgeCallInvokesInOrderAndReportsEntryErrors(t *testing.T) {
	provider := NewProvider(bridgeTestManager(t, "user_1"))
	result, handled, err := provider.Execute(context.Background(), testPrincipal("user_1"), ToolCall, map[string]interface{}{"calls": []interface{}{
		map[string]interface{}{"name": "mcp__home__weather", "arguments": map[string]interface{}{}},
		map[string]interface{}{"name": "mcp__home__missing", "arguments": map[string]interface{}{}},
		map[string]interface{}{"name": "mcp__home__turn_on", "arguments": map[string]interface{}{}},
	}})
	if err != nil || !handled {
		t.Fatalf("call handled=%t err=%v", handled, err)
	}
	var envelope struct {
		Data bridgeCallData `json:"data"`
	}
	if err := json.Unmarshal([]byte(result.Content), &envelope.Data); err != nil {
		t.Fatalf("call result is not JSON: %v", err)
	}
	if len(envelope.Data.Results) != 3 {
		t.Fatalf("call results = %+v", envelope.Data.Results)
	}
	for i, name := range []string{"mcp__home__weather", "mcp__home__missing", "mcp__home__turn_on"} {
		if envelope.Data.Results[i].Name != name {
			t.Fatalf("call order = %+v", envelope.Data.Results)
		}
	}
	if !strings.Contains(envelope.Data.Results[0].Content, "sunny") {
		t.Fatalf("weather result = %+v", envelope.Data.Results[0])
	}
	if envelope.Data.Results[1].Error == "" || !strings.Contains(envelope.Data.Results[1].Error, "tool_search") {
		t.Fatalf("out-of-scope error = %+v", envelope.Data.Results[1])
	}
	if envelope.Data.Results[2].Error == "" || !strings.Contains(envelope.Data.Results[2].Error, "entity") {
		t.Fatalf("required-args error = %+v", envelope.Data.Results[2])
	}
	if result.Outcome != governance.OutcomeProductive {
		t.Fatalf("call outcome = %q reason = %q", result.Outcome, result.ReasonCode)
	}
}

func TestBridgeCallAllFailuresIsUnproductive(t *testing.T) {
	provider := NewProvider(bridgeTestManager(t, "user_1"))
	result, _, err := provider.Execute(context.Background(), testPrincipal("user_1"), ToolCall, map[string]interface{}{"calls": []interface{}{
		map[string]interface{}{"name": "mcp__home__missing", "arguments": map[string]interface{}{}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != governance.OutcomeUnproductive || result.ReasonCode != "all_calls_failed" {
		t.Fatalf("call outcome = %q reason = %q", result.Outcome, result.ReasonCode)
	}
}

func TestBridgeCallReturnsRemoteToolErrorAsWrappedResult(t *testing.T) {
	manager := bridgeTestManager(t, "user_1")
	remoteErr := `{"success":false,"error":{"code":"BPS_ACKNOWLEDGMENT_REQUIRED","message":"Read the skill guide"}}`
	for _, session := range manager.sessions {
		for i := range session.tools {
			if session.tools[i].Name == "mcp__home__weather" {
				session.tools[i].Handler = func(context.Context, map[string]interface{}) (governance.Result, error) {
					return governance.Result{Content: remoteErr, Outcome: governance.OutcomeUnproductive, ReasonCode: remoteToolErrorReason}, nil
				}
			}
		}
	}
	provider := NewProvider(manager)
	result, _, err := provider.Execute(context.Background(), testPrincipal("user_1"), ToolCall, map[string]interface{}{"calls": []interface{}{
		map[string]interface{}{"name": "mcp__home__weather", "arguments": map[string]interface{}{}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if result.ResultName != "mcp__home__weather" || result.Outcome != governance.OutcomeUnproductive || result.ReasonCode != remoteToolErrorReason {
		t.Fatalf("remote error result = %+v", result)
	}
	if !strings.HasPrefix(result.Content, `<untrusted_tool_result source="mcp__home__weather">`) || !strings.HasSuffix(result.Content, "\n</untrusted_tool_result>") || !strings.Contains(result.Content, "BPS_ACKNOWLEDGMENT_REQUIRED") {
		t.Fatalf("remote error was not wrapped: %q", result.Content)
	}
}

func TestBridgeBatchKeepsRemoteToolErrorContentAndProductiveOutcome(t *testing.T) {
	manager := bridgeTestManager(t, "user_1")
	for _, session := range manager.sessions {
		for i := range session.tools {
			if session.tools[i].Name == "mcp__home__weather" {
				session.tools[i].Handler = func(context.Context, map[string]interface{}) (governance.Result, error) {
					return governance.Result{Content: `{"success":false,"error":{"code":"REMOTE_TOOL_FAILURE"}}`, Outcome: governance.OutcomeUnproductive, ReasonCode: remoteToolErrorReason}, nil
				}
			}
		}
	}
	provider := NewProvider(manager)
	result, _, err := provider.Execute(context.Background(), testPrincipal("user_1"), ToolCall, map[string]interface{}{"calls": []interface{}{
		map[string]interface{}{"name": "mcp__home__weather", "arguments": map[string]interface{}{}},
		map[string]interface{}{"name": "mcp__home__turn_on", "arguments": map[string]interface{}{"entity": "light.example"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	var envelope struct {
		Data bridgeCallData `json:"data"`
	}
	if err := json.Unmarshal([]byte(result.Content), &envelope.Data); err != nil {
		t.Fatal(err)
	}
	if len(envelope.Data.Results) != 2 || envelope.Data.Results[0].Error != "" || !strings.Contains(envelope.Data.Results[0].Content, "untrusted_tool_result") || !strings.Contains(envelope.Data.Results[0].Content, "REMOTE_TOOL_FAILURE") {
		t.Fatalf("remote error batch entry = %+v", envelope.Data.Results)
	}
	if result.Outcome != governance.OutcomeProductive || result.ReasonCode != "" {
		t.Fatalf("batch outcome = %q reason = %q", result.Outcome, result.ReasonCode)
	}
}

func TestBridgeCallMissingEntryNameExplainsExpectedShape(t *testing.T) {
	provider := NewProvider(bridgeTestManager(t, "user_1"))
	_, _, err := provider.Execute(context.Background(), testPrincipal("user_1"), ToolCall, map[string]interface{}{
		"calls": []interface{}{map[string]interface{}{"arguments": map[string]interface{}{}}},
		"name":  "mcp__home__turn_on",
	})
	if err == nil {
		t.Fatal("missing entry name was accepted")
	}
	message := err.Error()
	for _, want := range []string{`entry 1 is missing "name"`, `expected {"calls":[{"name":"mcp__server__tool","arguments":{...}}]}`, `found top-level "name"`} {
		if !strings.Contains(message, want) {
			t.Fatalf("error = %q, want substring %q", message, want)
		}
	}
	if coded, ok := config.AsCodedError(err); !ok || coded.Code != "mcp_call_name" {
		t.Fatalf("error code = %v, want mcp_call_name", err)
	}
}

func TestBridgeCallRejectsBridgeSelfInvocationAndEmpty(t *testing.T) {
	provider := NewProvider(bridgeTestManager(t, "user_1"))
	result, _, err := provider.Execute(context.Background(), testPrincipal("user_1"), ToolCall, map[string]interface{}{"calls": []interface{}{
		map[string]interface{}{"name": "tool_search", "arguments": map[string]interface{}{"queries": "x"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	var envelope struct {
		Data bridgeCallData `json:"data"`
	}
	if err := json.Unmarshal([]byte(result.Content), &envelope.Data); err != nil {
		t.Fatal(err)
	}
	if len(envelope.Data.Results) != 1 || envelope.Data.Results[0].Error == "" {
		t.Fatalf("self-invocation results = %+v", envelope.Data.Results)
	}
	if _, _, err := provider.Execute(context.Background(), testPrincipal("user_1"), ToolCall, map[string]interface{}{"calls": []interface{}{}}); err == nil {
		t.Fatal("empty calls accepted")
	}
	if _, _, err := provider.Execute(context.Background(), testPrincipal("user_1"), ToolCall, map[string]interface{}{}); err == nil {
		t.Fatal("missing calls accepted")
	}
}

func TestBridgeDoesNotExecuteDeferredToolsDirectly(t *testing.T) {
	provider := NewProvider(bridgeTestManager(t, "user_1"))
	if _, handled, _ := provider.Execute(context.Background(), testPrincipal("user_1"), "mcp__home__weather", map[string]interface{}{}); handled {
		t.Fatal("deferred tool executed outside tool_call")
	}
	if _, handled, _ := provider.Execute(context.Background(), testPrincipal("user_1"), "home.turn_on", map[string]interface{}{}); handled {
		t.Fatal("legacy dot-qualified tool was handled")
	}
}

func TestBridgeDoesNotAdvertiseReservedSoulServer(t *testing.T) {
	store := testStore(t)
	addTestUsers(t, store, "user_1")
	ctx := context.Background()
	cfg, err := store.Save(ctx, ServerConfig{Scope: ScopeGlobal, Name: "soul", Transport: TransportStreamableHTTP, URL: "https://example.com/mcp", Enabled: true})
	if err != nil {
		t.Fatalf("save soul: %v", err)
	}
	manager := newManager(store, config.NewLogger(config.LevelError))
	manager.sessions[scopeKey(cfg)] = &server{config: cfg, tools: []ToolSpec{{Name: "mcp__soul__read", Server: "soul", RemoteName: "read"}}}
	provider := NewProvider(manager)
	result, _, err := provider.Execute(ctx, testPrincipal("user_1"), ToolSearch, map[string]interface{}{"queries": "read"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(result.Content, "mcp__soul__read") {
		t.Fatalf("reserved soul tool was advertised: %s", result.Content)
	}
}

func TestBridgeToolPoliciesHaveNoPerToolLimits(t *testing.T) {
	provider := &Provider{}
	for _, name := range []string{ToolSearch, ToolDescribe, ToolCall} {
		policy := provider.ToolPolicy(name)
		if err := policy.Validate(); err != nil {
			t.Fatalf("%s policy invalid: %v", name, err)
		}
		if policy.History.Mode != governance.HistoryFull || !policy.History.SearchResult {
			t.Fatalf("%s history policy = %+v", name, policy.History)
		}
	}
}

func TestBridgeNamesParseAndRejectLegacy(t *testing.T) {
	if _, _, ok := parseBridgeToolName("mcp__home__turn_on"); !ok {
		t.Fatal("bridge name did not parse")
	}
	if isBridgeToolName("home.turn_on") {
		t.Fatal("legacy name parsed as bridge")
	}
	if server, remote, ok := splitToolName("mcp__home__turn_on"); !ok || server != "home" || remote != "turn_on" {
		t.Fatalf("bridge split = %q %q %t", server, remote, ok)
	}
	if !isReservedToolName("mcp__soul__read") || !isReservedToolName("soul.read") {
		t.Fatal("reserved tool names not detected")
	}
}

func TestProviderFiltersNamesReservedByBuiltinCatalog(t *testing.T) {
	provider := NewProvider(nil, "web.search")
	entries := []registry.CatalogEntry{{Name: "web.search"}, {Name: "web.lookup"}}
	filtered := filterReservedCatalog(entries, provider.reservedTools)
	if len(filtered) != 1 || filtered[0].Name != "web.lookup" {
		t.Fatalf("filtered catalog = %+v", filtered)
	}
	if _, handled, _ := provider.Execute(context.Background(), testPrincipal("user_1"), "web.search", nil); handled {
		t.Fatal("reserved execution was handled")
	}
}

func TestBridgeSingleResultUsesRemoteNameAndContent(t *testing.T) {
	for _, content := range []string{"", strings.Repeat("界", 31), strings.Repeat("界", 32), `{"success":true,"issue":123,"title":"new issue"}`} {
		manager := bridgeTestManager(t, "user_1")
		for _, session := range manager.sessions {
			session.tools[1].Handler = fixtureHandler(content)
		}
		provider := NewProvider(manager)
		result, _, err := provider.Execute(context.Background(), testPrincipal("user_1"), ToolCall, map[string]interface{}{"calls": []interface{}{map[string]interface{}{"name": "mcp__home__weather", "arguments": map[string]interface{}{}}}})
		if err != nil {
			t.Fatal(err)
		}
		want := governance.RemoteResultText("mcp__home__weather", content, maxBridgeResultChars)
		if result.ResultName != "mcp__home__weather" || result.Content != want {
			t.Fatalf("unexpected single-call result: %+v", result)
		}
	}
}

func TestBridgeBatchWrapsEachResultAndKeepsCompleteFraming(t *testing.T) {
	manager := bridgeTestManager(t, "user_1")
	for _, session := range manager.sessions {
		session.tools[1].Handler = fixtureHandler(strings.Repeat("界", 20000))
	}
	provider := NewProvider(manager)
	result, _, err := provider.Execute(context.Background(), testPrincipal("user_1"), ToolCall, map[string]interface{}{"calls": []interface{}{
		map[string]interface{}{"name": "mcp__home__weather", "arguments": map[string]interface{}{}},
		map[string]interface{}{"name": "mcp__home__weather", "arguments": map[string]interface{}{}},
		map[string]interface{}{"name": "mcp__home__missing", "arguments": map[string]interface{}{}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	var data bridgeCallData
	if err := json.Unmarshal([]byte(result.Content), &data); err != nil {
		t.Fatal(err)
	}
	if result.ResultName != "" || len([]rune(result.Content)) > maxBridgeResultChars || len(data.Results) != 3 {
		t.Fatal("batch identity, count, or bound changed")
	}
	for _, item := range data.Results[:2] {
		if !strings.HasPrefix(item.Content, `<untrusted_tool_result source="mcp__home__weather">`) || !strings.HasSuffix(item.Content, "\n</untrusted_tool_result>") {
			t.Fatal("batch truncation broke wrapper")
		}
	}
	if data.Results[2].Error == "" || strings.Contains(data.Results[2].Error, "untrusted_tool_result") {
		t.Fatal("local error was wrapped or missing")
	}
}
