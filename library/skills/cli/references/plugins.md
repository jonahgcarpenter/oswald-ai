# `oswald plugins`

Manage per-profile plugin installs (`plugins.entries.*`). Presence means
enabled — there is no enable flag. Reads take `--profile`; writes fence to
the calling scope.

## Commands

| Command | Syntax | Effect |
|---|---|---|
| `list` | `usage: oswald plugins list [--profile NAME]` | installed plugins |
| `info` | `usage: oswald plugins info <name> [--profile NAME]` | manifest + install metadata |
| `install` | `usage: oswald plugins install <source> [--ref SHA] [--subdir PATH] [--node-package PKG --node-version VER] [--no-deps] [--force] [--profile NAME]` | installs from a git URL or local path |
| `update` | `usage: oswald plugins update [name] [--ref SHA] [--profile NAME]` | refreshes all managed git plugins, or one by name |
| `remove` | `usage: oswald plugins remove <name> [--full] [--profile NAME]` | removes code; data kept unless `--full` |

## Notes

- Sources stage through quarantine (manifest validation, atomic publish)
  with a `.install-metadata.json` provenance sidecar per plugin.
- The node sidecar builds on install unless `--no-deps`; `--node-package`
  + `--node-version` pin it. Never `npm install` by hand — the installer
  owns the sidecar.
- A plugin's skills appear in that profile's skill index once installed;
  `skill_manage view` reads them like native skills.
- Remote updates call `git ls-remote` first and only clone/replace when the
  remote HEAD SHA differs from the recorded revision. Pinned installs need an
  explicit full-SHA `--ref`; `--ref` is single-selection only.
- `update` with no name refreshes every managed git plugin in the profile,
  skipping local, unmanaged, and pinned installs with per-item reporting.
  Plugins have no groups.
- Plugin updates preserve `data/`, rebuild the node sidecar when declared,
  and require `oswald restart` to load updated code/registrations.

## Effects

Plugin changes are **restart-class** (the watcher only logs
`config.reload.restart_required` for plugin markers).

## Examples

```
oswald plugins list
oswald plugins install https://github.com/example/oswald-plugins.git --subdir plugins/foo
oswald plugins info foo
oswald plugins update
oswald plugins update foo --ref <40-char-sha>
oswald plugins remove foo
```

## Failures

- Bad source, manifest validation failure, or unknown name: exit 1 with a
  classified diagnostic; nothing is half-published (atomic publish or
  nothing).
