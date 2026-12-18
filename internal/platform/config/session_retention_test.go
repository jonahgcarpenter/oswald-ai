package config

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestParseRetentionDuration(t *testing.T) {
	valid := map[string]time.Duration{
		"12h":   12 * time.Hour,
		"336h":  14 * 24 * time.Hour,
		"14d":   14 * 24 * time.Hour,
		"2w":    14 * 24 * time.Hour,
		"1.5d":  36 * time.Hour,
		"30m":   30 * time.Minute,
		" 14d ": 14 * 24 * time.Hour,
	}
	for raw, want := range valid {
		got, err := parseRetentionDuration(raw)
		if err != nil || got != want {
			t.Fatalf("parseRetentionDuration(%q) = %v err=%v, want %v", raw, got, err, want)
		}
	}
	for _, raw := range []string{"", "0", "0s", "-1h", "-2d", "d", "w", "14days", "nonsense", "1e999d"} {
		if _, err := parseRetentionDuration(raw); err == nil {
			t.Fatalf("parseRetentionDuration(%q) accepted invalid value", raw)
		}
	}
}

func TestSessionRetentionDefaultsAndProfileOverrides(t *testing.T) {
	root := profileConfigFixture(t, syntheticProfileConfig)
	cfg, err := LoadProfiles(root)
	if err != nil {
		t.Fatalf("default load: %v", err)
	}
	if cfg.SessionInactivity != 12*time.Hour || cfg.SessionPruneAfter != 14*24*time.Hour {
		t.Fatalf("root defaults = %v/%v, want 12h/14d", cfg.SessionInactivity, cfg.SessionPruneAfter)
	}
	if alice := cfg.Profiles["alice"]; alice == nil || alice.SessionInactivity != 12*time.Hour || alice.SessionPruneAfter != 14*24*time.Hour {
		t.Fatalf("alice defaults = %+v", alice)
	}

	rootText := syntheticProfileConfig + "session_retention:\n  inactivity: 6h\n  prune: 14d\n"
	root = profileConfigFixture(t, rootText)
	if err := os.WriteFile(filepath.Join(root, "profiles", "alice", "config.yaml"), []byte("session_retention:\n  prune: 7d\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadProfiles(root)
	if err != nil {
		t.Fatalf("override load: %v", err)
	}
	if cfg.SessionInactivity != 6*time.Hour || cfg.SessionPruneAfter != 14*24*time.Hour {
		t.Fatalf("root overrides = %v/%v, want 6h/14d", cfg.SessionInactivity, cfg.SessionPruneAfter)
	}
	alice := cfg.Profiles["alice"]
	if alice == nil || alice.SessionInactivity != 6*time.Hour || alice.SessionPruneAfter != 7*24*time.Hour {
		t.Fatalf("alice override = %+v, want inherited 6h inactivity and 7d prune", alice)
	}
}

func TestSessionRetentionRejectsInvalidDurations(t *testing.T) {
	for _, section := range []string{
		"session_retention:\n  inactivity: 0s\n",
		"session_retention:\n  inactivity: -1h\n",
		"session_retention:\n  inactivity: soon\n",
		"session_retention:\n  prune: 0s\n",
		"session_retention:\n  prune: -2d\n",
		"session_retention:\n  prune: 14days\n",
	} {
		t.Run(section, func(t *testing.T) {
			root := profileConfigFixture(t, syntheticProfileConfig+section)
			if _, err := LoadProfiles(root); err == nil {
				t.Fatal("invalid root session_retention accepted")
			}
		})
	}
	t.Run("profile override", func(t *testing.T) {
		root := profileConfigFixture(t, syntheticProfileConfig)
		if err := os.WriteFile(filepath.Join(root, "profiles", "alice", "config.yaml"), []byte("session_retention:\n  prune: -1h\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadProfiles(root); err == nil {
			t.Fatal("invalid profile session_retention accepted")
		}
	})
}

func TestClassifyReloadSessionRetention(t *testing.T) {
	root := profileConfigFixture(t, syntheticProfileConfig)
	base, err := LoadProfiles(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte(syntheticProfileConfig+"session_retention:\n  prune: 7d\n"), 0600); err != nil {
		t.Fatal(err)
	}
	next, err := LoadProfiles(root)
	if err != nil {
		t.Fatal(err)
	}
	hot, classes := ClassifyReload(base, next)
	if hot || !slices.Equal(classes, []string{"session_retention"}) {
		t.Fatalf("root retention diff = hot=%v classes=%v, want restart [session_retention]", hot, classes)
	}

	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte(syntheticProfileConfig), 0600); err != nil {
		t.Fatal(err)
	}
	profileBaseRoot := profileConfigFixture(t, syntheticProfileConfig)
	if err := os.WriteFile(filepath.Join(profileBaseRoot, "profiles", "alice", "config.yaml"), []byte("session_retention:\n  prune: 7d\n"), 0600); err != nil {
		t.Fatal(err)
	}
	profileBase, err := LoadProfiles(profileBaseRoot)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profileBaseRoot, "profiles", "alice", "config.yaml"), []byte("session_retention:\n  inactivity: 13h\n"), 0600); err != nil {
		t.Fatal(err)
	}
	profileNext, err := LoadProfiles(profileBaseRoot)
	if err != nil {
		t.Fatal(err)
	}
	hot, classes = ClassifyReload(profileBase, profileNext)
	if hot || !slices.Equal(classes, []string{"session_retention"}) {
		t.Fatalf("profile retention diff = hot=%v classes=%v, want restart [session_retention]", hot, classes)
	}
}
