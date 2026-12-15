package gemini

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm"
)

// Client speaks the native Gemini generateContent / streamGenerateContent API.
type Client struct {
	BaseURL    string
	APIKey     string
	HTTPClient *http.Client
	log        *config.Logger
}

func NewClient(baseURL, apiKey string, log *config.Logger) *Client {
	return &Client{BaseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"), APIKey: strings.TrimSpace(apiKey), HTTPClient: &http.Client{}, log: log}
}

type geminiPart struct {
	Text         string              `json:"text,omitempty"`
	InlineData   *geminiInlineData   `json:"inlineData,omitempty"`
	FunctionCall *geminiCall         `json:"functionCall,omitempty"`
	FunctionResp *geminiResponsePart `json:"functionResponse,omitempty"`
	Thought      bool                `json:"thought,omitempty"`
}

type geminiInlineData struct {
	MimeType string `json:"mimeType"`
	Data     string `json:"data"`
}

type geminiCall struct {
	Name string          `json:"name"`
	Args json.RawMessage `json:"args,omitempty"`
}

type geminiResponsePart struct {
	Name     string         `json:"name"`
	Response map[string]any `json:"response"`
}

type geminiContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []geminiPart `json:"parts"`
}

type geminiTool struct {
	FunctionDeclarations []geminiFunctionDeclaration `json:"functionDeclarations"`
}

type geminiFunctionDeclaration struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Parameters  any    `json:"parameters,omitempty"`
}

type geminiToolConfig struct {
	FunctionCallingConfig geminiFunctionCallingConfig `json:"functionCallingConfig"`
}

type geminiFunctionCallingConfig struct {
	Mode string `json:"mode"`
}

type geminiGenerationConfig struct {
	Temperature      *float64 `json:"temperature,omitempty"`
	TopP             *float64 `json:"topP,omitempty"`
	MaxOutputTokens  *int     `json:"maxOutputTokens,omitempty"`
	StopSequences    []string `json:"stopSequences,omitempty"`
	ResponseMimeType string   `json:"responseMimeType,omitempty"`
}

type geminiRequest struct {
	Contents          []geminiContent         `json:"contents"`
	SystemInstruction *geminiContent          `json:"systemInstruction,omitempty"`
	Tools             []geminiTool            `json:"tools,omitempty"`
	ToolConfig        *geminiToolConfig       `json:"toolConfig,omitempty"`
	GenerationConfig  *geminiGenerationConfig `json:"generationConfig,omitempty"`
}

func mapGeminiRequest(req llm.ChatRequest) (geminiRequest, error) {
	var systemParts []string
	contents := make([]geminiContent, 0, len(req.Messages))
	appendPart := func(role string, parts ...geminiPart) {
		if len(parts) == 0 {
			return
		}
		if len(contents) > 0 && contents[len(contents)-1].Role == role {
			contents[len(contents)-1].Parts = append(contents[len(contents)-1].Parts, parts...)
			return
		}
		contents = append(contents, geminiContent{Role: role, Parts: parts})
	}
	for _, m := range req.Messages {
		role := strings.TrimSpace(m.Role)
		switch role {
		case "system", "developer":
			if text := strings.TrimSpace(m.Content); text != "" {
				systemParts = append(systemParts, text)
			}
		case "assistant":
			parts := make([]geminiPart, 0, 1+len(m.ToolCalls))
			if m.Content != "" {
				parts = append(parts, geminiPart{Text: m.Content})
			}
			for _, tc := range m.ToolCalls {
				name := strings.TrimSpace(tc.Function.Name)
				if name == "" {
					continue
				}
				raw, err := json.Marshal(tc.Function.Arguments)
				if err != nil || len(tc.Function.Arguments) == 0 {
					raw = []byte("{}")
				}
				parts = append(parts, geminiPart{FunctionCall: &geminiCall{Name: name, Args: raw}})
			}
			appendPart("model", parts...)
		case "tool":
			name := strings.TrimSpace(m.ToolName)
			if name == "" {
				name = strings.TrimSpace(m.ToolCallID)
			}
			if name == "" {
				continue
			}
			appendPart("user", geminiPart{FunctionResp: &geminiResponsePart{Name: name, Response: map[string]any{"result": m.Content}}})
		default:
			parts := make([]geminiPart, 0, 1+len(m.Images))
			if m.Content != "" {
				parts = append(parts, geminiPart{Text: m.Content})
			}
			for _, image := range m.Images {
				mimeType := strings.TrimSpace(image.MimeType)
				if mimeType == "" {
					mimeType = "image/jpeg"
				}
				parts = append(parts, geminiPart{InlineData: &geminiInlineData{MimeType: mimeType, Data: image.Data}})
			}
			appendPart("user", parts...)
		}
	}
	if len(contents) == 0 {
		return geminiRequest{}, &llm.ChatHTTPError{StatusCode: http.StatusBadRequest, Body: "empty input"}
	}
	out := geminiRequest{Contents: contents}
	if len(systemParts) > 0 {
		out.SystemInstruction = &geminiContent{Parts: []geminiPart{{Text: strings.Join(systemParts, "\n\n")}}}
	}
	if len(req.Tools) > 0 {
		decls := make([]geminiFunctionDeclaration, 0, len(req.Tools))
		for _, tool := range req.Tools {
			name := strings.TrimSpace(tool.Function.Name)
			if name == "" {
				continue
			}
			decl := geminiFunctionDeclaration{Name: name, Description: strings.TrimSpace(tool.Function.Description)}
			params := tool.Function.Parameters
			if params.Type != "" || len(params.Properties) > 0 {
				decl.Parameters = params
			}
			decls = append(decls, decl)
		}
		if len(decls) > 0 {
			out.Tools = []geminiTool{{FunctionDeclarations: decls}}
		}
	}
	if strings.TrimSpace(string(req.ToolChoice)) == string(llm.ToolChoiceRequired) {
		out.ToolConfig = &geminiToolConfig{FunctionCallingConfig: geminiFunctionCallingConfig{Mode: "ANY"}}
	}
	gen := &geminiGenerationConfig{Temperature: req.Temperature, TopP: req.TopP, MaxOutputTokens: req.MaxTokens, StopSequences: req.Stop}
	if strings.TrimSpace(req.Format) == "json_object" {
		gen.ResponseMimeType = "application/json"
	}
	if gen.Temperature != nil || gen.TopP != nil || gen.MaxOutputTokens != nil || len(gen.StopSequences) > 0 || gen.ResponseMimeType != "" {
		out.GenerationConfig = gen
	}
	return out, nil
}

type geminiResponse struct {
	Candidates []struct {
		Content struct {
			Parts []geminiPart `json:"parts"`
		} `json:"content"`
		FinishReason string `json:"finishReason"`
	} `json:"candidates"`
	UsageMetadata struct {
		PromptTokenCount        *int `json:"promptTokenCount"`
		CachedContentTokenCount *int `json:"cachedContentTokenCount"`
		CandidatesTokenCount    *int `json:"candidatesTokenCount"`
		ThoughtsTokenCount      *int `json:"thoughtsTokenCount"`
		TotalTokenCount         *int `json:"totalTokenCount"`
	} `json:"usageMetadata"`
	ModelVersion string `json:"modelVersion"`
	Error        *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Status  string `json:"status"`
	} `json:"error"`
}

func geminiFinish(reason string, hasTools bool) (string, error) {
	switch strings.ToUpper(strings.TrimSpace(reason)) {
	case "", "STOP":
		if hasTools {
			return llm.FinishToolCalls, nil
		}
		return llm.FinishStop, nil
	case "MAX_TOKENS":
		return llm.FinishLength, nil
	case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "IMAGE_SAFETY":
		return llm.FinishContentFilter, nil
	case "MALFORMED_FUNCTION_CALL", "UNEXPECTED_TOOL_CALL", "TOO_MANY_TOOL_CALLS", "MISSING_THOUGHT_SIGNATURE":
		return "", &llm.RetryableStreamError{Message: "gemini stream function call was malformed"}
	default:
		return llm.NormalizeFinishReason(reason), nil
	}
}

func geminiCallArgs(raw json.RawMessage) map[string]any {
	if len(raw) == 0 || string(raw) == "null" {
		return map[string]any{}
	}
	var args map[string]any
	if err := json.Unmarshal(raw, &args); err != nil {
		return map[string]any{"_raw": string(raw)}
	}
	return args
}

func geminiParts(parts []geminiPart, cb func(llm.ChatMessage)) (content, thinking strings.Builder, calls []llm.ToolCall, hasTools bool, err error) {
	for _, part := range parts {
		if part.FunctionCall != nil {
			name := strings.TrimSpace(part.FunctionCall.Name)
			if name == "" {
				return content, thinking, nil, false, &llm.RetryableStreamError{Message: "gemini stream function call is missing name"}
			}
			raw := strings.TrimSpace(string(part.FunctionCall.Args))
			if raw == "" {
				raw = "{}"
			}
			calls = append(calls, llm.ToolCall{ID: fmt.Sprintf("gemini_call_%d", len(calls)+1), Function: llm.ToolFunction{Name: name, Arguments: geminiCallArgs(part.FunctionCall.Args), RawArguments: raw}})
			hasTools = true
			continue
		}
		if part.Text == "" {
			continue
		}
		if part.Thought {
			thinking.WriteString(part.Text)
			cb(llm.ChatMessage{Role: "assistant", Thinking: part.Text})
		} else {
			content.WriteString(part.Text)
			cb(llm.ChatMessage{Role: "assistant", Content: part.Text})
		}
	}
	return content, thinking, calls, hasTools, nil
}

func applyGeminiUsage(resp *geminiResponse, out *llm.ChatResponse) {
	meta := resp.UsageMetadata
	reported := false
	inputReported, outputReported := false, false
	input, output, cache, reasoning, total := 0, 0, 0, 0, 0
	if meta.PromptTokenCount != nil {
		input = *meta.PromptTokenCount
		inputReported = true
		reported = true
	}
	if meta.CachedContentTokenCount != nil {
		cache = *meta.CachedContentTokenCount
	}
	if meta.CandidatesTokenCount != nil {
		output = *meta.CandidatesTokenCount
		outputReported = true
		reported = true
	}
	if meta.ThoughtsTokenCount != nil {
		reasoning = *meta.ThoughtsTokenCount
		output += reasoning
		reported = true
	}
	if meta.TotalTokenCount != nil {
		total = *meta.TotalTokenCount
	}
	valid := input >= 0 && output >= 0 && cache >= 0 && reasoning >= 0 && total >= 0
	out.PromptTokens = input
	out.CompletionTokens = output
	out.CacheReadTokens = cache
	out.ReasoningTokens = reasoning
	if total > 0 {
		out.TotalTokens = total
	} else {
		out.TotalTokens = input + output
	}
	out.UsageReported = reported && valid
	out.UsageComplete = out.UsageReported && inputReported && outputReported
}

func decodeGeminiResponse(resp geminiResponse, req llm.ChatRequest, started time.Time, cb func(llm.ChatMessage)) (*llm.ChatResponse, error) {
	if resp.Error != nil {
		if resp.Error.Status == "UNAVAILABLE" || resp.Error.Code == 503 || resp.Error.Code == 429 {
			return nil, &llm.RetryableStreamError{Message: "gemini request failed: " + resp.Error.Status}
		}
		return nil, fmt.Errorf("gemini request failed: %s", resp.Error.Status)
	}
	var content, thinking strings.Builder
	var calls []llm.ToolCall
	var finish string
	hasTools := false
	for _, candidate := range resp.Candidates {
		c, t, candidateCalls, candidateTools, err := geminiParts(candidate.Content.Parts, cb)
		if err != nil {
			return nil, err
		}
		content.WriteString(c.String())
		thinking.WriteString(t.String())
		calls = append(calls, candidateCalls...)
		hasTools = hasTools || candidateTools
		if candidate.FinishReason != "" {
			finish = candidate.FinishReason
		}
	}
	reason, err := geminiFinish(finish, hasTools)
	if err != nil {
		return nil, err
	}
	out := &llm.ChatResponse{
		Model:      firstNonEmpty(resp.ModelVersion, req.Model),
		Message:    llm.ChatMessage{Role: "assistant", Content: content.String(), Thinking: thinking.String(), ToolCalls: calls},
		DurationMS: time.Since(started).Milliseconds(),
		DoneReason: llm.NormalizeFinishReason(reason),
	}
	applyGeminiUsage(&resp, out)
	return out, nil
}

func geminiEndpoint(baseURL, model string, stream bool) (string, error) {
	base := strings.TrimSuffix(strings.TrimSuffix(strings.TrimRight(strings.TrimSpace(baseURL), "/"), "/v1beta"), "/v1")
	model = strings.TrimSpace(model)
	if model == "" {
		return "", fmt.Errorf("gemini model is required")
	}
	if !strings.HasPrefix(model, "models/") {
		model = "models/" + model
	}
	action := ":generateContent"
	if stream {
		action = ":streamGenerateContent"
	}
	endpoint := base + "/v1beta/" + model + action
	if stream {
		endpoint += "?alt=sse"
	}
	// Validate before network use; url.Path escapes slash inside model if needed.
	if _, err := url.Parse(endpoint); err != nil {
		return "", fmt.Errorf("invalid gemini endpoint: %w", err)
	}
	return endpoint, nil
}

func (c *Client) Chat(ctx context.Context, req llm.ChatRequest, cb func(llm.ChatMessage)) (*llm.ChatResponse, error) {
	if cb == nil {
		cb = func(llm.ChatMessage) {}
	}
	body, err := mapGeminiRequest(req)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal gemini request: %w", err)
	}
	endpoint, err := geminiEndpoint(c.BaseURL, req.Model, req.Stream)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("failed to create gemini request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if c.APIKey != "" {
		httpReq.Header.Set("x-goog-api-key", c.APIKey)
	}
	if req.Stream {
		httpReq.Header.Set("Accept", "text/event-stream")
	}
	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	started := time.Now()
	resp, err := httpClient.Do(httpReq)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("gemini request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return nil, &llm.ChatHTTPError{StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(raw))}
	}
	if !req.Stream {
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		if err != nil {
			return nil, &llm.RetryableStreamError{Message: "gemini response read failed"}
		}
		var decoded geminiResponse
		if err := json.Unmarshal(raw, &decoded); err != nil {
			return nil, &llm.RetryableStreamError{Message: "gemini response was malformed"}
		}
		return decodeGeminiResponse(decoded, req, started, cb)
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 1024*1024), 2*1024*1024)
	var content, thinking strings.Builder
	var calls []llm.ToolCall
	var finish string
	hasTools := false
	usageResp := geminiResponse{}
	model := req.Model
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "[DONE]" {
			break
		}
		var chunk geminiResponse
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			return nil, &llm.RetryableStreamError{Message: "gemini stream chunk was malformed"}
		}
		if chunk.Error != nil {
			if chunk.Error.Status == "UNAVAILABLE" || chunk.Error.Code == 503 || chunk.Error.Code == 429 {
				return nil, &llm.RetryableStreamError{Message: "gemini stream failed: " + chunk.Error.Status}
			}
			return nil, fmt.Errorf("gemini stream failed: %s", chunk.Error.Status)
		}
		if chunk.ModelVersion != "" {
			model = chunk.ModelVersion
		}
		if chunk.UsageMetadata.PromptTokenCount != nil || chunk.UsageMetadata.CandidatesTokenCount != nil || chunk.UsageMetadata.TotalTokenCount != nil {
			usageResp.UsageMetadata = chunk.UsageMetadata
		}
		for _, candidate := range chunk.Candidates {
			c, t, candidateCalls, candidateTools, err := geminiParts(candidate.Content.Parts, cb)
			if err != nil {
				return nil, err
			}
			content.WriteString(c.String())
			thinking.WriteString(t.String())
			calls = append(calls, candidateCalls...)
			hasTools = hasTools || candidateTools
			if candidate.FinishReason != "" {
				finish = candidate.FinishReason
			}
		}
	}
	if err := scanner.Err(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, &llm.RetryableStreamError{Message: "gemini stream interrupted"}
	}
	reason, err := geminiFinish(finish, hasTools)
	if err != nil {
		return nil, err
	}
	out := &llm.ChatResponse{
		Model:      model,
		Message:    llm.ChatMessage{Role: "assistant", Content: content.String(), Thinking: thinking.String(), ToolCalls: calls},
		DurationMS: time.Since(started).Milliseconds(),
		DoneReason: llm.NormalizeFinishReason(reason),
	}
	applyGeminiUsage(&usageResp, out)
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
