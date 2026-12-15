package memory

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"
)

// ModelUsageRecord attributes one completed provider call to a profile
// session. SessionID is the conversation key and UserID the profile owner;
// Generation fences the write to the active session, like message
// persistence. Costs are intentionally left NULL: no cost engine exists yet.
type ModelUsageRecord struct {
	SessionID, UserID                                                                            string
	Generation                                                                                   int
	Model, BillingProvider, BillingBaseURL, BillingMode, Task                                    string
	ApiCalls, PromptTokens, CompletionTokens, CacheReadTokens, CacheWriteTokens, ReasoningTokens int
	UsageReportedCalls, UsageCompleteCalls                                                       int
}

// RecordModelUsage upserts one provider call into session_model_usage,
// accumulating counters across calls. It returns sql.ErrNoRows when the
// generation is no longer the active session, leaving existing rows unchanged.
func (s *ProfileStore) RecordModelUsage(ctx context.Context, record ModelUsageRecord) (resultErr error) {
	defer s.measure("memory.profile.usage.complete", time.Now(), &resultErr)
	if record.UserID != s.profile {
		return errUsageScope
	}
	if _, err := s.scope(record.UserID, record.SessionID); err != nil {
		return err
	}
	if record.Generation <= 0 {
		return errUsageGeneration
	}
	model := strings.TrimSpace(record.Model)
	if !utf8.ValidString(model) || model == "" || len(model) > 256 {
		return errUsageModel
	}
	for _, field := range []string{record.BillingProvider, record.BillingBaseURL, record.BillingMode} {
		if !utf8.ValidString(field) || len(field) > 512 {
			return errUsageBillingScope
		}
	}
	if !utf8.ValidString(record.Task) || len(record.Task) > 128 {
		return errUsageTask
	}
	for _, count := range []int{record.ApiCalls, record.PromptTokens, record.CompletionTokens, record.CacheReadTokens, record.CacheWriteTokens, record.ReasoningTokens, record.UsageReportedCalls, record.UsageCompleteCalls} {
		if count < 0 {
			return errUsageCounters
		}
	}
	if record.UsageReportedCalls > record.ApiCalls || record.UsageCompleteCalls > record.UsageReportedCalls {
		return errUsageCounters
	}
	tx, err := s.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	id, err := s.activeSession(ctx, tx, record.UserID, record.SessionID, record.Generation)
	if err != nil {
		return err
	}
	seconds := float64(s.now().UTC().UnixNano()) / 1e9
	if _, err := tx.ExecContext(ctx, `INSERT INTO session_model_usage(session_id,model,billing_provider,billing_base_url,billing_mode,task,api_call_count,input_tokens,output_tokens,cache_read_tokens,cache_write_tokens,reasoning_tokens,usage_reported_calls,usage_complete_calls,first_seen,last_seen)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
 ON CONFLICT(session_id,model,billing_provider,billing_base_url,billing_mode,task) DO UPDATE SET
 api_call_count=api_call_count+excluded.api_call_count,
 input_tokens=input_tokens+excluded.input_tokens,
 output_tokens=output_tokens+excluded.output_tokens,
 cache_read_tokens=cache_read_tokens+excluded.cache_read_tokens,
 cache_write_tokens=cache_write_tokens+excluded.cache_write_tokens,
 reasoning_tokens=reasoning_tokens+excluded.reasoning_tokens,
 usage_reported_calls=usage_reported_calls+excluded.usage_reported_calls,
 usage_complete_calls=usage_complete_calls+excluded.usage_complete_calls,
 last_seen=excluded.last_seen`,
		id, model, record.BillingProvider, record.BillingBaseURL, record.BillingMode, record.Task,
		record.ApiCalls, record.PromptTokens, record.CompletionTokens, record.CacheReadTokens, record.CacheWriteTokens, record.ReasoningTokens,
		record.UsageReportedCalls, record.UsageCompleteCalls,
		seconds, seconds); err != nil {
		return err
	}
	return tx.Commit()
}

// ModelUsageRow is a read-friendly projection of one session_model_usage row.
type ModelUsageRow struct {
	SessionID, Model, BillingProvider, BillingBaseURL, BillingMode, Task                         string
	ApiCalls, PromptTokens, CompletionTokens, CacheReadTokens, CacheWriteTokens, ReasoningTokens int
	UsageReportedCalls, UsageCompleteCalls                                                       int
	FirstSeen, LastSeen                                                                          float64
}

// SessionModelUsage lists one session's persisted usage ledger in key order.
// It is a test and inspection seam; production history never depends on it.
func (s *ProfileStore) SessionModelUsage(ctx context.Context, owner, key string, generation int) ([]ModelUsageRow, error) {
	if owner != s.profile {
		return nil, errUsageScope
	}
	tx, err := s.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	id, err := s.activeSession(ctx, tx, owner, key, generation)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT model,billing_provider,billing_base_url,billing_mode,task,api_call_count,input_tokens,output_tokens,cache_read_tokens,cache_write_tokens,reasoning_tokens,usage_reported_calls,usage_complete_calls,first_seen,last_seen FROM session_model_usage WHERE session_id=? ORDER BY model,task`, id)
	if err != nil {
		return nil, err
	}
	var usage []ModelUsageRow
	for rows.Next() {
		var row ModelUsageRow
		row.SessionID = id
		if err := rows.Scan(&row.Model, &row.BillingProvider, &row.BillingBaseURL, &row.BillingMode, &row.Task, &row.ApiCalls, &row.PromptTokens, &row.CompletionTokens, &row.CacheReadTokens, &row.CacheWriteTokens, &row.ReasoningTokens, &row.UsageReportedCalls, &row.UsageCompleteCalls, &row.FirstSeen, &row.LastSeen); err != nil {
			rows.Close()
			return nil, err
		}
		usage = append(usage, row)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	return usage, tx.Commit()
}

// ChatModelUsageRow is one aggregated usage projection for a transport chat.
type ChatModelUsageRow struct {
	Source, ChatType, ChatID, Model, BillingProvider, BillingBaseURL, BillingMode, Task string
	ApiCalls, PromptTokens, CompletionTokens, CacheReadTokens, CacheWriteTokens         int
	ReasoningTokens, UsageReportedCalls, UsageCompleteCalls                             int
	FirstSeen, LastSeen                                                                 float64
}

// ChatModelUsage derives per-chat usage by grouping session_model_usage rows
// joined through their owning sessions' existing chat identity columns.
func (s *ProfileStore) ChatModelUsage(ctx context.Context, owner, source, chatType, chatID string) ([]ChatModelUsageRow, error) {
	if owner != s.profile {
		return nil, errUsageScope
	}
	source, chatType, chatID = strings.TrimSpace(source), strings.TrimSpace(chatType), strings.TrimSpace(chatID)
	if source == "" || chatID == "" || (chatType != "dm" && chatType != "group") {
		return nil, errUsageBillingScope
	}
	rows, err := s.db.SQL().QueryContext(ctx, `SELECT s.source,s.chat_type,s.chat_id,u.model,u.billing_provider,u.billing_base_url,u.billing_mode,u.task,
 COALESCE(SUM(u.api_call_count),0),COALESCE(SUM(u.input_tokens),0),COALESCE(SUM(u.output_tokens),0),
 COALESCE(SUM(u.cache_read_tokens),0),COALESCE(SUM(u.cache_write_tokens),0),COALESCE(SUM(u.reasoning_tokens),0),
 COALESCE(SUM(u.usage_reported_calls),0),COALESCE(SUM(u.usage_complete_calls),0),
 COALESCE(MIN(u.first_seen),0),COALESCE(MAX(u.last_seen),0)
 FROM session_model_usage u JOIN sessions s ON s.id=u.session_id
 WHERE s.profile_name=? AND s.source=? AND s.chat_type=? AND s.chat_id=?
 GROUP BY s.source,s.chat_type,s.chat_id,u.model,u.billing_provider,u.billing_base_url,u.billing_mode,u.task
 ORDER BY u.model,u.task`, owner, source, chatType, chatID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var usage []ChatModelUsageRow
	for rows.Next() {
		var row ChatModelUsageRow
		if err := rows.Scan(&row.Source, &row.ChatType, &row.ChatID, &row.Model, &row.BillingProvider, &row.BillingBaseURL, &row.BillingMode, &row.Task, &row.ApiCalls, &row.PromptTokens, &row.CompletionTokens, &row.CacheReadTokens, &row.CacheWriteTokens, &row.ReasoningTokens, &row.UsageReportedCalls, &row.UsageCompleteCalls, &row.FirstSeen, &row.LastSeen); err != nil {
			return nil, err
		}
		usage = append(usage, row)
	}
	return usage, rows.Err()
}
