package config

func applyProfileReactionOnComplete(cfg *Config, platforms map[string]platformYAML) {
	settings, ok := platforms["discord"]
	if !ok || settings.ReactionOnComplete == nil {
		return
	}
	cfg.DiscordReactionOnComplete = *settings.ReactionOnComplete
}
