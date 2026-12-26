package discord

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/broker"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/identity"
	gatewayruntime "github.com/jonahgcarpenter/oswald-ai/internal/transport/gateway/runtime"
	"github.com/jonahgcarpenter/oswald-ai/internal/transport/media/docache"
)

// Name returns the human-readable gateway name.
func (dg *Gateway) Name() string {
	return "Discord"
}

// CronGatewayName identifies this gateway for scheduler delivery.
func (dg *Gateway) CronGatewayName() string {
	return "discord"
}

// Start initializes the resilient connection loop.
// It blocks forever, automatically reconnecting if the websocket drops.
func (dg *Gateway) Start(b *broker.Broker) error {
	dg.Broker = b
	log := dg.log()
	if dg.replyIndex == nil {
		dg.replyIndex = make(map[string]replyContext)
	}
	if dg.labelNames == nil {
		dg.labelNames = make(map[string]labelNameCacheEntry)
	}
	dg.setHeartbeatAcked(true)

	for {
		err := dg.connectAndListen()

		if err != nil {
			switch {
			case errors.Is(err, errDiscordReconnectRequested):
				log.Debug("gateway.session.resume_requested", "discord requested session resume")
			case errors.Is(err, errDiscordInvalidSession):
				log.Warn("gateway.session.invalid", "discord session invalid, reidentifying")
			case errors.Is(err, errDiscordMissedHeartbeatAck):
				log.Warn("gateway.heartbeat.missed_ack", "discord heartbeat ack missing, reconnecting")
			default:
				log.Warn("gateway.connection.dropped", "discord connection dropped", config.ErrorField(err))
			}
		} else {
			log.Debug("gateway.connection.closed", "discord connection closed normally")
		}

		log.Debug("gateway.reconnect.scheduled", "scheduled discord reconnect", config.F("delay_ms", 5000))
		time.Sleep(5 * time.Second)
	}
}

func (dg *Gateway) runtimeDependencies() gatewayruntime.Dependencies {
	deps := dg.Runtime
	deps.Broker = dg.Broker
	if deps.Log == nil {
		deps.Log = dg.Log
	}
	return deps
}

// Gateway runs the Discord gateway connection loop.
type Gateway struct {
	Token                        string
	BotID                        string
	Broker                       *broker.Broker
	Links                        identity.Resolver
	Runtime                      gatewayruntime.Dependencies
	ToolDisplayForProfile        func(string) config.DiscordToolDisplay
	ReactionOnCompleteForProfile func(string) bool
	Log                          *config.Logger
	APIBaseURL                   string
	HTTPClient                   *http.Client
	DocCache                     *docache.Cache
	MediaCache                   *docache.Cache
	replyMu                      sync.RWMutex
	replyIndex                   map[string]replyContext
	replyPruneAt                 time.Time
	labelMu                      sync.RWMutex
	labelNames                   map[string]labelNameCacheEntry
	labelPruneAt                 time.Time
	sessionMu                    sync.RWMutex
	sessionID                    string
	resumeURL                    string
	lastSeq                      *int
	hbAcked                      bool
	outboundMu                   sync.Mutex
	outbound                     []*outboundEntry
	outboundActive               *outboundEntry
	outboundBytes                int
	outboundClosed               bool
	outboundCancel               context.CancelFunc
	outboundDone                 chan struct{}
	askMu                        sync.Mutex
	askTokens                    map[string]discordAskToken
	activeAsks                   map[string]string
	// deliveryContext is set only on a request-local REST client.
	deliveryContext context.Context
}

func (dg *Gateway) toolDisplayFor(profile string) config.DiscordToolDisplay {
	if dg != nil && dg.ToolDisplayForProfile != nil {
		if mode := dg.ToolDisplayForProfile(profile); mode != "" {
			return mode
		}
	}
	return config.DefaultDiscordToolDisplay
}

func (dg *Gateway) reactionOnCompleteFor(profile string) bool {
	if dg != nil && dg.ReactionOnCompleteForProfile != nil {
		return dg.ReactionOnCompleteForProfile(profile)
	}
	return false
}

func (dg *Gateway) log(scoped ...*config.Logger) *config.Logger {
	if len(scoped) > 0 && scoped[0] != nil {
		return scoped[0]
	}
	return dg.Log.Server("gateway.discord", config.F("gateway", "discord"))
}
