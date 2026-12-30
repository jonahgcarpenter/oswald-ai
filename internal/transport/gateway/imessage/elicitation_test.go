package imessage

import (
	"strings"
	"testing"

	"github.com/jonahgcarpenter/oswald-ai/internal/mcp"
)

func TestIMessageElicitationAskSendsThreadedReply(t *testing.T) {
	bb := newFakeBlueBubbles(t)
	g, b, _ := newIMessageTestGateway(t, bb.server.URL)
	defer b.Shutdown()
	defer bb.server.Close()
	r := &runtimeResponder{
		gateway:             g,
		requestID:           "req-elicit",
		chatGUID:            "chat-direct",
		selectedMessageGUID: "msg-9",
		sessionKey:          "imessage:dm:+15551234567",
		senderID:            "+15551234567",
		typingGate:          newTypingGate(),
		typingAllowed:       make(chan struct{}),
	}
	notify := g.elicitationAskNotifier(r, "req-elicit")
	if notify == nil {
		t.Fatal("no elicitation asker wired for imessage")
	}
	field := mcp.ElicitationField{Name: "approval_choice", Title: "Approve send?", Type: "string", Enum: []string{"ALLOW_ONCE", "DENY_ONCE"}, EnumNames: []string{"Allow once", "Don't allow"}}
	if err := notify(mcp.ElicitationNotice{Server: "gmail", Tool: "send_message", Message: "Send to alice@example.com?", Field: &field, FieldCount: 1, MinutesLeft: 5}); err != nil {
		t.Fatalf("elicitation ask failed: %v", err)
	}
	if !bb.waitForSentCount(1) {
		t.Fatalf("elicitation ask was not sent, got %+v", bb.sentMessages())
	}
	sent := bb.sentMessages()
	if len(sent) != 1 || !strings.Contains(sent[0].Message, "alice@example.com") || !strings.Contains(sent[0].Message, "A. Allow once") || !strings.Contains(sent[0].Message, "B. Don't allow") {
		t.Fatalf("elicitation ask malformed: %+v", sent)
	}
	if sent[0].SelectedMessageGUID != "msg-9" {
		t.Fatalf("ask lost reply threading: %+v", sent[0])
	}
}

func TestIMessageElicitationAnswerConsumedPreBroker(t *testing.T) {
	bb := newFakeBlueBubbles(t)
	defer bb.server.Close()
	g, b, model := newIMessageTestGateway(t, bb.server.URL)
	defer b.Shutdown()
	mcp.ResetElicitations()
	defer mcp.ResetElicitations()
	chat := messageChat{GUID: "chat-direct", Style: chatStyleDirect}
	sessionKey := g.sessionKey(chat, "+15551234567")
	answer := make(chan mcp.ElicitationAnswer, 1)
	if !mcp.RequestElicitation(mcp.ElicitationPending{Profile: "default", SessionKey: sessionKey, Answer: answer}) {
		t.Fatal("request rejected")
	}
	g.processIncomingMessage(webhookMessage{
		GUID:   "ans-1",
		Text:   "B",
		Handle: messageHandle{Address: "+15551234567"},
		Chats:  []messageChat{chat},
	})
	select {
	case ans := <-answer:
		if ans.Text != "B" {
			t.Fatalf("wrong answer delivered: %q", ans.Text)
		}
	default:
		t.Fatal("answer did not reach the parked ask")
	}
	if len(model.primaryRequests()) != 0 {
		t.Fatalf("consumed answer started a turn: %v", model.primaryRequests())
	}
}
