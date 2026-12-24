# Oswald AI - Uncensored Digital Servant

> Fully local, fully uncensored, with no paid API required.

## Overview

Oswald AI is a local-first, self-hosted assistant that brings your chosen language model to iMessage, Discord, and a OpenAI-compatible API.
It combines tools, private profile memory, conversation continuity, image understanding, and connected services while keeping you in control of your data.

A harness can't make a model uncensored — that property lives in the model weights and how it was trained, not in the code around it. What the harness can do is stay out of the way: Oswald adds no content filters, no moderation layers, and no safety moralizing of its own, so whatever model you point it at speaks exactly as it was built to. It was designed with running an uncensored model in mind, and self-hosting means no provider ever stands between you and your model.

## Features

- Chat through iMessage, Discord, or the OpenAI-compatible API
- Send text, images, animated GIFs, and replies with quoted context
- Search the web, generate and edit images, and use connected MCP tools
- Remember your preferences, projects, and other useful details across conversations
- Keep continuity in long conversations and search earlier conversation details

## Usage

### Discord/iMessage Bot

In DMs or direct chats, send any message:

```text
What is the current weather?
```

In server channels or group chats, start your message with a mention of Oswald:

```text
@Oswald What is the capital of France?
```

You can also reply to any message and mention Oswald to include that message as context:

```text
[Replying to Jonah: "The capital of the US is New York"]
@Oswald Is this true?
```

Recognized direct replies to Oswald can continue the conversation without another mention:

```text
[Replying to Oswald: "The Cincinnati Bengals are easily the best team in the NFL"]
Can you elaborate on that?
```

### API

Oswald also serves an OpenAI-compatible API on loopback by default (`127.0.0.1:8000`,
configurable via `api_host`/`api_port`), authenticated per profile with the bearer key in
`OPENAI_API_KEY`:

```bash
curl http://127.0.0.1:8000/v1/chat/completions \
  -H "Authorization: Bearer $OPENAI_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"model": "oswald", "messages": [{"role": "user", "content": "Hello Oswald"}]}'
```

Conversations over the API are stateless — nothing is stored — and responses are text-only:
no attachments and no slash commands.

To use Oswald as a Home Assistant voice assistant, see
[has-oswald-conversation](https://github.com/jonahgcarpenter/has-oswald-conversation)

## Chat Commands

Chat commands are gateway-level slash commands. They are handled before requests reach the model.

Typed slash commands in Discord servers and iMessage groups must start with a mention of Oswald.
Discord also exposes the same commands as native slash commands.

| Command    | Usage             | Description                                                                                            |
| ---------- | ----------------- | ------------------------------------------------------------------------------------------------------ |
| `/help`    | `/help [command]` | List available commands or show usage for one command.                                                 |
| `/new`     | `/new`            | Start a fresh session; replies with the conversation's model (with context window). |
| `/stop`    | `/stop`           | Stop the currently running response in this conversation without removing queued prompts.              |
| `/approve` | `/approve`        | Approve the pending terminal command awaiting review.                                                  |
| `/deny`    | `/deny`           | Deny the pending terminal command awaiting review.                                                     |
| `/queue`   | `/queue <prompt>` | Queue a prompt for the next turn instead of steering the running turn (plain messages steer by default; unconsumed steers auto-run next). |
| `/model`   | `/model` <br> `/model <provider>` <br> `/model <provider>/<model>` <br> `/model <provider>/<model> --global` | Show the conversation's model (with context window) and providers; list a provider's models; pin this conversation to a model (survives `/new`, applies from the next turn); set the profile default and pin. |
| `/compact` | `/compact`        | Summarize this session to markdown; applies to the next reply (auto-fires at 70% context).            |
| `/export`  | `/export`         | Export this session's history as a JSON file: system prompt, delivered messages, compacted originals, and the active compaction summary. Current session only; never modifies history. |

## CLI Commands

Operator commands run from a terminal against your `.oswald/` root.
Use `--help` for more clarification — `oswald <group> --help`,
or `oswald <group> <command> --help` for a specific command.

| Command              | Description                                                                               |
| -------------------- | ----------------------------------------------------------------------------------------- |
| `oswald setup`       | Seed a first-install root, guided-configure interactively (`--interactive`), or bootstrap from `OSWALD_SETUP_*` variables (`--from-env`); never overwrites. |
| `oswald restart`     | Restart the running service in place (same pod) after load-bearing edits.                 |
| `oswald profile`     | Create, rename, or remove named profile subtrees.                                         |
| `oswald mcp`         | Manage profile MCP servers, including OAuth authorization.                                |
| `oswald gateway`     | Manage gateway routing and profile routes.                                                |
| `oswald platforms`   | Manage gateway platforms (listeners, admission), per-channel model routes, and Discord tool display (`tool-display`). |
| `oswald providers`   | Manage LLM providers.                                                                     |
| `oswald model`       | Manage model selection.                                                                   |
| `oswald delegation`  | Manage subagent model routing.                                                            |
| `oswald api`         | Manage the per-profile OpenAI gateway credential (never printed).                        |
| `oswald tools`       | Manage `web-search`, `image`, `browser`, and `terminal` backends.                         |
| `oswald plugins`     | Manage per-profile plugins (install, update all/single, remove); installed CLIs run by bare name in `terminal`. |
| `oswald skills`      | Manage per-profile skills (install with optional group, update all/group/single, remove). |
| `oswald runtime`     | Inspect and set runtime options (applies live).                                           |
| `oswald retention`   | Inspect and set session inactivity and prune retention.                                   |
| `oswald config`      | Inspect effective configuration and validate files; never writes.                         |
| `oswald env`         | Manage the private per-profile `.env` (names only, never prints values).                  |
| `oswald help`        | Show top-level CLI usage.                                                                 |

## Documentation

Everything resides in [`AGENTS.md`](AGENTS.md).

## Inspiration

Oswald takes inspiration from other harness projects like Hermes-Agent, OpenClaw, and OpenCode, so some concepts —
slash commands, tool bridges, layered agent docs — may look familiar. Those projects were
too complex for my needs, carrying functionality I wasn't looking for while missing some
features I wanted. Oswald is the simpler shape I was after, and building it rather
than adopting an existing project gave me a hands-on way to learn about AI — it's a
personal project I run for family and friends.

## License

MIT. See [`LICENSE`](LICENSE).
