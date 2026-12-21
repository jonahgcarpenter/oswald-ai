package discord

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/agent"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/approvals"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/identity"
	toolclarify "github.com/jonahgcarpenter/oswald-ai/internal/tools/clarify"
)

type fakeAskResolver struct {
	profiles map[string]string
}

func (f *fakeAskResolver) Resolve(platform, externalID string, direct bool) (identity.Principal, error) {
	profile, ok := f.profiles[externalID]
	if !ok {
		return identity.Principal{}, errors.New("unmapped")
	}
	return identity.Principal{CanonicalUserID: profile, Gateway: "discord", ExternalID: externalID, Assurance: identity.AssuranceDiscordGateway}, nil
}
func (f *fakeAskResolver) RequiresMention(string) bool { return true }
func (f *fakeAskResolver) LocalOpenAIPrincipal(context.Context) (identity.Principal, error) {
	return identity.Principal{}, errors.New("unavailable")
}
func (f *fakeAskResolver) ResolveAPIKey(string) (identity.Principal, error) {
	return identity.Principal{}, errors.New("unavailable")
}

type interactionTestServer struct {
	server    *httptest.Server
	mu        sync.Mutex
	sent      []map[string]any
	patches   []map[string]any
	callbacks []map[string]any
	followups []map[string]any
	commands  []map[string]any
	nextID    int
}

func newInteractionTestServer(t *testing.T) *interactionTestServer {
	t.Helper()
	ts := &interactionTestServer{}
	ts.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPut && strings.Contains(r.URL.Path, "/applications/") && strings.HasSuffix(r.URL.Path, "/commands") {
			var payload []map[string]any
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Errorf("decode command registration: %v", err)
				return
			}
			ts.mu.Lock()
			ts.commands = payload
			ts.mu.Unlock()
			_, _ = w.Write([]byte(`[]`))
			return
		}
		if r.Method == http.MethodPatch && strings.Contains(r.URL.Path, "/webhooks/") && strings.HasSuffix(r.URL.Path, "/messages/@original") {
			var payload map[string]any
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Errorf("decode interaction followup: %v", err)
				return
			}
			ts.mu.Lock()
			ts.followups = append(ts.followups, payload)
			ts.mu.Unlock()
			_, _ = w.Write([]byte(`{"id":"original"}`))
			return
		}
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/callback") {
			var payload map[string]any
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Errorf("decode interaction callback: %v", err)
				return
			}
			ts.mu.Lock()
			ts.callbacks = append(ts.callbacks, payload)
			ts.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/messages") {
			var payload map[string]any
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Errorf("decode message payload: %v", err)
				return
			}
			ts.mu.Lock()
			ts.sent = append(ts.sent, payload)
			ts.nextID++
			id := ts.nextID
			ts.mu.Unlock()
			_, _ = fmt.Fprintf(w, `{"id":"sent-%d"}`, id)
			return
		}
		if r.Method == http.MethodPatch && strings.Contains(r.URL.Path, "/messages/") {
			var payload map[string]any
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Errorf("decode patch payload: %v", err)
				return
			}
			ts.mu.Lock()
			ts.patches = append(ts.patches, payload)
			ts.mu.Unlock()
			_, _ = w.Write([]byte(`{"id":"sent-1"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	return ts
}

func (s *interactionTestServer) sentPayloads() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any(nil), s.sent...)
}

func (s *interactionTestServer) patchPayloads() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any(nil), s.patches...)
}

func (s *interactionTestServer) callbackPayloads() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any(nil), s.callbacks...)
}

func (s *interactionTestServer) followupPayloads() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any(nil), s.followups...)
}

func (s *interactionTestServer) registeredCommands() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any(nil), s.commands...)
}

func newInteractionTestGateway(t *testing.T, serverURL string) *Gateway {
	t.Helper()
	return &Gateway{
		Token:      "token",
		BotID:      "9001",
		APIBaseURL: serverURL,
		Log:        config.NewLogger(config.LevelError),
		Links: &fakeAskResolver{profiles: map[string]string{
			"123": "alice",
			"456": "bob",
			"789": "alice",
		}},
		replyIndex: make(map[string]replyContext),
	}
}

func pinAsk(t *testing.T, dg *Gateway, profile, channelID, sessionKey, authorID, content string, ask *agent.AskNotice) {
	t.Helper()
	responder := newRuntimeResponder(dg, "req-ask", channelID, "message-1", sessionKey, authorID)
	responder.profile = profile
	state := discordStreamState{stream: responder.stream}
	state.consume(agent.StreamChunk{Type: agent.ChunkNotice, Text: content, Ask: ask})
}

func componentCustomIDs(payload map[string]any) []string {
	var ids []string
	rows, _ := payload["components"].([]any)
	for _, row := range rows {
		rowMap, _ := row.(map[string]any)
		components, _ := rowMap["components"].([]any)
		for _, component := range components {
			componentMap, _ := component.(map[string]any)
			if id, ok := componentMap["custom_id"].(string); ok {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

func findCustomID(t *testing.T, payload map[string]any, suffix string) string {
	t.Helper()
	for _, id := range componentCustomIDs(payload) {
		if strings.HasSuffix(id, suffix) {
			return id
		}
	}
	t.Fatalf("custom_id ending %q not found in %v", suffix, componentCustomIDs(payload))
	return ""
}

func askInteraction(customID, userID, channelID, guildID, messageContent string) InteractionCreate {
	var interaction InteractionCreate
	interaction.ID = "int-1"
	interaction.Token = "interaction-token"
	interaction.Type = interactionTypeMessageComponent
	interaction.ChannelID = channelID
	interaction.GuildID = guildID
	interaction.Data.CustomID = customID
	interaction.Data.ComponentType = componentTypeButton
	interaction.Member = &discordInteractionMember{User: discordInteractionUser{ID: userID}}
	interaction.Message = &discordInteractionMessage{ID: "sent-1", Content: messageContent}
	return interaction
}

func TestDiscordApprovalButtonsResolveAndDisable(t *testing.T) {
	approvals.Reset()
	defer approvals.Reset()
	ts := newInteractionTestServer(t)
	defer ts.server.Close()
	dg := newInteractionTestGateway(t, ts.server.URL)
	decide := make(chan approvals.Decision, 1)
	if !approvals.Request(approvals.Pending{Profile: "alice", SessionKey: "discord:dm:123", Command: "echo synthetic", Decide: decide}) {
		t.Fatal("approval request rejected")
	}
	pinAsk(t, dg, "alice", "channel-1", "discord:dm:123", "123", "Approve command?", &agent.AskNotice{Kind: agent.AskApproval})
	sent := ts.sentPayloads()
	if len(sent) != 1 {
		t.Fatalf("sent messages=%d, want 1", len(sent))
	}
	if _, ok := sent[0]["flags"]; ok {
		t.Fatalf("ask message must be visible to everyone, got flags=%v", sent[0]["flags"])
	}
	approveID := findCustomID(t, sent[0], ":approve")
	findCustomID(t, sent[0], ":deny")

	dg.handleReceivedInteraction(askInteraction(approveID, "123", "channel-1", "", "Approve command?"), "req-int", time.Now())
	select {
	case decision := <-decide:
		if decision != approvals.DecisionApproved {
			t.Fatalf("decision=%q, want approved", decision)
		}
	default:
		t.Fatal("approval waiter was not notified")
	}
	callbacks := ts.callbackPayloads()
	if len(callbacks) != 1 || callbacks[0]["type"] != float64(interactionResponseUpdateMessage) {
		t.Fatalf("unexpected callback: %+v", callbacks)
	}
	data, _ := callbacks[0]["data"].(map[string]any)
	content, _ := data["content"].(string)
	if !strings.Contains(content, "Approve command?") || !strings.Contains(content, "Approved.") {
		t.Fatalf("updated ask content=%q", content)
	}
	components, ok := data["components"].([]any)
	if !ok || len(components) != 0 {
		t.Fatalf("buttons were not cleared: %+v", data["components"])
	}

	dg.handleReceivedInteraction(askInteraction(approveID, "123", "channel-1", "", "Approve command?"), "req-int-2", time.Now())
	callbacks = ts.callbackPayloads()
	if len(callbacks) != 2 {
		t.Fatalf("double click callbacks=%d, want 2", len(callbacks))
	}
	if callbacks[1]["type"] != float64(interactionResponseChannelMessageWithSource) {
		t.Fatalf("stale click callback=%+v", callbacks[1])
	}
	stale, _ := callbacks[1]["data"].(map[string]any)
	if stale["flags"] != float64(interactionMessageFlagEphemeral) || !strings.Contains(fmt.Sprint(stale["content"]), "no longer active") {
		t.Fatalf("stale click was not ephemeral inactive: %+v", stale)
	}
}

func TestDiscordApprovalDenyButton(t *testing.T) {
	approvals.Reset()
	defer approvals.Reset()
	ts := newInteractionTestServer(t)
	defer ts.server.Close()
	dg := newInteractionTestGateway(t, ts.server.URL)
	decide := make(chan approvals.Decision, 1)
	if !approvals.Request(approvals.Pending{Profile: "alice", SessionKey: "discord:dm:123", Command: "echo synthetic", Decide: decide}) {
		t.Fatal("approval request rejected")
	}
	pinAsk(t, dg, "alice", "channel-1", "discord:dm:123", "123", "Approve command?", &agent.AskNotice{Kind: agent.AskApproval})
	denyID := findCustomID(t, ts.sentPayloads()[0], ":deny")
	dg.handleReceivedInteraction(askInteraction(denyID, "123", "channel-1", "", "Approve command?"), "req-int", time.Now())
	select {
	case decision := <-decide:
		if decision != approvals.DecisionDenied {
			t.Fatalf("decision=%q, want denied", decision)
		}
	default:
		t.Fatal("deny did not notify waiter")
	}
	callbacks := ts.callbackPayloads()
	data, _ := callbacks[0]["data"].(map[string]any)
	if callbacks[0]["type"] != float64(interactionResponseUpdateMessage) || !strings.Contains(fmt.Sprint(data["content"]), "Denied.") {
		t.Fatalf("unexpected deny callback: %+v", callbacks)
	}
}

func TestDiscordClarifyButtonsAndMultiSelect(t *testing.T) {
	toolclarify.Reset()
	defer toolclarify.Reset()
	ts := newInteractionTestServer(t)
	defer ts.server.Close()
	dg := newInteractionTestGateway(t, ts.server.URL)

	answer := make(chan toolclarify.Answer, 2)
	question := toolclarify.Question{Question: "Color?", Choices: []string{"red", "blue"}}
	if !toolclarify.Request(toolclarify.Pending{Profile: "alice", SessionKey: "discord:dm:123", Questions: []toolclarify.Question{question}, Answer: answer}) {
		t.Fatal("clarify request rejected")
	}
	pinAsk(t, dg, "alice", "channel-1", "discord:dm:123", "123", "I need your input", &agent.AskNotice{Kind: agent.AskClarify, Question: question.Question, Choices: question.Choices})
	sent := ts.sentPayloads()
	if len(sent) != 1 {
		t.Fatalf("sent messages=%d, want 1", len(sent))
	}
	choiceB := findCustomID(t, sent[0], ":B")
	findCustomID(t, sent[0], ":skip")
	dg.handleReceivedInteraction(askInteraction(choiceB, "123", "channel-1", "", "I need your input"), "req-int", time.Now())
	select {
	case ans := <-answer:
		if ans.Text != "B" {
			t.Fatalf("clarify answer=%q, want B", ans.Text)
		}
	default:
		t.Fatal("clarify button did not fulfill the ask")
	}
	callbacks := ts.callbackPayloads()
	data, _ := callbacks[0]["data"].(map[string]any)
	if !strings.Contains(fmt.Sprint(data["content"]), "Selected: blue") {
		t.Fatalf("unexpected clarify callback: %+v", callbacks[0])
	}
	toolclarify.Take("alice", "discord:dm:123")

	multiAnswer := make(chan toolclarify.Answer, 1)
	multiQuestion := toolclarify.Question{Question: "Toppings?", Choices: []string{"cheese", "ham"}, MultiSelect: true}
	if !toolclarify.Request(toolclarify.Pending{Profile: "alice", SessionKey: "discord:dm:123", Questions: []toolclarify.Question{multiQuestion}, Answer: multiAnswer}) {
		t.Fatal("multi clarify request rejected")
	}
	pinAsk(t, dg, "alice", "channel-1", "discord:dm:123", "123", "Pick toppings", &agent.AskNotice{Kind: agent.AskClarify, Question: multiQuestion.Question, Choices: multiQuestion.Choices, MultiSelect: true})
	multiSent := ts.sentPayloads()[1]
	selectID := findCustomID(t, multiSent, ":select")
	interaction := askInteraction(selectID, "123", "channel-1", "", "Pick toppings")
	interaction.Data.ComponentType = componentTypeStringSelect
	interaction.Data.Values = []string{"A", "B"}
	dg.handleReceivedInteraction(interaction, "req-int-multi", time.Now())
	select {
	case ans := <-multiAnswer:
		if ans.Text != "A, B" {
			t.Fatalf("multi answer=%q, want A, B", ans.Text)
		}
	default:
		t.Fatal("multi-select did not fulfill the ask")
	}
	callbacks = ts.callbackPayloads()
	data, _ = callbacks[1]["data"].(map[string]any)
	if !strings.Contains(fmt.Sprint(data["content"]), "Selected: cheese, ham") {
		t.Fatalf("unexpected multi callback: %+v", callbacks[1])
	}
}

func TestDiscordClarifyButtonsDoNotBlockFreeText(t *testing.T) {
	dg, b, chat := newDiscordTestGateway(t, "")
	defer b.Shutdown()
	toolclarify.Reset()
	defer toolclarify.Reset()

	answer := make(chan toolclarify.Answer, 1)
	if !toolclarify.Request(toolclarify.Pending{Profile: "default", SessionKey: "discord:dm:123", Questions: []toolclarify.Question{{Question: "Which color?", Choices: []string{"red", "blue"}}}, Answer: answer}) {
		t.Fatal("clarify request rejected")
	}
	responder := newRuntimeResponder(dg, "req-ask", "channel-1", "message-1", "discord:dm:123", "123")
	responder.profile = "default"
	state := discordStreamState{stream: responder.stream}
	state.consume(agent.StreamChunk{Type: agent.ChunkNotice, Text: "Which color?", Ask: &agent.AskNotice{Kind: agent.AskClarify, Question: "Which color?", Choices: []string{"red", "blue"}}})
	if !toolclarify.Has("default", "discord:dm:123") {
		t.Fatal("buttons consumed the pending clarify ask")
	}
	dg.handleReceivedMessage(discordMessage("ans-1", "channel-1", "", "123", "Alice", "green"), "req-free", time.Now())
	select {
	case ans := <-answer:
		if ans.Text != "green" {
			t.Fatalf("free-text answer=%q, want green", ans.Text)
		}
	default:
		t.Fatal("free-text reply did not fulfill the clarify ask")
	}
	if len(primaryDiscordRequests(chat.requests)) != 0 {
		t.Fatalf("free-text answer started a model turn: %v", chat.requests)
	}
}

func TestDiscordGroupAskButtonsVisibleButOnlyRequesterCanClick(t *testing.T) {
	approvals.Reset()
	defer approvals.Reset()
	ts := newInteractionTestServer(t)
	defer ts.server.Close()
	dg := newInteractionTestGateway(t, ts.server.URL)
	decide := make(chan approvals.Decision, 1)
	if !approvals.Request(approvals.Pending{Profile: "alice", SessionKey: "discord:channel-1:123", Command: "echo synthetic", Decide: decide}) {
		t.Fatal("approval request rejected")
	}
	pinAsk(t, dg, "alice", "channel-1", "discord:channel-1:123", "123", "Approve group command?", &agent.AskNotice{Kind: agent.AskApproval})
	sent := ts.sentPayloads()
	if len(sent) != 1 || len(componentCustomIDs(sent[0])) != 2 {
		t.Fatalf("group ask components not sent: %+v", sent)
	}
	if _, ok := sent[0]["flags"]; ok {
		t.Fatalf("group ask must remain visible to all members, got flags=%v", sent[0]["flags"])
	}
	approveID := findCustomID(t, sent[0], ":approve")

	dg.handleReceivedInteraction(askInteraction(approveID, "456", "channel-1", "guild-1", "Approve group command?"), "req-int-other", time.Now())
	callbacks := ts.callbackPayloads()
	if len(callbacks) != 1 || callbacks[0]["type"] != float64(interactionResponseChannelMessageWithSource) {
		t.Fatalf("other member callback=%+v", callbacks)
	}
	other, _ := callbacks[0]["data"].(map[string]any)
	if other["flags"] != float64(interactionMessageFlagEphemeral) || !strings.Contains(fmt.Sprint(other["content"]), "belongs to someone else") {
		t.Fatalf("other member rejection=%+v", other)
	}
	select {
	case decision := <-decide:
		t.Fatalf("other member resolved approval: %q", decision)
	default:
	}
	if !approvals.Has("alice", "discord:channel-1:123") {
		t.Fatal("other member consumed the pending approval")
	}

	dg.handleReceivedInteraction(askInteraction(approveID, "123", "channel-1", "guild-1", "Approve group command?"), "req-int-owner", time.Now())
	select {
	case decision := <-decide:
		if decision != approvals.DecisionApproved {
			t.Fatalf("owner decision=%q, want approved", decision)
		}
	default:
		t.Fatal("owner click did not resolve approval")
	}
}

func TestDiscordAskExpiryDisablesButtonsAndRejectsStaleClick(t *testing.T) {
	approvals.Reset()
	defer approvals.Reset()
	ts := newInteractionTestServer(t)
	defer ts.server.Close()
	dg := newInteractionTestGateway(t, ts.server.URL)
	decide := make(chan approvals.Decision, 1)
	if !approvals.Request(approvals.Pending{Profile: "alice", SessionKey: "discord:dm:123", Command: "echo synthetic", Decide: decide}) {
		t.Fatal("approval request rejected")
	}
	pinAsk(t, dg, "alice", "channel-1", "discord:dm:123", "123", "Approve command?", &agent.AskNotice{Kind: agent.AskApproval})
	approveID := findCustomID(t, ts.sentPayloads()[0], ":approve")

	responder := newRuntimeResponder(dg, "req-expire", "channel-1", "message-1", "discord:dm:123", "123")
	responder.profile = "alice"
	state := discordStreamState{stream: responder.stream}
	state.consume(agent.StreamChunk{Type: agent.ChunkNotice, Text: "Security review expired", Ask: &agent.AskNotice{Kind: agent.AskApproval, Expired: true}})
	patches := ts.patchPayloads()
	if len(patches) != 1 {
		t.Fatalf("expiry patches=%d, want 1", len(patches))
	}
	if components, ok := patches[0]["components"].([]any); !ok || len(components) != 0 {
		t.Fatalf("expired ask components were not cleared: %+v", patches[0])
	}
	sent := ts.sentPayloads()
	if len(sent) != 2 || len(componentCustomIDs(sent[1])) != 0 {
		t.Fatalf("expired notice should be plain: %+v", sent)
	}

	dg.handleReceivedInteraction(askInteraction(approveID, "123", "channel-1", "", "Approve command?"), "req-int-stale", time.Now())
	callbacks := ts.callbackPayloads()
	if len(callbacks) != 1 || callbacks[0]["type"] != float64(interactionResponseChannelMessageWithSource) {
		t.Fatalf("stale expiry click callback=%+v", callbacks)
	}
	stale, _ := callbacks[0]["data"].(map[string]any)
	if stale["flags"] != float64(interactionMessageFlagEphemeral) {
		t.Fatalf("stale expiry click was not ephemeral: %+v", stale)
	}
}
