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
