package startup

import (
	"testing"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm"
	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm/anthropic"
	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm/api"
	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm/gemini"
)

func TestSubscriptionClientForSelectsTransportAdapter(t *testing.T) {
	endpoint := config.ProviderEndpoint{URL: "https://provider.example.invalid/v1", APIKey: "synthetic-key", AuthKind: config.ProviderAuthKey}
	cases := []struct {
		transport string
		check     func(llm.Chatter) bool
	}{
		{string(config.TransportChatCompletions), func(c llm.Chatter) bool { _, ok := c.(*api.Client); return ok }},
		{string(config.TransportResponses), func(c llm.Chatter) bool { _, ok := c.(*api.ResponsesClient); return ok }},
		{string(config.TransportAnthropicMessages), func(c llm.Chatter) bool { _, ok := c.(*anthropic.Client); return ok }},
		{string(config.TransportGeminiGenerateContent), func(c llm.Chatter) bool { _, ok := c.(*gemini.Client); return ok }},
	}
	for _, tc := range cases {
		t.Run(tc.transport, func(t *testing.T) {
			ep := endpoint
			ep.Transport = tc.transport
			client := subscriptionClientFor("", "synthetic", ep, "", nil)
			if client == nil || !tc.check(client) {
				t.Fatalf("client for %s = %T", tc.transport, client)
			}
		})
	}
}

func TestDefaultSubscriptionClientUsesCatalogTransport(t *testing.T) {
	cfg := &config.Config{
		ProfileRoot:        t.TempDir(),
		LLMGatewayProvider: "opencode",
		LLMGatewayModel:    "muse-spark-1.3-contributor",
		LLMGatewayURL:      "https://opencode.ai/zen/go/v1",
		LLMGatewayAuthKind: config.ProviderAuthKey,
		LLMGatewayAPIKey:   "synthetic-key",
		ProviderEndpoints: map[string]config.ProviderEndpoint{
			"opencode": {URL: "https://opencode.ai/zen/go/v1", APIKey: "synthetic-key", AuthKind: config.ProviderAuthKey, CatalogProvider: "opencode-go"},
		},
	}
	client := defaultSubscriptionClient(cfg, nil)
	if _, ok := client.(*api.ResponsesClient); !ok {
		t.Fatalf("default client = %T, want *api.ResponsesClient", client)
	}
}
