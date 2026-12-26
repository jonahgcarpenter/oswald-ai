package patch

import (
	"context"
	"fmt"
	"strings"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/requestctx"
	"github.com/jonahgcarpenter/oswald-ai/internal/tools/governance"
	"github.com/jonahgcarpenter/oswald-ai/internal/workspace"
)

// NewPatchHandler returns targeted find-and-replace edits.
func NewPatchHandler(ws *workspace.Workspace) func(context.Context, map[string]interface{}) (governance.Result, error) {
	return func(ctx context.Context, args map[string]interface{}) (governance.Result, error) {
		if err := ctx.Err(); err != nil {
			return governance.Result{}, err
		}
		if ws == nil || ws.Root() == "" {
			return governance.Result{}, errWorkspaceDown
		}
		principal, ok := requestctx.PrincipalFromContext(ctx)
		if !ok || !principal.Authenticated() {
			return governance.Result{}, errAuthRequired
		}
		if err := rejectUnknown(args, "path", "old_string", "new_string", "replace_all"); err != nil {
			return governance.Result{}, err
		}
		rawPath, ok := stringArg(args, "path")
		if !ok || strings.TrimSpace(rawPath) == "" {
			return governance.Result{}, errPathRequired
		}
		oldString, ok := stringArg(args, "old_string")
		if !ok || oldString == "" {
			return governance.Result{}, errOldRequired
		}
		newString, ok := stringArg(args, "new_string")
		if !ok {
			return governance.Result{}, errNewType
		}
		if oldString == newString {
			return governance.Result{}, errNewDiffers
		}
		replaceAll, err := boolArg(args, "replace_all", false)
		if err != nil {
			return governance.Result{}, err
		}
		abs, _, err := ws.ResolveWrite(rawPath)
		if err != nil {
			if rel, group, ok := workspace.AsDeny(err); ok {
				return governance.Result{}, fmt.Errorf("%s: %w", workspace.DenyMessage(rel, group, true), errDenied)
			}
			return governance.Result{}, err
		}
		data, err := workspace.ReadRegularFile(abs)
		if err != nil {
			return governance.Result{}, errFileNotFound
		}
		content := string(data)
		count := strings.Count(content, oldString)
		if count == 0 {
			if fuzzy := fuzzyMatch(content, oldString); fuzzy != "" {
				return governance.Result{}, fmt.Errorf("old_string not found; closest match:\n%s: %w", workspace.TruncateRunes(fuzzy, 500), errClosestMatch)
			}
			return governance.Result{}, errOldNotFound
		}
		if count > 1 && !replaceAll {
			return governance.Result{}, fmt.Errorf("old_string matches %d locations; include more context or use replace_all: %w", count, errMultiMatch)
		}
		var updated string
		if replaceAll {
			updated = strings.ReplaceAll(content, oldString, newString)
		} else {
			updated = strings.Replace(content, oldString, newString, 1)
		}
		if err := workspace.CheckSyntax(abs, content, updated); err != nil {
			return governance.Result{}, err
		}
		if err := workspace.WriteRegularFile(abs, updated); err != nil {
			return governance.Result{}, errFileDown
		}
		ws.NoteWrite(requestID(ctx), abs, workspace.FileHash([]byte(updated)))
		diff := unifiedDiff(rawPath, oldString, newString, count, replaceAll)
		return governance.Result{Content: diff, Outcome: governance.OutcomeProductive}, nil
	}
}

func unifiedDiff(path, oldString, newString string, count int, replaceAll bool) string {
	mode := "1 occurrence replaced"
	if replaceAll {
		mode = fmt.Sprintf("%d occurrences replaced", count)
	}
	oldLines := strings.Split(oldString, "\n")
	newLines := strings.Split(newString, "\n")
	var sb strings.Builder
	fmt.Fprintf(&sb, "--- %s\n+++ %s\n@@ patch (%s) @@\n", path, path, mode)
	for _, line := range oldLines {
		sb.WriteString("-" + line + "\n")
	}
	for _, line := range newLines {
		sb.WriteString("+" + line + "\n")
	}
	return strings.TrimSuffix(sb.String(), "\n")
}

// fuzzyMatch applies tolerant whitespace matching so minor indentation
// differences still locate the intended block.
func fuzzyMatch(content, needle string) string {
	norm := func(s string) string {
		return strings.Join(strings.Fields(s), " ")
	}
	want := norm(needle)
	if want == "" {
		return ""
	}
	lines := strings.Split(content, "\n")
	window := len(strings.Split(needle, "\n"))
	if window < 1 {
		window = 1
	}
	best := ""
	bestLen := 0
	for i := 0; i < len(lines); i++ {
		for size := 1; size <= window+2 && i+size <= len(lines); size++ {
			candidate := strings.Join(lines[i:i+size], "\n")
			if strings.Contains(norm(candidate), want) || strings.Contains(want, norm(candidate)) {
				if len(candidate) > bestLen {
					bestLen = len(candidate)
					best = candidate
				}
			}
		}
		// Cap work on large files.
		if i > 4000 {
			break
		}
	}
	return best
}

// The arg helpers below are intentionally local: every tools/* package owns
// its own small copies instead of a shared generic helper package.

func rejectUnknown(args map[string]interface{}, allowed ...string) error {
	for k := range args {
		known := false
		for _, candidate := range allowed {
			if k == candidate {
				known = true
				break
			}
		}
		if !known {
			return fmt.Errorf("unknown argument %q: %w", k, errUnknownArg)
		}
	}
	return nil
}

func requestID(ctx context.Context) string {
	return strings.TrimSpace(requestctx.MetadataFromContext(ctx).RequestID)
}

func stringArg(args map[string]interface{}, key string) (string, bool) {
	v, ok := args[key].(string)
	return v, ok
}

func boolArg(args map[string]interface{}, key string, def bool) (bool, error) {
	raw, ok := args[key]
	if !ok || raw == nil {
		return def, nil
	}
	v, ok := raw.(bool)
	if !ok {
		return false, fmt.Errorf("%s must be a boolean: %w", key, errMustBeBool)
	}
	return v, nil
}
