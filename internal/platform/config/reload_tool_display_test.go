package config

import (
	"slices"
	"testing"
)

func TestClassifyReloadDiscordToolDisplayIsHot(t *testing.T) {
	old := &Config{
		DiscordToolDisplay: DiscordToolDisplayFull,
		Profiles: map[string]*Config{
			"alice": {DiscordToolDisplay: DiscordToolDisplayFull},
		},
	}
	next := &Config{
		DiscordToolDisplay: DiscordToolDisplayMinimal,
		Profiles: map[string]*Config{
			"alice": {DiscordToolDisplay: DiscordToolDisplayFull},
		},
	}
	hot, classes := ClassifyReload(old, next)
	if !hot || !slices.Equal(classes, []string{"tool_display"}) {
		t.Fatalf("global change hot=%t classes=%v", hot, classes)
	}
	old = next
	next = &Config{
		DiscordToolDisplay: DiscordToolDisplayMinimal,
		Profiles: map[string]*Config{
			"alice": {DiscordToolDisplay: DiscordToolDisplayMinimal},
		},
	}
	hot, classes = ClassifyReload(old, next)
	if !hot || !slices.Equal(classes, []string{"tool_display"}) {
		t.Fatalf("profile change hot=%t classes=%v", hot, classes)
	}
}
