# profileworker/ — Profile-UID Tool Execution

Applies on top of the root `AGENTS.md` (operator state, profile isolation, and never-log rules).

## Shape

The orchestrator (`oswald-server`) keeps gateways, broker queues, model calls, provider
credentials, approvals, and managed stores. It does not execute model-facing filesystem or shell
tools itself. `profileworker` connects to one persistent `oswald-worker` process per configured profile,
supervised by `oswald-host` under the active ownership layout, forwards OS-effect tool calls to
it, and routes review decisions back to the orchestrator. Workers connect to the private
`run/workers/workers.sock`; `Hub` binds connections to profiles exclusively through `SO_PEERCRED`
UID, and `Hub.RunScript` forwards cron scripts into the same worker.

`OSToolNames()` is the exact delegation set: `read_file`, `write_file`, `patch`, `search_files`,
`terminal`, `execute_code`, `process_manage`, and `video_analyze`. The orchestrator keeps the tool
definitions, schemas, normalization, and governance policies; it replaces only their handlers with
`Client.Handler(name)`. The worker rebuilds the same built-in handlers with the profile root and a
restricted context. Add a tool to both sides when its filesystem or process effects must run as the
profile user.

The worker currently runs the same user as the orchestrator in the legacy layout (tests and
development) and uses the profile credential in the active layout through
`ownership.SetProcessCredential`. It creates its own `Workspace`, process manager, document/image
caches, and scoped handlers. It never opens the profile state database, configuration, credentials,
memory store, or gateways.

## Protocol

`Client` and `Serve` exchange newline-free length-independent JSON values through
`encoding/json`'s stream encoder/decoder over private inherited stdin/stdout pipes. The protocol is
internal, versioned by `InitRequest.ProtocolVersion`, and never listens on a network socket. The
orchestrator sends only `init`, `execute`, and internal cancellation notifications; the worker sends
only the `authorize_dangerous` callback while a tool is running.

The protocol carries a `CallContext` containing the authenticated principal and request metadata,
never secrets. Request cancellation is forwarded through the private stream. The worker also exits
when the stream closes and receives `SIGTERM` from the orchestrator on shutdown; it stops tracked
children through `process.StopAll`.

`authorize_dangerous` is the boundary between kernel execution and model review. A worker's
terminal handler runs the deterministic scans locally, then asks the orchestrator for the reviewer
or operator verdict through `workspace.DangerousAuthorizer`. `workspace.AuthorizeDangerous` uses the
orchestrator's normal reviewer, pending approval registry, and parked-notify surface. The worker
never parks an approval or calls a model; after an approval it executes the command locally under
the profile UID. Denials and errors travel back as structured results without executing anything.

## Tests and boundaries

- The in-process tests use `net.Pipe` and `ServeStream` to cover normal tool execution, unknown
  tools, and the dangerous-command callback without requiring a built worker binary.
- `TestSpawnedWorkerExecutesTerminal` runs only when `OSWALD_WORKER_BINARY` names a built
  `oswald-worker`; it verifies the actual pipe process path used by the orchestrator.
- Do not add logging of arguments, command text, file contents, or paths. Worker stderr is reserved
  for fixed process-level failures.
- The worker is not a sandbox manager: it does not create namespaces, mount views, or UID
  mappings. The active ownership layout and the kernel enforce those permissions. Same-trust
  ordinary cross-profile reads remain allowed; protected names and cross-profile writes are not.
