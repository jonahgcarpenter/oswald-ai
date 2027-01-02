# app/ — Composition Root, CLI Dispatch, Chat Commands

Applies on top of the root `AGENTS.md` (main-only-exit and operator-state rules).

## Shape

`cmd/oswald-host` is the deployment entry (`internal/app/host`): it runs `upgrade.Ensure`, starts
profile workers under their UIDs, starts the service-UID orchestrator with the worker socket, and
serves privileged CLI mediation. `startup/serve.go::Serve` is the orchestrator entry: when root it
runs migrations, otherwise it verifies this process is service UID 19999 and the layout matches
this binary; then it loads profiles, prints the TTY-gated banner, installs signal handling, and runs.
Under the active layout each profile's OS-sensitive builtin handlers go through the
`profileworker.Hub` to the worker connection for that profile; a missing worker fails the call,
never falling back to service or root execution. `startup/profiles.go`
opens all profile state stores first (repairs, maintenance, session retention) so cross-profile
peer lookup is complete, then assembles everything per profile in sorted order (file/soul stores,
builtin registry, model client, markdown summarizer, profile MCP manager, agent,
image cache, shared prune worker with its image/scratch/process/unknown-children hooks), then the
shared foreground broker, the per-profile delegation managers (built after the
broker exists so delivery can submit; the live handler overwrites the registry
placeholder and stops before broker shutdown), profile commands (including `/compact` and `/export`), delivery markers, and the
configured gateways with profile-selected dependencies. Shutdown runs the same list in reverse —
outbound, prune, maintenance, broker, cron ticker, `process.StopAll`, MCP sessions, databases —
with workers joined before stores close, and errors returned only after cleanup. Nothing in
`main` or `cli` assembles stores, workers, or gateways; gateway start failures are asynchronous
logs, and listeners can outlive `Run` until process exit.

`cli/cli.go` dispatches `setup | restart | profile | mcp | gateway | platforms |
providers | model | delegation | api | tools | plugins | skills | runtime | retention | config | env | help` with exit codes 0/1/2 and injectable
stdio. Every group answers `help|-h|--help` on stdout (exit 0), and every leaf
command answers `<command> --help` the same way via the shared
`cli/help.WantsHelp` check placed before any scope resolution or parsing. `setup` seeds missing entries only by default and rolls back partial state; `setup --interactive`
runs a guided first-run configuration flow that validates a candidate config/env pair before
writing config.yaml/.env/SOUL.md only when config.yaml and .env are absent (with rollback cleanup
on failure and no overwrite of an existing file), and
`setup --from-env` consumes the allowlisted initial-setup-only `OSWALD_SETUP_*` variables
(`PROVIDER_URL`, `MODEL` required; optional provider/API keys, Discord token, BlueBubbles URL/password)
with fail-closed validation and private permissions — these variables are never a runtime override
surface. `profile create` scaffolds one private subtree (`.env`, minimal `config.yaml`, approved-schema `state.db`, root `SOUL.md`
copy) and `profile delete` refuses `default` over an explicit `y`/`yes`. `mcp auth` is the MCP
interactive OAuth path; `providers auth` handles provider OAuth. `platforms <name> <enable|disable>` flips only the global
`platforms.<name>.enabled` flag (`discord|bluebubbles|api`, exact match, no aliases) through the
mediated write path (staged validation, last-known-good, atomic replace); `platforms set` edits
global listener/admission leaves; `platforms tool-display <show|set|unset> [minimal|full] [--profile NAME]`
edits `platforms.discord.tool_display` through the profile scope fence and hot-applies (default
`full`); `platforms channel-overrides` owns global-baseline and per-profile channel model routes;
`gateway` owns only `gateway.multiplex_profiles + profile_routes`. `config` is read-only (`show|get|validate`).
`skills` and `plugins` `update` with no name refreshes every managed git install in the profile;
`skills update` also accepts `--group GROUP` and `group/name`, while plugins stay flat. Batch
updates skip local, unmanaged, and pinned installs with per-item reporting; pinned updates need
explicit `--ref` and single selection.
Config mutation groups map to their top-level sections: `providers` → `providers.*`,
`model` → `model.*`, `api` → `api.key`, `gateway` → `gateway.*`, `platforms` → `platforms.*`,
`tools` → `tools.*`, `runtime` → `runtime.*`, `retention` → `session_retention.*`,
`mcp` → `mcp_servers.*`, `plugins` → `plugins.entries.*` (per-profile installs, presence
means enabled); `delegation` edits subagent routing/config. `--profile` is accepted
(in any position) by profile-scoped config commands (`providers`, `model`, `api`, `tools`, `mcp`, `plugins`,
`delegation`, `retention`), the profile-scoped `platforms channel-overrides` and `platforms tool-display`
subcommands, read-only `config`, and profile tree/environment commands (`env`, `skills`);
`gateway`, `runtime`, and global `platforms` listener/admission commands (`show`, `enable`,
`disable`, `set`) are default-scope only. Scoping is fenced to the
calling scope (`OSWALD_HOME` profile): reads (`show`, `get`, `list`,
`validate`, `test`) and mutations both fail closed on
contradiction. Global mutations (`gateway` writes, global `platforms` mutations, `runtime`) and profile
lifecycle (`profile create|rename|delete`) additionally require the default scope.
`commands/` holds the `Definition/Request/Result/Handler` contract and
`/name` parsing; `builtin/` registers the nine public handlers (`/help`, `/new`, `/stop`,
`/approve`, `/deny`, `/compact`, `/export`, `/queue`, `/model`).

Command surface by gateway:

| Surface | Commands |
|---|---|
| Discord / iMessage | Registered public commands via leading `/`; Discord also registers native slash commands mirroring the public command set. Group admission still applies to message commands; `/help` renders `Service.Definitions()`, so optional `/compact`, `/export`, and `/model` appear only when wired. |
| OpenAI-compatible API | None; leading `/` is rejected before runtime. |

## Validation and reload (how edits take effect)

Every mutating group funnels through `platform/config.CommitConfigCandidate`: the candidate is
staged through the exact startup `Validate` pipeline in a temp root, and only on success are the
previous bytes saved as last-known-good and the candidate atomically written. A rejected edit
leaves the file byte-identical and reports a classified `config_*` diagnostic. After a successful
write the command diffs pre/post effective configs with `config.ClassifyReload` and prints
`applied live` vs `restart required - run 'oswald restart' to apply`.

The running server never restarts itself: `startup/reload.go::Reloader` fingerprints every profile's
`config.yaml`/`.env` (plus plugin markers) on a 2s poll (500ms settle), then on change validates the candidate —
invalid keeps the live config with a `config.reload.rejected` warning — and hot-swaps the
`runtime` log level, gateway admission policy, live model routing (defaults, selected
transports of profiles present before and after, and channel routing overrides including each
profile's own overlays), Discord tool display, and Discord completion reactions (global defaults
plus each profile's overrides)
(`config.reload.applied`). The attached model applier rotates router views, re-seats summarizers,
and swaps delegate live configs after the Directory swap; an overrides-only diff rotates the views
without re-seating (the default routing did not move), and a failed apply WARNs
`config.reload.apply_failed` and keeps the previous runtime view. A validated non-hot diff only
logs an advisory `config.reload.restart_required` (with
`reason_code`). The operator (or model) batches edits and runs `oswald restart` once when ready:
it signals the local oswald-server process (nearest `oswald-server` ancestor, else PID 1 when
it is the server, else the server child of PID 1 under a container init such as `tini`) with
`SIGTERM`. The first SIGTERM drains instead of exiting: cron tickers stop,
the broker stops admission (new prompts get the `DrainNoticeText` retry notice, drain rejections
never count toward cron `failure_streak`), in-flight turns run to the `restartDrainTimeout`
grace, and then Discord final delivery drains (broker idle precedes the last edit, so the
outbound worker is joined before `StopOutbound` cancels anything) before the supervisor
restarts the service in place; SIGINT, a second signal, or
`oswald restart --force` (SIGKILL) skips the drain. Non-hot changes (context windows, session retention, profile additions/removals, listeners, MCP sessions,
plugins, and the remaining sections) are reloaded on entry after that restart; hot changes apply
live with no restart. The watcher never rewrites operator files, and a stable fingerprint never
fires twice, so rapid successive writes coalesce.

## Behaviors worth knowing cold

- `/new` ends the open session (`end_reason='new_session'`), bumps generation, denies pending
  approvals, and interrupts live delegated children (their partial results are
  dropped, never delivered) — history stays searchable under the old generation.
  It replies `Started a new session.` plus the fresh turn's `Current: <provider>/<model>`
  line (`(context N)` suffix only when the window was harvested from a live listing).
- `/stop` cancels active agent work in the conversation and its live delegated children
  (their partial results are dropped, never delivered), and preserves queued prompts; `/stop all`
  is rejected. Steered follow-ups survive `/stop` as queued next turns; commands outlive transport cancellation.
- `/queue <prompt>` forces FIFO queueing for the next turn. Plain messages steer into the running
  turn by default (text-only, consumed after the next tool result); unconsumed steers auto-run
  as the next turn.
- `/model` shows `Current: <provider>/<model>` with `(context N)` when the window was
  reported, plus configured providers and (when configured) a numbered `Favorites:`
  section (max 5, `model_favorites` in `state_meta`, sorted by ID ascending; new
  entries reuse the lowest unused ID while existing entries keep their IDs); `/model <provider>`
  lists that provider's models live (capped at 40 with an ellipsis note); `/model
  <provider>/<model>` pins the conversation — live from the next turn, survives `/new`, changed
  only by setting another model; `/model <number>` pins that favorite; `/model fav
  <list|add|remove>` manages favorites (`add`/`remove` take `<provider>/<model>`,
  `remove` also takes the list number). `/model <provider>/<model> --global` writes the acting profile's
  `model.provider` + `model.default` through the mediated config path (staged validation,
  last-known-good, one atomic commit), applies live via the reload applier on its next watcher
  tick, and pins the acting conversation; it runs under the per-profile writer fence.
- `/approve` replays the identical terminal invocation through lifecycle, self-repo, sandbox, and
  the unrecoverable/fetch/config re-checks (destructive detection skipped by user override);
  anything else — expiry past five minutes, restart, `/new`, `/stop`, the API — denies.
- `/compact` forces markdown summarization of the turns older than the 15K-token keep tail in-lane, flags
  them `compacted=1`, merges with the previous summary, and caches the result; the result applies to the next reply
  (no-op when history fits the keep tail). Auto compaction fires at 70% input pressure the same way, on the session's resolved model.
- `/export` returns one versioned JSON attachment for the current session only: platform and session
  metadata, the stored system prompt as the first message, delivered messages (including compacted
  originals), and the cached compaction injection when present. It is read-only, never creates or
  refreshes a session, excludes pending/failed exchanges and earlier generations, and fails explicitly
  above the shared attachment limit without truncation.
- Server binaries never import the `cli` tree.

## Tests

Inject clients and gateways rather than starting real listeners. Cover dispatch exit codes,
seed-only/guided/bootstrap setup, create/delete guards and rollback, command aliasing, approval consumption,
partial-failure shutdown order, hot-vs-advisory signaling (validated non-hot logs once;
hot and invalid never log restart_required), and restart discovery (ancestor
vs PID 1 vs PID-1 child vs not-running, SIGTERM vs SIGKILL, no real kills).
