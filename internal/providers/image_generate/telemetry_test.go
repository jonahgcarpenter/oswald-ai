package image_generate

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/requestctx"
)

func logDetails(t *testing.T, record map[string]any) map[string]any {
	t.Helper()
	details, ok := record["details"].(map[string]any)
	if !ok {
		t.Fatalf("missing details object: %#v", record)
	}
	return details
}

func TestGenerationStagesAndCleanupWarningExcludeProviderProse(t *testing.T) {
	const canary = "private_generation_prose"
	imageData := testPNG(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/prompt":
			_, _ = io.WriteString(w, `{"prompt_id":"`+canary+`","unknown":"`+canary+`"}`)
		case "/history/" + canary:
			_, _ = io.WriteString(w, `{"`+canary+`":{"outputs":{"14":{"images":[{"filename":"`+canary+`.png","type":"output"}]}}}}`)
		case "/view":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(imageData)
		case "/free":
			http.Error(w, canary, http.StatusServiceUnavailable)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client, err := NewClient(server.URL, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	workflow, err := NewWorkflow(TextToImage)
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	log := config.NewLogger(config.LevelDebug)
	log.SetOutput(&output)
	ctx := requestctx.WithMetadata(context.Background(), requestctx.Metadata{RequestID: "req_image", OperationID: "op_parent"})
	result, err := client.Generate(ctx, log, workflow, canary, nil, "landscape")
	if err != nil || !result.CleanupFailed {
		t.Fatalf("err=%v degraded=%t", err, result.CleanupFailed)
	}
	stages := map[string]int{}
	for _, line := range strings.Split(strings.TrimSpace(output.String()), "\n") {
		var r map[string]any
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatal(err)
		}
		if r["event"] == "provider.comfyui.stage.complete" {
			d := logDetails(t, r)
			stages[d["phase"].(string)]++
			if r["level"] != "debug" || d["duration_ms"] == nil || d["parent_operation_id"] != "op_parent" {
				t.Errorf("stage=%+v", r)
			}
			if d["phase"] == "cleanup" && (d["http_status"] != float64(503) || d["error_code"] != "http_server_error") {
				t.Errorf("cleanup=%+v", r)
			}
		}
	}
	for _, phase := range []string{"permit", "submit", "poll", "download", "cleanup"} {
		if stages[phase] != 1 {
			t.Errorf("stages=%v", stages)
		}
	}
	if strings.Contains(output.String(), canary) {
		t.Fatalf("logs=%s", output.String())
	}
}

func TestImageGenerationStageTelemetry(t *testing.T) {
	const canary = "private_image_prompt"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/upload/image":
			_ = json.NewEncoder(w).Encode(map[string]string{"name": InputFilename, "subfolder": InputSubfolder, "type": "input"})
		case "/prompt":
			http.Error(w, canary, http.StatusBadRequest)
		case "/free":
			w.WriteHeader(http.StatusOK)
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client, err := NewClient(server.URL, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	workflow, err := NewWorkflow(ImageToImage)
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	log := config.NewLogger(config.LevelDebug)
	log.SetOutput(&output)
	ctx := requestctx.WithMetadata(context.Background(), requestctx.Metadata{RequestID: "req_image", OperationID: "op_image"})
	if _, err := client.Generate(ctx, log, workflow, canary, testPNG(t), "landscape"); err == nil {
		t.Fatal("expected submission failure")
	}
	stages := map[string]int{}
	for _, line := range strings.Split(strings.TrimSpace(output.String()), "\n") {
		var record map[string]interface{}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		if record["event"] == "provider.comfyui.stage.complete" {
			stages[logDetails(t, record)["phase"].(string)]++
		}
	}
	for _, phase := range []string{"upload", "submit", "cleanup"} {
		if stages[phase] != 1 {
			t.Fatalf("phases=%v", stages)
		}
	}
	if stages["permit"] != 1 || stages["poll"] != 0 || stages["download"] != 0 {
		t.Fatalf("unexpected phases=%v", stages)
	}
	if strings.Contains(output.String(), canary) {
		t.Fatalf("logs leaked prompt: %s", output.String())
	}
}
