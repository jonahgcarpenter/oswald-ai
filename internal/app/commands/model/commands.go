// Package model implements the /model chat command family: showing the
// conversation's resolved model, listing a provider's models live, pinning the
// conversation to one provider/model pair, and setting the profile default.
package model

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jonahgcarpenter/oswald-ai/internal/agent"
	"github.com/jonahgcarpenter/oswald-ai/internal/app/commands"
	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm"
	"github.com/jonahgcarpenter/oswald-ai/internal/session/memory"
)

const (
	// listEntryLimit bounds the provider listing rendered into one chat reply.
	listEntryLimit = 40
	// modelRuneLimit matches the persisted pin field bound.
	modelRuneLimit = 256
	// globalFlag selects the profile default instead of the conversation pin.
	globalFlag = "--global"
)

// Router is the model-routing surface the /model command needs.
type Router interface {
	Resolve(ctx context.Context, owner, sessionKey, gateway, chatID string) (agent.Target, []agent.LinkDegradation)
	HasProvider(provider string) bool
	Providers() []string
	ListProviders(ctx context.Context) []agent.ProviderStatus
	ListModels(ctx context.Context, provider string) ([]llm.ModelEntry, error)
	KnownWindow(provider, model string) (int, bool)
}

// Pins reads and writes the conversation's model pin.
type Pins interface {
	SessionModel(ctx context.Context, owner, sessionKey string) (provider, model string, found bool, err error)
	SetSessionModel(ctx context.Context, owner, sessionKey, provider, model string) error
}

// Defaults sets the profile's default model selection (model.provider +
// model.default) through the mediated config write path.
type Defaults interface {
	SetProfileDefault(ctx context.Context, provider, model string) error
}

// DefaultsFunc adapts a function to Defaults.
type DefaultsFunc func(ctx context.Context, provider, model string) error

// SetProfileDefault runs the wrapped function.
func (f DefaultsFunc) SetProfileDefault(ctx context.Context, provider, model string) error {
	return f(ctx, provider, model)
}

// Favorites reads and writes the profile's favorite models (max 5).
// Implementations persist per profile in state_meta; absent rows read empty.
type Favorites interface {
	ModelFavorites(ctx context.Context, owner string) ([]memory.ModelFavorite, error)
	AddModelFavorite(ctx context.Context, owner, provider, model string) ([]memory.ModelFavorite, error)
	RemoveModelFavorite(ctx context.Context, owner, provider, model string) ([]memory.ModelFavorite, error)
}

type handler struct {
	router   Router
	pins     Pins
	defaults Defaults
	favs     Favorites
}

// New creates the /model command.
func New(router Router, pins Pins, defaults Defaults) commands.Handler {
	return &handler{router: router, pins: pins, defaults: defaults}
}

// NewWithFavorites creates the /model command with favorites support.
// A nil favs keeps legacy behavior: no Favorites section, numeric and fav
// subcommands fall through to provider routing.
func NewWithFavorites(router Router, pins Pins, defaults Defaults, favs Favorites) commands.Handler {
	return &handler{router: router, pins: pins, defaults: defaults, favs: favs}
}

func (h *handler) Definition() commands.Definition {
	return commands.Definition{Name: "model", Summary: "Show or set the model for this conversation", Usage: "/model [provider] | /model <provider>/<model> [--global] | /model <number> | /model fav <list|add|remove>"}
}

func (h *handler) Execute(ctx context.Context, req commands.Request) (commands.Result, error) {
	if !req.Principal.Authenticated() {
		return commands.Result{Text: "Model routing requires an authenticated identity.", Outcome: commands.Outcome{Status: "rejected", ReasonCode: "authentication_required"}}, nil
	}
	globalProvider, globalModel, isGlobal := globalSelectionArgs(req.Args)
	if !isGlobal {
		// fav subcommands validate their own arity below.
		if len(req.Args) > 0 && h.favs != nil && strings.TrimSpace(req.Args[0]) == "fav" {
		} else if len(req.Args) > 1 {
			return commands.Result{Text: commands.UsageText(h.Definition()), Outcome: commands.Outcome{Status: "rejected", ReasonCode: "invalid_arguments"}}, nil
		}
		for _, arg := range req.Args {
			if arg == globalFlag {
				return commands.Result{Text: commands.UsageText(h.Definition()), Outcome: commands.Outcome{Status: "rejected", ReasonCode: "invalid_arguments"}}, nil
			}
		}
	}
	if h.router == nil || h.pins == nil || h.defaults == nil {
		return commands.Result{}, errNotConfigured
	}
	if isGlobal {
		return h.setGlobal(ctx, req, globalProvider, globalModel), nil
	}
	if len(req.Args) == 0 {
		return h.show(ctx, req), nil
	}

	if h.favs != nil && strings.TrimSpace(req.Args[0]) == "fav" {
		return h.fav(ctx, req), nil
	}
	if h.favs != nil {
		if n, err := strconv.Atoi(strings.TrimSpace(req.Args[0])); err == nil && len(req.Args) == 1 {
			return h.setNumber(ctx, req, n), nil
		}
	}

	arg := strings.TrimSpace(req.Args[0])
	if !strings.Contains(arg, "/") {
		return h.list(ctx, arg), nil
	}
	provider, model, _ := strings.Cut(arg, "/")
	provider = normalizeProvider(provider)
	if model = strings.TrimSpace(model); model == "" {
		// A trailing slash selects the provider listing instead of a pin.
		return h.list(ctx, provider), nil
	}
	return h.set(ctx, req, provider, model), nil
}

// ResolveFenceTargets fences the acting profile only for the exact two-argument
// set-global shape, so an unrelated profile's normal work cannot interleave
// with the mediated config write.
func (h *handler) ResolveFenceTargets(_ context.Context, req commands.Request) ([]string, error) {
	if !req.Principal.Authenticated() {
		return nil, nil
	}
	if _, _, ok := globalSelectionArgs(req.Args); !ok {
		return nil, nil
	}
	return []string{req.Principal.CanonicalUserID}, nil
}

// globalSelectionArgs parses the exact set-global form
// "/model <provider>/<model> --global" from already-split arguments.
func globalSelectionArgs(args []string) (provider, model string, ok bool) {
	if len(args) != 2 || args[1] != globalFlag {
		return "", "", false
	}
	selector := strings.TrimSpace(args[0])
	if !strings.Contains(selector, "/") {
		return "", "", false
	}
	provider, model, _ = strings.Cut(selector, "/")
	provider = normalizeProvider(provider)
	model = strings.TrimSpace(model)
	if provider == "" || model == "" {
		return "", "", false
	}
	return provider, model, true
}

// show renders the resolved target with its reported context window and
// every configured provider's listing availability. The window is shown only
// when the router has harvested it from a live listing.
func (h *handler) show(ctx context.Context, req commands.Request) commands.Result {
	owner := req.Principal.CanonicalUserID
	target, _ := h.router.Resolve(ctx, owner, req.SessionKey, req.Principal.Gateway, req.ChatID)
	statuses := h.router.ListProviders(ctx)
	window, ok := h.router.KnownWindow(target.Provider, target.Model)
	if !ok && target.Provider != "" && target.Model != "" {
		// Same harvest-on-miss as /new so both commands agree.
		if _, err := h.router.ListModels(ctx, target.Provider); err == nil {
			window, ok = h.router.KnownWindow(target.Provider, target.Model)
		}
	}

	var text strings.Builder
	if ok && window > 0 {
		fmt.Fprintf(&text, "Current: %s/%s (context %d)\n", target.Provider, target.Model, window)
	} else {
		fmt.Fprintf(&text, "Current: %s/%s\n", target.Provider, target.Model)
	}
	if h.favs != nil {
		if favorites, err := h.favs.ModelFavorites(ctx, owner); err == nil && len(favorites) > 0 {
			favorites = sortedFavoritesByID(favorites)
			text.WriteString("Favorites:\n")
			for _, fav := range favorites {
				fmt.Fprintf(&text, "  %d. %s (%s)\n", fav.ID, fav.Model, fav.Provider)
			}
		}
	}
	if len(statuses) == 0 {
		text.WriteString("Providers: none configured\n")
	} else {
		text.WriteString("Providers:\n")
		for _, status := range statuses {
			if status.Available {
				fmt.Fprintf(&text, "  %s — %d models\n", status.Name, status.ModelCount)
			} else {
				fmt.Fprintf(&text, "  %s — unavailable\n", status.Name)
			}
		}
	}
	if h.favs != nil {
		text.WriteString("Use /model <number> or /model <provider>/<model> to set. Use /model fav add <provider>/<model> to save a favorite (max 5).")
	} else {
		text.WriteString("Use /model <provider> to list its models, /model <provider>/<model> to set.")
	}

	return commands.Result{Text: text.String(), Outcome: commands.Outcome{Status: "ok", Operation: "model.show"}}
}

// list renders one provider's live model listing, capped at listEntryLimit.
func (h *handler) list(ctx context.Context, provider string) commands.Result {
	provider = normalizeProvider(provider)
	models, err := h.router.ListModels(ctx, provider)
	if err != nil {
		if errors.Is(err, agent.ErrProviderUnknown) {
			return commands.Result{
				Text:    unknownProviderText(provider, h.router.Providers()),
				Outcome: commands.Outcome{Status: "rejected", ReasonCode: "unknown_provider", Operation: "model.list"},
			}
		}
		// The fetch error can embed endpoint and credential data; only the
		// provider name the user typed is safe to repeat.
		return commands.Result{
			Text:    fmt.Sprintf("Models for %s are unavailable right now.", provider),
			Outcome: commands.Outcome{Status: "error", ReasonCode: "provider_unavailable", Operation: "model.list"},
		}
	}
	if len(models) == 0 {
		return commands.Result{Text: fmt.Sprintf("No models reported for %s.", provider), Outcome: commands.Outcome{Status: "ok", Operation: "model.list"}}
	}
	return commands.Result{Text: modelListText(models), Outcome: commands.Outcome{Status: "ok", Operation: "model.list"}}
}

// setNumber pins the favorite with the given ID (as shown by show/fav list).
// Existing IDs never shift when favorites are added or removed; removed IDs
// may be reused by later additions.
func (h *handler) setNumber(ctx context.Context, req commands.Request, n int) commands.Result {
	favorites, err := h.favs.ModelFavorites(ctx, req.Principal.CanonicalUserID)
	if err != nil {
		return commands.Result{
			Text:    "Could not load favorites.",
			Outcome: commands.Outcome{Status: "error", ReasonCode: "operation_failed", Operation: "model.set"},
		}
	}
	for _, fav := range favorites {
		if fav.ID == n {
			return h.set(ctx, req, fav.Provider, fav.Model)
		}
	}
	return commands.Result{Text: commands.UsageText(h.Definition()), Outcome: commands.Outcome{Status: "rejected", ReasonCode: "invalid_arguments"}}
}

// fav dispatches /model fav <list|add|remove>.
func (h *handler) fav(ctx context.Context, req commands.Request) commands.Result {
	args := req.Args[1:]
	sub := ""
	if len(args) > 0 {
		sub = strings.TrimSpace(args[0])
	}
	switch sub {
	case "", "list":
		if len(args) > 1 {
			return commands.Result{Text: commands.UsageText(h.Definition()), Outcome: commands.Outcome{Status: "rejected", ReasonCode: "invalid_arguments"}}
		}
		return h.favList(ctx, req)
	case "add":
		if len(args) != 2 {
			return commands.Result{Text: commands.UsageText(h.Definition()), Outcome: commands.Outcome{Status: "rejected", ReasonCode: "invalid_arguments"}}
		}
		return h.favAdd(ctx, req, args[1])
	case "remove":
		if len(args) != 2 {
			return commands.Result{Text: commands.UsageText(h.Definition()), Outcome: commands.Outcome{Status: "rejected", ReasonCode: "invalid_arguments"}}
		}
		return h.favRemove(ctx, req, args[1])
	default:
		return commands.Result{Text: commands.UsageText(h.Definition()), Outcome: commands.Outcome{Status: "rejected", ReasonCode: "invalid_arguments"}}
	}
}

// favList renders the numbered favorites list.
func (h *handler) favList(ctx context.Context, req commands.Request) commands.Result {
	favorites, err := h.favs.ModelFavorites(ctx, req.Principal.CanonicalUserID)
	if err != nil {
		return commands.Result{
			Text:    "Could not load favorites.",
			Outcome: commands.Outcome{Status: "error", ReasonCode: "operation_failed", Operation: "model.fav_list"},
		}
	}
	if len(favorites) == 0 {
		return commands.Result{Text: "(no favorites)", Outcome: commands.Outcome{Status: "ok", Operation: "model.fav_list"}}
	}
	favorites = sortedFavoritesByID(favorites)
	var text strings.Builder
	text.WriteString("Favorites:\n")
	for _, fav := range favorites {
		fmt.Fprintf(&text, "  %d. %s (%s)\n", fav.ID, fav.Model, fav.Provider)
	}
	return commands.Result{Text: strings.TrimRight(text.String(), "\n"), Outcome: commands.Outcome{Status: "ok", Operation: "model.fav_list"}}
}

func sortedFavoritesByID(favorites []memory.ModelFavorite) []memory.ModelFavorite {
	sorted := append([]memory.ModelFavorite(nil), favorites...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	return sorted
}

// favAdd validates and saves one favorite (max 5).
func (h *handler) favAdd(ctx context.Context, req commands.Request, selector string) commands.Result {
	provider, model, ok := cutProviderModel(selector)
	if !ok {
		return commands.Result{Text: commands.UsageText(h.Definition()), Outcome: commands.Outcome{Status: "rejected", ReasonCode: "invalid_arguments"}}
	}
	if !h.router.HasProvider(provider) {
		return commands.Result{
			Text:    unknownProviderText(provider, h.router.Providers()),
			Outcome: commands.Outcome{Status: "rejected", ReasonCode: "unknown_provider", Operation: "model.fav_add"},
		}
	}
	if !utf8.ValidString(model) || utf8.RuneCountInString(model) > modelRuneLimit {
		return commands.Result{Text: commands.UsageText(h.Definition()), Outcome: commands.Outcome{Status: "rejected", ReasonCode: "invalid_arguments"}}
	}
	existing, err := h.favs.ModelFavorites(ctx, req.Principal.CanonicalUserID)
	if err != nil {
		return commands.Result{
			Text:    "Could not load favorites.",
			Outcome: commands.Outcome{Status: "error", ReasonCode: "operation_failed", Operation: "model.fav_add"},
		}
	}
	already := false
	for _, fav := range existing {
		if fav.Provider == provider && fav.Model == model {
			already = true
			break
		}
	}
	if !already && len(existing) >= 5 {
		return commands.Result{
			Text:    "Favorites list is full (5). Remove one with /model fav remove <provider>/<model>.",
			Outcome: commands.Outcome{Status: "rejected", ReasonCode: "operation_failed", Operation: "model.fav_add"},
		}
	}
	favorites, err := h.favs.AddModelFavorite(ctx, req.Principal.CanonicalUserID, provider, model)
	if err != nil {
		return commands.Result{
			Text:    "Could not save the favorite.",
			Outcome: commands.Outcome{Status: "error", ReasonCode: "operation_failed", Operation: "model.fav_add"},
		}
	}
	return commands.Result{
		Text:    fmt.Sprintf("Saved favorite %s/%s (%d of 5).", provider, model, len(favorites)),
		Outcome: commands.Outcome{Status: "ok", Operation: "model.fav_add", IsChanged: true, AffectedCount: 1},
	}
}

// favRemove deletes one favorite by provider/model or by current ID.
func (h *handler) favRemove(ctx context.Context, req commands.Request, selector string) commands.Result {
	selector = strings.TrimSpace(selector)
	if n, err := strconv.Atoi(selector); err == nil {
		favorites, err := h.favs.ModelFavorites(ctx, req.Principal.CanonicalUserID)
		if err != nil {
			return commands.Result{
				Text:    "Could not load favorites.",
				Outcome: commands.Outcome{Status: "error", ReasonCode: "operation_failed", Operation: "model.fav_remove"},
			}
		}
		for _, fav := range favorites {
			if fav.ID == n {
				return h.removeFavorite(ctx, req, fav.Provider, fav.Model)
			}
		}
		return commands.Result{Text: commands.UsageText(h.Definition()), Outcome: commands.Outcome{Status: "rejected", ReasonCode: "invalid_arguments"}}
	}
	provider, model, ok := cutProviderModel(selector)
	if !ok {
		return commands.Result{Text: commands.UsageText(h.Definition()), Outcome: commands.Outcome{Status: "rejected", ReasonCode: "invalid_arguments"}}
	}
	return h.removeFavorite(ctx, req, provider, model)
}

func (h *handler) removeFavorite(ctx context.Context, req commands.Request, provider, model string) commands.Result {
	before, err := h.favs.ModelFavorites(ctx, req.Principal.CanonicalUserID)
	if err != nil {
		return commands.Result{
			Text:    "Could not load favorites.",
			Outcome: commands.Outcome{Status: "error", ReasonCode: "operation_failed", Operation: "model.fav_remove"},
		}
	}
	found := false
	for _, fav := range before {
		if fav.Provider == provider && fav.Model == model {
			found = true
			break
		}
	}
	if !found {
		return commands.Result{
			Text:    fmt.Sprintf("Favorite not found: %s/%s.", provider, model),
			Outcome: commands.Outcome{Status: "rejected", ReasonCode: "not_found", Operation: "model.fav_remove"},
		}
	}
	if _, err := h.favs.RemoveModelFavorite(ctx, req.Principal.CanonicalUserID, provider, model); err != nil {
		return commands.Result{
			Text:    "Could not remove the favorite.",
			Outcome: commands.Outcome{Status: "error", ReasonCode: "operation_failed", Operation: "model.fav_remove"},
		}
	}
	return commands.Result{
		Text:    fmt.Sprintf("Removed favorite %s/%s.", provider, model),
		Outcome: commands.Outcome{Status: "ok", Operation: "model.fav_remove", IsChanged: true, AffectedCount: 1},
	}
}

// cutProviderModel splits and normalizes a provider/model selector.
func cutProviderModel(selector string) (provider, model string, ok bool) {
	selector = strings.TrimSpace(selector)
	if !strings.Contains(selector, "/") {
		return "", "", false
	}
	provider, model, _ = strings.Cut(selector, "/")
	provider = normalizeProvider(provider)
	model = strings.TrimSpace(model)
	if provider == "" || model == "" {
		return "", "", false
	}
	return provider, model, true
}
func (h *handler) set(ctx context.Context, req commands.Request, provider, model string) commands.Result {
	if !h.router.HasProvider(provider) {
		return commands.Result{
			Text:    unknownProviderText(provider, h.router.Providers()),
			Outcome: commands.Outcome{Status: "rejected", ReasonCode: "unknown_provider", Operation: "model.set"},
		}
	}
	if !utf8.ValidString(model) || utf8.RuneCountInString(model) > modelRuneLimit {
		return commands.Result{Text: commands.UsageText(h.Definition()), Outcome: commands.Outcome{Status: "rejected", ReasonCode: "invalid_arguments"}}
	}
	if err := h.pins.SetSessionModel(ctx, req.Principal.CanonicalUserID, req.SessionKey, provider, model); err != nil {
		// Store errors can carry schema or storage detail; only the fixed
		// failure text is user-facing.
		return commands.Result{
			Text:    "Could not set the model for this conversation.",
			Outcome: commands.Outcome{Status: "error", ReasonCode: "operation_failed", Operation: "model.set"},
		}
	}
	return commands.Result{
		Text:    fmt.Sprintf("Model set to %s/%s for this conversation. It applies from your next message and survives /new until changed.", provider, model),
		Outcome: commands.Outcome{Status: "ok", Operation: "model.set", IsChanged: true, AffectedCount: 1},
	}
}

// setGlobal validates the selection, commits the profile default through the
// mediated config path, then pins the acting conversation. The commit is the
// running server's input: the watcher rotates the live default on its next
// tick, so this handler never attempts a rotation itself.
func (h *handler) setGlobal(ctx context.Context, req commands.Request, provider, model string) commands.Result {
	if !h.router.HasProvider(provider) {
		return commands.Result{
			Text:    unknownProviderText(provider, h.router.Providers()),
			Outcome: commands.Outcome{Status: "rejected", ReasonCode: "unknown_provider", Operation: "model.set_global"},
		}
	}
	if !utf8.ValidString(model) || utf8.RuneCountInString(model) > modelRuneLimit {
		return commands.Result{Text: commands.UsageText(h.Definition()), Outcome: commands.Outcome{Status: "rejected", ReasonCode: "invalid_arguments", Operation: "model.set_global"}}
	}
	if err := h.defaults.SetProfileDefault(ctx, provider, model); err != nil {
		// The config error can carry schema detail; only fixed text is
		// user-facing.
		return commands.Result{
			Text:    "Could not set the profile default.",
			Outcome: commands.Outcome{Status: "error", ReasonCode: "operation_failed", Operation: "model.set_global"},
		}
	}
	if err := h.pins.SetSessionModel(ctx, req.Principal.CanonicalUserID, req.SessionKey, provider, model); err != nil {
		// The default is already committed; report the pin failure honestly
		// instead of undoing a successful config write.
		return commands.Result{
			Text:    fmt.Sprintf("Profile default set to %s/%s — applies live. Could not pin this conversation.", provider, model),
			Outcome: commands.Outcome{Status: "ok", Operation: "model.set_global", IsChanged: true, AffectedCount: 1},
		}
	}
	return commands.Result{
		Text:    fmt.Sprintf("Profile default set to %s/%s — applies live (the running server picks it up within seconds). This conversation is pinned to it.", provider, model),
		Outcome: commands.Outcome{Status: "ok", Operation: "model.set_global", IsChanged: true, AffectedCount: 2},
	}
}

// modelListText renders entries as plain short lines and names the truncation
// remainder so the operator can reach the full listing from the CLI.
func modelListText(models []llm.ModelEntry) string {
	shown := models
	if len(shown) > listEntryLimit {
		shown = shown[:listEntryLimit]
	}
	var text strings.Builder
	for _, entry := range shown {
		if entry.Window > 0 {
			fmt.Fprintf(&text, "  %s (context %d)\n", entry.ID, entry.Window)
		} else {
			fmt.Fprintf(&text, "  %s\n", entry.ID)
		}
	}
	if len(models) > listEntryLimit {
		fmt.Fprintf(&text, "  …and %d more — oswald model list shows all\n", len(models)-listEntryLimit)
	}
	return strings.TrimRight(text.String(), "\n")
}

// unknownProviderText names the rejected provider and the configured set so
// the user can correct the command without another round trip.
func unknownProviderText(provider string, configured []string) string {
	list := "none"
	if len(configured) > 0 {
		list = strings.Join(configured, ", ")
	}
	return fmt.Sprintf("Unknown provider: %s. Configured: %s.", provider, list)
}

// normalizeProvider trims whitespace and the config-selector custom: prefix;
// the runtime provider identity never carries it.
func normalizeProvider(provider string) string {
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(provider), "custom:"))
}
