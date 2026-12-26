package api

import (
	"encoding/json"
	"strings"

	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm"
)

type gatewayToolFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// UnmarshalJSON accepts arguments as a JSON string (canonical) or as an
// object (some providers echo parsed args). Objects re-encode to their
// compact JSON form so downstream decode keeps working.
func (f *gatewayToolFunction) UnmarshalJSON(data []byte) error {
	type plain gatewayToolFunction
	var raw struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	f.Name = raw.Name
	if len(raw.Arguments) == 0 || string(raw.Arguments) == "null" {
		f.Arguments = ""
		return nil
	}
	var s string
	if err := json.Unmarshal(raw.Arguments, &s); err == nil {
		f.Arguments = s
		return nil
	}
	f.Arguments = string(raw.Arguments)
	var _ plain = plain(*f)
	return nil
}

type gatewayToolCall struct {
	ID       string              `json:"id,omitempty"`
	Index    int                 `json:"index,omitempty"`
	Type     string              `json:"type,omitempty"`
	Function gatewayToolFunction `json:"function"`
}

type gatewayImageURL struct {
	URL string `json:"url"`
}

type gatewayContentPart struct {
	Type     string           `json:"type"`
	Text     string           `json:"text,omitempty"`
	ImageURL *gatewayImageURL `json:"image_url,omitempty"`
}

type gatewayMessage struct {
	Role             string            `json:"role"`
	Content          interface{}       `json:"content,omitempty"`
	Name             string            `json:"name,omitempty"`
	Reasoning        string            `json:"reasoning,omitempty"`
	Thinking         string            `json:"thinking,omitempty"`
	ReasoningContent string            `json:"reasoning_content,omitempty"`
	ToolCalls        []gatewayToolCall `json:"tool_calls,omitempty"`
	ToolCallID       string            `json:"tool_call_id,omitempty"`
}

type gatewayResponseFormat struct {
	Type string `json:"type"`
}

type gatewayChatRequest struct {
	Model               string                 `json:"model"`
	User                string                 `json:"user,omitempty"`
	Messages            []gatewayMessage       `json:"messages"`
	Tools               []llm.Tool             `json:"tools,omitempty"`
	ToolChoice          llm.ToolChoice         `json:"tool_choice,omitempty"`
	ParallelToolCalls   *bool                  `json:"parallel_tool_calls,omitempty"`
	Temperature         *float64               `json:"temperature,omitempty"`
	TopP                *float64               `json:"top_p,omitempty"`
	FrequencyPenalty    *float64               `json:"frequency_penalty,omitempty"`
	PresencePenalty     *float64               `json:"presence_penalty,omitempty"`
	Seed                *int64                 `json:"seed,omitempty"`
	Stop                []string               `json:"stop,omitempty"`
	MaxTokens           *int                   `json:"max_tokens,omitempty"`
	MaxCompletionTokens *int                   `json:"max_completion_tokens,omitempty"`
	ResponseFormat      *gatewayResponseFormat `json:"response_format,omitempty"`
	Stream              bool                   `json:"stream"`
	StreamOptions       *gatewayStreamOptions  `json:"stream_options,omitempty"`
}

type gatewayStreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type gatewayChatResponse struct {
	ID      string                `json:"id,omitempty"`
	Model   string                `json:"model,omitempty"`
	Choices []gatewayChoice       `json:"choices"`
	Usage   gatewayUsage          `json:"usage,omitempty"`
	Error   *gatewayErrorResponse `json:"error,omitempty"`
}

// UnmarshalJSON normalizes the many error shapes OpenAI-compatible providers
// emit: {"error":{"message":...}}, {"error":"..."}, {"detail":"..."},
// {"message":"..."} — all collapse to Error with Message set.
func (r *gatewayChatResponse) UnmarshalJSON(data []byte) error {
	type wireResponse struct {
		ID      string          `json:"id,omitempty"`
		Model   string          `json:"model,omitempty"`
		Choices []gatewayChoice `json:"choices"`
		Usage   gatewayUsage    `json:"usage,omitempty"`
		Error   json.RawMessage `json:"error"`
		Detail  json.RawMessage `json:"detail"`
		Message json.RawMessage `json:"message"`
	}
	var wire wireResponse
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	*r = gatewayChatResponse{ID: wire.ID, Model: wire.Model, Choices: wire.Choices, Usage: wire.Usage}
	if len(wire.Error) > 0 && string(wire.Error) != "null" {
		var object gatewayErrorResponse
		if err := json.Unmarshal(wire.Error, &object); err != nil {
			return err
		}
		r.Error = &object
		if object.Message != "" {
			return nil
		}
	}
	if r.Error != nil {
		return nil
	}
	for _, raw := range []json.RawMessage{wire.Detail, wire.Message} {
		if len(raw) == 0 || string(raw) == "null" {
			continue
		}
		var s string
		if err := json.Unmarshal(raw, &s); err != nil || s == "" {
			continue
		}
		r.Error = &gatewayErrorResponse{Message: s}
		return nil
	}
	return nil
}

type gatewayChoice struct {
	Index        int            `json:"index,omitempty"`
	Message      gatewayMessage `json:"message,omitempty"`
	Delta        gatewayMessage `json:"delta,omitempty"`
	FinishReason string         `json:"finish_reason,omitempty"`
}

type gatewayUsage struct {
	reported                                                 bool
	promptReported, completionReported, totalReported        bool
	reasoningReported, cacheReadReported, cacheWriteReported bool
	PromptTokens                                             int `json:"prompt_tokens,omitempty"`
	CompletionTokens                                         int `json:"completion_tokens,omitempty"`
	TotalTokens                                              int `json:"total_tokens,omitempty"`
	ReasoningTokens                                          int `json:"reasoning_tokens,omitempty"`
	CacheReadTokens                                          int `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens                                         int `json:"cache_write_tokens,omitempty"`
}

func (u *gatewayUsage) UnmarshalJSON(data []byte) error {
	type wireUsage gatewayUsage
	var value wireUsage
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	*u = gatewayUsage(value)
	markReported := func(key string, reported *bool) {
		if raw, ok := fields[key]; ok && string(raw) != "null" {
			*reported = true
			u.reported = true
		}
	}
	markReported("prompt_tokens", &u.promptReported)
	markReported("completion_tokens", &u.completionReported)
	markReported("total_tokens", &u.totalReported)
	markReported("reasoning_tokens", &u.reasoningReported)
	markReported("cache_read_tokens", &u.cacheReadReported)
	markReported("cache_write_tokens", &u.cacheWriteReported)
	// OpenAI-compatible providers may nest reasoning tokens under
	// completion_tokens_details instead of a top-level field. Some nest
	// under output_tokens_details instead.
	for _, key := range []string{"completion_tokens_details", "output_tokens_details"} {
		raw, ok := fields[key]
		if !ok || string(raw) == "null" {
			continue
		}
		var details map[string]json.RawMessage
		if err := json.Unmarshal(raw, &details); err == nil {
			if raw, ok := details["reasoning_tokens"]; ok && string(raw) != "null" {
				_ = json.Unmarshal(raw, &u.ReasoningTokens)
				u.reasoningReported = true
				u.reported = true
			}
		}
	}
	// Cache accounting is nested under prompt_tokens_details on OpenAI-style
	// payloads; accept the common OpenAI-compatible aliases too.
	for _, key := range []string{"prompt_tokens_details", "input_tokens_details"} {
		raw, ok := fields[key]
		if !ok || string(raw) == "null" {
			continue
		}
		var details map[string]json.RawMessage
		if err := json.Unmarshal(raw, &details); err == nil {
			if raw, ok := details["cached_tokens"]; ok && string(raw) != "null" {
				_ = json.Unmarshal(raw, &u.CacheReadTokens)
				u.cacheReadReported = true
				u.reported = true
			}
			if raw, ok := details["cache_write_tokens"]; ok && string(raw) != "null" {
				_ = json.Unmarshal(raw, &u.CacheWriteTokens)
				u.cacheWriteReported = true
				u.reported = true
			}
		}
	}
	parseAlias := func(target *int, reported *bool, keys ...string) {
		if *reported {
			return
		}
		for _, key := range keys {
			raw, ok := fields[key]
			if !ok || string(raw) == "null" {
				continue
			}
			if err := json.Unmarshal(raw, target); err == nil {
				*reported = true
				u.reported = true
				return
			}
		}
	}
	parseAlias(&u.CacheReadTokens, &u.cacheReadReported, "prompt_cache_hit_tokens", "cached_tokens", "cache_read_input_tokens")
	parseAlias(&u.CacheWriteTokens, &u.cacheWriteReported, "prompt_cache_creation_tokens", "cache_created_input_tokens", "cache_creation_input_tokens", "cache_write_input_tokens")
	return nil
}

type gatewayErrorResponse struct {
	Message string `json:"message,omitempty"`
	Type    string `json:"type,omitempty"`
	Code    string `json:"code,omitempty"`
}

// UnmarshalJSON accepts {"message":...} objects or plain "string" errors.
func (e *gatewayErrorResponse) UnmarshalJSON(data []byte) error {
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		e.Message = s
		return nil
	}
	type plain gatewayErrorResponse
	var v plain
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*e = gatewayErrorResponse(v)
	return nil
}

type gatewayStreamToolCall struct {
	ID        string
	Name      string
	Arguments strings.Builder
}

type gatewayEmbeddingRequest struct {
	Model string `json:"model"`
	Input string `json:"input"`
}

type gatewayEmbeddingResponse struct {
	Usage gatewayUsage            `json:"usage,omitempty"`
	Model string                  `json:"model,omitempty"`
	Data  []gatewayEmbeddingDatum `json:"data"`
	Error *gatewayErrorResponse   `json:"error,omitempty"`
}

type gatewayEmbeddingDatum struct {
	Embedding []float64 `json:"embedding"`
}

type gatewayAsyncJob struct {
	ID         string          `json:"id"`
	Status     string          `json:"status"`
	StatusCode int             `json:"status_code,omitempty"`
	Result     json.RawMessage `json:"result,omitempty"`
	Error      json.RawMessage `json:"error,omitempty"`
}
