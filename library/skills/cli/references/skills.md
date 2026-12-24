# `oswald skills`

Manage per-profile skill installs. Reads take `--profile`; writes fence to
the calling scope. (This CLI manages skills; the `skill_manage` *tool* is
what the agent uses mid-turn to view/create/update them.)

## Commands

| Command | Syntax | Effect |
|---|---|---|
| `list` | `usage: oswald skills list [--profile NAME]` | installed skills |
| `info` | `usage: oswald skills info <name> [--profile NAME]` | manifest + provenance sidecar |
| `install` | `usage: oswald skills install <source> [--ref SHA] [--subdir PATH] [--group GROUP] [--force] [--profile NAME]` | installs one skill bundle from a git URL or local path |
| `update` | `usage: oswald skills update [name] [--group GROUP] [--ref SHA] [--profile NAME]` | refreshes managed git installs: all, one (`name` or `group/name`), or one group |
| `remove` | `usage: oswald skills remove <name> [--full] [--profile NAME]` | removes one skill (`name` or `group/name`); `--full` also removes backups |

## Notes

- One skill per directory; a directory holding several skills installs them
  one by one. `SKILL.md` frontmatter is `name/description/version`
  (+`required_env`); everything else is ignored so foreign skills load
  verbatim — convert them with the `skill-convert` skill first, never by
  hand-copying.
- Slugs match `[a-z0-9][a-z0-9_-]{0,63}`; dirs are `0700`, files `0600`.
- Local-path installs are recorded for conflict checks but are not remote
  updatable. Skills created or edited by `skill_manage` are unmanaged and skip
  batch update.
- Remote updates call `git ls-remote` first and only clone/replace when the
  remote HEAD SHA differs from the recorded revision. Pinned installs need an
  explicit full-SHA `--ref`; `--ref` is single-selection only.
- In batch mode (no target, or `--group`) local, unmanaged, and pinned skills
  are reported as skipped.
- Nothing auto-installs: install only on explicit operator instruction, then
  verify with `oswald skills list` and one `skill_manage view` per skill.

## Effects

Skill changes take effect on the **next turn** (the catalog scans fresh on
every call — no cache to invalidate, no restart needed).

## Examples

```
oswald skills list
oswald skills install https://github.com/example/oswald-library.git --subdir library/skills/cli --group oswald
oswald skills info cli
oswald skills update cli
oswald skills update oswald/cli --ref <40-char-sha>
oswald skills update --group oswald
oswald skills update
oswald skills remove cli
```

## Failures

- Bad source, name collisions (disambiguated by relative path, never
  guessed), or malformed `SKILL.md`: exit 1; install is atomic (publish or
  nothing).
