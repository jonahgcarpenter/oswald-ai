package browser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jonahgcarpenter/oswald-ai/internal/providers/browser/launcher"
)

// pageTransport is the per-session CDP surface. cdpPage implements it against
// a live Chromium; tests substitute a fake.
type pageTransport interface {
	Navigate(ctx context.Context, url string) (finalURL, title string, err error)
	Evaluate(ctx context.Context, expression string) (string, error)
	Screenshot(ctx context.Context) ([]byte, error)
	GoBack(ctx context.Context) (finalURL, title string, err error)
	PendingDialog() (PendingDialog, bool)
	RespondDialog(ctx context.Context, accept bool, promptText string) error
	Blank(ctx context.Context) error
	Close() error
}

// cdpPage drives one DevTools page target.
type cdpPage struct {
	conn   *cdpConn
	onLog  func(consoleType, text, source string)
	onErr  func(message, source string)
	wsURL  string
	debug  string
	closed bool

	mu              sync.Mutex
	pending         *PendingDialog
	dialogCount     int
	navSeq          int
	loaderCommitted map[string]bool
	networkIdle     map[string]bool
	lastNetError    string
}

// openPage dials endpointURL's first page target and enables console/exception
// events into onLog/onErr.
func openPage(ctx context.Context, endpointURL string, onLog func(string, string, string), onErr func(string, string)) (*cdpPage, error) {
	targets, err := launcher.ListTargets(ctx, endpointURL)
	if err != nil {
		return nil, err
	}
	if len(targets) == 0 {
		return nil, fmt.Errorf("no browser page target at %s: %w", endpointURL, errNoTarget)
	}
	p := &cdpPage{onLog: onLog, onErr: onErr, wsURL: targets[0], debug: endpointURL}
	conn, err := dialCDP(ctx, targets[0], p.handleEvent)
	if err != nil {
		return nil, err
	}
	p.conn = conn
	// Best-effort domain enable; a failure here degrades console buffers only.
	_ = p.enable(ctx)
	return p, nil
}

func (p *cdpPage) enable(ctx context.Context) error {
	for _, method := range []string{"Runtime.enable", "Page.enable", "Log.enable", "Network.enable"} {
		if _, err := p.conn.Call(ctx, method, map[string]interface{}{}); err != nil {
			return err
		}
	}
	_, _ = p.conn.Call(ctx, "Page.setLifecycleEventsEnabled", map[string]interface{}{"enabled": true})
	return nil
}

func (p *cdpPage) handleEvent(method string, params json.RawMessage) {
	switch method {
	case "Runtime.consoleAPICalled":
		var evt struct {
			Type string `json:"type"`
			Args []struct {
				Value *string `json:"value"`
			} `json:"args"`
			StackTrace *struct {
				CallFrames []struct {
					URL string `json:"url"`
				} `json:"callFrames"`
			} `json:"stackTrace"`
		}
		if err := json.Unmarshal(params, &evt); err != nil || p.onLog == nil {
			return
		}
		text := ""
		for _, a := range evt.Args {
			if a.Value != nil {
				if text != "" {
					text += " "
				}
				text += *a.Value
			}
		}
		source := ""
		if evt.StackTrace != nil && len(evt.StackTrace.CallFrames) > 0 {
			source = evt.StackTrace.CallFrames[0].URL
		}
		p.onLog(evt.Type, text, source)
	case "Runtime.exceptionThrown":
		var evt struct {
			ExceptionDetails struct {
				Text string `json:"text"`
				URL  string `json:"url"`
			} `json:"exceptionDetails"`
		}
		if err := json.Unmarshal(params, &evt); err != nil || p.onErr == nil {
			return
		}
		p.onErr(evt.ExceptionDetails.Text, evt.ExceptionDetails.URL)
	case "Log.entryAdded":
		var evt struct {
			Entry struct {
				Level  string `json:"level"`
				Text   string `json:"text"`
				Source string `json:"source"`
				URL    string `json:"url"`
			} `json:"entry"`
		}
		if err := json.Unmarshal(params, &evt); err != nil {
			return
		}
		source := evt.Entry.Source
		if source == "" {
			source = evt.Entry.URL
		}
		if evt.Entry.Level == "error" {
			if p.onErr != nil {
				p.onErr(evt.Entry.Text, source)
			}
		} else if p.onLog != nil {
			p.onLog(evt.Entry.Level, evt.Entry.Text, source)
		}
	case "Page.frameNavigated":
		var evt struct {
			Frame struct {
				ParentID string `json:"parentId"`
				LoaderID string `json:"loaderId"`
			} `json:"frame"`
		}
		if err := json.Unmarshal(params, &evt); err != nil || evt.Frame.ParentID != "" {
			return
		}
		p.mu.Lock()
		p.navSeq++
		if evt.Frame.LoaderID != "" {
			if p.loaderCommitted == nil {
				p.loaderCommitted = map[string]bool{}
			}
			p.loaderCommitted[evt.Frame.LoaderID] = true
		}
		p.mu.Unlock()
	case "Page.navigatedWithinDocument":
		p.mu.Lock()
		p.navSeq++
		p.mu.Unlock()
	case "Page.lifecycleEvent":
		var evt struct {
			Name     string `json:"name"`
			LoaderID string `json:"loaderId"`
		}
		if err := json.Unmarshal(params, &evt); err != nil {
			return
		}
		if evt.Name == "networkIdle" && evt.LoaderID != "" {
			p.mu.Lock()
			if p.networkIdle == nil {
				p.networkIdle = map[string]bool{}
			}
			p.networkIdle[evt.LoaderID] = true
			p.mu.Unlock()
		}
	case "Network.loadingFailed":
		var evt struct {
			Type          string `json:"type"`
			ErrorText     string `json:"errorText"`
			BlockedReason string `json:"blockedReason"`
		}
		if err := json.Unmarshal(params, &evt); err != nil || evt.Type != "Document" {
			return
		}
		reason := safeNetReason(evt.ErrorText)
		if reason == "" {
			reason = safeNetReason(evt.BlockedReason)
		}
		if reason != "" {
			p.mu.Lock()
			p.lastNetError = reason
			p.mu.Unlock()
		}
	case "Page.javascriptDialogOpening":
		var evt struct {
			Message string `json:"message"`
			Type    string `json:"type"`
		}
		if err := json.Unmarshal(params, &evt); err != nil {
			return
		}
		p.mu.Lock()
		p.dialogCount++
		p.pending = &PendingDialog{
			ID:      fmt.Sprintf("%d", p.dialogCount),
			Type:    evt.Type,
			Message: evt.Message,
		}
		p.mu.Unlock()
	case "Page.javascriptDialogClosed":
		p.mu.Lock()
		p.pending = nil
		p.mu.Unlock()
	}
}

// PendingDialog reports the dialog currently blocking the page, if any.
// Dialog events arrive on the read loop; access is synchronized.
func (p *cdpPage) PendingDialog() (PendingDialog, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.pending == nil {
		return PendingDialog{}, false
	}
	return *p.pending, true
}

// RespondDialog accepts or dismisses the blocking dialog. The pending slot
// clears on success; a queued follow-up dialog re-sets it via its own
// opening event.
func (p *cdpPage) RespondDialog(ctx context.Context, accept bool, promptText string) error {
	p.mu.Lock()
	if p.pending == nil {
		p.mu.Unlock()
		return errNoDialog
	}
	p.mu.Unlock()
	params := map[string]interface{}{"accept": accept}
	if promptText != "" {
		params["promptText"] = promptText
	}
	if _, err := p.conn.Call(ctx, "Page.handleJavaScriptDialog", params); err != nil {
		return err
	}
	p.mu.Lock()
	p.pending = nil
	p.mu.Unlock()
	return nil
}

// evaluateRaw runs expression and returns the raw CDP value payload.
func (p *cdpPage) evaluateRaw(ctx context.Context, expression string, await bool) (json.RawMessage, error) {
	return p.conn.Call(ctx, "Runtime.evaluate", map[string]interface{}{
		"expression":    expression,
		"returnByValue": true,
		"awaitPromise":  await,
	})
}

// Evaluate runs JS and serializes the result: JSON strings parse through,
// other values marshal to JSON, strings pass through.
func (p *cdpPage) Evaluate(ctx context.Context, expression string) (string, error) {
	raw, err := p.evaluateRaw(ctx, expression, true)
	if err != nil {
		return "", rewriteEvalError(err)
	}
	var envelope struct {
		Result struct {
			Type  string          `json:"type"`
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return "", fmt.Errorf("decode browser result: %w", err)
	}
	if envelope.ExceptionDetails != nil {
		return "", rewriteEvalError(fmt.Errorf("%s: %w", envelope.ExceptionDetails.Text, errEvalText))
	}
	if len(envelope.Result.Value) == 0 {
		return "", nil
	}
	var s string
	if err := json.Unmarshal(envelope.Result.Value, &s); err == nil {
		var inner interface{}
		if err := json.Unmarshal([]byte(s), &inner); err == nil {
			compact, _ := json.Marshal(inner)
			if compact != nil {
				return string(compact), nil
			}
		}
		return s, nil
	}
	return string(envelope.Result.Value), nil
}

// PartialPageError reports a page that never reached readiness within the
// navigation timeout. It carries whatever the page shows so callers can
// degrade to a partial snapshot instead of failing.
type PartialPageError struct {
	URL   string
	Title string
}

// Error keeps the familiar readiness message.
func (e *PartialPageError) Error() string { return "browser page did not finish loading" }

// errPageNotReady is defined in errors.go; Navigate and GoBack translate it
// into a *PartialPageError carrying page state.

// interactiveGrace is how long waitReady insists on "complete" before also
// accepting "interactive" (usable DOM; deferred scripts may still run).
// Heavy bot-managed pages can sit in interactive indefinitely.
const interactiveGrace = 15 * time.Second

// captureTimeout bounds best-effort state capture after a readiness timeout.
const captureTimeout = 10 * time.Second

// Navigate opens url, waits for the new document to commit, then waits for
// readiness/settle before reading page state. Waiting only on readyState can
// read the old document before navigation commits.
func (p *cdpPage) Navigate(ctx context.Context, url string) (string, string, error) {
	p.mu.Lock()
	p.lastNetError = ""
	p.loaderCommitted = map[string]bool{}
	p.networkIdle = map[string]bool{}
	p.mu.Unlock()
	raw, err := p.conn.Call(ctx, "Page.navigate", map[string]interface{}{"url": url})
	if err != nil {
		return "", "", err
	}
	var result struct {
		LoaderID  string `json:"loaderId"`
		ErrorText string `json:"errorText"`
	}
	_ = json.Unmarshal(raw, &result)
	if reason := safeNetReason(result.ErrorText); reason != "" {
		return "", "", fmt.Errorf("%s: %w", reason, errNavigationFailed)
	}
	if result.LoaderID != "" {
		if err := p.waitCommit(ctx, result.LoaderID); err != nil {
			return "", "", err
		}
	}
	return p.finishNavigation(ctx, result.LoaderID)
}

// GoBack moves history back one entry and waits for a navigation event
// before reading the new document.
func (p *cdpPage) GoBack(ctx context.Context) (string, string, error) {
	p.mu.Lock()
	before := p.navSeq
	p.mu.Unlock()
	if _, err := p.Evaluate(ctx, "history.back()"); err != nil {
		return "", "", err
	}
	if err := p.waitNavEvent(ctx, before); err != nil {
		return "", "", err
	}
	return p.finishNavigation(ctx, "")
}

func (p *cdpPage) waitCommit(ctx context.Context, loaderID string) error {
	for {
		p.mu.Lock()
		done := p.loaderCommitted[loaderID]
		p.mu.Unlock()
		if done {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("navigation did not commit: %w", err)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("navigation did not commit: %w", ctx.Err())
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func (p *cdpPage) waitNavEvent(ctx context.Context, since int) error {
	for {
		p.mu.Lock()
		done := p.navSeq > since
		p.mu.Unlock()
		if done {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("browser back did not commit: %w", err)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("browser back did not commit: %w", ctx.Err())
		case <-time.After(25 * time.Millisecond):
		}
	}
}

// finishNavigation waits for readiness, then degrades to a partial result
// carrying current page state instead of failing when the timeout expires.
// User cancellation still returns an error with no capture.
func (p *cdpPage) finishNavigation(ctx context.Context, loaderID string) (string, string, error) {
	if err := p.waitReady(ctx); err == nil {
		p.waitSettle(ctx, loaderID)
		finalURL, _ := p.Evaluate(ctx, "location.href")
		title, _ := p.Evaluate(ctx, "document.title")
		finalURL, title = trimQuotes(finalURL), trimQuotes(title)
		p.mu.Lock()
		netErr := p.lastNetError
		p.mu.Unlock()
		if netErr != "" && (strings.HasPrefix(finalURL, "chrome-error://") || strings.HasPrefix(finalURL, "about:blank")) {
			return finalURL, title, fmt.Errorf("%s: %w", netErr, errNavigationFailed)
		}
		return finalURL, title, nil
	} else if !errors.Is(err, errPageNotReady) {
		return "", "", err
	}
	if ctx.Err() == context.Canceled {
		return "", "", ctx.Err()
	}
	capCtx, cancel := context.WithTimeout(context.Background(), captureTimeout)
	defer cancel()
	finalURL, _ := p.Evaluate(capCtx, "location.href")
	title, _ := p.Evaluate(capCtx, "document.title")
	finalURL, title = trimQuotes(finalURL), trimQuotes(title)
	return finalURL, title, &PartialPageError{URL: finalURL, Title: title}
}

// Blank parks the page where snapshots cannot read internal content.
func (p *cdpPage) Blank(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err := p.conn.Call(ctx, "Page.navigate", map[string]interface{}{"url": "about:blank"})
	return err
}

// Screenshot captures a PNG of the current viewport.
func (p *cdpPage) Screenshot(ctx context.Context) ([]byte, error) {
	raw, err := p.conn.Call(ctx, "Page.captureScreenshot", map[string]interface{}{"format": "png"})
	if err != nil {
		return nil, err
	}
	var result struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(raw, &result); err != nil || result.Data == "" {
		return nil, fmt.Errorf("decode browser screenshot: %w", err)
	}
	data, err := base64.StdEncoding.DecodeString(result.Data)
	if err != nil || len(data) == 0 {
		return nil, fmt.Errorf("decode browser screenshot: %w", err)
	}
	return data, nil
}

// Close terminates the debugger connection (the Chromium process is owned by
// the launcher, not the page).
func (p *cdpPage) Close() error {
	p.closed = true
	if p.conn == nil {
		return nil
	}
	return p.conn.Close()
}

// waitSettle gives client-side rendering and challenge interstitials a
// bounded chance to finish. It returns early on CDP networkIdle and otherwise
// waits at most 500ms.
func (p *cdpPage) waitSettle(ctx context.Context, loaderID string) {
	deadline := time.NewTimer(500 * time.Millisecond)
	defer deadline.Stop()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		if loaderID == "" {
			select {
			case <-ctx.Done():
				return
			case <-time.After(100 * time.Millisecond):
				return
			}
		}
		p.mu.Lock()
		settled := p.networkIdle[loaderID]
		p.mu.Unlock()
		if settled {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-deadline.C:
			return
		case <-tick.C:
		}
	}
}

var netReasonRE = regexp.MustCompile(`ERR_[A-Z0-9_]+`)

// safeNetReason extracts only a bounded Chromium network error token. Raw
// CDP strings can carry page data, so unrecognized text is discarded.
func safeNetReason(raw string) string {
	match := netReasonRE.FindString(raw)
	if match == "" || !utf8.ValidString(match) {
		return ""
	}
	return "net::" + match
}

// waitReady polls document.readyState until the caller's context expires, so
// the wait is bound by the navigation timeout (60s, 120s on first open).
// It succeeds on "complete" and, after interactiveGrace, on "interactive".
// Expiry yields errPageNotReady; genuine evaluation failures pass through.
func (p *cdpPage) waitReady(ctx context.Context) error {
	start := time.Now()
	for {
		if err := ctx.Err(); err != nil {
			return errPageNotReady
		}
		state, err := p.Evaluate(ctx, "document.readyState")
		if err != nil {
			if ctx.Err() != nil {
				return errPageNotReady
			}
			return err
		}
		switch trimQuotes(state) {
		case "complete":
			return nil
		case "interactive":
			if time.Since(start) >= interactiveGrace {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return errPageNotReady
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func trimQuotes(s string) string {
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		var out string
		if err := json.Unmarshal([]byte(s), &out); err == nil {
			return out
		}
		return s[1 : len(s)-1]
	}
	return s
}

func rewriteEvalError(err error) error {
	msg := err.Error()
	switch {
	case containsFold(msg, "unsupported") || containsFold(msg, "not supported"):
		return fmt.Errorf("browser evaluation failed: %w (check the expression uses page DOM, not host features)", err)
	case containsFold(msg, "live") || containsFold(msg, "node") || containsFold(msg, "could not serialize"):
		return fmt.Errorf("browser evaluation failed: %w (return JSON-serializable values, not live DOM nodes)", err)
	default:
		return fmt.Errorf("browser evaluation failed: %w", err)
	}
}

func containsFold(haystack, needle string) bool {
	if len(haystack) < len(needle) {
		return false
	}
	for i := 0; i+len(needle) <= len(haystack); i++ {
		match := true
		for j := 0; j < len(needle); j++ {
			a, b := haystack[i+j], needle[j]
			if a >= 'A' && a <= 'Z' {
				a += 'a' - 'A'
			}
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			if a != b {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

var _ = os.Getenv
var _ = exec.Command

// PressKey dispatches a real CDP keyboard event pair. It is used for keys
// that depend on browser default actions (form submit, focus traversal).
func (p *cdpPage) PressKey(ctx context.Context, key string) error {
	codes := map[string]struct {
		key  string
		code string
		vk   int
		text string
	}{
		"Enter": {"Enter", "Enter", 13, "\r"}, "Tab": {"Tab", "Tab", 9, ""},
		"Escape": {"Escape", "Escape", 27, ""}, "Backspace": {"Backspace", "Backspace", 8, ""},
		"Delete": {"Delete", "Delete", 46, ""}, "Home": {"Home", "Home", 36, ""},
		"End": {"End", "End", 35, ""}, "PageUp": {"PageUp", "PageUp", 33, ""},
		"PageDown": {"PageDown", "PageDown", 34, ""},
		"ArrowUp":  {"ArrowUp", "ArrowUp", 38, ""}, "ArrowDown": {"ArrowDown", "ArrowDown", 40, ""},
		"ArrowLeft": {"ArrowLeft", "ArrowLeft", 37, ""}, "ArrowRight": {"ArrowRight", "ArrowRight", 39, ""},
		" ": {" ", "Space", 32, " "}, "Space": {" ", "Space", 32, " "},
	}
	spec, ok := codes[key]
	if !ok {
		if len([]rune(key)) != 1 {
			return errBadKey
		}
		r := []rune(key)[0]
		spec = struct {
			key  string
			code string
			vk   int
			text string
		}{string(r), "", int(r), string(r)}
	}
	down := map[string]interface{}{"type": "rawKeyDown", "key": spec.key, "windowsVirtualKeyCode": spec.vk}
	if spec.code != "" {
		down["code"] = spec.code
	}
	if _, err := p.conn.Call(ctx, "Input.dispatchKeyEvent", down); err != nil {
		return err
	}
	if spec.text != "" {
		if _, err := p.conn.Call(ctx, "Input.dispatchKeyEvent", map[string]interface{}{"type": "char", "key": spec.key, "text": spec.text}); err != nil {
			return err
		}
	}
	_, err := p.conn.Call(ctx, "Input.dispatchKeyEvent", map[string]interface{}{"type": "keyUp", "key": spec.key, "windowsVirtualKeyCode": spec.vk})
	return err
}
