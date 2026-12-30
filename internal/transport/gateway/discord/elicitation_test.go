package discord

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/agent"
	"github.com/jonahgcarpenter/oswald-ai/internal/mcp"
)

func TestDiscordElicitationButtonsFulfillApproval(t *testing.T) {
	mcp.ResetElicitations()
	defer mcp.ResetElicitations()
	ts := newInteractionTestServer(t)
	defer ts.server.Close()
	dg := newInteractionTestGateway(t, ts.server.URL)
	answer := make(chan mcp.ElicitationAnswer, 1)
	if !mcp.RequestElicitation(mcp.ElicitationPending{Profile: "alice", SessionKey: "discord:dm:123", Answer: answer}) {
		t.Fatal("elicitation request rejected")
	}
	pinAsk(t, dg, "alice", "channel-1", "discord:dm:123", "123", "Approve send?", &agent.AskNotice{Kind: agent.AskElicitation, Question: "Approve send?", Choices: []string{"Allow once", "Don't allow"}})
	sent := ts.sentPayloads()
	if len(sent) != 1 {
		t.Fatalf("sent messages=%d, want 1", len(sent))
	}
	choiceA := findCustomID(t, sent[0], ":A")
	findCustomID(t, sent[0], ":cancel")
	dg.handleReceivedInteraction(askInteraction(choiceA, "123", "channel-1", "", "Approve send?"), "req-elicit", time.Now())
	select {
	case ans := <-answer:
		if ans.Text != "A" {
			t.Fatalf("elicitation answer=%q, want A", ans.Text)
		}
	default:
		t.Fatal("elicitation button did not fulfill the ask")
	}
	callbacks := ts.callbackPayloads()
	data, _ := callbacks[0]["data"].(map[string]any)
	if !strings.Contains(fmt.Sprint(data["content"]), "Selected: Allow once") {
		t.Fatalf("unexpected elicitation callback: %+v", callbacks[0])
	}
	ids := strings.Join(componentCustomIDs(sent[0]), ",")
	if !strings.Contains(ids, ":elicitation:") || !strings.Contains(ids, ":A") {
		t.Fatalf("elicitation component ids malformed: %s", ids)
	}
}

func TestDiscordElicitationAnswerConsumedPreBroker(t *testing.T) {
	dg, b, chat := newDiscordTestGateway(t, "")
	defer b.Shutdown()
	mcp.ResetElicitations()
	defer mcp.ResetElicitations()
	answer := make(chan mcp.ElicitationAnswer, 1)
	if !mcp.RequestElicitation(mcp.ElicitationPending{Profile: "default", SessionKey: "discord:dm:123", Answer: answer}) {
		t.Fatal("request rejected")
	}
	dg.handleReceivedMessage(discordMessage("ans-1", "channel-1", "", "123", "frag", "B"), "req-elicit", time.Now())
	select {
	case ans := <-answer:
		if ans.Text != "B" {
			t.Fatalf("wrong answer delivered: %q", ans.Text)
		}
	default:
		t.Fatal("answer did not reach the parked ask")
	}
	if len(primaryDiscordRequests(chat.requests)) != 0 {
		t.Fatalf("consumed answer started a turn: %v", chat.requests)
	}
}

func TestDiscordElicitationCancelButton(t *testing.T) {
	mcp.ResetElicitations()
	defer mcp.ResetElicitations()
	ts := newInteractionTestServer(t)
	defer ts.server.Close()
	dg := newInteractionTestGateway(t, ts.server.URL)
	answer := make(chan mcp.ElicitationAnswer, 1)
	if !mcp.RequestElicitation(mcp.ElicitationPending{Profile: "alice", SessionKey: "discord:dm:123", Answer: answer}) {
		t.Fatal("elicitation request rejected")
	}
	pinAsk(t, dg, "alice", "channel-1", "discord:dm:123", "123", "Approve send?", &agent.AskNotice{Kind: agent.AskElicitation, Question: "Approve send?", Choices: []string{"Allow once"}})
	cancelID := findCustomID(t, ts.sentPayloads()[0], ":cancel")
	dg.handleReceivedInteraction(askInteraction(cancelID, "123", "channel-1", "", "Approve send?"), "req-cancel", time.Now())
	select {
	case ans := <-answer:
		if ans.Text != "cancel" {
			t.Fatalf("cancel answer=%q", ans.Text)
		}
	default:
		t.Fatal("cancel did not fulfill the pending ask")
	}
}
