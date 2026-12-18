// Package retention implements the `oswald retention` command group:
// explicit, operator-driven reads and writes of the session_retention
// section. All mutation goes through the mediated core (staged validation
// before write, last-known-good, atomic replace). Retention changes are
// restart-class because running stores own their configured windows.
package retention

import (
	"context"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/jonahgcarpenter/oswald-ai/internal/app/cli/help"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// Exit codes mirror the parent cli convention without importing it.
const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

// Leaf usage lines double as `--help` pages: `oswald retention <command>
// --help` prints the same text to stdout and exits 0 without resolving scope.
const (
	showUsage  = "usage: oswald retention show [--profile NAME]"
	setUsage   = "usage: oswald retention set [--inactivity DURATION | --prune DURATION] [--profile NAME]"
	unsetUsage = "usage: oswald retention unset inactivity|prune [--profile NAME]"
)

// Run dispatches the retention command group.
func Run(_ context.Context, root string, args []string, stdout, stderr io.Writer) int {
	profile, rest := splitProfile(args)
	if len(rest) == 0 {
		retentionUsage(stderr)
		return exitUsage
	}
	if help.WantsHelp(rest) {
		retentionUsage(stdout)
		return exitOK
	}
	if len(rest) >= 2 && help.WantsHelp(rest[1:]) {
		switch rest[0] {
		case "show":
			fmt.Fprintln(stdout, showUsage)
			return exitOK
		case "set":
			fmt.Fprintln(stdout, setUsage)
			return exitOK
		case "unset":
			fmt.Fprintln(stdout, unsetUsage)
			return exitOK
		}
	}
	target, err := resolveTarget(root, profile, rest[0] != "show")
	if err != nil {
		fmt.Fprintf(stderr, "oswald: %v\n", err)
		return exitError
	}
	switch rest[0] {
	case "show":
		if len(rest) != 1 {
			fmt.Fprintln(stderr, showUsage)
			return exitUsage
		}
		return show(target, stdout, stderr)
	case "set":
		return setCmd(target, rest[1:], stdout, stderr)
	case "unset":
		return unsetCmd(target, rest[1:], stdout, stderr)
	case "help", "-h", "--help":
		retentionUsage(stdout)
		return exitOK
	default:
		fmt.Fprintf(stderr, "oswald: unknown retention command %q\n", rest[0])
		retentionUsage(stderr)
		return exitUsage
	}
}

func retentionUsage(w io.Writer) {
	fmt.Fprintln(w, "usage: oswald retention [--profile NAME] <show|set|unset> [options]")
	fmt.Fprintln(w, "  show                       session_retention section (defaults if unset)")
	fmt.Fprintln(w, "  set --inactivity DURATION  set session_retention.inactivity (default 12h)")
	fmt.Fprintln(w, "  set --prune DURATION       set session_retention.prune (default 14d)")
	fmt.Fprintln(w, "  unset inactivity|prune     clear one leaf (profile clears back to inherit)")
	fmt.Fprintln(w, "Durations accept Go syntax plus d/w suffixes (for example 12h, 14d, 2w).")
}

type target struct {
	root    string
	profile string
	path    string
}

func resolveTarget(root, profile string, mutating bool) (*target, error) {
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
	path, err := config.ConfigPathForProfile(abs, name)
	if err != nil {
		return nil, err
	}
	return &target{root: abs, profile: name, path: path}, nil
}

func show(t *target, stdout, stderr io.Writer) int {
	out, err := config.ShowConfigFile(t.path, t.profile, []string{"session_retention"})
	// An absent or empty section is a valid state: defaults apply to the root
	// and a named profile inherits the root settings.
	if err == nil && strings.TrimSpace(out) != "{}" {
		fmt.Fprint(stdout, out)
		return exitOK
	}
	if err == nil || strings.Contains(err.Error(), "unknown path") {
		if t.profile == "default" {
			fmt.Fprintln(stdout, "session_retention: not configured (defaults: inactivity 12h, prune 14d)")
		} else {
			fmt.Fprintln(stdout, "session_retention: not configured (inherits root settings)")
		}
		return exitOK
	}
	fmt.Fprintf(stderr, "oswald: %v\n", err)
	return exitError
}

func setCmd(t *target, args []string, stdout, stderr io.Writer) int {
	sub := flag.NewFlagSet("retention set", flag.ContinueOnError)
	sub.SetOutput(stderr)
	inactivity := sub.String("inactivity", "", "session inactivity duration")
	prune := sub.String("prune", "", "ended-session prune duration")
	if err := sub.Parse(args); err != nil {
		return exitUsage
	}
	if sub.NArg() != 0 {
		fmt.Fprintln(stderr, setUsage)
		return exitUsage
	}
	set := 0
	for _, value := range []string{*inactivity, *prune} {
		if value != "" {
			set++
		}
	}
	if set != 1 {
		fmt.Fprintln(stderr, setUsage)
		return exitUsage
	}
	leaf, raw := "inactivity", strings.TrimSpace(*inactivity)
	if *prune != "" {
		leaf, raw = "prune", strings.TrimSpace(*prune)
	}
	if _, err := config.ParseRetentionDuration(raw); err != nil {
		fmt.Fprintf(stderr, "oswald: invalid --%s duration (want a positive duration like 12h, 14d, or 2w)\n", leaf)
		fmt.Fprintln(stderr, setUsage)
		return exitUsage
	}
	oldCfg, _ := config.Validate(t.root)
	if err := config.SetConfigValue(t.root, t.profile, []string{"session_retention", leaf}, raw); err != nil {
		reportRetentionError(stderr, err)
		return exitError
	}
	fmt.Fprintf(stdout, "set session_retention.%s (%s)\n", leaf, effectForChange(t.root, oldCfg))
	return exitOK
}

func unsetCmd(t *target, args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		fmt.Fprintln(stderr, unsetUsage)
		return exitUsage
	}
	leaf := args[0]
	switch leaf {
	case "inactivity", "prune":
	default:
		fmt.Fprintln(stderr, unsetUsage)
		return exitUsage
	}
	oldCfg, _ := config.Validate(t.root)
	if err := config.UnsetConfigValue(t.root, t.profile, []string{"session_retention", leaf}); err != nil {
		reportRetentionError(stderr, err)
		return exitError
	}
	fmt.Fprintf(stdout, "unset session_retention.%s (%s)\n", leaf, effectForChange(t.root, oldCfg))
	return exitOK
}

func effectForChange(root string, oldCfg *config.Config) string {
	if oldCfg != nil {
		if nextCfg, err := config.Validate(root); err == nil {
			if config.ReloadEffect(oldCfg, nextCfg) == "live" {
				return "applied live"
			}
		}
	}
	return "restart required - run `oswald restart` to apply"
}

// reportRetentionError prints a classified diagnostic without values.
func reportRetentionError(stderr io.Writer, err error) {
	if cerr, ok := config.AsConfigError(err); ok {
		location := cerr.Path
		if location == "" {
			location = cerr.Source
		}
		if location != "" {
			fmt.Fprintf(stderr, "oswald: invalid configuration: %s at %s\n", cerr.Code, location)
			return
		}
		fmt.Fprintf(stderr, "oswald: invalid configuration: %s\n", cerr.Code)
		return
	}
	fmt.Fprintf(stderr, "oswald: %v\n", err)
}

// splitProfile extracts --profile NAME / --profile=NAME in any position,
// returning the profile value and remaining args.
func splitProfile(args []string) (string, []string) {
	var rest []string
	profile := ""
	for i := 0; i < len(args); i++ {
		token := args[i]
		if token == "--profile" {
			if i+1 < len(args) {
				i++
				profile = args[i]
			}
			continue
		}
		if strings.HasPrefix(token, "--profile=") {
			profile = strings.TrimPrefix(token, "--profile=")
			continue
		}
		rest = append(rest, token)
	}
	return profile, rest
}
