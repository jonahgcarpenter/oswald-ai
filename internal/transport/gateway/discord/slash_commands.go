package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/agent"
	"github.com/jonahgcarpenter/oswald-ai/internal/app/commands"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/identity"
	gatewayruntime "github.com/jonahgcarpenter/oswald-ai/internal/transport/gateway/runtime"
)

const (
	interactionTypeApplicationCommand         = 2
	interactionResponseDeferredChannelMessage = 5
	discordOptionTypeString                   = 3
	discordOptionTypeBoolean                  = 5
)

func discordSlashCommands() []map[string]any {
	return []map[string]any{
		{
			"name":        "help",
			"description": "List commands or show usage for one command.",
			"options": []map[string]any{
				{"type": discordOptionTypeString, "name": "command", "description": "Command to describe", "required": false},
			},
		},
		{"name": "new", "description": "Start a new session; past sessions stay searchable."},
		{"name": "stop", "description": "Stop a running response in this conversation."},
		{"name": "approve", "description": "Approve the pending command in this conversation."},
		{"name": "deny", "description": "Deny the pending command in this conversation."},
		{"name": "compact", "description": "Compact this session into a markdown summary."},
		{"name": "export", "description": "Export this session's history as a JSON file."},
		{
			"name":        "queue",
			"description": "Queue a prompt for the next turn instead of steering the running turn.",
			"options": []map[string]any{
				{"type": discordOptionTypeString, "name": "prompt", "description": "Prompt to queue", "required": true},
			},
		},
		{
			"name":        "model",
			"description": "Show or set the model for this conversation.",
			"options": []map[string]any{
				{"type": discordOptionTypeString, "name": "selection", "description": "Provider, provider/model, favorite number, or fav subcommand", "required": false},
				{"type": discordOptionTypeBoolean, "name": "global", "description": "Set the profile default instead of the conversation pin", "required": false},
			},
		},
	}
}

func (dg *Gateway) registerSlashCommands() {
	if strings.TrimSpace(dg.BotID) == "" {
		return
	}
	payload, err := json.Marshal(discordSlashCommands())
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	url := fmt.Sprintf("%s/applications/%s/commands", dg.apiBaseURL(), dg.BotID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, bytes.NewReader(payload))
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bot "+dg.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := dg.httpClient(10 * time.Second).Do(req)
	if err != nil {
		dg.log().Debug("gateway.commands.register_failed", "discord slash command registration failed", config.F("status", "degraded"))
		return
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		dg.log().Debug("gateway.commands.register_failed", "discord slash command registration failed", config.F("status", "degraded"), config.F("http_status", resp.StatusCode))
		return
	}
	dg.log().Debug("gateway.commands.registered", "registered discord slash commands", config.F("status", "ok"), config.F("command_count", len(discordSlashCommands())))
}

func (dg *Gateway) handleSlashInteraction(interaction InteractionCreate, requestID string, receivedAt time.Time) {
	log := dg.log().With(config.F("request_id", requestID))
	user := interaction.user()
	if user.Bot || strings.TrimSpace(user.ID) == "" || strings.TrimSpace(interaction.ID) == "" || strings.TrimSpace(interaction.Token) == "" || strings.TrimSpace(interaction.ChannelID) == "" {
		log.Debug("gateway.interaction.decode_failed", "invalid discord slash interaction", config.F("status", "rejected"), config.F("reason_code", "missing_required_fields"))
		return
	}
	raw, ok := discordSlashCommandRaw(interaction.Data.Name, interaction.Data.Options)
	if !ok {
		dg.respondInteractionEphemeral(interaction, "Unsupported slash command.")
		return
	}
	if dg.Links == nil {
		dg.respondInteractionEphemeral(interaction, "Request could not be completed.")
		return
	}
	isDirect := strings.TrimSpace(interaction.GuildID) == ""
	principal, err := dg.Links.Resolve("discord", user.ID, isDirect)
	if err != nil || !principal.Valid() {
		dg.respondInteractionEphemeral(interaction, "Request could not be completed.")
		return
	}
	sessionKey := "discord:dm:" + user.ID
	if !isDirect {
		sessionKey = "discord:" + interaction.ChannelID + ":" + user.ID
	}
	if err := dg.respondInteractionDeferred(interaction); err != nil {
		log.Debug("gateway.interaction.callback_failed", "discord slash command defer failed", config.F("status", "degraded"))
		return
	}
	go dg.executeSlashCommand(interaction, requestID, receivedAt, principal, sessionKey, isDirect, raw)
}

func (dg *Gateway) executeSlashCommand(interaction InteractionCreate, requestID string, receivedAt time.Time, principal identity.Principal, sessionKey string, isDirect bool, raw string) {
	responder := &interactionResponder{gateway: dg, interaction: interaction}
	deps := dg.runtimeDependencies()
	if deps.Log == nil {
		deps.Log = dg.log()
	}
	_ = gatewayruntime.Execute(gatewayruntime.Request{
		ReceivedAt:  receivedAt,
		RequestID:   requestID,
		ChatID:      interaction.ChannelID,
		Principal:   principal,
		DisplayName: interaction.user().Username,
		SessionKey:  sessionKey,
		IsDirect:    isDirect,
		IsGroup:     !isDirect,
		IsMention:   true,
		Text:        raw,
		Context:     context.Background(),
	}, deps, responder)
}

func discordSlashCommandRaw(name string, options []discordInteractionOption) (string, bool) {
	name = strings.TrimSpace(name)
	switch name {
	case "help":
		raw := "/help"
		if value, ok := interactionOptionString(options, "command"); ok && strings.TrimSpace(value) != "" {
			raw += " " + strings.TrimSpace(value)
		}
		return raw, true
	case "new", "stop", "approve", "deny", "compact", "export":
		return "/" + name, true
	case "queue":
		prompt, ok := interactionOptionString(options, "prompt")
		if !ok || strings.TrimSpace(prompt) == "" {
			return "", false
		}
		return "/queue " + strings.TrimSpace(prompt), true
	case "model":
		raw := "/model"
		if selection, ok := interactionOptionString(options, "selection"); ok && strings.TrimSpace(selection) != "" {
			raw += " " + strings.TrimSpace(selection)
		}
		if global, ok := interactionOptionBool(options, "global"); ok && global {
			raw += " --global"
		}
		return raw, true
	default:
		return "", false
	}
}

func interactionOptionRaw(options []discordInteractionOption, name string) (json.RawMessage, bool) {
	for _, option := range options {
		if option.Name == name {
			return option.Value, true
		}
	}
	return nil, false
}

func interactionOptionString(options []discordInteractionOption, name string) (string, bool) {
	raw, ok := interactionOptionRaw(options, name)
	if !ok || len(raw) == 0 {
		return "", false
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", false
	}
	return value, true
}

func interactionOptionBool(options []discordInteractionOption, name string) (bool, bool) {
	raw, ok := interactionOptionRaw(options, name)
	if !ok || len(raw) == 0 {
		return false, false
	}
	var value bool
	if err := json.Unmarshal(raw, &value); err != nil {
		return false, false
	}
	return value, true
}

type interactionResponder struct {
	gateway     *Gateway
	interaction InteractionCreate
}

func (r *interactionResponder) StartProcessing() (func(), error) { return nil, nil }
func (r *interactionResponder) Stream(agent.StreamChunk)         {}
func (r *interactionResponder) SendFallback(text string) error {
	return r.finish(text)
}
func (r *interactionResponder) SendCommandResponse(result commands.Result) error {
	if err := result.ValidateAttachments(); err != nil {
		return err
	}
	return r.gateway.editInteractionResult(r.interaction, result.Text, result.Attachments)
}
func (r *interactionResponder) SendAgentResponse(response *agent.Response) error {
	if response == nil {
		return nil
	}
	if err := (commands.Result{Attachments: response.Attachments}).ValidateAttachments(); err != nil {
		return err
	}
	return r.gateway.editInteractionResult(r.interaction, response.Response, response.Attachments)
}
func (r *interactionResponder) SendAgentError(string) error {
	return r.finish("Request could not be completed.")
}
func (r *interactionResponder) CancelAgentResponse() error { return nil }

func (r *interactionResponder) finish(text string) error {
	return r.gateway.editInteractionResult(r.interaction, text, nil)
}

func (dg *Gateway) respondInteractionDeferred(interaction InteractionCreate) error {
	return dg.respondInteraction(interaction, map[string]any{
		"type": interactionResponseDeferredChannelMessage,
		"data": map[string]any{"flags": interactionMessageFlagEphemeral},
	})
}

func (dg *Gateway) editInteractionResult(interaction InteractionCreate, content string, attachments []commands.Attachment) error {
	if len(attachments) == 0 {
		content = strings.TrimSpace(content)
		if content == "" {
			content = "Command completed."
		}
		return dg.editInteractionResponse(interaction, content)
	}
	applicationID := strings.TrimSpace(interaction.ApplicationID)
	if applicationID == "" {
		applicationID = strings.TrimSpace(dg.BotID)
	}
	if applicationID == "" {
		return fmt.Errorf("missing application id")
	}
	metadata := make([]map[string]any, 0, len(attachments))
	for i, attachment := range attachments {
		metadata = append(metadata, map[string]any{"id": i, "filename": attachment.Filename})
	}
	payload := map[string]any{
		"content":     truncateDiscordText(content, discordToolStatusRenderLimit),
		"attachments": metadata,
	}
	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("payload_json", string(payloadJSON)); err != nil {
		return err
	}
	for i, attachment := range attachments {
		header := make(textproto.MIMEHeader)
		header.Set("Content-Disposition", mime.FormatMediaType("form-data", map[string]string{"name": fmt.Sprintf("files[%d]", i), "filename": attachment.Filename}))
		header.Set("Content-Type", attachment.MIMEType)
		part, err := writer.CreatePart(header)
		if err != nil {
			return err
		}
		if _, err := part.Write(attachment.Data); err != nil {
			return err
		}
	}
	if err := writer.Close(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	url := fmt.Sprintf("%s/webhooks/%s/%s/messages/@original", dg.apiBaseURL(), applicationID, interaction.Token)
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, url, &body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bot "+dg.Token)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	resp, err := dg.httpClient(15 * time.Second).Do(req)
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

func (dg *Gateway) editInteractionResponse(interaction InteractionCreate, content string) error {
	applicationID := strings.TrimSpace(interaction.ApplicationID)
	if applicationID == "" {
		applicationID = strings.TrimSpace(dg.BotID)
	}
	if applicationID == "" {
		return fmt.Errorf("missing application id")
	}
	body, err := json.Marshal(map[string]any{"content": truncateDiscordText(content, discordToolStatusRenderLimit)})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	url := fmt.Sprintf("%s/webhooks/%s/%s/messages/@original", dg.apiBaseURL(), applicationID, interaction.Token)
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bot "+dg.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := dg.httpClient(10 * time.Second).Do(req)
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
