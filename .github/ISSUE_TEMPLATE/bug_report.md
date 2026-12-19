---
name: Bug report
about: Something broken in Oswald AI
labels: bug
---

<!-- Fill each section. An issue missing a required section or an exact
     file:line in Evidence will be labeled needs-more-info until updated.
     File with: gh issue create --template bug_report.md --label bug --body-file <file> --title "..." -->

## Claim

<!-- One sentence: what is broken. -->

## Evidence

<!-- Minimal repro steps from a clean state, verified on the current base.
     Include the exact file and line where the behavior manifests
     (e.g. internal/agent/agent.go:412) and the commit you reproduced on. -->

- Commit:
- Repro:
- Exact line:

## Scope

<!-- Answer each (schema/external-name changes need explicit approval):
     - Database/schema impact: yes / no
     - External names affected (tools, commands, routes, log events): yes / no -->

## Area

<!-- One of: app, agent, broker, delegate, session, skills, tools, vault,
     workspace, transport, providers, mcp, platform, plugins. Delete the rest. -->

## Secrets check

<!-- Confirm: no tokens, credentials, prompts, message contents, URLs,
     or raw errors are included anywhere above. -->
