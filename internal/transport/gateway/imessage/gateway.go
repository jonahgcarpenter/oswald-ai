package imessage

import (
	"net"
	"net/http"
	"regexp"
	"sync"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/broker"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/identity"
	gatewayruntime "github.com/jonahgcarpenter/oswald-ai/internal/transport/gateway/runtime"
	"github.com/jonahgcarpenter/oswald-ai/internal/transport/media/docache"
)

// Name returns the human-readable gateway name.
func (g *Gateway) Name() string {
	return "iMessage"
}

// CronGatewayName identifies this gateway for scheduler delivery.
func (g *Gateway) CronGatewayName() string {
	return "imessage"
}

// Start initializes the BlueBubbles webhook listener.
func (g *Gateway) Start(b *broker.Broker) error {
	g.Broker = b
	log := g.log()
	if g.messageIndex == nil {
		g.messageIndex = make(map[string]messageContext)
	}
	if g.contactNames == nil {
		g.contactNames = make(map[string]contactNameCacheEntry)
	}
	if g.chatNames == nil {
		g.chatNames = make(map[string]chatNameCacheEntry)
	}
	privateAPIAvailable := g.refreshBlueBubblesCapabilitiesWithRetry(capabilityAttempts, capabilityRetryDelay)

	mux := http.NewServeMux()
	mux.HandleFunc(g.listenPath(), g.handleWebhook)

	listener, err := net.Listen("tcp", ":"+g.Port)
	if err != nil {
		return err
	}
	g.ensureWebhookRegistered(log)
	log.Debug("gateway.listen", "imessage gateway listener starting", config.F("port", g.Port))
	listenAddr := listener.Addr().String()
	if host, _, splitErr := net.SplitHostPort(listenAddr); splitErr == nil {
		listenAddr = host
	}
	privateAPI := "disabled"
	if privateAPIAvailable {
		privateAPI = "enabled"
	}
	log.Info("gateway.connected", "bluebubbles gateway ready",
		config.F("gateway", "imessage"),
		config.F("private_api", privateAPI),
		config.F("webhook_path", g.listenPath()),
		config.F("listen_addr", listenAddr),
		config.F("port", g.Port))
	return http.Serve(listener, mux)
}

// listenPath returns the configured webhook route, falling back to the built-in
// default for directly constructed gateways.
func (g *Gateway) listenPath() string {
	if g.WebhookPath != "" {
		return g.WebhookPath
	}
	return defaultWebhookPath
}

func (g *Gateway) runtimeDependencies() gatewayruntime.Dependencies {
	deps := g.Runtime
	deps.Broker = g.Broker
	if deps.Log == nil {
		deps.Log = g.Log
	}
	return deps
}

// Gateway receives BlueBubbles webhooks and sends replies via its REST API.
type Gateway struct {
	Port                string
	BlueBubblesURL      string
	BlueBubblesPassword string
	WebhookPath         string
	// WebhookCallbackHost overrides interface auto-detection for the
	// address BlueBubbles dials back to. Empty preserves detection.
	WebhookCallbackHost string
	MentionPatterns     []*regexp.Regexp
	Links               identity.Resolver
	Runtime             gatewayruntime.Dependencies
	Log                 *config.Logger
	Broker              *broker.Broker
	HTTPClient          *http.Client
	DocCache            *docache.Cache
	MediaCache          *docache.Cache
	capabilityMu        sync.Mutex
	capabilitiesLoaded  bool
	privateAPIEnabled   bool
	helperConnected     bool
	messageMu           sync.RWMutex
	messageIndex        map[string]messageContext
	messagePruneAt      time.Time
	contactMu           sync.RWMutex
	contactNames        map[string]contactNameCacheEntry
	contactPruneAt      time.Time
	chatNameMu          sync.RWMutex
	chatNames           map[string]chatNameCacheEntry
	chatNamePruneAt     time.Time
	coalesceMu          sync.Mutex
	coalesceBatches     map[string]*coalesceBatch
	coalesceQuiet       time.Duration
	coalesceMaxHold     time.Duration
	// typingMu guards typingActive, typingTimers and typingRenew. typingActive
	// holds chats with a live indicator and no terminal send yet; typingTimers
	// holds the single pending backup-stop timer per chat; typingRenew holds
	// the scheduled indicator refresh so a long turn never lets the server-side
	// indicator (~60s lifetime) lapse before the reply lands. All three are
	// drained deliberately on shutdown; there is no startup sweep.
	// typingRenewGen holds a per-chat generation so a superseded refresh
	// callback cannot re-arm itself over a newer turn.
	typingMu       sync.Mutex
	typingActive   map[string]struct{}
	typingTimers   map[string]*time.Timer
	typingRenew    map[string]*time.Timer
	typingRenewGen map[string]uint64
	// typingBackupAfter overrides the precautionary backup stop delay
	// (default 2.5s). Tests set it per gateway.
	typingBackupAfter time.Duration
	// typingRenewAfter overrides the indicator refresh interval (default
	// 25s). Tests set it per gateway.
	typingRenewAfter time.Duration
}

func (g *Gateway) log(scoped ...*config.Logger) *config.Logger {
	if len(scoped) > 0 && scoped[0] != nil {
		return scoped[0]
	}
	return g.Log.Server("gateway.imessage", config.F("gateway", "imessage"))
}
