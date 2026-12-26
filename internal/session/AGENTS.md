# session/ — Delivery-Gated Memory, Soul Binding, Markdown Compaction

Applies on top of the root `AGENTS.md` (operator-state and persisted-contract invariants).

## Shape

`memory/store.go::ProfileStore` owns one trusted profile's `state.db` (open/close, helpers); `memory/sessions.go` owns session scope and file memory; `memory/delivery.go` owns delivery gating (`markDelivery`, `MarkDelivered/Failed`, paging, compaction flags); `memory/history.go` owns turn append plus wire encoding; `memory/search_types.go` holds search contracts, `memory/search_index.go` the lineage helpers, `memory/search_query.go` discovery and listings, `memory/search_scroll.go` windows and transcripts, and `memory/export.go` the read-only current-session export snapshot. `memory/files/store.go` owns the disk `USER.md`/`MEMORY.md`
pair; `soul/store.go` binds read-only policy; `compaction/` (plus `compaction/budget/`) summarizes
delivered turns to markdown in the agent lane. Package names stay `memory` /
`compaction` / `soul` / `budget` / `files`; `session` is only the grouping.

## Delivery gating (the core idea)

Every turn writes all rows **inactive** first: user message, assistant tool requests, tool results,
final assistant message, owning one contiguous `[userMsgID..turnID]` range. `MarkSessionDelivered`
flips the range active; `MarkDeliveryFailed` leaves it inactive and excluded. Reads, compression,
and search all gate on delivered rows only — pending delivery is a barrier everywhere, which is
why late success must invalidate any summary or receipt that may have omitted the repaired turn,
while late failure can never undo success. Compaction additionally flags summarized ranges
`compacted=1` (`MarkSessionTurnsCompacted`); context reads exclude flagged rows while search
keeps finding them.

`/new` is bookkeeping, not deletion: it ends the open session and bumps the generation high-water
mark in `conversation_generations`. Transcripts, summaries, locks, and receipts stay stored and
searchable until the session is pruned. Maintenance has two bounded phases per pass (≤100 sessions
each plus ≤100 timed-out exchanges, 15-minute pending timeout, passive WAL checkpoint). Delivery and
maintenance keep the hot SQL set-based: the session ledger refresh is one aggregate usage query,
`state_meta` prefix cleanup uses primary-key range predicates (never `substr(key,1,?)` scans), and
discovery joins turn metadata only when the requested role filter includes `tool`. The pass is:
`session_retention.inactivity` (default 12h, sliding activity window) marks an open session ended
without deleting its transcript; then any ended session (`expired` or `/new`) older than
`session_retention.prune` (default 14d) measured from `ended_at` is deleted together with all of its
messages, per-session `state_meta`, and compression locks. Child sessions are reparented to the
deleted session's parent before deletion; `session_model_usage` cascades and conversation-keyed
model pins remain. Active sessions are never pruned.

## Persisted shapes

- `oswald:v1:files:<sid>` (≤32 KiB): first-writer-wins frozen USER/MEMORY pair. Both strings
  required; incomplete snapshots fail closed.
- `oswald:v1:turn:<sid>:<id>` (≤256 KiB): correlated user message ID, compact native tool-history
  metadata (version 2), successful tool names, prompt pressure, delivery state, generated-image
  references. Full tool arguments/results and assistant tool-batch content/reasoning live once in
  the exchange's `messages` rows; readers hydrate compact v2 traces from those rows. Legacy version 1
  full traces in this field remain readable unchanged. Per-row bounds: 128 KiB turn/batch text,
  32,768-rune reasoning, 16 KiB tool arguments, 16,000-rune tool results. If compact metadata would
  still exceed the 256 KiB envelope, oldest optional call metadata is trimmed first and readers fall
  back to message rows rather than dropping the turn.
- `oswald:v1:summary:<sid>` (≤64 KiB) and `oswald:v1:compression:<sid>:<from>:<through>:<contract>`
  (≤64 KiB, at most 4 submissions): durable artifacts with source ranges, retry state, exact leases,
  and provider credits.
- `oswald:v1:session_model:<source>:<session_key>` (≤1 KiB): version-1 JSON `{provider, model}`.
  Conversation-keyed so it survives `/new`; runtime-owned, never swept (deliberately absent from
  the `SweepProfile` prefix list), and changed only by setting another model.
- `sessions.origin_json` (≤8 KiB): `{version:1, generation, ttl_seconds, platform/chat/user/profile}`;
  `ttl_seconds` records the session inactivity window at creation, while configured
  `session_retention.inactivity` is authoritative for open sessions at sweep/resolve time.
- Usage: `session_model_usage` is the per-session/per-model/provider/task ledger with canonical
  non-overlapping cost buckets (`input_tokens` uncached, `output_tokens`, `cache_read_tokens`,
  `cache_write_tokens`, informational `reasoning_tokens`) plus `usage_reported_calls` /
  `usage_complete_calls`; `sessions` mirrors the main `task=''` counters and carries the
  `source`/`chat_type`/`chat_id` keys used for derived per-chat rollups. Assistant rows keep
  `reasoning` (canonical per-iteration trace: tool-call rows hold their own iteration's reasoning,
  shared by simultaneous calls in that row, and the final row holds only the final iteration's
  reasoning), `finish_reason` (provider reason), and `agent_stop_reason` (governance/iteration
  override); the four legacy reasoning columns were dropped in schema v2. Tool-call reasoning is
  persisted in the tool-history batch (`assistant_reasoning`) and never replayed into model-visible
  history.

Search is a disposable in-memory FTS5 projection over eligible rows — no new persisted index. The
live session and its forks are excluded from discovery and browse; older lineage generations stay
recallable, deduped to one entry per lineage root. Every profile store owns only its own sessions,
messages, and `state_meta`; cross-profile recall is a read-only request-time union, never a copy or
write across profile databases. In a group turn the owner's projection searches every session in
the owner's `state.db` (owner DMs, all owner groups/channels), while each peer projection is
constrained to the exact live group prefix (the current Discord channel or iMessage group chat).
In a DM turn no peer projection is searched. Group reads merge every live-group member slice
chronologically with per-message `profile`/`sender`/`scope` attribution, omitting the live slice
already in context; an owner session from a non-live group is readable owner-only and never pulls
in peer rows. Peer DMs, peer sessions from other groups, and non-member groups fail closed without
revealing which sessions exist elsewhere. Model-facing times render in the install's zone with an
explicit suffix (UTC storage never changes); discovery headlines use the match instant with the
session opening kept secondary.

## Soul and files (why two mechanisms)

`SOUL.md` (≤1 MiB, profile file else root fallback) is operator policy the model edits as an
agent-owned workspace file same-profile (read-only cross-profile); runtime never copies,
migrates, or deletes it. `USER.md` (≤1,375 runes) and `MEMORY.md` (≤2,200
runes, `§`-separated entries) are system-managed: directly readable, but writable only through
the `memory` tool: one action or 1–20 ordered ops per atomic batch, replace/remove needing exact
unique `old_text`, stable per-target flock files with re-read, validation, synced temp-file
rename, and directory sync. Capacity errors return current entries for consolidation. No
cross-file/SQLite/delivery transaction exists — that absence is deliberate, and external editors
must follow the locks.

Images: at most 4 refs per exchange, 8 per session, and only delivered active-generation refs
load. Turn image preparation/validation/cache I/O runs before the SQLite transaction; invalid,
missing, cache-failed, or excess refs are skipped individually (newest valid refs win the four-ref
budget) with a skipped count rather than rolling back the transcript. Metadata fallback may drop
image refs only after compact-history trimming. Cache files expire after 24h and are never
reconstructed from SQLite.

## Compaction (`compaction/summarizer.go`, `budget/`)

70% of the usable input triggers one blocking markdown call inside the lane head:
`SYSTEM=compaction prompt`, `USER=previous summary (when present) plus session JSON dump of the turns older than the 15K-token keep tail`,
zero tools, plain markdown out. The keep tail (≈15,000 newest tokens, flat across models) stays verbatim beside the summary; older turns are summarized and merged with the previous summary. Long tool results ride projected (head+tail with an explicit marker, attachments as short descriptors); the full text stays persisted and searchable. Over budget (only possible after a model-window shrink) the oldest turns beyond the keep tail are flagged `compacted=1` unsummarized to the 70% line first, then the remainder compacts normally on the session model; dropped turns stay searchable. On success the summarized message ranges are flagged
`messages.compacted=1` (keep tail stays verbatim) and the markdown is cached in memory
per session generation (no DDL, no size cap; restart recomputes from the transcript).
Context reads exclude `compacted=1` rows, so prompt assembly is
`system + markdown-user + keep tail + current`.
`/compact` forces the same call (no-op when history fits the keep tail); the provider-overflow retry shares
it. `ProfileService` only marks delivery (`Enqueue`/`MarkDeliveryFailed`); no worker,
lease, campaign, or low-priority gate remains. Old `oswald:v1:summary/compression`
rows are ignored, never migrated or deleted.

## Tests

Cover pending/delivered/failed gating, late-repair invalidation, `/new` generation fencing, file-op
atomicity under competing writers, claim/lease/publication races, and oversize-turn dead receipts.
`tool_history_bench_test.go` covers tool-result projection fast paths.
