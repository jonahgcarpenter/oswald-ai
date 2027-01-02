# Oswald Agent - Development Guide

For AI coding assistants and developers working on oswald-ai. This root file is a hub: what
applies everywhere, then a routing table. Each area's `AGENTS.md` loads automatically when you work
in that directory; read it before editing there. Source, the operator-approved
`internal/platform/database/schema.sql`, and tests define implemented behavior.

## What Oswald Is

Oswald is a personal AI agent service written in Go. It runs the same agent core across Discord,
iMessage (BlueBubbles), and an OpenAI-compatible HTTP API. It keeps per-profile sessions in SQLite,
loads persistent operator policy from `SOUL.md` and profile memory from `USER.md`/`MEMORY.md`, runs
MCP-bridged and builtin tools, scheduled cron jobs, and tracked background shell processes.

**The sandbox home is Ubuntu-native by design.** The agent should feel at home on a stock Ubuntu
box: `~`/`$HOME` is the acting profile's root, PATH starts with the profile's `.local/bin`
(curl, `npm -g`, `pip --user` installs run by bare name), npm's prefix and caches live under the
profile, and the default profile's root plays the `/root` role while named profile roots are user
homes. One `process.SandboxPath` serves terminal, `execute_code`, background processes, and cron so
behavior never diverges by surface — matching the model's Linux priors is a performance feature, not
cosmetics. Contract and rationale: `internal/workspace/AGENTS.md`.

Two invariants shape almost every design decision and are the lens for reviewing any change:

- **Operator state is sacred.** Config, credentials, souls, memory, caches, and `state.db` are never
  migrated, rebuilt, upgraded, or deleted by code. Tests use synthetic principals and temporary
  approved-schema databases/files, never live credentials or a runtime database. Anything that fails
  verification fails closed.
- **Persisted contracts are load-bearing.** The approved `schema.sql`, `state_meta` JSON shapes,
  generation high-water marks, external tool/command/route names, and log event names are not
  refactored casually. Internal Go package paths may move; wire formats, DDL, and user-facing names
  may not. Database changes require explicit operator approval, and approval never authorizes
  deleting an operator database.
- **Profile state is isolated.** Every profile reads and writes only its own `state.db`; sessions,
  messages, history, images, and metadata are never copied, merged, or written into another
  profile's database. Cross-profile group recall is a read-only, live-group-scoped in-memory union
  assembled from peer stores for that exact Discord channel or iMessage group. DMs never cross
  profiles, and a profile's own state remains searchable across all of its sessions.
- **Profile effects run as the profile user.** Under the active Unix layout, `oswald-host` stays
  root only to migrate, mediate privileged CLI operations, and supervise one `oswald-worker` per
  profile. The orchestrator runs as service UID 19999 with narrowly delegated UID-switch
  capability; it keeps model calls, policy, approvals, and managed stores. Workers execute
  filesystem and process tools under the profile UID; cron scripts also run in the worker. Workers
  can read ordinary cross-profile files under the same-trust model, cannot read protected files,
  and cannot write outside their own tree. Interactive review decisions flow back over the private
  local protocol; commands execute only in the worker.
- **Installation layout migrates automatically.** `internal/platform/upgrade` applies ordered,
  locked, restart-safe migrations before startup opens stores or listeners. There is no operator
  migrate command; an active layout or pending upgrade that cannot be verified fails closed.

## Contribution rubric

**Wanted:** real bug fixes with a repro on the current base and the exact line; small cohesive
changes grouped by responsibility; behaviour-contract tests.

**Rejected even when well-built:** generic utility packages and unnecessary service/interface layers;
compatibility APIs solely for obsolete fixtures; shims that hide a failed verification instead of
fixing it; change-detector or source-reading tests.

**Before you call it a bug,** check source and tests first: profiles are islands on purpose,
`/new` keeps history by design, delivery gating is intentional. A fix that cannot point to the line
where the behavior manifests has an unverified premise.

**Filing issues:** use `.github/ISSUE_TEMPLATE/bug_report.md`, `feature_request.md`,
or `modification.md` as the body shape. Workflow, validation, PR, and merge rules live in
`CONTRIBUTING.md`. No Evidence section (repro + exact line), no fix — the issue goes
back for questions first.

**Security:** endpoints, catalogs, commands, and credentials are trusted operator configuration, not
a hardened boundary. Never log prompts, answers, reasoning, tool payloads, URLs, transport
identities, session keys, images, credentials, dotenv contents, or raw errors. Scope values are
never logged.

## Development Environment

This is a Go application, not a JavaScript/frontend project. Module declares Go 1.25.7. SQLite and
image codecs need CGO and a C/C++ toolchain; use the `sqlite_fts5` build tag on every command or
SQLite symbols fail. Discord GIFV extraction needs `ffmpeg` and `ffprobe`. PDF text
extraction prefers `pdftotext` (poppler-utils), falling back to the stdlib scan.

```bash
go build -tags sqlite_fts5 ./...
go test -tags sqlite_fts5 ./...
go test -race -tags sqlite_fts5 ./...
go vet -tags sqlite_fts5 ./...
go test -tags sqlite_fts5 ./... -run '^$' -bench . -benchmem
git diff --check
```

Single package or test: `go test -tags sqlite_fts5 ./internal/broker/ -run TestName`. `air` at the
repo root rebuilds both binaries with the tag into `./tmp/` for the dev loop. `GOTOOLCHAIN=go1.25.7`
overrides a different installed toolchain. Hot-path changes carry before/after `-benchmem` results
for the affected package benchmarks, kept alongside their code; benchmarks use the same synthetic
fixtures as tests and never require live services or secrets.

Tests use synthetic principals, temporary approved-schema databases/files, fake model
clients/transports, local HTTP handlers, explicit clocks, and joined goroutines. They must not need
secrets or live services. All fixture data must be obviously synthetic (555 numbers,
example.com, Alice Person/testuser-style names) — never real handles, numbers, chat names,
or profile details. The release workflow runs tagged tests before publishing its container; it
does not enforce every race/vet/formatting check on PRs.

## Project Structure

Counts shift; the filesystem is canonical. Load-bearing entry points:

```
oswald-ai/
├── cmd/oswald/            # operator CLI binary; delegates to internal/app/cli, owns process exit
├── cmd/oswald-host/       # root host supervisor: migration, workers, privileged CLI mediation
├── cmd/oswald-server/     # unprivileged service-UID orchestrator; delegates to internal/app/startup
├── cmd/oswald-worker/     # profile-UID tool executor, child of the host supervisor
├── internal/app/          # startup (composition root) + cli (dispatch) + commands (/help, /new, /stop, /approve, /deny, /compact, /export, /queue, /model)
├── internal/agent/        # iterative foreground loop: context, streaming, tools/history, images, retries
├── internal/broker/       # FIFO conversation lanes, profile fences, bounded admission
├── internal/session/      # memory (sessions/delivery/history) + compaction (+budget) + soul (policy)
├── internal/skills/       # profile skill catalog (scan/resolve/index) + on-demand reads + create/update
├── internal/tools/        # builtin registry/governance/exposure + tool groups (workspace, memory, skills, search, web, vision, image, browser, clarify, delegate, cron)
├── internal/vault/         # profile-scoped encrypted credential store for browser autofill
├── internal/workspace/    # file/shell tools + policy (pre-execution chain) + docextract + process (tracked background processes)
├── internal/transport/    # gateway (discord, imessage, openai + routing/runtime) + media (normalize/cache)
├── internal/providers/    # llm (contract + api/chatgpt/claude/anthropic/gemini) + web (brave/searxng) + image_generate + browser (cdp/launcher/safety)
├── internal/mcp/          # profile-configured bridge (tool_search/describe/call), OAuth, projection
├── internal/profileworker/ # local orchestrator↔profile-worker protocol and tool executor client
└── internal/platform/     # config + database (state.db) + profiles/identity/approvals + cron +
                           # upgrade/automatic layout migration + requestctx/lease/prune (narrow shared contracts)
```

**User state:** `.oswald/` (default/global root: `config.yaml`, private `.env`, `SOUL.md`, `memories/`,
`cache/`, `vault/`, `browser/`, `state.db`); named profiles at `.oswald/profiles/<name>/`. The protected
`browser/user-data/` slot is one persistent Chromium profile per profile (`persist_profile: true`
by default); `oswald setup` seeds missing entries only, with `--interactive`/`--from-env` creating
a fresh first-install config/env/SOUL only when absent, and never overwrites; `oswald profile
create|rename|delete` provisions/renames/removes one subtree.

### Responsibility-file layout

Each package keeps one topic per file (`agent/context.go`, `agent/tool_history.go`,
`session/memory/search_query.go`, `transport/gateway/discord/inbound.go`). Find code by topic with
`grep`, not by reading a single god file. Shared names (`platform`, `session`, `transport`, `app`)
are directory groupings, not utility facades; behavior lives in the leaf package that owns it.
Moving a symbol means fixing its docs in the same change.

## Rules that apply everywhere

- **Go style:** `gofmt`, standard-library/third-party/internal import groups, exported API doc
  comments, context-first cancelable APIs, wrapped causes (`%w`), typed errors, explicit
  failure/state transitions.
- **Only `main` exits or logs fatal errors.** Domain/startup APIs return errors after cleanup.
  Preserve resource ownership, rollback, row-iteration checks, exact-token leases, delivery gates,
  and generation fences.
- **Never rename the outside world.** Preserve external tool names, JSON fields, commands, routes,
  environment references, log keys, and persisted formats during internal refactors.
- **Do not edit `README.md`** unless the user explicitly requests it. Update contributor docs
  (`AGENTS.md`, area guides, or `CONTRIBUTING.md`).
- **Branches:** short kebab-case summary only (e.g. `imessage-stop-typing`).
- **Commits:** `<type>: <change>` subject (e.g. `fix: stop typing indicator after each send`); one to
  two line body naming the area plus what changed.
- **Logging:** fixed developer-owned events/messages, literal reviewed field keys, numeric
  counts/units. `profile` is the canonical correlation key; `user_id` is an untrusted display label,
  never ownership. See `internal/platform/AGENTS.md` for the envelope and event catalog.

## Routing Table — working in X → read X/AGENTS.md

| Area | Read | Covers |
|---|---|---|
| `internal/app/`, `cmd/` | `internal/app/AGENTS.md` | composition root, startup/shutdown order, CLI dispatch, chat commands |
| `internal/agent/` | `internal/agent/AGENTS.md` | turn loop, system prompt, budget, tool authorization, retries, MEDIA delivery |
| `internal/broker/` | `internal/broker/AGENTS.md` | lanes, fences, admission, cancellation, foreground priority |
| `internal/delegate/` | `internal/delegate/AGENTS.md` | subagent dispatch, lifecycle, delivery, stall handling |
| `internal/session/` | `internal/session/AGENTS.md` | delivery gating, history, `state_meta`, `/new`, soul binding, compaction |
| `internal/skills/` | `internal/skills/AGENTS.md` | skill catalog, prompt index, on-demand reads, create/update |
| `internal/tools/` | `internal/tools/AGENTS.md` | registry, governance, toolsets, builtin inventory, history bounds |
| `internal/vault/` | `internal/vault/AGENTS.md` | encrypted profile credential store, vault autofill scripts |
| `internal/workspace/` | `internal/workspace/AGENTS.md` | file/shell tools, sandbox env/PATH, pre-execution chain, reviewer, approvals, processes |
| `internal/transport/` | `internal/transport/AGENTS.md` | admission, mentions, replies, streaming, outbound, media normalization |
| `internal/providers/` | `internal/providers/AGENTS.md` | LLM contract, web backends, image generation graphs |
| `internal/mcp/` | `internal/mcp/AGENTS.md` | bridge protocol, projection, OAuth, trusted-operator boundary |
| `internal/plugins/` | `internal/plugins/AGENTS.md` | frozen manifest, per-profile installs, node sidecar, hooks, shims |
| `internal/platform/` | `internal/platform/AGENTS.md` | config, state handles, routing/identity, cron, shared contracts, logging |
