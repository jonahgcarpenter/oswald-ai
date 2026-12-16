package tools

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm"
	"github.com/jonahgcarpenter/oswald-ai/internal/session/memory"
	toolbrowser "github.com/jonahgcarpenter/oswald-ai/internal/tools/browser"
	"github.com/jonahgcarpenter/oswald-ai/internal/tools/governance"
	imagegenerate "github.com/jonahgcarpenter/oswald-ai/internal/tools/image_generate"
	toolmemory "github.com/jonahgcarpenter/oswald-ai/internal/tools/memory"
	"github.com/jonahgcarpenter/oswald-ai/internal/tools/registry"
	sessionsearch "github.com/jonahgcarpenter/oswald-ai/internal/tools/session_search"
	toolskill "github.com/jonahgcarpenter/oswald-ai/internal/tools/skill_manage"
	videonalyze "github.com/jonahgcarpenter/oswald-ai/internal/tools/video_analyze"
	visionanalyze "github.com/jonahgcarpenter/oswald-ai/internal/tools/vision_analyze"
	websearch "github.com/jonahgcarpenter/oswald-ai/internal/tools/web_search"
)

func testConfig() *config.Config {
	return &config.Config{SearxngURL: "http://localhost:8080"}
}

func visibleTestTool(reg *registry.Registry, name string) (llm.Tool, bool) {
	for _, tool := range reg.LLMTools() {
		if tool.Function.Name == name {
			return tool, true
		}
	}
	return llm.Tool{}, false
}

func newTestRegistry(t *testing.T, cfg *config.Config) *registry.Registry {
	t.Helper()
	reg, err := NewRegistryFromConfig(cfg, nil, nil, config.NewLogger(config.LevelError))
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

func TestRegisterDoesNotExposeSoulTools(t *testing.T) {
	reg := newTestRegistry(t, testConfig())
	for _, name := range reg.Names() {
		if strings.HasPrefix(name, "soul.") {
			t.Fatalf("soul tool exposed in registry: %q", name)
		}
	}
	for _, tool := range reg.LLMTools() {
		if strings.HasPrefix(tool.Function.Name, "soul.") {
			t.Fatalf("soul tool advertised to model: %q", tool.Function.Name)
		}
	}
}

func TestRegisterIncludesFileMemoryTool(t *testing.T) {
	reg := newTestRegistry(t, testConfig())
	if !reg.HasHandler(toolmemory.Name) {
		t.Fatal("memory handler was not registered")
	}
	for _, tool := range reg.LLMTools() {
		if tool.Function.Name != toolmemory.Name {
			continue
		}
		params := tool.Function.Parameters
		if len(params.Properties) != 6 || params.Properties["target"].Type != "string" || params.Properties["operations"].Type != "array" || len(params.Required) != 1 || params.Required[0] != "target" {
			t.Fatalf("unexpected memory parameters: %+v", params)
		}
		return
	}
	t.Fatal("memory schema was not loaded")
}

func TestRegisterHidesTranscriptSearch(t *testing.T) {
	reg := newTestRegistry(t, testConfig())
	if _, ok := visibleTestTool(reg, "session_transcript_search"); ok || reg.HasHandler("session_transcript_search") {
		t.Fatal("transcript search is available")
	}
}

func TestRegisterCatalogOmitsRemovedMemoryTools(t *testing.T) {
	reg := newTestRegistry(t, testConfig())
	advertised := map[string]bool{}
	for _, tool := range reg.LLMTools() {
		advertised[tool.Function.Name] = true
	}
	cataloged := map[string]bool{}
	for _, name := range reg.Names() {
		cataloged[name] = true
	}
	for _, name := range []string{"user_memory_save", "user_memory_search", "user_memory_list", "global_memory_search", "global_memory_save", "global_memory_list", "global_memory_forget"} {
		if advertised[name] || cataloged[name] || reg.HasHandler(name) {
			t.Fatalf("removed memory tool is available: %s", name)
		}
	}
}

func TestRegisterAdvertisesFinalBuiltinToolNames(t *testing.T) {
	// Pin the ffmpeg gate present so the advertised inventory never depends
	// on host binaries.
	oldLookPath := videoBinaryLookPath
	videoBinaryLookPath = func(string) (string, error) { return "/synthetic/ffmpeg", nil }
	defer func() { videoBinaryLookPath = oldLookPath }()
	reg := newTestRegistry(t, testConfig())
	want := map[string]bool{
		visionanalyze.Name: true,
		videonalyze.Name:   true,
		websearch.Name:     true,
		toolmemory.Name:    true,
		toolskill.Name:     true,
		"clarify":          true,
		"delegate":         true,
		"read_file":        true,
		"write_file":       true,
		"patch":            true,
		"search_files":     true,
		"terminal":         true,
		"execute_code":     true,
		"process_manage":   true,
		"cronjob_manage":   true,
	}
	got := map[string]bool{}
	for _, tool := range reg.LLMTools() {
		got[tool.Function.Name] = true
	}
	if len(got) != len(want) {
		t.Fatalf("advertised tools = %#v, want %#v", got, want)
	}
	for name := range want {
		if !got[name] || !reg.HasHandler(name) {
			t.Fatalf("final builtin tool is unavailable: %s", name)
		}
	}
	// session_search is a store-backed tool; without a profile store its
	// reserved name must stay hidden and handler-less.
	if _, shown := visibleTestTool(reg, sessionsearch.Name); shown || reg.HasHandler(sessionsearch.Name) {
		t.Fatal("session_search advertised without a profile store")
	}
}

func TestVisionRegisteredWithoutComfyUIAndUsesTextHistory(t *testing.T) {
	reg := newTestRegistry(t, &config.Config{})
	tool, visible := visibleTestTool(reg, visionanalyze.Name)
	policy, configured := reg.Policy(visionanalyze.Name)
	if !visible || !configured || !reg.HasHandler(visionanalyze.Name) || len(tool.Function.Parameters.Properties) != 3 || policy.History.Mode != governance.HistoryFull || !policy.History.SearchResult {
		t.Fatal("vision tool was not independently registered with searchable text history")
	}
	if reg.HasHandler(imagegenerate.Name) {
		t.Fatal("vision registration enabled unconfigured image generation")
	}
}

func TestVideoRegisteredWithBinariesAndDisabledWithout(t *testing.T) {
	var errFakeBinaryMissing = errors.New("synthetic binary not found")
	old := videoBinaryLookPath
	defer func() { videoBinaryLookPath = old }()
	videoBinaryLookPath = func(string) (string, error) { return "/synthetic/ffmpeg", nil }
	present := newTestRegistry(t, &config.Config{})
	tool, visible := visibleTestTool(present, videonalyze.Name)
	policy, configured := present.Policy(videonalyze.Name)
	if !visible || !configured || !present.HasHandler(videonalyze.Name) || len(tool.Function.Parameters.Properties) != 4 || policy.History.Mode != governance.HistoryFull || !policy.History.SearchResult {
		t.Fatal("video tool was not registered with searchable text history")
	}
	videoBinaryLookPath = func(string) (string, error) { return "", errFakeBinaryMissing }
	absent := newTestRegistry(t, &config.Config{})
	if _, shown := visibleTestTool(absent, videonalyze.Name); shown || absent.HasHandler(videonalyze.Name) {
		t.Fatal("video tool advertised without ffmpeg")
	}
	if _, shown := visibleTestTool(absent, visionanalyze.Name); !shown {
		t.Fatal("missing ffmpeg disabled vision alongside video")
	}
}

func TestSessionSearchRequiresProfileStoreAndIsPolicyBounded(t *testing.T) {
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	store, err := memory.NewProfileStore(context.Background(), root, "alice", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	reg, err := NewRegistryFromConfig(testConfig(), nil, store, config.NewLogger(config.LevelError))
	if err != nil {
		t.Fatal(err)
	}
	tool, ok := visibleTestTool(reg, sessionsearch.Name)
	if !ok || !reg.HasHandler(sessionsearch.Name) {
		t.Fatal("session_search not advertised with a profile store")
	}
	if len(tool.Function.Parameters.Required) != 0 {
		t.Fatalf("session_search must require no arguments: %+v", tool.Function.Parameters.Required)
	}
	policy, ok := reg.Policy(sessionsearch.Name)
	if !ok || policy.History.Mode != governance.HistoryFull || !policy.History.SearchResult || policy.NormalizeArgs == nil {
		t.Fatalf("session_search policy = %+v", policy)
	}
}

func TestRegisterMemoryPolicyAndBatchSchema(t *testing.T) {
	reg := newTestRegistry(t, testConfig())
	policy, ok := reg.Policy(toolmemory.Name)
	if !ok || policy.History.Mode != governance.HistoryFull || !policy.History.SearchResult {
		t.Fatalf("unexpected file memory policy: %+v", policy)
	}
	tool, ok := visibleTestTool(reg, toolmemory.Name)
	if !ok {
		t.Fatal("memory schema is unavailable")
	}
	operations := tool.Function.Parameters.Properties["operations"]
	if tool.Function.Parameters.AdditionalProperties != nil || operations.MinItems != nil || operations.MaxItems != nil || operations.Items == nil || operations.Items.AdditionalProperties != nil {
		t.Fatalf("memory schema differs from advertised batch shape: %+v", tool.Function.Parameters)
	}
	for _, name := range []string{"action", "content", "new_text", "old_text"} {
		if _, ok := operations.Items.Properties[name]; !ok {
			t.Fatalf("memory schema is missing %s", name)
		}
	}
}

func TestRegisterAdvertisesStrictWebSchemas(t *testing.T) {
	reg := newTestRegistry(t, testConfig())
	wantParameter := map[string]string{websearch.Name: "query"}
	for _, tool := range reg.LLMTools() {
		parameter, exists := wantParameter[tool.Function.Name]
		if !exists {
			continue
		}
		schema := tool.Function.Parameters
		limit := schema.Properties["limit"]
		if limit.Type != "integer" || limit.Minimum == nil || *limit.Minimum != 1 || limit.Maximum == nil || *limit.Maximum != websearch.MaxWebResults || limit.Default != websearch.DefaultWebResults || limit.Description != "Maximum number of results to return. Defaults to 5." {
			t.Fatalf("web_search limit schema = %+v", limit)
		}
		wire, err := json.Marshal(limit)
		if err != nil || !strings.Contains(string(wire), `"default":5`) {
			t.Fatalf("web_search limit default missing from wire schema: %s, %v", wire, err)
		}
		query := schema.Properties["query"]
		if query.Type != "string" || query.Description != `The search query to look up on the web. You may include backend-supported operators such as site:example.com, filetype:pdf, intitle:word, -term, or "exact phrase".` || tool.Function.Description != `Search the web for information. Returns up to 5 results by default with titles, URLs, and descriptions. The query is passed through to the configured backend, so operators such as site:domain, filetype:pdf, intitle:word, -term, and "exact phrase" may work when the backend supports them.` {
			t.Fatalf("web_search query/description = %+v / %q", query, tool.Function.Description)
		}
		if schema.AdditionalProperties == nil || *schema.AdditionalProperties || len(schema.Properties) != 2 || len(schema.Required) != 1 || schema.Required[0] != parameter {
			t.Fatalf("%s schema is not strict: %+v", tool.Function.Name, schema)
		}
		delete(wantParameter, tool.Function.Name)
	}
	if len(wantParameter) != 0 {
		t.Fatalf("web schemas were not advertised: %v", wantParameter)
	}
}

func TestSearchFingerprintsIncludeEffectiveResultLimit(t *testing.T) {
	reg := newTestRegistry(t, testConfig())
	const parameter = "limit"
	name := websearch.Name
	defaultLimit, maxLimit := websearch.DefaultWebResults, websearch.MaxWebResults
	policy, ok := reg.Policy(name)
	if !ok || policy.NormalizeArgs == nil {
		t.Fatal("missing normalize policy")
	}
	omitted, err := governance.Fingerprint(name, map[string]interface{}{"query": " Search   Query "}, policy.NormalizeArgs)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []interface{}{defaultLimit, float64(defaultLimit), int64(defaultLimit), json.Number(strconv.Itoa(defaultLimit))} {
		got, err := governance.Fingerprint(name, map[string]interface{}{"query": "search query", parameter: raw}, policy.NormalizeArgs)
		if err != nil || got != omitted {
			t.Fatalf("default %v differs: %v", raw, err)
		}
	}
	seen := map[string]bool{}
	for limit := 1; limit <= maxLimit; limit++ {
		got, err := governance.Fingerprint(name, map[string]interface{}{"query": "search query", parameter: float64(limit)}, policy.NormalizeArgs)
		if err != nil || seen[got] {
			t.Fatalf("limit %d not distinct: %v", limit, err)
		}
		seen[got] = true
	}
	for _, raw := range []interface{}{nil, "2", 0, -1, 1.5, maxLimit + 1, math.Inf(1)} {
		args := map[string]interface{}{"query": "search query", parameter: raw}
		normalized := policy.NormalizeArgs(args).(map[string]interface{})
		if !reflect.DeepEqual(normalized[parameter], map[string]interface{}{"invalid": raw}) {
			t.Fatal("invalid value not preserved")
		}
		got, err := governance.Fingerprint(name, args, policy.NormalizeArgs)
		if err == nil && got == omitted {
			t.Fatal("invalid value collides with default")
		}
	}
	legacy, err := governance.Fingerprint(name, map[string]interface{}{"query": "search query", "results": 2}, policy.NormalizeArgs)
	if err != nil || legacy != omitted {
		t.Fatalf("unrecognized results field changed fingerprint: %v", err)
	}
}

func TestRegisterRejectsInvalidSearxngURL(t *testing.T) {
	log := config.NewLogger(config.LevelError)
	if _, err := NewRegistryFromConfig(&config.Config{BraveAPIKey: "secret", SearxngURL: "localhost:8080"}, nil, nil, log); err == nil || !strings.Contains(err.Error(), "SearXNG web_search client") {
		t.Fatalf("invalid SearXNG URL registration error = %v", err)
	}
}

func TestRegisterWebSearchProviderMatrix(t *testing.T) {
	tests := []struct {
		name      string
		cfg       *config.Config
		wantShown bool
	}{
		{name: "neither", cfg: &config.Config{}, wantShown: false},
		{name: "brave", cfg: &config.Config{BraveAPIKey: "secret"}, wantShown: true},
		{name: "searxng", cfg: &config.Config{SearxngURL: "http://localhost:8080"}, wantShown: true},
		{name: "both", cfg: &config.Config{BraveAPIKey: "secret", SearxngURL: "http://localhost:8080"}, wantShown: true},
		{name: "whitespace", cfg: &config.Config{BraveAPIKey: "  ", SearxngURL: "\t"}, wantShown: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			reg := newTestRegistry(t, test.cfg)
			for _, toolName := range []string{websearch.Name} {
				_, shown := visibleTestTool(reg, toolName)
				if shown != test.wantShown || reg.HasHandler(toolName) != test.wantShown {
					t.Fatalf("%s shown=%t handler=%t", toolName, shown, reg.HasHandler(toolName))
				}
				if test.wantShown {
					policy, ok := reg.Policy(toolName)
					if !ok {
						t.Fatalf("missing %s policy", toolName)
					}
					if policy.History.Mode != governance.HistoryFull || !policy.History.SearchResult {
						t.Fatalf("web_search history policy = %+v", policy.History)
					}
				}
				reserved := false
				for _, name := range reg.Names() {
					reserved = reserved || name == toolName
				}
				if !reserved {
					t.Fatalf("%s name was not reserved", toolName)
				}
			}
			for _, removed := range []string{"web.fetch", "web.image_search", "web.image_select"} {
				if _, shown := visibleTestTool(reg, removed); shown || reg.HasHandler(removed) {
					t.Fatalf("removed tool is available: %s", removed)
				}
				for _, name := range reg.Names() {
					if name == removed {
						t.Fatalf("removed tool schema is loaded: %s", removed)
					}
				}
			}
		})
	}
}

func TestRegisterPoliciesAreHistoryOnly(t *testing.T) {
	reg := newTestRegistry(t, testConfig())

	for _, name := range reg.EnabledBuiltinNames() {
		policy, ok := reg.Policy(name)
		if !ok {
			t.Fatalf("missing policy for %s", name)
		}
		if err := policy.Validate(); err != nil {
			t.Fatalf("%s policy invalid: %v", name, err)
		}
		if policy.History.Mode == "" {
			t.Fatalf("%s policy has no history mode", name)
		}
	}
}

func TestRegisterImageGenerateProviderMatrix(t *testing.T) {
	for _, test := range []struct {
		name, url string
		enabled   bool
	}{
		{name: "blank"}, {name: "whitespace", url: "  "}, {name: "configured", url: "http://localhost:8188", enabled: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := testConfig()
			cfg.ComfyUIURL = test.url
			cfg.ComfyUIGenerationTimeout = 2 * time.Minute
			reg := newTestRegistry(t, cfg)
			count := 0
			for _, tool := range reg.LLMTools() {
				if tool.Function.Name == imagegenerate.Name {
					count++
				}
			}
			if (count == 1) != test.enabled || count > 1 || reg.HasHandler(imagegenerate.Name) != test.enabled {
				t.Fatalf("image_generate advertised %d times, handler=%t", count, reg.HasHandler(imagegenerate.Name))
			}
			reserved := false
			for _, loaded := range reg.Names() {
				reserved = reserved || loaded == imagegenerate.Name
			}
			if !reserved {
				t.Fatal("image_generate is not reserved")
			}
			for _, legacy := range []string{"comfyui.text_to_image", "comfyui.image_to_image"} {
				if _, shown := visibleTestTool(reg, legacy); shown || reg.HasHandler(legacy) {
					t.Fatalf("legacy image tool available: %s", legacy)
				}
				for _, loaded := range reg.Names() {
					if loaded == legacy {
						t.Fatalf("legacy image tool reserved: %s", legacy)
					}
				}
			}
			if test.enabled {
				policy, ok := reg.Policy(imagegenerate.Name)
				if !ok || policy.History.Mode != governance.HistoryFull || !policy.History.SearchResult || policy.NormalizeArgs == nil {
					t.Fatalf("image_generate policy=%+v", policy)
				}
			}
		})
	}
}

func TestRegisterImageGenerateSchema(t *testing.T) {
	cfg := testConfig()
	cfg.ComfyUIURL = "http://localhost:8188"
	cfg.ComfyUIGenerationTimeout = 2 * time.Minute
	reg := newTestRegistry(t, cfg)
	tool, ok := visibleTestTool(reg, imagegenerate.Name)
	if !ok {
		t.Fatal("missing image_generate")
	}
	schema := tool.Function.Parameters
	if len(schema.Properties) != 3 || len(schema.Required) != 1 || schema.Required[0] != "prompt" || schema.AdditionalProperties != nil {
		t.Fatalf("image_generate schema=%+v", schema)
	}
	prompt := schema.Properties["prompt"]
	if prompt.Type != "string" || prompt.MinLength != nil || prompt.MaxLength != nil {
		t.Fatalf("prompt schema=%+v", prompt)
	}
	if ratio := schema.Properties["aspect_ratio"]; ratio.Type != "string" || ratio.Default != "landscape" || !reflect.DeepEqual(ratio.Enum, []string{"landscape", "square", "portrait"}) {
		t.Fatalf("aspect_ratio schema=%+v", ratio)
	}
	if source := schema.Properties["image_url"]; source.Type != "string" {
		t.Fatalf("image_url schema=%+v", source)
	}
}

func TestImageGenerateFingerprintScope(t *testing.T) {
	cfg := testConfig()
	cfg.ComfyUIURL = "http://localhost:8188"
	cfg.ComfyUIGenerationTimeout = 2 * time.Minute
	reg := newTestRegistry(t, cfg)
	name := imagegenerate.Name
	policy, ok := reg.Policy(name)
	if !ok || policy.NormalizeArgs == nil {
		t.Fatalf("missing image_generate normalize policy: %+v", policy)
	}
	fingerprint := func(args map[string]interface{}) string {
		t.Helper()
		got, err := governance.Fingerprint(name, args, policy.NormalizeArgs)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	base := fingerprint(map[string]interface{}{"prompt": "a blue car"})
	if fingerprint(map[string]interface{}{"prompt": " a  blue car ", "aspect_ratio": "landscape"}) != base {
		t.Fatal("default aspect ratio or prompt whitespace changed fingerprint")
	}
	if fingerprint(map[string]interface{}{"prompt": "a blue car", "aspect_ratio": "square"}) == base {
		t.Fatal("different aspect ratio shares fingerprint")
	}
	if fingerprint(map[string]interface{}{"prompt": "a blue car", "image_url": "current-1"}) == base {
		t.Fatal("image source shares text-to-image fingerprint")
	}
	if fingerprint(map[string]interface{}{"prompt": "a blue car", "image_url": "current-2"}) == fingerprint(map[string]interface{}{"prompt": "a blue car", "image_url": "current-1"}) {
		t.Fatal("different image sources share fingerprint")
	}
}

func TestRegisterBrowserProviderMatrix(t *testing.T) {
	browserNames := toolbrowser.Names()
	if len(browserNames) != 6 {
		t.Fatalf("browser tools = %d, want 6", len(browserNames))
	}
	if got := len(toolbrowser.VaultNames()); got != 6 {
		t.Fatalf("vault tools = %d, want 6", got)
	}
	tests := []struct {
		name      string
		cfg       *config.Config
		wantShown bool
	}{
		{name: "neither", cfg: &config.Config{}, wantShown: false},
		{name: "whitespace", cfg: &config.Config{BrowserEndpointURL: "  ", BrowserLaunchCommand: "\t"}, wantShown: false},
		{name: "endpoint", cfg: &config.Config{BrowserEndpointURL: "http://127.0.0.1:9222"}, wantShown: true},
		{name: "launch", cfg: &config.Config{BrowserLaunchCommand: "chromium"}, wantShown: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cfg := testConfig()
			cfg.BrowserEndpointURL = test.cfg.BrowserEndpointURL
			cfg.BrowserLaunchCommand = test.cfg.BrowserLaunchCommand
			reg := newTestRegistry(t, cfg)
			for _, toolName := range append(append([]string{}, browserNames...), toolbrowser.VaultNames()...) {
				_, shown := visibleTestTool(reg, toolName)
				if shown != test.wantShown || reg.HasHandler(toolName) != test.wantShown {
					t.Fatalf("%s shown=%t handler=%t", toolName, shown, reg.HasHandler(toolName))
				}
				reserved := false
				for _, name := range reg.Names() {
					reserved = reserved || name == toolName
				}
				if !reserved {
					t.Fatalf("%s name was not reserved", toolName)
				}
			}
			if test.wantShown {
				vaultPolicy, ok := reg.Policy(toolbrowser.VaultFillName)
				if !ok || vaultPolicy.History.Mode != governance.HistoryFull || !vaultPolicy.History.SearchResult || vaultPolicy.NormalizeArgs == nil {
					t.Fatalf("browser_vault_fill policy = %+v", vaultPolicy.History)
				}
				visionPolicy, ok := reg.Policy(toolbrowser.VisionName)
				if !ok || visionPolicy.History.Mode != governance.HistoryFull || !visionPolicy.History.SearchResult {
					t.Fatalf("browser_vision history policy = %+v", visionPolicy.History)
				}
				navigatePolicy, ok := reg.Policy(toolbrowser.NavigateName)
				if !ok || !navigatePolicy.History.SearchResult || navigatePolicy.NormalizeArgs == nil {
					t.Fatalf("browser_navigate policy = %+v", navigatePolicy)
				}
			}
		})
	}
}

func TestBrowserFingerprintsHashPayloadText(t *testing.T) {
	cfg := testConfig()
	cfg.BrowserEndpointURL = "http://127.0.0.1:9222"
	reg := newTestRegistry(t, cfg)
	typePolicy, ok := reg.Policy(toolbrowser.ActName)
	if !ok || typePolicy.NormalizeArgs == nil {
		t.Fatal("missing browser_act normalize policy")
	}
	base, err := governance.Fingerprint(toolbrowser.ActName, map[string]interface{}{"action": "type", "ref": "@e3", "text": "hello"}, typePolicy.NormalizeArgs)
	if err != nil {
		t.Fatal(err)
	}
	same, err := governance.Fingerprint(toolbrowser.ActName, map[string]interface{}{"action": "type", "ref": " @e3 ", "text": "hello"}, typePolicy.NormalizeArgs)
	if err != nil || same != base {
		t.Fatal("ref whitespace changed fingerprint")
	}
	other, err := governance.Fingerprint(toolbrowser.ActName, map[string]interface{}{"action": "type", "ref": "@e3", "text": "different"}, typePolicy.NormalizeArgs)
	if err != nil || other == base {
		t.Fatal("different typed text shares fingerprint")
	}
	visionPolicy, ok := reg.Policy(toolbrowser.VisionName)
	if !ok || visionPolicy.NormalizeArgs == nil {
		t.Fatal("missing browser_vision normalize policy")
	}
	questioned, err := governance.Fingerprint(toolbrowser.VisionName, map[string]interface{}{"question": "what?", "annotate": true}, visionPolicy.NormalizeArgs)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := governance.Fingerprint(toolbrowser.VisionName, map[string]interface{}{"question": "what?"}, visionPolicy.NormalizeArgs)
	if err != nil || questioned == plain {
		t.Fatal("annotate did not change vision fingerprint")
	}
}

func TestBrowserSweepHookIsNoopWithoutSessions(t *testing.T) {
	cfg := testConfig()
	cfg.BrowserEndpointURL = "http://127.0.0.1:9222"
	reg := newTestRegistry(t, cfg)
	hook := BrowserSweepHook(reg, config.NewLogger(config.LevelError))
	counts, err := hook.Sweep(context.Background(), time.Now())
	if err != nil || counts.RemovedDirs != 0 {
		t.Fatalf("browser sweep = %+v %v", counts, err)
	}
	reg.Close()
}
