# Contributing to Oswald AI

Oswald is a personal AI agent service written in Go. It runs the same agent core across Discord,
iMessage (BlueBubbles), and an OpenAI-compatible HTTP API, with per-profile sessions, persistent
memory, MCP-bridged and builtin tools, scheduled cron jobs, and tracked background processes.

This file covers the human contributor workflow: setup, validation, issues, and pull requests.
`AGENTS.md` and the area `AGENTS.md` files remain the canonical reference for architecture and
invariants. Read the root guide and the guide for the area you are touching before editing code.

## Project invariants

Two rules shape almost every design decision:

- **Operator state is sacred.** Config, credentials, souls, memory, caches, and `state.db` are never
  migrated, rebuilt, upgraded, or deleted by code. Tests use synthetic principals and temporary
  approved-schema databases/files, never live credentials or a runtime database. Anything that
  fails verification fails closed.
- **Persisted contracts are load-bearing.** The approved `internal/platform/database/schema.sql`,
  `state_meta` JSON shapes, generation high-water marks, external tool/command/route names, JSON
  fields, environment names, and log event names are not casually changed. Internal Go package
  paths may move; wire formats, DDL, and user-facing names may not. Database changes require
  explicit operator approval, and approval never authorizes deleting an operator database.

## Development environment

Go 1.25.7, CGO, and a C/C++ toolchain are required. SQLite and image codecs need the `sqlite_fts5`
build tag. On Ubuntu, install `build-essential` and `libsqlite3-dev`; Discord GIFV extraction needs
`ffmpeg` and `ffprobe`, and PDF text extraction prefers `pdftotext` (poppler-utils), falling back to
the stdlib scan.

```bash
go build -tags sqlite_fts5 ./...
go test -tags sqlite_fts5 ./...
go test -race -tags sqlite_fts5 ./...
go vet -tags sqlite_fts5 ./...
go test -tags sqlite_fts5 ./... -run '^$' -bench . -benchmem
git diff --check
```

Single package or test:

```bash
go test -tags sqlite_fts5 ./internal/broker/ -run TestName
```

`air` at the repo root rebuilds both binaries with the tag into `./tmp/` for the dev loop.
`GOTOOLCHAIN=go1.25.7` overrides a different installed toolchain. CI runs
`go test -tags sqlite_fts5 ./...`; run the remaining checks locally before opening a PR.
Hot-path changes should add or update a package benchmark and include before/after `-benchmem`
numbers in the PR description; compare against the base branch rather than guessing.

## Codebase rules

### Rules that apply everywhere

- **Go style:** `gofmt`, standard-library/third-party/internal import groups, exported API doc
  comments, context-first cancelable APIs, wrapped causes (`%w`), typed errors, explicit
  failure/state transitions.
- **Only `main` exits or logs fatal errors.** Domain and startup APIs return errors after cleanup.
  Preserve resource ownership, rollback, row-iteration checks, exact-token leases, delivery gates,
  and generation fences.
- **Never rename the outside world.** Preserve external tool names, JSON fields, commands, routes,
  environment references, log keys, and persisted formats during internal refactors.
- **Do not edit `README.md`** unless explicitly requested. Update contributor docs (`AGENTS.md`,
  area guides, or `CONTRIBUTING.md`) instead.
- **Branches:** short kebab-case summary only (for example `imessage-stop-typing`).
- **Commits:** `<type>: <change>` subject (for example `fix: stop typing indicator after each send`);
  include a one-to-two-line body naming the area plus what changed.
- **Logging and security:** never log prompts, answers, reasoning, tool payloads, URLs, transport
  identities, session keys, images, credentials, dotenv contents, or raw errors. Use fixed
  developer-owned events/messages, literal reviewed field keys, and numeric counts/units. `profile`
  is the canonical correlation key; `user_id` is an untrusted display label, never ownership. See
  `internal/platform/AGENTS.md` for the envelope, levels, `error_code` sentinels, and Loki labels.
- **Tests:** use synthetic principals, temporary approved-schema databases/files, fake model
  clients/transports, local HTTP handlers, explicit clocks, and joined goroutines. Never require
  secrets or live services. Fixture data must be obviously synthetic (555 numbers, example.com,
  Alice Person/testuser-style names). Prefer behavior-contract tests over prompt snapshots or
  change detectors.

### Area routing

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

High-signal reminders by area:

- **app:** `startup.Serve` is the sole entry; shutdown reverses startup order and joins workers
  before closing stores. All config mutations go through staged validation, last-known-good, and
  atomic replace. Server binaries never import the CLI tree.
- **agent:** budget math lives in `session/compaction/budget/`. Tool authorization is per-iteration.
  Generated images never auto-deliver; reasoning is persisted but never replayed. Skills guidance
  appears only when `skill_manage` is offered.
- **broker:** one FIFO lane per user/session, bounded admission, per-profile fences, steer support,
  and explicit cancel/drain scopes. Low-priority work runs only on a fully idle broker.
- **delegate:** sync dispatch by default; background units use the durable ledger and later
  delivery. Children are stateless, skip memory, and withhold tools. Completion is single-winner;
  recovery never retries orphaned rows.
- **session:** every turn is written inactive and reads/search/compaction gate on delivered rows.
  `/new` bumps generation without deleting history. `/new` and retention bookkeeping never delete
  active sessions. Persisted shapes and size caps are contracts; FTS5 is a disposable projection.
- **skills:** the profile `skills/` tree is scanned fresh. Frontmatter keys are a frozen subset;
  index/body budgets and path confinement are hard bounds; plugin skill roots are read-only.
- **tools:** registry registration is config-driven; governance ladders halt stuck loops; every
  advertised call executes and keeps searchable history within fixed bounds. Output strips ANSI
  and redacts secrets.
- **vault:** secrets never enter tool results, logs, errors, or history. Fill checks exact origin
  twice; payment items refuse fill fail-closed; scrub every error path.
- **workspace:** same-trust file groups — protected (no access), system-managed (read-only),
  agent-managed (read/write). The Ubuntu-native sandbox environment has one `SandboxPath` and
  deny-by-default env passthrough. Pre-execution chain order is fixed; never log paths, commands,
  contents, or env values.
- **transport:** admission checks bans, allow-list, and mentions before attachment or reply work.
  Session identity comes from transport identity; conversation labels and quoted content are
  untrusted. Outbound and media bounds are fixed.
- **providers:** `llm/` is the model contract; tool packages are never imported from providers.
  Provider-name branches do not belong in routing or agent code. Browser profiles are per-profile
  islands.
- **mcp:** connections are lazy and profile-scoped; the model sees only `tool_search`,
  `tool_describe`, and `tool_call`. Request-scoped server allowlists fail closed. Operator endpoints
  and commands are trusted configuration, not an SSRF/RCE boundary.
- **platform:** strict bounded config plus private dotenv interpolation, mediated mutation and
  reload classification, transactional schema verification, bounded maintenance, fixed logging
  envelope and error codes.
- **plugins:** the manifest/adapter contract is frozen; everything lives under the profile. Install
  pins and provenance are strict, `data/` survives update/install, and `pre_tool_call` fails closed.

## Filing issues

Open an issue with one of the templates in `.github/ISSUE_TEMPLATE/`:

- **Bug report** — Claim, Evidence (repro + exact `file:line`), Scope, Area, Secrets check.
- **Modification request** — Current behavior (exact `file:line`), Proposed change, Motivation,
  Scope, Area, Secrets check.
- **Feature request** — Problem, Proposed shape, Alternatives considered, Scope, Area, Secrets check.

All sections are required. A workflow labels incomplete issues `needs-more-info` and posts a single
sticky comment listing what is missing; editing the issue updates or removes that comment
automatically. Use `gh issue create --template <file> --label <bug|feature|modification>
--body-file <file> --title "..."` if filing from the CLI.

## Pull requests and merging

1. Branch from `master` using a short kebab-case name.
2. Make a small, cohesive change grouped by responsibility.
3. Run the validation commands above and record the results in the PR template.
4. Open a PR using `.github/PULL_REQUEST_TEMPLATE.md` and request review.

PR and merge rules:

- The default branch is `master`; direct deletion and force-pushes are blocked.
- A PR is required. The required status check is **`test`**, with strict branch-up-to-date policy
  (`go test -tags sqlite_fts5 ./...`).
- **PRs authored by the repository owner** require only the passing `test` check.
- **PRs from other contributors** require approval from the code owner (`@jonahgcarpenter`), with
  stale reviews dismissed on push, approval of the latest push, resolved review threads, and an
  extra approval for unattributed changes.
- Merge commits, squash merges, and rebase merges are allowed; the head branch is deleted on merge.
  Auto-merge is disabled.
- Tags and releases are protected and may be published only by the repository owner.

## Changing contracts

- Database/schema changes require explicit operator approval before implementation. Add an ordered
  migration and keep the approved `schema.sql` baseline in sync; never rewrite or delete an
  operator database.
- Do not rename external tools, commands, routes, JSON fields, environment variables, log keys, or
  persisted formats in an internal refactor. Add a new path and keep old formats readable where a
  migration is required.
- Session, memory, soul, vault, cron, and MCP storage formats are contracts documented in the area
  `AGENTS.md` files; update the guide when behavior changes.

## Security and secrets

Endpoints, catalogs, commands, and credentials are trusted operator configuration, not a hardened
boundary — still treat them as sensitive. Never include tokens, credentials, prompts, message
contents, URLs, or raw errors in issues, PRs, logs, fixtures, tests, or docs. When adding a
failure mode, add a package-level `*config.CodedError` sentinel in that package's `errors.go` and
propagate it with `%w`; never log raw error text.

## Tests

- Use synthetic principals and obviously synthetic fixture data only.
- Use temporary approved-schema databases/files, never `.oswald/` runtime state.
- Use fake clients, transports, and local HTTP handlers; never live services or credentials.
- Use explicit clocks and joined goroutines for time/background behavior.
- Test behavior contracts: state transitions, bounds, error codes, and rollback/replay paths.
- Keep hot-path benchmarks synthetic, deterministic, and in the package they measure.
