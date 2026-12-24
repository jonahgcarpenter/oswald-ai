---
name: scheduled-jobs
description: Schedule recurring or one-shot agent jobs safely.
version: 1.0.0
---

# Scheduled Jobs

Load this when the user wants recurring work, a future reminder/task, a script
on a schedule, or a job delivered to a chat. Use `cronjob_manage` actions:

`create | list | update | pause | resume | remove | run`

## Inputs to get right

- **Schedule:** `30m`, `every 2h`, `every monday 9am`, 5-field cron
  (`0 9 * * *`), RFC3339 one-shot, or `in 30m`. Stored as UTC.
- **Wall-clock times:** if the user stated a zone, use it; otherwise use a
  previously recalled zone. If neither is known, ask with `clarify` — never
  guess a zone. Verify wall-clock conversions with `terminal`:
  `TZ=<zone> date -d '<local time>' '+%Y-%m-%dT%H:%M:%SZ'`, use the output
  verbatim, and convert `next_run_at` back for the final user-facing time.
- **Event-anchored times:** resolve the UTC instant by arithmetic (no zone
  conversion needed).
- **Prompt:** must be self-contained — scheduled turns cannot ask follow-up
  questions. Include all context, paths, constraints, and expected output.
- **Script:** `script` is a bare filename under the profile `scripts/`
  directory. With `no_agent: true`, the script runs as the job (stdout becomes
  the result; empty output sends nothing) and `model` is rejected. Without
  `no_agent`, script stdout is injected into the agent prompt.
- **Delivery:** omitted `deliver_platform`/`deliver_chat_id` defaults to the
  creating chat. `deliver_user_id` is a transport-native ID for group mentions
  (Discord numeric ID, iMessage handle), ignored in DMs. Discord sends
  `<@user> - <job name>` with the body next line; iMessage sends a tappable
  `<profile> - <job name>` bubble with the result threaded. Explicit targets
  are liveness-checked at create/update.
- **Options:** `repeat_times`, `paused`/`paused_reason`, `skills`,
  `enabled_toolsets` allowlist (`core`, `terminal`, `code_execution`,
  `cronjob`; `[]` means no builtins), `mcp_servers` allowlist, and optional
  `model: {"provider": ..., "model": ...}` pin (live-validated; stale pins
  fail the tick; omit to use the profile default, never a session pin or channel
  override).
- **Actions:** `list` shows jobs; `update` uses `job_id` or unique `name`
  (ambiguous names fail); `pause`/`resume`/`remove` use the same selector;
  `run` dispatches immediately.

## Procedure

1. Clarify any missing schedule/zone/delivery/script details; inspect existing
   jobs with `list` before editing or creating a duplicate.
2. Build a self-contained prompt (or validate the script path/behavior). Use
   `clarify` for genuinely ambiguous intent, not for low-stakes defaults.
3. Verify wall-clock schedules with `terminal` date conversion and use the
   exact UTC output. After create/update, convert `next_run_at` back to the
   user's zone and report the local time plus job name/id.
4. Test one-shot or risky behavior with `run` when appropriate; otherwise wait
   for the scheduled tick. Jobs auto-pause after repeated failures; delivery
   failures count toward the failure streak.
5. A job result beginning with `[SILENT]` is recorded but not delivered.
   `no_agent` empty stdout also sends nothing.

## Pitfalls

- Do not write relative/escaped script paths or inline shell in `prompt` when a
  profile script is intended.
- Do not rely on conversation history or memory in the job prompt; restate what
  the job needs.
- Creating/updating delivery targets or model pins may fail validation before
  the job is saved; report the diagnostic rather than retrying blindly.
- `remove` deletes the schedule, not the job's execution ledger/history.
