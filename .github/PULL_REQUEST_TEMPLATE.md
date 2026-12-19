<!-- Fill each section. Keep secrets, prompts, message contents, URLs, and raw
     errors out of the description, diff, and logs. -->

## Summary

<!-- What changed and why, grouped by responsibility. -->

## Related issue

<!-- Closes #... or N/A -->

## Area

<!-- One of: app, agent, broker, delegate, session, skills, tools, vault,
     workspace, transport, providers, mcp, platform, plugins, repo tooling.
     Delete the rest. -->

## Scope / contract impact

- Database/schema impact: yes / no
- External names affected (tools, commands, routes, log events): yes / no
- Operator state or persisted contracts touched: yes / no

## Verification

<!-- Tagged commands run and results; state what passed and what failed.
     Include go test -tags sqlite_fts5 ./... -->

## Checklist

- [ ] Behavior tests added or updated where applicable
- [ ] `go test -tags sqlite_fts5 ./...` passes
- [ ] `gofmt` and `go vet -tags sqlite_fts5 ./...` clean (`-race` run where practical)
- [ ] Contributor docs (`AGENTS.md` / area guide) updated; `README.md` untouched unless requested
- [ ] No secrets, prompts, message contents, URLs, or raw errors included
