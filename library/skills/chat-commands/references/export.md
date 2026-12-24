# `/export`

`Use: /export` — export the current session's history as a JSON file
(`application/json` attachment).

## Effects

1. Reads the active session for this conversation and the stored system
   prompt that opened it.
2. Writes one versioned document (`format: oswald.session-export`, `version:
   1`) containing platform/session metadata and ordered messages:
   - the stored system prompt first
   - delivered (`active=1`) messages in ID order, including compacted
     originals
   - the cached compaction summary injected after the last compacted message
     when present
3. Read-only: it never creates, refreshes, or modifies a session. Pending or
   failed exchanges and earlier `/new` generations are excluded.

## Limits

- Above the shared 25 MiB attachment limit, export fails explicitly with
  `export_too_large` rather than truncating the file.

## Example

User: `/export`
Assistant: returns `oswald-session-<id>.json` as an attachment.

## Deny cases

- No active session or no delivered messages: replies `There is nothing to
  export yet.` (`no_history`).
- Extra arguments: rejected with usage (`invalid_arguments`).
