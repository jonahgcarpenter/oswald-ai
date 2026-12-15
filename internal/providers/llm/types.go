package llm

import (
	"context"
	"encoding/json"
)

// ToolFunction holds the name and arguments of a single tool invocation.
type ToolFunction struct {
	Name         string                 `json:"name"`
	Arguments    map[string]interface{} `json:"arguments"`
	RawArguments string                 `json:"-"`
}

// ToolCall represents a single tool call emitted by the model.
type ToolCall struct {
	ID       string       `json:"id,omitempty"`
	Function ToolFunction `json:"function"`
}

// ImageGeometry describes request-local source coordinates and displayed dimensions.
// Region, when present, is [x1, y1, x2, y2] with exclusive upper coordinates.
type ImageGeometry struct {
	SourceWidth, SourceHeight int
	Width, Height             int
	Region                    *[4]int
}

// InputImage is a validated image payload attached to a model message.
// Data must contain base64-encoded normalized image bytes.
type InputImage struct {
	MimeType          string         `json:"mime_type,omitempty"`
	Data              string         `json:"data"`
	Source            string         `json:"source,omitempty"`
	IsGIFContactSheet bool           `json:"-"`
	Geometry          *ImageGeometry `json:"-"`
}

// ChatMessage is a single turn in a conversation.
type ChatMessage struct {
	Role       string       `json:"role"`
	Content    string       `json:"content"`
	Name       string       `json:"name,omitempty"`
	Images     []InputImage `json:"images,omitempty"`
	Thinking   string       `json:"thinking,omitempty"`
	ToolCalls  []ToolCall   `json:"tool_calls,omitempty"`
	ToolName   string       `json:"tool_name,omitempty"`
	ToolCallID string       `json:"tool_call_id,omitempty"`
	// Phase identifies a provider-emitted assistant text channel when the
	// transport exposes one (Responses commentary/final_answer). Empty means
	// the transport has no separate channel metadata.
	Phase string `json:"phase,omitempty"`
}

// ToolParameterProperty describes a single property within a tool's parameter schema.
type ToolParameterProperty struct {
	Type                 string                           `json:"type"`
	Description          string                           `json:"description,omitempty"`
	Default              interface{}                      `json:"default,omitempty"`
	Enum                 []string                         `json:"enum,omitempty"`
	Properties           map[string]ToolParameterProperty `json:"properties,omitempty"`
	Required             []string                         `json:"required,omitempty"`
	Items                *ToolParameterProperty           `json:"items,omitempty"`
	MinItems             *int                             `json:"minItems,omitempty"`
	MaxItems             *int                             `json:"maxItems,omitempty"`
	Minimum              *float64                         `json:"minimum,omitempty"`
	Maximum              *float64                         `json:"maximum,omitempty"`
	MinLength            *int                             `json:"minLength,omitempty"`
	MaxLength            *int                             `json:"maxLength,omitempty"`
	AdditionalProperties *bool                            `json:"additionalProperties,omitempty"`
}

// MarshalJSON always emits an explicit required array so providers never
// infer requiredness from an absent key: empty means nothing is required.
func (p ToolParameterProperty) MarshalJSON() ([]byte, error) {
	type propertyPlain ToolParameterProperty
	required := p.Required
	if len(required) == 0 {
		required = []string{}
	}
	return json.Marshal(struct {
		propertyPlain
		Required []string `json:"required"`
	}{propertyPlain: propertyPlain(p), Required: required})
}

// ToolParameters is the JSON Schema object describing a tool's input parameters.
type ToolParameters struct {
	Type                 string                           `json:"type"`
	Properties           map[string]ToolParameterProperty `json:"properties"`
	Required             []string                         `json:"required,omitempty"`
	AdditionalProperties *bool                            `json:"additionalProperties,omitempty"`
}

// MarshalJSON always emits an explicit required array so providers never
// infer requiredness from an absent key: empty means nothing is required.
func (p ToolParameters) MarshalJSON() ([]byte, error) {
	type parametersPlain ToolParameters
	required := p.Required
	if len(required) == 0 {
		required = []string{}
	}
	return json.Marshal(struct {
		parametersPlain
		Required []string `json:"required"`
	}{parametersPlain: parametersPlain(p), Required: required})
}

// ToolDefinition holds the schema for a single function tool.
type ToolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  ToolParameters `json:"parameters"`
}

// Tool wraps a ToolDefinition with its type identifier (always "function").
type Tool struct {
	Type     string         `json:"type"`
	Function ToolDefinition `json:"function"`
}

// ToolChoice controls whether the provider may choose or must call a tool.
type ToolChoice string

const (
	// ToolChoiceRequired requires a tool call. Callers that need one specific
	// tool must advertise only that tool and disable parallel tool calls.
	ToolChoiceRequired ToolChoice = "required"
)

// ChatRequest is the provider-neutral payload for a chat-style LLM request.
type ChatRequest struct {
	Model string `json:"model"`
	User  string `json:"user,omitempty"`
	// SessionID carries a stable per-conversation identifier for providers
	// that require session affinity (OpenCode Go's x-opencode-session).
	// It is sent as a header, never in the JSON body.
	SessionID         string        `json:"-"`
	Messages          []ChatMessage `json:"messages"`
	Tools             []Tool        `json:"tools,omitempty"`
	ToolChoice        ToolChoice    `json:"tool_choice,omitempty"`
	ParallelToolCalls *bool         `json:"parallel_tool_calls,omitempty"`
	Temperature       *float64      `json:"temperature,omitempty"`
	TopP              *float64      `json:"top_p,omitempty"`
	FrequencyPenalty  *float64      `json:"frequency_penalty,omitempty"`
	PresencePenalty   *float64      `json:"presence_penalty,omitempty"`
	Seed              *int64        `json:"seed,omitempty"`
	Stop              []string      `json:"stop,omitempty"`
	MaxTokens         *int          `json:"max_tokens,omitempty"`
	Format            string        `json:"format,omitempty"`
	Stream            bool          `json:"stream"`
}

// ChatResponse is the standardized reply from a chat LLM call.
type ChatResponse struct {
	Model            string
	Message          ChatMessage
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
	CacheReadTokens  int
	CacheWriteTokens int
	ReasoningTokens  int
	UsageReported    bool
	UsageComplete    bool
	DurationMS       int64
	DoneReason       string
}

// EmbedRequest is the provider-neutral payload for an embedding request.
type EmbedRequest struct {
	Model string `json:"model"`
	Input string `json:"input"`
}

// EmbedResponse contains vectors returned by an embedding endpoint.
type EmbedResponse struct {
	Model      string
	Embeddings [][]float64
}

// Chatter describes the chat capability the agent depends on.
type Chatter interface {
	Chat(ctx context.Context, req ChatRequest, chatStreamCallback func(chunk ChatMessage)) (*ChatResponse, error)
}

// Embedder describes the embedding capability used for semantic memory retrieval.
type Embedder interface {
	Embed(ctx context.Context, req EmbedRequest) (*EmbedResponse, error)
}
