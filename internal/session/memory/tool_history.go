package memory

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

const (
	// ToolHistoryVersion is the runtime and legacy persisted full-trace version.
	ToolHistoryVersion = 1
	// CompactToolHistoryVersion is the persisted metadata-only trace version.
	// Full arguments, results, and assistant text are reconstructed from the
	// turn's message rows.
	CompactToolHistoryVersion       = 2
	MaxProfileExchangeMetadataBytes = 256 * 1024
	// MaxToolHistoryBytes remains the legacy full-trace encode bound.
	MaxToolHistoryBytes      = MaxProfileExchangeMetadataBytes
	MaxToolSearchTextRunes   = 12_000
	MaxToolResultRunes       = 16_000
	MaxToolArgumentBytes     = 16 * 1024
	maxReasoningRunes        = 32768
	toolHistoryOmittedResult = "Historical tool result omitted because the durable history limit was reached."
)

// Tool-result projection bounds for model context (prompt assembly and the
// summarizer). Longer results keep head+tail with an explicit marker instead
// of being hidden; the full text stays persisted and searchable.
const (
	// ToolResultProjectionRunes caps one projected tool result. Shorter
	// results pass through unchanged.
	ToolResultProjectionRunes     = 4000
	toolResultProjectionHeadRunes = 1500
	toolResultProjectionTailRunes = 1500
)

// ProjectToolResult bounds one tool result for model context. Results within
// ToolResultProjectionRunes pass through unchanged; longer ones keep head and
// tail (exit codes and error tails live at the end) with an explicit marker
// carrying the omitted count.
func ProjectToolResult(result string) string {
	if len(result) <= ToolResultProjectionRunes {
		return result
	}
	runes := []rune(result)
	if len(runes) <= ToolResultProjectionRunes {
		return result
	}
	omitted := len(runes) - toolResultProjectionHeadRunes - toolResultProjectionTailRunes
	return string(runes[:toolResultProjectionHeadRunes]) +
		fmt.Sprintf("\n...[trimmed %d chars of tool output]...\n", omitted) +
		string(runes[len(runes)-toolResultProjectionTailRunes:])
}

// ToolHistory is the immutable native tool-call trace for one session turn.
type ToolHistory struct {
	Version int                `json:"version"`
	Batches []ToolHistoryBatch `json:"batches"`
}

// ToolHistoryBatch preserves one assistant tool-call iteration and its call order.
type ToolHistoryBatch struct {
	AssistantContent   string            `json:"assistant_content,omitempty"`
	AssistantReasoning string            `json:"assistant_reasoning,omitempty"`
	Calls              []ToolHistoryCall `json:"calls"`
}

// ToolHistoryCall preserves one call and its exactly correlated result.
type ToolHistoryCall struct {
	Name               string                 `json:"name"`
	ResultName         string                 `json:"result_name,omitempty"`
	ProviderCallID     string                 `json:"provider_call_id,omitempty"`
	HistoryMode        string                 `json:"history_mode,omitempty"`
	Arguments          map[string]interface{} `json:"arguments,omitempty"`
	Status             string                 `json:"status"`
	Outcome            string                 `json:"outcome,omitempty"`
	ReasonCode         string                 `json:"reason_code,omitempty"`
	IsDegraded         bool                   `json:"is_degraded,omitempty"`
	Result             string                 `json:"result"`
	ExecutedAt         string                 `json:"executed_at"`
	ArgumentsTruncated bool                   `json:"arguments_truncated,omitempty"`
	ResultTruncated    bool                   `json:"result_truncated,omitempty"`
	SearchResult       bool                   `json:"search_result,omitempty"`
}

// ToolResultName identifies the tool-result message without changing the
// assistant invocation name. Older history defaults to the invocation name.
func (c ToolHistoryCall) ToolResultName() string {
	if c.ResultName != "" {
		return c.ResultName
	}
	return c.Name
}

func validToolResultName(call ToolHistoryCall) bool {
	if call.ResultName == "" {
		return true
	}
	if call.Name != "tool_call" || call.Status != "succeeded" || len(call.ResultName) > 64 || !strings.HasPrefix(call.ResultName, "mcp__") {
		return false
	}
	for _, c := range call.ResultName {
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

// EmptyToolHistory returns the canonical empty trace.
func EmptyToolHistory() ToolHistory {
	return ToolHistory{Version: ToolHistoryVersion, Batches: []ToolHistoryBatch{}}
}

// Typed tool-history failures. Each sentinel carries a fixed error_code so
// warn/error logs name the exact check instead of unknown_error.
var (
	errToolHistoryVersion = config.NewCodedError("session_tool_history_version", "unsupported tool history version")
	errToolHistoryBatch   = config.NewCodedError("session_tool_history_batch", "tool history batch has no calls")
	errToolHistoryCall    = config.NewCodedError("session_tool_history_call", "tool history call is incomplete")
	errToolHistorySize    = config.NewCodedError("session_tool_history_size", "tool history exceeds limit")
	errToolHistoryInvalid = config.NewCodedError("session_tool_history_invalid", "invalid tool history")
)

// EncodeToolHistory validates and bounds a trace for atomic session storage.
func EncodeToolHistory(history ToolHistory) (string, string, error) {
	if history.Version == 0 {
		history.Version = ToolHistoryVersion
	}
	if history.Version != ToolHistoryVersion {
		return "", "", fmt.Errorf("unsupported tool history version %d: %w", history.Version, errToolHistoryVersion)
	}
	if history.Batches == nil {
		history.Batches = []ToolHistoryBatch{}
	}
	for batchIndex := range history.Batches {
		batch := &history.Batches[batchIndex]
		if !utf8.ValidString(batch.AssistantReasoning) {
			return "", "", fmt.Errorf("tool history batch %d reasoning is invalid: %w", batchIndex, errToolHistoryInvalid)
		}
		if len(batch.Calls) == 0 {
			return "", "", fmt.Errorf("tool history batch %d has no calls: %w", batchIndex, errToolHistoryBatch)
		}
		for callIndex := range batch.Calls {
			call := &batch.Calls[callIndex]
			call.Name = strings.TrimSpace(call.Name)
			if call.Name == "" || strings.TrimSpace(call.Status) == "" || !validToolResultName(*call) {
				return "", "", fmt.Errorf("tool history call %d:%d is incomplete: %w", batchIndex, callIndex, errToolHistoryCall)
			}
			if call.Arguments == nil {
				call.Arguments = map[string]interface{}{}
			}
		}
	}
	encoded, err := json.Marshal(history)
	if err != nil {
		return "", "", fmt.Errorf("encode tool history: %w", err)
	}
	if len(encoded) > MaxToolHistoryBytes {
		boundToolHistory(&history)
		encoded, err = json.Marshal(history)
		if err != nil {
			return "", "", fmt.Errorf("encode bounded tool history: %w", err)
		}
	}
	if len(encoded) > MaxToolHistoryBytes {
		return "", "", fmt.Errorf("tool history exceeds %d bytes: %w", MaxToolHistoryBytes, errToolHistorySize)
	}
	return string(encoded), ToolHistorySearchText(history), nil
}

// DecodeToolHistory decodes a canonical trace and rejects unsupported shapes.
func DecodeToolHistory(encoded string) (ToolHistory, error) {
	if strings.TrimSpace(encoded) == "" {
		return EmptyToolHistory(), nil
	}
	var history ToolHistory
	if err := json.Unmarshal([]byte(encoded), &history); err != nil {
		return ToolHistory{}, fmt.Errorf("decode tool history: %w", err)
	}
	if history.Version != ToolHistoryVersion || history.Batches == nil {
		return ToolHistory{}, errToolHistoryInvalid
	}
	for batchIndex, batch := range history.Batches {
		if len(batch.Calls) == 0 {
			return ToolHistory{}, fmt.Errorf("tool history batch %d has no calls: %w", batchIndex, errToolHistoryBatch)
		}
		for callIndex, call := range batch.Calls {
			if strings.TrimSpace(call.Name) == "" || strings.TrimSpace(call.Status) == "" || !validToolResultName(call) {
				return ToolHistory{}, fmt.Errorf("tool history call %d:%d is incomplete: %w", batchIndex, callIndex, errToolHistoryCall)
			}
		}
	}
	return history, nil
}

// ToolHistorySearchText renders the bounded projection used by transcript FTS.
// SearchResult call results are projected (not omitted) so trimmed content
// stays findable; other calls contribute names only.
func ToolHistorySearchText(history ToolHistory) string {
	var b strings.Builder
	for _, batch := range history.Batches {
		for _, call := range batch.Calls {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(call.Name)
			if call.ResultName != "" {
				b.WriteByte('\n')
				b.WriteString(call.ResultName)
			}
			if call.SearchResult && strings.TrimSpace(call.Result) != "" {
				b.WriteByte('\n')
				b.WriteString(strings.TrimSpace(ProjectToolResult(call.Result)))
			}
		}
	}
	return truncateRunes(strings.TrimSpace(b.String()), MaxToolSearchTextRunes)
}

func boundToolHistory(history *ToolHistory) {
	for batchIndex := range history.Batches {
		content := []rune(history.Batches[batchIndex].AssistantContent)
		if len(content) > 2000 {
			history.Batches[batchIndex].AssistantContent = string(content[:2000])
		}
		reasoning := []rune(history.Batches[batchIndex].AssistantReasoning)
		if len(reasoning) > 2000 {
			history.Batches[batchIndex].AssistantReasoning = string(reasoning[:2000])
		}
	}
	for batchIndex := 0; batchIndex < len(history.Batches); batchIndex++ {
		for callIndex := 0; callIndex < len(history.Batches[batchIndex].Calls); callIndex++ {
			call := &history.Batches[batchIndex].Calls[callIndex]
			if call.Result != toolHistoryOmittedResult {
				call.Result = toolHistoryOmittedResult
				call.ResultTruncated = true
			}
			encoded, _ := json.Marshal(history)
			if len(encoded) <= MaxToolHistoryBytes {
				return
			}
			call.Arguments = map[string]interface{}{}
			call.ArgumentsTruncated = true
			encoded, _ = json.Marshal(history)
			if len(encoded) <= MaxToolHistoryBytes {
				return
			}
		}
	}
}

func successfulToolHistoryNames(history ToolHistory) []string {
	var names []string
	for _, batch := range history.Batches {
		for _, call := range batch.Calls {
			if call.Status == "succeeded" {
				names = append(names, strings.TrimSpace(call.Name))
			}
		}
	}
	return uniqueStrings(names)
}

func uniqueStrings(values []string) []string {
	result := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		result = append(result, value)
	}
	return result
}

func truncateRunes(value string, max int) string {
	if max <= 0 || utf8.RuneCountInString(value) <= max {
		return value
	}
	runes := []rune(value)
	return string(runes[:max])
}
