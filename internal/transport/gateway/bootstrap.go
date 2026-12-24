package gateway

import (
	"net/url"
	"strconv"
	"strings"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/identity"
	"github.com/jonahgcarpenter/oswald-ai/internal/transport/gateway/discord"
	"github.com/jonahgcarpenter/oswald-ai/internal/transport/gateway/imessage"
	"github.com/jonahgcarpenter/oswald-ai/internal/transport/gateway/openai"
	gatewayruntime "github.com/jonahgcarpenter/oswald-ai/internal/transport/gateway/runtime"
	"github.com/jonahgcarpenter/oswald-ai/internal/transport/media/docache"
)

type profileConfigLookup interface {
	Config(string) (*config.Config, bool)
}

func discordToolDisplayResolver(cfg *config.Config, links identity.Resolver) func(string) config.DiscordToolDisplay {
	lookup, _ := links.(profileConfigLookup)
	return func(profile string) config.DiscordToolDisplay {
		if profile == "" {
			profile = "default"
		}
		if lookup != nil {
			if live, ok := lookup.Config(profile); ok && live != nil && live.DiscordToolDisplay != "" {
				return live.DiscordToolDisplay
			}
		}
		if cfg != nil {
			if profile != "default" {
				if live := cfg.Profiles[profile]; live != nil && live.DiscordToolDisplay != "" {
					return live.DiscordToolDisplay
				}
			}
			if cfg.DiscordToolDisplay != "" {
				return cfg.DiscordToolDisplay
			}
		}
		return config.DefaultDiscordToolDisplay
	}
}

func discordReactionOnCompleteResolver(cfg *config.Config, links identity.Resolver) func(string) bool {
	lookup, _ := links.(profileConfigLookup)
	return func(profile string) bool {
		if profile == "" {
			profile = "default"
		}
		if lookup != nil {
			if live, ok := lookup.Config(profile); ok && live != nil {
				return live.DiscordReactionOnComplete
			}
		}
		if cfg != nil {
			if profile != "default" {
				if live := cfg.Profiles[profile]; live != nil {
					return live.DiscordReactionOnComplete
				}
			}
			return cfg.DiscordReactionOnComplete
		}
		return false
	}
}

// NewServicesFromConfig creates all enabled gateway services for the current runtime config.
func NewServicesFromConfig(cfg *config.Config, links identity.Resolver, runtimeDeps gatewayruntime.Dependencies, log *config.Logger) ([]Service, error) {
	gatewayLog := log.Server("gateway.bootstrap")
	services := make([]Service, 0, 4)
	if strings.TrimSpace(cfg.OpenAIListenPort) != "" {
		host := strings.TrimSpace(cfg.OpenAIListenHost)
		if host == "" {
			host = "127.0.0.1"
		}
		api, err := openai.New(host, cfg.OpenAIListenPort, links, runtimeDeps, cfg.LLMGatewayModel, log)
		if err != nil {
			gatewayLog.Warn("gateway.openai.config_invalid", "openai gateway configuration is invalid; gateway disabled", config.F("status", "degraded"), config.ErrorField(err))
		} else {
			services = append(services, api)
		}
	}
	discordToken := strings.TrimSpace(cfg.DiscordToken)
	if discordToken != "" {
		discordGateway := &discord.Gateway{
			Token:                        discordToken,
			Links:                        links,
			Runtime:                      runtimeDeps,
			ToolDisplayForProfile:        discordToolDisplayResolver(cfg, links),
			ReactionOnCompleteForProfile: discordReactionOnCompleteResolver(cfg, links),
			Log:                          log,
		}
		if strings.TrimSpace(cfg.ProfileRoot) != "" {
			discordGateway.DocCache = docache.New(cfg.ProfileRoot)
			discordGateway.MediaCache = docache.NewMedia(cfg.ProfileRoot)
		}
		services = append(services, discordGateway)
	} else {
		gatewayLog.Debug("gateway.discord.disabled", "discord gateway is disabled", config.F("is_token_set", false))
	}

	blueBubblesPortSet := strings.TrimSpace(cfg.BlueBubblesListenPort) != ""
	blueBubblesURLSet := strings.TrimSpace(cfg.BlueBubblesURL) != ""
	blueBubblesPasswordSet := strings.TrimSpace(cfg.BlueBubblesPassword) != ""
	if blueBubblesPortSet && blueBubblesURLSet && blueBubblesPasswordSet {
		port, baseURL, err := validateBlueBubblesConfig(cfg.BlueBubblesListenPort, cfg.BlueBubblesURL)
		if err != nil {
			gatewayLog.Warn("gateway.imessage.config_invalid", "imessage gateway configuration is invalid; gateway disabled", config.F("status", "degraded"), config.ErrorField(err))
		} else {
			iMessageGateway := &imessage.Gateway{
				Port:                port,
				BlueBubblesURL:      baseURL,
				BlueBubblesPassword: cfg.BlueBubblesPassword,
				WebhookPath:         cfg.BlueBubblesWebhookPath,
				WebhookCallbackHost: cfg.BlueBubblesWebhookCallbackHost,
				MentionPatterns:     cfg.BlueBubblesMentionPatterns,
				Links:               links,
				Runtime:             runtimeDeps,
				Log:                 log,
			}
			if strings.TrimSpace(cfg.ProfileRoot) != "" {
				iMessageGateway.DocCache = docache.New(cfg.ProfileRoot)
				iMessageGateway.MediaCache = docache.NewMedia(cfg.ProfileRoot)
			}
			services = append(services, iMessageGateway)
		}
	} else {
		gatewayLog.Debug("gateway.imessage.disabled", "imessage gateway is disabled", config.F("is_port_set", blueBubblesPortSet), config.F("is_url_set", blueBubblesURLSet), config.F("is_password_set", blueBubblesPasswordSet))
	}

	if len(services) == 0 {
		return nil, errNoGateways
	}

	gatewayLog.Debug("gateway.bootstrap.enabled", "resolved enabled gateways",
		config.F("gateway_count", len(services)),
		config.F("gateways", serviceNames(services)),
	)

	return services, nil
}

// OpenAIEnabled reports whether the configured port can enable the loopback listener.
func OpenAIEnabled(cfg *config.Config) bool {
	port, err := strconv.Atoi(strings.TrimSpace(cfg.OpenAIListenPort))
	return err == nil && port >= 1 && port <= 65535
}

func validateBlueBubblesConfig(portValue, urlValue string) (string, string, error) {
	portNumber, err := strconv.Atoi(strings.TrimSpace(portValue))
	if err != nil || portNumber < 1 || portNumber > 65535 {
		return "", "", errListenPort
	}
	baseURL := strings.TrimSpace(urlValue)
	parsed, err := url.Parse(baseURL)
	if err != nil || !parsed.IsAbs() || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", "", errBluebubblesURL
	}
	return strconv.Itoa(portNumber), strings.TrimRight(baseURL, "/"), nil
}

func serviceNames(services []Service) string {
	names := make([]string, 0, len(services))
	for _, service := range services {
		names = append(names, service.Name())
	}
	return strings.Join(names, ", ")
}
