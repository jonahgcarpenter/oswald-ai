package config

import (
	"testing"
)

func TestResolveModelTransportPrecedenceAndCatalogAutoDetection(t *testing.T) {
	endpoint := ProviderEndpoint{URL: "https://opencode.ai/zen/go/v1", APIKey: "synthetic-key", AuthKind: ProviderAuthKey}
	transport, source := ResolveModelTransport("my-opencode", endpoint, "opencode-go/muse-spark-1.3-contributor")
	if transport != TransportResponses || source != "catalog_model" {
		t.Fatalf("catalog model resolution = %q/%q", transport, source)
	}
	transport, source = ResolveModelTransport("my-opencode", endpoint, "opencode-go/qwen-test")
	if transport != TransportChatCompletions || source != "catalog_provider" {
		t.Fatalf("catalog provider resolution = %q/%q", transport, source)
	}
	override := endpoint
	override.ModelTransports = map[string]string{"muse-spark-1.3-contributor": string(TransportChatCompletions)}
	transport, source = ResolveModelTransport("my-opencode", override, "opencode-go/muse-spark-1.3-contributor")
	if transport != TransportChatCompletions || source != "model_override" {
		t.Fatalf("model override resolution = %q/%q", transport, source)
	}
	providerOverride := endpoint
	providerOverride.DefaultTransport = string(TransportChatCompletions)
	transport, source = ResolveModelTransport("my-opencode", providerOverride, "muse-spark-1.3-contributor")
	if transport != TransportChatCompletions || source != "provider_override" {
		t.Fatalf("provider override resolution = %q/%q", transport, source)
	}
	// Provider name auto-detection when the URL is not in the catalog.
	transport, source = ResolveModelTransport("anthropic", ProviderEndpoint{URL: "https://proxy.example.invalid", AuthKind: ProviderAuthKey}, "claude-test")
	if transport != TransportAnthropicMessages || source != "catalog_provider" {
		t.Fatalf("name auto-detection = %q/%q", transport, source)
	}
}

func TestConfigParsesAutoDetectionAndModelOverrides(t *testing.T) {
	base := func(extra string) string {
		return "providers:\n  opencode:\n    api: https://opencode.ai/zen/go/v1\n    key: synthetic-key\n" + extra + "model:\n  provider: custom:opencode\n  default: muse-spark-1.3-contributor\n  context_length: 32768\nplatforms:\n  api:\n    enabled: true\n    extra:\n      api_host: \"127.0.0.1\"\n      api_port: 12345\n"
	}
	root := writeSubscriptionConfig(t, base(""))
	cfg, err := Validate(root)
	if err != nil {
		t.Fatal(err)
	}
	endpoint := cfg.ProviderEndpoints["opencode"]
	if endpoint.CatalogProvider != "opencode-go" {
		t.Fatalf("catalog provider = %q", endpoint.CatalogProvider)
	}
	if transport, source := ResolveModelTransport("opencode", endpoint, cfg.LLMGatewayModel); transport != TransportResponses || source != "catalog_model" {
		t.Fatalf("resolved transport = %q/%q", transport, source)
	}

	root = writeSubscriptionConfig(t, base("    models:\n      muse-spark-1.3-contributor:\n        transport: chat_completions\n"))
	cfg, err = Validate(root)
	if err != nil {
		t.Fatal(err)
	}
	endpoint = cfg.ProviderEndpoints["opencode"]
	if transport, source := ResolveModelTransport("opencode", endpoint, cfg.LLMGatewayModel); transport != TransportChatCompletions || source != "model_override" {
		t.Fatalf("override resolved transport = %q/%q", transport, source)
	}
}

func TestConfigRejectsInvalidTransportOverrides(t *testing.T) {
	base := func(extra string) string {
		return "providers:\n  opencode:\n    api: https://opencode.ai/zen/go/v1\n    key: synthetic-key\n" + extra + "model:\n  provider: custom:opencode\n  default: model-a\n  context_length: 32768\nplatforms:\n  api:\n    enabled: true\n    extra:\n      api_host: \"127.0.0.1\"\n      api_port: 12345\n"
	}
	if _, err := Validate(writeSubscriptionConfig(t, base("    default_transport: bogus\n"))); err == nil {
		t.Fatal("invalid default_transport accepted")
	}
	if _, err := Validate(writeSubscriptionConfig(t, base("    models:\n      model-a:\n        transport: bogus\n"))); err == nil {
		t.Fatal("invalid model transport accepted")
	}
	if _, err := Validate(writeSubscriptionConfig(t, base("    models:\n      model-a:\n        transport: responses\n      model-a :\n        transport: chat_completions\n"))); err == nil {
		t.Fatal("duplicate/whitespace model keys accepted")
	}
	sub := "providers:\n  sub:\n    auth: chatgpt-oauth\n    models:\n      gpt-x:\n        transport: responses\nmodel:\n  provider: custom:sub\n  default: gpt-x\nplatforms:\n  api:\n    enabled: true\n    extra:\n      api_host: \"127.0.0.1\"\n      api_port: 12345\n"
	if _, err := Validate(writeSubscriptionConfig(t, sub)); err == nil {
		t.Fatal("subscription transport override accepted")
	}
}

func TestProviderModelOverridesSurviveProfileOverlay(t *testing.T) {
	text := `providers:
  opencode:
    api: https://opencode.ai/zen/go/v1
    key: synthetic-key
    models:
      muse-test:
        transport: responses
model:
  provider: custom:opencode
  default: muse-test
  context_length: 32768
gateway:
  multiplex_profiles: true
  profile_routes:
    - platform: discord
      user_id: "123"
      profile: alice
platforms:
  api:
    enabled: true
    extra:
      api_host: "127.0.0.1"
      api_port: 12345
`
	root := profileConfigFixture(t, text)
	writeProfileConfig(t, root, "alice", "platforms:\n  discord:\n    channel_overrides:\n      \"555000111\":\n        provider: custom:opencode\n        model: other-model\n")
	cfg, err := Validate(root)
	if err != nil {
		t.Fatal(err)
	}
	endpoint := cfg.Profiles["alice"].ProviderEndpoints["opencode"]
	if transport, source := ResolveModelTransport("opencode", endpoint, "muse-test"); transport != TransportResponses || source != "model_override" {
		t.Fatalf("profile override transport = %q/%q", transport, source)
	}
}
