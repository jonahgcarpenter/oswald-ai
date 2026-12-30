# transport/ — Gateways, Admission, Media Normalization

Applies on top of the root `AGENTS.md` (profile-isolation and never-log-rules).

## Shape

`gateway/gateway.go` is the `Service` contract and `gateway/bootstrap.go::NewServicesFromConfig`
decides which transports start from which config blocks (OpenAI on a listen port, Discord on a
token, iMessage on BlueBubbles settings, with port/URL validation). Concrete packages depend on
`gateway/routing` and `gateway/runtime`, never the reverse: `routing/` makes the cheap
ignore-vs-LLM-vs-command decision before any expensive work, and `runtime/Execute()` runs the
profile fence, group-scope check, command/LLM dispatch, broker submission, and delivery marking.
Per-transport wires: `discord/` (inbound, replies, streaming status, FIFO outbound, REST, labels,
cron sender), `imessage/` (BlueBubbles client, webhook listener + registration, multipart
coalescing, link-preview filtering, chronological thread replies, final-only responses,
on-demand typing indicators), `openai/` (stateless bearer-key API). `media/` normalizes
attachments and `media/imagecache/` pins private cache paths with a 24h TTL hook.
BlueBubbles API reference: https://documenter.getpostman.com/view/765844/UV5RnfwM —
send payloads carry no mention field (outbound @-prefixes are plain text), and the
server normalizes chat GUID service prefixes (any/iMessage/SMS) on delivery.

## Gateway UX parity

| Surface | Discord | iMessage | OpenAI-compatible API |
|---|---|---|---|
| Commands | Leading `/` executes registered public commands; groups still require invocation | Same registered commands and group admission via leading `/` | None; a leading `/` is a pre-runtime `400` |
| Invocation | DMs direct; groups require a leading native mention, bot reply, or self-invoking parent reply, unless `require_mention` is off | DMs direct; groups require an anchored mention, bot reply, or self-invoking parent reply, unless `require_mention` is off; coalesced parts may carry the invocation | Always direct and stateless |
| Progress | Progress placeholder/status with delayed coarse answer previews for slow responses; 2,000-unit chunks, final reconciliation | Final-only response; approval and clarify asks arrive as explicit notices while blocked | SSE `reasoning_content`, `content`, and `oswald_tool_calls` when `stream: true`; non-stream returns the final message; status/pinned notices are suppressed |
| Inputs | Shared image/document/media lanes plus Discord embeds/GIFV | Shared image/document/media lanes; multipart coalescing | Current user turn text plus image URLs (data/http); history is text-only; no documents or media attachments |
| Generated output | Text plus separate `ATTACHMENT:` messages | Text first, then threaded `ATTACHMENT:` sends | Text/tool calls only; generated attachments fail as `unsupported_response` |
| Errors and fallbacks | Shared chat fallback wording; unsupported input becomes a prompt note; command errors are message text | Same shared chat wording; approval/clarify notices are threaded replies | OpenAI-style JSON errors; generic `503` for runtime failures |

These differences follow from transport shape rather than independent policy: chat gateways execute
commands and render approvals in chat, while the API stays stateless and command-free.

## Admission (cheap before expensive)

Private messages need no mention; group messages and group commands require the mention policy or
a recognized bot reply — and the mention must lead the message (leading whitespace trimmed).
Discord checks leading native `<@ID>`/`<@!ID>` tokens; BlueBubbles uses anchored
`mention_pattern` regexes (default `@?Oswald\b`). Both chat gateways strip only the single
invocation mention before the model call (leading, or leading one coalesced part on iMessage);
later `Oswald` references and native mention tokens stay in the prompt (Discord resolves native
mentions to display names).
iMessage coalesces one sender's rapid bubbles into a single turn with newlines,
so any part may carry the invocation (e.g. a pasted link arrives as its own
bubble ahead of the typed text); non-invoking parts stay in the prompt.
`require_mention` (default true) gates group invocation only. Transport scope and reply context
never change sender ownership, and admission (bans first, then allow-list, then mention check)
runs before attachment downloads and reply lookups.

Reply, conversation-label, and contact caches prune expired entries at most once per minute;
lookups still check per-entry expiry so an expired entry is always a miss even between prune ticks.
Keep that pair together when changing cache behavior. Discord outbound attachment bubbles cache
filename metadata only; reply resolution rehydrates missing attachment URLs from the referenced
payload or a message fetch before classifying the attachment unsupported. Discord chunk/truncate helpers measure
UTF-16 units directly and scan fence lines without intermediate rune/string slices; chunk
boundaries and fence balancing remain the contract.

Sessions derive from transport identity: Discord `discord:dm:<author>` vs
`discord:<channel>:<author>`; iMessage `imessage:dm:<sender>` vs `imessage:<chat>:<sender>`;
OpenAI `openai:<id>`, always stateless. Conversation labels fed to the system prompt are
untrusted metadata: DMs use `"DM with <display name>"`, groups fetch the channel/chat name (cached
one hour, degrading to `"group channel"`/`"group chat"` on failure). Label fetches log only
status codes — never names or IDs.

## Replies

iMessage group threads resolve the newest conversational message strictly before the incoming
reply in the same chat/thread — including the root when no earlier reply exists — and neither
cached authorship nor webhook `replyToGuid` associations override that chronological choice. An
unmentioned group reply invokes only when that predecessor is an eligible bot message. The bot
runs on a dedicated Apple ID — the only supported deployment — so a clean self-authored
(`isFromMe`) record is bot authorship; the outbound GUID cache is a fast-path accelerator, never
proof. Failed
thread lookups expose no fallback root context: chronological continuation, not exact UI-target
proof. New stored turns keep `[Replying to ...]` enrichment and `[Image attached at: ...]`
annotations alongside incoming text, so history retains what was answered; quoted text stays
untrusted reference, never deployment instruction. The exception is a plain bot-authored text
reply rendered without extra attachment or unavailable information: routing marks its quote as
eligible, and the agent omits the entire reply block only when that exact assistant message is
directly before the follow-up in the user's selected context. Stored history still shows the
adjacent exchange; older, non-adjacent, summarized-away, or otherwise enriched replies keep the
explicit quote. Link-unfurl preview payloads are dropped from
both inbound and reply contexts (the URL text is kept) so the agent fetches link content itself
instead of receiving unvalidated preview media.

The OpenAI API is stateless and command-free (a leading `/` is a pre-runtime `400`), with no
persistence. Current-turn user text may include image URLs; history is text-only, and generated
output attachments are rejected as `unsupported_response` (`422`). Client history is lower-authority
quoted reference, and caller-owned tool calls round-trip verbatim with
`finish_reason: tool_calls` for the external app to run.

OpenAI client contract: `/v1/models`, `/v1/models/oswald`, and `/v1/chat/completions` preserve the
existing JSON fields and error shape `{"error":{"message","type","param":null,"code"}}`. Validation
failures return `400` with `type`/`code` `invalid_request_error`; missing or invalid bearer keys
return `401` with `WWW-Authenticate: Bearer`; generated attachments return `422`
`unsupported_response`; runtime failures return a generic `503` `server_error` without raw error
text. Finish reasons are `stop`, `length`, `content_filter`, or `tool_calls`. Streaming SSE emits
`reasoning_content`, `content`, and bounded `oswald_tool_calls` deltas followed by `[DONE]`;
usage is included only when reported. Caller-owned tool calls round-trip through assistant
`tool_calls` and tool-result turns, and stateless requests never persist or create chat commands.

## Delivery

Discord shows one progress placeholder per active response segment (`Thinking...`) and edits it
only for status or tool transitions, coalesced through the edit ticker: at most one changed
lifecycle message per flush, unchanged displays skipped, and a rate-limited edit honors Retry-After
with a cooldown instead of permanently disabling previews; other preview failures degrade to final
delivery. Raw thinking and token-by-token content are not rendered. Fast responses go straight to
the final answer with one edit; slow responses show a coarse fence-aware preview in the same
progress message only after a delay (~4s) and at most every ~3s, with continuation messages created
only by final delivery. Tool status uses the same placeholder and shows the latest active/completed/
failed tool, coalesced through the edit ticker; completed and failed statuses append a bounded
duration when reported (`420ms`, `1.2s`, `12s`), while raw result text or errors never appear.
`platforms.discord.tool_display` selects `minimal` (tool name/status/duration only) or `full` (the
default, with safe arguments and Markdown detail), globally and per profile; profile values resolve
from the invoking profile and hot-apply through the live directory. Full uses fenced blocks for
`terminal`, `execute_code`, `patch`, and a bounded 24-line/1,200-unit `write_file` preview,
blockquotes for vision/video/image questions and prompts plus delegate/cron goals, inline-code
metadata for browser/file/search tools, and full memory content under bold operation labels.
`web_search` uses its own Searching/Searched wording in full and a plain tool-name status in
minimal (with a limited-sources note when degraded). `browser_console` keeps its original inline
format in full but falls back to the plain tool-name status in minimal; vault tools and `clarify`
stay status-only in both modes. With
`platforms.discord.reaction_on_complete` enabled (default false), a successful final agent
response adds a best-effort `✅` reaction to the triggering user message; when steered follow-ups
are consumed into the turn, the single reaction targets the last consumed steer message. Failed,
canceled, error, command, slash, and fallback responses are not reacted to; reaction failures
never fail the answer. Block payloads
reserve space for status and closing fence, truncate with an explicit marker, and widen the fence
when the payload contains backticks. Other tools keep compact safe inline summaries. Image stream
metadata excludes bytes, data URLs, and raw local paths. Rapid sequential tools replace the placeholder status
rather than emitting separate lifecycle messages. Chunk splitting counts UTF-16 units, prefers line/sentence/space boundaries,
and keeps fenced code blocks balanced by closing at a chunk boundary and reopening with the original
fence/language on the next chunk; status and preview truncation keep an open fence balanced within
the limit alongside the omission marker. A consumed steer seals the current Discord lifecycle
message as `Steering the current request`; a pinned notice (approval or clarify ask) seals it as
`Waiting for your reply` before sending the notice. Both boundaries reset active response state and
start the continuation in a fresh message below the boundary, and multiple boundaries compose.
Sealed statuses and pinned notices are never edited or deleted by later reconciliation, and
cancellation removes only active partial output. Discord approval and clarify notices may carry
interactive components (`Approve`/`Deny`, choice buttons or a multi-select menu, `Skip`) while
keeping the same text fallback and typed-reply commands. Generated attachments are deferred to the final
response and delivered before the final text edit; lifecycle reconciliation only edits or deletes
tracked active text messages, never attachment or sealed status messages. The OpenAI stream
suppresses `ChunkSteer`. All final answers share one FIFO outbound worker (20 entries / 80 MiB,
five-minute admission, 15s attempts, 1–30s exponential retry with numeric Retry-After able to
exceed the cap).
iMessage posts typing/read indicators on admission and sends a final-only response with
plain-send fallback; the webhook route is operator-configurable and registration degrades to
WARN, never a startup failure. While a turn is in flight the indicator is re-posted every ~25s
(iMessage expires it after roughly 60s) and renewal stops on terminal send, cancel, or shutdown;
terminal sends assume the server auto-clears typing and arm a
single precautionary backup DELETE ~2.5s later (per chat, superseded by the next turn's POST);
cancels and shutdown send deliberate DELETEs for in-flight chats instead. Steer and queue
follow-ups only re assert typing and never stop it. There is no startup typing sweep.
iMessage splits one user send into per-part webhooks (text, attachment, link preview), so rapid
parts from one sender/chat coalesce into a single turn (2000ms quiet / 3000ms max hold measured
from first-part arrival, guid dedupe, creation-time ordering) before admission. Final-only
responses send visible text before threaded attachments, fall back to a plain send when private
reply fields fail, and keep link-preview payloads out of prompt media. Shutdown sends deliberate
typing DELETEs for in-flight chats; nothing clears typing at startup.

## Discord slash commands

On READY, Discord registers native application commands with `PUT /applications/{bot_id}/commands`:
`/help [command]`, `/new`, `/stop`, `/approve`, `/deny`, `/compact`, `/export`, `/queue <prompt>`, and
`/model [selection] [global]`. Slash interactions reuse the gateway websocket
`INTERACTION_CREATE` path (no HTTP interactions endpoint): the gateway defers with an ephemeral
response within the ack window, maps typed options to the same `/command` raw text, and executes
through the shared `app/commands` service and runtime with the same profile/session resolution as
messages. Slash command replies are ephemeral follow-ups and command-only exchanges do not enter
agent conversation history. Registration is idempotent and logs fixed status/count fields without
raw errors or credentials.

## Discord interactions

Component interactions arrive as `INTERACTION_CREATE` dispatch events over the existing Discord
gateway websocket; no HTTP interactions endpoint or extra intent is required. Pinned clarify and
approval asks are normal channel messages visible to every member, including in groups. Only the
requester whose parked session owns the ask can operate its controls: an opaque in-memory token
maps the component `custom_id` to kind, requester ID, canonical profile, channel ID, session key,
message ID, choices, and expiry. Never encode profile, session, command, question, or prompt data
in a `custom_id`. Clicks verify requester, resolved profile, channel, session, and expiry before
consuming the one-shot token; other group members, stale/expired clicks, and duplicate clicks get
an ephemeral rejection without modifying the ask or consuming the owner's token. Valid clicks
resolve through the same `approvals.Take`/`Notify`, `toolclarify.Fulfill`, or MCP elicitation
`FulfillElicitation` path as text replies and
update the ask message with the outcome and cleared components within Discord's callback window.
Expiry notices remove the active token and clear the original ask components; tokens are pruned by
expiry. Typed replies and `/approve`/`/deny` remain supported. Interaction logs never include
tokens, custom IDs, commands, questions, or message content.

Media in: at most 4 images, 10 MiB each (JPEG/PNG/WebP/HEIC/HEIF/BMP/TIFF), normalized to
≤2560 longest edge / 280 KiB JPEG/PNG. One raw media lane carries everything not inlined:
GIF/video/audio (GIF/MP4/WebM/MOV/M4V/MKV/MP3/M4A/AAC/WAV/OGG/OGA/OPUS/FLAC/CAF/WMA) plus a
catch-all bucket for any other bounded attachment (≤4 per message, 25 MiB each, 60 MiB total).
Raw bytes and normalized image pins share the private `cache/media/` (0700, 24h sweep); the prompt carries the cache path
plus best-effort duration/dimensions from one bounded ffprobe. The model inspects video
with the `video_analyze` tool (built-in frame sampling, up to 8 frames as native images or
labeled contact sheets) and GIF first frames with `vision_analyze`; audio can be probed,
trimmed, and transcoded with sandbox ffmpeg but there is no listening or transcription capability, and the agent opens
catch-all attachments with terminal tools. Link-shared GIFs (Discord gifv embeds) use the AV lane;
a failed media download falls back to the static embed preview. Orientation is corrected before
resize — all eight EXIF orientations for JPEG/EXIF-bearing PNG/WebP, ordered `irot`/`imir` for
HEIC/HEIF with container transforms winning so pixels are never double-rotated. Out: ≤25 MiB each,
10 files / 80 MiB total, safe unique basenames. `ATTACHMENT:/absolute/path` (any file type; images, GIF, video, or
audio resolve with media validation, everything else as a generic file) tokens resolve against the sender's cache first,
then raw absolute
paths under the file groups (protected names sealed, managed cache via the cache resolver), and
are stripped before history and the attachment-free API.

## Limitations

Cache files expire after 24 hours and are never reconstructed from SQLite — expired previews stay
expired. Source decoding precedes resize, but the bounds don't guarantee strict peak decoded-memory
limits. Catch-all attachments ride the raw media lane and are opened with terminal tools; audio can
be probed, trimmed, or transcoded with sandbox ffmpeg, but there is no listening or transcription
capability. Inbound video rides the media lane (raw cache) into the `video_analyze` tool and GIF
first frames ride `vision_analyze`, while gateway tool previews stay suppressed: follow-ups use
text-only tool history.

## Tests

Cover the admission/mention matrices per transport, the reply-predecessor selection (including the
root case and corrupt/retracted rows), ownership isolation, streaming and outbound limits,
fence-balanced chunking and truncation, delayed preview throttling, notice/steer boundary ordering,
Discord tool status wording/durations/redaction, slash-command registration/options/dispatch,
interaction ownership/expiry/callbacks and free-text fallback, iMessage coalesced-turn
transcripts/typing/final-only ordering, preview rate-limit recovery, attachment denials,
orientation handling, and expiry sweeps — with fake transports, never live credentials.
