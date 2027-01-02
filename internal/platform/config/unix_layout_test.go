package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/layout"
)

func TestUnixLayoutLoadsDefaultAsNamedProfile(t *testing.T) {
	t.Setenv("PROFILE_TEST_MODEL_KEY", "synthetic-process-credential")
	root := t.TempDir()
	// New layout global root is intentionally traversable (0711), not private.
	if err := os.Chmod(root, 0711); err != nil {
		t.Fatal(err)
	}
	if err := layout.WriteMarker(root, layout.Version); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte(syntheticProfileConfig), 0600); err != nil {
		t.Fatal(err)
	}
	defaultRoot := filepath.Join(root, "profiles", "default")
	if err := os.MkdirAll(defaultRoot, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(defaultRoot, "config.yaml"), []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(defaultRoot, ".env"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadProfiles(root)
	if err != nil {
		t.Fatal(err)
	}
	profile, ok := cfg.Profiles["default"]
	if !ok || profile.ProfileRoot != defaultRoot || profile.ProfileName != "default" {
		t.Fatalf("default profile = %+v ok=%v", profile, ok)
	}
}

func TestUnixLayoutProfilePathsAndAPIKeyInheritance(t *testing.T) {
	t.Setenv("PROFILE_TEST_MODEL_KEY", "synthetic-process-credential")
	root := t.TempDir()
	if err := os.Chmod(root, 0711); err != nil {
		t.Fatal(err)
	}
	if err := layout.WriteMarker(root, layout.Version); err != nil {
		t.Fatal(err)
	}
	global := syntheticProfileConfig + "api:\n  key: synthetic-default-api-key-123456\n"
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte(global), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".env"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"default", "alice"} {
		dir := filepath.Join(root, "profiles", name)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("{}\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".env"), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := LoadProfiles(root)
	if err != nil {
		t.Fatal(err)
	}
	defaultProfile := cfg.Profiles["default"]
	if defaultProfile == nil || defaultProfile.OpenAIAPIKey != "synthetic-default-api-key-123456" {
		t.Fatalf("default profile key = %+v", defaultProfile)
	}
	alice := cfg.Profiles["alice"]
	if alice == nil || alice.OpenAIAPIKey != "" {
		t.Fatalf("named profile inherited default api key: %+v", alice)
	}
	if cfg.OpenAIAPIKey != "" {
		t.Fatalf("root api key = %q, want empty in active layout", cfg.OpenAIAPIKey)
	}
	path, err := ConfigPathForProfile(root, "default")
	if err != nil || path != filepath.Join(root, "profiles", "default", "config.yaml") {
		t.Fatalf("default ConfigPathForProfile = %q err=%v", path, err)
	}
	envPath, err := EnvPathForProfile(root, "default")
	if err != nil || envPath != filepath.Join(root, "profiles", "default", ".env") {
		t.Fatalf("default EnvPathForProfile = %q err=%v", envPath, err)
	}
	globalPath, err := GlobalConfigPath(root)
	if err != nil || globalPath != filepath.Join(root, "config.yaml") {
		t.Fatalf("GlobalConfigPath = %q err=%v", globalPath, err)
	}
}
