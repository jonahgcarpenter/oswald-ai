package setup

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

func seedRoot(t *testing.T) string {
	t.Helper()
	parent := t.TempDir()
	if err := os.Chmod(parent, 0700); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(parent, config.OswaldHomeDir)
}

func TestSetupSeedsDefaultsWithPrivatePermissions(t *testing.T) {
	root := seedRoot(t)
	var stdout, stderr bytes.Buffer
	if code := Run(context.Background(), root, nil, strings.NewReader(""), &stdout, &stderr); code != exitOK {
		t.Fatalf("setup = %d, stderr=%s", code, stderr.String())
	}
	for _, tc := range []struct {
		name string
		mode os.FileMode
	}{
		{".", 0700},
		{"profiles", 0700},
		{"config.yaml", 0600},
		{".env", 0600},
		{"SOUL.md", 0600},
	} {
		info, err := os.Stat(filepath.Join(root, tc.name))
		if err != nil {
			t.Fatalf("stat %q: %v", tc.name, err)
		}
		if info.Mode().Perm() != tc.mode {
			t.Fatalf("%q mode = %v, want %v", tc.name, info.Mode().Perm(), tc.mode)
		}
	}
	for name, want := range map[string]string{"config.yaml": defaultConfig, ".env": defaultEnv, "SOUL.md": defaultSoul} {
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil || string(data) != want {
			t.Fatalf("%s content mismatch: %v", name, err)
		}
	}
	// The seeded root must load without credentials because disabled platforms
	// are pruned before interpolation.
	if _, err := config.LoadProfiles(root); err != nil {
		t.Fatalf("seeded configuration did not load: %v", err)
	}
}

func TestSetupIsIdempotentAndNeverOverwrites(t *testing.T) {
	root := seedRoot(t)
	var stdout, stderr bytes.Buffer
	if code := Run(context.Background(), root, nil, strings.NewReader(""), &stdout, &stderr); code != exitOK {
		t.Fatalf("first setup = %d", code)
	}
	edited := "providers: {}\n"
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte(edited), 0600); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	if code := Run(context.Background(), root, nil, strings.NewReader(""), &stdout, &stderr); code != exitOK {
		t.Fatalf("second setup = %d", code)
	}
	if !strings.Contains(stdout.String(), "kept") {
		t.Fatalf("second setup did not report kept files: %q", stdout.String())
	}
	data, err := os.ReadFile(filepath.Join(root, "config.yaml"))
	if err != nil || string(data) != edited {
		t.Fatal("setup overwrote operator content")
	}
}

func TestSetupWarnsOnInsecureExistingFile(t *testing.T) {
	root := seedRoot(t)
	var stdout, stderr bytes.Buffer
	if code := Run(context.Background(), root, nil, strings.NewReader(""), &stdout, &stderr); code != exitOK {
		t.Fatalf("seed = %d", code)
	}
	if err := os.Chmod(filepath.Join(root, ".env"), 0644); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := Run(context.Background(), root, nil, strings.NewReader(""), &stdout, &stderr); code != exitOK {
		t.Fatalf("re-seed = %d", code)
	}
	if !strings.Contains(stdout.String(), "repaired") {
		t.Fatalf("missing repaired report: %q", stdout.String())
	}
	if info, err := os.Stat(filepath.Join(root, ".env")); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf(".env not healed: %v %v", info, err)
	}
}

func TestSetupRejectsSymlinkedRoot(t *testing.T) {
	parent := t.TempDir()
	target := filepath.Join(parent, "target")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(parent, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := Run(context.Background(), link, nil, strings.NewReader(""), &stdout, &stderr); code != exitError {
		t.Fatalf("symlinked root = %d, want error", code)
	}
	if _, err := os.Stat(filepath.Join(target, "config.yaml")); !os.IsNotExist(err) {
		t.Fatal("setup wrote through a symlinked root")
	}
}

func TestHelpPage(t *testing.T) {
	for _, args := range [][]string{{"help"}, {"-h"}, {"--help"}} {
		var stdout, stderr bytes.Buffer
		if code := Run(context.Background(), t.TempDir(), args, strings.NewReader(""), &stdout, &stderr); code != exitOK {
			t.Fatalf("setup %v = %d, want exit 0", args, code)
		} else if out := stdout.String(); !strings.Contains(out, "usage: oswald setup") {
			t.Fatalf("setup %v missing usage: %q", args, out)
		}
	}
}

func TestSetupInteractiveWritesValidatedConfigAndPrivateEnv(t *testing.T) {
	root := seedRoot(t)
	input := strings.Join([]string{
		"http://127.0.0.1:9999/v1",
		"provider-secret-0123456789",
		"example/model",
		"api-secret-0123456789",
		"discord-secret-0123456789",
		"http://127.0.0.1:1234",
		"bluebubbles-secret-0123456789",
	}, "\n") + "\n"
	var stdout, stderr bytes.Buffer
	if code := Run(context.Background(), root, []string{"--interactive"}, strings.NewReader(input), &stdout, &stderr); code != exitOK {
		t.Fatalf("interactive setup = %d, stderr=%s", code, stderr.String())
	}
	if strings.Contains(stdout.String(), "provider-secret-0123456789") || strings.Contains(stdout.String(), "api-secret-0123456789") || strings.Contains(stdout.String(), "discord-secret-0123456789") || strings.Contains(stdout.String(), "bluebubbles-secret-0123456789") {
		t.Fatalf("setup output leaked secrets: %q", stdout.String())
	}
	configData, err := os.ReadFile(filepath.Join(root, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	configText := string(configData)
	if !strings.Contains(configText, `api: "http://127.0.0.1:9999/v1"`) || !strings.Contains(configText, `default: "example/model"`) ||
		!strings.Contains(configText, "key: ${PROVIDER_API_KEY}") || !strings.Contains(configText, "key: ${OPENAI_API_KEY}") ||
		!strings.Contains(configText, "  discord:\n    enabled: true") || !strings.Contains(configText, "  bluebubbles:\n    enabled: true") ||
		!strings.Contains(configText, `server_url: "http://127.0.0.1:1234"`) {
		t.Fatalf("guided config missing expected values:\n%s", configText)
	}
	envData, err := os.ReadFile(filepath.Join(root, ".env"))
	if err != nil {
		t.Fatal(err)
	}
	envText := string(envData)
	for _, secret := range []string{`PROVIDER_API_KEY="provider-secret-0123456789"`, `OPENAI_API_KEY="api-secret-0123456789"`, `DISCORD_TOKEN="discord-secret-0123456789"`, `BLUEBUBBLES_PASSWORD="bluebubbles-secret-0123456789"`} {
		if !strings.Contains(envText, secret) {
			t.Fatalf("guided env missing %q:\n%s", secret, envText)
		}
	}
	for _, name := range []string{"config.yaml", ".env", "SOUL.md"} {
		info, err := os.Stat(filepath.Join(root, name))
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("%s mode=%v err=%v", name, info, err)
		}
	}
	if _, err := config.LoadProfiles(root); err != nil {
		t.Fatalf("guided setup did not validate: %v", err)
	}
}

func TestSetupInteractiveNeverOverwritesExistingConfig(t *testing.T) {
	root := seedRoot(t)
	if code := Run(context.Background(), root, nil, strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{}); code != exitOK {
		t.Fatalf("seed = %d", code)
	}
	edited := "providers: {}\n"
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte(edited), 0600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := Run(context.Background(), root, []string{"--interactive"}, strings.NewReader(""), &stdout, &stderr); code != exitError {
		t.Fatalf("interactive over existing config = %d", code)
	}
	data, err := os.ReadFile(filepath.Join(root, "config.yaml"))
	if err != nil || string(data) != edited {
		t.Fatalf("existing config overwritten: %q err=%v", data, err)
	}
}

func TestSetupFromEnvBootstrap(t *testing.T) {
	root := seedRoot(t)
	for _, name := range []string{envSetupProviderURL, envSetupProviderKey, envSetupModel, envSetupAPIKey, envSetupDiscordToken, envSetupBlueBubblesURL, envSetupBlueBubblesPass} {
		t.Setenv(name, "")
	}
	t.Setenv(envSetupProviderURL, "http://127.0.0.1:9998/v1")
	t.Setenv(envSetupProviderKey, "provider-secret-0123456789")
	t.Setenv(envSetupModel, "example/bootstrap-model")
	t.Setenv(envSetupAPIKey, "api-secret-0123456789")
	var stdout, stderr bytes.Buffer
	if code := Run(context.Background(), root, []string{"--from-env"}, strings.NewReader(""), &stdout, &stderr); code != exitOK {
		t.Fatalf("env bootstrap = %d, stderr=%s", code, stderr.String())
	}
	if strings.Contains(stdout.String(), "provider-secret-0123456789") || strings.Contains(stdout.String(), "api-secret-0123456789") {
		t.Fatalf("bootstrap output leaked secrets: %q", stdout.String())
	}
	if _, err := config.LoadProfiles(root); err != nil {
		t.Fatalf("bootstrap config did not validate: %v", err)
	}
	configData, _ := os.ReadFile(filepath.Join(root, "config.yaml"))
	if !strings.Contains(string(configData), `default: "example/bootstrap-model"`) || !strings.Contains(string(configData), "  discord:\n    enabled: false") {
		t.Fatalf("bootstrap config wrong:\n%s", configData)
	}
	envData, _ := os.ReadFile(filepath.Join(root, ".env"))
	if !strings.Contains(string(envData), `PROVIDER_API_KEY="provider-secret-0123456789"`) || !strings.Contains(string(envData), `OPENAI_API_KEY="api-secret-0123456789"`) {
		t.Fatalf("bootstrap env wrong:\n%s", envData)
	}
}

func TestSetupFromEnvFailsClosedOnPartialInput(t *testing.T) {
	for _, tc := range []struct {
		name   string
		url    string
		model  string
		bbURL  string
		bbPass string
	}{
		{name: "missing model", url: "http://127.0.0.1:9998/v1"},
		{name: "missing url", model: "example/model"},
		{name: "bluebubbles without password", url: "http://127.0.0.1:9998/v1", model: "example/model", bbURL: "http://127.0.0.1:1234"},
		{name: "bluebubbles password without url", url: "http://127.0.0.1:9998/v1", model: "example/model", bbPass: "secret"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := seedRoot(t)
			for _, name := range []string{envSetupProviderURL, envSetupProviderKey, envSetupModel, envSetupAPIKey, envSetupDiscordToken, envSetupBlueBubblesURL, envSetupBlueBubblesPass} {
				t.Setenv(name, "")
			}
			t.Setenv(envSetupProviderURL, tc.url)
			t.Setenv(envSetupModel, tc.model)
			t.Setenv(envSetupBlueBubblesURL, tc.bbURL)
			t.Setenv(envSetupBlueBubblesPass, tc.bbPass)
			var stdout, stderr bytes.Buffer
			if code := Run(context.Background(), root, []string{"--from-env"}, strings.NewReader(""), &stdout, &stderr); code != exitError {
				t.Fatalf("partial bootstrap = %d, want error", code)
			}
			for _, name := range []string{"config.yaml", ".env"} {
				if _, err := os.Stat(filepath.Join(root, name)); !os.IsNotExist(err) {
					t.Fatalf("partial bootstrap wrote %s: %v", name, err)
				}
			}
		})
	}
}
