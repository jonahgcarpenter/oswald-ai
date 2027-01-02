# platform/ — Config, State Handles, Routing, Scheduling, Logging

Applies on top of the root `AGENTS.md` (operator-state, persisted-contract, and never-log
invariants). This directory groups narrow contracts; it is never a facade — behavior lives in the
leaf packages.

## Config (`config/`)

Strict YAML with private per-profile dotenv environments. Interpolation is compose-style only —
`${VAR}`, `${VAR:-default}`, `${VAR-default}`, `${VAR:?err}`, `$$` — and bare missing variables
fail closed with a classified `config_*` diagnostic naming only the schema path, artifact, and
variable (values and error text are never logged). Disabled platforms prune before interpolation
so their credentials are never required, but unknown keys inside a disabled block are still
rejected. Process env wins over dotenv and loading never mutates the process environment; named
profiles inherit the default `.env` and override per key, and can add or override `providers`,
`model`, `tools`, `mcp_servers`, `api`, `plugins`, `delegation`, and `session_retention` — never
shared listeners or routes. `platforms.discord` and
`platforms.bluebubbles` also accept `channel_overrides` mapping a channel or chat id to
`{provider, model}`; the global map is a baseline that named profiles may overlay with their own
`platforms.<name>.channel_overrides` entries only plus `platforms.discord.tool_display` and
`platforms.discord.reaction_on_complete` (profile-scoped listeners, credentials, admission, enable
flags, and `platforms.api` stay rejected). Global entries validate against the
global providers map, profile overlays against that profile's merged providers, a profile entry
wins on an id collision without deleting a global one, and the effective map is consulted between
a conversation's pin and the profile default.

Files are bounded (256 KiB, no symlinks/aliases/duplicate/unknown keys, depth ≤32) and dotenv
files must be private regular files. Profile names are bounded lowercase ASCII with `default`
reserved. The supported surface is defined by what `oswald setup` writes; former
application-setting environment variables are not a deployment interface. `oswald setup --from-env`
separately consumes the allowlisted initial-setup-only `OSWALD_SETUP_*` variables; they are never
runtime overrides.

All `config.yaml` mutation shares one mediated path (`CommitConfigCandidate`: staged startup `Validate`
of the candidate in a temp root before anything touches disk, previous bytes kept as the
last-known-good sibling, owner-only atomic replace). Failures leave disk untouched and report
classified `config_*` diagnostics naming only the schema path, artifact, and variable — never
values. `oswald config` itself is read-only (`show|get|validate`); each top-level `config.yaml`
section has a scoped command group (`providers`, `model`, `delegation`, `api`, `gateway`, `platforms`,
`tools`, `runtime`, `retention` for `session_retention`, `mcp_servers` via `oswald mcp`, and
`plugins` for `plugins.entries`) that whitelists its own leaves, so no edit
can address — or break — a sibling section (`oswald skills` and `oswald env` manage the profile
skill tree and private dotenv instead). `ClassifyReload` diffs effective configs by section
so each command reports `applied live` (runtime log level, admission allow/ban/mention rules,
model defaults and routing overrides, channel routing overrides including per-profile overlays,
selected transports of profiles present in both configs, Discord tool display, and Discord
completion reactions) vs `restart required - run 'oswald restart' to apply`
(everything else — context windows, session retention, profile additions/removals, and remaining
sections — which the watcher logs as `config.reload.restart_required` and applies on entry after
an explicit restart). Scope is fenced at the same layer: `ResolveReadProfile`
keeps reads on the calling scope with contradictions failing closed,
`ResolveProfile` keeps mutations on the calling scope with
contradictions failing closed, and `RequireDefaultScope` gates global mutations (including global
`platforms` listener/admission edits), `gateway`/`runtime` writes, and profile lifecycle to the
default scope.

## State handles (`database/`)

`OpenState` initializes an empty profile `state.db` transactionally at the current
`schema_version` and verifies by comparing every schema object (generated ones included)
against the `schema.sql` baseline with formatting-insensitive token normalization. Existing
databases with an older stored version run the ordered embedded SQL migration chain
(`internal/platform/database/migrations/`) inside the same transaction, update `schema_version`,
and re-verify the resulting schema; newer, drifted, or foreign-key-violating databases fail closed
with the original database left unchanged. DSN pins foreign keys, secure delete, WAL with synchronous
NORMAL, a 5s busy timeout, immediate transactions, and a 1,000-page checkpoint; one connection max.
Maintenance runs immediately then hourly: at most 100 expired sessions, 100 ended sessions pruned
with all messages/metadata, and 100 timed-out pending exchanges per transaction; configurable
`session_retention.inactivity` (12h default sliding window) and `session_retention.prune` (14d
default from `ended_at`), 15-minute pending timeout, passive WAL checkpoint. Existing up-to-date
databases reuse the first schema-object read instead of re-reading before verification; profile
ownership checks stop at the first foreign row (`LIMIT 1`).

## Routing and identity (`profiles/`, `identity/`, `approvals/`)

`profiles/` maps transport-authenticated identities to existing profiles (`bluebubbles`
normalizes to internal `imessage`), falling back to the default profile when no route matches;
explicit default routes need no multiplexing, named ones do. A route entry may use `"*"` as
`platform` and/or `user_id` as an explicit catch-all (`{"discord","*"}` per-platform,
`{"*","*"}` global; `platform:"*"` with a concrete user is rejected as ambiguous). Matching
is most-specific first — exact, then per-platform wildcard, then global wildcard, then the
implicit default fallback. Catch-alls only choose the profile; admission (`banned_users`
first, then allow lists) still runs before and can reject. `banned_users` always reject first;
empty `allowed_users` admits every routed identity — and admission runs before attachment or reply
work. `identity/` defines the principal contract: `CanonicalUserID` carries the trusted profile
name while `user_id` stays an untrusted display label, never ownership; the `cron` gateway's
`scheduler` assurance marks profile-owned dispatch without passing transport routing.
`approvals/` holds single-flight pending terminal approvals in memory only (five-minute window;
expiry, restart, `/new`, and `/stop` all deny).

## Scheduling (`cron/`)

Per-profile jobs in `cron/jobs.json` with atomic rewrites (plus `executions.jsonl`, pruned to the
newest 1000): `scheduled|paused|completed|running` states plus `enabled`, fuzzy id-or-name
resolution, concrete `deliver{platform,chat_id,user_id}` targets (no origin indirection; groupchat
`user_id` mentions, DMs ignore it), `repeat{times,null=forever,completed}` auto-complete, and
`failure_streak` auto-pause at 3 with a target alert — agent, script, and delivery failures
all count toward the streak. Each tick retries the failing phase up to 3 times (agent
errors re-run the agent, delivery errors only re-send with a 10s backoff) with one ledger
row per attempt, so a fully failing tick trips auto-pause immediately. Schedules store the parsed dict
`{kind:cron|interval|once,expr|minutes|run_at,display}` with UTC ISO `created_at/next_run_at`
(`null` when unscheduled); the grammar covers durations, `every` phrases, 5-field cron, RFC3339,
and `in` one-shots, all UTC wall-clock. Scripts live under per-profile `scripts/` (jailed,
must exist) and run `/bin/sh` with the same sandbox env as terminal (`SandboxPath`,
`HOME` = profile root, passthrough), so a command tested in the terminal behaves identically
off-schedule. Every script body is also profile-scope scanned at create/update and again
before each run, so a job can never retarget the `oswald` CLI away from its profile.
Validation rejects injection, script escapes, profile-scope overrides, bad deliver targets, and flat
user-owned `provider/base_url` (the optional `model: {provider, model}` job pin is allowed:
syntax plus live provider/listing checks, null clears to default, no_agent with model rejected);
unknown or legacy fields fail closed with a manual-update error (no
migration). Deliver targets are also liveness-checked at create/update time against the live
transport (imessage group GUIDs and guild/channel membership via BlueBubbles/Discord lookups;
DMs validate handle shape, never existence) — unverifiable targets are rejected, never scheduled. `ClaimDue` advances `next_run_at` before dispatch with exact-instant ledger dedupe
(skipped duplicates stay silent), restore-once for orphaned runs, and one-shot grace retire;
it reads/parses `executions.jsonl` once per due scan (completed slots keyed by job and instant),
and job mutations resolve and save inside one locked load;
unparsable schedules record `blocked_config` instead of running. Job turns run the explicit `model` when set (stale references fail the tick, no fallback to default or session routing) and the profile default otherwise. A per-profile 30s ticker with
re-arm wake drives dispatch at a 30m ceiling — `[SILENT]` suppresses, and nothing mirrors into
history.

## Shared contracts (`requestctx/`, `lease/`, `prune/`)

`requestctx` carries authenticated ownership and request-local metadata (tool exposure, input
images) without fabricating unavailable transport fields. `lease` renews a durable exact-token
lease at a third of its TTL while blocking work runs, and renewal failure cancels the work.
`prune` owns creation-time age (statx birthtime, mtime fallback) and declarative directory/TTL
sweeps through the single per-profile cleanup worker that owner hooks (images, scratch, process,
unknown `cache/` children) register with.

## Logging (read this before touching any log call)

Production stderr is single-line JSON with one universal envelope
`ts, level, event, component, log_type, details`, details last with `msg` first, then correlation
(`profile, user_id, gateway, request_id, operation/job, model`), then alphabetically sorted fields,
`error_code` last. Success carries no `status` field; only error/rejected/retry/degraded are
emitted. String labels ≤256 bytes, messages ≤1024, records ≤16 KiB, scalar lists ≤16 — oversize or
unsupported values produce marshal-failure diagnostics, not truncated secrets. The field
classification is allowlist-based: unknown or private-suffixed keys are omitted, and output
filtering is not a secret detector, so source-value review stays mandatory.

INFO is exactly eight lifecycle events (`app.started/stopped`, `gateway.connected`,
`chat.requested/completed`, `command.completed`, `tool.completed/blocked`); everything else is DEBUG telemetry, WARN for recoverable
degradation, ERROR for startup failures and stopped gateways. `chat.completed`/`command.completed`
carry `duration_ms` plus the `queue_wait_ms`/`agent_duration_ms`/`delivery_duration_ms` latency split
and `input_tokens`/`output_tokens` for long-term metrics; per-model counts stay DEBUG-only
(`gateway.request.complete`). Failures at any level carry a classified `error_code` via `ErrorField`
(never raw error text), plus `outcome`/`status` and correlation. `error_code` is a fixed
bounded classification (`config.ErrorCode`): every known failure mode in every
area carries a package-level `*config.CodedError` sentinel (one `errors.go`
per package, lowercase snake_case area-prefixed codes, fixed developer-owned
message), created with `config.NewCodedError` and propagated bare or `%w`-wrapped
so the code survives context layers. To add a failure mode, add a sentinel in
your package's `errors.go` — never a bare `errors.New` and never dynamic text
in the classified message. `%v`-formatting an error discards its chain: use
`%w` (identical text, preserved code). `unknown_error` after full coverage
means a bug or an unexpected third-party return, never a known check — the two
deliberate exceptions are the vault TOTP fill (scrubbed secret text cannot
carry `%w` without reintroducing unscrubbed text into the model-visible
result) and non-error panic recoveries. Correlate by `request_id`; never add
requested/completed or chat/tool/diagnostic counts together — a missing completion may mean still
running. `app.started` means composition finished, not listener readiness. Use
`log.Server(component)` for infrastructure and `log.Agent(...)` for request work, and propagate
`requestctx.LogFields` for correlation.

## Loki (labels vs fields)

Ship stderr JSON to Loki with bounded labels only: `level`, `event`, `component`, `profile`,
`gateway`. Never label `user_id` (untrusted), `request_id`/`operation_id`, `tool_name`/`command_name`
(MCP names unbounded), `model`, durations, or tokens — query those with `| json`. Suggested
retention: INFO+WARN 30d (the metric feed), DEBUG 48h. Example queries: request rate
`sum by (profile)(rate({event="chat.completed"}[5m]))`, error share
`{event="chat.completed"} | json | execution_outcome="error"`, p95 latency
`quantile_over_time(0.95, {event="chat.completed"} | json | unwrap duration_ms [5m])`,
token throughput `sum by (profile)(rate({event="chat.completed"} | json | unwrap output_tokens [5m]))`.
Recording rules must not group by `tool_name` (MCP names unbounded); ad-hoc grouping only.

## Tests

Cover interpolation success/failure codes, fresh/reopen/drift/rollback/concurrency on state,
routing and admission, cron claim/dedupe/catch-up, approval windows, lease renewal, prune TTLs —
and log emission counts, levels, scalar types, and correlation. The logging AST guard checks shape,
not values; the tests are the gate, source review is the proof.


## Automatic installation upgrades (`upgrade/`)

`upgrade/` owns ordered filesystem/identity migrations and runs before startup loads config. It
locks `control/.migrations.lock`, applies each pending version, writes `control/layout-version` only
after a successful step, and verifies the boundary before serving. v1 is the Unix ownership layout
(legacy default relocation, identity allocation, mode matrix). `Verify` requires root, the exact
control/root/profile modes, and complete profile identities. Failures stop startup; there is no
operator migration command. Fresh and existing roots use the same ordered path.

## Unix layout and CLI mediation

`layout/` is the dependency-free marker reader (`control/layout-version`) shared by config,
startup, ownership, and CLI. When active, config loading treats `profiles/default` as an
ordinary profile (no default-at-root special case) and relaxes legacy private-directory mode
checks. `cliipc/` owns per-profile Unix sockets under `.oswald/run/`, verifies the caller by
`SO_PEERCRED`, and re-executes the unchanged `oswald` CLI as root with the caller's
`OSWALD_HOME`; profile scope remains enforced by the CLI config resolution. `home.go` refuses
profile-scoped global config mutation and fences `--profile` for profile homes; a default
profile home (`profiles/default`) infers the global root from its path shape because the
marker itself is root-readable only. In the active layout `ConfigPathForProfile`/`EnvPathForProfile`
target `profiles/default` for the default profile, while global-only commands (`platforms`,
`gateway`, `runtime`) use `GlobalConfigPath`/`SetGlobalConfigValue` on the root file. Profile
overrides inherit global providers/model/tools/api/plugins/delegation/retention sections, but a
legacy root `api.key` stays bound to the default profile and is not inherited by named
profiles. Config writes atomically replace root-owned `0600` files (`config.yaml*`, `.env`) and
staging validation copies the layout marker into the temporary validation root.
