package config

import (
	"net/url"
	"sort"
	"strings"
	"unicode/utf8"
)

// Transport identifies the wire protocol used to talk to a model endpoint.
type Transport string

const (
	TransportChatCompletions       Transport = "chat_completions"
	TransportResponses             Transport = "responses"
	TransportAnthropicMessages     Transport = "anthropic_messages"
	TransportGeminiGenerateContent Transport = "gemini_generate_content"
)

// NormalizeTransport canonicalizes a configured transport value. Empty maps to
// the chat-completions default at resolution time, not here.
func NormalizeTransport(raw string) (Transport, bool) {
	switch Transport(strings.ToLower(strings.TrimSpace(raw))) {
	case TransportChatCompletions:
		return TransportChatCompletions, true
	case TransportResponses:
		return TransportResponses, true
	case TransportAnthropicMessages:
		return TransportAnthropicMessages, true
	case TransportGeminiGenerateContent:
		return TransportGeminiGenerateContent, true
	default:
		return "", false
	}
}

type catalogProvider struct {
	ID               string
	Aliases          []string
	BaseURLs         []string
	DefaultTransport Transport
	Models           map[string]Transport
}

// transportCatalog is embedded provider/model protocol metadata. Matching is
// data-driven by canonical base URL or configured provider name; no provider
// branches live in routing or agents. Explicit provider/model config always
// wins over these entries.
var transportCatalog = []catalogProvider{
	{
		ID:               "opencode-go",
		Aliases:          []string{"opencode", "opencode-go"},
		BaseURLs:         []string{"https://opencode.ai/zen/go"},
		DefaultTransport: TransportChatCompletions,
		Models: map[string]Transport{
			"muse-spark-1.3-contributor": TransportResponses,
			"muse-spark-1.2-contributor": TransportResponses,
			"muse-spark-1.3":             TransportResponses,
			"muse-spark-1.2":             TransportResponses,
		},
	},
	{
		ID:               "openai",
		Aliases:          []string{"openai"},
		BaseURLs:         []string{"https://api.openai.com"},
		DefaultTransport: TransportResponses,
	},
	{
		ID:               "azure",
		Aliases:          []string{"azure", "azure-openai"},
		BaseURLs:         []string{"https://api.openai.azure.com"},
		DefaultTransport: TransportResponses,
	},
	{
		ID:               "xai",
		Aliases:          []string{"xai", "x-ai"},
		BaseURLs:         []string{"https://api.x.ai"},
		DefaultTransport: TransportResponses,
	},
	{
		ID:               "anthropic",
		Aliases:          []string{"anthropic", "claude"},
		BaseURLs:         []string{"https://api.anthropic.com"},
		DefaultTransport: TransportAnthropicMessages,
	},
	{
		ID:               "google",
		Aliases:          []string{"google", "gemini"},
		BaseURLs:         []string{"https://generativelanguage.googleapis.com"},
		DefaultTransport: TransportGeminiGenerateContent,
	},
	{
		ID:               "openrouter",
		Aliases:          []string{"openrouter"},
		BaseURLs:         []string{"https://openrouter.ai/api", "https://openrouter.ai/api/v1"},
		DefaultTransport: TransportChatCompletions,
	},
	{
		ID:               "deepseek",
		Aliases:          []string{"deepseek"},
		BaseURLs:         []string{"https://api.deepseek.com"},
		DefaultTransport: TransportChatCompletions,
	},
}

// normalizeProviderURL strips trailing slashes, a terminal /v1 segment, and
// scheme differences so configured endpoints compare to catalog base URLs.
func normalizeProviderURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return strings.TrimRight(strings.ToLower(strings.TrimSuffix(strings.TrimRight(raw, "/"), "/v1")), "/")
	}
	path := strings.TrimRight(parsed.Path, "/")
	path = strings.TrimSuffix(path, "/v1")
	host := strings.ToLower(parsed.Host)
	return host + strings.TrimRight(path, "/")
}

func matchCatalogProvider(providerName, endpointURL, authKind string) *catalogProvider {
	if authKind == ProviderAuthChatGPT || authKind == ProviderAuthClaudeSDK {
		return nil
	}
	normalized := normalizeProviderURL(endpointURL)
	for i := range transportCatalog {
		candidate := &transportCatalog[i]
		for _, base := range candidate.BaseURLs {
			if normalized != "" && normalizeProviderURL(base) == normalized {
				return candidate
			}
		}
	}
	name := strings.ToLower(strings.TrimSpace(providerName))
	if name == "" {
		return nil
	}
	for i := range transportCatalog {
		candidate := &transportCatalog[i]
		if strings.ToLower(candidate.ID) == name {
			return candidate
		}
		for _, alias := range candidate.Aliases {
			if strings.ToLower(alias) == name {
				return candidate
			}
		}
	}
	return nil
}

func modelIDCandidates(providerName string, catalog *catalogProvider, model string) []string {
	model = strings.TrimSpace(model)
	if model == "" {
		return nil
	}
	out := []string{model}
	add := func(prefix string) {
		prefix = strings.TrimSpace(prefix)
		if prefix == "" {
			return
		}
		if rest, ok := strings.CutPrefix(model, prefix+"/"); ok && rest != "" {
			out = append(out, rest)
		}
	}
	add(providerName)
	if catalog != nil {
		add(catalog.ID)
		for _, alias := range catalog.Aliases {
			add(alias)
		}
	}
	seen := map[string]bool{}
	result := make([]string, 0, len(out))
	for _, value := range out {
		if !seen[value] {
			seen[value] = true
			result = append(result, value)
		}
	}
	return result
}

func lookupTransportOverride(values map[string]string, providerName string, catalog *catalogProvider, model string) (Transport, bool) {
	if len(values) == 0 {
		return "", false
	}
	for _, candidate := range modelIDCandidates(providerName, catalog, model) {
		if raw, ok := values[candidate]; ok {
			if transport, valid := NormalizeTransport(raw); valid {
				return transport, true
			}
		}
	}
	return "", false
}

// ResolveModelTransport resolves the wire protocol for one model. It returns
// the transport and the internal resolution source for diagnostics/tests.
func ResolveModelTransport(providerName string, endpoint ProviderEndpoint, model string) (Transport, string) {
	catalog := matchCatalogProvider(providerName, endpoint.URL, endpoint.AuthKind)
	if catalog == nil && endpoint.CatalogProvider != "" {
		for i := range transportCatalog {
			if transportCatalog[i].ID == endpoint.CatalogProvider {
				catalog = &transportCatalog[i]
				break
			}
		}
	}
	if transport, ok := lookupTransportOverride(endpoint.ModelTransports, providerName, catalog, model); ok {
		return transport, "model_override"
	}
	if transport, ok := NormalizeTransport(endpoint.DefaultTransport); ok {
		return transport, "provider_override"
	}
	if catalog != nil {
		if transport, ok := lookupTransportOverride(transportMap(catalog.Models), providerName, catalog, model); ok {
			return transport, "catalog_model"
		}
		if transport, ok := NormalizeTransport(string(catalog.DefaultTransport)); ok {
			return transport, "catalog_provider"
		}
	}
	switch endpoint.AuthKind {
	case ProviderAuthChatGPT:
		return TransportResponses, "auth_default"
	case ProviderAuthClaudeSDK:
		return TransportAnthropicMessages, "auth_default"
	default:
		return TransportChatCompletions, "fallback"
	}
}

func transportMap(values map[string]Transport) map[string]string {
	if len(values) == 0 {
		return nil
	}
	out := make(map[string]string, len(values))
	for key, value := range values {
		out[key] = string(value)
	}
	return out
}

func validateProviderTransports(name string, provider providerYAML, kind string) error {
	base := "providers." + name
	if strings.TrimSpace(provider.DefaultTransport) != "" {
		if _, ok := NormalizeTransport(provider.DefaultTransport); !ok {
			return configErr("config_value_invalid", base+".default_transport")
		}
		if kind == ProviderAuthChatGPT || kind == ProviderAuthClaudeSDK {
			return configErr("config_value_invalid", base+".default_transport")
		}
	}
	if len(provider.Models) > 512 {
		return configErr("config_value_invalid", base+".models")
	}
	seen := map[string]bool{}
	keys := make([]string, 0, len(provider.Models))
	for key := range provider.Models {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, modelID := range keys {
		if strings.TrimSpace(modelID) == "" || modelID != strings.TrimSpace(modelID) || len(modelID) > 256 || !utf8.ValidString(modelID) || strings.ContainsAny(modelID, "\r\n\x00") {
			return configErr("config_value_invalid", base+".models")
		}
		if seen[modelID] {
			return configErr("config_value_invalid", base+".models")
		}
		seen[modelID] = true
		entry := provider.Models[modelID]
		if _, ok := NormalizeTransport(entry.Transport); !ok {
			return configErr("config_value_invalid", base+".models."+modelID+".transport")
		}
		if kind == ProviderAuthChatGPT || kind == ProviderAuthClaudeSDK {
			return configErr("config_value_invalid", base+".models."+modelID+".transport")
		}
	}
	return nil
}

func explicitTransportMap(provider providerYAML) map[string]string {
	if len(provider.Models) == 0 {
		return nil
	}
	out := make(map[string]string, len(provider.Models))
	for model, entry := range provider.Models {
		if transport, ok := NormalizeTransport(entry.Transport); ok {
			out[model] = string(transport)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
