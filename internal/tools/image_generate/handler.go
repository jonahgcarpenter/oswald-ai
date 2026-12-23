package image_generate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/requestctx"
	"github.com/jonahgcarpenter/oswald-ai/internal/providers/image_generate"
	"github.com/jonahgcarpenter/oswald-ai/internal/tools/governance"
	"github.com/jonahgcarpenter/oswald-ai/internal/transport/media"
	"github.com/jonahgcarpenter/oswald-ai/internal/transport/media/imagecache"
	"github.com/jonahgcarpenter/oswald-ai/internal/workspace"
	_ "golang.org/x/image/webp"
)

type generator interface {
	Generate(context.Context, *config.Logger, *image_generate.Workflow, string, []byte, string) (image_generate.Generation, error)
}

type sourceCache interface {
	ImportHTTPS(context.Context, string, string) (string, []byte, string, error)
}

// NewHandler creates a handler that imports HTTPS images.
func NewHandler(textWorkflow, imageWorkflow *image_generate.Workflow, client *image_generate.Client, cache *imagecache.Cache, log *config.Logger) func(context.Context, map[string]interface{}) (governance.Result, error) {
	return newHandler(textWorkflow, imageWorkflow, client, cache, nil, log)
}

// NewHandlerWithWorkspace creates a handler that imports HTTPS images and
// reads absolute image paths subject to the profile workspace file policy.
func NewHandlerWithWorkspace(textWorkflow, imageWorkflow *image_generate.Workflow, client *image_generate.Client, cache *imagecache.Cache, ws *workspace.Workspace, log *config.Logger) func(context.Context, map[string]interface{}) (governance.Result, error) {
	return newHandler(textWorkflow, imageWorkflow, client, cache, ws, log)
}

func loadWorkspaceSourceImage(source string, ws *workspace.Workspace) ([]byte, error) {
	abs, _, err := ws.Resolve(source)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(abs, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, errSourceURL
	}
	if info.Size() > media.MaxImageBytes {
		return nil, errSourceInvalid
	}
	data, err := io.ReadAll(io.LimitReader(f, media.MaxImageBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data) > media.MaxImageBytes {
		return nil, errSourceInvalid
	}
	return data, nil
}

func newHandler(textWorkflow, imageWorkflow *image_generate.Workflow, client generator, cache sourceCache, ws *workspace.Workspace, log *config.Logger) func(context.Context, map[string]interface{}) (governance.Result, error) {
	return func(ctx context.Context, args map[string]interface{}) (governance.Result, error) {
		principal, ok := requestctx.PrincipalFromContext(ctx)
		if !ok || !principal.Authenticated() {
			return governance.Result{}, errAuthRequired
		}
		for key := range args {
			if key != "prompt" && key != "aspect_ratio" && key != "image_url" {
				return governance.Result{}, errBadArgument
			}
		}
		prompt, ok := args["prompt"].(string)
		prompt = strings.TrimSpace(prompt)
		if !ok || prompt == "" || utf8.RuneCountInString(prompt) > 2000 {
			return governance.Result{}, errPromptLength
		}
		aspect := "landscape"
		if raw, exists := args["aspect_ratio"]; exists {
			aspect, ok = raw.(string)
			if !ok || (aspect != "landscape" && aspect != "square" && aspect != "portrait") {
				return governance.Result{}, errAspectRatio
			}
		}
		mode, workflow := image_generate.TextToImage, textWorkflow
		var inputPNG []byte
		if raw, exists := args["image_url"]; exists {
			source, valid := raw.(string)
			if !valid || source == "" || source != strings.TrimSpace(source) || cache == nil {
				return governance.Result{}, errImageURL
			}
			var data []byte
			var err error
			switch {
			case strings.HasPrefix(source, "https://"):
				if cache == nil {
					return governance.Result{}, errImageURL
				}
				_, data, _, err = cache.ImportHTTPS(ctx, principal.CanonicalUserID, source)
			case filepath.IsAbs(source):
				if ws == nil || ws.Root() == "" {
					return governance.Result{}, errSourceURL
				}
				data, err = loadWorkspaceSourceImage(source, ws)
			default:
				return governance.Result{}, errImageURL
			}
			if err != nil {
				return governance.Result{}, errSourceURL
			}
			if len(data) == 0 || len(data) > media.MaxImageBytes {
				return governance.Result{}, errSourceInvalid
			}
			decoded, _, err := image.Decode(bytes.NewReader(data))
			if err != nil {
				return governance.Result{}, errSourceDecode
			}
			var buf bytes.Buffer
			if err := png.Encode(&buf, decoded); err != nil || buf.Len() > media.MaxImageBytes {
				return governance.Result{}, errSourceTooLarge
			}
			inputPNG, mode, workflow = buf.Bytes(), image_generate.ImageToImage, imageWorkflow
		}
		meta := requestctx.MetadataFromContext(ctx)
		agentLog := log.Agent("agent.tool.comfyui", meta.RequestID, principal.CanonicalUserID, principal.Gateway, meta.Model).With(requestctx.LogFields(ctx)...)
		generated, err := client.Generate(ctx, log, workflow, prompt, inputPNG, aspect)
		if err != nil {
			if ctx.Err() != nil {
				return governance.Result{}, fmt.Errorf("image generation canceled: %w", ctx.Err())
			}
			return governance.Result{}, errGenerationFail
		}
		if generated.CleanupFailed {
			agentLog.Warn("agent.tool.comfyui.cleanup_failed", "ComfyUI VRAM cleanup failed after image generation", config.F("mode", string(mode)), config.F("reason_code", "vram_cleanup_failed"), config.F("status", "degraded"))
		}
		imageResult := generated.Image
		extension := map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif", "image/webp": ".webp"}[imageResult.MIMEType]
		if extension == "" {
			return governance.Result{}, errComfyType
		}
		metadata, err := json.Marshal(struct {
			Status          string              `json:"status"`
			Mode            image_generate.Mode `json:"mode"`
			MIMEType        string              `json:"mime_type"`
			Width           int                 `json:"width"`
			Height          int                 `json:"height"`
			Seed            uint32              `json:"seed"`
			AttachmentCount int                 `json:"attachment_count"`
		}{"generated", mode, imageResult.MIMEType, imageResult.Size.X, imageResult.Size.Y, generated.Seed, 1})
		if err != nil {
			return governance.Result{}, errEncodeMeta
		}
		result := governance.Result{Content: string(metadata), Outcome: governance.OutcomeProductive,
			Attachments: []media.OutputAttachment{{Filename: fmt.Sprintf("oswald-%s-%d%s", strings.ReplaceAll(string(mode), "_", "-"), generated.Seed, extension), MIMEType: imageResult.MIMEType, Data: imageResult.Data}},
			IsDegraded:  generated.CleanupFailed}
		if generated.CleanupFailed {
			result.ReasonCode = "vram_cleanup_failed"
		}
		return result, nil
	}
}
