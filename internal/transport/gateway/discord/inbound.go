package discord

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/mcp"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	toolclarify "github.com/jonahgcarpenter/oswald-ai/internal/tools/clarify"
	"github.com/jonahgcarpenter/oswald-ai/internal/transport/gateway/routing"
	gatewayruntime "github.com/jonahgcarpenter/oswald-ai/internal/transport/gateway/runtime"
	"github.com/jonahgcarpenter/oswald-ai/internal/transport/media"
)

var (
	mentionTokenRE = regexp.MustCompile(`<@!?(\d+)>`)
	customEmojiRE  = regexp.MustCompile(`<a?:([^:]+):\d+>`)
)

// resolveMentions replaces every <@ID> and <@!ID> token in text with @username.
func resolveMentions(text string, mentions []struct {
	ID       string `json:"id"`
	Username string `json:"username"`
}) string {
	lookup := make(map[string]string, len(mentions))
	for _, m := range mentions {
		lookup[m.ID] = m.Username
	}

	return mentionTokenRE.ReplaceAllStringFunc(text, func(match string) string {
		sub := mentionTokenRE.FindStringSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		if username, ok := lookup[sub[1]]; ok {
			return "@" + username
		}
		return match
	})
}

// parentInvokedBot reports whether a replied-to message itself invoked the
// agent: a leading bot mention or command syntax on the raw parent text.
func parentInvokedBot(trimmedParent, mention1, mention2 string) bool {
	if strings.HasPrefix(trimmedParent, mention1) || strings.HasPrefix(trimmedParent, mention2) {
		return true
	}
	return routing.IsCommandAttempt(trimmedParent)
}

// handleMessage processes an incoming Discord message.
func (dg *Gateway) handleMessage(msg MessageCreate) {
	dg.handleReceivedMessage(msg, config.NewRequestID(), time.Now())
}

func (dg *Gateway) handleReceivedMessage(msg MessageCreate, requestID string, receivedAt time.Time) {
	log := dg.log()
	if msg.Author.Bot {
		return
	}
	log = log.With(config.F("request_id", requestID))

	mention1 := fmt.Sprintf("<@%s>", dg.BotID)
	mention2 := fmt.Sprintf("<@!%s>", dg.BotID)
	// A mention must be the first thing the sender says in a guild message.
	trimmedContent := strings.TrimSpace(msg.Content)
	mentionsBot := strings.HasPrefix(trimmedContent, mention1) || strings.HasPrefix(trimmedContent, mention2)
	if msg.GuildID != "" && !dg.Links.RequiresMention("discord") {
		mentionsBot = true
	}
	isReplyToBot := msg.ReferencedMessage != nil && msg.ReferencedMessage.Author.ID == dg.BotID
	// A group reply to the sender's own agent-invoking message counts as
	// invocation, like a reply to the bot, so follow-ups steer without a
	// second mention. The parent must have invoked the agent itself so
	// ordinary self-quotes stay uninvoked.
	isReplyToSelf := msg.ReferencedMessage != nil && !isReplyToBot &&
		msg.ReferencedMessage.Author.ID == msg.Author.ID && parentInvokedBot(strings.TrimSpace(msg.ReferencedMessage.Content), mention1, mention2)
	replyToID := ""
	if msg.GuildID != "" {
		replyToID = msg.ID
	}

	publicUserText := msg.Content
	// Strip only the leading invocation mention; later mentions and plain
	// "Oswald" references stay in the prompt.
	text := trimmedContent
	if strings.HasPrefix(text, mention1) {
		text = strings.TrimPrefix(text, mention1)
	} else if strings.HasPrefix(text, mention2) {
		text = strings.TrimPrefix(text, mention2)
	}
	text = strings.TrimSpace(text)
	text = customEmojiRE.ReplaceAllString(text, ":$1:")
	text = resolveMentions(text, msg.Mentions)
	preflight := routing.Preflight(routing.PreflightInput{
		IsGroup:       msg.GuildID != "",
		IsMention:     mentionsBot,
		IsReplyToBot:  isReplyToBot,
		IsReplyToSelf: isReplyToSelf,
		Text:          text,
	})
	isCommandAttempt := routing.IsCommandAttempt(text)
	if preflight.Action == routing.ActionIgnore {
		log.Debug("gateway.message.ignored", "ignored discord message",
			config.F("request_id", requestID),
			config.F("chat_id", msg.ChannelID),
			config.F("is_group", msg.GuildID != ""),
			config.F("is_mention", mentionsBot),
			config.F("is_reply", msg.ReferencedMessage != nil),
			config.F("is_reply_to_self", isReplyToSelf),
			config.F("is_command", isCommandAttempt),
			config.F("reason", preflight.Reason),
			config.F("message_chars", len(msg.Content)),
		)
		return
	}

	normalizationStarted := time.Now()
	principal, err := dg.Links.Resolve("discord", msg.Author.ID, msg.GuildID == "")
	if err != nil {
		return
	}
	images, unsupported := dg.loadImages(msg.Attachments, log)
	embedImageCount := 0
	var embedMedia []media.DocumentRef
	if len(msg.Embeds) > 0 {
		embedImages, embedDocs, embedUnsupported := dg.loadEmbedImagesLimit(msg.Embeds, media.MaxImagesPerRequest-len(images), principal.CanonicalUserID, log)
		embedImageCount = len(embedImages)
		embedMedia = embedDocs
		images = append(images, embedImages...)
		unsupported = append(unsupported, embedUnsupported...)
	}
	documents, docUnsupported := dg.loadDocuments(msg.Attachments, principal.CanonicalUserID, log)
	documents = append(documents, embedMedia...)
	unsupported = append(unsupported, docUnsupported...)
	mediaRefs, mediaUnsupported := dg.loadMedia(msg.Attachments, principal.CanonicalUserID, log)
	documents = append(documents, mediaRefs...)
	unsupported = append(unsupported, mediaUnsupported...)
	unsupported = dropAttachedLabels(unsupported, mediaRefs)
	unsupported = compactAttachmentLabels(unsupported)
	if len(msg.Attachments)+len(msg.Embeds) > 0 {
		status := "ok"
		if len(unsupported) > 0 {
			status = "degraded"
		}
		log.Debug("gateway.attachment.processed", "normalized discord input attachments and embeds", config.F("accepted_count", len(images)), config.F("downgraded_count", len(unsupported)), config.F("accepted_document_count", len(documents)), config.F("accepted_media_count", len(mediaRefs)), config.F("downgraded_document_count", len(docUnsupported)+len(mediaUnsupported)), config.F("declared_format_count", len(msg.Attachments)), config.F("declared_embed_count", len(msg.Embeds)), config.F("duration_ms", time.Since(normalizationStarted).Milliseconds()), config.F("status", status))
	}
	if embedImageCount > 0 || len(embedMedia) > 0 {
		text = stripEmbedURLsFromText(text, msg.Embeds)
	}

	// Compute the session key using the hybrid strategy:
	//   DMs (no GuildID):      SenderID           — continuous per-user memory
	//   Guild channels/threads: ChannelID:SenderID — per-user isolation, prevents cross-talk
	var sessionKey string
	if msg.GuildID == "" {
		sessionKey = "discord:dm:" + msg.Author.ID
	} else {
		sessionKey = "discord:" + msg.ChannelID + ":" + msg.Author.ID
	}
	// A parked clarify or MCP approval ask owns this conversation until
	// answered: free-text replies fulfill it instead of starting a new turn.
	// Commands flow through so /stop and /new still cancel the wait.
	if !isCommandAttempt && strings.TrimSpace(text) != "" {
		if mcp.FulfillElicitation(principal.CanonicalUserID, sessionKey, text) {
			log.Debug("gateway.elicitation.fulfilled", "delivered user reply to parked MCP approval ask", config.F("request_id", requestID), config.F("message_chars", len(text)))
			return
		}
		if toolclarify.Fulfill(principal.CanonicalUserID, sessionKey, text) {
			log.Debug("gateway.clarify.fulfilled", "delivered user reply to parked clarify ask", config.F("request_id", requestID), config.F("message_chars", len(text)))
			return
		}
	}

	var reply *routing.ReplyContext
	if msg.ReferencedMessage != nil {
		reply = dg.resolveReplyContext(msg, customEmojiRE, images, requestID, principal.CanonicalUserID)
	}
	dg.rememberReply(msg.ID, replyContext{
		SessionKey:  sessionKey,
		ChannelID:   msg.ChannelID,
		SenderID:    msg.Author.ID,
		DisplayName: msg.Author.Username,
		Text:        text,
		Attachments: msg.Attachments,
		Embeds:      msg.Embeds,
		IsFromBot:   false,
		CreatedAt:   time.Now(),
	})
	rememberCronChannel(sessionKey, msg.ChannelID)

	responder := newRuntimeResponder(dg, requestID, msg.ChannelID, replyToID, sessionKey, msg.Author.ID)
	responder.profile = principal.CanonicalUserID
	responder.sourceMessageID = msg.ID
	// The plain conversation name rides alongside the formatted chat label
	// for the session origin record: peer name in DMs, channel name in groups.
	chatDisplayName := msg.Author.Username
	if msg.GuildID != "" {
		chatDisplayName = dg.channelName(msg.ChannelID, log)
		if chatDisplayName == "" {
			chatDisplayName = dg.guildName(msg.GuildID, log)
		}
	}
	gatewayruntime.Execute(gatewayruntime.Request{
		ReceivedAt:        receivedAt,
		RequestID:         requestID,
		ChatID:            msg.ChannelID,
		Principal:         principal,
		DisplayName:       msg.Author.Username,
		SessionKey:        sessionKey,
		ChatLabel:         dg.chatLabel(msg, log),
		IsDirect:          msg.GuildID == "",
		IsGroup:           msg.GuildID != "",
		IsMention:         mentionsBot,
		IsReplyToBot:      isReplyToBot,
		IsReplyToSelf:     isReplyToSelf,
		Text:              text,
		PublicUserText:    publicUserText,
		PlatformMessageID: msg.ID,
		ChatDisplayName:   chatDisplayName,
		// Adapters are process-global: the receiving credential always
		// belongs to the reserved default profile.
		TransportProfile: "default",
		Images:           images,
		Documents:        documents,
		Unsupported:      unsupported,
		Reply:            reply,
		StreamFunc:       responder.Stream,
	}, dg.runtimeDependencies(), responder)
}
