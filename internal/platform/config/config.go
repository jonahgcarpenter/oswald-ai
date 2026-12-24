package config

import (
	"regexp"
	"time"
)

// Config holds validated effective profile settings and shared gateway policy.
type Config struct {
	MCPServers                     []MCPServer
	ProfileRoot                    string
	ProfileName                    string
	Profiles                       map[string]*Config
	ProfileRoutes                  []ProfileRoute
	DiscordPolicy                  AdmissionPolicy
	BlueBubblesPolicy              AdmissionPolicy
	DiscordGroupRequireMention     bool
	DiscordToolDisplay             DiscordToolDisplay
	DiscordReactionOnComplete      bool
	BlueBubblesGroupRequireMention bool
	BlueBubblesListenPort          string
	BlueBubblesURL                 string
	BlueBubblesPassword            string
	BlueBubblesWebhookPath         string
	// BlueBubblesWebhookCallbackHost overrides auto-detected callback
	// address registration. Empty preserves UDP-dial interface detection.
	BlueBubblesWebhookCallbackHost string
	BlueBubblesMentionPatterns     []*regexp.Regexp
	DiscordToken                   string
	OpenAIListenHost               string
	OpenAIListenPort               string
	// OpenAIAPIKey is the per-profile bearer credential for the OpenAI gateway.
	// Empty means the profile has no API access. It must never be logged.
	OpenAIAPIKey         string
	LLMGatewayURL        string
	LLMGatewayModel      string
	LLMGatewayProvider   string
	LLMGatewayAPIKey     string
	LLMGatewayAuthKind   string
	LLMGatewayVirtualKey string
	ModelContextWindow   int
	// SessionInactivity is the sliding inactivity window after which an open
	// session ends without deleting its transcript.
	SessionInactivity time.Duration
	// SessionPruneAfter is the age measured from sessions.ended_at at which
	// the session and all of its messages are deleted.
	SessionPruneAfter        time.Duration
	BraveAPIKey              string
	SearxngURL               string
	ComfyUIURL               string
	ComfyUIGenerationTimeout time.Duration
	// Browser backend configuration for the local headless browser_* tools.
	// Empty launch command and endpoint URL disable the tools. Bounds must
	// never be logged; only counts and durations are model-visible.
	BrowserLaunchCommand     string
	BrowserEndpointURL       string
	BrowserCommandTimeout    time.Duration
	BrowserSnapshotThreshold int
	BrowserInactivityTimeout time.Duration
	BrowserRecordSessions    bool
	BrowserPersistProfile    bool
	BrowserAllowPrivateURLs  bool
	// BrowserAllowInsecureURLs opts into plaintext http page loads. Default
	// false (https only). Other schemes stay blocked regardless.
	BrowserAllowInsecureURLs bool
	// BrowserRestrictEvaluate opts into the sensitive-primitive eval
	// denylist (cookie/storage reads, network emission, form-value
	// extraction). Default false: the denylist gates on primitive names
	// and also blocks legitimate DOM extraction.
	BrowserRestrictEvaluate bool
	LogLevel                Level
	// PluginEntries holds per-plugin operator options keyed by plugin id.
	// Presence of a plugin directory means enabled; there is no enable list.
	PluginEntries map[string]PluginEntry
	// DelegationModel optionally pins the model for delegate subagent turns.
	// Empty mirrors the profile's effective model.
	DelegationModel string
	// DelegationProvider optionally routes delegate turns to a named provider.
	// Empty inherits the profile's effective provider and credentials.
	DelegationProvider string
	// DelegationBaseURL optionally overrides the delegate endpoint. Requires
	// DelegationProvider (whose key authenticates it). Empty inherits.
	DelegationBaseURL string
	// DelegationMaxIterations caps one child turn's model responses.
	DelegationMaxIterations int
	// DelegationMaxConcurrentChildren caps one batch's live workers.
	DelegationMaxConcurrentChildren int
	// DelegationMaxSpawnDepth caps orchestrator nesting (1 = flat only).
	DelegationMaxSpawnDepth int
	// DelegationOrchestratorEnabled gates the orchestrator role; false forces leaf.
	DelegationOrchestratorEnabled bool
	// ProviderEndpoints retains every declared provider's resolved transport
	// (normalized URL + interpolated key, memory only) so delegate dispatch
	// can build a client for a non-default provider.
	ProviderEndpoints map[string]ProviderEndpoint
	// ChannelOverrides routes platform channels to provider/model pairs,
	// keyed by internal gateway name ("discord"/"imessage") then channel or
	// chat id. The root holds the global resolved map; a named profile starts
	// from that map and overlays its own routes, validated against the
	// profile's merged providers.
	ChannelOverrides map[string]map[string]ChannelOverride
	// TerminalEnvPassthrough lists variable names forwarded into sandboxed
	// children (terminal, execute_code, background processes) for this
	// profile. Values resolve against the profile dotenv scope; provider
	// credential names are refused at resolve time.
	TerminalEnvPassthrough []string
}

// RetentionPolicy supplies code-owned worker bounds.
type RetentionPolicy struct {
	SessionInactivity      time.Duration
	PendingDeliveryTimeout time.Duration
	MaintenanceInterval    time.Duration
	BatchSize              int
}

// Session retention defaults. Inactivity is a sliding window; prune is measured
// from a session's ended_at and deletes the session with all of its messages.
const (
	DefaultSessionInactivity = 12 * time.Hour
	DefaultSessionPruneAfter = 14 * 24 * time.Hour
)

// DefaultRetentionPolicy returns default retention and fixed maintenance bounds.
func DefaultRetentionPolicy() RetentionPolicy {
	return RetentionPolicy{SessionInactivity: DefaultSessionInactivity, PendingDeliveryTimeout: 15 * time.Minute, MaintenanceInterval: time.Hour, BatchSize: 100}
}

// OswaldHomeDir is the home directory holding global configuration and the
// default profile.
const OswaldHomeDir = ".oswald"

// Load reads global/profile YAML using isolated profile environments.
func Load() (*Config, error) { return LoadProfiles(OswaldHomeDir) }
