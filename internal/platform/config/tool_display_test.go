package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const toolDisplayFixture = `providers:
  fake:
    api: "http://localhost:9999/v1"
    key: "${PROFILE_TEST_MODEL_KEY}"
model:
  provider: custom:fake
  default: fake/model
  context_length: 32768
gateway:
  multiplex_profiles: true
  profile_routes:
    - platform: discord
      user_id: "555000999"
      profile: alice
platforms:
  api:
    enabled: true
    extra:
      api_host: 127.0.0.1
      api_port: 12345
  discord:
    enabled: true
    extra:
      token: synthetic-discord-token
`

func TestDiscordToolDisplayDefaultsAndProfileOverride(t *testing.T) {
	root := profileConfigFixture(t, toolDisplayFixture)
	cfg, err := LoadProfiles(root)
	if err != nil {
		t.Fatalf("load default: %v", err)
	}
	if cfg.DiscordToolDisplay != DiscordToolDisplayFull {
		t.Fatalf("default tool_display = %q", cfg.DiscordToolDisplay)
	}
	writeProfileConfig(t, root, "alice", "platforms:\n  discord:\n    tool_display: minimal\n")
	cfg, err = LoadProfiles(root)
	if err != nil {
		t.Fatalf("load profile override: %v", err)
	}
	if cfg.Profiles["alice"] == nil || cfg.Profiles["alice"].DiscordToolDisplay != DiscordToolDisplayMinimal {
		t.Fatalf("alice tool_display = %+v", cfg.Profiles["alice"])
	}
	root = profileConfigFixture(t, strings.Replace(toolDisplayFixture, "    enabled: true\n    extra:\n      token:", "    enabled: true\n    tool_display: minimal\n    extra:\n      token:", 1))
	writeProfileConfig(t, root, "alice", "platforms:\n  discord:\n    tool_display: full\n")
	cfg, err = LoadProfiles(root)
	if err != nil {
		t.Fatalf("load global + profile override: %v", err)
	}
	if cfg.DiscordToolDisplay != DiscordToolDisplayMinimal || cfg.Profiles["alice"].DiscordToolDisplay != DiscordToolDisplayFull {
		t.Fatalf("global=%q alice=%q", cfg.DiscordToolDisplay, cfg.Profiles["alice"].DiscordToolDisplay)
	}
}

func TestDiscordToolDisplayValidation(t *testing.T) {
	tests := []struct {
		name   string
		modify func(string) string
		path   string
	}{
		{
			name: "invalid global",
			modify: func(text string) string {
				return strings.Replace(text, "    enabled: true\n    extra:\n      token:", "    enabled: true\n    tool_display: noisy\n    extra:\n      token:", 1)
			},
			path: "platforms.discord.tool_display",
		},
		{
			name: "bluebubbles unsupported",
			modify: func(text string) string {
				return strings.Replace(text, "platforms:\n  api:", "platforms:\n  bluebubbles:\n    enabled: false\n    tool_display: minimal\n  api:", 1)
			},
			path: "platforms.bluebubbles.tool_display",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := profileConfigFixture(t, tc.modify(toolDisplayFixture))
			_, err := LoadProfiles(root)
			cerr, ok := AsConfigError(err)
			if !ok || cerr.Path != tc.path {
				t.Fatalf("error=%v path=%q want %q", err, cerr.Path, tc.path)
			}
		})
	}
	root := profileConfigFixture(t, toolDisplayFixture)
	writeProfileConfig(t, root, "alice", "platforms:\n  discord:\n    tool_display: noisy\n")
	if _, err := LoadProfiles(root); err == nil {
		t.Fatal("invalid profile tool_display accepted")
	}
	writeProfileConfig(t, root, "alice", "platforms:\n  bluebubbles:\n    tool_display: minimal\n")
	if _, err := LoadProfiles(root); err == nil {
		t.Fatal("bluebubbles profile tool_display accepted")
	}
}

func TestDiscordToolDisplayProfileOverrideValidatesWithPlatformDisabled(t *testing.T) {
	root := profileConfigFixture(t, toolDisplayFixture)
	globalPath := filepath.Join(root, "config.yaml")
	data, err := os.ReadFile(globalPath)
	if err != nil {
		t.Fatal(err)
	}
	disabled := strings.Replace(string(data), "  discord:\n    enabled: true\n", "  discord:\n    enabled: false\n", 1)
	if err := os.WriteFile(globalPath, []byte(disabled), 0600); err != nil {
		t.Fatal(err)
	}
	writeProfileConfig(t, root, "alice", "platforms:\n  discord:\n    tool_display: minimal\n")
	cfg, err := LoadProfiles(root)
	if err != nil {
		t.Fatalf("disabled-platform profile override: %v", err)
	}
	if cfg.Profiles["alice"].DiscordToolDisplay != DiscordToolDisplayMinimal {
		t.Fatalf("override lost while global platform disabled: %+v", cfg.Profiles["alice"])
	}
}
