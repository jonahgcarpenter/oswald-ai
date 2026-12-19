package memory

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// compactToolHistory is the persisted metadata-only trace. Full call
// arguments/results and assistant content/reasoning live in the turn's
// messages rows and are reconstructed on read.
type compactToolHistory struct {
	Version int                       `json:"version"`
	Trimmed bool                      `json:"trimmed,omitempty"`
	Batches []compactToolHistoryBatch `json:"batches"`
}

type compactToolHistoryBatch struct {
	Calls []compactToolHistoryCall `json:"calls"`
}

type compactToolHistoryCall struct {
	Name               string `json:"name,omitempty"`
	ResultName         string `json:"result_name,omitempty"`
	ProviderCallID     string `json:"provider_call_id,omitempty"`
	HistoryMode        string `json:"history_mode,omitempty"`
	Status             string `json:"status,omitempty"`
	Outcome            string `json:"outcome,omitempty"`
	ReasonCode         string `json:"reason_code,omitempty"`
	IsDegraded         bool   `json:"is_degraded,omitempty"`
	ExecutedAt         string `json:"executed_at,omitempty"`
	ArgumentsTruncated bool   `json:"arguments_truncated,omitempty"`
	ResultTruncated    bool   `json:"result_truncated,omitempty"`
	SearchResult       bool   `json:"search_result,omitempty"`
}

const toolResultTruncatedMarker = "…[truncated]"

// prepareToolHistoryForStorage validates the runtime trace and bounds each
// call's arguments and result to a reasonable row-sized limit. Aggregate
// trimming is intentionally not performed here: full content lives in the
// message rows and metadata is compacted separately only if the envelope is
// still too large.
func prepareToolHistoryForStorage(history ToolHistory) (ToolHistory, error) {
	if history.Version == 0 {
		history.Version = ToolHistoryVersion
	}
	if history.Version != ToolHistoryVersion {
		return ToolHistory{}, fmt.Errorf("unsupported tool history version %d: %w", history.Version, errToolHistoryVersion)
	}
	if history.Batches == nil {
		history.Batches = []ToolHistoryBatch{}
	}
	prepared := ToolHistory{Version: ToolHistoryVersion, Batches: make([]ToolHistoryBatch, 0, len(history.Batches))}
	for batchIndex := range history.Batches {
		batch := history.Batches[batchIndex]
		if !utf8.ValidString(batch.AssistantReasoning) {
			return ToolHistory{}, fmt.Errorf("tool history batch %d reasoning is invalid: %w", batchIndex, errToolHistoryInvalid)
		}
		if len(batch.Calls) == 0 {
			return ToolHistory{}, fmt.Errorf("tool history batch %d has no calls: %w", batchIndex, errToolHistoryBatch)
		}
		copied := ToolHistoryBatch{
			AssistantContent:   batch.AssistantContent,
			AssistantReasoning: truncateRunes(batch.AssistantReasoning, maxReasoningRunes),
			Calls:              make([]ToolHistoryCall, 0, len(batch.Calls)),
		}
		for callIndex := range batch.Calls {
			call := batch.Calls[callIndex]
			call.Name = strings.TrimSpace(call.Name)
			if call.Name == "" || strings.TrimSpace(call.Status) == "" || !validToolResultName(call) {
				return ToolHistory{}, fmt.Errorf("tool history call %d:%d is incomplete: %w", batchIndex, callIndex, errToolHistoryCall)
			}
			if call.Arguments == nil {
				call.Arguments = map[string]interface{}{}
			}
			encodedArgs, err := json.Marshal(call.Arguments)
			if err != nil || len(encodedArgs) > MaxToolArgumentBytes {
				call.Arguments = map[string]interface{}{}
				call.ArgumentsTruncated = true
			}
			if utf8.RuneCountInString(call.Result) > MaxToolResultRunes {
				call.Result = boundToolResultRunes(call.Result, MaxToolResultRunes)
				call.ResultTruncated = true
			}
			if !utf8.ValidString(call.Result) {
				return ToolHistory{}, fmt.Errorf("tool history call %d:%d result is invalid: %w", batchIndex, callIndex, errTurnToolResult)
			}
			copied.Calls = append(copied.Calls, call)
		}
		prepared.Batches = append(prepared.Batches, copied)
	}
	return prepared, nil
}

func boundToolResultRunes(content string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(content)
	if len(runes) <= maxRunes {
		return content
	}
	marker := []rune(toolResultTruncatedMarker)
	if len(marker) >= maxRunes {
		return string(marker[:maxRunes])
	}
	return string(runes[:maxRunes-len(marker)]) + toolResultTruncatedMarker
}

func compactToolHistoryFrom(history ToolHistory) compactToolHistory {
	compact := compactToolHistory{Version: CompactToolHistoryVersion, Batches: make([]compactToolHistoryBatch, 0, len(history.Batches))}
	for _, batch := range history.Batches {
		outBatch := compactToolHistoryBatch{Calls: make([]compactToolHistoryCall, 0, len(batch.Calls))}
		for _, call := range batch.Calls {
			outBatch.Calls = append(outBatch.Calls, compactToolHistoryCall{
				Name:               call.Name,
				ResultName:         call.ResultName,
				ProviderCallID:     call.ProviderCallID,
				HistoryMode:        call.HistoryMode,
				Status:             call.Status,
				Outcome:            call.Outcome,
				ReasonCode:         call.ReasonCode,
				IsDegraded:         call.IsDegraded,
				ExecutedAt:         call.ExecutedAt,
				ArgumentsTruncated: call.ArgumentsTruncated,
				ResultTruncated:    call.ResultTruncated,
				SearchResult:       call.SearchResult,
			})
		}
		compact.Batches = append(compact.Batches, outBatch)
	}
	return compact
}

func clearCompactCall(call *compactToolHistoryCall) bool {
	if *call == (compactToolHistoryCall{}) {
		return false
	}
	*call = compactToolHistoryCall{}
	return true
}

// fitProfileExchangeStateMetadata encodes the compact trace into a complete
// profileExchangeState. If the combined envelope exceeds the metadata cap it
// progressively clears optional per-call metadata from oldest calls and finally
// falls back to an empty compact batch list, which readers reconstruct from
// the message rows. It never fails while structural rows remain available.
func fitProfileExchangeStateMetadata(state profileExchangeState, history ToolHistory) (string, int, error) {
	compact := compactToolHistoryFrom(history)
	droppedImages := 0
	try := func(candidate compactToolHistory) (string, bool, error) {
		trace, err := json.Marshal(candidate)
		if err != nil {
			return "", false, fmt.Errorf("encode compact tool history: %w", err)
		}
		state.History = string(trace)
		encoded, err := json.Marshal(state)
		if err != nil {
			return "", false, fmt.Errorf("encode profile exchange metadata: %w", err)
		}
		if len(encoded) > MaxProfileExchangeMetadataBytes {
			return "", false, nil
		}
		return string(encoded), true, nil
	}
	if encoded, fits, err := try(compact); err != nil {
		return "", droppedImages, err
	} else if fits {
		return encoded, droppedImages, nil
	}
	compact.Trimmed = true
	for batchIndex := range compact.Batches {
		for callIndex := range compact.Batches[batchIndex].Calls {
			if !clearCompactCall(&compact.Batches[batchIndex].Calls[callIndex]) {
				continue
			}
			if encoded, fits, err := try(compact); err != nil {
				return "", droppedImages, err
			} else if fits {
				return encoded, droppedImages, nil
			}
		}
	}
	compact.Batches = []compactToolHistoryBatch{}
	if encoded, fits, err := try(compact); err != nil {
		return "", droppedImages, err
	} else if fits {
		return encoded, droppedImages, nil
	}
	for len(state.Images) > 0 {
		state.Images = state.Images[1:]
		droppedImages++
		if encoded, fits, err := try(compact); err != nil {
			return "", droppedImages, err
		} else if fits {
			return encoded, droppedImages, nil
		}
	}
	return "", droppedImages, errTurnMetadataSize
}
