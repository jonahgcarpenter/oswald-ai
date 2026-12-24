package config

import "strings"

// DiscordToolDisplay controls how much tool detail Discord streaming
// statuses expose in the progress placeholder.
type DiscordToolDisplay string

const (
	DiscordToolDisplayMinimal DiscordToolDisplay = "minimal"
	DiscordToolDisplayFull    DiscordToolDisplay = "full"
	DefaultDiscordToolDisplay                    = DiscordToolDisplayFull
)

// ParseDiscordToolDisplay validates one configured display mode.
func ParseDiscordToolDisplay(value string) (DiscordToolDisplay, bool) {
	switch DiscordToolDisplay(strings.TrimSpace(value)) {
	case DiscordToolDisplayMinimal:
		return DiscordToolDisplayMinimal, true
	case DiscordToolDisplayFull:
		return DiscordToolDisplayFull, true
	default:
		return "", false
	}
}

func applyProfileToolDisplay(cfg *Config, platforms map[string]platformYAML) error {
	settings, ok := platforms["discord"]
	if !ok || settings.ToolDisplay == nil {
		return nil
	}
	mode, ok := ParseDiscordToolDisplay(*settings.ToolDisplay)
	if !ok {
		return configErr("config_value_invalid", "platforms.discord.tool_display")
	}
	cfg.DiscordToolDisplay = mode
	return nil
}
