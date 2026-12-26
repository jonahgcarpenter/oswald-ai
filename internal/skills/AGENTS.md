# skills/ — Profile Skill Catalog, Index, On-Demand Reads

Applies on top of the root `AGENTS.md` (operator-state and never-log-rules).

## Shape

One root feeds one catalog: the profile-managed `<profileRoot>/skills/` tree, scanned
fresh on every call — no cache, so tool edits are visible on the next turn with
nothing to invalidate. `frontmatter.go` parses the frozen `SKILL.md` subset (`name`,
`description`, `version`, `required_env`; every other key — `platforms`,
`prerequisites`, `tags`, `metadata`, `when_to_use`, `config`, `blueprint`, and
any foreign-harness field — is ignored so other ecosystems' skills load
verbatim), `scan.go` walks it (dot-dirs skipped, directory symlinks unfollowed, files over
1 MiB skipped, malformed/unclosed fences skipped — a scan never fails for one file),
`catalog.go` resolves it, `index.go` renders the prompt block, `read.go` loads
bodies, `store.go` binds roots and owns create/update. `hub.go` owns the install
surface: URL parsing (git shorthand/URLs, local paths), quarantine staging with
manifest validation, atomic publish, and the per-skill
`.install-metadata.json` provenance sidecar (source, URL, ref, revision,
subdir, optional group, pinned, installed_at). Optional `--group` places a
skill under `skills/<group>/<name>/`. `oswald skills update [name] [--group G]
[--ref SHA]` refreshes managed git installs by comparing the recorded commit
SHA with `git ls-remote <url> HEAD` before cloning; no target updates every
managed git skill in the profile, group updates one category, and local,
unmanaged, and pinned installs are skipped with per-item reporting. Single
selection accepts `name` or `group/name`; pinned installs need explicit
`--ref`; `remove` accepts the same selectors and `--full` also removes backups.
The model-facing skill tool lives in `internal/tools/skill_manage/`; this
package never imports it. `library/skills/<name>/` is a static holding area for
Oswald-native skill sources (one installable bundle per directory; foreign
skills arrive via the `library/skills/skill-convert` skill, never by
hand-copying). Nothing auto-installs or seeds; the operator tells the agent to
run `oswald skills install <absolute-path>/library/skills/<name>` explicitly.

## Catalog contract

Metadata scans parse the frontmatter prefix directly without splitting or rejoining the full body;
`RenderIndex` fast-paths an already category/load-name sorted catalog while preserving identical
ordering, rows, and rune budget behavior. These are allocation optimizations only — the fresh-scan,
no-cache contract above is unchanged.

`resolveCatalog` performs no platform gating (the platform argument is accepted
but ignored: every skill is visible on every gateway), then settles each declared name: unique names
load by name, same-named copies load by exact path relative to the skills root
(`a/one`), and byte repeats in one directory collapse. Display category is the
parent directory relative to the root (`general` at top level); output sorts by
category then load name so the prompt is byte-stable. No disabled list, no external
tier: everything listed is loadable.

## Budgets (review every change against these)

Descriptions clip to 60 characters, the rendered `## Skills` index caps at 6,000 runes
(head coaching preserved, rows trimmed tail-first, `""` when empty), bodies and
supporting files cap at 16,000 runes with a truncation marker, at most 64
supporting files listed from `references/`, `templates/`, `scripts/`, `assets/`.
`View` matches load name, then declared name (exact, then case-insensitive), then
directory base name; shared names error with the disambiguating paths instead of
guessing. `file_path` reads stay inside the skill directory (symlink-resolved);
`..`, absolute paths, and escapes fail closed. A viewed skill's `required_env`
names register for sandbox passthrough (provider credential names refused).
`Create` enforces the
`[a-z0-9][a-z0-9_-]{0,63}` slug, `0700` dirs, `0600` files, and refuses existing
names; `Update` needs an exact unique `old_text` match and keeps file permissions.
File-scoped `CreateFile`/`UpdateFile`/`RemoveFile` write only single-level paths
directly under `references/`, `templates/`, `scripts/`, or `assets/` inside
managed skills (plugin roots refuse with their origin); the 1 MiB and 64-file
caps, symlink/escape/NUL refusals, and the 64-file listing bound apply to
writes as well as reads. Whole-skill `Remove` deletes the skill directory
(confined inside the managed root, symlink-refused, empty single-level
category parent pruned); `file_path: SKILL.md` stays refused and updates to
supporting files never bump `version:`.

## Tests

Synthetic temp dirs only, never live profiles. `parse_bench_test.go` guards metadata parsing and
sorted-index rendering. Cover frontmatter fallbacks (dir-name
name, first-body-line description) and foreign-key tolerance, scan skips, precedence/relpath/platform/category
resolution, index bounds and coaching presence, view matching/ambiguity/confinement,
create/update validation, file-scoped create/update/remove (bounds, plugin-root
refusal, `SKILL.md`-remove refusal), grouped installs and selectors, and
git-only update preflight/all/group/skip reporting — not rendered-prompt snapshots.
