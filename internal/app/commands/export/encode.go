package export

import (
	"bytes"
	"encoding/json"
	"strings"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/app/commands"
	"github.com/jonahgcarpenter/oswald-ai/internal/session/compaction"
	"github.com/jonahgcarpenter/oswald-ai/internal/session/memory"
)

const (
	exportFormat  = "oswald.session-export"
	exportVersion = 1
)

type document struct {
	Format     string          `json:"format"`
	Version    int             `json:"version"`
	ExportedAt string          `json:"exported_at"`
	Platform   platform        `json:"platform"`
	Session    session         `json:"session"`
	Messages   []exportMessage `json:"messages"`
}

type platform struct {
	Name     string `json:"name"`
	ChatType string `json:"chat_type"`
	ChatID   string `json:"chat_id"`
}

type session struct {
	ID        string  `json:"id"`
	StartedAt string  `json:"started_at"`
	EndedAt   *string `json:"ended_at"`
}

type exportMessage struct {
	Index      int              `json:"index"`
	Role       string           `json:"role"`
	Timestamp  string           `json:"timestamp,omitempty"`
	Source     string           `json:"source,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
	Name       string           `json:"name,omitempty"`
	Content    string           `json:"content,omitempty"`
	Reasoning  string           `json:"reasoning,omitempty"`
	ToolCalls  []exportToolCall `json:"tool_calls,omitempty"`
	Compacted  *bool            `json:"compacted,omitempty"`
	StopReason string           `json:"stop_reason,omitempty"`
}

type exportToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments any    `json:"arguments"`
}

type storedToolCall struct {
	ID       string `json:"id"`
	CallID   string `json:"call_id"`
	Function struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	} `json:"function"`
}

func encodeDocument(sessionData memory.SessionExport, summary string, exportedAt time.Time) ([]byte, error) {
	doc := document{
		Format:     exportFormat,
		Version:    exportVersion,
		ExportedAt: formatTimestamp(exportedAt),
		Platform: platform{
			Name:     sessionData.Platform,
			ChatType: sessionData.ChatType,
			ChatID:   sessionData.ChatID,
		},
		Session: session{
			ID:        sessionData.ID,
			StartedAt: formatTimestamp(sessionData.StartedAt),
		},
	}
	if sessionData.EndedAt != nil {
		ended := formatTimestamp(*sessionData.EndedAt)
		doc.Session.EndedAt = &ended
	}

	messages := make([]exportMessage, 0, len(sessionData.Messages)+2)
	if sessionData.SystemPrompt != "" {
		systemCompacted := false
		messages = append(messages, exportMessage{
			Role:      "system",
			Timestamp: formatTimestamp(sessionData.StartedAt),
			Content:   sessionData.SystemPrompt,
			Compacted: &systemCompacted,
		})
	}
	lastCompacted := -1
	for _, row := range sessionData.Messages {
		message := exportMessage{Role: row.Role}
		if !row.Timestamp.IsZero() {
			message.Timestamp = formatTimestamp(row.Timestamp)
		}
		if row.ToolCallID != "" {
			message.ToolCallID = row.ToolCallID
		}
		if row.ToolName != "" {
			message.Name = row.ToolName
		}
		if row.Content != "" {
			message.Content = row.Content
		}
		if row.Reasoning != "" {
			message.Reasoning = row.Reasoning
		}
		if row.ToolCalls != "" {
			calls, err := decodeStoredToolCalls(row.ToolCalls)
			if err != nil {
				return nil, err
			}
			message.ToolCalls = calls
		}
		compacted := row.Compacted
		message.Compacted = &compacted
		if compacted {
			lastCompacted = len(messages)
		}
		stopReason := row.AgentStopReason
		if stopReason == "" {
			stopReason = row.FinishReason
		}
		if stopReason != "" {
			message.StopReason = stopReason
		}
		messages = append(messages, message)
	}
	if lastCompacted >= 0 && summary != "" {
		if rendered := compaction.RenderMarkdownSummary(summary); rendered != "" {
			insertAt := lastCompacted + 1
			messages = append(messages, exportMessage{})
			copy(messages[insertAt+1:], messages[insertAt:])
			messages[insertAt] = exportMessage{
				Role:    "user",
				Source:  "compaction",
				Content: rendered,
			}
		}
	}
	for index := range messages {
		messages[index].Index = index + 1
	}
	doc.Messages = messages

	var body bytes.Buffer
	encoder := json.NewEncoder(&body)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(doc); err != nil {
		return nil, err
	}
	if body.Len() > commands.MaxAttachmentBytes {
		return nil, errTooLarge
	}
	return body.Bytes(), nil
}

func decodeStoredToolCalls(raw string) ([]exportToolCall, error) {
	var stored []storedToolCall
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		return nil, errToolCalls
	}
	calls := make([]exportToolCall, 0, len(stored))
	for _, call := range stored {
		id := call.ID
		if id == "" {
			id = call.CallID
		}
		arguments, err := decodeArguments(call.Function.Arguments)
		if err != nil {
			return nil, err
		}
		calls = append(calls, exportToolCall{
			ID:        id,
			Name:      call.Function.Name,
			Arguments: arguments,
		})
	}
	return calls, nil
}

func decodeArguments(raw json.RawMessage) (any, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var encoded string
	if err := json.Unmarshal(raw, &encoded); err == nil {
		var parsed any
		if err := json.Unmarshal([]byte(encoded), &parsed); err == nil {
			return parsed, nil
		}
		return encoded, nil
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, errToolCalls
	}
	return value, nil
}

func formatTimestamp(timestamp time.Time) string {
	return timestamp.UTC().Format(time.RFC3339)
}

func exportFilename(sessionID string) string {
	var name strings.Builder
	for _, r := range sessionID {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			name.WriteRune(r)
		}
	}
	if name.Len() == 0 {
		name.WriteString("session")
	}
	return "oswald-session-" + name.String() + ".json"
}
