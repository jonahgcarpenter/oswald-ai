package export

import (
	"context"
	"errors"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/app/commands"
	"github.com/jonahgcarpenter/oswald-ai/internal/session/memory"
)

// Store loads the current active session without mutating it.
type Store interface {
	ExportCurrentSession(context.Context, string, string) (memory.SessionExport, bool, error)
}

// SummaryReader reads the in-memory compaction summary currently injected into
// the session context.
type SummaryReader interface {
	Get(userID, sessionID string, generation int) string
}

type handler struct {
	store     Store
	summaries SummaryReader
	now       func() time.Time
}

// New creates the /export command.
func New(store Store, summaries SummaryReader) commands.Handler {
	return &handler{store: store, summaries: summaries, now: time.Now}
}

func (h *handler) Definition() commands.Definition {
	return commands.Definition{
		Name:    "export",
		Summary: "Export this session's history as a JSON file.",
		Usage:   "/export",
	}
}

func (h *handler) Execute(ctx context.Context, req commands.Request) (commands.Result, error) {
	if len(req.Args) != 0 {
		return commands.Result{Text: commands.UsageText(h.Definition()), Outcome: commands.Outcome{Status: "rejected", ReasonCode: "invalid_arguments"}}, nil
	}
	if !req.Principal.Authenticated() {
		return commands.Result{Text: "Exporting a session requires an authenticated identity.", Outcome: commands.Outcome{Status: "rejected", ReasonCode: "authentication_required"}}, nil
	}
	if h.store == nil {
		return commands.Result{}, errNotConfigured
	}
	session, found, err := h.store.ExportCurrentSession(ctx, req.Principal.CanonicalUserID, req.SessionKey)
	if err != nil {
		return commands.Result{}, err
	}
	if !found || len(session.Messages) == 0 {
		return commands.Result{Text: "There is nothing to export yet.", Outcome: commands.Outcome{Status: "rejected", ReasonCode: "no_history"}}, nil
	}
	summary := ""
	if h.summaries != nil {
		for _, message := range session.Messages {
			if message.Compacted {
				summary = h.summaries.Get(req.Principal.CanonicalUserID, req.SessionKey, session.Generation)
				break
			}
		}
	}
	data, err := encodeDocument(session, summary, h.now())
	if errors.Is(err, errTooLarge) {
		return commands.Result{Text: "This session is too large to export (25 MiB limit).", Outcome: commands.Outcome{Status: "rejected", ReasonCode: "export_too_large"}}, nil
	}
	if err != nil {
		return commands.Result{}, err
	}
	return commands.Result{
		Attachments: []commands.Attachment{{
			Filename: exportFilename(session.ID),
			MIMEType: "application/json",
			Data:     data,
		}},
		Outcome: commands.Outcome{Status: "ok", Operation: "session.export", AffectedCount: len(session.Messages)},
	}, nil
}
