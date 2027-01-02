# workspace/ — Grouped Files, Sandboxed Shell, Tracked Processes

Applies on top of the root `AGENTS.md` (operator-state and never-log-rules).

## Shape

`workspace.go::Workspace` binds one profile's working directory (`default` = profile root, named =
`profiles/<name>/`) and every file/shell operation resolves through `Resolve()` — absolute, `~/`
(workspace-rooted, never the OS home), and CWD-relative inputs alike. The model-facing tool
surfaces (`read_file` / `write_file` / `patch` / `search_files`, `terminal`, `execute_code`,
`process_manage`, `cronjob_manage`) live in `tools/<name>/`; this package owns the sandbox
primitives they call into — resolution, the pre-execution chain, the reviewer and approved
replay, `process/` tracked sessions, scratch/cache mechanics — plus the guarded terminal
execution entry `command.go::ExecuteCommand` shared with no other caller. `policy/groups.go` owns the file-group classifier, `policy/guard.go` / `policy/shellscan.go` /
`policy/fetchscan.go` / `policy/confinewrite.go` / `policy/envscan.go` implement the pre-execution chain, `review.go` the LLM reviewer,
and `approve_exec.go` the approved replay. `process/sandboxenv.go` owns the sandbox
environment contract: `SandboxPath` (the single Ubuntu-native PATH order) plus a
deny-by-default passthrough (skill `required_env`, config
`tools.terminal.env_passthrough`, registry) resolved against the acting profile's
dotenv scope, with well-known credential names refused and values never logged.

## Containment (the model to hold in your head)

Same-trust file groups (`groups.go::Classify`), not a jail. True isolation means a separate
container; within one install every profile's files are readable, with writes gated:

- **protected** (no access at all): `.env*`, `credentials.*`, `*credentials.json`, `*.pem`,
  `*.key`, `mcp/` at any depth, Oswald browser profile slots (`browser/user-data`,
  `browser/profile.lock`, `browser/staging-*`, `browser/previous-*`, and `vault/` at any profile
  depth), plus `/proc`, `/sys`, `/dev` outside the tree. Reads and writes both fail closed. Cross-profile `state.db*` is protected too (reads redirect to
  `session_search`); same-profile `state.db*` reads are allowed.
- **system-managed** (read-only, writes denied): `memories/` (direct reads allowed; writes go through
  the `memory` tool), `cron/` and the top-level `skills/` tree (direct reads allowed, including
  cross-profile; writes go through the `cronjob_manage`/`skill_manage` tools — nested namesake
  directories stay agent-owned), and everything under `profiles/` for the default profile
  (cross-profile reads allowed except protected names). Outside-the-workspace reads resolve too (container user as
  backstop); outside writes deny. Denials name the group (`protected…` / `system-managed…`
  with `memory`-tool, `skill_manage`-tool, and `cache/scratch/` redirects where apt); `DenyError` stays generic in logs.
- **agent-managed** (read/write): `SOUL.md` same-profile, the entire `cache/` tree (including
  scratch, media, documents, browser spills, processes, and delegation), and everything else.
  `write_file`/`patch` enforce this via `ResolveWrite()`; reads roam. `ownership/` owns the
Unix uid/gid registry, the per-group ownership/mode plan, and the explicit profile ownership
migration planner used by `internal/platform/upgrade` (no operator migration command).

`search_files` stays workspace-rooted (outside paths rejected); the walk skips protected paths and
`.git`/`node_modules`/`__pycache__` plus files over 1 MiB. Working directories (`workdir`,
`ResolveDir`) stay jailed inside the workspace even though reads roam. Symlink-shaped escapes and
unresolvable references still fail closed. `confinewrite` scans shell text (including `cd`
targets, redirection/`tee`/`cp`/`mv`/`sed -i`/`rm`/`touch`/`mkdir`/`dd of=` operands, and Python
`open()` modes plus mutating stdlib/`pathlib` calls) so `echo "rm -rf /"` stays prose while
`sh -c "rm -rf /"` stays live; only write sinks to non-agent groups deny, with `/dev/null` and
the stdio aliases exempt.

`write_file` requires a current full `read_file`/`write_file` in the same request and refuses on
external modification (new files allowed; 2 MiB cap; syntax-checked). `search_files` skips
`.git`/`node_modules`/`__pycache__` and files over 1 MiB. Never log workspace paths, contents,
queries, or command output — native history carries 16 KiB args / 16,000 result runes per call
once in message rows, with compact per-turn metadata capped at 256 KiB. Spawned children never
inherit the server process environment: see Sandbox environment below.

## Sandbox environment (terminal, execute_code, background, cron)

Design intent: the agent should feel at home on a real Ubuntu box. Every sandbox surface
(`terminal`, `execute_code`, `process.Manager.Spawn`, and cron script runs) shares one
construction so behavior never diverges by surface, and `~`/`$HOME`, PATH, caches, and
install directories behave like a stock Ubuntu user account — then the model's Linux priors
are correct and it stops burning turns learning deployment quirks. The default profile's
root plays the `/root` role; named profile roots are user homes; the OS filesystem outside
them is the rest of the machine (readable, writes gated). Keep it that way when editing.

The fixed base: `PATH` from `process.SandboxPath` — the single source of PATH order
(`<root>/.local/bin`, `<root>/.cargo/bin`, node dir, `/opt/oswald`, `/usr/bin`, `/bin`,
`/usr/local/bin`, `<root>/go/bin`, `<root>/plugins/.bin`; missing directories are harmless
entries, first occurrence wins) — plus `HOME` set to the profile root, `LANG`, `TMPDIR`,
`OSWALD_HOME`, `npm_config_prefix` at `<root>/.local`, and allowlisted
`GH_TOKEN`/`GITHUB_TOKEN`. Never append PATH entries at a spawn site; edit `SandboxPath` so
all four surfaces stay identical. User installs shadow system binaries (Ubuntu `.profile`
semantics), while the node dir and `/opt/oswald` stay ahead of system dirs so plugin shims
and the CLI fence keep resolving. Accepted trade-off: an agent-dropped `node` in
`~/.local/bin` shadows the image node for shell children (MCP stdio launches use the
service process env and are unaffected).

Plus the deny-by-default passthrough allowlist resolved against the acting profile's own
dotenv pair (global overlaid with the profile's own; `os.Getenv` fallback only for declared
names). Three sources register names: skill frontmatter `required_env` (on `skill_view`),
operator config `tools.terminal.env_passthrough` (per profile, restart to apply, staged
validation), and installed plugins' manifest `requires_env` (automatic on load) — see
`process/sandboxenv.go` (`SandboxPath`, `SandboxEnvForProfile`, `ProfileSecretScope`,
`RegisterEnvPassthrough`).

Well-known credential and identity names (provider keys, bot tokens, `PATH`/`HOME`,
`OSWALD_*`) can never tunnel into a sandbox; `ResolveEnvValue` skips refused and empty
names silently. The `OSWALD_*` names anchor the `oswald` CLI's profile scope, so command
text may read them but never assign or clear them: `ScanEnvRetarget` (`envscan.go`) hard-denies
inline prefixes, exports, unsets, `env -u`, and a cleared `env -i` environment before the
`oswald` CLI runs, matching the passthrough refusal at the shell layer. Values resolve per
profile at spawn time and are never logged — only
names and counts. `<profile>/plugins/.bin` is the curated channel: only plugin
install/update writes it (system-managed), and each shim sets `HOME` to its plugin's
`data/home`, with API keys arriving through passthrough, not the command line. Ad-hoc
installs belong in the agent-owned `~/.local/bin` (curl, `npm -g`, `pip --user`);
`npm_config_prefix` keeps global npm installs inside `~/.local`, npm's cache and `npx`
(`~/.npm`) and other tool caches (`~/.cache`) stay native and persistent under the
profile root — only Oswald-managed `cache/` artifacts are pruned.

`~` and `$HOME` name the acting profile root on every surface — file tools, shell text
scans, runtime expansion, and cron scripts. The true OS home is outside the workspace:
readable under the same-trust model, write-denied. `OSWALD_WORKSPACE` and `OSWALD_SCRATCH`
are retired from the env but stay on the refusal list so nothing can re-inject them.

## Pre-execution chain (order matters)

`terminal` enforces this order, and `force` cannot bypass the lifecycle portion:

1. Lifecycle scan — supervised-gateway markers and referenced scripts (≤1 MiB, NUL-checked;
   unscannable fails closed).
2. Self-repo git-mutation block when a `.git` dir is present.
3. Confined-write scan plus protected-read scan — write sinks (redirections, `tee`, `cp`/`mv` dests, `sed -i`, `rm`/`touch`/
   `mkdir` operands, `dd of=`, Python `open()` modes and mutating stdlib/`pathlib` calls)
   resolving outside agent-owned groups → hard deny with the group message; path-shaped references to
   protected names (secrets anywhere, cross-profile `state.db`, `/proc|sys|dev`) → hard deny even for
   reads. Profile-scope env assignments (`OSWALD_*`, including a cleared `env -i`) → hard deny so the
   `oswald` CLI always resolves the acting profile. Reads otherwise roam free; non-path secret references
   still escalate via the secret-read reviewer path instead.
4. Foreground detachment refusal (`nohup`, trailing `&`, dev servers, `http.server`) with a
   `background=true` rewrite hint.
5. Normalized semantic layer (line-continuation/`$IFS`/fullwidth folding, quote-aware positions).

Unrecoverable operations (protected-root wipe, mass kill, power control, DROP/TRUNCATE) deny with
a fixed `status:blocked` envelope that neither the reviewer nor `/approve` can clear. Safe `https`
retrieval to the workspace stays allowed; plain-HTTP off loopback, credentialed, secret-bearing,
out-of-workspace, or executing fetches deny explicitly.
Everything recoverable-looking — permission open-ups, decode-pipes, force-pushes, daemon
redirects, hidden unicode, direct store or secret reads — routes to the background reviewer
(fixed verbatim prompt, temperature 0, no tools, 30s bound, command wrapped as untrusted
`<command>` input, strict one-word parse; errors and unparseables escalate).

`APPROVE` executes inline, `DENY` blocks, `ESCALATE` parks a single-flight pending ask and blocks
the tool call on its decision channel until `/approve` / `/deny` signals it (five-minute window;
expiry, `/new`, `/stop`, and restart finalize as denied; unattended transports fail closed without
parking). The waiter replays the identical invocation (`ExecuteApproved`: lifecycle, self-repo,
and the unrecoverable/fetch/confined-write re-checks — skipping only the reviewer step) and the
real output returns as the tool result; denial returns a productive denial tool result so the agent
continues in the same loop. The ask surfaces while blocked as a persistent message outside the turn's lifecycle edits — fenced Discord markdown on streaming transports, a threaded plain-text reply where there is no live stream (iMessage); expiry sends the same kind of follow-up, while /approve and /deny stay silent and let the agent's next reply carry the outcome.

## Processes and cron

`background=true` spawns a tracked session (`session_id`, `persist_on_release`) persisted under
`cache/processes/<id>/`; over-cap foreground runs promote instead of blocking. `process_manage`
(`list|poll|log|wait|kill|write|submit|close|handoff`, prefix match, handoff cap 3) is the only
way to touch them; `write`/`submit` stdin is escape-scanned (confined-write, protected-read,
and profile-scope env). Completed entries are retained 24h
after creation, newest 64 per profile, pruned hourly; `StopAll` kills non-persistent entries before
store close. Output reads stay bounded: `Tail(n)` seeks to the final `n` bytes and `LogLines` streams
offset/limit pagination without loading whole logs; preserve the same line-boundary and
total-count semantics. Pre-execution scans hoist immutable regexes and share one normalized field
scan across protected-root checks.

`cronjob_manage` owns schedules end to end (`create|list|update|pause|resume|remove|run`), accepts
the optional structured `model: {provider, model}` pin (live-validated; `no_agent` rejects it),
supports `enabled_toolsets` and `mcp_servers` allowlists, and rejects flat
`model/provider/base_url` overrides. Scripts resolve under per-profile `scripts/` with stdout
injection, delivery targets the concrete `deliver` object (defaulting to the creating chat). Storage is UTC; event-anchored times resolve arithmetically in
UTC with no zone involved, wall-clock times verify through `TZ=<zone> date` (clarify first only
when the zone is neither stated nor recalled), and every displayed instant carries its zone. Groupchat mentions tap: Discord sends one `<@user> - <name>` message with the body on the next line, iMessage sends a tappable `<profile> - <name>` bubble with the result threaded underneath; DMs never mention.

## Tests

Cover the file-group matrix (same/cross/outside × protected/system/agent × read/write) and
redirect targets, the read-before-write gate, write-sink scan classification (prose vs live,
shell vs Python), profile-scope env retargeting (assign, unset, clear, and safe reads),
reviewer verdicts and escalation, approval replay through every
re-check, process lifecycle/retention, and cron validation.


## Unix ownership boundary (`ownership/`)

Under layout marker `.oswald/control/layout-version` >= 2, the global root is `0771 root:19999`,
control is setgid `0710`, and `profiles/` is `0755`; every profile lives at `profiles/<name>` with
its own UID/GID plus dedicated browser and MCP role UIDs in `.oswald/control/profile-uids.json`.
The orchestrator is UID/GID 19999 with supplementary profile groups. The ownership planner maps
the three file groups into service-readable modes: Protected `0770/0660 root:19999` (browser/MCP
role-owned with service group) for `.env*`, `config.yaml*`, providers, `mcp/`, `browser/`, and
`vault/`; System `0775/0664 root:19999`; Agent profile-owned setgid `0775/0664`; `state.db*`
`0640 19999:profileGID`; profile and `plugins/` roots sticky+setgid. The root supervisor holds
control files and identity metadata; the orchestrator runs unprivileged with only the UID-switch
capability needed for role helpers and workers. Model-controlled processes drop to the profile
UID via `SetProcessCredential`; terminal, execute_code, background processes, cron scripts,
MCP stdio, and Chromium each use their profile/role credential. Under the active layout the
orchestrator delegates the model-facing file/process tools to the persistent profile worker
(`internal/profileworker`); the worker executes as the profile UID and asks the orchestrator only
for dangerous-command review decisions. Control-created agent paths are chowned through
`FixPathForAbsolute`, and startup `Repair*` routines skip tightening when the layout marker is
active. `cliipc/` serves per-profile Unix sockets so a profile-UID CLI forwards protected/system
mutations to root control with `SO_PEERCRED` identity checks.

Installation migration is automatic and lives in `internal/platform/upgrade`; the operator command
has been removed. `startup.Serve` runs `upgrade.Ensure` before loading configuration, opens no
profile state or listeners, and fails closed if the process cannot enforce the active layout or
verification fails. The v1 migration moves legacy root profile artifacts into `profiles/default`,
writes `control/profile-uids.json`, applies the ownership/mode matrix, and writes
`control/layout-version` last; a conflicting `profiles/default` entry fails closed. Migrations are
ordered, locked, and retry safely after interruption. v3 never accepts an active boundary without
root control.

The host supervisor runs as root with only `CHOWN`, `DAC_OVERRIDE`, `FOWNER`, `KILL`, `SETGID`,
`SETUID`, and `FSETID` (KILL is required for profile-UID children; FSETID preserves the setgid bit
on sticky profile roots). It grants the service orchestrator only `CHOWN`, `SETUID`, and `SETGID`
through ambient capabilities; workers and role helpers retain none. Active-layout writers create paths with the
provisional matrix modes and re-home them through `FixPath*`; startup `Repair*` routines skip
legacy chmod tightening. Runtime reads of active SYS/agent paths allow their intended group/
other read bits while still rejecting group/other write, and `state.db*` stays `0640` root:
profile group. The marker is one-way: stop v2 before v3 migrates a shared volume, and never start
an older binary against the converted tree.
