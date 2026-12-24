# `oswald setup`

Seed a first-install configuration root, or create one through the guided
interactive or environment-bootstrap flows.

## Commands

| Command | Syntax | Effect |
|---|---|---|
| `setup` | `usage: oswald setup [--interactive \| --from-env]` | default seeds missing `config.yaml`, `.env`, `SOUL.md`, and `profiles/`; never overwrites existing content |
| `--interactive` | `oswald setup --interactive` | guided first-run flow: prompts for provider URL, optional provider key, default model, optional API key, Discord token, and optional BlueBubbles URL/password |
| `--from-env` | `oswald setup --from-env` | non-interactive initial bootstrap from allowlisted `OSWALD_SETUP_*` variables |

## Notes

- Default seeding is safe to rerun: files that exist are kept, and private
  permissions are repaired in place with a warning.
- `--interactive` and `--from-env` write `config.yaml`, `.env`, and `SOUL.md`
  only when `config.yaml` and `.env` are both absent. They validate a candidate
  first, roll back files created during a failed write, and never overwrite an
  existing file.
- `--from-env` requires `OSWALD_SETUP_PROVIDER_URL` and `OSWALD_SETUP_MODEL`;
  optional variables are `OSWALD_SETUP_PROVIDER_KEY`, `OSWALD_SETUP_API_KEY`,
  `OSWALD_SETUP_DISCORD_TOKEN`, `OSWALD_SETUP_BLUEBUBBLES_URL`, and
  `OSWALD_SETUP_BLUEBUBBLES_PASSWORD` (URL and password must be supplied
  together). These variables are initial-setup-only and are not runtime
  overrides.
- Takes no `--profile`: it provisions the default root, under which named
  profiles are later created with `oswald profile create`.
- After setup, verify with `oswald config validate` and
  `oswald providers status`.

## Failures

- Existing `config.yaml` or `.env` with `--interactive`/`--from-env`:
  refused with `app_setup_already_configured`, existing files untouched.
- Missing required bootstrap variables, invalid URLs/values, or unsafe paths:
  exit 1 with a classified diagnostic and no partial configuration left behind.
