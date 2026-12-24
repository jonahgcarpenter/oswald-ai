package gateway

import (
	"regexp"
	"testing"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/profiles"
	"github.com/jonahgcarpenter/oswald-ai/internal/transport/gateway/imessage"
	gatewayruntime "github.com/jonahgcarpenter/oswald-ai/internal/transport/gateway/runtime"
)

func testProfileDirectory(t *testing.T, log *config.Logger) *profiles.Directory {
	t.Helper()
	directory, err := profiles.NewDirectory(&config.Config{ProfileRoot: t.TempDir(), ProfileName: "default", Profiles: map[string]*config.Config{"api": {ProfileName: "api"}}}, log)
	if err != nil {
		t.Fatal(err)
	}
	return directory
}

func TestNewServicesFromConfigEnablesConfiguredGateways(t *testing.T) {
	log := config.NewLogger(config.LevelError)
	links := testProfileDirectory(t, log)

	runtimeDeps := gatewayruntime.Dependencies{Log: log}
	services, err := NewServicesFromConfig(&config.Config{DiscordToken: "token"}, links, runtimeDeps, log)
	if err != nil {
		t.Fatalf("discord services: %v", err)
	}
	if serviceNames(services) != "Discord" {
		t.Fatalf("unexpected discord services %q", serviceNames(services))
	}

	services, err = NewServicesFromConfig(&config.Config{DiscordToken: "token", BlueBubblesListenPort: "8090", BlueBubblesURL: "http://bb", BlueBubblesPassword: "pw", BlueBubblesWebhookPath: "/custom-webhook", BlueBubblesWebhookCallbackHost: "192.168.4.50", BlueBubblesMentionPatterns: []*regexp.Regexp{regexp.MustCompile(`^(?:@?Oswald\b)`)}}, links, runtimeDeps, log)
	if err != nil {
		t.Fatalf("configured services: %v", err)
	}
	if serviceNames(services) != "Discord, iMessage" {
		t.Fatalf("unexpected configured services %q", serviceNames(services))
	}
	if gateway, ok := services[1].(*imessage.Gateway); !ok || gateway.WebhookPath != "/custom-webhook" || gateway.WebhookCallbackHost != "192.168.4.50" || len(gateway.MentionPatterns) != 1 {
		t.Fatal("iMessage webhook path, callback host, and mention patterns were not passed to the gateway")
	}
}

func TestDiscordToolDisplayResolverUsesProfileEffectiveValue(t *testing.T) {
	cfg := &config.Config{
		DiscordToken:       "token",
		DiscordToolDisplay: config.DiscordToolDisplayMinimal,
		Profiles: map[string]*config.Config{
			"alice": {DiscordToolDisplay: config.DiscordToolDisplayFull},
		},
	}
	resolve := discordToolDisplayResolver(cfg, nil)
	if resolve("default") != config.DiscordToolDisplayMinimal || resolve("alice") != config.DiscordToolDisplayFull || resolve("unknown") != config.DiscordToolDisplayMinimal {
		t.Fatalf("resolved default=%q alice=%q unknown=%q", resolve("default"), resolve("alice"), resolve("unknown"))
	}
}

func TestDiscordReactionOnCompleteResolverUsesProfileEffectiveValue(t *testing.T) {
	cfg := &config.Config{
		DiscordToken:              "token",
		DiscordReactionOnComplete: false,
		Profiles: map[string]*config.Config{
			"alice": {DiscordReactionOnComplete: true},
		},
	}
	resolve := discordReactionOnCompleteResolver(cfg, nil)
	if resolve("default") || !resolve("alice") || resolve("unknown") {
		t.Fatalf("resolved default=%t alice=%t unknown=%t", resolve("default"), resolve("alice"), resolve("unknown"))
	}
}

func TestNewServicesFromConfigValidatesBlueBubblesConfiguration(t *testing.T) {
	log := config.NewLogger(config.LevelError)
	links := testProfileDirectory(t, log)
	runtimeDeps := gatewayruntime.Dependencies{Log: log}

	services, err := NewServicesFromConfig(&config.Config{BlueBubblesListenPort: "8090", BlueBubblesURL: "http://bluebubbles.local", BlueBubblesPassword: "password"}, links, runtimeDeps, log)
	if err != nil || serviceNames(services) != "iMessage" {
		t.Fatalf("valid services=%q err=%v", serviceNames(services), err)
	}

	for _, test := range []struct {
		name   string
		config config.Config
	}{
		{name: "missing port", config: config.Config{DiscordToken: "discord", BlueBubblesURL: "http://bb", BlueBubblesPassword: "pw"}},
		{name: "missing url", config: config.Config{DiscordToken: "discord", BlueBubblesListenPort: "8090", BlueBubblesPassword: "pw"}},
		{name: "missing password", config: config.Config{DiscordToken: "discord", BlueBubblesListenPort: "8090", BlueBubblesURL: "http://bb"}},
		{name: "invalid port", config: config.Config{DiscordToken: "discord", BlueBubblesListenPort: "invalid", BlueBubblesURL: "http://bb", BlueBubblesPassword: "pw"}},
		{name: "invalid url", config: config.Config{DiscordToken: "discord", BlueBubblesListenPort: "8090", BlueBubblesURL: "bb.local", BlueBubblesPassword: "pw"}},
		{name: "url credentials", config: config.Config{DiscordToken: "discord", BlueBubblesListenPort: "8090", BlueBubblesURL: "http://user@bb.local", BlueBubblesPassword: "pw"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			services, err := NewServicesFromConfig(&test.config, links, runtimeDeps, log)
			if err != nil || serviceNames(services) != "Discord" {
				t.Fatalf("services=%q err=%v", serviceNames(services), err)
			}
		})
	}
}

func TestNewServicesFromConfigFailsWithoutValidGateway(t *testing.T) {
	log := config.NewLogger(config.LevelError)
	links := testProfileDirectory(t, log)
	for _, cfg := range []config.Config{
		{},
		{DiscordToken: "   "},
		{BlueBubblesListenPort: "8090", BlueBubblesURL: "invalid", BlueBubblesPassword: "pw"},
		{OpenAIListenPort: "invalid", LLMGatewayModel: "model"},
	} {
		if services, err := NewServicesFromConfig(&cfg, links, gatewayruntime.Dependencies{Log: log}, log); err == nil || len(services) != 0 {
			t.Fatalf("services=%v err=%v", services, err)
		}
	}
}

func TestNewServicesFromConfigOpenAIOnly(t *testing.T) {
	log := config.NewLogger(config.LevelError)
	links := testProfileDirectory(t, log)
	services, err := NewServicesFromConfig(&config.Config{OpenAIListenPort: "8091", LLMGatewayModel: "model"}, links, gatewayruntime.Dependencies{Log: log}, log)
	if err != nil || serviceNames(services) != "openai" {
		t.Fatalf("openai services = %q, err = %v", serviceNames(services), err)
	}
}
