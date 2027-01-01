package skills

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// Store binds the profile's managed skills tree. Reads scan fresh on every
// call, so edits are visible immediately with no cache to invalidate.
type Store struct {
	managed string
	plugins []PluginRoot
}

// PluginRoot is one installed plugin's skills directory, scanned
// read-only alongside the managed tree.
type PluginRoot struct {
	Key string
	Dir string
}

// NewStore binds the managed skills root. An empty or missing directory
// reads as empty rather than failing.
func NewStore(managed string) *Store {
	return &Store{managed: managed}
}

// BindPlugin adds one plugin skills root. Keys order stably at read time;
// rebinding a key replaces its directory.
func (s *Store) BindPlugin(key, dir string) {
	if s == nil || strings.TrimSpace(key) == "" || strings.TrimSpace(dir) == "" {
		return
	}
	i := sort.Search(len(s.plugins), func(i int) bool { return s.plugins[i].Key >= key })
	if i < len(s.plugins) && s.plugins[i].Key == key {
		s.plugins[i].Dir = dir
		return
	}
	s.plugins = append(s.plugins, PluginRoot{})
	copy(s.plugins[i+1:], s.plugins[i:])
	s.plugins[i] = PluginRoot{Key: key, Dir: dir}
}

// catalog merges the managed tree with bound plugin roots. Plugin skills load
// under "<key>/<load name>", group under the "plugin <key>" category, and
// carry their origin in Source for read-only enforcement.
func (s *Store) catalog(platform string) []Skill {
	if s == nil {
		return nil
	}
	out := resolveCatalog(scanRoots(s.managed), platform)
	for _, root := range s.plugins {
		for _, skill := range resolveCatalog(scanRoots(root.Dir), platform) {
			skill.LoadName = root.Key + "/" + skill.LoadName
			skill.Category = "plugin " + root.Key
			skill.Source = root.Key
			out = append(out, skill)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Category != out[j].Category {
			return out[i].Category < out[j].Category
		}
		return out[i].LoadName < out[j].LoadName
	})
	return out
}

// List returns the visible, resolved catalog for one platform.
func (s *Store) List(platform string) []Skill {
	if s == nil {
		return nil
	}
	return s.catalog(platform)
}

// Index renders the prompt selection block for one platform, or "" when
// there is nothing to list.
func (s *Store) Index(platform string) string {
	return RenderIndex(s.List(platform))
}

// View loads one skill by name for one platform.
func (s *Store) View(name, filePath, platform string) (ViewResult, error) {
	if s == nil {
		return ViewResult{}, errStoreDown
	}
	return viewCatalog(s.catalog(platform), name, filePath)
}

// skillNameRE bounds created skill names to filesystem-safe slugs.
var skillNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// validateNewName rejects traversal, hidden entries, and SKILL.md itself.
func validateNewName(name string) (string, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if !skillNameRE.MatchString(name) || name == "skill.md" {
		return "", errNameShape
	}
	return name, nil
}

// validateCategory normalizes an optional single-level skill category.
// Empty means the top-level "general" category; otherwise exactly one
// slug segment is accepted so categories cannot traverse or nest.
func validateCategory(category string) (string, error) {
	category = strings.ToLower(strings.TrimSpace(category))
	if category == "" {
		return "", nil
	}
	if !skillNameRE.MatchString(category) {
		return "", errCategoryShape
	}
	return category, nil
}

// normalizeDescription collapses whitespace to a single-line description,
// rejects empties and anything over 60 chars, and returns the YAML
// double-quoted form for writing.
func normalizeDescription(description string) (string, error) {
	collapsed := strings.Join(strings.Fields(description), " ")
	if strings.TrimSpace(collapsed) == "" {
		return "", errDescRequired
	}
	if utf8.RuneCountInString(collapsed) > maxDescriptionRunes {
		return "", fmt.Errorf("skill description must be %d characters or fewer: %w", maxDescriptionRunes, errDescLimit)
	}
	escaped := strings.ReplaceAll(collapsed, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	return `"` + escaped + `"`, nil
}

// descriptionLength parses frontmatter content and returns the rune count of
// its description field.
func descriptionLength(content string) int {
	front, _, ok := parseFrontmatter(content)
	if !ok {
		return 0
	}
	return utf8.RuneCountInString(front.description)
}

// Create writes a new SKILL.md under the managed tree, optionally grouped
// under one category subdirectory. An existing skill errors instead of
// overwriting; update it instead.
func (s *Store) Create(name, description, body, category string) (Skill, error) {
	if s == nil || strings.TrimSpace(s.managed) == "" {
		return Skill{}, errStoreDown
	}
	name, err := validateNewName(name)
	if err != nil {
		return Skill{}, err
	}
	category, err = validateCategory(category)
	if err != nil {
		return Skill{}, err
	}
	quoted, err := normalizeDescription(description)
	if err != nil {
		return Skill{}, err
	}
	if strings.TrimSpace(body) == "" {
		return Skill{}, errBodyRequired
	}
	dir := filepath.Join(s.managed, name)
	if category != "" {
		dir = filepath.Join(s.managed, category, name)
	}
	if info, err := os.Lstat(dir); err == nil {
		_ = info
		return Skill{}, fmt.Errorf("skill %q already exists: %w", name, errExists)
	}
	if err := os.MkdirAll(dir, skillDirMode(dir)); err != nil {
		return Skill{}, errStoreDown
	}
	content := fmt.Sprintf("---\nname: %s\ndescription: %s\nversion: 1.0.0\n---\n\n%s\n", name, quoted, strings.TrimSpace(body))
	file := filepath.Join(dir, "SKILL.md")
	if err := os.WriteFile(file, []byte(content), skillFileMode(file)); err != nil {
		return Skill{}, errStoreDown
	}
	for _, skill := range resolveCatalog(scanRoots(s.managed), "") {
		if skill.File == file {
			return skill, nil
		}
	}
	return Skill{Name: name, Description: strings.Join(strings.Fields(description), " "), Category: firstNonEmpty(category, "general"), LoadName: name, Dir: dir}, nil
}

// maybeBumpPatchVersion auto-increments the patch version after an update,
// unless the edit already changed the version line itself. Missing or
// non-numeric versions reset to 1.0.0.
func maybeBumpPatchVersion(original, updated string) string {
	origFront, _, ok := parseFrontmatter(original)
	if !ok {
		return updated
	}
	newFront, _, ok := parseFrontmatter(updated)
	if !ok {
		return updated
	}
	if newFront.version != origFront.version {
		return updated
	}
	return setTopLevelVersion(updated, bumpPatchVersion(origFront.version))
}

// bumpPatchVersion increments the trailing numeric component of a dotted
// version (1.0.0->1.0.1, 2.0->2.1, 1->2). Anything missing or non-numeric
// resets to 1.0.0.
func bumpPatchVersion(version string) string {
	version = strings.TrimSpace(version)
	if version == "" {
		return "1.0.0"
	}
	parts := strings.Split(version, ".")
	nums := make([]int, len(parts))
	for i, part := range parts {
		n := 0
		for _, r := range strings.TrimSpace(part) {
			if r < '0' || r > '9' {
				return "1.0.0"
			}
			n = n*10 + int(r-'0')
		}
		nums[i] = n
	}
	nums[len(nums)-1]++
	out := make([]string, len(nums))
	for i, n := range nums {
		out[i] = fmt.Sprintf("%d", n)
	}
	return strings.Join(out, ".")
}

// setTopLevelVersion rewrites the column-0 version: line in frontmatter, or
// inserts one before the closing fence when absent.
func setTopLevelVersion(content, version string) string {
	lines := strings.Split(content, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return content
	}
	end := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			end = i
			break
		}
	}
	if end < 0 {
		return content
	}
	for i := 1; i < end; i++ {
		if lines[i] == "" || lines[i][0] == ' ' || lines[i][0] == '\t' {
			continue
		}
		key, _, found := strings.Cut(strings.TrimSpace(lines[i]), ":")
		if found && strings.ToLower(strings.TrimSpace(key)) == "version" {
			lines[i] = "version: " + version
			return strings.Join(lines, "\n")
		}
	}
	lines = append(lines[:end], append([]string{"version: " + version}, lines[end:]...)...)
	return strings.Join(lines, "\n")
}

// firstNonEmpty returns the first non-blank value, or "" when all are blank.
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

// Update replaces one substring of a skill's SKILL.md, identified by an
// exact unique old_text match (the same contract as memory entry edits).
// Plugin-bundled skills are read-only and fail closed with their origin.
func (s *Store) Update(name, oldText, newContent string) (Skill, error) {
	if s == nil || strings.TrimSpace(s.managed) == "" {
		return Skill{}, errStoreDown
	}
	if strings.TrimSpace(oldText) == "" {
		return Skill{}, errOldText
	}
	resolved, err := viewCatalog(s.catalog(""), name, "")
	if err != nil {
		return Skill{}, err
	}
	if resolved.Source != "" {
		return Skill{}, fmt.Errorf("skill %q is bundled with plugin %q and read-only: %w", resolved.LoadName, resolved.Source, errReadOnly)
	}
	view := resolved
	raw, err := os.ReadFile(view.File)
	if err != nil {
		return Skill{}, errStoreDown
	}
	content := string(raw)
	if strings.Count(content, oldText) != 1 {
		return Skill{}, fmt.Errorf("old_text must match exactly once in %q: %w", view.LoadName, errOldTextOnce)
	}
	updated := strings.Replace(content, oldText, newContent, 1)
	if descriptionLength(updated) > maxDescriptionRunes {
		return Skill{}, fmt.Errorf("skill description must be %d characters or fewer: %w", maxDescriptionRunes, errDescLimit)
	}
	updated = maybeBumpPatchVersion(content, updated)
	info, err := os.Lstat(view.File)
	if err != nil {
		return Skill{}, errStoreDown
	}
	if err := os.WriteFile(view.File, []byte(updated), info.Mode().Perm()); err != nil {
		return Skill{}, errStoreDown
	}
	for _, skill := range resolveCatalog(scanRoots(s.managed), "") {
		if skill.File == view.File {
			return skill, nil
		}
	}
	return view.Skill, nil
}

// resolveManagedSkill resolves a skill name to its managed-tree record.
// Plugin-bundled skills fail closed with their origin: the model tool never
// writes outside the profile tree.
func (s *Store) resolveManagedSkill(name string) (Skill, error) {
	if s == nil || strings.TrimSpace(s.managed) == "" {
		return Skill{}, errStoreDown
	}
	resolved, err := viewCatalog(s.catalog(""), name, "")
	if err != nil {
		return Skill{}, err
	}
	if resolved.Source != "" {
		return Skill{}, fmt.Errorf("skill %q is bundled with plugin %q and read-only: %w", resolved.LoadName, resolved.Source, errReadOnly)
	}
	return resolved.Skill, nil
}

// confineSupportPath resolves a supporting-file path inside one skill
// directory for writing. Only single-level paths directly under the
// conventional support directories are writable, mirroring what the index
// lists. Escapes, absolute paths, hidden names, and symlinks fail closed.
func confineSupportPath(dir, filePath string) (string, error) {
	clean := filepath.Clean(strings.TrimSpace(filePath))
	if strings.ContainsRune(clean, 0) {
		return "", errPathInside
	}
	if clean == "." || strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
		return "", errPathInside
	}
	parts := strings.Split(clean, string(filepath.Separator))
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" ||
		parts[0] == "." || parts[0] == ".." || parts[1] == "." || parts[1] == ".." {
		return "", errPathScope
	}
	allowed := false
	for _, sub := range supportingDirs {
		if parts[0] == sub {
			allowed = true
			break
		}
	}
	if !allowed {
		return "", errPathScope
	}
	if strings.HasPrefix(parts[1], ".") {
		return "", errPathHidden
	}
	// Walk existing components, refusing symlinks so a planted link can
	// never redirect a write outside the skill directory.
	current := dir
	for _, part := range parts {
		next := filepath.Join(current, part)
		if info, err := os.Lstat(next); err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return "", errPathInside
			}
		} else if !os.IsNotExist(err) {
			return "", errStoreDown
		} else {
			break
		}
		current = next
	}
	base, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", errStoreDown
	}
	return filepath.Join(base, clean), nil
}

// CreateFile writes a new supporting file inside a managed skill. The skill
// must already exist; the path must name a file directly under the
// conventional support directories. An existing file errors instead of
// overwriting; update it instead.
func (s *Store) CreateFile(name, filePath, content string) (Skill, error) {
	skill, err := s.resolveManagedSkill(name)
	if err != nil {
		return Skill{}, err
	}
	if strings.TrimSpace(content) == "" {
		return Skill{}, errContentReq
	}
	if strings.ContainsRune(content, 0) {
		return Skill{}, errContentText
	}
	if len(content) > maxSkillFileBytes {
		return Skill{}, errContentLimit
	}
	abs, err := confineSupportPath(skill.Dir, filePath)
	if err != nil {
		return Skill{}, err
	}
	if _, err := os.Lstat(abs); err == nil {
		return Skill{}, fmt.Errorf("file %q already exists in skill %q (update it instead): %w", filepath.ToSlash(filepath.Clean(filePath)), skill.LoadName, errFileExists)
	}
	if len(supportingFiles(skill.Dir)) >= maxSupportingFiles {
		return Skill{}, fmt.Errorf("skill %q already lists %d supporting files: %w", skill.LoadName, maxSupportingFiles, errFileLimit)
	}
	if err := os.MkdirAll(filepath.Dir(abs), skillDirMode(filepath.Dir(abs))); err != nil {
		return Skill{}, errStoreDown
	}
	if err := os.WriteFile(abs, []byte(content), skillFileMode(abs)); err != nil {
		return Skill{}, errStoreDown
	}
	return skill, nil
}

// UpdateFile replaces one substring of a managed skill's supporting file,
// identified by an exact unique old_text match (the same contract as SKILL.md
// edits). No version bump: version: describes the skill body, and SKILL.md
// edits keep their own bump.
func (s *Store) UpdateFile(name, filePath, oldText, newContent string) (Skill, error) {
	skill, err := s.resolveManagedSkill(name)
	if err != nil {
		return Skill{}, err
	}
	if strings.TrimSpace(oldText) == "" {
		return Skill{}, errOldText
	}
	abs, err := confineSupportPath(skill.Dir, filePath)
	if err != nil {
		return Skill{}, err
	}
	info, err := os.Lstat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return Skill{}, fmt.Errorf("file %q not found in skill %q: %w", filepath.ToSlash(filepath.Clean(filePath)), skill.LoadName, errFileMissing)
		}
		return Skill{}, errStoreDown
	}
	if !info.Mode().IsRegular() {
		return Skill{}, fmt.Errorf("file %q is not a regular file: %w", filepath.ToSlash(filepath.Clean(filePath)), errFileRegular)
	}
	raw, err := os.ReadFile(abs)
	if err != nil || len(raw) > maxSkillFileBytes {
		return Skill{}, errStoreDown
	}
	content := string(raw)
	if strings.Count(content, oldText) != 1 {
		return Skill{}, fmt.Errorf("old_text must match exactly once in %q: %w", filepath.ToSlash(filepath.Clean(filePath)), errOldTextOnce)
	}
	updated := strings.Replace(content, oldText, newContent, 1)
	if strings.ContainsRune(updated, 0) {
		return Skill{}, errContentText
	}
	if len(updated) > maxSkillFileBytes {
		return Skill{}, errContentLimit
	}
	if err := os.WriteFile(abs, []byte(updated), info.Mode().Perm()); err != nil {
		return Skill{}, errStoreDown
	}
	return skill, nil
}

// RemoveFile deletes one supporting file from a managed skill. SKILL.md
// itself is never removable here: omit file_path to delete the whole skill
// via Remove instead.
func (s *Store) RemoveFile(name, filePath string) (Skill, error) {
	skill, err := s.resolveManagedSkill(name)
	if err != nil {
		return Skill{}, err
	}
	abs, err := confineSupportPath(skill.Dir, filePath)
	if err != nil {
		return Skill{}, err
	}
	if abs == skill.File {
		return Skill{}, fmt.Errorf("skill %q itself is not removable here: %w", skill.LoadName, errNotRemovable)
	}
	info, err := os.Lstat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return Skill{}, fmt.Errorf("file %q not found in skill %q: %w", filepath.ToSlash(filepath.Clean(filePath)), skill.LoadName, errFileMissing)
		}
		return Skill{}, errStoreDown
	}
	if !info.Mode().IsRegular() {
		return Skill{}, fmt.Errorf("file %q is not a regular file: %w", filepath.ToSlash(filepath.Clean(filePath)), errFileRegular)
	}
	if err := os.Remove(abs); err != nil {
		return Skill{}, errStoreDown
	}
	return skill, nil
}

// Remove deletes one managed skill directory in full: SKILL.md plus all
// supporting files and subdirectories. Plugin-bundled skills stay read-only;
// ambiguous names still require the category-qualified form via
// resolveManagedSkill. The single-level category parent is pruned when the
// removal leaves it empty.
func (s *Store) Remove(name string) (Skill, error) {
	skill, err := s.resolveManagedSkill(name)
	if err != nil {
		return Skill{}, err
	}
	managed := strings.TrimSpace(s.managed)
	if managed == "" {
		return Skill{}, errStoreDown
	}
	managedBase, err := filepath.EvalSymlinks(managed)
	if err != nil {
		return Skill{}, errStoreDown
	}
	info, err := os.Lstat(skill.Dir)
	if err != nil {
		if os.IsNotExist(err) {
			return Skill{}, fmt.Errorf("unknown skill %q: %w", name, errUnknownSkill)
		}
		return Skill{}, errStoreDown
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return Skill{}, errStoreDown
	}
	dirBase, err := filepath.EvalSymlinks(skill.Dir)
	if err != nil {
		return Skill{}, errStoreDown
	}
	if dirBase == managedBase || !strings.HasPrefix(dirBase, managedBase+string(filepath.Separator)) {
		return Skill{}, errStoreDown
	}
	if err := os.RemoveAll(dirBase); err != nil {
		return Skill{}, errStoreDown
	}
	if parent := filepath.Dir(dirBase); parent != managedBase {
		if entries, err := os.ReadDir(parent); err == nil && len(entries) == 0 {
			_ = os.Remove(parent)
		}
	}
	return skill, nil
}
