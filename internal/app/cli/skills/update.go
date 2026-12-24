package skills

import (
	"context"
	"fmt"
	"io"
	"strings"

	skillpkg "github.com/jonahgcarpenter/oswald-ai/internal/skills"
)

// updateCmd refreshes managed git skill installs. With no target it updates
// every managed remote skill in the profile; a canonical name (or
// group/name) updates one, and --group widens to one category directory.
// Local and unmanaged skills are skipped in batch mode and remain refused in
// single mode. Pinned installs need an explicit --ref and single selection.
func updateCmd(ctx context.Context, root, flagProfile string, rest []string, stdout, stderr io.Writer) int {
	var names []string
	var ref, group string
	force := false
	for i := 0; i < len(rest); i++ {
		token := rest[i]
		switch {
		case token == "--force":
			force = true
		case token == "--ref" && i+1 < len(rest):
			i++
			ref = rest[i]
		case strings.HasPrefix(token, "--ref="):
			ref = strings.TrimPrefix(token, "--ref=")
		case token == "--group" && i+1 < len(rest):
			i++
			group = rest[i]
		case strings.HasPrefix(token, "--group="):
			group = strings.TrimPrefix(token, "--group=")
		case strings.HasPrefix(token, "-"):
			fmt.Fprintln(stderr, updateUsage)
			return exitUsage
		default:
			names = append(names, token)
		}
	}
	if len(names) > 1 || (len(names) == 1 && group != "") || (ref != "" && (len(names) == 0 || group != "")) {
		fmt.Fprintln(stderr, updateUsage)
		return exitUsage
	}
	if group != "" {
		if _, err := skillpkg.ValidateInstallGroup(group); err != nil {
			fmt.Fprintf(stderr, "oswald: %v\n", err)
			return exitError
		}
	}
	_, profileRoot, err := resolveScope(root, flagProfile, true)
	if err != nil {
		reportSkillsError(stderr, err)
		return exitError
	}
	if len(names) == 1 {
		result, err := skillpkg.UpdateSkill(ctx, profileRoot, names[0], ref, force)
		if err != nil {
			fmt.Fprintf(stderr, "oswald: %v\n", err)
			return exitError
		}
		verb := "already up to date"
		if !result.UpToDate {
			verb = "updated"
		}
		fmt.Fprintf(stdout, "%s %s (%s)\n", verb, result.Name, pinDesc(result.Pinned, result.Revision))
		return exitOK
	}
	outcomes := skillpkg.UpdateManagedSkills(ctx, profileRoot, group, force)
	updated, upToDate, skipped, failed := 0, 0, 0, 0
	for _, outcome := range outcomes {
		name := outcome.Name
		if outcome.Group != "" {
			name = outcome.Group + "/" + name
		}
		switch outcome.Status {
		case skillpkg.UpdateStatusUpdated:
			updated++
			fmt.Fprintf(stdout, "updated %s (%s)\n", name, pinDesc(outcome.Pinned, outcome.Revision))
		case skillpkg.UpdateStatusUpToDate:
			upToDate++
			fmt.Fprintf(stdout, "already up to date %s (%s)\n", name, pinDesc(outcome.Pinned, outcome.Revision))
		case skillpkg.UpdateStatusSkipped:
			skipped++
			fmt.Fprintf(stdout, "skipped %s (%s)\n", name, outcome.Reason)
		default:
			failed++
			if outcome.Err != nil {
				fmt.Fprintf(stderr, "failed %s: %v\n", name, outcome.Err)
			} else {
				fmt.Fprintf(stderr, "failed %s\n", name)
			}
		}
	}
	if len(outcomes) == 0 {
		fmt.Fprintln(stdout, "no skills")
		return exitOK
	}
	fmt.Fprintf(stdout, "summary: %d updated, %d up to date, %d skipped, %d failed\n", updated, upToDate, skipped, failed)
	if failed > 0 {
		return exitError
	}
	return exitOK
}

func pinDesc(pinned bool, revision string) string {
	if pinned {
		return "pinned@" + shortSHA(revision)
	}
	if revision != "" {
		return "at " + shortSHA(revision)
	}
	return "unpinned"
}
