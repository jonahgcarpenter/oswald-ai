package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/identity"
	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm"
)

func syntheticReplyPrincipal() identity.Principal {
	return identity.Principal{
		CanonicalUserID: "user-1",
		Gateway:         "imessage",
		ExternalID:      "user-1",
		Assurance:       identity.AssuranceBlueBubblesWebhook,
	}
}

func processWithReplyQuote(t *testing.T, a *Agent, sessionKey, prompt, quote string) *Response {
	t.Helper()
	response, err := a.Process(context.Background(), Request{
		RequestID:  "reply-quote",
		Principal:  syntheticReplyPrincipal(),
		SessionKey: sessionKey,
		Prompt:     prompt,
		ReplyQuote: quote,
	})
	if err != nil {
		t.Fatalf("process reply follow-up: %v", err)
	}
	return response
}

func TestProcessOmitsDuplicateReplyQuoteForDirectFollowUp(t *testing.T) {
	chat := &fakeChatter{responses: []*llm.ChatResponse{{Model: "test-model", Message: llm.ChatMessage{Role: "assistant", Content: "synthetic lineup answer"}}}}
	a, store := newTestAgent(t, chat, nil, nil)
	if _, err := processAgent(a, "seed", "imessage", "session", "user-1", "User", "initial question", nil, nil); err != nil {
		t.Fatalf("seed prior turn: %v", err)
	}

	chat.responses = []*llm.ChatResponse{{Model: "test-model", Message: llm.ChatMessage{Role: "assistant", Content: "synthetic follow-up answer"}}}
	processWithReplyQuote(t, a, "session", "[Replying to Oswald: \"synthetic lineup answer\"]\n\nnames dude", "synthetic lineup answer")

	messages := chat.requests[len(chat.requests)-1].Messages
	if len(messages) < 2 || messages[len(messages)-2].Role != "assistant" || messages[len(messages)-2].Content != "synthetic lineup answer" || messages[len(messages)-1].Role != "user" || messages[len(messages)-1].Content != "names dude" {
		t.Fatalf("follow-up prompt was not reduced to the bare follow-up: %+v", messages)
	}
	turns, err := store.RecentSessionTurns("user-1", "session", 1, 10)
	if err != nil || len(turns) == 0 || turns[0].UserText != "names dude" {
		t.Fatalf("stored follow-up kept the duplicate quote: turns=%+v err=%v", turns, err)
	}
}

func TestProcessOmitsDuplicateReplyQuoteWhenPersistedAssistantKeptAttachmentToken(t *testing.T) {
	chat := &fakeChatter{}
	a, store := newTestAgent(t, chat, nil, nil)
	path, _ := attachmentTestImage(t, a, "user-1")
	raw := "synthetic lineup caption ATTACHMENT:" + path
	chat.responses = []*llm.ChatResponse{{Model: "test-model", Message: llm.ChatMessage{Role: "assistant", Content: raw}}}
	if _, err := processAgent(a, "seed", "imessage", "session", "user-1", "User", "initial question", nil, nil); err != nil {
		t.Fatalf("seed prior attachment turn: %v", err)
	}
	turns, err := store.RecentSessionTurns("user-1", "session", 1, 10)
	if err != nil || len(turns) == 0 || turns[0].AssistantText != raw {
		t.Fatalf("seed turn did not persist raw attachment token: turns=%+v err=%v", turns, err)
	}

	chat.responses = []*llm.ChatResponse{{Model: "test-model", Message: llm.ChatMessage{Role: "assistant", Content: "synthetic follow-up answer"}}}
	processWithReplyQuote(t, a, "session", "[Replying to Oswald: \"synthetic lineup caption\"]\n\nnames dude", "synthetic lineup caption")

	messages := chat.requests[len(chat.requests)-1].Messages
	if len(messages) < 2 || messages[len(messages)-2].Role != "assistant" || messages[len(messages)-2].Content != raw || messages[len(messages)-1].Role != "user" || messages[len(messages)-1].Content != "names dude" {
		t.Fatalf("follow-up prompt was not reduced to the bare follow-up: %+v", messages)
	}
	turns, err = store.RecentSessionTurns("user-1", "session", 1, 10)
	if err != nil || len(turns) < 2 || turns[0].UserText != "names dude" {
		t.Fatalf("stored follow-up kept the duplicate quote: turns=%+v err=%v", turns, err)
	}
}

func TestProcessOmitsReplyQuoteAcrossLineEndingAndOuterWhitespace(t *testing.T) {
	chat := &fakeChatter{responses: []*llm.ChatResponse{{Model: "test-model", Message: llm.ChatMessage{Role: "assistant", Content: "first line\nsecond line"}}}}
	a, _ := newTestAgent(t, chat, nil, nil)
	if _, err := processAgent(a, "seed", "imessage", "session", "user-1", "User", "initial question", nil, nil); err != nil {
		t.Fatalf("seed prior turn: %v", err)
	}

	chat.responses = []*llm.ChatResponse{{Model: "test-model", Message: llm.ChatMessage{Role: "assistant", Content: "answer"}}}
	processWithReplyQuote(t, a, "session", "[Replying to Oswald: \"first line\\r\\nsecond line\"]\n\nfollow up", "first line\r\nsecond line")

	messages := chat.requests[len(chat.requests)-1].Messages
	if got := messages[len(messages)-1].Content; got != "follow up" {
		t.Fatalf("normalized duplicate quote was kept: %q", got)
	}
}

func TestProcessKeepsReplyQuoteUnlessItDirectlyFollowsTheMatchingAssistant(t *testing.T) {
	tests := []struct {
		name   string
		seed   []string
		prompt string
		quote  string
	}{
		{
			name:   "no history",
			prompt: "[Replying to Oswald: \"older answer\"]\n\nfollow up",
			quote:  "older answer",
		},
		{
			name:   "latest assistant differs",
			seed:   []string{"older answer", "newer answer"},
			prompt: "[Replying to Oswald: \"older answer\"]\n\nfollow up",
			quote:  "older answer",
		},
		{
			name:   "quoted text differs",
			seed:   []string{"assistant answer"},
			prompt: "[Replying to Oswald: \"different text\"]\n\nfollow up",
			quote:  "different text",
		},
		{
			name:   "empty follow up",
			seed:   []string{"assistant answer"},
			prompt: "[Replying to Oswald: \"assistant answer\"]",
			quote:  "assistant answer",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			chat := &fakeChatter{}
			a, _ := newTestAgent(t, chat, nil, nil)
			for i, answer := range tc.seed {
				chat.responses = []*llm.ChatResponse{{Model: "test-model", Message: llm.ChatMessage{Role: "assistant", Content: answer}}}
				if _, err := processAgent(a, "seed", "imessage", "session", "user-1", "User", "question", nil, nil); err != nil {
					t.Fatalf("seed turn %d: %v", i, err)
				}
			}
			chat.responses = []*llm.ChatResponse{{Model: "test-model", Message: llm.ChatMessage{Role: "assistant", Content: "answer"}}}
			processWithReplyQuote(t, a, "session", tc.prompt, tc.quote)
			messages := chat.requests[len(chat.requests)-1].Messages
			got := messages[len(messages)-1].Content
			if got != tc.prompt || !strings.Contains(got, "[Replying to ") {
				t.Fatalf("reply quote should stay intact, got %q", got)
			}
		})
	}
}

func TestStatelessReplyQuoteIsNeverOmitted(t *testing.T) {
	chat := &fakeChatter{responses: []*llm.ChatResponse{{Model: "test-model", Message: llm.ChatMessage{Role: "assistant", Content: "answer"}}}}
	a, _ := newTestAgent(t, chat, nil, nil)
	principal := syntheticReplyPrincipal()
	principal.Gateway = "openai"
	principal.ExternalID = identity.LocalOpenAIIdentifier
	principal.Assurance = identity.AssuranceLocalLoopback
	history := []llm.ChatMessage{{Role: "assistant", Content: "synthetic lineup answer"}}
	prompt := "[Replying to Oswald: \"synthetic lineup answer\"]\n\nnames dude"
	_, err := a.Process(context.Background(), Request{
		Principal: principal, SessionKey: "session", Prompt: prompt, ReplyQuote: "synthetic lineup answer",
		Stateless: true, ClientHistory: history,
	})
	if err != nil {
		t.Fatalf("stateless follow-up: %v", err)
	}
	messages := chat.requests[len(chat.requests)-1].Messages
	if got := messages[len(messages)-1].Content; got != prompt {
		t.Fatalf("stateless prompt lost its explicit reply quote: %q", got)
	}
}
