// Discord tool-display management for `oswald platforms`: per-profile
// overrides under platforms.discord.tool_display. Scope follows the same
// --profile / OSWALD_HOME fencing as other profile-scoped config commands.
package platforms

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/jonahgcarpenter/oswald-ai/internal/app/cli/help"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

const (
	toolDisplayUsage      = "usage: oswald platforms tool-display [--profile NAME] <show|set|unset> [minimal|full]"
	toolDisplayShowUsage  = "usage: oswald platforms tool-display show [--profile NAME]"
	toolDisplaySetUsage   = "usage: oswald platforms tool-display set <minimal|full> [--profile NAME]"
	toolDisplayUnsetUsage = "usage: oswald platforms tool-display unset [--profile NAME]"
)

type toolDisplayTarget struct {
	root    string
	profile string
	path    string
}

func resolveToolDisplayTarget(root, profile string, mutating bool) (*toolDisplayTarget, error) {
	var name string
	var err error
	if mutating {
		name, err = config.ResolveProfile(profile)
	} else {
		name, err = config.ResolveReadProfile(profile)
	}
	if err != nil {
		return nil, err
	}
	if mutating && name == "default" {
		if err := config.RequireDefaultScope(); err != nil {
			return nil, err
		}
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, errConfigRoot
	}
	configPath, err := config.ConfigPathForProfile(abs, name)
	if err != nil {
		return nil, err
	}
	return &toolDisplayTarget{root: abs, profile: name, path: configPath}, nil
}

func toolDisplayCmd(_ context.Context, root string, args []string, stdout, stderr io.Writer) int {
	profile, rest := splitOverrideProfile(args)
	if len(rest) == 0 {
		fmt.Fprintln(stderr, toolDisplayUsage)
		return exitUsage
	}
	switch rest[0] {
	case "show":
		if help.WantsHelp(rest[1:]) {
			fmt.Fprintln(stdout, toolDisplayShowUsage)
			return exitOK
		}
		if len(rest) != 1 {
			fmt.Fprintln(stderr, toolDisplayShowUsage)
			return exitUsage
		}
		target, err := resolveToolDisplayTarget(root, profile, false)
		if err != nil {
			fmt.Fprintf(stderr, "oswald: %v\n", err)
			return exitError
		}
		return toolDisplayShow(target, stdout, stderr)
	case "set":
		if help.WantsHelp(rest[1:]) {
			fmt.Fprintln(stdout, toolDisplaySetUsage)
			return exitOK
		}
		if len(rest) != 2 {
			fmt.Fprintln(stderr, toolDisplaySetUsage)
			return exitUsage
		}
		mode, ok := config.ParseDiscordToolDisplay(rest[1])
		if !ok {
			fmt.Fprintf(stderr, "oswald: unknown tool_display %q (want minimal or full)\n", rest[1])
			fmt.Fprintln(stderr, toolDisplaySetUsage)
			return exitUsage
		}
		target, err := resolveToolDisplayTarget(root, profile, true)
		if err != nil {
			fmt.Fprintf(stderr, "oswald: %v\n", err)
			return exitError
		}
		oldCfg, _ := config.Validate(target.root)
		if err := config.SetConfigValue(target.root, target.profile, []string{"platforms", "discord", "tool_display"}, string(mode)); err != nil {
			reportPlatformsError(stderr, err)
			return exitError
		}
		fmt.Fprintf(stdout, "set platforms.discord.tool_display%s (%s)\n", toolDisplayProfileSuffix(target.profile), effectForChange(target.root, oldCfg))
		return exitOK
	case "unset":
		if help.WantsHelp(rest[1:]) {
			fmt.Fprintln(stdout, toolDisplayUnsetUsage)
			return exitOK
		}
		if len(rest) != 1 {
			fmt.Fprintln(stderr, toolDisplayUnsetUsage)
			return exitUsage
		}
		target, err := resolveToolDisplayTarget(root, profile, true)
		if err != nil {
			fmt.Fprintf(stderr, "oswald: %v\n", err)
			return exitError
		}
		oldCfg, _ := config.Validate(target.root)
		if err := config.UnsetConfigValue(target.root, target.profile, []string{"platforms", "discord", "tool_display"}); err != nil {
			reportPlatformsError(stderr, err)
			return exitError
		}
		fmt.Fprintf(stdout, "unset platforms.discord.tool_display%s (%s)\n", toolDisplayProfileSuffix(target.profile), effectForChange(target.root, oldCfg))
		return exitOK
	case "help", "-h", "--help":
		fmt.Fprintln(stdout, toolDisplayUsage)
		return exitOK
	default:
		fmt.Fprintf(stderr, "oswald: unknown tool-display command %q\n", rest[0])
		fmt.Fprintln(stderr, toolDisplayUsage)
		return exitUsage
	}
}

func toolDisplayProfileSuffix(profile string) string {
	if profile == "" || profile == "default" {
		return ""
	}
	return " for profile " + profile
}

func toolDisplayShow(target *toolDisplayTarget, stdout, stderr io.Writer) int {
	out, err := config.ShowConfigFile(target.path, target.profile, []string{"platforms", "discord", "tool_display"})
	if err == nil {
		value := strings.TrimSpace(out)
		if value != "" && value != "{}" {
			fmt.Fprintf(stdout, "platforms.discord.tool_display: %s\n", value)
			return exitOK
		}
	}
	if err != nil && !strings.Contains(err.Error(), "unknown path") {
		reportPlatformsError(stderr, err)
		return exitError
	}
	cfg, err := config.Validate(target.root)
	if err != nil {
		reportPlatformsError(stderr, err)
		return exitError
	}
	effective := cfg.DiscordToolDisplay
	if target.profile != "default" {
		if profile := cfg.Profiles[target.profile]; profile != nil {
			effective = profile.DiscordToolDisplay
		}
	}
	if effective == "" {
		effective = config.DefaultDiscordToolDisplay
	}
	fmt.Fprintf(stdout, "platforms.discord.tool_display: unset (effective: %s)\n", effective)
	return exitOK
}
