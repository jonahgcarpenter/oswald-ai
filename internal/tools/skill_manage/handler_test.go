package skill_manage

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/identity"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/requestctx"
	"github.com/jonahgcarpenter/oswald-ai/internal/skills"
	"github.com/jonahgcarpenter/oswald-ai/internal/workspace/process"
)

func skillContext() context.Context {
	return requestctx.WithPrincipal(context.Background(), identity.Principal{CanonicalUserID: "tester", Gateway: "discord", ExternalID: "remote", Assurance: identity.AssuranceDiscordGateway})
}

func seedManaged(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "skills", "review")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: review\ndescription: Review code\nrequired_env: [SYNTH_SKILL_VAR, OPENAI_API_KEY]\n---\n\nFollow the checklist.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestHandlerRequiresPrincipal(t *testing.T) {
	handler := NewHandler(t.TempDir())
	if _, err := handler(context.Background(), map[string]interface{}{"action": "list"}); err == nil {
		t.Fatal("expected principal error")
	}
}

func TestHandlerRejectsUnknownArgs(t *testing.T) {
	handler := NewHandler(seedManaged(t))
	if _, err := handler(skillContext(), map[string]interface{}{"action": "list", "bogus": true}); err == nil {
		t.Fatal("expected unknown argument error")
	}
	if _, err := handler(skillContext(), map[string]interface{}{"action": "dance"}); err == nil {
		t.Fatal("expected invalid action error")
	}
}

func TestListAndViewShapes(t *testing.T) {
	process.ClearEnvPassthrough()
	defer process.ClearEnvPassthrough()
	handler := NewHandler(seedManaged(t))
	result, err := handler(skillContext(), map[string]interface{}{"action": "list"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Content, "review") || !strings.Contains(result.Content, "Review code") {
		t.Fatalf("unexpected list content %q", result.Content)
	}
	viewed, err := handler(skillContext(), map[string]interface{}{"action": "view", "name": "review"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(viewed.Content, "Follow the checklist.") {
		t.Fatalf("unexpected view content %q", viewed.Content)
	}
	if !strings.Contains(viewed.Content, "1 requested variable(s) were refused") {
		t.Fatalf("expected refusal note: %q", viewed.Content)
	}
	if got := process.PassthroughNames(); len(got) != 1 || got[0] != "SYNTH_SKILL_VAR" {
		t.Fatalf("passthrough = %v", got)
	}
	if _, err := handler(skillContext(), map[string]interface{}{"action": "view", "name": "missing"}); err == nil {
		t.Fatal("expected unknown skill error")
	}
	if _, err := handler(skillContext(), map[string]interface{}{"action": "view"}); err == nil {
		t.Fatal("expected missing name error")
	}
}

func TestListEmpty(t *testing.T) {
	handler := NewHandler(t.TempDir())
	result, err := handler(skillContext(), map[string]interface{}{"action": "list"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Content, "no skills") {
		t.Fatalf("unexpected empty list %q", result.Content)
	}
}

func TestCreateAndUpdateThroughTool(t *testing.T) {
	root := t.TempDir()
	handler := NewHandler(root)
	if _, err := handler(skillContext(), map[string]interface{}{"action": "create", "name": "fresh", "description": "Fresh things", "content": "Step one."}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "skills", "fresh", "SKILL.md")); err != nil {
		t.Fatalf("skill file not created: %v", err)
	}
	// Direct file-tool writes are denied by the system group, but the tool
	// path bypasses workspace groups by design.
	if _, err := handler(skillContext(), map[string]interface{}{"action": "update", "name": "fresh", "old_text": "Step one.", "content": "Step one, then two."}); err != nil {
		t.Fatal(err)
	}
	viewed, err := handler(skillContext(), map[string]interface{}{"action": "view", "name": "fresh"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(viewed.Content, "then two") {
		t.Fatalf("unexpected updated content %q", viewed.Content)
	}
}

func TestCreateWithCategoryThroughTool(t *testing.T) {
	root := t.TempDir()
	handler := NewHandler(root)
	result, err := handler(skillContext(), map[string]interface{}{"action": "create", "name": "ship", "description": "Ship fast", "content": "Ship it.", "category": "code"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Content, `"ship"`) || !strings.Contains(result.Content, `"code"`) {
		t.Fatalf("unexpected create content %q", result.Content)
	}
	if _, err := os.Stat(filepath.Join(root, "skills", "code", "ship", "SKILL.md")); err != nil {
		t.Fatalf("categorized skill file missing: %v", err)
	}
	listed, err := handler(skillContext(), map[string]interface{}{"action": "list"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(listed.Content, "ship [code]") {
		t.Fatalf("list missing categorized skill %q", listed.Content)
	}
	if _, err := handler(skillContext(), map[string]interface{}{"action": "create", "name": "evil", "description": "Evil", "content": "Body.", "category": "../escape"}); err == nil {
		t.Fatal("expected traversal category to fail")
	}
}

func TestDefinitionContract(t *testing.T) {
	def := Definition()
	if def.Name != Name || def.Parameters.Type != "object" {
		t.Fatalf("unexpected definition: %+v", def)
	}
	if len(def.Parameters.Required) != 1 || def.Parameters.Required[0] != "action" {
		t.Fatalf("unexpected required: %v", def.Parameters.Required)
	}
	for _, key := range []string{"action", "name", "file_path", "description", "content", "old_text", "category"} {
		if _, ok := def.Parameters.Properties[key]; !ok {
			t.Fatalf("missing property %q", key)
		}
	}
}

func TestBundledPluginSkillsReadOnly(t *testing.T) {
	process.ClearEnvPassthrough()
	defer process.ClearEnvPassthrough()
	root := seedManaged(t)
	pluginDir := filepath.Join(t.TempDir(), "demo", "skills", "shipped")
	if err := os.MkdirAll(pluginDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "SKILL.md"), []byte("---\nname: shipped\ndescription: Bundled skill\n---\n\nBundled body.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	handler := NewHandlerWithPlugins(root, []skills.PluginRoot{{Key: "demo", Dir: filepath.Dir(pluginDir)}})
	listed, err := handler(skillContext(), map[string]interface{}{"action": "list"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(listed.Content, "demo/shipped") {
		t.Fatalf("list missing bundled skill %q", listed.Content)
	}
	viewed, err := handler(skillContext(), map[string]interface{}{"action": "view", "name": "demo/shipped"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(viewed.Content, "Bundled body.") {
		t.Fatalf("view missing bundled body %q", viewed.Content)
	}
	if _, err := handler(skillContext(), map[string]interface{}{"action": "update", "name": "demo/shipped", "old_text": "Bundled", "content": "Changed"}); err == nil {
		t.Fatal("plugin skill update accepted")
	} else if !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("wrong read-only error: %v", err)
	}
}

func TestBundledSkillViewCarriesRuntimeNote(t *testing.T) {
	process.ClearEnvPassthrough()
	defer process.ClearEnvPassthrough()
	root := seedManaged(t)
	pluginDir := filepath.Join(t.TempDir(), "demo", "skills", "shipped")
	if err := os.MkdirAll(pluginDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "SKILL.md"), []byte("---\nname: shipped\ndescription: Bundled skill\n---\n\nBundled body.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	skillsDir := filepath.Dir(pluginDir)
	handler := NewHandlerWithPlugins(root, []skills.PluginRoot{{Key: "demo", Dir: skillsDir}})
	viewed, err := handler(skillContext(), map[string]interface{}{"action": "view", "name": "demo/shipped"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Plugin runtime:",
		"bare name in terminal",
		"do not apply here",
	} {
		if !strings.Contains(viewed.Content, want) {
			t.Fatalf("runtime note missing %q:\n%s", want, viewed.Content)
		}
	}
	// Profile skills carry no runtime note.
	plain, err := handler(skillContext(), map[string]interface{}{"action": "view", "name": "review"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plain.Content, "Plugin runtime:") {
		t.Fatalf("profile skill gained a runtime note:\n%s", plain.Content)
	}
}

func TestBundledSkillFileViewOmitsRuntimeNote(t *testing.T) {
	process.ClearEnvPassthrough()
	defer process.ClearEnvPassthrough()
	root := seedManaged(t)
	pluginDir := filepath.Join(t.TempDir(), "demo", "skills", "shipped")
	if err := os.MkdirAll(filepath.Join(pluginDir, "scripts"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "SKILL.md"), []byte("---\nname: shipped\ndescription: Bundled skill\n---\n\nBundled body.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "scripts", "run.sh"), []byte("#!/bin/sh\necho hi\n"), 0644); err != nil {
		t.Fatal(err)
	}
	handler := NewHandlerWithPlugins(root, []skills.PluginRoot{{Key: "demo", Dir: filepath.Dir(pluginDir)}})
	viewed, err := handler(skillContext(), map[string]interface{}{"action": "view", "name": "demo/shipped", "file_path": "scripts/run.sh"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(viewed.Content, "Plugin runtime:") {
		t.Fatalf("file view gained a runtime note:\n%s", viewed.Content)
	}
	if !strings.Contains(viewed.Content, "echo hi") {
		t.Fatalf("file content missing:\n%s", viewed.Content)
	}
}

func TestSupportingFileActionsEndToEnd(t *testing.T) {
	process.ClearEnvPassthrough()
	defer process.ClearEnvPassthrough()
	root := seedManaged(t)
	handler := NewHandler(root)
	if _, err := handler(skillContext(), map[string]interface{}{
		"action": "create", "name": "review", "file_path": "references/api.md", "content": "# API\nUse v2.\n",
	}); err != nil {
		t.Fatalf("create file: %v", err)
	}
	viewed, err := handler(skillContext(), map[string]interface{}{
		"action": "view", "name": "review", "file_path": "references/api.md",
	})
	if err != nil || !strings.Contains(viewed.Content, "Use v2.") {
		t.Fatalf("view file = %+v %v", viewed, err)
	}
	if _, err := handler(skillContext(), map[string]interface{}{
		"action": "update", "name": "review", "file_path": "references/api.md", "old_text": "Use v2.", "content": "Use v3.",
	}); err != nil {
		t.Fatalf("update file: %v", err)
	}
	if _, err := handler(skillContext(), map[string]interface{}{
		"action": "remove", "name": "review", "file_path": "references/api.md",
	}); err != nil {
		t.Fatalf("remove file: %v", err)
	}
	if _, err := handler(skillContext(), map[string]interface{}{
		"action": "view", "name": "review", "file_path": "references/api.md",
	}); err == nil {
		t.Fatal("removed file still readable")
	}
	// SKILL.md itself is never removable here.
	if _, err := handler(skillContext(), map[string]interface{}{
		"action": "remove", "name": "review", "file_path": "SKILL.md",
	}); err == nil {
		t.Fatal("SKILL.md remove accepted")
	}
	// Plugin skills stay read-only for every write shape.
	pluginDir := filepath.Join(t.TempDir(), "demo", "skills", "shipped")
	if err := os.MkdirAll(pluginDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "SKILL.md"), []byte("---\nname: shipped\ndescription: Synthetic bundled skill\n---\n\nBundled body.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	bound := NewHandlerWithPlugins(root, []skills.PluginRoot{{Key: "demo", Dir: filepath.Dir(pluginDir)}})
	for _, args := range []map[string]interface{}{
		{"action": "create", "name": "demo/shipped", "file_path": "references/a.md", "content": "x"},
		{"action": "update", "name": "demo/shipped", "file_path": "references/a.md", "old_text": "x", "content": "y"},
		{"action": "remove", "name": "demo/shipped", "file_path": "references/a.md"},
		{"action": "remove", "name": "demo/shipped"},
	} {
		if _, err := bound(skillContext(), args); err == nil {
			t.Fatalf("plugin write accepted: %v", args["action"])
		} else if !strings.Contains(err.Error(), "read-only") {
			t.Fatalf("wrong read-only error: %v", err)
		}
	}
	// create with both category and file_path is contradictory.
	if _, err := handler(skillContext(), map[string]interface{}{
		"action": "create", "name": "review", "file_path": "references/b.md", "content": "x", "category": "code",
	}); err == nil {
		t.Fatal("category with file_path accepted")
	}
	// Unknown action still fails closed with the full verb list.
	if _, err := handler(skillContext(), map[string]interface{}{"action": "dance"}); err == nil {
		t.Fatal("unknown action accepted")
	} else if !strings.Contains(err.Error(), "remove") {
		t.Fatalf("action error missing remove: %v", err)
	}
}

func TestRemoveWholeSkillThroughTool(t *testing.T) {
	root := seedManaged(t)
	handler := NewHandler(root)
	if _, err := handler(skillContext(), map[string]interface{}{
		"action": "create", "name": "review", "file_path": "references/api.md", "content": "# API\nUse v2.\n",
	}); err != nil {
		t.Fatalf("create file: %v", err)
	}
	result, err := handler(skillContext(), map[string]interface{}{"action": "remove", "name": "review"})
	if err != nil {
		t.Fatalf("remove skill: %v", err)
	}
	if !strings.Contains(result.Content, `"review" removed`) {
		t.Fatalf("unexpected remove content %q", result.Content)
	}
	if _, err := os.Stat(filepath.Join(root, "skills", "review")); !os.IsNotExist(err) {
		t.Fatalf("skill dir still present: %v", err)
	}
	if _, err := handler(skillContext(), map[string]interface{}{"action": "view", "name": "review"}); err == nil {
		t.Fatal("removed skill still viewable")
	}
	listed, err := handler(skillContext(), map[string]interface{}{"action": "list"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(listed.Content, "review") {
		t.Fatalf("removed skill still listed: %q", listed.Content)
	}
}

func TestRemoveWholeSkillAmbiguousAndPlugin(t *testing.T) {
	root := seedManaged(t)
	handler := NewHandler(root)
	if _, err := handler(skillContext(), map[string]interface{}{"action": "remove", "name": "ghost"}); err == nil {
		t.Fatal("missing skill remove accepted")
	}
	pluginDir := filepath.Join(t.TempDir(), "demo", "skills", "shipped")
	if err := os.MkdirAll(pluginDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "SKILL.md"), []byte("---\nname: shipped\ndescription: Bundled skill\n---\n\nBundled body.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	bound := NewHandlerWithPlugins(root, []skills.PluginRoot{{Key: "demo", Dir: filepath.Dir(pluginDir)}})
	if _, err := bound(skillContext(), map[string]interface{}{"action": "remove", "name": "demo/shipped"}); err == nil {
		t.Fatal("plugin whole-skill remove accepted")
	} else if !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("wrong read-only error: %v", err)
	}
}
