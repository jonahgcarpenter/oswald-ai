# `oswald platforms`

Manage gateway listeners (`platforms.*`): enable flags, listener/admission
leaves, per-channel model routes, and Discord tool display.

## Scope

- **Global-only** (default scope): `show`, `enable`, `disable`, `set`.
- **Profile-scoped** via `--profile NAME` / `OSWALD_HOME` fence:
  `channel-overrides` (global baseline plus profile overlays) and
  `tool-display` (optional per-profile override or global default).

## Commands

| Command | Syntax | Effect |
|---|---|---|
| `show` | `usage: oswald platforms show [name]` | section or one platform, secrets redacted |
| `enable` / `disable` | `usage: oswald platforms enable <discord\|bluebubbles\|api>` | flips `enabled`; idempotent (`already enabled/disabled`, exit 0) |
| `set` | `usage: oswald platforms set <discord\|bluebubbles\|api> [flags]` | listener/admission leaves (below) |
| `tool-display show` | `usage: oswald platforms tool-display show [--profile NAME]` | current/effective Discord tool display mode |
| `tool-display set` | `usage: oswald platforms tool-display set <minimal\|full> [--profile NAME]` | sets `platforms.discord.tool_display` (default `full`), hot-applied |
| `tool-display unset` | `usage: oswald platforms tool-display unset [--profile NAME]` | clears the profile override back to the global default |
| `channel-overrides list` | `usage: oswald platforms channel-overrides list [--platform discord\|bluebubbles] [--profile NAME]` | effective routes for the calling scope |
| `channel-overrides add` | `usage: oswald platforms channel-overrides add --platform discord\|bluebubbles --channel ID --provider NAME --model MODEL [--profile NAME]` | upserts one route (`custom:` prefix accepted) |
| `channel-overrides edit` | `usage: oswald platforms channel-overrides edit --platform discord\|bluebubbles --channel ID [--provider NAME] [--model MODEL] [--profile NAME]` | changes one field of an existing route; omitted leaves keep current values |
| `channel-overrides remove` / `unset` | `usage: oswald platforms channel-overrides remove --platform discord\|bluebubbles --channel ID [--profile NAME]` | deletes the route (`unset` is an alias) |

## `set` flags

- `discord`: `--token REF`, `--require-mention true|false`, `--allow IDS`, `--ban IDS` (IDS comma-separated or repeatable).
- `bluebubbles`: `--server-url URL`, `--server-password REF`, listener flags (`--require-mention`, `--allow`, `--ban`, `--mention-pattern RE…`, `--webhook-host H`, `--webhook-port N`, `--webhook-path P`, `--webhook-callback-host H`).
- `api`: `--host IP`, `--port N`.

## Discord presentation

- `platforms.discord.tool_display` selects `minimal` or `full` (default
  `full`); `platforms.discord.reaction_on_complete` (default `false`) enables
  best-effort completion reactions. Both accept optional per-profile overrides
  and hot-apply.
- `tool-display` CLI manages only `tool_display`.

## Effects

Read the command's effect line. Admission allow/ban/mention changes and
channel-overrides generally apply live; listener, token, enable/disable, and
other listener payload changes are usually restart-class. `tool-display`
changes hot-apply. `add` on an existing channel replaces it. Overrides validate
against the providers visible to the calling scope; a profile entry wins an id
collision without deleting the global one.

## Examples

```
oswald platforms show discord
oswald platforms enable discord
oswald platforms set discord --require-mention true --ban 555000111
oswald platforms tool-display set minimal
oswald platforms tool-display set full --profile alice
oswald platforms channel-overrides add --platform discord --channel 55501 --provider fake --model fake/model
oswald platforms channel-overrides edit --platform discord --channel 55501 --model fake/other
oswald platforms channel-overrides remove --platform discord --channel 55501
```

## Failures

- Unknown platform (only `discord|bluebubbles` carry routes; `api` never
  does), ghost provider, invalid tool-display value, bad channel id (>256
  runes), or editing a missing entry: usage/exit-1, disk unchanged.
