---
name: background-processes
description: Run and manage tracked background terminal processes.
version: 1.0.0
---

# Background Processes

Load this when a command must outlive one tool call (servers, long builds,
watchers, interactive CLIs) or when a tracked process needs logging, input,
waiting, or cleanup.

## Start work correctly

- `terminal` foreground is `/bin/sh -c` in the profile working directory,
  default timeout 180s, foreground max 600s. Use it for normal builds/tests.
- For long-lived servers or work that must outlive the call, call `terminal`
  with `background: true`. It returns `session_id`, `pid`, `status: running`;
  poll with `process_manage` (`poll`/`log`/`wait`).
- If a foreground `timeout` exceeds 600s, the runtime promotes it to a tracked
  background process and returns a `session_id`.
- Shell detachment (`nohup`, trailing `&`, dev servers, `http.server`) is
  refused on foreground calls — rerun with `background: true`.
- `pty: true` requires `background: true`. `persist_on_release: true` keeps a
  tracked process alive across agent lifecycle cleanup. `notify` and
  `heartbeat` are accepted for compatibility, but this deployment has no live
  push — poll with `process_manage`.
- Verify a started server with a separate health check (a separate `terminal`
  call or `process_manage` action), never by assuming the spawn succeeded.

## `process_manage` actions

| Action | What it does |
|---|---|
| `list` | List tracked sessions (newest first, with status/exit code/command preview). |
| `poll` | Status, exit code, and tail output for one session (`session_id` accepts unique prefix). |
| `log` | Paged raw output (`offset` start line, `limit` max lines default 200). |
| `wait` | Block until completion or `timeout` seconds; returns final status/output tail. |
| `kill` | Terminate a running process and return final status. |
| `write` | Send raw bytes to stdin (write/submit text is confined-write/protected-read/env scanned). |
| `submit` | Send `data` plus a newline (Enter) to stdin. |
| `close` | Send EOF on stdin. |
| `handoff` | Reparent a running session to the parent scope; `data` is a purpose sentence; cap 3 per owner request. |

Sessions persist under the profile's `cache/processes/<id>/`; completed entries
are retained 24h (newest 64 per profile). Non-persistent processes are killed
when the server stops.

## Procedure

1. Run short commands in the foreground with a suitable `timeout` (≤600s).
2. For servers/long work: `terminal` with `background: true`; save the returned
   `session_id`.
3. Health-check or otherwise verify the process is actually serving/working;
   then use `process_manage wait` when you need the result in this turn or
   `poll`/`log` for progress on later turns.
4. For interactive processes, use `write`/`submit` for input and `close` for
   EOF; never use shell detachment to bypass the process manager.
5. When done, `kill` a still-running process you started, or `handoff` it when
   the user wants it to keep running beyond this work scope; explain what
   remains running.

## Pitfalls

- `process_manage` sessions are profile-scoped; never rely on another profile's
  session IDs.
- A large `log` can be truncated; page with `offset`/`limit`. `poll` returns a
  bounded tail (about 4 KiB), not the entire log.
- Stdin text sent to `write`/`submit` is still subject to the sandbox's
  confined-write, protected-read, and `OSWALD_*` scope checks.
- Do not leave stray servers or watchers running without telling the user.
