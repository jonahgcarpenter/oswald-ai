package browser

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/requestctx"
	providerbrowser "github.com/jonahgcarpenter/oswald-ai/internal/providers/browser"
	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm"
	"github.com/jonahgcarpenter/oswald-ai/internal/tools/governance"
	"github.com/jonahgcarpenter/oswald-ai/internal/tools/registry"
	"github.com/jonahgcarpenter/oswald-ai/internal/transport/media"
	"github.com/jonahgcarpenter/oswald-ai/internal/transport/media/imagecache"
	"github.com/jonahgcarpenter/oswald-ai/internal/vault"
)

// Deps wires one profile's browser backend to model handlers.
type Deps struct {
	Backend providerbrowser.Backend
	Cache   *imagecache.Cache
	Vault   *vault.Store
	Log     *config.Logger
}

// NewHandlers returns the browser handlers keyed by tool name.
func NewHandlers(deps Deps) map[string]registry.Handler {
	handlers := map[string]registry.Handler{
		NavigateName: navigateHandler(deps),
		ActName:      actHandler(deps),
		SnapshotName: snapshotHandler(deps),
		VisionName:   visionHandler(deps),
		ConsoleName:  consoleHandler(deps),
		SessionName:  sessionHandler(deps),
	}
	for name, handler := range NewVaultHandlers(deps) {
		handlers[name] = handler
	}
	return handlers
}

// actHandler dispatches the consolidated browser_act tool onto the existing
// per-action handlers. Internal log event names stay unchanged.
func actHandler(deps Deps) registry.Handler {
	return func(ctx context.Context, args map[string]interface{}) (governance.Result, error) {
		action, ok := stringArg(args, "action")
		action = strings.TrimSpace(action)
		if !ok || action == "" {
			return governance.Result{}, errActionShape
		}
		var allowed []string
		var child map[string]interface{}
		switch action {
		case "click":
			allowed = []string{"ref"}
			child = map[string]interface{}{"ref": args["ref"]}
		case "type":
			allowed = []string{"ref", "text"}
			child = map[string]interface{}{"ref": args["ref"], "text": args["text"]}
		case "scroll":
			allowed = []string{"direction"}
			child = map[string]interface{}{"direction": args["direction"]}
		case "back":
			allowed = nil
			child = map[string]interface{}{}
		case "press":
			allowed = []string{"key"}
			child = map[string]interface{}{"key": args["key"]}
		case "dialog":
			allowed = []string{"dialog_action", "prompt_text", "dialog_id"}
			child = map[string]interface{}{"action": args["dialog_action"], "prompt_text": args["prompt_text"], "dialog_id": args["dialog_id"]}
			for k, v := range child {
				if v == nil {
					delete(child, k)
				}
			}
		default:
			return governance.Result{}, errActionShape
		}
		if err := rejectUnknownArgs(args, append([]string{"action"}, allowed...)...); err != nil {
			return governance.Result{}, err
		}
		switch action {
		case "click":
			return clickHandler(deps)(ctx, child)
		case "type":
			return typeHandler(deps)(ctx, child)
		case "scroll":
			return scrollHandler(deps)(ctx, child)
		case "back":
			return backHandler(deps)(ctx, child)
		case "press":
			return pressHandler(deps)(ctx, child)
		case "dialog":
			return dialogHandler(deps)(ctx, child)
		default:
			return governance.Result{}, errUnknownAction
		}
	}
}

func sessionHandler(deps Deps) registry.Handler {
	return func(ctx context.Context, args map[string]interface{}) (governance.Result, error) {
		started := time.Now()
		meta := requestctx.MetadataFromContext(ctx)
		principal, _ := requestctx.PrincipalFromContext(ctx)
		agentLog := deps.Log.Agent("agent.tool.browser.session", meta.RequestID, principal.CanonicalUserID, principal.Gateway, meta.Model).With(requestctx.LogFields(ctx)...)
		completed := func(status, outcome, action string, running bool, size int64) {
			agentLog.Debug("agent.tool.browser.session.complete", "browser session action completed",
				config.F("tool_name", SessionName), config.F("action", action), config.F("status", status),
				config.F("outcome", outcome), config.F("running", running), config.F("size_bytes", size),
				config.F("duration_ms", time.Since(started).Milliseconds()))
		}
		if err := ctx.Err(); err != nil {
			completed("error", "error", "unknown", false, 0)
			return governance.Result{}, err
		}
		if err := rejectUnknownArgs(args, "action"); err != nil {
			completed("rejected", "rejected", "unknown", false, 0)
			return governance.Result{}, err
		}
		action, ok := stringArg(args, "action")
		action = strings.TrimSpace(action)
		if !ok || (action != "status" && action != "new") {
			completed("rejected", "rejected", action, false, 0)
			return governance.Result{}, errUnknownAction
		}
		profile, err := profileFromContext(ctx)
		if err != nil {
			completed("rejected", "rejected", action, false, 0)
			return governance.Result{}, err
		}
		var data providerbrowser.SessionData
		if action == "new" {
			data, err = deps.Backend.ResetSession(ctx, profile)
		} else {
			data = deps.Backend.SessionStatus(profile)
		}
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				completed("error", "error", action, false, 0)
				return governance.Result{}, fmt.Errorf("browser session canceled: %w", ctxErr)
			}
			completed("error", "error", action, false, 0)
			return governance.Result{}, err
		}
		payload := map[string]interface{}{
			"browser_session": data.Session, "profile_present": data.ProfilePresent,
			"running": data.Running, "size_bytes": data.SizeBytes,
		}
		if data.Replaced {
			payload["replaced_previous"] = true
		}
		content, err := wrapEnvelope(SessionName, payload)
		if err != nil {
			completed("error", "error", action, data.Running, data.SizeBytes)
			return governance.Result{}, err
		}
		completed("ok", "productive", action, data.Running, data.SizeBytes)
		return governance.Result{Content: content, Outcome: governance.OutcomeProductive}, nil
	}
}

func profileFromContext(ctx context.Context) (string, error) {
	principal, ok := requestctx.PrincipalFromContext(ctx)
	if !ok || !principal.Authenticated() {
		return "", errAuthRequired
	}
	return principal.CanonicalUserID, nil
}

func rejectUnknownArgs(args map[string]interface{}, allowed ...string) error {
	for key := range args {
		known := false
		for _, candidate := range allowed {
			if key == candidate {
				known = true
				break
			}
		}
		if !known {
			return fmt.Errorf("unsupported browser argument %q: %w", key, errUnknownArg)
		}
	}
	return nil
}

func stringArg(args map[string]interface{}, key string) (string, bool) {
	raw, ok := args[key].(string)
	return raw, ok
}

func boolArg(args map[string]interface{}, key string, def bool) (bool, error) {
	raw, exists := args[key]
	if !exists {
		return def, nil
	}
	value, ok := raw.(bool)
	if !ok {
		return false, fmt.Errorf("%s must be a boolean: %w", key, errMustBeBool)
	}
	return value, nil
}

func snapshotEnvelope(source string, data providerbrowser.SnapshotData) (string, error) {
	extra := map[string]interface{}{}
	if data.TextExcerpt != "" {
		extra["text_excerpt"] = data.TextExcerpt
	}
	if data.PageStatus != "" {
		extra["page_status"] = data.PageStatus
		extra["challenge_reason"] = data.ChallengeReason
		extra["bot_detection_warning"] = "This is a bot challenge page, not the requested content. Do not retry this host or mirrors in this turn. Use an API, web search, or report the blocker."
	}
	return boundSnapshotExtra(source, data.Snapshot, data.ElementCount, data.Path, data.PendingDialogs, extra)
}

func navigateHandler(deps Deps) registry.Handler {
	return func(ctx context.Context, args map[string]interface{}) (governance.Result, error) {
		started := time.Now()
		meta := requestctx.MetadataFromContext(ctx)
		principal, _ := requestctx.PrincipalFromContext(ctx)
		agentLog := deps.Log.Agent("agent.tool.browser.navigate", meta.RequestID, principal.CanonicalUserID, principal.Gateway, meta.Model).With(requestctx.LogFields(ctx)...)
		completed := func(status, outcome string, elementCount, snapshotChars, urlChars int) {
			agentLog.Debug("agent.tool.browser.navigate.complete", "browser navigate completed",
				config.F("tool_name", NavigateName), config.F("status", status), config.F("outcome", outcome),
				config.F("element_count", elementCount), config.F("snapshot_chars", snapshotChars),
				config.F("url_chars", urlChars), config.F("duration_ms", time.Since(started).Milliseconds()))
		}
		if err := ctx.Err(); err != nil {
			completed("error", "error", 0, 0, 0)
			return governance.Result{}, err
		}
		if err := rejectUnknownArgs(args, "url"); err != nil {
			completed("rejected", "rejected", 0, 0, 0)
			return governance.Result{}, err
		}
		rawURL, ok := stringArg(args, "url")
		if !ok || strings.TrimSpace(rawURL) == "" || !utf8.ValidString(rawURL) || len(rawURL) > 2048 {
			completed("rejected", "rejected", 0, 0, utf8.RuneCountInString(rawURL))
			return governance.Result{}, errURLShape
		}
		profile, err := profileFromContext(ctx)
		if err != nil {
			completed("rejected", "rejected", 0, 0, utf8.RuneCountInString(rawURL))
			return governance.Result{}, err
		}
		agentLog.Debug("agent.tool.browser.navigate.start", "starting browser navigate",
			config.F("tool_name", NavigateName), config.F("url_chars", utf8.RuneCountInString(rawURL)))
		data, err := deps.Backend.Navigate(ctx, profile, rawURL)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				completed("error", "error", 0, 0, utf8.RuneCountInString(rawURL))
				return governance.Result{}, fmt.Errorf("browser navigate canceled: %w", ctxErr)
			}
			completed("error", "error", 0, 0, utf8.RuneCountInString(rawURL))
			return governance.Result{}, err
		}
		extra := map[string]interface{}{"url": data.URL, "title": data.Title}
		if data.TextExcerpt != "" {
			extra["text_excerpt"] = data.TextExcerpt
		}
		if data.PageStatus != "" {
			extra["page_status"] = data.PageStatus
			extra["challenge_reason"] = data.ChallengeReason
		}
		if data.BotWarning || data.PageStatus == "bot_challenge" {
			extra["bot_detection_warning"] = "This is a bot challenge page, not the requested content. Do not retry this host or mirrors in this turn. Use an API, web search, or report the blocker. " +
				"Options: 1) Fall back to a site API or search result, 2) Report that manual verification is needed."
		}
		if data.Partial {
			extra["partial"] = true
		}
		content, err := boundSnapshotExtra(NavigateName, data.Snapshot, data.ElementCount, "", data.PendingDialogs, extra)
		if err != nil {
			completed("error", "error", data.ElementCount, utf8.RuneCountInString(data.Snapshot), utf8.RuneCountInString(rawURL))
			return governance.Result{}, err
		}
		outcome := governance.OutcomeProductive
		outcomeLabel := "ok"
		reason := ""
		if data.PageStatus == "bot_challenge" {
			outcome = governance.OutcomeUnproductive
			outcomeLabel = "unproductive"
			reason = "bot_challenge"
		}
		completed("ok", outcomeLabel, data.ElementCount, utf8.RuneCountInString(data.Snapshot), utf8.RuneCountInString(rawURL))
		result := governance.Result{Content: content, Outcome: outcome, ReasonCode: reason}
		if data.Partial {
			result.IsDegraded = true
			if result.ReasonCode == "" {
				result.ReasonCode = "partial_load"
			}
		}
		return result, nil
	}
}

func snapshotHandler(deps Deps) registry.Handler {
	return func(ctx context.Context, args map[string]interface{}) (governance.Result, error) {
		started := time.Now()
		meta := requestctx.MetadataFromContext(ctx)
		principal, _ := requestctx.PrincipalFromContext(ctx)
		agentLog := deps.Log.Agent("agent.tool.browser.snapshot", meta.RequestID, principal.CanonicalUserID, principal.Gateway, meta.Model).With(requestctx.LogFields(ctx)...)
		completed := func(status, outcome string, elementCount, snapshotChars int) {
			agentLog.Debug("agent.tool.browser.snapshot.complete", "browser snapshot completed",
				config.F("tool_name", SnapshotName), config.F("status", status), config.F("outcome", outcome),
				config.F("element_count", elementCount), config.F("snapshot_chars", snapshotChars),
				config.F("duration_ms", time.Since(started).Milliseconds()))
		}
		if err := ctx.Err(); err != nil {
			completed("error", "error", 0, 0)
			return governance.Result{}, err
		}
		if err := rejectUnknownArgs(args, "full", "images", "include_console"); err != nil {
			completed("rejected", "rejected", 0, 0)
			return governance.Result{}, err
		}
		full, err := boolArg(args, "full", false)
		if err != nil {
			completed("rejected", "rejected", 0, 0)
			return governance.Result{}, err
		}
		includeImages, err := boolArg(args, "images", false)
		if err != nil {
			completed("rejected", "rejected", 0, 0)
			return governance.Result{}, err
		}
		includeConsole, err := boolArg(args, "include_console", false)
		if err != nil {
			completed("rejected", "rejected", 0, 0)
			return governance.Result{}, err
		}
		profile, err := profileFromContext(ctx)
		if err != nil {
			completed("rejected", "rejected", 0, 0)
			return governance.Result{}, err
		}
		agentLog.Debug("agent.tool.browser.snapshot.start", "starting browser snapshot", config.F("tool_name", SnapshotName))
		data, err := deps.Backend.Snapshot(ctx, profile, full)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				completed("error", "error", 0, 0)
				return governance.Result{}, fmt.Errorf("browser snapshot canceled: %w", ctxErr)
			}
			completed("error", "error", 0, 0)
			return governance.Result{}, err
		}
		extra := map[string]interface{}{}
		if !full && data.TextExcerpt != "" {
			extra["text_excerpt"] = data.TextExcerpt
		}
		if data.PageStatus != "" {
			extra["page_status"] = data.PageStatus
			extra["challenge_reason"] = data.ChallengeReason
			extra["bot_detection_warning"] = "This is a bot challenge page, not the requested content. Do not retry this host or mirrors in this turn. Use an API, web search, or report the blocker."
		}
		if includeImages {
			images, imgErr := deps.Backend.Images(ctx, profile)
			if imgErr != nil {
				completed("error", "error", data.ElementCount, utf8.RuneCountInString(data.Snapshot))
				return governance.Result{}, imgErr
			}
			extra["images"] = images.Images
			extra["image_count"] = images.Count
		}
		if includeConsole {
			console, conErr := deps.Backend.Console(ctx, profile, false)
			if conErr != nil {
				completed("error", "error", data.ElementCount, utf8.RuneCountInString(data.Snapshot))
				return governance.Result{}, conErr
			}
			extra["console_messages"] = console.Messages
			extra["js_errors"] = console.Errors
		}
		content, err := boundSnapshotExtra(SnapshotName, data.Snapshot, data.ElementCount, data.Path, data.PendingDialogs, extra)
		if err != nil {
			completed("error", "error", data.ElementCount, utf8.RuneCountInString(data.Snapshot))
			return governance.Result{}, err
		}
		outcome := governance.OutcomeProductive
		reason := ""
		if data.PageStatus == "bot_challenge" {
			outcome = governance.OutcomeUnproductive
			reason = "bot_challenge"
		}
		completed("ok", string(outcome), data.ElementCount, utf8.RuneCountInString(data.Snapshot))
		return governance.Result{Content: content, Outcome: outcome, ReasonCode: reason}, nil
	}
}

func clickHandler(deps Deps) registry.Handler {
	return func(ctx context.Context, args map[string]interface{}) (governance.Result, error) {
		started := time.Now()
		meta := requestctx.MetadataFromContext(ctx)
		principal, _ := requestctx.PrincipalFromContext(ctx)
		agentLog := deps.Log.Agent("agent.tool.browser.click", meta.RequestID, principal.CanonicalUserID, principal.Gateway, meta.Model).With(requestctx.LogFields(ctx)...)
		completed := func(status, outcome string, elementCount, snapshotChars int) {
			agentLog.Debug("agent.tool.browser.click.complete", "browser click completed",
				config.F("tool_name", ClickName), config.F("status", status), config.F("outcome", outcome),
				config.F("element_count", elementCount), config.F("snapshot_chars", snapshotChars),
				config.F("duration_ms", time.Since(started).Milliseconds()))
		}
		if err := ctx.Err(); err != nil {
			completed("error", "error", 0, 0)
			return governance.Result{}, err
		}
		if err := rejectUnknownArgs(args, "ref"); err != nil {
			completed("rejected", "rejected", 0, 0)
			return governance.Result{}, err
		}
		ref, ok := stringArg(args, "ref")
		if !ok || strings.TrimSpace(ref) == "" {
			completed("rejected", "rejected", 0, 0)
			return governance.Result{}, errRefShape
		}
		profile, err := profileFromContext(ctx)
		if err != nil {
			completed("rejected", "rejected", 0, 0)
			return governance.Result{}, err
		}
		agentLog.Debug("agent.tool.browser.click.start", "starting browser click", config.F("tool_name", ClickName))
		data, err := deps.Backend.Click(ctx, profile, ref)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				completed("error", "error", 0, 0)
				return governance.Result{}, fmt.Errorf("browser click canceled: %w", ctxErr)
			}
			completed("error", "error", 0, 0)
			return governance.Result{}, err
		}
		content, err := snapshotEnvelope(ClickName, data)
		if err != nil {
			completed("error", "error", data.ElementCount, utf8.RuneCountInString(data.Snapshot))
			return governance.Result{}, err
		}
		completed("ok", "ok", data.ElementCount, utf8.RuneCountInString(data.Snapshot))
		return governance.Result{Content: content, Outcome: governance.OutcomeProductive}, nil
	}
}

func typeHandler(deps Deps) registry.Handler {
	return func(ctx context.Context, args map[string]interface{}) (result governance.Result, err error) {
		started := time.Now()
		meta := requestctx.MetadataFromContext(ctx)
		principal, _ := requestctx.PrincipalFromContext(ctx)
		agentLog := deps.Log.Agent("agent.tool.browser.type", meta.RequestID, principal.CanonicalUserID, principal.Gateway, meta.Model).With(requestctx.LogFields(ctx)...)
		completed := func(status, outcome string, elementCount, snapshotChars int) {
			agentLog.Debug("agent.tool.browser.type.complete", "browser type completed",
				config.F("tool_name", TypeName), config.F("status", status), config.F("outcome", outcome),
				config.F("element_count", elementCount), config.F("snapshot_chars", snapshotChars),
				config.F("duration_ms", time.Since(started).Milliseconds()))
		}
		if err := ctx.Err(); err != nil {
			completed("error", "error", 0, 0)
			return governance.Result{}, err
		}
		if err := rejectUnknownArgs(args, "ref", "text"); err != nil {
			completed("rejected", "rejected", 0, 0)
			return governance.Result{}, err
		}
		ref, ok := stringArg(args, "ref")
		if !ok || strings.TrimSpace(ref) == "" {
			completed("rejected", "rejected", 0, 0)
			return governance.Result{}, errRefShape
		}
		text, ok := stringArg(args, "text")
		if !ok {
			completed("rejected", "rejected", 0, 0)
			return governance.Result{}, errTextType
		}
		profile, err := profileFromContext(ctx)
		if err != nil {
			completed("rejected", "rejected", 0, 0)
			return governance.Result{}, err
		}
		agentLog.Debug("agent.tool.browser.type.start", "starting browser type",
			config.F("tool_name", TypeName), config.F("text_chars", utf8.RuneCountInString(text)))
		data, err := deps.Backend.Fill(ctx, profile, ref, text)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				completed("error", "error", 0, 0)
				return governance.Result{}, fmt.Errorf("browser type canceled: %w", ctxErr)
			}
			completed("error", "error", 0, 0)
			return governance.Result{}, err
		}
		content, err := snapshotEnvelope(TypeName, data)
		if err != nil {
			completed("error", "error", data.ElementCount, utf8.RuneCountInString(data.Snapshot))
			return governance.Result{}, err
		}
		completed("ok", "ok", data.ElementCount, utf8.RuneCountInString(data.Snapshot))
		return governance.Result{Content: content, Outcome: governance.OutcomeProductive}, nil
	}
}

func scrollHandler(deps Deps) registry.Handler {
	return func(ctx context.Context, args map[string]interface{}) (governance.Result, error) {
		started := time.Now()
		meta := requestctx.MetadataFromContext(ctx)
		principal, _ := requestctx.PrincipalFromContext(ctx)
		agentLog := deps.Log.Agent("agent.tool.browser.scroll", meta.RequestID, principal.CanonicalUserID, principal.Gateway, meta.Model).With(requestctx.LogFields(ctx)...)
		completed := func(status, outcome string, elementCount, snapshotChars int) {
			agentLog.Debug("agent.tool.browser.scroll.complete", "browser scroll completed",
				config.F("tool_name", ScrollName), config.F("status", status), config.F("outcome", outcome),
				config.F("element_count", elementCount), config.F("snapshot_chars", snapshotChars),
				config.F("duration_ms", time.Since(started).Milliseconds()))
		}
		if err := ctx.Err(); err != nil {
			completed("error", "error", 0, 0)
			return governance.Result{}, err
		}
		if err := rejectUnknownArgs(args, "direction"); err != nil {
			completed("rejected", "rejected", 0, 0)
			return governance.Result{}, err
		}
		direction, ok := stringArg(args, "direction")
		if !ok || (direction != "up" && direction != "down") {
			completed("rejected", "rejected", 0, 0)
			return governance.Result{}, errDirectionShape
		}
		profile, err := profileFromContext(ctx)
		if err != nil {
			completed("rejected", "rejected", 0, 0)
			return governance.Result{}, err
		}
		agentLog.Debug("agent.tool.browser.scroll.start", "starting browser scroll", config.F("tool_name", ScrollName))
		data, err := deps.Backend.Scroll(ctx, profile, direction)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				completed("error", "error", 0, 0)
				return governance.Result{}, fmt.Errorf("browser scroll canceled: %w", ctxErr)
			}
			completed("error", "error", 0, 0)
			return governance.Result{}, err
		}
		content, err := snapshotEnvelope(ScrollName, data)
		if err != nil {
			completed("error", "error", data.ElementCount, utf8.RuneCountInString(data.Snapshot))
			return governance.Result{}, err
		}
		completed("ok", "ok", data.ElementCount, utf8.RuneCountInString(data.Snapshot))
		return governance.Result{Content: content, Outcome: governance.OutcomeProductive}, nil
	}
}

func backHandler(deps Deps) registry.Handler {
	return func(ctx context.Context, args map[string]interface{}) (governance.Result, error) {
		started := time.Now()
		meta := requestctx.MetadataFromContext(ctx)
		principal, _ := requestctx.PrincipalFromContext(ctx)
		agentLog := deps.Log.Agent("agent.tool.browser.back", meta.RequestID, principal.CanonicalUserID, principal.Gateway, meta.Model).With(requestctx.LogFields(ctx)...)
		completed := func(status, outcome string, elementCount, snapshotChars int) {
			agentLog.Debug("agent.tool.browser.back.complete", "browser back completed",
				config.F("tool_name", BackName), config.F("status", status), config.F("outcome", outcome),
				config.F("element_count", elementCount), config.F("snapshot_chars", snapshotChars),
				config.F("duration_ms", time.Since(started).Milliseconds()))
		}
		if err := ctx.Err(); err != nil {
			completed("error", "error", 0, 0)
			return governance.Result{}, err
		}
		if err := rejectUnknownArgs(args); err != nil {
			completed("rejected", "rejected", 0, 0)
			return governance.Result{}, err
		}
		profile, err := profileFromContext(ctx)
		if err != nil {
			completed("rejected", "rejected", 0, 0)
			return governance.Result{}, err
		}
		agentLog.Debug("agent.tool.browser.back.start", "starting browser back", config.F("tool_name", BackName))
		data, err := deps.Backend.Back(ctx, profile)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				completed("error", "error", 0, 0)
				return governance.Result{}, fmt.Errorf("browser back canceled: %w", ctxErr)
			}
			completed("error", "error", 0, 0)
			return governance.Result{}, err
		}
		extra := map[string]interface{}{"url": data.URL, "title": data.Title}
		if data.TextExcerpt != "" {
			extra["text_excerpt"] = data.TextExcerpt
		}
		if data.PageStatus != "" {
			extra["page_status"] = data.PageStatus
			extra["challenge_reason"] = data.ChallengeReason
			extra["bot_detection_warning"] = "This is a bot challenge page, not the requested content. Do not retry this host or mirrors in this turn. Use an API, web search, or report the blocker."
		}
		if data.Partial {
			extra["partial"] = true
		}
		content, err := boundSnapshotExtra(BackName, data.Snapshot, data.ElementCount, "", data.PendingDialogs, extra)
		if err != nil {
			completed("error", "error", data.ElementCount, utf8.RuneCountInString(data.Snapshot))
			return governance.Result{}, err
		}
		outcome := governance.OutcomeProductive
		reason := ""
		if data.PageStatus == "bot_challenge" {
			outcome = governance.OutcomeUnproductive
			reason = "bot_challenge"
		}
		completed("ok", string(outcome), data.ElementCount, utf8.RuneCountInString(data.Snapshot))
		result := governance.Result{Content: content, Outcome: outcome, ReasonCode: reason}
		if data.Partial {
			result.IsDegraded = true
			if result.ReasonCode == "" {
				result.ReasonCode = "partial_load"
			}
		}
		return result, nil
	}
}

func pressHandler(deps Deps) registry.Handler {
	return func(ctx context.Context, args map[string]interface{}) (governance.Result, error) {
		started := time.Now()
		meta := requestctx.MetadataFromContext(ctx)
		principal, _ := requestctx.PrincipalFromContext(ctx)
		agentLog := deps.Log.Agent("agent.tool.browser.press", meta.RequestID, principal.CanonicalUserID, principal.Gateway, meta.Model).With(requestctx.LogFields(ctx)...)
		completed := func(status, outcome string, elementCount, snapshotChars int) {
			agentLog.Debug("agent.tool.browser.press.complete", "browser press completed",
				config.F("tool_name", PressName), config.F("status", status), config.F("outcome", outcome),
				config.F("element_count", elementCount), config.F("snapshot_chars", snapshotChars),
				config.F("duration_ms", time.Since(started).Milliseconds()))
		}
		if err := ctx.Err(); err != nil {
			completed("error", "error", 0, 0)
			return governance.Result{}, err
		}
		if err := rejectUnknownArgs(args, "key"); err != nil {
			completed("rejected", "rejected", 0, 0)
			return governance.Result{}, err
		}
		key, ok := stringArg(args, "key")
		if !ok || strings.TrimSpace(key) == "" {
			completed("rejected", "rejected", 0, 0)
			return governance.Result{}, errKeyShape
		}
		profile, err := profileFromContext(ctx)
		if err != nil {
			completed("rejected", "rejected", 0, 0)
			return governance.Result{}, err
		}
		agentLog.Debug("agent.tool.browser.press.start", "starting browser press", config.F("tool_name", PressName))
		data, err := deps.Backend.Press(ctx, profile, key)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				completed("error", "error", 0, 0)
				return governance.Result{}, fmt.Errorf("browser press canceled: %w", ctxErr)
			}
			completed("error", "error", 0, 0)
			return governance.Result{}, err
		}
		content, err := snapshotEnvelope(PressName, data)
		if err != nil {
			completed("error", "error", data.ElementCount, utf8.RuneCountInString(data.Snapshot))
			return governance.Result{}, err
		}
		completed("ok", "ok", data.ElementCount, utf8.RuneCountInString(data.Snapshot))
		return governance.Result{Content: content, Outcome: governance.OutcomeProductive}, nil
	}
}

func getImagesHandler(deps Deps) registry.Handler {
	return func(ctx context.Context, args map[string]interface{}) (governance.Result, error) {
		started := time.Now()
		meta := requestctx.MetadataFromContext(ctx)
		principal, _ := requestctx.PrincipalFromContext(ctx)
		agentLog := deps.Log.Agent("agent.tool.browser.get_images", meta.RequestID, principal.CanonicalUserID, principal.Gateway, meta.Model).With(requestctx.LogFields(ctx)...)
		completed := func(status, outcome string, imageCount int) {
			agentLog.Debug("agent.tool.browser.get_images.complete", "browser get images completed",
				config.F("tool_name", GetImagesName), config.F("status", status), config.F("outcome", outcome),
				config.F("image_count", imageCount), config.F("duration_ms", time.Since(started).Milliseconds()))
		}
		if err := ctx.Err(); err != nil {
			completed("error", "error", 0)
			return governance.Result{}, err
		}
		if err := rejectUnknownArgs(args); err != nil {
			completed("rejected", "rejected", 0)
			return governance.Result{}, err
		}
		profile, err := profileFromContext(ctx)
		if err != nil {
			completed("rejected", "rejected", 0)
			return governance.Result{}, err
		}
		agentLog.Debug("agent.tool.browser.get_images.start", "starting browser get images", config.F("tool_name", GetImagesName))
		data, err := deps.Backend.Images(ctx, profile)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				completed("error", "error", 0)
				return governance.Result{}, fmt.Errorf("browser images canceled: %w", ctxErr)
			}
			completed("error", "error", 0)
			return governance.Result{}, err
		}
		images := make([]map[string]interface{}, 0, len(data.Images))
		for _, img := range data.Images {
			entry := map[string]interface{}{"src": img.Src}
			if img.Alt != "" {
				entry["alt"] = img.Alt
			}
			if img.Width > 0 {
				entry["width"] = img.Width
			}
			if img.Height > 0 {
				entry["height"] = img.Height
			}
			images = append(images, entry)
		}
		content, err := wrapEnvelope(GetImagesName, map[string]interface{}{"images": images, "count": data.Count})
		if err != nil {
			completed("error", "error", data.Count)
			return governance.Result{}, err
		}
		outcome := governance.OutcomeProductive
		reason := ""
		if data.Count == 0 {
			outcome = governance.OutcomeUnproductive
			reason = "no_results"
		}
		completed("ok", string(outcome), data.Count)
		return governance.Result{Content: content, Outcome: outcome, ReasonCode: reason}, nil
	}
}

func visionHandler(deps Deps) registry.Handler {
	return func(ctx context.Context, args map[string]interface{}) (governance.Result, error) {
		started := time.Now()
		meta := requestctx.MetadataFromContext(ctx)
		principal, _ := requestctx.PrincipalFromContext(ctx)
		agentLog := deps.Log.Agent("agent.tool.browser.vision", meta.RequestID, principal.CanonicalUserID, principal.Gateway, meta.Model).With(requestctx.LogFields(ctx)...)
		completed := func(status, outcome string, imageBytes int) {
			agentLog.Debug("agent.tool.browser.vision.complete", "browser vision completed",
				config.F("tool_name", VisionName), config.F("status", status), config.F("outcome", outcome),
				config.F("image_bytes", imageBytes), config.F("duration_ms", time.Since(started).Milliseconds()))
		}
		if err := ctx.Err(); err != nil {
			completed("error", "error", 0)
			return governance.Result{}, err
		}
		principalCheck, ok := requestctx.PrincipalFromContext(ctx)
		if !ok || !principalCheck.Authenticated() || principalCheck.Gateway == "openai" {
			completed("rejected", "rejected", 0)
			return governance.Result{}, errVisionAuth
		}
		if err := rejectUnknownArgs(args, "question", "annotate"); err != nil {
			completed("rejected", "rejected", 0)
			return governance.Result{}, err
		}
		question, ok := stringArg(args, "question")
		question = strings.TrimSpace(question)
		if !ok || question == "" || !utf8.ValidString(question) || utf8.RuneCountInString(question) > 2000 {
			completed("rejected", "rejected", 0)
			return governance.Result{}, errQuestionLength
		}
		annotate, err := boolArg(args, "annotate", false)
		if err != nil {
			completed("rejected", "rejected", 0)
			return governance.Result{}, err
		}
		profile, err := profileFromContext(ctx)
		if err != nil {
			completed("rejected", "rejected", 0)
			return governance.Result{}, err
		}
		agentLog.Debug("agent.tool.browser.vision.start", "starting browser vision",
			config.F("tool_name", VisionName), config.F("question_chars", utf8.RuneCountInString(question)))
		shot, err := deps.Backend.Screenshot(ctx, profile, annotate)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				completed("error", "error", 0)
				return governance.Result{}, fmt.Errorf("browser vision canceled: %w", ctxErr)
			}
			completed("error", "error", 0)
			return governance.Result{}, err
		}
		if deps.Cache == nil {
			completed("error", "error", len(shot.PNG))
			return governance.Result{}, errVisionCache
		}
		path, err := deps.Cache.Save(ctx, profile, shot.PNG, "image/png")
		if err != nil {
			completed("error", "error", len(shot.PNG))
			return governance.Result{}, errVisionStore
		}
		normalized, err := media.NormalizeVisionImage(ctx, shot.PNG, "image/png", nil)
		if err != nil {
			completed("error", "error", len(shot.PNG))
			return governance.Result{}, err
		}
		geometry := &llm.ImageGeometry{SourceWidth: normalized.OriginalWidth, SourceHeight: normalized.OriginalHeight, Width: normalized.Width, Height: normalized.Height}
		normalized.Image.Geometry = geometry
		content := "Screenshot captured into your context — you can see it natively now.\nUse your built-in vision to answer the user.\n\nQuestion: " + question + "\n\nscreenshot_path: " + path
		content += media.ImageGeometryNote(geometry)
		completed("ok", "ok", len(shot.PNG))
		return governance.Result{Content: content, Outcome: governance.OutcomeProductive, Images: []llm.InputImage{normalized.Image}}, nil
	}
}

func dialogHandler(deps Deps) registry.Handler {
	return func(ctx context.Context, args map[string]interface{}) (governance.Result, error) {
		started := time.Now()
		meta := requestctx.MetadataFromContext(ctx)
		principal, _ := requestctx.PrincipalFromContext(ctx)
		agentLog := deps.Log.Agent("agent.tool.browser.dialog", meta.RequestID, principal.CanonicalUserID, principal.Gateway, meta.Model).With(requestctx.LogFields(ctx)...)
		completed := func(status, outcome string, elementCount, snapshotChars int) {
			agentLog.Debug("agent.tool.browser.dialog.complete", "browser dialog completed",
				config.F("tool_name", DialogName), config.F("status", status), config.F("outcome", outcome),
				config.F("element_count", elementCount), config.F("snapshot_chars", snapshotChars),
				config.F("duration_ms", time.Since(started).Milliseconds()))
		}
		if err := ctx.Err(); err != nil {
			completed("error", "error", 0, 0)
			return governance.Result{}, err
		}
		if err := rejectUnknownArgs(args, "action", "prompt_text", "dialog_id"); err != nil {
			completed("rejected", "rejected", 0, 0)
			return governance.Result{}, err
		}
		action, ok := stringArg(args, "action")
		if !ok || (strings.TrimSpace(action) != "accept" && strings.TrimSpace(action) != "dismiss") {
			completed("rejected", "rejected", 0, 0)
			return governance.Result{}, errDialogAction
		}
		var promptText, dialogID string
		if raw, exists := args["prompt_text"]; exists {
			text, ok := raw.(string)
			if !ok {
				completed("rejected", "rejected", 0, 0)
				return governance.Result{}, errPromptText
			}
			promptText = text
		}
		if raw, exists := args["dialog_id"]; exists {
			id, ok := raw.(string)
			if !ok {
				completed("rejected", "rejected", 0, 0)
				return governance.Result{}, errDialogShape
			}
			dialogID = id
		}
		profile, err := profileFromContext(ctx)
		if err != nil {
			completed("rejected", "rejected", 0, 0)
			return governance.Result{}, err
		}
		agentLog.Debug("agent.tool.browser.dialog.start", "starting browser dialog", config.F("tool_name", DialogName))
		data, err := deps.Backend.RespondToDialog(ctx, profile, strings.TrimSpace(action), promptText, strings.TrimSpace(dialogID))
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				completed("error", "error", 0, 0)
				return governance.Result{}, fmt.Errorf("browser dialog canceled: %w", ctxErr)
			}
			completed("error", "error", 0, 0)
			return governance.Result{}, err
		}
		content, err := snapshotEnvelope(DialogName, data)
		if err != nil {
			completed("error", "error", data.ElementCount, utf8.RuneCountInString(data.Snapshot))
			return governance.Result{}, err
		}
		completed("ok", "ok", data.ElementCount, utf8.RuneCountInString(data.Snapshot))
		return governance.Result{Content: content, Outcome: governance.OutcomeProductive}, nil
	}
}

func consoleHandler(deps Deps) registry.Handler {
	return func(ctx context.Context, args map[string]interface{}) (governance.Result, error) {
		started := time.Now()
		meta := requestctx.MetadataFromContext(ctx)
		principal, _ := requestctx.PrincipalFromContext(ctx)
		agentLog := deps.Log.Agent("agent.tool.browser.console", meta.RequestID, principal.CanonicalUserID, principal.Gateway, meta.Model).With(requestctx.LogFields(ctx)...)
		completed := func(status, outcome string, messageCount, errorCount int) {
			agentLog.Debug("agent.tool.browser.console.complete", "browser console completed",
				config.F("tool_name", ConsoleName), config.F("status", status), config.F("outcome", outcome),
				config.F("message_count", messageCount), config.F("error_count", errorCount),
				config.F("duration_ms", time.Since(started).Milliseconds()))
		}
		if err := ctx.Err(); err != nil {
			completed("error", "error", 0, 0)
			return governance.Result{}, err
		}
		if err := rejectUnknownArgs(args, "clear", "expression"); err != nil {
			completed("rejected", "rejected", 0, 0)
			return governance.Result{}, err
		}
		profile, err := profileFromContext(ctx)
		if err != nil {
			completed("rejected", "rejected", 0, 0)
			return governance.Result{}, err
		}
		if raw, exists := args["expression"]; exists {
			expression, ok := raw.(string)
			if !ok || strings.TrimSpace(expression) == "" {
				completed("rejected", "rejected", 0, 0)
				return governance.Result{}, errExprShape
			}
			agentLog.Debug("agent.tool.browser.console.start", "starting browser eval", config.F("tool_name", ConsoleName))
			eval, err := deps.Backend.Eval(ctx, profile, expression)
			if err != nil {
				if ctxErr := ctx.Err(); ctxErr != nil {
					completed("error", "error", 0, 0)
					return governance.Result{}, fmt.Errorf("browser eval canceled: %w", ctxErr)
				}
				completed("error", "error", 0, 0)
				return governance.Result{}, err
			}
			content, err := wrapEnvelope(ConsoleName, map[string]interface{}{"result": eval.Result})
			if err != nil {
				completed("error", "error", 0, 0)
				return governance.Result{}, err
			}
			completed("ok", "ok", 0, 0)
			return governance.Result{Content: content, Outcome: governance.OutcomeProductive}, nil
		}
		clear, err := boolArg(args, "clear", false)
		if err != nil {
			completed("rejected", "rejected", 0, 0)
			return governance.Result{}, err
		}
		agentLog.Debug("agent.tool.browser.console.start", "starting browser console", config.F("tool_name", ConsoleName))
		data, err := deps.Backend.Console(ctx, profile, clear)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				completed("error", "error", 0, 0)
				return governance.Result{}, fmt.Errorf("browser console canceled: %w", ctxErr)
			}
			completed("error", "error", 0, 0)
			return governance.Result{}, err
		}
		messages := make([]map[string]interface{}, 0, len(data.Messages))
		for _, m := range data.Messages {
			entry := map[string]interface{}{"type": m.Type, "text": m.Text}
			if m.Source != "" {
				entry["source"] = m.Source
			}
			messages = append(messages, entry)
		}
		jsErrors := make([]map[string]interface{}, 0, len(data.Errors))
		for _, e := range data.Errors {
			entry := map[string]interface{}{"message": e.Message}
			if e.Source != "" {
				entry["source"] = e.Source
			}
			jsErrors = append(jsErrors, entry)
		}
		content, err := wrapEnvelope(ConsoleName, map[string]interface{}{
			"console_messages": messages, "js_errors": jsErrors,
			"total_messages": data.TotalMessages, "total_errors": data.TotalErrors,
		})
		if err != nil {
			completed("error", "error", data.TotalMessages, data.TotalErrors)
			return governance.Result{}, err
		}
		completed("ok", "ok", data.TotalMessages, data.TotalErrors)
		return governance.Result{Content: content, Outcome: governance.OutcomeProductive}, nil
	}
}
