package session

import (
	"context"
	"fmt"

	"github.com/jonahgcarpenter/oswald-ai/internal/agent"
	"github.com/jonahgcarpenter/oswald-ai/internal/app/commands"
	"github.com/jonahgcarpenter/oswald-ai/internal/mcp"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/approvals"
	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm"
	toolclarify "github.com/jonahgcarpenter/oswald-ai/internal/tools/clarify"
)

// Starter closes one canonical user's current session so the next turn opens a
// fresh one. It never deletes prior transcripts.
type Starter interface {
	NewSessionContext(context.Context, string, string) error
}

// Router resolves the session's selected model so /new reports the model the
// fresh turn will run on. Nil disables resolution and keeps the bare receipt.
type Router interface {
	Resolve(ctx context.Context, owner, sessionKey, gateway, chatID string) (agent.Target, []agent.LinkDegradation)
	KnownWindow(provider, model string) (int, bool)
	ListModels(ctx context.Context, provider string) ([]llm.ModelEntry, error)
}

type handler struct {
	sessions Starter
	router   Router
}

// New creates the new-session command. An optional router resolves the
// session model for the receipt.
func New(sessions Starter, router ...Router) commands.Handler {
	h := &handler{sessions: sessions}
	if len(router) > 0 {
		h.router = router[0]
	}
	return h
}

func (h *handler) Definition() commands.Definition {
	return commands.Definition{Name: "new", Summary: "Start a new session; past sessions stay searchable.", Usage: "/new"}
}

func (h *handler) Execute(ctx context.Context, req commands.Request) (commands.Result, error) {
	if len(req.Args) != 0 {
		return commands.Result{Text: commands.UsageText(h.Definition()), Outcome: commands.Outcome{Status: "rejected", ReasonCode: "invalid_arguments"}}, nil
	}
	if !req.Principal.Authenticated() {
		return commands.Result{Text: "Starting a new session requires an authenticated identity.", Outcome: commands.Outcome{Status: "rejected", ReasonCode: "authentication_required"}}, nil
	}
	if h.sessions == nil {
		return commands.Result{}, errNotConfigured
	}
	if err := h.sessions.NewSessionContext(ctx, req.Principal.CanonicalUserID, req.SessionKey); err != nil {
		return commands.Result{}, err
	}
	approvals.DenySession(req.Principal.CanonicalUserID, req.SessionKey)
	toolclarify.DenySession(req.Principal.CanonicalUserID, req.SessionKey)
	mcp.DenyElicitationSession(req.Principal.CanonicalUserID, req.SessionKey)
	text := "Started a new session."
	if h.router != nil {
		// The pin is conversation-keyed and survives /new, so resolving after
		// the bump reports the model the fresh turn will run on.
		target, _ := h.router.Resolve(ctx, req.Principal.CanonicalUserID, req.SessionKey, req.Principal.Gateway, req.ChatID)
		if target.Provider != "" && target.Model != "" {
			window, ok := h.router.KnownWindow(target.Provider, target.Model)
			if !ok {
				// Harvest on miss so the first /new after a restart still
				// reports context: windows only populate on successful
				// listings, which nothing may have triggered yet. The
				// router caches the listing; failures just omit the suffix.
				if _, err := h.router.ListModels(ctx, target.Provider); err == nil {
					window, ok = h.router.KnownWindow(target.Provider, target.Model)
				}
			}
			if ok && window > 0 {
				text += fmt.Sprintf("\nCurrent: %s/%s (context %d)", target.Provider, target.Model, window)
			} else {
				text += fmt.Sprintf("\nCurrent: %s/%s", target.Provider, target.Model)
			}
		}
	}
	return commands.Result{Text: text, Outcome: commands.Outcome{Status: "ok", Operation: "session.new", IsChanged: true, AffectedCount: 1}}, nil
}
