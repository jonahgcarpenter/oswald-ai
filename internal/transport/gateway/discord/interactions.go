package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/agent"
	"github.com/jonahgcarpenter/oswald-ai/internal/mcp"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/approvals"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	toolclarify "github.com/jonahgcarpenter/oswald-ai/internal/tools/clarify"
)

const (
	interactionTypeMessageComponent             = 3
	interactionResponseChannelMessageWithSource = 4
	interactionResponseUpdateMessage            = 7
	interactionMessageFlagEphemeral             = 1 << 6

	componentTypeActionRow    = 1
	componentTypeButton       = 2
	componentTypeStringSelect = 3

	buttonStylePrimary   = 1
	buttonStyleSecondary = 2
	buttonStyleSuccess   = 3
	buttonStyleDanger    = 4

	discordAskTokenLifetime = 10 * time.Minute
)

type discordAskToken struct {
	kind        agent.AskKind
	requesterID string
	profile     string
	channelID   string
	sessionKey  string
	messageID   string
	choices     []string
	multiSelect bool
	expiresAt   time.Time
}

func discordAskTokenID() string {
	return strings.TrimPrefix(config.NewRequestID(), "req_")
}

func discordAskKey(kind agent.AskKind, sessionKey string) string {
	return string(kind) + "\x00" + strings.TrimSpace(sessionKey)
}

func (dg *Gateway) registerAskToken(token string, entry discordAskToken) {
	dg.askMu.Lock()
	if dg.askTokens == nil {
		dg.askTokens = make(map[string]discordAskToken)
	}
	if dg.activeAsks == nil {
		dg.activeAsks = make(map[string]string)
	}
	dg.pruneAskTokensLocked()
	dg.askTokens[token] = entry
	dg.activeAsks[discordAskKey(entry.kind, entry.sessionKey)] = token
	dg.askMu.Unlock()
}

func (dg *Gateway) lookupAskToken(token string) (discordAskToken, bool) {
	dg.askMu.Lock()
	defer dg.askMu.Unlock()
	dg.pruneAskTokensLocked()
	entry, ok := dg.askTokens[token]
	return entry, ok
}

func (dg *Gateway) consumeAskToken(token string) (discordAskToken, bool) {
	dg.askMu.Lock()
	defer dg.askMu.Unlock()
	dg.pruneAskTokensLocked()
	entry, ok := dg.askTokens[token]
	if !ok {
		return discordAskToken{}, false
	}
	delete(dg.askTokens, token)
	if active, ok := dg.activeAsks[discordAskKey(entry.kind, entry.sessionKey)]; ok && active == token {
		delete(dg.activeAsks, discordAskKey(entry.kind, entry.sessionKey))
	}
	return entry, true
}

func (dg *Gateway) expireAskToken(kind agent.AskKind, sessionKey string) (discordAskToken, bool) {
	dg.askMu.Lock()
	defer dg.askMu.Unlock()
	dg.pruneAskTokensLocked()
	key := discordAskKey(kind, sessionKey)
	token, ok := dg.activeAsks[key]
	if !ok {
		return discordAskToken{}, false
	}
	delete(dg.activeAsks, key)
	entry, ok := dg.askTokens[token]
	if ok {
		delete(dg.askTokens, token)
	}
	return entry, ok
}

func (dg *Gateway) pruneAskTokensLocked() {
	now := time.Now()
	for token, entry := range dg.askTokens {
		if now.Before(entry.expiresAt) {
			continue
		}
		delete(dg.askTokens, token)
		key := discordAskKey(entry.kind, entry.sessionKey)
		if active, ok := dg.activeAsks[key]; ok && active == token {
			delete(dg.activeAsks, key)
		}
	}
}

func discordAskComponents(token string, ask *agent.AskNotice) []map[string]any {
	if ask == nil {
		return nil
	}
	switch ask.Kind {
	case agent.AskApproval:
		return []map[string]any{{
			"type": componentTypeActionRow,
			"components": []map[string]any{
				{"type": componentTypeButton, "style": buttonStyleSuccess, "label": "Approve", "custom_id": fmt.Sprintf("oswald:approval:%s:approve", token)},
				{"type": componentTypeButton, "style": buttonStyleDanger, "label": "Deny", "custom_id": fmt.Sprintf("oswald:approval:%s:deny", token)},
			},
		}}
	case agent.AskElicitation:
		rows := make([]map[string]any, 0, 3)
		for start := 0; start < len(ask.Choices); start += 5 {
			end := start + 5
			if end > len(ask.Choices) {
				end = len(ask.Choices)
			}
			buttons := make([]map[string]any, 0, end-start)
			for i := start; i < end; i++ {
				label := fmt.Sprintf("%c. %s", 'A'+i, ask.Choices[i])
				buttons = append(buttons, map[string]any{
					"type":      componentTypeButton,
					"style":     buttonStyleSecondary,
					"label":     truncateDiscordText(label, 80),
					"custom_id": fmt.Sprintf("oswald:elicitation:%s:%c", token, 'A'+i),
				})
			}
			rows = append(rows, map[string]any{"type": componentTypeActionRow, "components": buttons})
		}
		rows = append(rows, map[string]any{
			"type": componentTypeActionRow,
			"components": []map[string]any{
				{"type": componentTypeButton, "style": buttonStyleDanger, "label": "Cancel", "custom_id": fmt.Sprintf("oswald:elicitation:%s:cancel", token)},
			},
		})
		return rows
	case agent.AskClarify:
		rows := make([]map[string]any, 0, 2)
		if len(ask.Choices) > 0 {
			if ask.MultiSelect {
				options := make([]map[string]any, 0, len(ask.Choices))
				for i, choice := range ask.Choices {
					options = append(options, map[string]any{"label": truncateDiscordText(choice, 80), "value": string(rune('A' + i))})
				}
				rows = append(rows, map[string]any{
					"type": componentTypeActionRow,
					"components": []map[string]any{{
						"type":        componentTypeStringSelect,
						"custom_id":   fmt.Sprintf("oswald:clarify:%s:select", token),
						"placeholder": "Select one or more",
						"min_values":  1,
						"max_values":  len(options),
						"options":     options,
					}},
				})
				rows = append(rows, map[string]any{
					"type": componentTypeActionRow,
					"components": []map[string]any{
						{"type": componentTypeButton, "style": buttonStyleSecondary, "label": "Skip", "custom_id": fmt.Sprintf("oswald:clarify:%s:skip", token)},
					},
				})
				return rows
			}
			buttons := make([]map[string]any, 0, len(ask.Choices)+1)
			for i, choice := range ask.Choices {
				label := fmt.Sprintf("%c. %s", 'A'+i, choice)
				buttons = append(buttons, map[string]any{
					"type":      componentTypeButton,
					"style":     buttonStyleSecondary,
					"label":     truncateDiscordText(label, 80),
					"custom_id": fmt.Sprintf("oswald:clarify:%s:%c", token, 'A'+i),
				})
			}
			buttons = append(buttons, map[string]any{
				"type":      componentTypeButton,
				"style":     buttonStyleSecondary,
				"label":     "Skip",
				"custom_id": fmt.Sprintf("oswald:clarify:%s:skip", token),
			})
			rows = append(rows, map[string]any{"type": componentTypeActionRow, "components": buttons})
			return rows
		}
		rows = append(rows, map[string]any{
			"type": componentTypeActionRow,
			"components": []map[string]any{
				{"type": componentTypeButton, "style": buttonStyleSecondary, "label": "Skip", "custom_id": fmt.Sprintf("oswald:clarify:%s:skip", token)},
			},
		})
		return rows
	default:
		return nil
	}
}

func (dg *Gateway) handleReceivedInteraction(interaction InteractionCreate, requestID string, receivedAt time.Time) {
	log := dg.log().With(config.F("request_id", requestID))
	switch interaction.Type {
	case interactionTypeApplicationCommand:
		dg.handleSlashInteraction(interaction, requestID, receivedAt)
		return
	case interactionTypeMessageComponent:
	default:
		return
	}
	user := interaction.user()
	if user.Bot || strings.TrimSpace(user.ID) == "" || strings.TrimSpace(interaction.ID) == "" || strings.TrimSpace(interaction.Token) == "" || strings.TrimSpace(interaction.ChannelID) == "" {
		log.Debug("gateway.interaction.decode_failed", "invalid discord component interaction", config.F("status", "rejected"), config.F("reason_code", "missing_required_fields"))
		return
	}
	parts := strings.Split(strings.TrimSpace(interaction.Data.CustomID), ":")
	if len(parts) != 4 || parts[0] != "oswald" {
		dg.respondInteractionEphemeral(interaction, "This control is no longer active.")
		return
	}
	kind := agent.AskKind(parts[1])
	tokenID := parts[2]
	action := parts[3]
	entry, ok := dg.lookupAskToken(tokenID)
	if !ok || entry.kind != kind {
		dg.respondInteractionEphemeral(interaction, "This request is no longer active.")
		return
	}
	if entry.requesterID != user.ID {
		dg.respondInteractionEphemeral(interaction, "This request belongs to someone else.")
		return
	}
	sessionKey := "discord:dm:" + user.ID
	if strings.TrimSpace(interaction.GuildID) != "" {
		sessionKey = "discord:" + interaction.ChannelID + ":" + user.ID
	}
	if entry.channelID != interaction.ChannelID || entry.sessionKey != sessionKey {
		dg.respondInteractionEphemeral(interaction, "This request belongs to someone else.")
		return
	}
	if dg.Links == nil {
		dg.respondInteractionEphemeral(interaction, "This request is no longer active.")
		return
	}
	principal, err := dg.Links.Resolve("discord", user.ID, strings.TrimSpace(interaction.GuildID) == "")
	if err != nil || !principal.Valid() {
		dg.respondInteractionEphemeral(interaction, "This request is no longer active.")
		return
	}
	if entry.profile != "" && principal.CanonicalUserID != entry.profile {
		dg.respondInteractionEphemeral(interaction, "This request belongs to someone else.")
		return
	}
	entry, ok = dg.consumeAskToken(tokenID)
	if !ok || entry.requesterID != user.ID || entry.sessionKey != sessionKey || entry.channelID != interaction.ChannelID {
		dg.respondInteractionEphemeral(interaction, "This request is no longer active.")
		return
	}
	entry.profile = principal.CanonicalUserID
	outcome, ok := dg.applyAskInteraction(entry, action, interaction.Data.Values)
	if !ok {
		dg.respondInteractionEphemeral(interaction, "This request is no longer active.")
		return
	}
	content := ""
	if interaction.Message != nil {
		content = interaction.Message.Content
	}
	content = appendAskOutcome(content, outcome)
	if err := dg.respondInteractionUpdate(interaction, content, []any{}); err != nil {
		log.Debug("gateway.interaction.callback_failed", "discord interaction callback failed", config.F("status", "degraded"))
		return
	}
	log.Debug("gateway.interaction.complete", "handled discord component interaction", config.F("status", "ok"), config.F("kind", string(kind)))
}

func (dg *Gateway) applyAskInteraction(entry discordAskToken, action string, values []string) (string, bool) {
	switch entry.kind {
	case agent.AskApproval:
		var decision approvals.Decision
		switch action {
		case "approve":
			decision = approvals.DecisionApproved
		case "deny":
			decision = approvals.DecisionDenied
		default:
			return "", false
		}
		pending, ok, expired := approvals.Take(entry.profile, entry.sessionKey)
		if !ok || expired || !approvals.Notify(pending, decision) {
			return "", false
		}
		if decision == approvals.DecisionApproved {
			return "Approved.", true
		}
		return "Denied.", true
	case agent.AskElicitation:
		answer := action
		outcome := ""
		if action == "cancel" {
			outcome = "Canceled."
		} else {
			if len(action) != 1 {
				return "", false
			}
			label, ok := clarifyChoiceLabel(entry.choices, action)
			if !ok {
				return "", false
			}
			outcome = "Selected: " + label
		}
		if !mcp.FulfillElicitation(entry.profile, entry.sessionKey, answer) {
			return "", false
		}
		return outcome, true
	case agent.AskClarify:
		answer := ""
		outcome := ""
		switch action {
		case "skip":
			answer = "skip"
			outcome = "Skipped."
		case "select":
			if !entry.multiSelect || len(values) == 0 {
				return "", false
			}
			labels := make([]string, 0, len(values))
			for _, value := range values {
				label, ok := clarifyChoiceLabel(entry.choices, value)
				if !ok {
					return "", false
				}
				labels = append(labels, label)
			}
			answer = strings.Join(values, ", ")
			outcome = "Selected: " + strings.Join(labels, ", ")
		default:
			if entry.multiSelect || len(action) != 1 {
				return "", false
			}
			label, ok := clarifyChoiceLabel(entry.choices, action)
			if !ok {
				return "", false
			}
			answer = action
			outcome = "Selected: " + label
		}
		if !toolclarify.Fulfill(entry.profile, entry.sessionKey, answer) {
			return "", false
		}
		return outcome, true
	default:
		return "", false
	}
}

func clarifyChoiceLabel(choices []string, letter string) (string, bool) {
	if len(letter) != 1 {
		return "", false
	}
	index := int(strings.ToUpper(letter)[0] - 'A')
	if index < 0 || index >= len(choices) {
		return "", false
	}
	return choices[index], true
}

func appendAskOutcome(content, outcome string) string {
	content = strings.TrimRight(content, " \n")
	if content == "" {
		return truncateDiscordText(outcome, discordToolStatusRenderLimit)
	}
	separator := "\n\n"
	budget := discordToolStatusRenderLimit - discordContentLength(separator) - discordContentLength(outcome)
	if budget <= 0 {
		return truncateDiscordText(outcome, discordToolStatusRenderLimit)
	}
	return truncateDiscordText(content, budget) + separator + outcome
}

func (dg *Gateway) respondInteractionEphemeral(interaction InteractionCreate, message string) {
	_ = dg.respondInteraction(interaction, map[string]any{
		"type": interactionResponseChannelMessageWithSource,
		"data": map[string]any{"content": message, "flags": interactionMessageFlagEphemeral},
	})
}

func (dg *Gateway) respondInteractionUpdate(interaction InteractionCreate, content string, components []any) error {
	return dg.respondInteraction(interaction, map[string]any{
		"type": interactionResponseUpdateMessage,
		"data": map[string]any{"content": content, "components": components},
	})
}

func (dg *Gateway) respondInteraction(interaction InteractionCreate, payload map[string]any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("%s/interactions/%s/%s/callback", dg.apiBaseURL(), interaction.ID, interaction.Token), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bot "+dg.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := dg.httpClient(5 * time.Second).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return discordHTTPError(resp.StatusCode)
	}
	return nil
}

func (dg *Gateway) clearAskMessageComponents(channelID, messageID string) error {
	if strings.TrimSpace(channelID) == "" || strings.TrimSpace(messageID) == "" {
		return nil
	}
	url := fmt.Sprintf("%s/channels/%s/messages/%s", dg.apiBaseURL(), channelID, messageID)
	_, err := dg.doMessageJSON(http.MethodPatch, url, map[string]any{"components": []any{}})
	return err
}
