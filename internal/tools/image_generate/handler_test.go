package image_generate

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/identity"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/requestctx"
	"github.com/jonahgcarpenter/oswald-ai/internal/providers/image_generate"
	"github.com/jonahgcarpenter/oswald-ai/internal/transport/media"
	"github.com/jonahgcarpenter/oswald-ai/internal/workspace"
)

type fakeGenerator struct {
	called   int
	workflow *image_generate.Workflow
	input    []byte
	aspect   string
	result   image_generate.Generation
}

type fakeSourceCache struct {
	data []byte
	user string
	url  string
}

func (f *fakeSourceCache) ImportHTTPS(_ context.Context, user, url string) (string, []byte, string, error) {
	f.user, f.url = user, url
	return "", f.data, "image/png", nil
}

func (f *fakeGenerator) Generate(_ context.Context, _ *config.Logger, w *image_generate.Workflow, _ string, input []byte, aspect string) (image_generate.Generation, error) {
	f.called++
	f.workflow, f.input, f.aspect = w, append([]byte(nil), input...), aspect
	return f.result, nil
}

func imageContext(images ...requestctx.InputImage) context.Context {
	ctx := requestctx.WithPrincipal(context.Background(), identity.Principal{CanonicalUserID: "user-1", Gateway: "discord", ExternalID: "external-1", Assurance: identity.AssuranceDiscordGateway})
	return requestctx.WithInputImages(ctx, images)
}

func pngBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 3))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func writeFixtureFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func imageWorkspace(t *testing.T, root, profile string) *workspace.Workspace {
	t.Helper()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	return workspace.NewWorkspace(root, profile)
}

func TestHandlerOutputAndSelection(t *testing.T) {
	data := pngBytes(t)
	root := t.TempDir()
	sourcePath := filepath.Join(root, "cache", "scratch", "source.png")
	writeFixtureFile(t, sourcePath, data)
	ws := imageWorkspace(t, root, "default")
	text, edit := &image_generate.Workflow{}, &image_generate.Workflow{}
	for _, tc := range []struct {
		name    string
		args    map[string]interface{}
		mode    string
		source  bool
		aspect  string
		url     string
		fileURL bool
	}{
		{"text default", map[string]interface{}{"prompt": "a lighthouse"}, "text_to_image", false, "landscape", "", false},
		{"edit workspace path", map[string]interface{}{"prompt": "moonlit lighthouse", "image_url": sourcePath, "aspect_ratio": "portrait"}, "image_to_image", true, "portrait", "", false},
		{"edit HTTPS", map[string]interface{}{"prompt": "moonlit lighthouse", "image_url": "https://images.example.org/source.png"}, "image_to_image", true, "landscape", "https://images.example.org/source.png", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeGenerator{result: image_generate.Generation{Image: image_generate.GeneratedImage{Data: data, MIMEType: "image/png", Size: image.Pt(2, 3)}, Seed: 42, CleanupFailed: true}}
			cache := &fakeSourceCache{data: data}
			handler := newHandler(text, edit, fake, cache, ws, config.NewLogger(config.LevelError))
			result, err := handler(imageContext(), tc.args)
			if err != nil {
				t.Fatal(err)
			}
			if fake.called != 1 || fake.aspect != tc.aspect || (len(fake.input) > 0) != tc.source {
				t.Fatalf("provider args: %+v", fake)
			}
			if (fake.workflow == edit) != tc.source {
				t.Fatal("incorrect workflow")
			}
			if tc.fileURL && (cache.user != "user-1" || cache.url != tc.url) {
				t.Fatalf("source selection: %+v", cache)
			}
			if !tc.fileURL && cache.url != "" {
				t.Fatalf("file path unexpectedly fetched URL: %+v", cache)
			}
			if !result.IsDegraded || result.ReasonCode != "vram_cleanup_failed" || len(result.Attachments) != 1 || !reflect.DeepEqual(result.Attachments[0].Data, data) {
				t.Fatalf("result: %+v", result)
			}
			var metadata map[string]interface{}
			if err := json.Unmarshal([]byte(result.Content), &metadata); err != nil {
				t.Fatal(err)
			}
			if len(metadata) != 7 || metadata["status"] != "generated" || metadata["mode"] != tc.mode || metadata["mime_type"] != "image/png" || metadata["width"] != float64(2) || metadata["height"] != float64(3) || metadata["seed"] != float64(42) || metadata["attachment_count"] != float64(1) || metadata["image"] != nil {
				t.Fatalf("metadata: %s", result.Content)
			}
		})
	}
}

func TestHandlerRejectsUntrustedSourcesAndArguments(t *testing.T) {
	root := t.TempDir()
	ws := imageWorkspace(t, root, "default")
	for name, args := range map[string]map[string]interface{}{
		"HTTP URL":          {"prompt": "edit", "image_url": "http://example.com/image.png"},
		"relative path":     {"prompt": "edit", "image_url": "../current-1"},
		"missing source":    {"prompt": "edit", "image_url": "unknown"},
		"missing abs path":  {"prompt": "edit", "image_url": filepath.Join(root, "missing.png")},
		"empty source":      {"prompt": "edit", "image_url": ""},
		"non-string source": {"prompt": "edit", "image_url": 1},
		"bad aspect":        {"prompt": "new", "aspect_ratio": "wide"},
		"null aspect":       {"prompt": "new", "aspect_ratio": nil},
		"negative prompt":   {"prompt": "new", "negative_prompt": "bad"},
		"strength":          {"prompt": "new", "strength": 0.5},
		"variant":           {"prompt": "new", "create_variant": true},
		"empty prompt":      {"prompt": " "},
		"oversized prompt":  {"prompt": strings.Repeat("a", 2001)},
	} {
		t.Run(name, func(t *testing.T) {
			fake := &fakeGenerator{}
			handler := newHandler(nil, nil, fake, &fakeSourceCache{data: pngBytes(t)}, ws, config.NewLogger(config.LevelError))
			_, err := handler(imageContext(), args)
			if err == nil || fake.called != 0 {
				t.Fatalf("err=%v provider calls=%d", err, fake.called)
			}
		})
	}
}

func TestHandlerReadsAbsolutePathsAcrossProfiles(t *testing.T) {
	data := pngBytes(t)
	root := t.TempDir()
	imageWorkspace(t, root, "default")
	// Current profile, another profile's cache/workspace, and an arbitrary disk path.
	current := filepath.Join(root, "cache", "scratch", "current.png")
	markCache := filepath.Join(root, "profiles", "mark", "cache", "media", "mark.png")
	markWorkspace := filepath.Join(root, "profiles", "mark", "notes.png")
	arbitrary := filepath.Join(t.TempDir(), "arbitrary.png")
	for _, path := range []string{current, markCache, markWorkspace, arbitrary} {
		writeFixtureFile(t, path, data)
	}
	if err := os.MkdirAll(filepath.Join(root, "profiles", "jonah"), 0700); err != nil {
		t.Fatal(err)
	}
	defaultWS := imageWorkspace(t, root, "default")
	jonahWS := imageWorkspace(t, filepath.Join(root, "profiles", "jonah"), "jonah")

	for _, tc := range []struct {
		name string
		ws   *workspace.Workspace
		path string
	}{
		{"default reads current scratch", defaultWS, current},
		{"default reads another profile cache", defaultWS, markCache},
		{"default reads another profile workspace", defaultWS, markWorkspace},
		{"default reads arbitrary disk path", defaultWS, arbitrary},
		{"jonah reads mark cache", jonahWS, markCache},
		{"jonah reads default scratch", jonahWS, current},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeGenerator{result: image_generate.Generation{Image: image_generate.GeneratedImage{Data: data, MIMEType: "image/png", Size: image.Pt(2, 3)}}}
			handler := newHandler(nil, nil, fake, &fakeSourceCache{}, tc.ws, config.NewLogger(config.LevelError))
			result, err := handler(imageContext(), map[string]interface{}{"prompt": "edit", "image_url": tc.path})
			if err != nil {
				t.Fatal(err)
			}
			if fake.called != 1 || len(fake.input) == 0 || len(result.Attachments) != 1 {
				t.Fatalf("path not read: fake=%+v result=%+v", fake, result)
			}
		})
	}
}

func TestHandlerRejectsProtectedAndInvalidFileSources(t *testing.T) {
	data := pngBytes(t)
	root := t.TempDir()
	ws := imageWorkspace(t, root, "default")
	protected := map[string]string{
		"current .env":        filepath.Join(root, ".env"),
		"current config":      filepath.Join(root, "config.yaml"),
		"other profile .env":  filepath.Join(root, "profiles", "mark", ".env"),
		"other profile state": filepath.Join(root, "profiles", "mark", "state.db"),
		"browser profile":     filepath.Join(root, "browser", "user-data", "image.png"),
	}
	for _, path := range protected {
		writeFixtureFile(t, path, data)
	}
	link := filepath.Join(root, "cache", "scratch", "protected-link.png")
	if err := os.MkdirAll(filepath.Dir(link), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, ".env"), link); err != nil {
		t.Fatal(err)
	}
	nonImage := filepath.Join(root, "cache", "scratch", "not-image.png")
	writeFixtureFile(t, nonImage, []byte("not an image"))
	oversized := filepath.Join(root, "cache", "scratch", "oversized.png")
	writeFixtureFile(t, oversized, data)
	if err := os.Truncate(oversized, media.MaxImageBytes+1); err != nil {
		t.Fatal(err)
	}
	dirPath := filepath.Join(root, "cache", "scratch", "directory.png")
	if err := os.MkdirAll(dirPath, 0700); err != nil {
		t.Fatal(err)
	}

	for name, path := range protected {
		t.Run("protected "+name, func(t *testing.T) {
			fake := &fakeGenerator{}
			handler := newHandler(nil, nil, fake, &fakeSourceCache{}, ws, config.NewLogger(config.LevelError))
			if _, err := handler(imageContext(), map[string]interface{}{"prompt": "edit", "image_url": path}); err == nil || fake.called != 0 {
				t.Fatalf("protected path accepted: err=%v calls=%d", err, fake.called)
			}
		})
	}
	for name, path := range map[string]string{
		"symlink to protected": link,
		"non-image":            nonImage,
		"oversized":            oversized,
		"directory":            dirPath,
	} {
		t.Run(name, func(t *testing.T) {
			fake := &fakeGenerator{}
			handler := newHandler(nil, nil, fake, &fakeSourceCache{}, ws, config.NewLogger(config.LevelError))
			if _, err := handler(imageContext(), map[string]interface{}{"prompt": "edit", "image_url": path}); err == nil || fake.called != 0 {
				t.Fatalf("invalid path accepted: err=%v calls=%d", err, fake.called)
			}
		})
	}
}

func TestHandlerRejectsUnsafeHTTPSBeforeGeneration(t *testing.T) {
	fake := &fakeGenerator{}
	root := t.TempDir()
	handler := newHandler(nil, nil, fake, &fakeSourceCache{}, imageWorkspace(t, root, "default"), config.NewLogger(config.LevelError))
	for _, source := range []string{"https://127.0.0.1/image.png", "https://user:password@example.com/image.png", "https://example.com/image.png#fragment"} {
		if _, err := handler(imageContext(), map[string]interface{}{"prompt": "edit", "image_url": source}); err == nil || fake.called != 0 {
			t.Fatalf("source=%q err=%v provider calls=%d", source, err, fake.called)
		}
	}
}
