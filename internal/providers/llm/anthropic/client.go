package anthropic

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm"
)

const anthropicVersion = "2023-06-01"

// Client speaks the Anthropic Messages API (/v1/messages).
type Client struct {
	BaseURL    string
	APIKey     string
	HTTPClient *http.Client
	log        *config.Logger
}

func NewClient(baseURL, apiKey string, log *config.Logger) *Client {
	return &Client{BaseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"), APIKey: strings.TrimSpace(apiKey), HTTPClient: &http.Client{}, log: log}
}

func (c *Client) endpoint() string {
	base := strings.TrimSuffix(strings.TrimRight(c.BaseURL, "/"), "/v1")
	return base + "/v1/messages"
}

func (c *Client) applyHeaders(req *http.Request) {
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("anthropic-version", anthropicVersion)
	if c.APIKey != "" {
		req.Header.Set("x-api-key", c.APIKey)
	}
}

type toolUseInput map[string]any

type anthropicRequest struct {
	Model         string             `json:"model"`
	MaxTokens     int                `json:"max_tokens"`
	System        string             `json:"system,omitempty"`
	Messages      []anthropicMessage `json:"messages"`
	Tools         []anthropicTool    `json:"tools,omitempty"`
	ToolChoice    any                `json:"tool_choice,omitempty"`
	Temperature   *float64           `json:"temperature,omitempty"`
	TopP          *float64           `json:"top_p,omitempty"`
	StopSequences []string           `json:"stop_sequences,omitempty"`
	Stream        bool               `json:"stream"`
}

type anthropicTool struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	InputSchema any    `json:"input_schema"`
}

type anthropicMessage struct {
	Role    string `json:"role"`
	Content []any  `json:"content"`
}

func mapAnthropicMessages(messages []llm.ChatMessage) (string, []anthropicMessage) {
	var systemParts []string
	out := make([]anthropicMessage, 0, len(messages))
	appendMessage := func(role string, blocks ...any) {
		if len(blocks) == 0 {
			return
		}
		if len(out) > 0 && out[len(out)-1].Role == role {
			out[len(out)-1].Content = append(out[len(out)-1].Content, blocks...)
			return
		}
		out = append(out, anthropicMessage{Role: role, Content: blocks})
	}
	for _, m := range messages {
		role := strings.TrimSpace(m.Role)
		switch role {
		case "system", "developer":
			if text := strings.TrimSpace(m.Content); text != "" {
				systemParts = append(systemParts, text)
			}
		case "tool":
			callID := strings.TrimSpace(m.ToolCallID)
			if callID == "" {
				callID = strings.TrimSpace(m.ToolName)
			}
			if callID == "" {
				continue
			}
			appendMessage("user", map[string]any{
				"type":        "tool_result",
				"tool_use_id": callID,
				"content":     m.Content,
			})
		case "assistant":
			blocks := make([]any, 0, 1+len(m.ToolCalls))
			if strings.TrimSpace(m.Content) != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": m.Content})
			}
			for _, tc := range m.ToolCalls {
				name := strings.TrimSpace(tc.Function.Name)
				if name == "" {
					continue
				}
				input := tc.Function.Arguments
				if input == nil {
					input = map[string]any{}
				}
				blocks = append(blocks, map[string]any{"type": "tool_use", "id": strings.TrimSpace(tc.ID), "name": name, "input": input})
			}
			appendMessage("assistant", blocks...)
		default:
			if role == "" {
				role = "user"
			}
			blocks := make([]any, 0, 1+len(m.Images))
			if strings.TrimSpace(m.Content) != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": m.Content})
			}
			for _, image := range m.Images {
				mimeType := strings.TrimSpace(image.MimeType)
				if mimeType == "" {
					mimeType = "image/jpeg"
				}
				blocks = append(blocks, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": mimeType, "data": image.Data}})
			}
			appendMessage("user", blocks...)
		}
	}
	return strings.Join(systemParts, "\n\n"), out
}

func mapAnthropicTools(tools []llm.Tool) []anthropicTool {
	out := make([]anthropicTool, 0, len(tools))
	for _, tool := range tools {
		name := strings.TrimSpace(tool.Function.Name)
		if name == "" {
			continue
		}
		params := tool.Function.Parameters
		if params.Type == "" {
			params.Type = "object"
		}
		out = append(out, anthropicTool{Name: name, Description: strings.TrimSpace(tool.Function.Description), InputSchema: params})
	}
	return out
}

type anthropicUsage struct {
	reported                              bool
	inputReported, outputReported         bool
	cacheReadReported, cacheWriteReported bool
	InputTokens, OutputTokens             int
	CacheReadTokens, CacheWriteTokens     int
}

func (u *anthropicUsage) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	at := func(key string) (int, bool) {
		raw, ok := fields[key]
		if !ok || len(raw) == 0 || string(raw) == "null" {
			return 0, false
		}
		var v int
		if err := json.Unmarshal(raw, &v); err != nil {
			return 0, false
		}
		return v, true
	}
	if v, ok := at("input_tokens"); ok {
		u.InputTokens, u.inputReported = v, true
		u.reported = true
	}
	if v, ok := at("output_tokens"); ok {
		u.OutputTokens, u.outputReported = v, true
		u.reported = true
	}
	if v, ok := at("cache_read_input_tokens"); ok {
		u.CacheReadTokens, u.cacheReadReported = v, true
		u.reported = true
	}
	if v, ok := at("cache_creation_input_tokens"); ok {
		u.CacheWriteTokens, u.cacheWriteReported = v, true
		u.reported = true
	}
	return nil
}

func (u *anthropicUsage) merge(other anthropicUsage) {
	if other.inputReported {
		u.InputTokens, u.inputReported = other.InputTokens, true
	}
	if other.outputReported {
		u.OutputTokens, u.outputReported = other.OutputTokens, true
	}
	if other.cacheReadReported {
		u.CacheReadTokens, u.cacheReadReported = other.CacheReadTokens, true
	}
	if other.cacheWriteReported {
		u.CacheWriteTokens, u.cacheWriteReported = other.CacheWriteTokens, true
	}
	u.reported = u.reported || other.reported
}

func (u *anthropicUsage) apply(out *llm.ChatResponse) {
	totalInput := u.InputTokens + u.CacheReadTokens + u.CacheWriteTokens
	valid := u.InputTokens >= 0 && u.OutputTokens >= 0 && u.CacheReadTokens >= 0 && u.CacheWriteTokens >= 0
	reported := u.reported && valid
	out.PromptTokens = totalInput
	out.CompletionTokens = u.OutputTokens
	out.CacheReadTokens = u.CacheReadTokens
	out.CacheWriteTokens = u.CacheWriteTokens
	out.UsageReported = reported
	out.UsageComplete = reported && u.inputReported && u.outputReported
	if out.TotalTokens == 0 {
		out.TotalTokens = totalInput + u.OutputTokens
	}
}

type anthropicResponse struct {
	Model      string `json:"model"`
	StopReason string `json:"stop_reason"`
	Content    []struct {
		Type     string          `json:"type"`
		Text     string          `json:"text"`
		Thinking string          `json:"thinking"`
		ID       string          `json:"id"`
		Name     string          `json:"name"`
		Input    json.RawMessage `json:"input"`
	} `json:"content"`
	Usage anthropicUsage `json:"usage"`
	Error *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

func mapAnthropicStop(reason string, hasTools bool) (string, error) {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "end_turn", "stop_sequence", "pause_turn":
		if hasTools {
			return llm.FinishToolCalls, nil
		}
		return llm.FinishStop, nil
	case "max_tokens", "model_context_window_exceeded":
		return llm.FinishLength, nil
	case "tool_use":
		return llm.FinishToolCalls, nil
	case "refusal":
		return llm.FinishContentFilter, nil
	default:
		return llm.NormalizeFinishReason(reason), nil
	}
}

func decodeInput(raw json.RawMessage) map[string]any {
	if len(raw) == 0 || string(raw) == "null" {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return map[string]any{"_raw": string(raw)}
	}
	return out
}

func assembleAnthropic(resp anthropicResponse) (llm.ChatMessage, bool, error) {
	var text, thinking strings.Builder
	calls := make([]llm.ToolCall, 0)
	for _, block := range resp.Content {
		switch block.Type {
		case "text":
			text.WriteString(block.Text)
		case "thinking":
			thinking.WriteString(block.Thinking)
		case "tool_use":
			id := strings.TrimSpace(block.ID)
			name := strings.TrimSpace(block.Name)
			if id == "" || name == "" {
				return llm.ChatMessage{}, false, &llm.RetryableStreamError{Message: "anthropic stream tool call is missing identity"}
			}
			raw := string(block.Input)
			calls = append(calls, llm.ToolCall{ID: id, Function: llm.ToolFunction{Name: name, Arguments: decodeInput(block.Input), RawArguments: strings.TrimSpace(raw)}})
		}
	}
	return llm.ChatMessage{Role: "assistant", Content: text.String(), Thinking: thinking.String(), ToolCalls: calls}, len(calls) > 0, nil
}

func (c *Client) Chat(ctx context.Context, req llm.ChatRequest, cb func(llm.ChatMessage)) (*llm.ChatResponse, error) {
	if cb == nil {
		cb = func(llm.ChatMessage) {}
	}
	system, messages := mapAnthropicMessages(req.Messages)
	if len(messages) == 0 {
		return nil, &llm.ChatHTTPError{StatusCode: http.StatusBadRequest, Body: "empty input"}
	}
	maxTokens := 4096
	if req.MaxTokens != nil && *req.MaxTokens > 0 {
		maxTokens = *req.MaxTokens
	}
	body := anthropicRequest{
		Model: strings.TrimSpace(req.Model), MaxTokens: maxTokens, System: system,
		Messages: messages, Tools: mapAnthropicTools(req.Tools),
		Temperature: req.Temperature, TopP: req.TopP, StopSequences: req.Stop, Stream: req.Stream,
	}
	if strings.TrimSpace(string(req.ToolChoice)) == string(llm.ToolChoiceRequired) {
		body.ToolChoice = map[string]any{"type": "any"}
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal anthropic request: %w", err)
	}
	started := time.Now()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint(), bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("failed to create anthropic request: %w", err)
	}
	c.applyHeaders(httpReq)
	if req.Stream {
		httpReq.Header.Set("Accept", "text/event-stream")
	}
	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	resp, err := httpClient.Do(httpReq)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("anthropic request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return nil, &llm.ChatHTTPError{StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(raw))}
	}
	if !req.Stream {
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		if err != nil {
			return nil, fmt.Errorf("failed to read anthropic response: %w", err)
		}
		var decoded anthropicResponse
		if err := json.Unmarshal(raw, &decoded); err != nil {
			return nil, &llm.RetryableStreamError{Message: "anthropic response was malformed"}
		}
		if decoded.Error != nil {
			return nil, fmt.Errorf("anthropic request failed: %s", decoded.Error.Type)
		}
		return c.finishResponse(decoded, req.Model, started)
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 1024*1024), 2*1024*1024)
	var content, thinking strings.Builder
	type toolState struct {
		id, name string
		args     strings.Builder
	}
	tools := map[int]*toolState{}
	usage := anthropicUsage{}
	var stopReason, model string
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "[DONE]" {
			break
		}
		var envelope struct {
			Type    string `json:"type"`
			Index   int    `json:"index"`
			Message struct {
				Model string         `json:"model"`
				Usage anthropicUsage `json:"usage"`
			} `json:"message"`
			ContentBlock struct {
				Type  string          `json:"type"`
				ID    string          `json:"id"`
				Name  string          `json:"name"`
				Text  string          `json:"text"`
				Think string          `json:"thinking"`
				Input json.RawMessage `json:"input"`
			} `json:"content_block"`
			Delta struct {
				Type        string `json:"type"`
				Text        string `json:"text"`
				Thinking    string `json:"thinking"`
				PartialJSON string `json:"partial_json"`
				StopReason  string `json:"stop_reason"`
			} `json:"delta"`
			Usage anthropicUsage `json:"usage"`
			Error *struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(payload), &envelope); err != nil {
			return nil, &llm.RetryableStreamError{Message: "anthropic stream chunk was malformed"}
		}
		switch envelope.Type {
		case "message_start":
			model = envelope.Message.Model
			usage.merge(envelope.Message.Usage)
		case "content_block_start":
			switch envelope.ContentBlock.Type {
			case "text":
				if envelope.ContentBlock.Text != "" {
					content.WriteString(envelope.ContentBlock.Text)
					cb(llm.ChatMessage{Role: "assistant", Content: envelope.ContentBlock.Text})
				}
			case "thinking":
				if envelope.ContentBlock.Think != "" {
					thinking.WriteString(envelope.ContentBlock.Think)
					cb(llm.ChatMessage{Role: "assistant", Thinking: envelope.ContentBlock.Think})
				}
			case "tool_use":
				state := &toolState{id: envelope.ContentBlock.ID, name: envelope.ContentBlock.Name}
				if len(envelope.ContentBlock.Input) > 0 && string(envelope.ContentBlock.Input) != "null" {
					state.args.Write(envelope.ContentBlock.Input)
				}
				tools[envelope.Index] = state
			}
		case "content_block_delta":
			switch envelope.Delta.Type {
			case "text_delta":
				if envelope.Delta.Text != "" {
					content.WriteString(envelope.Delta.Text)
					cb(llm.ChatMessage{Role: "assistant", Content: envelope.Delta.Text})
				}
			case "thinking_delta":
				if envelope.Delta.Thinking != "" {
					thinking.WriteString(envelope.Delta.Thinking)
					cb(llm.ChatMessage{Role: "assistant", Thinking: envelope.Delta.Thinking})
				}
			case "input_json_delta":
				if state := tools[envelope.Index]; state != nil {
					state.args.WriteString(envelope.Delta.PartialJSON)
				}
			}
		case "message_delta":
			if envelope.Delta.StopReason != "" {
				stopReason = envelope.Delta.StopReason
			}
			usage.merge(envelope.Usage)
		case "error":
			code := "error"
			if envelope.Error != nil && envelope.Error.Type != "" {
				code = envelope.Error.Type
			}
			if code == "overloaded_error" || code == "api_error" || code == "rate_limit_error" {
				return nil, &llm.RetryableStreamError{Message: "anthropic stream failed: " + code}
			}
			return nil, fmt.Errorf("anthropic stream failed: %s", code)
		}
	}
	if err := scanner.Err(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, &llm.RetryableStreamError{Message: "anthropic stream interrupted"}
	}
	calls := make([]llm.ToolCall, 0, len(tools))
	indices := make([]int, 0, len(tools))
	for index := range tools {
		indices = append(indices, index)
	}
	sort.Ints(indices)
	for _, index := range indices {
		state := tools[index]
		if state == nil {
			continue
		}
		id, name := strings.TrimSpace(state.id), strings.TrimSpace(state.name)
		if id == "" || name == "" {
			return nil, &llm.RetryableStreamError{Message: "anthropic stream tool call is missing identity"}
		}
		raw := state.args.String()
		calls = append(calls, llm.ToolCall{ID: id, Function: llm.ToolFunction{Name: name, Arguments: decodeInput(json.RawMessage(raw)), RawArguments: raw}})
	}
	reason, err := mapAnthropicStop(stopReason, len(calls) > 0)
	if err != nil {
		return nil, err
	}
	out := &llm.ChatResponse{
		Model:      firstNonEmpty(model, req.Model),
		Message:    llm.ChatMessage{Role: "assistant", Content: content.String(), Thinking: thinking.String(), ToolCalls: calls},
		DurationMS: time.Since(started).Milliseconds(),
		DoneReason: llm.NormalizeFinishReason(reason),
	}
	usage.apply(out)
	return out, nil
}

func (c *Client) finishResponse(decoded anthropicResponse, fallbackModel string, started time.Time) (*llm.ChatResponse, error) {
	msg, hasTools, err := assembleAnthropic(decoded)
	if err != nil {
		return nil, err
	}
	reason, err := mapAnthropicStop(decoded.StopReason, hasTools)
	if err != nil {
		return nil, err
	}
	out := &llm.ChatResponse{
		Model:      firstNonEmpty(decoded.Model, strings.TrimSpace(fallbackModel)),
		Message:    msg,
		DurationMS: time.Since(started).Milliseconds(),
		DoneReason: llm.NormalizeFinishReason(reason),
	}
	decoded.Usage.apply(out)
	return out, nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
