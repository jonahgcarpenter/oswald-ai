package agent

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/identity"
	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm"
	"github.com/jonahgcarpenter/oswald-ai/internal/session/memory"
	"github.com/jonahgcarpenter/oswald-ai/internal/tools/registry"
	"github.com/jonahgcarpenter/oswald-ai/internal/transport/media"
	"github.com/jonahgcarpenter/oswald-ai/internal/transport/media/docache"
)

func TestStripAttachmentTokens(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input string
		want  string
	}{
		{"none", "Just a reply.", "Just a reply."},
		{"inline", "Here you go ATTACHMENT:/cache/img_1.webp thanks", "Here you go thanks"},
		{"space after colon", "Here you go ATTACHMENT: /cache/img_1.webp thanks", "Here you go thanks"},
		{"multiple spaces after colon", "Here you go ATTACHMENT:   /cache/img_1.webp thanks", "Here you go thanks"},
		{"plural spelling", "Here you go ATTACHMENTS:/cache/img_1.webp thanks", "Here you go thanks"},
		{"plural with space", "Here you go ATTACHMENTS: /cache/img_1.webp thanks", "Here you go thanks"},
		{"newline after colon", "Here you go ATTACHMENT:\n/cache/img_1.webp thanks", "Here you go thanks"},
		{"trailing period kept as text", "See ATTACHMENT:/cache/img_1.webp.", "See"},
		{"only token", "ATTACHMENT:/cache/img_1.webp", ""},
		{"only token with space", "ATTACHMENT: /cache/img_1.webp", ""},
		{"relative untouched", "Run ATTACHMENT:rebuild now", "Run ATTACHMENT:rebuild now"},
		{"bare keyword untouched", "ATTACHMENT: sent", "ATTACHMENT: sent"},
		{"plural bare keyword untouched", "ATTACHMENTS: sent", "ATTACHMENTS: sent"},
		{"old media untouched", "Here you go MEDIA:/cache/img_1.webp thanks", "Here you go MEDIA:/cache/img_1.webp thanks"},
		{"old file untouched", "Here you go FILE:/tmp/report.pdf thanks", "Here you go FILE:/tmp/report.pdf thanks"},
	} {
		if got := collapseStrippedWhitespace(attachmentTokenPattern.ReplaceAllString(tc.input, "")); got != tc.want {
			t.Errorf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
}

func attachmentTestImage(t *testing.T, a *Agent, user string) (string, []byte) {
	t.Helper()
	input := testInputImage(t, 3, 2)
	data, err := base64.StdEncoding.DecodeString(input.Data)
	if err != nil {
		t.Fatal(err)
	}
	path, err := a.imageCache.Save(context.Background(), user, data, input.MimeType)
	if err != nil {
		t.Fatal(err)
	}
	return path, data
}

func TestAttachmentTokenAttachesOwnedImage(t *testing.T) {
	chat := &fakeChatter{}
	reg := registry.New(config.NewLogger(config.LevelError))
	a, fixture := newTestAgent(t, chat, nil, reg)
	path, data := attachmentTestImage(t, a, "user-1")
	chat.responses = []*llm.ChatResponse{{Message: llm.ChatMessage{Role: "assistant", Content: "Here it is ATTACHMENT:" + path + " let me know"}}}
	response, err := processAgent(a, "req-1", "discord", "discord:dm:123", "user-1", "User", "Send it back", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Attachments) != 1 || string(response.Attachments[0].Data) != string(data) {
		t.Fatalf("attachments=%d", len(response.Attachments))
	}
	if strings.Contains(response.Response, "ATTACHMENT:") {
		t.Fatalf("token leaked into response: %q", response.Response)
	}
	if response.SourceTurnID == 0 {
		t.Fatal("attachment turn was not persisted")
	}
	transcript, _, _, err := fixture.stores["user-1"].SessionTranscript(context.Background(), "user-1", sessionKeyToID(t, fixture.stores["user-1"], "user-1", "discord:dm:123"), 20, 10)
	if err != nil {
		t.Fatal(err)
	}
	wantPersisted := "Here it is ATTACHMENT:" + path + " let me know"
	foundPersisted := false
	for _, message := range transcript {
		if message.Role == "assistant" {
			foundPersisted = true
			if message.Content != wantPersisted {
				t.Fatalf("resolved attachment transcript = %q, want %q", message.Content, wantPersisted)
			}
		}
	}
	if !foundPersisted {
		t.Fatal("resolved attachment assistant message was not persisted")
	}
}

func TestPersistedAttachmentTokenReplaysInContextWithoutRedelivery(t *testing.T) {
	chat := &fakeChatter{}
	a, _ := newTestAgent(t, chat, nil, nil)
	path, _ := attachmentTestImage(t, a, "user-1")
	raw := "Here it is ATTACHMENT:" + path
	chat.responses = []*llm.ChatResponse{{Message: llm.ChatMessage{Role: "assistant", Content: raw}}}
	if _, err := processAgent(a, "first", "discord", "discord:dm:123", "user-1", "User", "Send it", nil, nil); err != nil {
		t.Fatal(err)
	}
	chat.responses = []*llm.ChatResponse{{Message: llm.ChatMessage{Role: "assistant", Content: "plain follow-up"}}}
	response, err := processAgent(a, "second", "discord", "discord:dm:123", "user-1", "User", "Follow up", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Attachments) != 0 || strings.Contains(response.Response, "ATTACHMENT:") {
		t.Fatalf("replayed history re-delivered attachment: %+v", response)
	}
	foundReplayed := false
	for _, message := range chat.requests[len(chat.requests)-1].Messages {
		if message.Role == "assistant" && message.Content == raw {
			foundReplayed = true
			break
		}
	}
	if !foundReplayed {
		t.Fatal("persisted attachment token was not replayed to the model")
	}
}

func TestAttachmentTokenRejectsForeignAndProtectedPaths(t *testing.T) {
	chat := &fakeChatter{}
	reg := registry.New(config.NewLogger(config.LevelError))
	a, fixture := newTestAgent(t, chat, nil, reg)
	owned, _ := attachmentTestImage(t, a, "user-1")
	chat.responses = []*llm.ChatResponse{{Message: llm.ChatMessage{Role: "assistant", Content: "Yours ATTACHMENT:" + owned + " mine"}}}
	response, err := processAgent(a, "req-1", "discord", "discord:dm:123", "user-2", "User", "Send it", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Attachments) != 0 || strings.Contains(response.Response, "ATTACHMENT:") {
		t.Fatalf("foreign cache image attached: %+v", response)
	}

	chat.responses = []*llm.ChatResponse{{Message: llm.ChatMessage{Role: "assistant", Content: "Secrets ATTACHMENT:/proc/self/environ here"}}}
	response, err = processAgent(a, "req-2", "discord", "discord:dm:123", "user-1", "User", "Leak", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Attachments) != 0 || strings.Contains(response.Response, "ATTACHMENT:") {
		t.Fatalf("protected path attached: %+v", response)
	}
	transcript, _, _, err := fixture.stores["user-1"].SessionTranscript(context.Background(), "user-1", sessionKeyToID(t, fixture.stores["user-1"], "user-1", "discord:dm:123"), 20, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, message := range transcript {
		if strings.Contains(message.Content, "ATTACHMENT:") {
			t.Fatalf("unresolved token persisted into history: %q", message.Content)
		}
	}
}

func TestAttachmentTokenAttachesCWDImage(t *testing.T) {
	chat := &fakeChatter{}
	reg := registry.New(config.NewLogger(config.LevelError))
	a, _ := newTestAgent(t, chat, nil, reg)
	ws := t.TempDir()
	input := testInputImage(t, 3, 2)
	data, err := base64.StdEncoding.DecodeString(input.Data)
	if err != nil {
		t.Fatal(err)
	}
	imgPath := filepath.Join(ws, "attachment_1.jpg")
	if err := os.WriteFile(imgPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	a.SetWorkspace(ws)
	chat.responses = []*llm.ChatResponse{{Message: llm.ChatMessage{Role: "assistant", Content: "Here it is ATTACHMENT:" + imgPath + " enjoy"}}}
	response, err := processAgent(a, "req-1", "discord", "discord:dm:123", "user-1", "User", "Send it", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Attachments) != 1 || string(response.Attachments[0].Data) != string(data) {
		t.Fatalf("attachments=%d", len(response.Attachments))
	}
	if strings.Contains(response.Response, "ATTACHMENT:") {
		t.Fatalf("token leaked into response: %q", response.Response)
	}
}

func TestAttachmentTokenAttachesCWDFile(t *testing.T) {
	chat := &fakeChatter{}
	reg := registry.New(config.NewLogger(config.LevelError))
	a, fixture := newTestAgent(t, chat, nil, reg)
	ws := t.TempDir()
	a.SetWorkspace(ws)
	content := []byte("hello file world")
	filePath := filepath.Join(ws, "report.txt")
	if err := os.WriteFile(filePath, content, 0o600); err != nil {
		t.Fatal(err)
	}
	raw := "Here it is ATTACHMENT:" + filePath + " enjoy"
	chat.responses = []*llm.ChatResponse{{Message: llm.ChatMessage{Role: "assistant", Content: raw}}}
	response, err := processAgent(a, "req-1", "discord", "discord:dm:123", "user-1", "User", "Send it", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Attachments) != 1 || string(response.Attachments[0].Data) != string(content) {
		t.Fatalf("attachments=%d", len(response.Attachments))
	}
	if response.Response != "Here it is enjoy" {
		t.Fatalf("visible response = %q", response.Response)
	}
	transcript, _, _, err := fixture.stores["user-1"].SessionTranscript(context.Background(), "user-1", sessionKeyToID(t, fixture.stores["user-1"], "user-1", "discord:dm:123"), 20, 10)
	if err != nil {
		t.Fatal(err)
	}
	foundPersisted := false
	for _, message := range transcript {
		if message.Role == "assistant" {
			foundPersisted = true
			if message.Content != raw {
				t.Fatalf("resolved file attachment transcript = %q, want %q", message.Content, raw)
			}
		}
	}
	if !foundPersisted {
		t.Fatal("resolved file attachment assistant message was not persisted")
	}
}

func TestAttachmentTokenFallsBackFromMediaToFile(t *testing.T) {
	chat := &fakeChatter{}
	reg := registry.New(config.NewLogger(config.LevelError))
	a, _ := newTestAgent(t, chat, nil, reg)
	ws := t.TempDir()
	a.SetWorkspace(ws)
	mdPath := filepath.Join(ws, "notes.md")
	if err := os.WriteFile(mdPath, []byte("# notes"), 0o600); err != nil {
		t.Fatal(err)
	}
	csvPath := filepath.Join(ws, "data.csv")
	if err := os.WriteFile(csvPath, []byte("a,b\n1,2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{mdPath, csvPath} {
		stripped, attached := a.resolveResponseAttachments(context.Background(), config.NewLogger(config.LevelError), "discord", "user-1", "See ATTACHMENT:"+path, nil)
		if strings.Contains(stripped, "ATTACHMENT:") {
			t.Fatalf("token leaked: %q", stripped)
		}
		if len(attached) != 1 {
			t.Fatalf("%s: expected attachment, got %d", path, len(attached))
		}
	}
}

func TestAttachmentTokenConfinement(t *testing.T) {
	chat := &fakeChatter{}
	reg := registry.New(config.NewLogger(config.LevelError))
	a, _ := newTestAgent(t, chat, nil, reg)
	ws := t.TempDir()
	input := testInputImage(t, 3, 2)
	data, err := base64.StdEncoding.DecodeString(input.Data)
	if err != nil {
		t.Fatal(err)
	}
	good := filepath.Join(ws, "ok.jpg")
	if err := os.WriteFile(good, data, 0o600); err != nil {
		t.Fatal(err)
	}
	// Same-profile system paths with image content now attach via the
	// generic fallback: the old extension gate no longer drops them.
	stateImg := filepath.Join(ws, "state.db")
	if err := os.WriteFile(stateImg, data, 0o600); err != nil {
		t.Fatal(err)
	}
	memImg := filepath.Join(ws, "memories", "pic.jpg")
	if err := os.MkdirAll(filepath.Dir(memImg), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(memImg, data, 0o600); err != nil {
		t.Fatal(err)
	}
	crossDir := filepath.Join(ws, "profiles", "other")
	if err := os.MkdirAll(crossDir, 0o700); err != nil {
		t.Fatal(err)
	}
	crossImg := filepath.Join(crossDir, "pic.jpg")
	if err := os.WriteFile(crossImg, data, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".env", "SOUL.md"} {
		if err := os.WriteFile(filepath.Join(ws, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	managed := filepath.Join(ws, "cache", "media")
	if err := os.MkdirAll(managed, 0o700); err != nil {
		t.Fatal(err)
	}
	managedImg := filepath.Join(managed, "managed.jpg")
	if err := os.WriteFile(managedImg, data, 0o600); err != nil {
		t.Fatal(err)
	}
	scratch := filepath.Join(ws, "cache", "scratch")
	if err := os.MkdirAll(scratch, 0o700); err != nil {
		t.Fatal(err)
	}
	scratchImg := filepath.Join(scratch, "tmp.jpg")
	if err := os.WriteFile(scratchImg, data, 0o600); err != nil {
		t.Fatal(err)
	}
	// Text content with an image extension attaches via the generic
	// fallback instead of failing media validation.
	if err := os.WriteFile(filepath.Join(ws, "note.jpg"), []byte("not an image"), 0o600); err != nil {
		t.Fatal(err)
	}
	notesMD := filepath.Join(ws, "notes.md")
	if err := os.WriteFile(notesMD, []byte("# notes"), 0o600); err != nil {
		t.Fatal(err)
	}
	outsideDir := t.TempDir()
	outside := filepath.Join(outsideDir, "outside.txt")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.SetWorkspace(ws)
	for _, tc := range []struct {
		name   string
		path   string
		attach bool
	}{
		{"control image", good, true},
		{"control text", notesMD, true},
		{"scratch", scratchImg, true},
		{"secret env", filepath.Join(ws, ".env"), false},
		{"soul attaches via fallback", filepath.Join(ws, "SOUL.md"), true},
		{"state db falls back to file", filepath.Join(ws, "state.db"), true},
		{"system memories image", memImg, true},
		{"cross-profile image", crossImg, true},
		{"managed cache bypass", managedImg, false},
		{"non-image content falls back to file", filepath.Join(ws, "note.jpg"), true},
		{"outside same-trust", outside, true},
		{"protected proc", "/proc/self/environ", false},
		{"escape missing", filepath.Join(ws, "..", "outside.jpg"), false},
	} {
		stripped, attached := a.resolveResponseAttachments(context.Background(), config.NewLogger(config.LevelError), "discord", "user-1", "See ATTACHMENT:"+tc.path, nil)
		if strings.Contains(stripped, "ATTACHMENT:") {
			t.Fatalf("%s: token leaked: %q", tc.name, stripped)
		}
		if tc.attach && len(attached) != 1 {
			t.Fatalf("%s: expected attachment, got %d", tc.name, len(attached))
		}
		if !tc.attach && len(attached) != 0 {
			t.Fatalf("%s: expected drop, got %d attachments", tc.name, len(attached))
		}
	}
}

func TestAttachmentTokenDedupesAndStripsForAPI(t *testing.T) {
	chat := &fakeChatter{}
	reg := registry.New(config.NewLogger(config.LevelError))
	a, _ := newTestAgent(t, chat, nil, reg)
	path, _ := attachmentTestImage(t, a, "user-1")
	chat.responses = []*llm.ChatResponse{{Message: llm.ChatMessage{Role: "assistant", Content: "One ATTACHMENT:" + path + " two ATTACHMENT:" + path}}}
	response, err := processAgent(a, "req-1", "discord", "discord:dm:123", "user-1", "User", "Twice", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Attachments) != 1 {
		t.Fatalf("duplicate path attached %d times", len(response.Attachments))
	}

	chat.responses = []*llm.ChatResponse{{Message: llm.ChatMessage{Role: "assistant", Content: "One ATTACHMENT:" + path}}}
	response, err = a.Process(context.Background(), Request{
		RequestID:     "req-2",
		Principal:     identity.Principal{CanonicalUserID: "user-1", Gateway: "openai", ExternalID: identity.LocalOpenAIIdentifier, Assurance: identity.AssuranceLocalLoopback},
		SessionKey:    "session",
		Prompt:        "API",
		Stateless:     true,
		ClientHistory: []llm.ChatMessage{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Attachments) != 0 || strings.Contains(response.Response, "ATTACHMENT:") {
		t.Fatalf("API response kept token or attachments: %+v", response)
	}
}

func TestAttachmentTokenRespectsAttachmentCaps(t *testing.T) {
	chat := &fakeChatter{}
	reg := registry.New(config.NewLogger(config.LevelError))
	a, _ := newTestAgent(t, chat, nil, reg)
	path, _ := attachmentTestImage(t, a, "user-1")
	existing := make([]media.OutputAttachment, 0, media.MaxOutputAttachments)
	for i := 0; i < media.MaxOutputAttachments; i++ {
		existing = append(existing, media.OutputAttachment{Filename: string(rune('a'+i)) + ".bin", MIMEType: "application/octet-stream", Data: []byte{byte(i)}})
	}
	stripped, attached := a.resolveResponseAttachments(context.Background(), config.NewLogger(config.LevelError), "discord", "user-1", "Full ATTACHMENT:"+path, existing)
	if stripped != "Full" || len(attached) != 0 {
		t.Fatalf("over-cap attachment attached: %q %+v", stripped, attached)
	}
}

func TestAttachmentTokenSharesDedupeAndCaps(t *testing.T) {
	chat := &fakeChatter{}
	reg := registry.New(config.NewLogger(config.LevelError))
	a, _ := newTestAgent(t, chat, nil, reg)
	ws := t.TempDir()
	a.SetWorkspace(ws)
	data := []byte("shared content")
	shared := filepath.Join(ws, "shared.txt")
	if err := os.WriteFile(shared, data, 0o600); err != nil {
		t.Fatal(err)
	}
	stripped, attached := a.resolveResponseAttachments(context.Background(), config.NewLogger(config.LevelError), "discord", "user-1", "One ATTACHMENT:"+shared+" two ATTACHMENT:"+shared, nil)
	if stripped != "One two" || len(attached) != 1 {
		t.Fatalf("dedupe failed: %q %+v", stripped, attached)
	}

	existing := make([]media.OutputAttachment, 0, media.MaxOutputAttachments)
	for i := 0; i < media.MaxOutputAttachments; i++ {
		existing = append(existing, media.OutputAttachment{Filename: string(rune('a'+i)) + ".bin", MIMEType: "application/octet-stream", Data: []byte{byte(i)}})
	}
	stripped, attached = a.resolveResponseAttachments(context.Background(), config.NewLogger(config.LevelError), "discord", "user-1", "Full ATTACHMENT:"+shared, existing)
	if stripped != "Full" || len(attached) != 0 {
		t.Fatalf("over-cap file attached: %q %+v", stripped, attached)
	}
}

func TestAttachmentTokenStrippedForAPIFile(t *testing.T) {
	chat := &fakeChatter{}
	reg := registry.New(config.NewLogger(config.LevelError))
	a, _ := newTestAgent(t, chat, nil, reg)
	ws := t.TempDir()
	a.SetWorkspace(ws)
	filePath := filepath.Join(ws, "api.txt")
	if err := os.WriteFile(filePath, []byte("api"), 0o600); err != nil {
		t.Fatal(err)
	}
	stripped, attached := a.resolveResponseAttachments(context.Background(), config.NewLogger(config.LevelError), "openai", "user-1", "See ATTACHMENT:"+filePath, nil)
	if strings.Contains(stripped, "ATTACHMENT:") || len(attached) != 0 {
		t.Fatalf("API response kept token or attachments: %q %+v", stripped, attached)
	}
}

func TestOldPrefixesAreInertText(t *testing.T) {
	chat := &fakeChatter{}
	reg := registry.New(config.NewLogger(config.LevelError))
	a, _ := newTestAgent(t, chat, nil, reg)
	ws := t.TempDir()
	a.SetWorkspace(ws)
	filePath := filepath.Join(ws, "report.txt")
	if err := os.WriteFile(filePath, []byte("report"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, prefix := range []string{"MEDIA:", "FILE:"} {
		stripped, attached := a.resolveResponseAttachments(context.Background(), config.NewLogger(config.LevelError), "discord", "user-1", "See "+prefix+filePath, nil)
		if len(attached) != 0 {
			t.Fatalf("%s attached: %+v", prefix, attached)
		}
		if !strings.Contains(stripped, prefix) {
			t.Fatalf("%s was stripped: %q", prefix, stripped)
		}
	}
}

func sessionKeyToID(t *testing.T, store *memory.ProfileStore, owner, key string) string {
	t.Helper()
	session, err := store.ResolveSessionContext(context.Background(), owner, key, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.ActiveSessionID(context.Background(), owner, key, session.Generation)
	if err != nil || id == "" {
		t.Fatalf("active session id: %v", err)
	}
	return id
}

func TestAttachmentTokenAttachesAnyMediaType(t *testing.T) {
	ws := t.TempDir()
	if err := os.Chmod(ws, 0o700); err != nil {
		t.Fatal(err)
	}
	scratch := filepath.Join(ws, "cache", "scratch")
	if err := os.MkdirAll(scratch, 0o700); err != nil {
		t.Fatal(err)
	}
	videoPath := filepath.Join(scratch, "clip.mp4")
	if err := os.WriteFile(videoPath, []byte("synthetic video bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	audioPath := filepath.Join(scratch, "voice.mp3")
	if err := os.WriteFile(audioPath, append([]byte("ID3"), []byte("synthetic audio")...), 0o600); err != nil {
		t.Fatal(err)
	}
	zipPath := filepath.Join(scratch, "bundle.zip")
	if err := os.WriteFile(zipPath, []byte("PK\x03\x04"), 0o600); err != nil {
		t.Fatal(err)
	}

	cache := docache.NewProfileMediaCache(ws, "alice")
	cachedPath, err := cache.Save(context.Background(), "alice", "cached.mp4", []byte("cached video bytes"))
	if err != nil {
		t.Fatal(err)
	}

	a, _ := newTestAgent(t, &fakeChatter{}, nil, registry.New(config.NewLogger(config.LevelError)))
	a.SetWorkspace(ws)
	a.SetMediaCache(cache)
	for _, tc := range []struct {
		name   string
		path   string
		attach bool
		mime   string
	}{
		{"scratch video", videoPath, true, "video/mp4"},
		{"scratch audio", audioPath, true, "audio/mpeg"},
		{"media cache video", cachedPath, true, ""},
		{"zip falls back to file", zipPath, true, ""},
	} {
		_, attached := a.resolveResponseAttachments(context.Background(), config.NewLogger(config.LevelError), "discord", "alice", "See ATTACHMENT:"+tc.path, nil)
		if tc.attach {
			if len(attached) != 1 {
				t.Fatalf("%s: expected attachment, got %d", tc.name, len(attached))
			}
			if tc.mime != "" && attached[0].MIMEType != tc.mime {
				t.Fatalf("%s: mime = %q, want %q", tc.name, attached[0].MIMEType, tc.mime)
			}
		} else if len(attached) != 0 {
			t.Fatalf("%s: expected drop, got %d attachments", tc.name, len(attached))
		}
	}
}

// TestAttachmentTokenAcceptsWhitespaceAndPlural guards the tolerated token
// spellings: models commonly emit "ATTACHMENT: /path" with a space after the
// colon, and some emit the plural "ATTACHMENTS:". Both must resolve exactly
// like the canonical ATTACHMENT:/path spelling.
func TestAttachmentTokenAcceptsWhitespaceAndPlural(t *testing.T) {
	chat := &fakeChatter{}
	reg := registry.New(config.NewLogger(config.LevelError))
	a, _ := newTestAgent(t, chat, nil, reg)
	path, _ := attachmentTestImage(t, a, "user-1")

	for _, tc := range []struct {
		name    string
		content string
	}{
		{"space after colon", "Here it is ATTACHMENT: " + path},
		{"multiple spaces", "Here it is ATTACHMENT:   " + path},
		{"plural", "Here they are ATTACHMENTS:" + path},
		{"plural with space", "Here they are ATTACHMENTS: " + path},
		{"newline after colon", "Here it is ATTACHMENT:\n" + path},
	} {
		stripped, attached := a.resolveResponseAttachments(context.Background(), config.NewLogger(config.LevelError), "discord", "user-1", tc.content, nil)
		if len(attached) != 1 {
			t.Fatalf("%s: expected 1 attachment, got %d (stripped=%q)", tc.name, len(attached), stripped)
		}
		if strings.Contains(stripped, "ATTACHMENT") {
			t.Fatalf("%s: token leaked into stripped text: %q", tc.name, stripped)
		}
	}
}
