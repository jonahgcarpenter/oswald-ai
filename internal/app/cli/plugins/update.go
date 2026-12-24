package plugins

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"

	plugins "github.com/jonahgcarpenter/oswald-ai/internal/plugins"
)

// updateCmd refreshes managed git plugin installs. With no target it updates
// every managed remote plugin in the profile; a single name updates one.
// Local, unmanaged, and pinned installs are skipped in batch mode; pinned
// installs need an explicit --ref and single selection.
func updateCmd(ctx context.Context, root, flagProfile string, rest []string, stdout, stderr io.Writer) int {
	var names []string
	var ref string
	for i := 0; i < len(rest); i++ {
		token := rest[i]
		switch {
		case token == "--ref" && i+1 < len(rest):
			i++
			ref = rest[i]
		case strings.HasPrefix(token, "--ref="):
			ref = strings.TrimPrefix(token, "--ref=")
		case strings.HasPrefix(token, "-"):
			fmt.Fprintln(stderr, updateUsage)
			return exitUsage
		default:
			names = append(names, token)
		}
	}
	if len(names) > 1 || (len(names) == 0 && ref != "") {
		fmt.Fprintln(stderr, updateUsage)
		return exitUsage
	}
	_, _, profileRoot, err := resolveScope(root, flagProfile, true)
	if err != nil {
		reportPluginsError(stderr, err)
		return exitError
	}
	if len(names) == 1 {
		key := strings.ToLower(strings.TrimSpace(names[0]))
		if !plugins.ValidPluginKey(key) {
			fmt.Fprintf(stderr, "oswald: invalid plugin name %q\n", names[0])
			return exitUsage
		}
		result, err := plugins.UpdateFromURL(ctx, profileRoot, key, ref, nil)
		if err != nil {
			fmt.Fprintf(stderr, "oswald: %v\n", err)
			return exitError
		}
		if result.UpToDate {
			fmt.Fprintf(stdout, "already up to date %s (%s)\n", key, pluginPinDesc(result.Pinned, result.Revision))
			return exitOK
		}
		fmt.Fprintf(stdout, "updated %s (%s, restart required - run `oswald restart` to apply)\n", key, pluginPinDesc(result.Pinned, result.Revision))
		return exitOK
	}
	winners := plugins.ScanProfileWinners(profileRoot)
	keys := make([]string, 0, len(winners))
	for key := range winners {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	if len(keys) == 0 {
		fmt.Fprintln(stdout, "no plugins")
		return exitOK
	}
	updated, upToDate, skipped, failed := 0, 0, 0, 0
	for _, key := range keys {
		meta, err := plugins.ReadInstallMetadata(profileRoot, key)
		if err != nil {
			skipped++
			fmt.Fprintf(stdout, "skipped %s (unmanaged)\n", key)
			continue
		}
		if meta.Source != "git" {
			skipped++
			fmt.Fprintf(stdout, "skipped %s (local install)\n", key)
			continue
		}
		if meta.Pinned {
			skipped++
			fmt.Fprintf(stdout, "skipped %s (pinned)\n", key)
			continue
		}
		result, err := plugins.UpdateFromURL(ctx, profileRoot, key, "", nil)
		if err != nil {
			failed++
			fmt.Fprintf(stderr, "failed %s: %v\n", key, err)
			continue
		}
		if result.UpToDate {
			upToDate++
			fmt.Fprintf(stdout, "already up to date %s (%s)\n", key, pluginPinDesc(result.Pinned, result.Revision))
			continue
		}
		updated++
		fmt.Fprintf(stdout, "updated %s (%s, restart required - run `oswald restart` to apply)\n", key, pluginPinDesc(result.Pinned, result.Revision))
	}
	fmt.Fprintf(stdout, "summary: %d updated, %d up to date, %d skipped, %d failed\n", updated, upToDate, skipped, failed)
	if failed > 0 {
		return exitError
	}
	return exitOK
}

func pluginPinDesc(pinned bool, revision string) string {
	if pinned {
		return "pinned@" + shortSHA(revision)
	}
	if revision != "" {
		return "at " + shortSHA(revision)
	}
	return "unpinned"
}
