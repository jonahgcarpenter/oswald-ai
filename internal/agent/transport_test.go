package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm"
)

func TestRouterResolvesTransportPerModelAndCachesByRoute(t *testing.T) {
	var calls []struct {
		provider  string
		transport string
		model     string
	}
	factory := func(provider string, endpoint config.ProviderEndpoint, virtualKey string) llm.Chatter {
		calls = append(calls, struct {
			provider  string
			transport string
			model     string
		}{provider: provider, transport: endpoint.Transport})
		return &routerTestChatter{label: provider + ":" + endpoint.Transport}
	}
	endpoint := config.ProviderEndpoint{
		URL: "https://opencode.ai/zen/go/v1", APIKey: "synthetic-key", AuthKind: config.ProviderAuthKey,
		CatalogProvider: "opencode-go",
	}
	view := View{
		Default: DefaultTarget{
			Model: "muse-spark-1.3-contributor", Provider: "opencode-go", Transport: string(config.TransportResponses),
			URL: endpoint.URL, APIKey: endpoint.APIKey, VirtualKey: "synthetic-vkey",
		},
		Endpoints: map[string]config.ProviderEndpoint{"opencode-go": endpoint},
	}
	defaultClient := &routerTestChatter{label: "startup-responses"}
	pins := newRouterPinStore()
	router := NewModelRouter(view, defaultClient, factory, nil, pins)

	target, _ := router.Resolve(context.Background(), "", "", "", "")
	if target.Transport != string(config.TransportResponses) || target.Client != defaultClient {
		t.Fatalf("default target = %+v, want reused responses default", target)
	}

	pins.set("alice", "discord:dm:1", "opencode-go", "opencode-go/other-model")
	target, _ = router.Resolve(context.Background(), "alice", "discord:dm:1", "discord", "dm-1")
	if target.Transport != string(config.TransportChatCompletions) {
		t.Fatalf("other model transport = %q", target.Transport)
	}
	if len(calls) != 1 || calls[0].provider != "opencode-go" || calls[0].transport != string(config.TransportChatCompletions) {
		t.Fatalf("factory calls = %+v", calls)
	}
	firstClient := target.Client
	target, _ = router.Resolve(context.Background(), "alice", "discord:dm:1", "discord", "dm-1")
	if target.Client != firstClient || len(calls) != 1 {
		t.Fatalf("route client not cached: calls=%+v target=%+v", calls, target)
	}

	explicit, err := router.ResolveExplicit("opencode-go", "muse-spark-1.3-contributor")
	if err != nil {
		t.Fatal(err)
	}
	if explicit.Transport != string(config.TransportResponses) || explicit.Client != defaultClient {
		t.Fatalf("explicit target = %+v", explicit)
	}
}

func TestRouterExplicitModelOverrideWinsOverCatalog(t *testing.T) {
	factory := func(provider string, endpoint config.ProviderEndpoint, virtualKey string) llm.Chatter {
		return &routerTestChatter{label: endpoint.Transport}
	}
	endpoint := config.ProviderEndpoint{
		URL: "https://opencode.ai/zen/go/v1", APIKey: "synthetic-key", AuthKind: config.ProviderAuthKey,
		ModelTransports: map[string]string{"muse-spark-1.3-contributor": string(config.TransportChatCompletions)},
	}
	view := View{
		Default:   DefaultTarget{Model: "muse-spark-1.3-contributor", Provider: "opencode", URL: endpoint.URL, APIKey: endpoint.APIKey},
		Endpoints: map[string]config.ProviderEndpoint{"opencode": endpoint},
	}
	router := NewModelRouter(view, &routerTestChatter{}, factory, nil, nil)
	target, _ := router.Resolve(context.Background(), "", "", "", "")
	if target.Transport != string(config.TransportChatCompletions) {
		t.Fatalf("override transport = %q", target.Transport)
	}
}

func TestProcessPersistsResolvedTransportInModelConfig(t *testing.T) {
	chat := &fakeChatter{responses: []*llm.ChatResponse{{Model: "muse-spark-1.3-contributor", DoneReason: "stop", Message: llm.ChatMessage{Role: "assistant", Content: "ok"}}}}
	a, fixture := newTestAgent(t, chat, nil, nil)
	endpoint := config.ProviderEndpoint{URL: "https://opencode.ai/zen/go/v1", APIKey: "synthetic-key", AuthKind: config.ProviderAuthKey, CatalogProvider: "opencode-go"}
	view := View{
		Default: DefaultTarget{
			Model: "muse-spark-1.3-contributor", Provider: "opencode-go", Transport: string(config.TransportResponses),
			URL: endpoint.URL, APIKey: endpoint.APIKey, VirtualKey: "",
		},
		Endpoints: map[string]config.ProviderEndpoint{"opencode-go": endpoint},
	}
	router := NewModelRouter(view, chat, func(provider string, endpoint config.ProviderEndpoint, virtualKey string) llm.Chatter {
		return chat
	}, nil, newRouterPinStore())
	a.SetModelRouter(router)
	if _, err := processAgent(a, "req-transport", "discord", "discord:dm:transport", "user-1", "Display", "question", nil, nil); err != nil {
		t.Fatal(err)
	}
	var modelConfig string
	if err := fixture.sql.QueryRow(`SELECT model_config FROM sessions WHERE profile_name='user-1' AND session_key='discord:dm:transport'`).Scan(&modelConfig); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(modelConfig, `"api_mode":"responses"`) {
		t.Fatalf("model_config = %q, want responses transport", modelConfig)
	}
}
