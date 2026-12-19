// Package session_search exposes stored past conversation history to the
// model through bounded, database-backed search and read shapes.
package session_search

import "github.com/jonahgcarpenter/oswald-ai/internal/providers/llm"

// Name is the model-facing past-conversation recall tool name.
const Name = "session_search"

// Definition returns the session_search tool's model-facing description and schema.
func Definition() llm.ToolDefinition {
	return llm.ToolDefinition{
		Name:        Name,
		Description: "Recall past conversations: search or read old Oswald sessions (FTS5), or scroll inside one. Four search shapes, picked by args: `query` = discovery (top-N matching sessions, top result fully hydrated); `session_id` + `around_message_id` = scroll (window of messages around an anchor); `session_id` alone = read a whole session — pass the id segment of an `@session:<profile>/<id>` link (the profile segment is not an argument); no args = browse recent sessions; a fifth reasoning-detail shape uses `session_id` + `message_id` + `reasoning_offset`/`reasoning_limit`. In a group turn you can search and read every profile's messages in that live group (Discord channel or iMessage group chat) merged chronologically with per-message profile/sender attribution, plus every session in your own stored history. Your own non-live group sessions are readable owner-only. Your DMs stay private to you, and other profiles' DMs and other groups are never visible. Results are actual DB messages, no LLM. Pass include_reasoning=true to include assistant traces; fetch unbounded reasoning for one message via session_id + message_id + reasoning_offset/reasoning_limit. Searches conversation history ONLY — when the user gave a direct source (URL, file, contact, live system), inspect that first; never conclude 'not found' from history alone. Use for questions about past conversations: 'what did we do about X', 'where did we leave Y'. When referring the user to a session, write its `link` value verbatim inline (it renders as a titled link).",
		Parameters: llm.ToolParameters{Type: "object", Properties: map[string]llm.ToolParameterProperty{
			"query": {
				Type:        "string",
				Description: "Search query (discovery shape). Keywords, phrases, or boolean expressions to find in past sessions. Omit to browse recent sessions. Ignored when session_id + around_message_id are set (scroll shape).",
			},
			"limit": {
				Type:        "integer",
				Description: "Discovery shape only. Max sessions to return (default 5, max 10). Bump to 5–10 when the topic likely spans several sessions and you want to pick the right one to scroll into.",
				Default:     5,
			},
			"sort": {
				Type:        "string",
				Enum:        []string{"newest", "oldest"},
				Description: "Discovery shape only. Temporal bias on top of FTS5 ranking: omit for relevance-only (exploratory recall), 'newest' for \"where did we leave X\", 'oldest' for \"how did X start\".",
			},
			"detail": {
				Type:        "string",
				Enum:        []string{"adaptive", "full"},
				Description: "Discovery shape only. 'adaptive' (default) fully hydrates the top-ranked result and returns only the exact anchor message for lower-ranked results. 'full' returns bookends and the complete anchored window for every result.",
				Default:     "adaptive",
			},
			"after": {
				Type:        "string",
				Description: "Discovery shape only. Inclusive lower bound on session start time. ISO date/datetime (e.g. 2026-06-01) or relative duration (7d, 24h, 2w = within the last N). Use only when the user names a time frame. sort is a ranking bias, not a bound.",
			},
			"before": {
				Type:        "string",
				Description: "Discovery shape only. Exclusive upper bound on session start time. ISO date/datetime (a date-only value is midnight UTC that day) or relative duration (7d = older than a week). Use only when the user names a time frame.",
			},
			"exclude_session_ids": {
				Type:        "array",
				Description: "Discovery shape only. Session ids already inspected this task. Those sessions and their lineage are omitted so a later query explores instead of repeating the same hit. Cap 20.",
				Items:       &llm.ToolParameterProperty{Type: "string"},
			},
			"session_id": {
				Type:        "string",
				Description: "Read shape. Session to read inside: pass the id segment of an `@session:<profile>/<id>` link. In a live group turn a group id merges every member slice chronologically (per-message profile/sender attribution); the owner may read their own non-live group slice owner-only; a DM id reads your slice only. Pair with around_message_id to scroll.",
			},
			"around_message_id": {
				Type:        "integer",
				Description: "Scroll shape. Message id to center the window on — use match_message_id from a discovery result, or any id from a prior window. The anchor names a message in the addressed slice; group neighbors merge in by timestamp.",
			},
			"window": {
				Type:        "integer",
				Description: "Scroll shape only. Messages to return on each side of the anchor (anchor itself always included). Clamped to [1, 20]. Default 5.",
				Default:     5,
			},
			"role_filter": {
				Type:        "string",
				Description: "Optional. Comma-separated roles to include. Discovery defaults to 'user,assistant' (tool output is usually noise). Pass 'user,assistant,tool' to include tool output (debugging tool behaviour) or 'tool' to search tool output only.",
			},
			"include_reasoning": {
				Type:        "boolean",
				Description: "Optional. Include stored assistant reasoning traces in message results (default false). Long traces are bounded by the result envelope and marked reasoning_truncated; fetch the full trace for one message with session_id + message_id + reasoning_offset/reasoning_limit.",
				Default:     false,
			},
			"message_id": {
				Type:        "integer",
				Description: "Reasoning-detail shape. Assistant message id from a previous result; requires session_id and returns a bounded reasoning chunk. Conflicts with query, around_message_id, window, and role_filter.",
			},
			"reasoning_offset": {
				Type:        "integer",
				Description: "Reasoning-detail shape only. Rune offset into the stored reasoning (default 0).",
				Default:     0,
			},
			"reasoning_limit": {
				Type:        "integer",
				Description: "Reasoning-detail shape only. Max runes to return in this chunk (default 4000, max 8000; envelope may shrink further).",
				Default:     4000,
			},
		}},
	}
}
