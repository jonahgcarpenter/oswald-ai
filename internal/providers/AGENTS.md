# providers/ — Model Contract and Backend Clients

Applies on top of the root `AGENTS.md` (never-log-rules especially: queries, URLs, bodies,
headers, credentials). Tool packages must never be imported from here.

## Shape

`llm/` is the model contract only: `types.go` (`Chat`/`Embed`, `Chatter`/`Embedder`,
public request/response types), `models.go` (`ModelEntry`), `errors.go`
(`ChatHTTPError` plus retry classifiers `IsPermanentChatProviderError` for 4xx minus
408/425/429, typed `RetryableStreamError` for one-shot stream retries, `IsContextLengthExceededError`).
Backends live underneath and all implement `llm.Chatter`:

* Transport selection lives in `internal/platform/config/transport.go`: provider/model
  auto-detection from the embedded catalog (canonical base URL/name matching) plus explicit
  `providers.<name>.default_transport` and `providers.<name>.models.<id>.transport` overrides.
  Resolved transports: `chat_completions`, `responses`, `anthropic_messages`,
  `gemini_generate_content`. Clients are cached per provider/endpoint/credential/transport; no
  provider-name branches live in routing or agent code.
* `llm/api/` is the broad OpenAI-compatible client (`Client`, formerly `GatewayClient`):
  sync-first `POST /v1/chat/completions` and `POST /v1/embeddings` with Bifrost async
  submit/poll fallback, SSE streaming (`data:` lines, 1 MiB scanner buffer,
  index-sorted `delta.tool_calls` with missing-index disambiguation, `[DONE]`
  terminates, `stream_options.include_usage`, empty final chunks never erase the
  terminal reason), tolerant wire (`arguments` string or
  object, `content` string/parts/null, `finish_reason` normalized via
  `llm.NormalizeFinishReason`, `error` string/object plus `detail`/`message` shapes, `required:[]` always emitted
  explicitly, usage with `completion_tokens_details`/`output_tokens_details`
  reasoning nests), and once-only alias retries (`max_tokens` →
  `max_completion_tokens`, drop `parallel_tool_calls`). Auth is bearer plus virtual
  key, plus `ChatGPT-Account-Id`/`originator` when set and `x-opencode-session`
  affinity. Tool wire names derive from correlated invocation IDs.
* `llm/api/responses.go` is the generic phase-aware OpenAI Responses transport
  (`ResponsesClient`): assistant history preserves `commentary`/`final_answer` phases,
  function calls/outputs preserve correlation across iterations, `response.failed`/incomplete
  streams map to typed retryable errors or canonical finish reasons, and usage carries cache/reasoning buckets.
* `llm/anthropic/` speaks native Anthropic Messages (`/v1/messages`) and `llm/gemini/` speaks native
  Gemini `generateContent`/`streamGenerateContent`, including tools, thinking, usage, and model listing.
* `llm/chatgpt/` owns the ChatGPT subscription transport: profile-scoped OAuth tokens under
`<profile>/providers/<name>/auth.json` (0700/0600, flock refresh fence, single-use rotation),
browser PKCE on `127.0.0.1:1455` with device-flow fallback, per-request bearer resolution with
coalesced refresh, and a static catalog fallback when the live listing is unavailable.

`llm/claude/` owns the Claude subscription transport through the official Agent SDK path: no
token storage, `claude auth status --json` gate, request-scoped `claude -p --output-format
stream-json` child with credential/override env stripped, static catalog for listings.

`web/` holds the shared `Searcher` contract, query/result normalization, and the
Brave-primary/SearXNG-fallback selector. `web/brave/` posts the LLM-context endpoint (8 URLs,
~3,072-token budget, 30s attempts, 50/sec rolling limiter, retry only when the 429 burst resets
within a second). `web/searxng/` queries first-page JSON with 8s attempts and same-origin
redirects. `image_generate/` is a dedicated serialized client (single-flight permit,
250ms history polling, `/free` model unload with 10s detached cleanup) driving fixed FLUX.2
Klein 4B distilled graphs: pinned GGUF UNet, Heretic Qwen3-4B `flux2` encoder, FLUX.2 VAE and a
pinned uncensored LoRA, euler/Flux2Scheduler, 4 steps, CFG 1, zeroed negative conditioning,
fresh seed per generation. Image-to-image attaches the scaled source as a reference latent to
both conditionings for instruction-driven edits.

`browser/` drives one on-machine headless Chromium per profile over CDP (`cdp.go` multiplexed
websocket, `cdp_page.go` one page target, `launcher/` scrubbed env and either a protected
single-slot persistent profile under `<profile>/browser/user-data` (default) or ephemeral
`cache/browser/profile-*` dirs (`persist_profile:false`), `safety/` URL/secret policy). Profiles
are islands: sessions never cross profiles. Persistent launches hold an exclusive profile lock,
remove only stale Chromium transient singleton links (`SingletonLock`/`SingletonSocket`/
`SingletonCookie`) before start, and fail closed if the singleton names a live process on the
same host; cookies and user data are never auto-deleted. The launcher watches child exit with a
single `Wait` goroutine, drains a bounded sanitized stderr tail for typed startup errors (never
raw logs), terminates Chromium's whole process group on release/failure, and treats release as
idempotent. The container image runs under `tini` as PID 1 so orphaned Chromium descendants are
reaped and Kubernetes SIGTERM still reaches `oswald-server`. `backend*.go` owns navigation with
commit/readiness waits, bounded settle, partial-load degrade, structured net-error reasons,
challenge classification, bounded text excerpts, ref-addressed interaction, console buffers,
dialog tracking, screenshots with optional box annotation, and a trusted `VaultEval` lane that
bypasses only the `restrict_evaluate` denylist. Spills hash-name into
`cache/browser/scratch-<hash>.txt`; the hourly prune hook reaps idle sessions and day-old spills
and never deletes the persistent profile. Startup sweeps orphaned ephemeral `cache/browser/profile-*`
dirs and stale reset `browser/staging-*`/`browser/previous-*` copies even when browser tools are
disabled; the active `browser/user-data` slot survives untouched. Page-open failure releases the
launch through the same path, so persistent profiles survive and only explicit operator reset
replaces them.

## Bounds that bite

Streaming clients accumulate text/thinking/tool arguments in builders (no growing `+=`), and the
gateway/ChatGPT/Claude stream readers decode each wire payload once before dispatching event types;
preserve the existing delta callbacks and error/malformed counting when editing those readers.
Queries: ≤400 runes, ≤50 words, valid UTF-8, no control chars. Provider bodies ≤2 MiB; the first
50 candidates normalize to at most 50 results, max 2 per hostname, 16 KiB model envelope, with
localhost/private/link-local destinations dropped and tracking params stripped. Retry once for
explicit 408, eligible short-window 429, and selected 5xx — never for ambiguous metered or
malformed successes; a clean empty fallback is not degradation.

ComfyUI requests control only prompt, ratio (1280×720 / 1024² / 720×1280), and optional source.
Output is PNG/JPEG/GIF/WebP ≤8 MiB with dims ≤8192 and MIME plus decode-config validated.
Timeouts start after caller-cancelable permit acquisition, and upstream cancellation always
interrupts provider work.

Browser bounds: one command timeout (floor 5s, default 30s; 60s open, 120s first open),
compact-snapshot threshold (floor 1,000 runes, default 15,000, full tree capped at 2M chars),
session inactivity reap (floor 30s, default 120s; persistent profile survives reap). URLs are fail-closed: https only unless
`allow_insecure_urls`, loopback/private/link-local/CGNAT plus cloud-metadata hosts blocked
unless `allow_private_urls`, secret-bearing query params refused, login-flow params
(`token`/`auth`/`code`) allowed. Post-navigation landings revalidate with about:blank parking;
eval pre-screens embedded URL literals and post-checks `location.href`. `restrict_evaluate`
(default off) adds the sensitive-primitive denylist; the vault lane bypasses only that flag.

## Tests

Cover wire-shape fidelity, retry classifiers, fallback/degraded accounting, graph validation, and
timeout/cleanup behavior with local HTTP handlers and fake servers — never live credentials.
