package memory

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// discoverIndexed builds a disposable FTS5 projection of eligible stored
// records. Native traces live in state_meta, not messages_fts. The projection
// keeps their search policy intact without changing operator database objects.
func (s *ProfileStore) discoverIndexed(ctx context.Context, owner string, filter SearchFilter) ([]SearchSession, error) {
	excluded, err := s.excludedLineage(ctx, owner, filter.Exclude)
	if err != nil {
		return nil, err
	}
	// The live session and the sessions forked from it are omitted; older
	// generations predate the live conversation and remain recallable.
	// Result rows still dedupe to one entry per lineage root below.
	subtree, err := s.lineageSubtree(ctx, owner, filter.LiveSessionID)
	if err != nil {
		return nil, err
	}
	index, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		return nil, fmt.Errorf("open recall projection: %w", err)
	}
	defer index.Close()
	index.SetMaxOpenConns(1)
	if _, err := index.ExecContext(ctx, `PRAGMA temp_store=MEMORY`); err != nil {
		return nil, fmt.Errorf("configure recall projection: %w", err)
	}
	if _, err := index.ExecContext(ctx, `CREATE VIRTUAL TABLE recall USING fts5(content, tool_name, tool_calls, sender, scope, chat_name, profile, session_id UNINDEXED, message_id UNINDEXED, role UNINDEXED, started_at UNINDEXED)`); err != nil {
		return nil, fmt.Errorf("initialize recall projection: %w", err)
	}
	if err := s.populateRecall(ctx, index, owner, filter, excluded, subtree); err != nil {
		return nil, err
	}
	primary, fallback := compileFTSQuery(filter.Query)
	if primary == "" {
		return []SearchSession{}, nil
	}
	// Temporal preference gently biases relevance instead of replacing it with
	// chronological ordering. Relevance and message id break deterministic ties.
	rankExpr := "bm25(recall)"
	now := float64(s.now().UnixNano()) / 1e9
	var rankArgs []any
	switch filter.Sort {
	case "newest":
		rankExpr = "bm25(recall) * (1.0 + 0.15 / (1.0 + max(0, ? - started_at) / 86400.0))"
		rankArgs = append(rankArgs, now)
	case "oldest":
		rankExpr = "bm25(recall) * (1.0 + 0.15 * max(0, ? - started_at) / (86400.0 + max(0, ? - started_at)))"
		rankArgs = append(rankArgs, now, now)
	}
	query := `SELECT session_id, message_id, role, snippet(recall,0,'[',']','…',24), ` + rankExpr + ` AS rank FROM recall WHERE recall MATCH ? ORDER BY rank, message_id`
	attempts := []string{primary}
	if fallback != "" {
		attempts = append(attempts, fallback)
	}
	for _, attempt := range attempts {
		args := append(append([]any{}, rankArgs...), attempt)
		rows, err := index.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, fmt.Errorf("query recall projection: %w", err)
		}
		seen := make(map[string]bool)
		results := make([]SearchSession, 0, filter.Limit)
		for rows.Next() {
			var id, role, snippet string
			var anchor int64
			var rank float64
			if err := rows.Scan(&id, &anchor, &role, &snippet, &rank); err != nil {
				rows.Close()
				return nil, err
			}
			root, err := s.lineageRoot(ctx, owner, id)
			if err != nil {
				rows.Close()
				return nil, err
			}
			if root == "" || seen[root] || excluded[root] || subtree[id] {
				continue
			}
			seen[root] = true
			summary, err := s.sessionSummary(ctx, owner, id)
			if err != nil {
				rows.Close()
				return nil, err
			}
			if summary == nil || summary.MessageCount == 0 {
				continue
			}
			summary.MatchMessageID, summary.MatchedRole, summary.Snippet, summary.MatchScore = anchor, role, snippet, rank
			results = append(results, *summary)
			if len(results) == filter.Limit {
				break
			}
		}
		iterationErr := rows.Err()
		rows.Close()
		if iterationErr != nil {
			return nil, iterationErr
		}
		if len(results) > 0 {
			return results, nil
		}
	}
	return []SearchSession{}, nil
}

func (s *ProfileStore) populateRecall(ctx context.Context, index *sql.DB, owner string, filter SearchFilter, excluded, subtree map[string]bool) error {
	roots, err := s.searchLineageRoots(ctx, owner)
	if err != nil {
		return err
	}
	roles := filter.Roles
	if roles == nil {
		roles = map[string]bool{"user": true, "assistant": true}
	}
	encodedSelect := `''`
	stateJoin := ``
	if roles["tool"] {
		encodedSelect = `COALESCE(v.value,'')`
		stateJoin = `
LEFT JOIN state_meta v ON m.role='assistant' AND v.key=('oswald:v1:turn:'||m.session_id||':'||m.id)`
	}
	query := `SELECT m.session_id,m.id,m.role,COALESCE(m.content,''),COALESCE(m.tool_name,''),COALESCE(m.tool_calls,''),COALESCE(m.tool_call_id,''),COALESCE(m.reasoning,''),COALESCE(m.finish_reason,''),m.timestamp,s.started_at,COALESCE(s.title,''),COALESCE(s.display_name,''),COALESCE(s.session_key,''),COALESCE(json_extract(s.origin_json,'$.chat_name'),''),` + encodedSelect + `
FROM messages m JOIN sessions s ON s.id=m.session_id` + stateJoin + `
WHERE ` + searchEligible + ` AND s.source IN ('discord','imessage')`
	args := []any{owner}
	if filter.GroupSource != "" && filter.GroupID != "" {
		// Peer projection is constrained to the exact live group slices only.
		query += ` AND s.session_key LIKE ? ESCAPE '\'`
		args = append(args, escapeLikePrefix(filter.GroupSource)+":"+escapeLikePrefix(filter.GroupID)+":%")
	}
	if filter.After != nil {
		query += " AND s.started_at>=?"
		args = append(args, float64(filter.After.Unix())+float64(filter.After.Nanosecond())/1e9)
	}
	if filter.Before != nil {
		query += " AND s.started_at<?"
		args = append(args, float64(filter.Before.Unix())+float64(filter.Before.Nanosecond())/1e9)
	}
	query += " ORDER BY m.session_id,m.id"
	rows, err := s.db.SQL().QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	tx, err := index.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	insert, err := tx.PrepareContext(ctx, `INSERT INTO recall(content,tool_name,tool_calls,sender,scope,chat_name,profile,session_id,message_id,role,started_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer insert.Close()
	previous, skip := "", false
	bufferSession := ""
	var turnRows []historyRow
	for rows.Next() {
		var id, role, content, tool, calls, toolCallID, reasoning, finishReason, title, displayName, sessionKey, chatName, encoded string
		var messageID int64
		var started, timestamp float64
		if err := rows.Scan(&id, &messageID, &role, &content, &tool, &calls, &toolCallID, &reasoning, &finishReason, &timestamp, &started, &title, &displayName, &sessionKey, &chatName, &encoded); err != nil {
			return err
		}
		sender, scope := senderScope(displayName, sessionKey)
		if id != bufferSession {
			turnRows = nil
			bufferSession = id
		}
		if role == "user" {
			turnRows = nil
		}
		turnRows = append(turnRows, historyRow{
			ID: messageID, Role: role, Content: content, ToolCalls: calls, ToolName: tool,
			ToolCallID: toolCallID, Reasoning: reasoning, FinishReason: finishReason, Timestamp: timestamp,
		})
		if id != previous {
			root := roots[id]
			previous, skip = id, root == "" || excluded[root] || subtree[id]
			if !skip && title != "" && (roles["user"] || roles["assistant"]) {
				if _, err := insert.ExecContext(ctx, title, "", "", sender, scope, chatName, owner, id, messageID, "title", started); err != nil {
					return err
				}
			}
		}
		if !skip && roles[role] {
			if role == "tool" {
				// Tool result text stays policy-gated: searchable tool
				// matches come from the owning exchange's history
				// projection below, which honors the stored SearchResult
				// policy. Index the tool name and call arguments only.
				content = ""
			}
			if _, err := insert.ExecContext(ctx, content, tool, calls, sender, scope, chatName, owner, id, messageID, role, started); err != nil {
				return err
			}
		}
		if !skip && roles["tool"] && encoded != "" {
			history, err := decodeProfileExchangeHistoryWithRows(encoded, turnRows, messageID)
			if err != nil {
				return err
			}
			projection := ToolHistorySearchText(history)
			if projection != "" {
				var names []string
				for _, batch := range history.Batches {
					for _, call := range batch.Calls {
						names = append(names, call.Name)
					}
				}
				if _, err := insert.ExecContext(ctx, projection, strings.Join(names, "\n"), "", sender, scope, chatName, owner, id, messageID, "tool", started); err != nil {
					return err
				}
			}
		}
		if encoded != "" {
			turnRows = nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return tx.Commit()
}

// searchLineageRoots resolves lineage from one read so discovery never performs
// a nested database query while the single profile connection has open rows.
func (s *ProfileStore) searchLineageRoots(ctx context.Context, owner string) (map[string]string, error) {
	rows, err := s.db.SQL().QueryContext(ctx, `SELECT id,COALESCE(parent_session_id,'') FROM sessions WHERE profile_name=?`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	parents := make(map[string]string)
	for rows.Next() {
		var id, parent string
		if err := rows.Scan(&id, &parent); err != nil {
			return nil, err
		}
		parents[id] = parent
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	roots := make(map[string]string, len(parents))
	for id := range parents {
		current := id
		for depth := 0; depth < 16; depth++ {
			parent, ok := parents[current]
			if !ok {
				current = ""
				break
			}
			if parent == "" || parent == current {
				break
			}
			current = parent
		}
		roots[id] = current
	}
	return roots, nil
}

// escapeLikePrefix escapes LIKE metacharacters so a group scope prefix matches
// literally before the trailing wildcard.
var likePrefixReplacer = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func escapeLikePrefix(value string) string {
	return likePrefixReplacer.Replace(value)
}
