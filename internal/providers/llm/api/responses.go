package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm"
)

// ResponsesClient speaks the OpenAI Responses API (/v1/responses) with the
// same auth/header/session conventions as the Chat Completions client.
type ResponsesClient struct {
	*Client
}

// NewResponsesClient creates a generic Responses API client.
func NewResponsesClient(baseURL, apiKey, virtualKey string, log *config.Logger) *ResponsesClient {
	return &ResponsesClient{Client: NewClient(baseURL, apiKey, virtualKey, log)}
}

type responsesRequest struct {
	Model             string          `json:"model"`
	Instructions      string          `json:"instructions,omitempty"`
	Input             []any           `json:"input"`
	Tools             []responsesTool `json:"tools,omitempty"`
	ToolChoice        any             `json:"tool_choice,omitempty"`
	ParallelToolCalls *bool           `json:"parallel_tool_calls,omitempty"`
	Temperature       *float64        `json:"temperature,omitempty"`
	TopP              *float64        `json:"top_p,omitempty"`
	MaxOutputTokens   *int            `json:"max_output_tokens,omitempty"`
	Stream            bool            `json:"stream"`
	Store             bool            `json:"store"`
}

type responsesTool struct {
	Type        string `json:"type"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Parameters  any    `json:"parameters,omitempty"`
}

type responsesUsage struct {
	reported                                          bool
	promptReported, completionReported, totalReported bool
	cacheReadReported, reasoningReported              bool
	InputTokens, OutputTokens, TotalTokens            int
	CacheReadTokens, ReasoningTokens                  int
}

func (u *responsesUsage) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	at := func(key string) (int, bool) {
		raw, ok := fields[key]
		if !ok || len(raw) == 0 || string(raw) == "null" {
			return 0, false
		}
		var value int
		if err := json.Unmarshal(raw, &value); err != nil {
			return 0, false
		}
		return value, true
	}
	if v, ok := at("input_tokens"); ok {
		u.InputTokens, u.promptReported = v, true
		u.reported = true
	}
	if v, ok := at("prompt_tokens"); ok && !u.promptReported {
		u.InputTokens, u.promptReported = v, true
		u.reported = true
	}
	if v, ok := at("output_tokens"); ok {
		u.OutputTokens, u.completionReported = v, true
		u.reported = true
	}
	if v, ok := at("completion_tokens"); ok && !u.completionReported {
		u.OutputTokens, u.completionReported = v, true
		u.reported = true
	}
	if v, ok := at("total_tokens"); ok {
		u.TotalTokens, u.totalReported = v, true
		u.reported = true
	}
	for _, key := range []string{"input_tokens_details", "prompt_tokens_details"} {
		raw, ok := fields[key]
		if !ok || string(raw) == "null" {
			continue
		}
		var details map[string]json.RawMessage
		if err := json.Unmarshal(raw, &details); err == nil {
			if cached, ok := details["cached_tokens"]; ok && string(cached) != "null" {
				if err := json.Unmarshal(cached, &u.CacheReadTokens); err == nil {
					u.cacheReadReported = true
					u.reported = true
				}
			}
		}
	}
	for _, key := range []string{"output_tokens_details", "completion_tokens_details"} {
		raw, ok := fields[key]
		if !ok || string(raw) == "null" {
			continue
		}
		var details map[string]json.RawMessage
		if err := json.Unmarshal(raw, &details); err == nil {
			if reasoning, ok := details["reasoning_tokens"]; ok && string(reasoning) != "null" {
				if err := json.Unmarshal(reasoning, &u.ReasoningTokens); err == nil {
					u.reasoningReported = true
					u.reported = true
				}
			}
		}
	}
	return nil
}

type responsesErrorDetail struct {
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
	Type    string `json:"type,omitempty"`
}

type responsesOutputContent struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}

type responsesSummaryPart struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
}

type responsesOutputItem struct {
	Type      string                   `json:"type"`
	ID        string                   `json:"id,omitempty"`
	Phase     string                   `json:"phase,omitempty"`
	Role      string                   `json:"role,omitempty"`
	Content   []responsesOutputContent `json:"content,omitempty"`
	Summary   []responsesSummaryPart   `json:"summary,omitempty"`
	CallID    string                   `json:"call_id,omitempty"`
	Name      string                   `json:"name,omitempty"`
	Arguments string                   `json:"arguments,omitempty"`
}

type responsesResponse struct {
	ID                string                `json:"id,omitempty"`
	Model             string                `json:"model,omitempty"`
	Status            string                `json:"status,omitempty"`
	Output            []responsesOutputItem `json:"output,omitempty"`
	Usage             responsesUsage        `json:"usage,omitempty"`
	IncompleteDetails *struct {
		Reason string `json:"reason,omitempty"`
		Type   string `json:"type,omitempty"`
	} `json:"incomplete_details,omitempty"`
	Error *responsesErrorDetail `json:"error,omitempty"`
}

type responsesEvent struct {
	Type        string                `json:"type"`
	Delta       string                `json:"delta,omitempty"`
	Text        string                `json:"text,omitempty"`
	ItemID      string                `json:"item_id,omitempty"`
	OutputIndex int                   `json:"output_index,omitempty"`
	Item        *responsesOutputItem  `json:"item,omitempty"`
	Response    *responsesResponse    `json:"response,omitempty"`
	Error       *responsesErrorDetail `json:"error,omitempty"`
}

func responsesInput(messages []llm.ChatMessage) (string, []any) {
	var instructions []string
	input := make([]any, 0, len(messages))
	for _, m := range messages {
		role := strings.TrimSpace(m.Role)
		switch role {
		case "system", "developer":
			if text := strings.TrimSpace(m.Content); text != "" {
				instructions = append(instructions, text)
			}
			continue
		case "tool":
			callID := strings.TrimSpace(m.ToolCallID)
			if callID == "" {
				callID = strings.TrimSpace(m.ToolName)
			}
			if callID == "" {
				continue
			}
			input = append(input, map[string]any{"type": "function_call_output", "call_id": callID, "output": m.Content})
			continue
		}
		if role == "" {
			role = "user"
		}
		if role == "assistant" {
			if strings.TrimSpace(m.Content) != "" || (len(m.ToolCalls) == 0 && len(m.Images) == 0) {
				item := map[string]any{
					"type":    "message",
					"role":    "assistant",
					"content": []map[string]any{{"type": "output_text", "text": m.Content}},
				}
				if strings.TrimSpace(m.Phase) != "" {
					item["phase"] = m.Phase
				}
				input = append(input, item)
			}
			for _, tc := range m.ToolCalls {
				raw := strings.TrimSpace(tc.Function.RawArguments)
				if raw == "" && len(tc.Function.Arguments) > 0 {
					if encoded, err := json.Marshal(tc.Function.Arguments); err == nil {
						raw = string(encoded)
					}
				}
				input = append(input, map[string]any{
					"type":      "function_call",
					"call_id":   strings.TrimSpace(tc.ID),
					"name":      strings.TrimSpace(tc.Function.Name),
					"arguments": raw,
				})
			}
			continue
		}
		parts := make([]map[string]any, 0, 1+len(m.Images))
		if strings.TrimSpace(m.Content) != "" {
			parts = append(parts, map[string]any{"type": "input_text", "text": m.Content})
		}
		for _, image := range m.Images {
			mimeType := strings.TrimSpace(image.MimeType)
			if mimeType == "" {
				mimeType = "image/jpeg"
			}
			parts = append(parts, map[string]any{"type": "input_image", "image_url": "data:" + mimeType + ";base64," + image.Data})
		}
		if len(parts) == 0 {
			continue
		}
		input = append(input, map[string]any{"type": "message", "role": role, "content": parts})
	}
	return strings.Join(instructions, "\n\n"), input
}

func responsesTools(tools []llm.Tool) []responsesTool {
	out := make([]responsesTool, 0, len(tools))
	for _, t := range tools {
		name := strings.TrimSpace(t.Function.Name)
		if name == "" {
			continue
		}
		tool := responsesTool{Type: "function", Name: name, Description: strings.TrimSpace(t.Function.Description)}
		if t.Function.Parameters.Type != "" || len(t.Function.Parameters.Properties) > 0 {
			tool.Parameters = t.Function.Parameters
		}
		out = append(out, tool)
	}
	return out
}

func responsesFinish(resp responsesResponse) (string, error) {
	hasCalls := false
	for _, item := range resp.Output {
		if item.Type == "function_call" || item.Type == "custom_tool_call" {
			hasCalls = true
			break
		}
	}
	status := strings.ToLower(strings.TrimSpace(resp.Status))
	switch status {
	case "failed", "cancelled":
		code := "failed"
		if resp.Error != nil && strings.TrimSpace(resp.Error.Code) != "" {
			code = resp.Error.Code
		}
		if code == "server_error" || code == "rate_limit_exceeded" || code == "overloaded" {
			return "", &llm.RetryableStreamError{Message: "responses stream failed: " + code}
		}
		return "", fmt.Errorf("responses stream failed: %s", code)
	case "incomplete":
		reason := ""
		if resp.IncompleteDetails != nil {
			reason = strings.TrimSpace(resp.IncompleteDetails.Reason)
			if reason == "" {
				reason = strings.TrimSpace(resp.IncompleteDetails.Type)
			}
		}
		switch reason {
		case "max_output_tokens", "max_tokens", "length":
			return llm.FinishLength, nil
		case "content_filter", "safety":
			return llm.FinishContentFilter, nil
		default:
			return "", &llm.RetryableStreamError{Message: "responses stream incomplete"}
		}
	}
	if hasCalls {
		return llm.FinishToolCalls, nil
	}
	return llm.FinishStop, nil
}

func assembleResponsesOutput(resp responsesResponse) (llm.ChatMessage, string) {
	var all, final, commentary, thinking strings.Builder
	hasFinalPhase := false
	hasCommentaryPhase := false
	calls := make([]llm.ToolCall, 0)
	for _, item := range resp.Output {
		switch item.Type {
		case "message":
			text := ""
			for _, part := range item.Content {
				if part.Type == "output_text" || part.Type == "text" || part.Type == "refusal" {
					text += part.Text
				}
			}
			all.WriteString(text)
			switch strings.TrimSpace(item.Phase) {
			case "commentary":
				commentary.WriteString(text)
				hasCommentaryPhase = true
			case "final_answer":
				final.WriteString(text)
				hasFinalPhase = true
			default:
				final.WriteString(text)
			}
		case "reasoning":
			for _, part := range item.Summary {
				if part.Text != "" {
					if thinking.Len() > 0 {
						thinking.WriteString("\n\n")
					}
					thinking.WriteString(part.Text)
				}
			}
			for _, part := range item.Content {
				if part.Text != "" {
					if thinking.Len() > 0 {
						thinking.WriteString("\n\n")
					}
					thinking.WriteString(part.Text)
				}
			}
		case "function_call":
			callID := strings.TrimSpace(item.CallID)
			if callID == "" {
				callID = strings.TrimSpace(item.ID)
			}
			name := strings.TrimSpace(item.Name)
			if callID == "" || name == "" {
				calls = append(calls, llm.ToolCall{ID: callID, Function: llm.ToolFunction{Name: name, RawArguments: strings.TrimSpace(item.Arguments)}})
				continue
			}
			raw := strings.TrimSpace(item.Arguments)
			calls = append(calls, llm.ToolCall{ID: callID, Function: llm.ToolFunction{Name: name, Arguments: decodeToolArguments(raw), RawArguments: raw}})
		}
	}
	msg := llm.ChatMessage{Role: "assistant", Thinking: thinking.String(), ToolCalls: calls}
	if len(calls) > 0 {
		msg.Content = all.String()
		if commentary.Len() > 0 && final.Len() == 0 {
			msg.Phase = "commentary"
		} else if final.Len() > 0 && commentary.Len() == 0 && hasFinalPhase {
			msg.Phase = "final_answer"
		}
		return msg, msg.Phase
	}
	if final.Len() > 0 {
		msg.Content = final.String()
		if hasFinalPhase || hasCommentaryPhase {
			msg.Phase = "final_answer"
		}
		return msg, msg.Phase
	}
	if commentary.Len() > 0 {
		msg.Content = commentary.String()
		msg.Phase = "commentary"
		return msg, msg.Phase
	}
	msg.Content = all.String()
	return msg, msg.Phase
}

func applyResponsesUsage(resp *llm.ChatResponse, usage responsesUsage) {
	valid := usage.InputTokens >= 0 && usage.OutputTokens >= 0 && usage.TotalTokens >= 0 && usage.CacheReadTokens >= 0 && usage.ReasoningTokens >= 0
	reported := usage.reported && valid
	resp.PromptTokens = usage.InputTokens
	resp.CompletionTokens = usage.OutputTokens
	resp.TotalTokens = usage.TotalTokens
	resp.CacheReadTokens = usage.CacheReadTokens
	resp.ReasoningTokens = usage.ReasoningTokens
	resp.UsageReported = reported
	resp.UsageComplete = reported && usage.promptReported && usage.completionReported
}

func validateResponsesCalls(calls []llm.ToolCall) error {
	for _, call := range calls {
		if strings.TrimSpace(call.ID) == "" || strings.TrimSpace(call.Function.Name) == "" {
			return &llm.RetryableStreamError{Message: "responses stream function call is missing identity"}
		}
	}
	return nil
}

// Chat implements llm.Chatter over POST /v1/responses.
func (c *ResponsesClient) Chat(ctx context.Context, req llm.ChatRequest, chatStreamCallback func(chunk llm.ChatMessage)) (*llm.ChatResponse, error) {
	if chatStreamCallback == nil {
		chatStreamCallback = func(llm.ChatMessage) {}
	}
	instructions, input := responsesInput(req.Messages)
	if len(input) == 0 {
		return nil, &llm.ChatHTTPError{StatusCode: http.StatusBadRequest, Body: "empty input"}
	}
	body := responsesRequest{
		Model:             strings.TrimSpace(req.Model),
		Instructions:      instructions,
		Input:             input,
		Tools:             responsesTools(req.Tools),
		ParallelToolCalls: req.ParallelToolCalls,
		Temperature:       req.Temperature,
		TopP:              req.TopP,
		MaxOutputTokens:   req.MaxTokens,
		Stream:            req.Stream,
		Store:             false,
	}
	if choice := strings.TrimSpace(string(req.ToolChoice)); choice != "" {
		body.ToolChoice = choice
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal responses request: %w", err)
	}
	endpoint := strings.TrimRight(c.BaseURL, "/") + "/v1/responses"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("failed to create responses request: %w", err)
	}
	c.applyHeaders(httpReq)
	sessionID := strings.TrimSpace(req.SessionID)
	if sessionID == "" {
		sessionID = sessionIDFromContext(ctx)
	}
	applySessionHeader(httpReq, sessionID)
	startedAt := time.Now()
	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("responses request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return nil, &llm.ChatHTTPError{StatusCode: resp.StatusCode, Body: bodySnippet(raw)}
	}
	if !req.Stream {
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		if err != nil {
			return nil, fmt.Errorf("failed to read responses body: %w", err)
		}
		var completed responsesResponse
		if err := json.Unmarshal(raw, &completed); err != nil {
			return nil, &llm.RetryableStreamError{Message: "responses response was malformed"}
		}
		return c.completedResponse(&completed, req.Model, startedAt)
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 1024*1024), 2*1024*1024)
	var completed *responsesResponse
	itemPhases := map[string]string{}
	itemByIndex := map[int]*responsesOutputItem{}
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "[DONE]" {
			break
		}
		var event responsesEvent
		if err := json.Unmarshal([]byte(payload), &event); err != nil {
			return nil, &llm.RetryableStreamError{Message: "responses stream chunk was malformed"}
		}
		switch event.Type {
		case "response.output_item.added":
			if event.Item != nil {
				itemByIndex[event.OutputIndex] = event.Item
				if event.Item.ID != "" {
					itemPhases[event.Item.ID] = event.Item.Phase
				}
			}
		case "response.output_item.done":
			if event.Item != nil {
				itemByIndex[event.OutputIndex] = event.Item
				if event.Item.ID != "" {
					itemPhases[event.Item.ID] = event.Item.Phase
				}
			}
		case "response.output_text.delta":
			if event.Delta != "" {
				phase := itemPhases[event.ItemID]
				chatStreamCallback(llm.ChatMessage{Role: "assistant", Content: event.Delta, Phase: phase})
			}
		case "response.reasoning_summary_text.delta", "response.reasoning.delta":
			if event.Delta != "" {
				chatStreamCallback(llm.ChatMessage{Role: "assistant", Thinking: event.Delta})
			}
		case "response.completed", "response.incomplete":
			if event.Response != nil {
				completed = event.Response
			}
		case "response.failed":
			code := "failed"
			message := ""
			if event.Response != nil && event.Response.Error != nil {
				if event.Response.Error.Code != "" {
					code = event.Response.Error.Code
				}
				message = event.Response.Error.Message
			}
			if event.Error != nil {
				if event.Error.Code != "" {
					code = event.Error.Code
				}
				message = event.Error.Message
			}
			if code == "server_error" || code == "rate_limit_exceeded" || code == "overloaded" {
				return nil, &llm.RetryableStreamError{Message: "responses stream failed: " + code}
			}
			if message != "" {
				return nil, fmt.Errorf("responses stream failed: %s", code)
			}
			return nil, fmt.Errorf("responses stream failed: %s", code)
		case "error":
			code := "error"
			if event.Error != nil && event.Error.Code != "" {
				code = event.Error.Code
			}
			if code == "server_error" || code == "rate_limit_exceeded" || code == "overloaded" {
				return nil, &llm.RetryableStreamError{Message: "responses stream failed: " + code}
			}
			return nil, fmt.Errorf("responses stream failed: %s", code)
		}
	}
	if err := scanner.Err(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, &llm.RetryableStreamError{Message: "responses stream interrupted"}
	}
	if completed == nil {
		return nil, &llm.RetryableStreamError{Message: "responses stream ended without completion"}
	}
	return c.completedResponse(completed, req.Model, startedAt)
}

func (c *ResponsesClient) completedResponse(resp *responsesResponse, fallbackModel string, startedAt time.Time) (*llm.ChatResponse, error) {
	reason, err := responsesFinish(*resp)
	if err != nil {
		return nil, err
	}
	message, _ := assembleResponsesOutput(*resp)
	if err := validateResponsesCalls(message.ToolCalls); err != nil {
		return nil, err
	}
	out := &llm.ChatResponse{
		Model:      firstNonEmpty(resp.Model, strings.TrimSpace(fallbackModel)),
		Message:    message,
		DurationMS: time.Since(startedAt).Milliseconds(),
		DoneReason: llm.NormalizeFinishReason(reason),
	}
	applyResponsesUsage(out, resp.Usage)
	return out, nil
}
