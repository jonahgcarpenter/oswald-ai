package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// historyRow is one message row belonging to an exchange, used to reconstruct
// full tool history from compact v2 metadata.
type historyRow struct {
	ID           int64
	Role         string
	Content      string
	ToolCalls    string
	ToolName     string
	ToolCallID   string
	Reasoning    string
	FinishReason string
	Timestamp    float64
}

type historyRowQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func loadHistoryRows(ctx context.Context, q historyRowQuerier, sessionID string, userMessageID, turnID int64) ([]historyRow, error) {
	if userMessageID <= 0 || userMessageID > turnID {
		return nil, fmt.Errorf("invalid exchange history bounds: %w", errToolHistoryInvalid)
	}
	rows, err := q.QueryContext(ctx, `SELECT id,role,COALESCE(content,''),COALESCE(tool_calls,''),COALESCE(tool_name,''),COALESCE(tool_call_id,''),COALESCE(reasoning,''),COALESCE(finish_reason,''),timestamp FROM messages WHERE session_id=? AND id>=? AND id<=? ORDER BY id`, sessionID, userMessageID, turnID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []historyRow
	for rows.Next() {
		var row historyRow
		if err := rows.Scan(&row.ID, &row.Role, &row.Content, &row.ToolCalls, &row.ToolName, &row.ToolCallID, &row.Reasoning, &row.FinishReason, &row.Timestamp); err != nil {
			return nil, err
		}
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

// hydrateStoredToolHistory decodes legacy full traces directly and hydrates
// compact v2 metadata from the turn's message rows.
func hydrateStoredToolHistory(ctx context.Context, q historyRowQuerier, sessionID string, turnID int64, state profileExchangeState) (ToolHistory, error) {
	version, err := storedToolHistoryVersion(state.History)
	if err != nil {
		return ToolHistory{}, err
	}
	if version != CompactToolHistoryVersion {
		return DecodeToolHistory(state.History)
	}
	rows, err := loadHistoryRows(ctx, q, sessionID, state.UserMessageID, turnID)
	if err != nil {
		return ToolHistory{}, err
	}
	return decodeStoredToolHistoryWithRows(state.History, rows, turnID)
}

// StoredToolHistory decodes one persisted exchange value's native tool history,
// hydrating compact traces from the exchange's message rows.
func (s *ProfileStore) StoredToolHistory(ctx context.Context, sessionID string, turnID int64, encodedState string) (ToolHistory, error) {
	resolved, err := s.resolveSearchSession(ctx, s.profile, sessionID)
	if err != nil {
		return ToolHistory{}, err
	}
	if resolved == "" {
		return ToolHistory{}, errSessionNotFound
	}
	return decodeProfileExchangeHistory(ctx, s.db.SQL(), resolved, turnID, encodedState)
}

// decodeProfileExchangeHistoryWithRows decodes a full profile exchange state
// and hydrates compact v2 history from an already-buffered turn row slice.
func decodeProfileExchangeHistoryWithRows(encodedState string, rows []historyRow, turnID int64) (ToolHistory, error) {
	state, err := decodeProfileExchange(encodedState)
	if err != nil {
		return ToolHistory{}, err
	}
	version, err := storedToolHistoryVersion(state.History)
	if err != nil {
		return ToolHistory{}, err
	}
	if version != CompactToolHistoryVersion {
		return DecodeToolHistory(state.History)
	}
	return decodeStoredToolHistoryWithRows(state.History, rows, turnID)
}

// decodeProfileExchangeHistory decodes one exchange state value and hydrates
// its native tool history, querying message rows only for compact v2 traces.
func decodeProfileExchangeHistory(ctx context.Context, q historyRowQuerier, sessionID string, turnID int64, encodedState string) (ToolHistory, error) {
	state, err := decodeProfileExchange(encodedState)
	if err != nil {
		return ToolHistory{}, err
	}
	return hydrateStoredToolHistory(ctx, q, sessionID, turnID, state)
}

func storedToolHistoryVersion(encoded string) (int, error) {
	if strings.TrimSpace(encoded) == "" {
		return ToolHistoryVersion, nil
	}
	var probe struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal([]byte(encoded), &probe); err != nil {
		return 0, fmt.Errorf("decode tool history version: %w", errToolHistoryInvalid)
	}
	return probe.Version, nil
}

type storedParsedBatch struct {
	assistantContent   string
	assistantReasoning string
	calls              []messageToolCall
	results            []storedParsedResult
}

type storedParsedResult struct {
	content   string
	toolName  string
	callID    string
	timestamp float64
}

func parseStoredMessageBatches(rows []historyRow, turnID int64) ([]storedParsedBatch, error) {
	var batches []storedParsedBatch
	var current *storedParsedBatch
	for _, row := range rows {
		if row.ID == turnID {
			if row.Role != "assistant" {
				return nil, fmt.Errorf("exchange terminal row is not assistant: %w", errToolHistoryInvalid)
			}
			current = nil
			continue
		}
		switch row.Role {
		case "user":
			continue
		case "assistant":
			if row.FinishReason != "tool_calls" && strings.TrimSpace(row.ToolCalls) == "" {
				return nil, fmt.Errorf("unexpected assistant row inside exchange: %w", errToolHistoryInvalid)
			}
			var calls []messageToolCall
			if err := json.Unmarshal([]byte(row.ToolCalls), &calls); err != nil || len(calls) == 0 {
				return nil, fmt.Errorf("decode stored tool calls: %w", errToolHistoryInvalid)
			}
			batches = append(batches, storedParsedBatch{
				assistantContent:   row.Content,
				assistantReasoning: row.Reasoning,
				calls:              calls,
			})
			current = &batches[len(batches)-1]
		case "tool":
			if current == nil {
				return nil, fmt.Errorf("tool result without assistant tool batch: %w", errToolHistoryInvalid)
			}
			current.results = append(current.results, storedParsedResult{
				content:   row.Content,
				toolName:  row.ToolName,
				callID:    row.ToolCallID,
				timestamp: row.Timestamp,
			})
		default:
			return nil, fmt.Errorf("unexpected role inside exchange rows: %w", errToolHistoryInvalid)
		}
	}
	for index := range batches {
		if len(batches[index].results) != len(batches[index].calls) {
			return nil, fmt.Errorf("stored tool batch %d result count mismatch: %w", index, errToolHistoryInvalid)
		}
	}
	return batches, nil
}

func decodeStoredToolArguments(raw string) (map[string]interface{}, error) {
	if strings.TrimSpace(raw) == "" {
		return map[string]interface{}{}, nil
	}
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		return nil, fmt.Errorf("decode stored tool arguments: %w", errToolHistoryInvalid)
	}
	if args == nil {
		args = map[string]interface{}{}
	}
	return args, nil
}

func storedTimestamp(timestamp float64) string {
	if timestamp <= 0 {
		return ""
	}
	return time.Unix(0, int64(timestamp*1e9)).UTC().Format(time.RFC3339Nano)
}

func derivedResultName(callName, messageName string) string {
	if callName == "tool_call" && messageName != "" && messageName != callName {
		return messageName
	}
	return ""
}

func buildHydratedCall(meta compactToolHistoryCall, entry messageToolCall, result storedParsedResult, trimmed bool) (ToolHistoryCall, error) {
	args, err := decodeStoredToolArguments(entry.Function.Arguments)
	if err != nil {
		return ToolHistoryCall{}, err
	}
	entryName := strings.TrimSpace(entry.Function.Name)
	name := meta.Name
	if name == "" && trimmed {
		name = entryName
	}
	if name == "" {
		return ToolHistoryCall{}, fmt.Errorf("stored tool call name missing: %w", errToolHistoryInvalid)
	}
	if meta.Name != "" && entryName != "" && meta.Name != entryName {
		return ToolHistoryCall{}, fmt.Errorf("stored tool call name mismatch: %w", errToolHistoryInvalid)
	}
	if meta.ProviderCallID != "" && entry.ID != "" && strings.TrimSpace(meta.ProviderCallID) != entry.ID {
		return ToolHistoryCall{}, fmt.Errorf("stored tool call id mismatch: %w", errToolHistoryInvalid)
	}
	if result.callID != "" && entry.ID != "" && result.callID != entry.ID {
		return ToolHistoryCall{}, fmt.Errorf("stored tool result id mismatch: %w", errToolHistoryInvalid)
	}
	providerID := meta.ProviderCallID
	if providerID == "" && trimmed {
		providerID = entry.ID
	}
	historyMode := meta.HistoryMode
	if historyMode == "" && trimmed {
		historyMode = "full"
	}
	status := meta.Status
	if status == "" && trimmed {
		status = "succeeded"
	}
	resultName := meta.ResultName
	if resultName == "" && trimmed {
		resultName = derivedResultName(name, result.toolName)
	}
	executedAt := meta.ExecutedAt
	if executedAt == "" && trimmed {
		executedAt = storedTimestamp(result.timestamp)
	}
	return ToolHistoryCall{
		Name:               name,
		ResultName:         resultName,
		ProviderCallID:     providerID,
		HistoryMode:        historyMode,
		Arguments:          args,
		Status:             status,
		Outcome:            meta.Outcome,
		ReasonCode:         meta.ReasonCode,
		IsDegraded:         meta.IsDegraded,
		Result:             result.content,
		ExecutedAt:         executedAt,
		ArgumentsTruncated: meta.ArgumentsTruncated,
		ResultTruncated:    meta.ResultTruncated,
		SearchResult:       meta.SearchResult,
	}, nil
}

func decodeStoredToolHistoryWithRows(encodedHistory string, rows []historyRow, turnID int64) (ToolHistory, error) {
	if strings.TrimSpace(encodedHistory) == "" {
		return EmptyToolHistory(), nil
	}
	var compact compactToolHistory
	if err := json.Unmarshal([]byte(encodedHistory), &compact); err != nil || compact.Version != CompactToolHistoryVersion {
		return ToolHistory{}, fmt.Errorf("decode compact tool history: %w", errToolHistoryInvalid)
	}
	parsed, err := parseStoredMessageBatches(rows, turnID)
	if err != nil {
		return ToolHistory{}, err
	}
	// A fully trimmed compact trace keeps only its version/trimmed marker and
	// reconstructs every batch from message rows with safe defaults.
	fullFallback := compact.Trimmed && len(compact.Batches) == 0
	if !fullFallback && len(compact.Batches) != len(parsed) {
		return ToolHistory{}, fmt.Errorf("compact tool history batch count mismatch: %w", errToolHistoryInvalid)
	}
	history := ToolHistory{Version: ToolHistoryVersion, Batches: make([]ToolHistoryBatch, 0, len(parsed))}
	for batchIndex := range parsed {
		parsedBatch := parsed[batchIndex]
		var compactCalls []compactToolHistoryCall
		if !fullFallback {
			compactCalls = compact.Batches[batchIndex].Calls
			if len(compactCalls) != len(parsedBatch.calls) {
				return ToolHistory{}, fmt.Errorf("compact tool history call count mismatch: %w", errToolHistoryInvalid)
			}
		} else {
			compactCalls = make([]compactToolHistoryCall, len(parsedBatch.calls))
		}
		outBatch := ToolHistoryBatch{
			AssistantContent:   parsedBatch.assistantContent,
			AssistantReasoning: parsedBatch.assistantReasoning,
			Calls:              make([]ToolHistoryCall, 0, len(parsedBatch.calls)),
		}
		for callIndex := range parsedBatch.calls {
			call, err := buildHydratedCall(compactCalls[callIndex], parsedBatch.calls[callIndex], parsedBatch.results[callIndex], compact.Trimmed)
			if err != nil {
				return ToolHistory{}, err
			}
			outBatch.Calls = append(outBatch.Calls, call)
		}
		history.Batches = append(history.Batches, outBatch)
	}
	return history, nil
}
