package session

import (
	"context"
	"testing"

	"github.com/jonahgcarpenter/oswald-ai/internal/agent"
	"github.com/jonahgcarpenter/oswald-ai/internal/app/commands"
	"github.com/jonahgcarpenter/oswald-ai/internal/mcp"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/identity"
	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm"
	toolclarify "github.com/jonahgcarpenter/oswald-ai/internal/tools/clarify"
)

type fakeStarter struct {
	userID    string
	sessionID string
}

func (s *fakeStarter) NewSessionContext(_ context.Context, userID, sessionID string) error {
	s.userID, s.sessionID = userID, sessionID
	return nil
}

type fakeRouter struct {
	target    agent.Target
	window    int
	hasWin    bool
	harvest   []llm.ModelEntry
	harvested map[string]int
	listCalls int
}

func (r *fakeRouter) Resolve(context.Context, string, string, string, string) (agent.Target, []agent.LinkDegradation) {
	return r.target, nil
}

func (r *fakeRouter) KnownWindow(_, model string) (int, bool) {
	if r.hasWin {
		return r.window, true
	}
	window, ok := r.harvested[model]
	return window, ok
}

func (r *fakeRouter) ListModels(context.Context, string) ([]llm.ModelEntry, error) {
	r.listCalls++
	if r.harvested == nil {
		r.harvested = map[string]int{}
	}
	for _, m := range r.harvest {
		if m.Window > 0 {
			r.harvested[m.ID] = m.Window
		}
	}
	return r.harvest, nil
}

func TestNewSessionCommandStartsFreshSession(t *testing.T) {
	starter := &fakeStarter{}
	service, err := commands.NewServiceWithCommands(commands.Command{Handler: New(starter)})
	if err != nil {
		t.Fatal(err)
	}
	principal := identity.Principal{CanonicalUserID: "user", Gateway: "discord", ExternalID: "user", Assurance: identity.AssuranceDiscordGateway}
	result, err := service.Execute(context.Background(), commands.Request{Principal: principal, SessionKey: "session", Raw: "/new"})
	if err != nil {
		t.Fatal(err)
	}
	if starter.userID != "user" || starter.sessionID != "session" {
		t.Fatalf("new scope user=%q session=%q", starter.userID, starter.sessionID)
	}
	if result.Text != "Started a new session." {
		t.Fatalf("unexpected text: %q", result.Text)
	}
	if result.Outcome.Operation != "session.new" {
		t.Fatalf("unexpected operation: %q", result.Outcome.Operation)
	}
}

func TestNewSessionCommandReportsModelAndContext(t *testing.T) {
	starter := &fakeStarter{}
	router := &fakeRouter{target: agent.Target{Provider: "test", Model: "model"}, window: 128000, hasWin: true}
	service, err := commands.NewServiceWithCommands(commands.Command{Handler: New(starter, router)})
	if err != nil {
		t.Fatal(err)
	}
	principal := identity.Principal{CanonicalUserID: "user", Gateway: "discord", ExternalID: "user", Assurance: identity.AssuranceDiscordGateway}
	result, err := service.Execute(context.Background(), commands.Request{Principal: principal, SessionKey: "session", Raw: "/new"})
	if err != nil {
		t.Fatal(err)
	}
	if want := "Started a new session.\nCurrent: test/model (context 128000)"; result.Text != want {
		t.Fatalf("unexpected text: %q", result.Text)
	}
}

func TestNewSessionCommandOmitsUnknownWindow(t *testing.T) {
	starter := &fakeStarter{}
	router := &fakeRouter{target: agent.Target{Provider: "test", Model: "model"}}
	service, err := commands.NewServiceWithCommands(commands.Command{Handler: New(starter, router)})
	if err != nil {
		t.Fatal(err)
	}
	principal := identity.Principal{CanonicalUserID: "user", Gateway: "discord", ExternalID: "user", Assurance: identity.AssuranceDiscordGateway}
	result, err := service.Execute(context.Background(), commands.Request{Principal: principal, SessionKey: "session", Raw: "/new"})
	if err != nil {
		t.Fatal(err)
	}
	if want := "Started a new session.\nCurrent: test/model"; result.Text != want {
		t.Fatalf("unexpected text: %q", result.Text)
	}
	if router.listCalls != 1 {
		t.Fatalf("live listing not attempted on window miss: calls=%d", router.listCalls)
	}
}

func TestNewSessionCommandHarvestsWindowOnMiss(t *testing.T) {
	starter := &fakeStarter{}
	router := &fakeRouter{
		target:  agent.Target{Provider: "test", Model: "model"},
		harvest: []llm.ModelEntry{{ID: "model", Window: 64000}},
	}
	service, err := commands.NewServiceWithCommands(commands.Command{Handler: New(starter, router)})
	if err != nil {
		t.Fatal(err)
	}
	principal := identity.Principal{CanonicalUserID: "user", Gateway: "discord", ExternalID: "user", Assurance: identity.AssuranceDiscordGateway}
	result, err := service.Execute(context.Background(), commands.Request{Principal: principal, SessionKey: "session", Raw: "/new"})
	if err != nil {
		t.Fatal(err)
	}
	if want := "Started a new session.\nCurrent: test/model (context 64000)"; result.Text != want {
		t.Fatalf("unexpected text: %q", result.Text)
	}
}

func TestNewSessionCommandRejectsUnauthenticatedIdentity(t *testing.T) {
	starter := &fakeStarter{}
	service, err := commands.NewServiceWithCommands(commands.Command{Handler: New(starter)})
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.Execute(context.Background(), commands.Request{Principal: identity.Principal{}, SessionKey: "session", Raw: "/new"})
	if err == nil || starter.userID != "" || result.Text != "" {
		t.Fatalf("result=%q starter=%+v err=%v", result.Text, starter, err)
	}
}

func TestNewSessionCommandDeniesParkedClarify(t *testing.T) {
	starter := &fakeStarter{}
	service, err := commands.NewServiceWithCommands(commands.Command{Handler: New(starter)})
	if err != nil {
		t.Fatal(err)
	}
	toolclarify.Reset()
	answer := make(chan toolclarify.Answer, 1)
	if !toolclarify.Request(toolclarify.Pending{Profile: "user", SessionKey: "session", Answer: answer}) {
		t.Fatal("request rejected")
	}
	principal := identity.Principal{CanonicalUserID: "user", Gateway: "discord", ExternalID: "user", Assurance: identity.AssuranceDiscordGateway}
	if _, err := service.Execute(context.Background(), commands.Request{Principal: principal, SessionKey: "session", Raw: "/new"}); err != nil {
		t.Fatal(err)
	}
	if toolclarify.Has("user", "session") {
		t.Fatal("parked clarify survived /new")
	}
	if _, ok := <-answer; ok {
		t.Fatal("waiter not signaled as cancelled")
	}
}
func TestNewSessionCommandDeniesParkedMCPApproval(t *testing.T) {
	starter := &fakeStarter{}
	service, err := commands.NewServiceWithCommands(commands.Command{Handler: New(starter)})
	if err != nil {
		t.Fatal(err)
	}
	toolclarify.Reset()
	mcp.ResetElicitations()
	defer mcp.ResetElicitations()
	answer := make(chan mcp.ElicitationAnswer, 1)
	if !mcp.RequestElicitation(mcp.ElicitationPending{Profile: "user", SessionKey: "session", Answer: answer}) {
		t.Fatal("request rejected")
	}
	principal := identity.Principal{CanonicalUserID: "user", Gateway: "discord", ExternalID: "user", Assurance: identity.AssuranceDiscordGateway}
	if _, err := service.Execute(context.Background(), commands.Request{Principal: principal, SessionKey: "session", Raw: "/new"}); err != nil {
		t.Fatal(err)
	}
	if mcp.HasElicitation("user", "session") {
		t.Fatal("parked MCP approval survived /new")
	}
	if _, ok := <-answer; ok {
		t.Fatal("waiter not signaled as canceled")
	}
}
