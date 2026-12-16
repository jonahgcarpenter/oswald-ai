package browser

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/identity"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/requestctx"
	providerbrowser "github.com/jonahgcarpenter/oswald-ai/internal/providers/browser"
	"github.com/jonahgcarpenter/oswald-ai/internal/tools/governance"
	"github.com/jonahgcarpenter/oswald-ai/internal/transport/media/imagecache"
	"github.com/jonahgcarpenter/oswald-ai/internal/vault"
)

type fakeBackend struct {
	navigate  providerbrowser.NavigateData
	snapshot  providerbrowser.SnapshotData
	console   providerbrowser.ConsoleData
	eval      providerbrowser.EvalData
	images    providerbrowser.ImagesData
	shot      providerbrowser.ScreenshotData
	vaultEval func(expr string) (string, error)
	session   providerbrowser.SessionData
	err       error
}

func (f *fakeBackend) Navigate(_ context.Context, _, _ string) (providerbrowser.NavigateData, error) {
	return f.navigate, f.err
}
func (f *fakeBackend) Snapshot(_ context.Context, _ string, _ bool) (providerbrowser.SnapshotData, error) {
	return f.snapshot, f.err
}
func (f *fakeBackend) Click(_ context.Context, _, _ string) (providerbrowser.SnapshotData, error) {
	return f.snapshot, f.err
}
func (f *fakeBackend) Fill(_ context.Context, _, _, _ string) (providerbrowser.SnapshotData, error) {
	return f.snapshot, f.err
}
func (f *fakeBackend) Scroll(_ context.Context, _, _ string) (providerbrowser.SnapshotData, error) {
	return f.snapshot, f.err
}
func (f *fakeBackend) Back(_ context.Context, _ string) (providerbrowser.NavigateData, error) {
	return f.navigate, f.err
}
func (f *fakeBackend) Press(_ context.Context, _, _ string) (providerbrowser.SnapshotData, error) {
	return f.snapshot, f.err
}
func (f *fakeBackend) Console(_ context.Context, _ string, _ bool) (providerbrowser.ConsoleData, error) {
	return f.console, f.err
}
func (f *fakeBackend) Eval(_ context.Context, _, _ string) (providerbrowser.EvalData, error) {
	return f.eval, f.err
}
func (f *fakeBackend) Images(_ context.Context, _ string) (providerbrowser.ImagesData, error) {
	return f.images, f.err
}
func (f *fakeBackend) Screenshot(_ context.Context, _ string, _ bool) (providerbrowser.ScreenshotData, error) {
	return f.shot, f.err
}
func (f *fakeBackend) RespondToDialog(_ context.Context, _, _, _, _ string) (providerbrowser.SnapshotData, error) {
	return f.snapshot, f.err
}
func (f *fakeBackend) SessionStatus(_ string) providerbrowser.SessionData { return f.session }
func (f *fakeBackend) ResetSession(_ context.Context, _ string) (providerbrowser.SessionData, error) {
	if f.err != nil {
		return providerbrowser.SessionData{}, f.err
	}
	out := f.session
	out.Session = "persistent"
	out.Replaced = true
	return out, nil
}
func (f *fakeBackend) VaultEval(_ context.Context, _, expr string) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	if f.vaultEval != nil {
		return f.vaultEval(expr)
	}
	return `"https://example.com"`, nil
}

func testContext() context.Context {
	ctx := context.Background()
	ctx = requestctx.WithPrincipal(ctx, identity.Principal{CanonicalUserID: "alice", Gateway: "discord", ExternalID: "123", Assurance: identity.AssuranceDiscordGateway})
	return ctx
}

func testDeps(t *testing.T, backend providerbrowser.Backend) Deps {
	t.Helper()
	return Deps{Backend: backend, Cache: imagecache.New(t.TempDir()), Vault: vault.NewStore(t.TempDir()), Log: config.NewLogger(config.LevelError)}
}

func TestNavigateHandlerEnvelope(t *testing.T) {
	backend := &fakeBackend{navigate: providerbrowser.NavigateData{URL: "https://example.com", Title: "Example", Snapshot: "[@e1] link", ElementCount: 1}}
	handlers := NewHandlers(testDeps(t, backend))
	result, err := handlers[NavigateName](testContext(), map[string]interface{}{"url": "https://example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Content, "<untrusted_tool_result") || !strings.Contains(result.Content, "@e1") {
		t.Fatalf("content = %q", result.Content)
	}
	if _, err := handlers[NavigateName](testContext(), map[string]interface{}{}); err == nil {
		t.Fatal("missing url succeeded")
	}
	if _, err := handlers[NavigateName](testContext(), map[string]interface{}{"url": "https://example.com", "extra": 1}); err == nil {
		t.Fatal("unknown arg succeeded")
	}
	if _, err := handlers[NavigateName](context.Background(), map[string]interface{}{"url": "https://example.com"}); err == nil {
		t.Fatal("unauthenticated succeeded")
	}
}

func TestSnapshotClickScrollPressBackConsoleImages(t *testing.T) {
	snap := providerbrowser.SnapshotData{Snapshot: "[@e1] link", ElementCount: 1}
	backend := &fakeBackend{
		navigate: providerbrowser.NavigateData{URL: "https://example.com", Snapshot: "[@e1] link", ElementCount: 1},
		snapshot: snap,
		console:  providerbrowser.ConsoleData{Messages: []providerbrowser.ConsoleMessage{}, Errors: []providerbrowser.JSError{}},
		eval:     providerbrowser.EvalData{Result: "1"},
		images:   providerbrowser.ImagesData{Images: []providerbrowser.ImageInfo{}, Count: 0},
	}
	handlers := NewHandlers(testDeps(t, backend))
	ctx := testContext()
	cases := []struct {
		tool string
		args map[string]interface{}
	}{
		{SnapshotName, map[string]interface{}{}},
		{SnapshotName, map[string]interface{}{"full": true}},
		{SnapshotName, map[string]interface{}{"images": true, "include_console": true}},
		{ActName, map[string]interface{}{"action": "click", "ref": "@e1"}},
		{ActName, map[string]interface{}{"action": "type", "ref": "@e1", "text": "hello"}},
		{ActName, map[string]interface{}{"action": "scroll", "direction": "down"}},
		{ActName, map[string]interface{}{"action": "back"}},
		{ActName, map[string]interface{}{"action": "press", "key": "Enter"}},
		{ConsoleName, map[string]interface{}{}},
		{ConsoleName, map[string]interface{}{"expression": "document.title"}},
	}
	for _, tc := range cases {
		result, err := handlers[tc.tool](ctx, tc.args)
		if err != nil {
			t.Fatalf("%s: %v", tc.tool, err)
		}
		if !strings.Contains(result.Content, "<untrusted_tool_result") {
			t.Fatalf("%s content missing wrapper: %q", tc.tool, result.Content)
		}
	}
	if _, err := handlers[ActName](ctx, map[string]interface{}{"action": "scroll", "direction": "sideways"}); err == nil {
		t.Fatal("bad direction succeeded")
	}
	if _, err := handlers[ActName](ctx, map[string]interface{}{"action": "click", "ref": "@e1", "text": "bad"}); err == nil {
		t.Fatal("click with type-only field succeeded")
	}
	if _, err := handlers[ActName](ctx, map[string]interface{}{"action": "bogus"}); err == nil {
		t.Fatal("bad action succeeded")
	}
	if _, err := handlers[ConsoleName](ctx, map[string]interface{}{"expression": ""}); err == nil {
		t.Fatal("empty expression succeeded")
	}
}

func TestVisionHandlerAttachesImage(t *testing.T) {
	backend := &fakeBackend{shot: providerbrowser.ScreenshotData{PNG: testPNG()}}
	handlers := NewHandlers(testDeps(t, backend))
	result, err := handlers[VisionName](testContext(), map[string]interface{}{"question": "what do you see?"})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Images) != 1 || !strings.Contains(result.Content, "screenshot_path:") {
		t.Fatalf("vision result = %+v", result.Content)
	}
	if _, err := handlers[VisionName](testContext(), map[string]interface{}{}); err == nil {
		t.Fatal("missing question succeeded")
	}
}

func testPNG() []byte {
	img := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 200, G: 100, B: 50, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

func TestResultsAreFlatWithSuccessFirst(t *testing.T) {
	backend := &fakeBackend{
		navigate: providerbrowser.NavigateData{URL: "https://example.com", Title: "Example", Snapshot: "[@e1] link", ElementCount: 1},
		eval:     providerbrowser.EvalData{Result: "1"},
	}
	handlers := NewHandlers(testDeps(t, backend))
	navigate, err := handlers[NavigateName](testContext(), map[string]interface{}{"url": "https://example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(navigate.Content, `"success": true,`) {
		t.Fatalf("navigate missing leading success: %q", navigate.Content)
	}
	for _, key := range []string{`"url":`, `"title":`, `"snapshot":`, `"element_count":`} {
		if !strings.Contains(navigate.Content, key) {
			t.Fatalf("navigate missing top-level %s: %q", key, navigate.Content)
		}
	}
	if strings.Contains(navigate.Content, `"data":`) {
		t.Fatalf("nested data wrapper survived: %q", navigate.Content)
	}
	eval, err := handlers[ConsoleName](testContext(), map[string]interface{}{"expression": "document.title"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(eval.Content, `"success": true,`) || !strings.Contains(eval.Content, `"result":`) {
		t.Fatalf("eval result not flat: %q", eval.Content)
	}
	if strings.Contains(eval.Content, `"data":`) {
		t.Fatalf("nested data wrapper survived eval: %q", eval.Content)
	}
}

func TestNavigateBotDetectionWarning(t *testing.T) {
	backend := &fakeBackend{navigate: providerbrowser.NavigateData{URL: "https://example.com", Title: "Just a moment - captcha", Snapshot: "[@e1] link", ElementCount: 1, BotWarning: true}}
	handlers := NewHandlers(testDeps(t, backend))
	result, err := handlers[NavigateName](testContext(), map[string]interface{}{"url": "https://example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Content, `"bot_detection_warning"`) {
		t.Fatalf("bot warning missing: %q", result.Content)
	}
	if strings.Contains(result.Content, `"bot_warning"`) {
		t.Fatalf("legacy bot_warning key present: %q", result.Content)
	}
	plain := &fakeBackend{navigate: providerbrowser.NavigateData{URL: "https://example.com", Title: "Example", Snapshot: "[@e1] link", ElementCount: 1}}
	handlers = NewHandlers(testDeps(t, plain))
	result, err = handlers[NavigateName](testContext(), map[string]interface{}{"url": "https://example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(result.Content, "bot_detection_warning") {
		t.Fatalf("unexpected bot warning: %q", result.Content)
	}
}

func TestDialogHandlerResolvesAndRefreshes(t *testing.T) {
	snap := providerbrowser.SnapshotData{Snapshot: "[@e1] link", ElementCount: 1}
	backend := &fakeBackend{snapshot: snap}
	handlers := NewHandlers(testDeps(t, backend))
	result, err := handlers[ActName](testContext(), map[string]interface{}{"action": "dialog", "dialog_action": "accept"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Content, "<untrusted_tool_result") {
		t.Fatalf("dialog content missing wrapper: %q", result.Content)
	}
	if _, err := handlers[ActName](testContext(), map[string]interface{}{"action": "dialog", "dialog_action": "maybe"}); err == nil {
		t.Fatal("bad dialog action succeeded")
	}
	if _, err := handlers[ActName](testContext(), map[string]interface{}{"action": "dialog"}); err == nil {
		t.Fatal("missing dialog action succeeded")
	}
	pending := &fakeBackend{snapshot: providerbrowser.SnapshotData{
		Snapshot: "[@e1] link", ElementCount: 1,
		PendingDialogs: []providerbrowser.PendingDialog{{ID: "1", Type: "alert", Message: "Are you sure?"}},
	}}
	handlers = NewHandlers(testDeps(t, pending))
	result, err = handlers[ActName](testContext(), map[string]interface{}{"action": "dialog", "dialog_action": "dismiss"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Content, `"pending_dialogs"`) || !strings.Contains(result.Content, "Are you sure?") {
		t.Fatalf("pending dialogs missing from result: %q", result.Content)
	}
}

func TestPartialNavigateMarksDegraded(t *testing.T) {
	backend := &fakeBackend{navigate: providerbrowser.NavigateData{URL: "https://example.com/slow", Title: "Slow", Snapshot: "[@e1] link", ElementCount: 1, Partial: true}}
	handlers := NewHandlers(testDeps(t, backend))
	result, err := handlers[NavigateName](testContext(), map[string]interface{}{"url": "https://example.com/slow"})
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsDegraded || result.ReasonCode != "partial_load" {
		t.Fatalf("partial result = %+v", result)
	}
	if !strings.Contains(result.Content, `"partial": true`) {
		t.Fatalf("partial flag missing: %q", result.Content)
	}
}

func TestSessionHandlerStatusAndNew(t *testing.T) {
	backend := &fakeBackend{session: providerbrowser.SessionData{Session: "persistent", ProfilePresent: true, Running: true, SizeBytes: 42}}
	handlers := NewHandlers(testDeps(t, backend))
	result, err := handlers[SessionName](testContext(), map[string]interface{}{"action": "status"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Content, `"browser_session": "persistent"`) || !strings.Contains(result.Content, `"size_bytes": 42`) || strings.Contains(result.Content, "/home/") {
		t.Fatalf("status result = %q", result.Content)
	}
	result, err = handlers[SessionName](testContext(), map[string]interface{}{"action": "new"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Content, `"replaced_previous": true`) {
		t.Fatalf("new result = %q", result.Content)
	}
	if _, err := handlers[SessionName](testContext(), map[string]interface{}{"action": "delete"}); err == nil {
		t.Fatal("unsupported session action succeeded")
	}
}

func TestNavigateChallengeIsUnproductiveAndExcerptPresent(t *testing.T) {
	backend := &fakeBackend{navigate: providerbrowser.NavigateData{
		URL: "https://example.com", Title: "Just a moment...", Snapshot: "Page: https://example.com\n(no interactive elements)\n",
		ElementCount: 0, TextExcerpt: "Checking your browser", PageStatus: "bot_challenge", ChallengeReason: "cloudflare_interstitial", BotWarning: true,
	}}
	handlers := NewHandlers(testDeps(t, backend))
	result, err := handlers[NavigateName](testContext(), map[string]interface{}{"url": "https://example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != governance.OutcomeUnproductive || result.ReasonCode != "bot_challenge" {
		t.Fatalf("result = %+v", result)
	}
	for _, want := range []string{`"page_status": "bot_challenge"`, `"challenge_reason": "cloudflare_interstitial"`, `"text_excerpt"`, `"bot_detection_warning"`} {
		if !strings.Contains(result.Content, want) {
			t.Fatalf("missing %s in %q", want, result.Content)
		}
	}
}

func TestNavigateLargeSnapshotStaysWithinEnvelope(t *testing.T) {
	big := strings.Repeat("snapshot line@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@\n", 400)
	backend := &fakeBackend{navigate: providerbrowser.NavigateData{
		URL: "https://example.com", Title: "Large", Snapshot: big, ElementCount: 10,
		TextExcerpt: strings.Repeat("excerpt ", 300),
	}}
	handlers := NewHandlers(testDeps(t, backend))
	result, err := handlers[NavigateName](testContext(), map[string]interface{}{"url": "https://example.com"})
	if err != nil {
		t.Fatalf("large navigate failed: %v", err)
	}
	if len(result.Content) > 17_500 || !strings.Contains(result.Content, `"truncated": true`) {
		t.Fatalf("envelope len=%d truncated=%v", len(result.Content), strings.Contains(result.Content, `"truncated": true`))
	}
}
