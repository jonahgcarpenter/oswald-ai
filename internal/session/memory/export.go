package memory

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// SessionExport is the persisted snapshot of the active session for one
// profile-scoped conversation. It is read-only and never creates or refreshes a
// session.
type SessionExport struct {
	ID           string
	Platform     string
	ChatType     string
	ChatID       string
	StartedAt    time.Time
	EndedAt      *time.Time
	Generation   int
	SystemPrompt string
	Messages     []SessionExportMessage
}

// SessionExportMessage is one delivered transcript row in an export. ToolCalls
// remains the stored provider JSON until the command layer converts it into
// the stable export shape.
type SessionExportMessage struct {
	Role            string
	Timestamp       time.Time
	Content         string
	Reasoning       string
	ToolCallID      string
	ToolName        string
	ToolCalls       string
	FinishReason    string
	AgentStopReason string
	Compacted       bool
}

// ExportCurrentSession returns the current active session for a conversation
// without advancing its generation, refreshing activity, or creating a
// session. found is false when there is no active session.
func (s *ProfileStore) ExportCurrentSession(ctx context.Context, owner, key string) (result SessionExport, found bool, resultErr error) {
	defer s.measure("memory.profile.export.complete", time.Now(), &resultErr)
	source, err := s.scope(owner, key)
	if err != nil {
		return SessionExport{}, false, err
	}
	tx, err := s.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return SessionExport{}, false, err
	}
	defer tx.Rollback()

	var generation int
	err = tx.QueryRowContext(ctx, `SELECT generation FROM conversation_generations WHERE source=? AND session_key=?`, source, key).Scan(&generation)
	if errors.Is(err, sql.ErrNoRows) {
		return SessionExport{}, false, nil
	}
	if err != nil {
		return SessionExport{}, false, err
	}
	if generation <= 0 {
		return SessionExport{}, false, errSessionGeneration
	}
	id, err := s.activeSession(ctx, tx, owner, key, generation)
	if errors.Is(err, sql.ErrNoRows) {
		return SessionExport{}, false, nil
	}
	if err != nil {
		return SessionExport{}, false, err
	}

	var startedAt float64
	var endedAt sql.NullFloat64
	result = SessionExport{Generation: generation}
	if err := tx.QueryRowContext(ctx, `SELECT s.id,s.source,COALESCE(s.chat_type,''),COALESCE(s.chat_id,''),s.started_at,s.ended_at,COALESCE(p.prompt,'') FROM sessions s LEFT JOIN system_prompts p ON p.hash=s.system_prompt_hash WHERE s.id=?`, id).Scan(
		&result.ID, &result.Platform, &result.ChatType, &result.ChatID, &startedAt, &endedAt, &result.SystemPrompt,
	); err != nil {
		return SessionExport{}, false, err
	}
	result.StartedAt = secondsToTime(startedAt)
	if endedAt.Valid {
		ended := secondsToTime(endedAt.Float64)
		result.EndedAt = &ended
	}

	rows, err := tx.QueryContext(ctx, `SELECT role,COALESCE(content,''),timestamp,COALESCE(reasoning,''),COALESCE(tool_call_id,''),COALESCE(tool_name,''),COALESCE(tool_calls,''),COALESCE(finish_reason,''),COALESCE(agent_stop_reason,''),compacted FROM messages WHERE session_id=? AND active=1 ORDER BY id ASC`, id)
	if err != nil {
		return SessionExport{}, false, err
	}
	for rows.Next() {
		var message SessionExportMessage
		var timestamp float64
		if err := rows.Scan(&message.Role, &message.Content, &timestamp, &message.Reasoning, &message.ToolCallID, &message.ToolName, &message.ToolCalls, &message.FinishReason, &message.AgentStopReason, &message.Compacted); err != nil {
			rows.Close()
			return SessionExport{}, false, err
		}
		message.Timestamp = secondsToTime(timestamp)
		result.Messages = append(result.Messages, message)
	}
	iterationErr := rows.Err()
	rows.Close()
	if iterationErr != nil {
		return SessionExport{}, false, iterationErr
	}
	if err := tx.Commit(); err != nil {
		return SessionExport{}, false, err
	}
	return result, true, nil
}
