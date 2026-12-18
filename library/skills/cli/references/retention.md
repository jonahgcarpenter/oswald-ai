# `oswald retention`

Manage `session_retention`: the sliding inactivity window that ends a session
and the retention age after which an ended session and all of its messages are
deleted.

## Commands

| Command | Syntax | Effect |
|---|---|---|
| `show` | `usage: oswald retention show [--profile NAME]` | the `session_retention` section (or defaults/inherit notice) |
| `set` | `usage: oswald retention set [--inactivity DURATION \| --prune DURATION] [--profile NAME]` | set one leaf per call |
| `unset` | `usage: oswald retention unset inactivity\|prune [--profile NAME]` | clear one leaf |

Durations accept Go duration syntax plus `d` (day) and `w` (week) suffixes,
for example `12h`, `14d`, `2w`. Values must be positive.

## Notes

- `inactivity` (default `12h`) is a sliding inactivity window: activity
  refreshes it, ending the session after that much idle time without deleting
  the transcript.
- `prune` (default `14d`) is measured from `sessions.ended_at`; once it lapses,
  the ended session row and all of its messages/metadata are deleted. Active
  sessions are never pruned.
- Root `session_retention` applies to all profiles. A named profile can
  override either leaf in its own config; unset clears the override back to
  inherit. Unsetting a root leaf restores the built-in default.
- Changing either leaf is **restart-class**: output prints `restart required -
  run 'oswald restart' to apply`.
- Scope follows the usual rule: a named-profile agent can only modify its own
  profile override; changing the root config requires default-profile scope.

## Examples

```
oswald retention show
oswald retention set --inactivity 6h
oswald retention set --prune 30d
oswald retention set --prune 30d --profile alice
oswald retention unset prune
```

## Failures

- Invalid, zero, or negative durations, both flags at once, or unsupported
  arguments: usage error. Failed validation leaves the file byte-identical.
- Unsetting a leaf that is not configured in that target: error, nothing
  changed.
