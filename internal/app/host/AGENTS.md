# host/ — Root Installation Supervisor

`host.Run` is the deployment entry behind `cmd/oswald-host`. It is deliberately small: automatic
migration/verification, profile worker supervision, service orchestrator startup, and privileged
CLI mediation. It contains no gateway, model, tool, or store logic.

Order matters: `upgrade.Ensure` and `Verify` run first as root; then the worker Unix socket
directory is created (`run/workers`, setgid service-owned, `0711`) and stale sockets removed.
`cliipc.Start` serves profile sockets while the orchestrator starts as UID/GID 19999 with
supplementary profile groups and only ambient `CAP_CHOWN`, `CAP_SETUID`, and `CAP_SETGID`.
Workers start as their profile UID with `--socket`, connect using kernel peer credentials, and are
restarted after crashes. The supervisor exits when the orchestrator exits; cancellation terminates
orchestrator and worker process trees via `Pdeathsig`/SIGTERM.

Do not put policy, routing, or profile operations in this package. It must remain safe to audit as
the root component. Logs are fixed event names and error codes only.
