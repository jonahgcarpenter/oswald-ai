package config

import (
	"slices"
	"strings"
	"testing"
)

func TestDiscordReactionOnCompleteDefaultsAndProfileOverride(t *testing.T) {
	root := profileConfigFixture(t, toolDisplayFixture)
	cfg, err := LoadProfiles(root)
	if err != nil {
		t.Fatalf("load default: %v", err)
	}
	if cfg.DiscordReactionOnComplete {
		t.Fatal("reaction_on_complete must default false")
	}
	writeProfileConfig(t, root, "alice", "platforms:\n  discord:\n    reaction_on_complete: true\n")
	cfg, err = LoadProfiles(root)
	if err != nil {
		t.Fatalf("load profile override: %v", err)
	}
	if cfg.Profiles["alice"] == nil || !cfg.Profiles["alice"].DiscordReactionOnComplete {
		t.Fatalf("alice reaction_on_complete = %+v", cfg.Profiles["alice"])
	}
	root = profileConfigFixture(t, strings.Replace(toolDisplayFixture, "    enabled: true\n    extra:\n      token:", "    enabled: true\n    reaction_on_complete: true\n    extra:\n      token:", 1))
	writeProfileConfig(t, root, "alice", "platforms:\n  discord:\n    reaction_on_complete: false\n")
	cfg, err = LoadProfiles(root)
	if err != nil {
		t.Fatalf("load global + profile override: %v", err)
	}
	if !cfg.DiscordReactionOnComplete || cfg.Profiles["alice"].DiscordReactionOnComplete {
		t.Fatalf("global=%t alice=%t", cfg.DiscordReactionOnComplete, cfg.Profiles["alice"].DiscordReactionOnComplete)
	}
}

func TestDiscordReactionOnCompleteValidation(t *testing.T) {
	root := profileConfigFixture(t, strings.Replace(toolDisplayFixture, "platforms:\n  api:", "platforms:\n  bluebubbles:\n    enabled: false\n    reaction_on_complete: true\n  api:", 1))
	if _, err := LoadProfiles(root); err == nil {
		t.Fatal("bluebubbles reaction_on_complete accepted")
	}
	root = profileConfigFixture(t, toolDisplayFixture)
	writeProfileConfig(t, root, "alice", "platforms:\n  bluebubbles:\n    reaction_on_complete: true\n")
	if _, err := LoadProfiles(root); err == nil {
		t.Fatal("bluebubbles profile reaction_on_complete accepted")
	}
}

func TestClassifyReloadDiscordReactionOnCompleteIsHot(t *testing.T) {
	old := &Config{
		DiscordReactionOnComplete: false,
		Profiles: map[string]*Config{
			"alice": {DiscordReactionOnComplete: false},
		},
	}
	next := &Config{
		DiscordReactionOnComplete: true,
		Profiles: map[string]*Config{
			"alice": {DiscordReactionOnComplete: false},
		},
	}
	hot, classes := ClassifyReload(old, next)
	if !hot || !slices.Equal(classes, []string{"reaction_on_complete"}) {
		t.Fatalf("global change hot=%t classes=%v", hot, classes)
	}
	old = next
	next = &Config{
		DiscordReactionOnComplete: true,
		Profiles: map[string]*Config{
			"alice": {DiscordReactionOnComplete: true},
		},
	}
	hot, classes = ClassifyReload(old, next)
	if !hot || !slices.Equal(classes, []string{"reaction_on_complete"}) {
		t.Fatalf("profile change hot=%t classes=%v", hot, classes)
	}
}
