package image_generate

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestClientPollsPendingHistoryDownloadsAndCleansUp(t *testing.T) {
	imageData := testPNG(t)
	var historyCalls atomic.Int32
	var cleanupCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/prompt":
			var payload struct {
				ClientID string `json:"client_id"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.ClientID != "oswald-ai" {
				t.Errorf("prompt payload=%+v err=%v", payload, err)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"prompt_id":"job-1"}`))
		case "/history/job-1":
			w.Header().Set("Content-Type", "application/json")
			if historyCalls.Add(1) == 1 {
				_, _ = w.Write([]byte(`{}`))
				return
			}
			_, _ = w.Write([]byte(`{"job-1":{"outputs":{"14":{"images":[{"filename":"result.png","subfolder":"","type":"output"}]}},"status":{"completed":true,"status_str":"success"}}}`))
		case "/view":
			if r.URL.Query().Get("filename") != "result.png" {
				t.Errorf("unexpected view query: %s", r.URL.RawQuery)
			}
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(imageData)
		case "/free":
			cleanupCalls.Add(1)
			var payload map[string]bool
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || !payload["free_memory"] || !payload["unload_models"] {
				t.Errorf("cleanup payload = %v, err=%v", payload, err)
			}
			w.WriteHeader(http.StatusOK)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client, err := NewClient(server.URL, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	client.pollInterval = time.Millisecond
	result, err := generateTest(client, context.Background(), "14", nil)
	got, degraded := result.Image, result.CleanupFailed
	if err != nil {
		t.Fatal(err)
	}
	if degraded || got.MIMEType != "image/png" || got.Size != image.Pt(2, 3) || cleanupCalls.Load() != 1 {
		t.Fatalf("result=%+v degraded=%t cleanup=%d", got, degraded, cleanupCalls.Load())
	}
}

func TestClientReturnsImageDegradedAfterCleanupRetriesFail(t *testing.T) {
	imageData := testPNG(t)
	var cleanups atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/prompt":
			_, _ = w.Write([]byte(`{"prompt_id":"job"}`))
		case "/history/job":
			_, _ = w.Write([]byte(`{"job":{"outputs":{"14":{"images":[{"filename":"x.png","type":"output"}]}}}}`))
		case "/view":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(imageData)
		case "/free":
			cleanups.Add(1)
			http.Error(w, "private provider body", http.StatusServiceUnavailable)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client, err := NewClient(server.URL, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	result, err := generateTest(client, context.Background(), "14", nil)
	degraded := result.CleanupFailed
	if err != nil || !degraded || cleanups.Load() != 2 {
		t.Fatalf("err=%v degraded=%t cleanups=%d", err, degraded, cleanups.Load())
	}
}

func TestClientUploadsFixedPNG(t *testing.T) {
	input := testPNG(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/upload/image":
			if err := r.ParseMultipartForm(int64(len(input) + 4096)); err != nil {
				t.Error(err)
			}
			file, header, err := r.FormFile("image")
			if err != nil {
				t.Error(err)
			} else {
				defer file.Close()
				if header.Filename != InputFilename {
					t.Errorf("filename=%q", header.Filename)
				}
			}
			if r.FormValue("type") != "input" || r.FormValue("subfolder") != InputSubfolder || r.FormValue("overwrite") != "true" {
				t.Errorf("unexpected upload fields: type=%q subfolder=%q overwrite=%q", r.FormValue("type"), r.FormValue("subfolder"), r.FormValue("overwrite"))
			}
			_, _ = w.Write([]byte(`{"name":"` + InputFilename + `","subfolder":"` + InputSubfolder + `","type":"input"}`))
		case "/prompt":
			_, _ = w.Write([]byte(`{"prompt_id":"job"}`))
		case "/history/job":
			_, _ = w.Write([]byte(`{"job":{"outputs":{"19":{"images":[{"filename":"x.png","type":"output"}]}}}}`))
		case "/view":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(input)
		case "/free":
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client, _ := NewClient(server.URL, time.Second)
	if _, err := generateTest(client, context.Background(), "19", input); err != nil {
		t.Fatal(err)
	}
}

func TestGenerateBuildsWorkflow(t *testing.T) {
	input := testPNG(t)
	var submitted map[string]node
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/upload/image":
			_, _ = w.Write([]byte(`{"name":"` + InputFilename + `","subfolder":"` + InputSubfolder + `","type":"input"}`))
		case "/prompt":
			var payload struct {
				Prompt map[string]node `json:"prompt"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Error(err)
			}
			submitted = payload.Prompt
			_, _ = w.Write([]byte(`{"prompt_id":"job"}`))
		case "/history/job":
			_, _ = w.Write([]byte(`{"job":{"outputs":{"19":{"images":[{"filename":"x.png","type":"output"}]}}}}`))
		case "/view":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(input)
		case "/free":
			w.WriteHeader(http.StatusOK)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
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
	result, err := client.Generate(context.Background(), nil, workflow, "positive", input, "landscape")
	if err != nil {
		t.Fatal(err)
	}
	if result.CleanupFailed || result.Image.MIMEType != "image/png" {
		t.Fatalf("generation metadata = %+v", result)
	}
	if submitted["14"].Inputs["noise_seed"] != float64(result.Seed) || submitted["8"].Inputs["text"] != "positive" || submitted["5"].Inputs["image"] != InputImageReference || submitted["6"].Inputs["width"] != float64(1280) || submitted["6"].Inputs["height"] != float64(720) {
		t.Fatalf("submitted workflow does not match generation metadata: %+v", submitted)
	}
	if workflow.nodes["14"].Inputs["noise_seed"] != float64(0) || workflow.nodes["5"].Inputs["image"] != InputImageReference {
		t.Fatal("template was mutated")
	}
}

func TestGenerateSubmitsCompleteRuntimeGraphs(t *testing.T) {
	for _, tc := range []struct {
		mode    Mode
		output  string
		png     bool
		classes map[string]string
		links   map[string]map[string][]interface{}
	}{
		{TextToImage, "14", false,
			map[string]string{"1": "UnetLoaderGGUF", "2": "CLIPLoader", "3": "VAELoader", "4": "LoraLoaderModelOnly", "5": "CLIPTextEncode", "6": "ConditioningZeroOut", "7": "EmptyFlux2LatentImage", "8": "Flux2Scheduler", "9": "RandomNoise", "10": "KSamplerSelect", "11": "CFGGuider", "12": "SamplerCustomAdvanced", "13": "VAEDecode", "14": "SaveImage"},
			map[string]map[string][]interface{}{
				"4":  {"model": {"1", float64(0)}},
				"5":  {"clip": {"2", float64(0)}},
				"6":  {"conditioning": {"5", float64(0)}},
				"11": {"model": {"4", float64(0)}, "positive": {"5", float64(0)}, "negative": {"6", float64(0)}},
				"12": {"noise": {"9", float64(0)}, "guider": {"11", float64(0)}, "sampler": {"10", float64(0)}, "sigmas": {"8", float64(0)}, "latent_image": {"7", float64(0)}},
				"13": {"samples": {"12", float64(0)}, "vae": {"3", float64(0)}},
				"14": {"images": {"13", float64(0)}},
			}},
		{ImageToImage, "19", true,
			map[string]string{"1": "UnetLoaderGGUF", "2": "CLIPLoader", "3": "VAELoader", "4": "LoraLoaderModelOnly", "5": "LoadImage", "6": "ImageScale", "7": "VAEEncode", "8": "CLIPTextEncode", "9": "ConditioningZeroOut", "10": "ReferenceLatent", "11": "ReferenceLatent", "12": "EmptyFlux2LatentImage", "13": "Flux2Scheduler", "14": "RandomNoise", "15": "KSamplerSelect", "16": "CFGGuider", "17": "SamplerCustomAdvanced", "18": "VAEDecode", "19": "SaveImage"},
			map[string]map[string][]interface{}{
				"4":  {"model": {"1", float64(0)}},
				"6":  {"image": {"5", float64(0)}},
				"7":  {"pixels": {"6", float64(0)}, "vae": {"3", float64(0)}},
				"8":  {"clip": {"2", float64(0)}},
				"9":  {"conditioning": {"8", float64(0)}},
				"10": {"conditioning": {"8", float64(0)}, "latent": {"7", float64(0)}},
				"11": {"conditioning": {"9", float64(0)}, "latent": {"7", float64(0)}},
				"16": {"model": {"4", float64(0)}, "positive": {"10", float64(0)}, "negative": {"11", float64(0)}},
				"17": {"noise": {"14", float64(0)}, "guider": {"16", float64(0)}, "sampler": {"15", float64(0)}, "sigmas": {"13", float64(0)}, "latent_image": {"12", float64(0)}},
				"18": {"samples": {"17", float64(0)}, "vae": {"3", float64(0)}},
				"19": {"images": {"18", float64(0)}},
			}},
	} {
		t.Run(string(tc.mode), func(t *testing.T) {
			var submitted map[string]node
			imageData := testPNG(t)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/upload/image":
					_, _ = w.Write([]byte(`{"name":"` + InputFilename + `","subfolder":"` + InputSubfolder + `","type":"input"}`))
				case "/prompt":
					var payload struct {
						Prompt map[string]node `json:"prompt"`
					}
					if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
						t.Error(err)
					}
					submitted = payload.Prompt
					_, _ = w.Write([]byte(`{"prompt_id":"job"}`))
				case "/history/job":
					_, _ = w.Write([]byte(`{"job":{"outputs":{"` + tc.output + `":{"images":[{"filename":"x.png","type":"output"}]}}}}`))
				case "/view":
					w.Header().Set("Content-Type", "image/png")
					_, _ = w.Write(imageData)
				case "/free":
					w.WriteHeader(http.StatusOK)
				default:
					t.Errorf("unexpected endpoint %s", r.URL.Path)
				}
			}))
			defer server.Close()
			workflow, err := NewWorkflow(tc.mode)
			if err != nil {
				t.Fatal(err)
			}
			client, err := NewClient(server.URL, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			var input []byte
			if tc.png {
				input = imageData
			}
			result, err := client.Generate(context.Background(), nil, workflow, "prompt", input, "portrait")
			if err != nil {
				t.Fatal(err)
			}
			if len(submitted) != len(tc.classes) {
				t.Fatalf("submitted %d nodes, want %d", len(submitted), len(tc.classes))
			}
			for id, class := range tc.classes {
				if submitted[id].ClassType != class {
					t.Errorf("node %s class = %q, want %q", id, submitted[id].ClassType, class)
				}
				for key, link := range tc.links[id] {
					if !reflect.DeepEqual(submitted[id].Inputs[key], link) {
						t.Errorf("node %s %s = %v, want %v", id, key, submitted[id].Inputs[key], link)
					}
				}
			}
			common := map[string]map[string]interface{}{
				"1": {"unet_name": "flux-2-klein-4b-Q6_K.gguf"},
				"2": {"clip_name": "qwen3-4b-heretic_fp8_e4m3fn.safetensors", "type": "flux2"},
				"3": {"vae_name": "flux2-vae.safetensors"},
				"4": {"lora_name": "ExcellentFullNude_F2K4B_1.safetensors", "strength_model": float64(1)},
			}
			noiseID, positiveID, schedulerID, latentID, samplerID, guiderID, outputID := "9", "5", "8", "7", "10", "11", "14"
			dimensionIDs := []string{"7", "8"}
			if tc.png {
				noiseID, positiveID, schedulerID, latentID, samplerID, guiderID, outputID = "14", "8", "13", "12", "15", "16", "19"
				dimensionIDs = []string{"6", "12", "13"}
			}
			for id, fields := range common {
				for key, want := range fields {
					if got := submitted[id].Inputs[key]; got != want {
						t.Errorf("node %s %s = %v, want %v", id, key, got, want)
					}
				}
			}
			for id, fields := range map[string]map[string]interface{}{
				noiseID:     {"noise_seed": float64(result.Seed)},
				positiveID:  {"text": "prompt"},
				schedulerID: {"steps": float64(4)},
				samplerID:   {"sampler_name": "euler"},
				guiderID:    {"cfg": float64(1)},
				latentID:    {"batch_size": float64(1)},
			} {
				for key, want := range fields {
					if got := submitted[id].Inputs[key]; got != want {
						t.Errorf("node %s %s = %v, want %v", id, key, got, want)
					}
				}
			}
			for _, id := range dimensionIDs {
				if submitted[id].Inputs["width"] != float64(720) || submitted[id].Inputs["height"] != float64(1280) {
					t.Errorf("node %s dims = %vx%v", id, submitted[id].Inputs["width"], submitted[id].Inputs["height"])
				}
			}
			if tc.png {
				if submitted["5"].Inputs["image"] != InputImageReference || submitted["6"].Inputs["upscale_method"] != "lanczos" || submitted["6"].Inputs["crop"] != "center" || submitted[outputID].Inputs["filename_prefix"] != "Oswald/Flux2-Klein-edit" {
					t.Fatal("image graph parameters changed")
				}
			} else if submitted[outputID].Inputs["filename_prefix"] != "Oswald/Flux2-Klein-text" {
				t.Fatal("text graph parameters changed")
			}
		})
	}
}

func TestGenerateRejectsInvalidInputsBeforeProviderWork(t *testing.T) {
	client, err := NewClient("http://localhost:1234", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	text, err := NewWorkflow(TextToImage)
	if err != nil {
		t.Fatal(err)
	}
	imageWorkflow, err := NewWorkflow(ImageToImage)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		workflow *Workflow
		png      []byte
	}{
		{nil, nil}, {text, []byte("png")}, {imageWorkflow, nil},
	} {
		if _, err := client.Generate(context.Background(), nil, test.workflow, "prompt", test.png, "landscape"); err == nil {
			t.Fatalf("accepted invalid request: workflow=%v png=%t", test.workflow, test.png != nil)
		}
	}
}

func TestClientCleanupRunsAfterViewBeforeReturn(t *testing.T) {
	var mu sync.Mutex
	var events []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/prompt":
			_, _ = w.Write([]byte(`{"prompt_id":"job"}`))
		case "/history/job":
			_, _ = w.Write([]byte(`{"job":{"outputs":{"14":{"images":[{"filename":"x.png","type":"output"}]}}}}`))
		case "/view":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(testPNG(t))
			mu.Lock()
			events = append(events, "view")
			mu.Unlock()
		case "/free":
			mu.Lock()
			events = append(events, "free")
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer server.Close()
	client, _ := NewClient(server.URL, time.Second)
	if _, err := generateTest(client, context.Background(), "14", nil); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	events = append(events, "return")
	mu.Unlock()
	if !reflect.DeepEqual(events, []string{"view", "free", "return"}) {
		t.Fatalf("events=%v", events)
	}
}

func TestClientCancellationStillUsesDetachedCleanupContext(t *testing.T) {
	historyStarted := make(chan struct{})
	cleanupCalled := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/prompt":
			_, _ = w.Write([]byte(`{"prompt_id":"job"}`))
		case "/history/job":
			close(historyStarted)
			<-r.Context().Done()
		case "/free":
			if r.Context().Err() != nil {
				t.Errorf("cleanup inherited caller cancellation: %v", r.Context().Err())
			}
			cleanupCalled <- struct{}{}
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer server.Close()
	client, _ := NewClient(server.URL, time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := generateTest(client, ctx, "14", nil)
		done <- err
	}()
	<-historyStarted
	cancel()
	if err := <-done; err == nil {
		t.Fatal("canceled generation succeeded")
	}
	select {
	case <-cleanupCalled:
	default:
		t.Fatal("cleanup was not called after cancellation")
	}
}

func TestClientCleansUpWorkflowFailureAndUnsafeOutput(t *testing.T) {
	for _, test := range []struct {
		name    string
		history string
	}{
		{name: "terminal failure", history: `{"job":{"status":{"completed":true,"status_str":"error"}}}`},
		{name: "path traversal", history: `{"job":{"outputs":{"14":{"images":[{"filename":"../secret.png","type":"output"}]}}}}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			var cleanup atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/prompt":
					_, _ = w.Write([]byte(`{"prompt_id":"job"}`))
				case "/history/job":
					_, _ = w.Write([]byte(test.history))
				case "/free":
					cleanup.Add(1)
					w.WriteHeader(http.StatusOK)
				}
			}))
			defer server.Close()
			client, _ := NewClient(server.URL, time.Second)
			if _, err := generateTest(client, context.Background(), "14", nil); err == nil || cleanup.Load() != 1 {
				t.Fatalf("err=%v cleanup=%d", err, cleanup.Load())
			}
		})
	}
}

func TestClientRejectsInvalidAndOversizedOutputImages(t *testing.T) {
	for _, test := range []struct {
		name string
		body []byte
		mime string
	}{
		{name: "invalid", body: []byte("not an image"), mime: "image/png"},
		{name: "oversized", body: bytes.Repeat([]byte{'x'}, maxOutputBytesForTest()), mime: "image/png"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var cleanup atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/prompt":
					_, _ = w.Write([]byte(`{"prompt_id":"job"}`))
				case "/history/job":
					_, _ = w.Write([]byte(`{"job":{"outputs":{"14":{"images":[{"filename":"x.png","type":"output"}]}}}}`))
				case "/view":
					w.Header().Set("Content-Type", test.mime)
					_, _ = w.Write(test.body)
				case "/free":
					cleanup.Add(1)
					w.WriteHeader(http.StatusOK)
				}
			}))
			defer server.Close()
			client, _ := NewClient(server.URL, time.Second)
			if _, err := generateTest(client, context.Background(), "14", nil); err == nil || cleanup.Load() != 1 {
				t.Fatalf("err=%v cleanup=%d", err, cleanup.Load())
			}
		})
	}
}

func TestClientSerializesGenerationsThroughCleanup(t *testing.T) {
	release := make(chan struct{})
	firstHistory := make(chan struct{})
	var promptCalls atomic.Int32
	var active atomic.Int32
	var maxActive atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/prompt":
			call := promptCalls.Add(1)
			current := active.Add(1)
			if current > maxActive.Load() {
				maxActive.Store(current)
			}
			_, _ = w.Write([]byte(`{"prompt_id":"job"}`))
			if call == 1 {
				return
			}
		case "/history/job":
			if promptCalls.Load() == 1 {
				select {
				case <-firstHistory:
				default:
					close(firstHistory)
				}
				<-release
			}
			_, _ = w.Write([]byte(`{"job":{"outputs":{"14":{"images":[{"filename":"x.png","type":"output"}]}}}}`))
		case "/view":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(testPNG(t))
		case "/free":
			active.Add(-1)
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer server.Close()
	client, _ := NewClient(server.URL, 2*time.Second)
	done := make(chan error, 2)
	go func() { _, err := generateTest(client, context.Background(), "14", nil); done <- err }()
	<-firstHistory
	go func() { _, err := generateTest(client, context.Background(), "14", nil); done <- err }()
	time.Sleep(25 * time.Millisecond)
	if promptCalls.Load() != 1 {
		t.Fatalf("second generation reached ComfyUI concurrently: calls=%d", promptCalls.Load())
	}
	close(release)
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if maxActive.Load() != 1 {
		t.Fatalf("max active generations=%d", maxActive.Load())
	}
}

func maxOutputBytesForTest() int {
	return 8<<20 + 1
}

func generateTest(client *Client, ctx context.Context, outputNode string, png []byte) (Generation, error) {
	mode := TextToImage
	if outputNode == "19" {
		mode = ImageToImage
	}
	workflow, err := NewWorkflow(mode)
	if err != nil {
		return Generation{}, err
	}
	return client.Generate(ctx, nil, workflow, "positive", png, "landscape")
}

func testPNG(t *testing.T) []byte {
	t.Helper()
	var output bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 3))
	img.Set(0, 0, color.White)
	if err := png.Encode(&output, img); err != nil {
		t.Fatal(err)
	}
	return output.Bytes()
}
