package profiles

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/layout"
	"github.com/jonahgcarpenter/oswald-ai/internal/workspace/ownership"
)

// migratePerms plans or applies the Unix ownership boundary for every named
// profile. Dry-run is the default; --apply requires root and is idempotent.
func migratePerms(root string, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("migrate-perms", flag.ContinueOnError)
	fs.SetOutput(stderr)
	apply := fs.Bool("apply", false, "apply ownership and mode changes (requires root)")
	fs.Usage = func() { fmt.Fprintln(stderr, migrateUsage) }
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, migrateUsage)
		return exitUsage
	}
	absRoot, err := resolveRoot(root)
	if err != nil {
		fmt.Fprintf(stderr, "profile migrate-perms failed: %v\n", err)
		return exitError
	}
	if !layout.Active(absRoot) {
		moves, err := ownership.MigrateLegacyDefault(absRoot, false)
		if err != nil {
			fmt.Fprintf(stderr, "profile migrate-perms failed: %v\n", err)
			return exitError
		}
		if len(moves) > 0 && *apply {
			if os.Geteuid() != 0 {
				fmt.Fprintln(stderr, "profile migrate-perms --apply requires root")
				return exitError
			}
			if _, err := ownership.MigrateLegacyDefault(absRoot, true); err != nil {
				fmt.Fprintf(stderr, "profile migrate-perms failed: %v\n", err)
				return exitError
			}
		}
	}
	names, err := profileNames(filepath.Join(absRoot, "profiles"))
	if err != nil {
		fmt.Fprintf(stderr, "profile migrate-perms failed: %v\n", err)
		return exitError
	}
	reg, err := ownership.LoadRegistry(absRoot)
	if err != nil {
		fmt.Fprintf(stderr, "profile migrate-perms failed: %v\n", err)
		return exitError
	}
	identities := make(map[string]ownership.Identity, len(names))
	changed := false
	for _, name := range names {
		id, allocated, err := reg.EnsureProfile(name)
		if err != nil {
			fmt.Fprintf(stderr, "profile migrate-perms failed: %v\n", err)
			return exitError
		}
		identities[name] = id
		changed = changed || allocated
	}
	if _, err := ownership.PlanGlobal(absRoot); err != nil {
		fmt.Fprintf(stderr, "profile migrate-perms failed: %v\n", err)
		return exitError
	}
	for _, name := range names {
		if _, err := ownership.PlanProfile(absRoot, name, identities[name]); err != nil {
			fmt.Fprintf(stderr, "profile migrate-perms failed for profile %q\n", name)
			return exitError
		}
	}
	if !*apply {
		fmt.Fprintf(stdout, "dry-run: %d profile(s) planned; re-run with --apply as root to change ownership\n", len(names))
		return exitOK
	}
	if os.Geteuid() != 0 {
		fmt.Fprintln(stderr, "profile migrate-perms --apply requires root")
		return exitError
	}
	if changed {
		if err := ownership.SaveRegistry(absRoot, reg); err != nil {
			fmt.Fprintf(stderr, "profile migrate-perms failed: %v\n", err)
			return exitError
		}
	}
	if _, err := ownership.ApplyGlobal(absRoot); err != nil {
		fmt.Fprintf(stderr, "profile migrate-perms failed: %v\n", err)
		return exitError
	}
	for _, name := range names {
		if _, err := ownership.ApplyProfile(absRoot, name, identities[name]); err != nil {
			fmt.Fprintf(stderr, "profile migrate-perms failed for profile %q\n", name)
			return exitError
		}
	}
	if err := ownership.WriteLayoutVersion(absRoot, ownership.CurrentLayoutVersion); err != nil {
		fmt.Fprintf(stderr, "profile migrate-perms failed: %v\n", err)
		return exitError
	}
	fmt.Fprintf(stdout, "applied ownership layout to %d profile(s)\n", len(names))
	return exitOK
}

func profileNames(profilesRoot string) ([]string, error) {
	entries, err := os.ReadDir(profilesRoot)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		info, err := os.Lstat(filepath.Join(profilesRoot, entry.Name()))
		if err != nil {
			return nil, err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("unexpected non-directory profile entry")
		}
		if !ownership.ValidProfileName(entry.Name()) {
			return nil, fmt.Errorf("invalid profile directory name")
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	return names, nil
}
