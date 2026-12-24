package imessage

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/agent"
	"github.com/jonahgcarpenter/oswald-ai/internal/app/commands"
	"github.com/jonahgcarpenter/oswald-ai/internal/broker"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/identity"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/profiles"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/requestctx"
	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm"
	"github.com/jonahgcarpenter/oswald-ai/internal/session/compaction/budget"
	"github.com/jonahgcarpenter/oswald-ai/internal/session/memory"
	"github.com/jonahgcarpenter/oswald-ai/internal/session/soul"
	"github.com/jonahgcarpenter/oswald-ai/internal/tools/governance"
	"github.com/jonahgcarpenter/oswald-ai/internal/tools/registry"
	gatewayruntime "github.com/jonahgcarpenter/oswald-ai/internal/transport/gateway/runtime"
	"github.com/jonahgcarpenter/oswald-ai/internal/transport/media"
	"github.com/jonahgcarpenter/oswald-ai/internal/workspace"
)

func TestIMessageProcessDirectMessageSendsReply(t *testing.T) {
	bb := newFakeBlueBubbles(t)
	g, b, chat := newIMessageTestGateway(t, bb.server.URL)
	defer b.Shutdown()
	defer bb.server.Close()

	g.processIncomingMessage(webhookMessage{
		GUID:   "msg-1",
		Text:   "hello imessage",
		Handle: messageHandle{Address: "+1 (555) 123-4567"},
		Chats:  []messageChat{{GUID: "chat-direct", Style: chatStyleDirect}},
	})

	primary := primaryIMessageRequests(chat.requests)
	if len(primary) != 1 {
		t.Fatalf("expected one LLM request, got %d", len(primary))
	}
	messages := primary[0].Messages
	if len(messages) != 2 || messages[0].Role != "system" || !strings.Contains(messages[0].Content, "You are Oswald.") || !strings.Contains(messages[0].Content, "**Platform notes:**") || messages[1].Role != "user" || messages[1].Content != "hello imessage" {
		t.Fatalf("unexpected prompt: %+v", messages)
	}
	if bb.sentMessage() != "imessage response" {
		t.Fatalf("unexpected sent messages: %+v", bb.sentMessages())
	}
	if sent := bb.sentMessages(); len(sent) != 1 || sent[0].Method != "" || sent[0].SelectedMessageGUID != "" {
		t.Fatalf("expected plain text send, got %+v", sent)
	}
	if _, ok := g.lookupMessage("sent-1"); !ok {
		t.Fatal("expected sent bot message remembered")
	}
	principal := chat.lastPrincipal()
	if principal.CanonicalUserID == "" || principal.Gateway != "imessage" || principal.ExternalID != "+15551234567" || principal.Assurance != identity.AssuranceBlueBubblesWebhook {
		t.Fatalf("unexpected principal: %+v", principal)
	}
}

func TestIMessageGroupMentionMustLeadMessage(t *testing.T) {
	bb := newFakeBlueBubbles(t)
	defer bb.server.Close()
	g, b, model := newIMessageTestGateway(t, bb.server.URL)
	defer b.Shutdown()

	// A mid-sentence name is not an invocation, even though it contains "Oswald".
	for _, text := range []string{"What do you think Oswald will think?", "Please ask oswald about it", "NotOswald hello", "Oswaldian hello"} {
		g.processIncomingMessage(webhookMessage{
			GUID: "msg-1", Text: text,
			Handle: messageHandle{Address: "+15551234567"},
			Chats:  []messageChat{{GUID: "chat;+;group", Style: chatStyleGroup}},
		})
	}
	if len(model.primaryRequests()) != 0 || len(bb.sentMessages()) != 0 {
		t.Fatalf("non-leading mention caused work: requests=%d sent=%v", len(model.primaryRequests()), bb.sentMessages())
	}

	// A leading mention invokes and is stripped from the prompt.
	for i, text := range []string{"@Oswald hello", "Oswald hello", "  @Oswald   hello  "} {
		g.processIncomingMessage(webhookMessage{
			GUID: fmt.Sprintf("lead-%d", i), Text: text,
			Handle: messageHandle{Address: "+15551234567"},
			Chats:  []messageChat{{GUID: "chat;+;group", Style: chatStyleGroup}},
		})
		requests := model.primaryRequests()
		if len(requests) != i+1 || requests[i].Messages[len(requests[i].Messages)-1].Content != "hello" {
			t.Fatalf("leading mention %q did not produce a clean prompt: %v", text, requests)
		}
	}
}

func TestIMessageLinkFirstMentionStillInvokes(t *testing.T) {
	bb := newFakeBlueBubbles(t)
	defer bb.server.Close()
	g, b, model := newIMessageTestGateway(t, bb.server.URL)
	defer b.Shutdown()

	// iMessage delivers a pasted link as its own bubble ahead of the typed
	// text. Coalescing joins them link-first, which must not bury the mention.
	g.processIncomingMessage(webhookMessage{
		GUID: "link-first", Text: "https://x.com/gamegpu_com/status/123\nOswald does the data support this?",
		Handle: messageHandle{Address: "+15551234567"},
		Chats:  []messageChat{{GUID: "chat;+;group", Style: chatStyleGroup}},
	})
	requests := model.primaryRequests()
	if len(requests) != 1 {
		t.Fatalf("link-first mention was ignored: requests=%d", len(requests))
	}
	got := requests[0].Messages[len(requests[0].Messages)-1].Content
	if !strings.Contains(got, "https://x.com/gamegpu_com/status/123") || !strings.Contains(got, "does the data support this?") {
		t.Fatalf("link context lost from prompt: %q", got)
	}
	if strings.Contains(got, "Oswald does the data") {
		t.Fatalf("mention not stripped after link prefix: %q", got)
	}

	// A bare link with no mention must still be ignored in groups.
	before := len(model.primaryRequests())
	g.processIncomingMessage(webhookMessage{
		GUID: "link-only", Text: "https://x.com/gamegpu_com/status/123",
		Handle: messageHandle{Address: "+15551234567"},
		Chats:  []messageChat{{GUID: "chat;+;group", Style: chatStyleGroup}},
	})
	if len(model.primaryRequests()) != before {
		t.Fatal("link without mention invoked the agent")
	}

	// Any coalesced part may carry the invocation, not just a link prefix.
	g.processIncomingMessage(webhookMessage{
		GUID: "second-part", Text: "some context\nOswald help with this",
		Handle: messageHandle{Address: "+15551234567"},
		Chats:  []messageChat{{GUID: "chat;+;group", Style: chatStyleGroup}},
	})
	requests = model.primaryRequests()
	if len(requests) != before+1 {
		t.Fatalf("second-part mention was ignored: requests=%d", len(requests))
	}
	got = requests[before].Messages[len(requests[before].Messages)-1].Content
	if !strings.Contains(got, "some context") || !strings.Contains(got, "help with this") {
		t.Fatalf("coalesced context lost from prompt: %q", got)
	}
}

func TestIMessageCoalescesRapidPartsIntoSingleTurn(t *testing.T) {
	bb := newFakeBlueBubbles(t)
	defer bb.server.Close()
	g, b, model := newIMessageTestGateway(t, bb.server.URL)
	defer b.Shutdown()
	g.coalesceQuiet = 20 * time.Millisecond
	g.coalesceMaxHold = 100 * time.Millisecond

	handle := messageHandle{Address: "+15551234567"}
	chats := []messageChat{{GUID: "chat-direct", Style: chatStyleDirect}}
	now := time.Now()
	g.enqueueCoalesced(webhookMessage{GUID: "coalesce-1", Text: "first bubble", Handle: handle, Chats: chats}, "req-coalesce-1", now)
	g.enqueueCoalesced(webhookMessage{GUID: "coalesce-2", Text: "second bubble", Handle: handle, Chats: chats}, "req-coalesce-2", now)
	requests := waitForPrimaryIMessageRequests(t, model, 1)
	if len(requests) != 1 {
		t.Fatalf("coalesced requests=%d, want 1", len(requests))
	}
	got := requests[0].Messages[len(requests[0].Messages)-1].Content
	if !strings.Contains(got, "first bubble") || !strings.Contains(got, "second bubble") {
		t.Fatalf("coalesced prompt lost parts: %q", got)
	}
	time.Sleep(60 * time.Millisecond)
	if len(model.primaryRequests()) != 1 {
		t.Fatalf("coalesced parts started extra turns: %d", len(model.primaryRequests()))
	}
}

func TestIMessageLeadingMentionInDirectMessageIsStrippedNotGated(t *testing.T) {
	bb := newFakeBlueBubbles(t)
	defer bb.server.Close()
	g, b, model := newIMessageTestGateway(t, bb.server.URL)
	defer b.Shutdown()

	// Direct messages never require a mention, but a leading mention is removed.
	for i, text := range []string{"@Oswald hello", "What do you think Oswald will think?"} {
		g.processIncomingMessage(webhookMessage{
			GUID: fmt.Sprintf("dm-%d", i), Text: text,
			Handle: messageHandle{Address: "+15551234567"},
			Chats:  []messageChat{{GUID: "chat-direct", Style: chatStyleDirect}},
		})
		requests := model.primaryRequests()
		if len(requests) != i+1 {
			t.Fatalf("direct message %q was not processed: %v", text, requests)
		}
	}
	if got := model.primaryRequests()[0].Messages[1].Content; got != "hello" {
		t.Fatalf("leading mention not stripped from DM: %q", got)
	}
	if got := model.primaryRequests()[1].Messages[1].Content; got != "What do you think Oswald will think?" {
		t.Fatalf("mid-sentence name rewritten in DM: %q", got)
	}
}

func TestIMessageConfiguredMentionPatternAnchorsAndStrips(t *testing.T) {
	bb := newFakeBlueBubbles(t)
	defer bb.server.Close()
	g, b, model := newIMessageTestGateway(t, bb.server.URL)
	defer b.Shutdown()
	g.MentionPatterns = []*regexp.Regexp{regexp.MustCompile(`^(?:hey oswald\b[,:\-]?)`)}

	g.processIncomingMessage(webhookMessage{
		GUID: "custom-1", Text: "hey oswald, status?",
		Handle: messageHandle{Address: "+15551234567"},
		Chats:  []messageChat{{GUID: "chat;+;group", Style: chatStyleGroup}},
	})
	g.processIncomingMessage(webhookMessage{
		GUID: "custom-2", Text: "ask hey oswald a question",
		Handle: messageHandle{Address: "+15551234567"},
		Chats:  []messageChat{{GUID: "chat;+;group", Style: chatStyleGroup}},
	})
	requests := model.primaryRequests()
	if len(requests) != 1 {
		t.Fatalf("configured pattern did not anchor to message start: %v", requests)
	}
	if got := requests[0].Messages[len(requests[0].Messages)-1].Content; got != "status?" {
		t.Fatalf("configured mention not stripped: %q", got)
	}
}

func TestIMessageCommandAttachmentMultipartSend(t *testing.T) {
	var filename, mimeType, chatGUID, name, tempGUID, selectedMessageGUID, method string
	var attachmentData []byte
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
		if r.URL.Query().Get("password") != "pw" {
			t.Fatalf("missing BlueBubbles password")
		}
		if r.URL.Path != "/api/v1/message/attachment" {
			http.NotFound(w, r)
			return
		}
		if err := r.ParseMultipartForm(commands.MaxAttachmentBytes + 1024); err != nil {
			t.Fatalf("parse attachment: %v", err)
		}
		file, header, err := r.FormFile("attachment")
		if err != nil {
			t.Fatalf("read attachment: %v", err)
		}
		defer file.Close()
		filename = header.Filename
		mimeType = header.Header.Get("Content-Type")
		attachmentData, err = io.ReadAll(file)
		if err != nil {
			t.Fatal(err)
		}
		chatGUID = r.FormValue("chatGuid")
		name = r.FormValue("name")
		tempGUID = r.FormValue("tempGuid")
		selectedMessageGUID = r.FormValue("selectedMessageGuid")
		method = r.FormValue("method")
		_, _ = w.Write([]byte(`{"data":{"guid":"sent-1"}}`))
	}))
	defer server.Close()
	g := &Gateway{BlueBubblesURL: server.URL, BlueBubblesPassword: "pw", Log: config.NewLogger(config.LevelError)}
	guid, err := g.sendCommandAttachment("chat-1", "", commands.Attachment{Filename: "export.json", MIMEType: "application/json", Data: []byte("private-content")})
	if err != nil {
		t.Fatal(err)
	}
	if guid != "sent-1" {
		t.Fatalf("attachment GUID=%q want %q", guid, "sent-1")
	}
	if requestCount != 1 || filename != "export.json" || mimeType != "application/json" || string(attachmentData) != "private-content" || chatGUID != "chat-1" || name != "export.json" || tempGUID == "" {
		t.Fatalf("unexpected attachment request count=%d filename=%q mime=%q data=%q chat=%q name=%q temp_set=%t", requestCount, filename, mimeType, attachmentData, chatGUID, name, tempGUID != "")
	}
	if selectedMessageGUID != "" || method != "" {
		t.Fatalf("plain attachment send leaked thread fields selected=%q method=%q", selectedMessageGUID, method)
	}
}

func TestIMessageCommandAttachmentProviderFailures(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		http.Error(w, "private-content", http.StatusBadGateway)
	}))
	defer server.Close()
	g := &Gateway{BlueBubblesURL: server.URL, BlueBubblesPassword: "pw", Log: config.NewLogger(config.LevelError)}
	_, err := g.sendCommandAttachment("chat-1", "", commands.Attachment{Filename: "export.json", MIMEType: "application/json", Data: []byte("private-content")})
	if err == nil || strings.Contains(err.Error(), "private-content") || calls != 1 {
		t.Fatalf("error=%v calls=%d", err, calls)
	}
}

func TestIMessageCommandAttachmentsSendTextBeforePartsAndStopOnFailure(t *testing.T) {
	var calls []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/message/text":
			calls = append(calls, "text")
			_, _ = w.Write([]byte(`{"data":{"guid":"text-1"}}`))
		case "/api/v1/message/attachment":
			if err := r.ParseMultipartForm(commands.MaxAttachmentBytes + 1024); err != nil {
				t.Fatal(err)
			}
			file, header, err := r.FormFile("attachment")
			if err != nil {
				t.Fatal(err)
			}
			_ = file.Close()
			calls = append(calls, "send:"+header.Filename)
			if header.Filename == "part002" {
				http.Error(w, "failed", http.StatusBadGateway)
				return
			}
			_, _ = w.Write([]byte(`{"data":{"guid":"attachment-1"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	g := &Gateway{BlueBubblesURL: server.URL, BlueBubblesPassword: "pw", Log: config.NewLogger(config.LevelError), messageIndex: make(map[string]messageContext)}
	responder := runtimeResponder{gateway: g, chatGUID: "chat-1"}
	err := responder.SendCommandResponse(commands.Result{Text: "join in order", Attachments: []commands.Attachment{
		{Filename: "part001", MIMEType: "application/octet-stream", Data: []byte("first")},
		{Filename: "part002", MIMEType: "application/octet-stream", Data: []byte("second")},
		{Filename: "part003", MIMEType: "application/octet-stream", Data: []byte("third")},
	}})
	if err == nil {
		t.Fatal("second-part failure was ignored")
	}
	want := []string{"text", "send:part001", "send:part002"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls=%v want %v", calls, want)
	}
}

func TestIMessageAgentResponseDeliversTextBeforeThreadedAttachment(t *testing.T) {
	var calls []string
	var textSelectedGUID, attachmentSelectedGUID, attachmentMethod string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/message/attachment":
			if err := r.ParseMultipartForm(commands.MaxAttachmentBytes + 4096); err != nil {
				t.Fatal(err)
			}
			_, header, err := r.FormFile("attachment")
			if err != nil {
				t.Fatal(err)
			}
			attachmentSelectedGUID = r.FormValue("selectedMessageGuid")
			attachmentMethod = r.FormValue("method")
			calls = append(calls, "attachment:"+header.Filename)
			_, _ = w.Write([]byte(`{"data":{"guid":"attachment-guid"}}`))
		case "/api/v1/message/text":
			var req sendTextRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatal(err)
			}
			textSelectedGUID = req.SelectedMessageGUID
			calls = append(calls, "text")
			_, _ = w.Write([]byte(`{"data":{"guid":"text-guid"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	g := &Gateway{BlueBubblesURL: server.URL, BlueBubblesPassword: "pw", Log: config.NewLogger(config.LevelError), messageIndex: make(map[string]messageContext)}
	g.capabilitiesLoaded = true
	g.privateAPIEnabled = true
	g.helperConnected = true
	responder := runtimeResponder{gateway: g, chatGUID: "chat-1", requestID: "request", selectedMessageGUID: "msg-9"}
	err := responder.SendAgentResponse(&agent.Response{Response: "generated", Attachments: []media.OutputAttachment{{Filename: "generated.png", MIMEType: "image/png", Data: []byte("image-data")}}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"text", "attachment:generated.png"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls=%v want=%v", calls, want)
	}
	if textSelectedGUID != "msg-9" {
		t.Fatalf("text lost reply threading, selectedMessageGuid=%q", textSelectedGUID)
	}
	if attachmentSelectedGUID != "msg-9" || attachmentMethod != defaultSendMethod {
		t.Fatalf("attachment lost reply threading, selectedMessageGuid=%q method=%q", attachmentSelectedGUID, attachmentMethod)
	}
}

func TestIMessageCommandAttachmentThreadsReply(t *testing.T) {
	var selectedMessageGUID, method string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(commands.MaxAttachmentBytes + 1024); err != nil {
			t.Fatalf("parse attachment: %v", err)
		}
		selectedMessageGUID = r.FormValue("selectedMessageGuid")
		method = r.FormValue("method")
		_, _ = w.Write([]byte(`{"data":{"guid":"sent-1"}}`))
	}))
	defer server.Close()
	g := &Gateway{BlueBubblesURL: server.URL, BlueBubblesPassword: "pw", Log: config.NewLogger(config.LevelError)}
	g.capabilitiesLoaded = true
	g.privateAPIEnabled = true
	g.helperConnected = true
	guid, err := g.sendCommandAttachment("chat-1", "msg-9", commands.Attachment{Filename: "export.json", MIMEType: "application/json", Data: []byte("private-content")})
	if err != nil {
		t.Fatal(err)
	}
	if guid != "sent-1" {
		t.Fatalf("attachment GUID=%q want %q", guid, "sent-1")
	}
	if selectedMessageGUID != "msg-9" || method != defaultSendMethod {
		t.Fatalf("threaded attachment missing reply fields selected=%q method=%q", selectedMessageGUID, method)
	}
}

func TestIMessageCommandAttachmentThreadFallbackSendsPlain(t *testing.T) {
	calls := 0
	var fallbackSelectedGUID string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if err := r.ParseMultipartForm(commands.MaxAttachmentBytes + 1024); err != nil {
			t.Fatalf("parse attachment: %v", err)
		}
		if r.FormValue("selectedMessageGuid") != "" {
			http.Error(w, "failed", http.StatusBadGateway)
			return
		}
		fallbackSelectedGUID = r.FormValue("selectedMessageGuid")
		_, _ = w.Write([]byte(`{"data":{"guid":"sent-1"}}`))
	}))
	defer server.Close()
	g := &Gateway{BlueBubblesURL: server.URL, BlueBubblesPassword: "pw", Log: config.NewLogger(config.LevelError)}
	g.capabilitiesLoaded = true
	g.privateAPIEnabled = true
	g.helperConnected = true
	guid, err := g.sendCommandAttachment("chat-1", "msg-9", commands.Attachment{Filename: "export.json", MIMEType: "application/json", Data: []byte("private-content")})
	if err != nil {
		t.Fatal(err)
	}
	if guid != "sent-1" {
		t.Fatalf("attachment GUID=%q want %q", guid, "sent-1")
	}
	if calls != 2 || fallbackSelectedGUID != "" {
		t.Fatalf("expected threaded attempt then plain retry, calls=%d fallback_selected=%q", calls, fallbackSelectedGUID)
	}
}

func TestIMessageWebhookRequiresBlueBubblesCredential(t *testing.T) {
	g := &Gateway{BlueBubblesPassword: "pw", Log: config.NewLogger(config.LevelError)}
	req := httptest.NewRequest(http.MethodPost, "/bluebubbles/webhook", strings.NewReader(`{"type":"typing-indicator"}`))
	rec := httptest.NewRecorder()

	g.handleWebhook(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected unauthorized, got %d", rec.Code)
	}
}

func TestIMessageWebhookAcceptsPasswordCredential(t *testing.T) {
	g := &Gateway{BlueBubblesPassword: "pw", Log: config.NewLogger(config.LevelError)}
	req := httptest.NewRequest(http.MethodPost, "/bluebubbles/webhook?password=pw", strings.NewReader(`{"type":"typing-indicator"}`))
	rec := httptest.NewRecorder()

	g.handleWebhook(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected no content, got %d", rec.Code)
	}
}

func TestIMessageWebhookAcceptsCredentialSources(t *testing.T) {
	tests := []struct {
		name   string
		path   string
		header string
	}{
		{name: "password query", path: "/bluebubbles/webhook?password=pw"},
		{name: "guid query", path: "/bluebubbles/webhook?guid=pw"},
		{name: "x-password header", path: "/bluebubbles/webhook", header: "x-password"},
		{name: "x-guid header", path: "/bluebubbles/webhook", header: "x-guid"},
		{name: "x-bluebubbles-guid header", path: "/bluebubbles/webhook", header: "x-bluebubbles-guid"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := &Gateway{BlueBubblesPassword: "pw", Log: config.NewLogger(config.LevelError)}
			req := httptest.NewRequest(http.MethodPost, tt.path, strings.NewReader(`{"type":"typing-indicator"}`))
			if tt.header != "" {
				req.Header.Set(tt.header, "pw")
			}
			rec := httptest.NewRecorder()

			g.handleWebhook(rec, req)

			if rec.Code != http.StatusNoContent {
				t.Fatalf("expected no content, got %d", rec.Code)
			}
		})
	}
}

func TestIMessageWebhookRejectsWrongCredential(t *testing.T) {
	g := &Gateway{BlueBubblesPassword: "pw", Log: config.NewLogger(config.LevelError)}
	req := httptest.NewRequest(http.MethodPost, "/bluebubbles/webhook?password=wrong", strings.NewReader(`{"type":"typing-indicator"}`))
	rec := httptest.NewRecorder()

	g.handleWebhook(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected unauthorized, got %d", rec.Code)
	}
}

func TestIMessageWebhookMalformedJSONReturnsBadRequest(t *testing.T) {
	g := &Gateway{BlueBubblesPassword: "pw", Log: config.NewLogger(config.LevelError)}
	req := httptest.NewRequest(http.MethodPost, "/bluebubbles/webhook?password=pw", strings.NewReader(`{"type":`))
	rec := httptest.NewRecorder()

	g.handleWebhook(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected bad request, got %d", rec.Code)
	}
}

func TestIMessageWebhookWrongMethodReturnsMethodNotAllowed(t *testing.T) {
	g := &Gateway{BlueBubblesPassword: "pw", Log: config.NewLogger(config.LevelError)}
	req := httptest.NewRequest(http.MethodGet, "/bluebubbles/webhook?password=pw", nil)
	rec := httptest.NewRecorder()

	g.handleWebhook(rec, req)

	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected method not allowed, got %d", rec.Code)
	}
}

func TestIMessageWebhookDirectMessageRoutesAndReplies(t *testing.T) {
	bb := newFakeBlueBubbles(t)
	g, b, chat := newIMessageTestGateway(t, bb.server.URL)
	defer b.Shutdown()
	defer bb.server.Close()

	rec := postIMessageWebhook(t, g, `{"type":"new-message","data":{"guid":"msg-1","text":"hello from webhook","isFromMe":false,"handle":{"address":"+15551234567"},"chats":[{"guid":"chat-direct","style":45}]}}`)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected accepted, got %d", rec.Code)
	}
	primary := waitForPrimaryIMessageRequests(t, chat, 1)
	messages := primary[0].Messages
	if len(messages) != 2 || messages[0].Role != "system" || !strings.Contains(messages[0].Content, "You are Oswald.") || !strings.Contains(messages[0].Content, "**Platform notes:**") || messages[1].Role != "user" || messages[1].Content != "hello from webhook" {
		t.Fatalf("unexpected prompt: %+v", messages)
	}
	if !bb.waitForSentCount(1) {
		t.Fatalf("expected reply send, got %+v", bb.sentMessages())
	}
	if bb.sentMessage() != "imessage response" {
		t.Fatalf("unexpected sent message %q", bb.sentMessage())
	}
}

func TestIMessageWebhookGroupMentionRoutesCleanedText(t *testing.T) {
	bb := newFakeBlueBubbles(t)
	g, b, chat := newIMessageTestGateway(t, bb.server.URL)
	defer b.Shutdown()
	defer bb.server.Close()

	rec := postIMessageWebhook(t, g, `{"type":"new-message","data":{"guid":"msg-1","text":"@Oswald hello","isFromMe":false,"handle":{"address":"+15551234567"},"chats":[{"guid":"chat;+;group","style":43}]}}`)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected accepted, got %d", rec.Code)
	}
	primary := waitForPrimaryIMessageRequests(t, chat, 1)
	messages := primary[0].Messages
	if len(messages) != 2 || messages[0].Role != "system" || !strings.Contains(messages[0].Content, "You are Oswald.") || !strings.Contains(messages[0].Content, "**Platform notes:**") || messages[1].Role != "user" || messages[1].Content != "hello" {
		t.Fatalf("unexpected prompt: %+v", messages)
	}
}

func TestIMessageWebhookGroupWithoutMentionSkips(t *testing.T) {
	bb := newFakeBlueBubbles(t)
	g, b, chat := newIMessageTestGateway(t, bb.server.URL)
	defer b.Shutdown()
	defer bb.server.Close()

	rec := postIMessageWebhook(t, g, `{"type":"new-message","data":{"guid":"msg-1","text":"casual group chatter","isFromMe":false,"handle":{"address":"+15551234567"},"chats":[{"guid":"chat;+;group","style":43}]}}`)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected accepted, got %d", rec.Code)
	}
	if waitForPrimaryIMessageRequestCount(chat, 1, 100*time.Millisecond) {
		t.Fatalf("expected no LLM request, got %d", len(chat.primaryRequests()))
	}
	if bb.waitForSentCount(1) {
		t.Fatalf("expected no reply send, got %+v", bb.sentMessages())
	}
}

func TestIMessageWebhookIgnoresSelfAuthoredMessage(t *testing.T) {
	bb := newFakeBlueBubbles(t)
	g, b, chat := newIMessageTestGateway(t, bb.server.URL)
	defer b.Shutdown()
	defer bb.server.Close()

	rec := postIMessageWebhook(t, g, `{"type":"new-message","data":{"guid":"msg-1","text":"from oswald","isFromMe":true,"handle":{"address":"+15551234567"},"chats":[{"guid":"chat-direct","style":45}]}}`)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected no content, got %d", rec.Code)
	}
	if waitForPrimaryIMessageRequestCount(chat, 1, 100*time.Millisecond) {
		t.Fatalf("expected no LLM request, got %d", len(chat.primaryRequests()))
	}
}

func TestIMessageWebhookIgnoresUpdatedMessage(t *testing.T) {
	bb := newFakeBlueBubbles(t)
	g, b, chat := newIMessageTestGateway(t, bb.server.URL)
	defer b.Shutdown()
	defer bb.server.Close()

	rec := postIMessageWebhook(t, g, `{"type":"updated-message","data":{"guid":"msg-1","text":"edited","isFromMe":false,"handle":{"address":"+15551234567"},"chats":[{"guid":"chat-direct","style":45}]}}`)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected no content, got %d", rec.Code)
	}
	if waitForPrimaryIMessageRequestCount(chat, 1, 100*time.Millisecond) {
		t.Fatalf("expected no LLM request, got %d", len(chat.primaryRequests()))
	}
}

func TestIMessageIgnoresUnmentionedGroupMessage(t *testing.T) {
	bb := newFakeBlueBubbles(t)
	g, b, chat := newIMessageTestGateway(t, bb.server.URL)
	defer b.Shutdown()
	defer bb.server.Close()

	g.processIncomingMessage(webhookMessage{
		GUID:   "msg-1",
		Text:   "hello group",
		Handle: messageHandle{Address: "+15551234567"},
		Chats:  []messageChat{{GUID: "chat;+;group", Style: chatStyleGroup}},
	})

	if len(primaryIMessageRequests(chat.requests)) != 0 {
		t.Fatalf("expected no LLM request, got %d", len(primaryIMessageRequests(chat.requests)))
	}
	if len(bb.sentMessages()) != 0 {
		t.Fatalf("expected no sent messages, got %+v", bb.sentMessages())
	}
}

func TestIMessageReplyToBotIncludesReplyContext(t *testing.T) {
	bb := newFakeBlueBubbles(t)
	g, b, chat := newIMessageTestGateway(t, bb.server.URL)
	defer b.Shutdown()
	defer bb.server.Close()
	g.rememberBotMessage("bot-msg", "imessage:chat;+;group:+15551234567", "chat;+;group", "+15551234567", "prior bot answer")

	g.processIncomingMessage(webhookMessage{
		GUID:        "msg-2",
		Text:        "follow up",
		ReplyToGUID: "bot-msg",
		Handle:      messageHandle{Address: "+15551234567"},
		Chats:       []messageChat{{GUID: "chat;+;group", Style: chatStyleGroup}},
	})

	primary := primaryIMessageRequests(chat.requests)
	if len(primary) != 1 {
		t.Fatalf("expected one LLM request, got %d", len(primary))
	}
	prompt := primary[0].Messages[len(primary[0].Messages)-1].Content
	if !strings.Contains(prompt, "[Replying to Oswald: \"prior bot answer\"]") || !strings.Contains(prompt, "follow up") {
		t.Fatalf("unexpected prompt %q", prompt)
	}
}

func TestIMessageReplyToSelfInvokingParentAdmitsGroupFollowUp(t *testing.T) {
	bb := newFakeBlueBubbles(t)
	g, b, chat := newIMessageTestGateway(t, bb.server.URL)
	defer b.Shutdown()
	defer bb.server.Close()
	g.rememberInboundMessage(webhookMessage{
		GUID:   "parent-1",
		Text:   "@Oswald what tine is it",
		Handle: messageHandle{Address: "+15551234567"},
		Chats:  []messageChat{{GUID: "chat;+;group", Style: chatStyleGroup}},
	}, "imessage:chat;+;group:+15551234567", "+15551234567", "Alice")

	g.processIncomingMessage(webhookMessage{
		GUID:        "msg-2",
		Text:        "time*",
		ReplyToGUID: "parent-1",
		Handle:      messageHandle{Address: "+15551234567"},
		Chats:       []messageChat{{GUID: "chat;+;group", Style: chatStyleGroup}},
	})

	primary := primaryIMessageRequests(chat.requests)
	if len(primary) != 1 {
		t.Fatalf("expected one LLM request, got %d", len(primary))
	}
	prompt := primary[0].Messages[len(primary[0].Messages)-1].Content
	if !strings.Contains(prompt, "time*") {
		t.Fatalf("unexpected prompt %q", prompt)
	}
}

func TestIMessageReplyToSelfPlainParentStaysIgnored(t *testing.T) {
	bb := newFakeBlueBubbles(t)
	g, b, chat := newIMessageTestGateway(t, bb.server.URL)
	defer b.Shutdown()
	defer bb.server.Close()
	g.rememberInboundMessage(webhookMessage{
		GUID:   "parent-1",
		Text:   "see you at 7",
		Handle: messageHandle{Address: "+15551234567"},
		Chats:  []messageChat{{GUID: "chat;+;group", Style: chatStyleGroup}},
	}, "imessage:chat;+;group:+15551234567", "+15551234567", "Alice")

	g.processIncomingMessage(webhookMessage{
		GUID:        "msg-2",
		Text:        "actually 8",
		ReplyToGUID: "parent-1",
		Handle:      messageHandle{Address: "+15551234567"},
		Chats:       []messageChat{{GUID: "chat;+;group", Style: chatStyleGroup}},
	})

	if len(primaryIMessageRequests(chat.requests)) != 0 {
		t.Fatalf("expected no LLM request, got %d", len(primaryIMessageRequests(chat.requests)))
	}
}

func TestIMessageAcceptedMessageStartsTypingAndMarksRead(t *testing.T) {
	bb := newFakeBlueBubbles(t)
	g, b, _ := newIMessageTestGateway(t, bb.server.URL)
	defer b.Shutdown()
	defer bb.server.Close()

	g.processIncomingMessage(webhookMessage{
		GUID:   "msg-1",
		Text:   "@Oswald hello",
		Handle: messageHandle{Address: "+15551234567"},
		Chats:  []messageChat{{GUID: "chat;+;group", Style: chatStyleGroup}},
	})

	if !bb.waitForPath("/api/v1/chat/chat%3B+%3Bgroup/typing") {
		t.Fatalf("expected escaped typing request, got paths %+v", bb.paths())
	}
	if !bb.waitForPath("/api/v1/chat/chat%3B+%3Bgroup/read") {
		t.Fatalf("expected escaped read receipt request, got paths %+v", bb.paths())
	}
	if sent := bb.sentMessages(); len(sent) != 1 || sent[0].Method != defaultSendMethod || sent[0].SelectedMessageGUID != "msg-1" {
		t.Fatalf("expected private reply send, got %+v", sent)
	}
}

func TestIMessageStopsTypingAfterAgentResponse(t *testing.T) {
	bb := newFakeBlueBubbles(t)
	g, b, _ := newIMessageTestGateway(t, bb.server.URL)
	g.typingBackupAfter = 100 * time.Millisecond
	defer b.Shutdown()
	defer bb.server.Close()

	g.processIncomingMessage(webhookMessage{
		GUID:   "msg-stop-1",
		Text:   "hello imessage",
		Handle: messageHandle{Address: "+15551234567"},
		Chats:  []messageChat{{GUID: "chat-direct", Style: chatStyleDirect}},
	})

	const typingPath = "/api/v1/chat/chat-direct/typing"
	if !bb.waitForMethodPath(http.MethodPost, typingPath) {
		t.Fatalf("expected typing start, got %+v", bb.orderedMethodPaths())
	}
	if !bb.waitForSentCount(1) {
		t.Fatal("expected agent response to be sent")
	}
	if !bb.waitForMethodPath(http.MethodDelete, typingPath) {
		t.Fatalf("expected typing stop after send, got %+v", bb.orderedMethodPaths())
	}
	postIdx, deleteIdx := -1, -1
	for i, req := range bb.orderedMethodPaths() {
		if req.path != typingPath {
			continue
		}
		if req.method == http.MethodPost && postIdx < 0 {
			postIdx = i
		}
		if req.method == http.MethodDelete && deleteIdx < 0 {
			deleteIdx = i
		}
	}
	if postIdx < 0 || deleteIdx < 0 || deleteIdx < postIdx {
		t.Fatalf("expected typing stop after start, got post=%d delete=%d in %+v", postIdx, deleteIdx, bb.orderedMethodPaths())
	}
}

func TestIMessageStopsTypingAfterCommandResponse(t *testing.T) {
	bb := newFakeBlueBubbles(t)
	g, b, _ := newIMessageTestGateway(t, bb.server.URL)
	g.typingBackupAfter = 100 * time.Millisecond
	defer b.Shutdown()
	defer bb.server.Close()

	g.processIncomingMessage(webhookMessage{
		GUID:   "msg-stop-cmd",
		Text:   "/help",
		Handle: messageHandle{Address: "+15551234567"},
		Chats:  []messageChat{{GUID: "chat-direct", Style: chatStyleDirect}},
	})

	const typingPath = "/api/v1/chat/chat-direct/typing"
	if !bb.waitForSentCount(1) {
		t.Fatal("expected command response to be sent")
	}
	if !bb.waitForMethodPath(http.MethodPost, typingPath) {
		t.Fatalf("expected typing start, got %+v", bb.orderedMethodPaths())
	}
	if !bb.waitForMethodPath(http.MethodDelete, typingPath) {
		t.Fatalf("expected typing stop after command send, got %+v", bb.orderedMethodPaths())
	}
	postIdx, deleteIdx := -1, -1
	for i, req := range bb.orderedMethodPaths() {
		if req.path != typingPath {
			continue
		}
		if req.method == http.MethodPost && postIdx < 0 {
			postIdx = i
		}
		if req.method == http.MethodDelete && deleteIdx < 0 {
			deleteIdx = i
		}
	}
	if postIdx < 0 || deleteIdx < 0 || deleteIdx < postIdx {
		t.Fatalf("expected typing stop after start on fast command path, got post=%d delete=%d in %+v", postIdx, deleteIdx, bb.orderedMethodPaths())
	}
}

func TestIMessageResponderStopsTypingOnAllTerminalSends(t *testing.T) {
	// Sends assume the server auto-clears and share one precautionary backup
	// stop; the cancel sends one deliberate stop immediately. Total: 2.
	bb := newFakeBlueBubbles(t)
	defer bb.server.Close()
	gate := newTypingGate()
	gate.finish()
	allowed := make(chan struct{})
	close(allowed)
	g := &Gateway{BlueBubblesURL: bb.server.URL, BlueBubblesPassword: "pw", Log: config.NewLogger(config.LevelError), messageIndex: make(map[string]messageContext), typingBackupAfter: 100 * time.Millisecond}
	r := &runtimeResponder{gateway: g, requestID: "stop-test", chatGUID: "chat-direct", sessionKey: "session", senderID: "sender", typingGate: gate, typingAllowed: allowed}

	attachment := []commands.Attachment{{Filename: "note.txt", MIMEType: "text/plain", Data: []byte("data")}}
	sends := []func() error{
		func() error { return r.SendFallback("fallback") },
		func() error { return r.SendCommandResponse(commands.Result{Text: "command"}) },
		func() error { return r.SendCommandResponse(commands.Result{Attachments: attachment}) },
		func() error { return r.SendAgentError("error") },
		func() error { return r.SendAgentResponse(nil) },
		func() error { return r.SendAgentResponse(&agent.Response{Response: "  "}) },
		func() error {
			return r.SendAgentResponse(&agent.Response{Response: "agent", Attachments: []media.OutputAttachment{{Filename: "out.txt", MIMEType: "text/plain", Data: []byte("data")}}})
		},
		func() error { return r.CancelAgentResponse() },
	}
	for i, send := range sends {
		if err := send(); err != nil {
			t.Fatalf("send %d failed: %v", i, err)
		}
	}
	if err := r.SendCommandResponse(commands.Result{Attachments: []commands.Attachment{{}}}); err == nil {
		t.Fatal("expected invalid attachments to fail")
	}

	want := 2 // one deliberate cancel stop plus one shared backup stop
	deadline := time.Now().Add(2 * time.Second)
	for {
		count := 0
		for _, req := range bb.orderedMethodPaths() {
			if req.method == http.MethodDelete && req.path == "/api/v1/chat/chat-direct/typing" {
				count++
			}
		}
		if count >= want {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected %d typing stops, got %d in %+v", want, count, bb.orderedMethodPaths())
		}
		time.Sleep(5 * time.Millisecond)
	}
	// The shared backup must fire exactly once: no per-send duplicates.
	time.Sleep(300 * time.Millisecond)
	count := 0
	for _, req := range bb.orderedMethodPaths() {
		if req.method == http.MethodDelete && req.path == "/api/v1/chat/chat-direct/typing" {
			count++
		}
	}
	if count != want {
		t.Fatalf("expected exactly %d typing stops, got %d in %+v", want, count, bb.orderedMethodPaths())
	}
}

func TestIMessageBannedIdentitySendsNothing(t *testing.T) {
	bb := newFakeBlueBubbles(t)
	defer bb.server.Close()
	g, b, model := newIMessageTestGateway(t, bb.server.URL)
	defer b.Shutdown()

	for _, text := range []string{"hello", "/help"} {
		g.processIncomingMessage(webhookMessage{
			GUID: "msg-1", Text: text,
			Handle: messageHandle{Address: "+15557654321"},
			Chats:  []messageChat{{GUID: "direct", Style: chatStyleDirect}},
		})
	}
	if len(bb.sentMessages()) != 0 || len(model.primaryRequests()) != 0 {
		t.Fatalf("banned user received reply or model work: sent=%v requests=%d", bb.sentMessages(), len(model.primaryRequests()))
	}
	for _, path := range bb.paths() {
		if strings.HasSuffix(path, "/read") || strings.HasSuffix(path, "/typing") {
			t.Fatalf("banned user received indicator: %q", path)
		}
	}
}

func TestIMessageGroupPublicTextPreservesMidSentenceOswald(t *testing.T) {
	bb := newFakeBlueBubbles(t)
	defer bb.server.Close()
	g, b, chat := newIMessageTestGateway(t, bb.server.URL)
	defer b.Shutdown()
	const raw = "  @Oswald Please ask Oswald about the meeting  "
	g.processIncomingMessage(webhookMessage{
		GUID: "msg-public", Text: raw,
		Handle: messageHandle{Address: "+15551234567"},
		Chats:  []messageChat{{GUID: "chat;+;group", Style: chatStyleGroup}},
	})
	if !bb.waitForPath("/api/v1/chat/chat%3B+%3Bgroup/typing") {
		t.Fatal("processing indicator did not finish")
	}
	chat.mu.Lock()
	defer chat.mu.Unlock()
	primary := primaryIMessageRequests(chat.requests)
	if len(primary) != 1 {
		t.Fatalf("model requests=%d", len(primary))
	}
	prompt := primary[0].Messages[len(primary[0].Messages)-1].Content
	if prompt != "Please ask Oswald about the meeting" {
		t.Fatalf("unexpected cleaned prompt: %q", prompt)
	}
	if chat.metadata.GroupGateway != "imessage" || chat.metadata.GroupChatID != "chat;+;group" || chat.metadata.PublicUserText != raw {
		t.Fatalf("raw public metadata lost: %+v", chat.metadata)
	}
}

func TestIMessageWebhookIgnoresTapback(t *testing.T) {
	bb := newFakeBlueBubbles(t)
	g, b, chat := newIMessageTestGateway(t, bb.server.URL)
	defer b.Shutdown()
	defer bb.server.Close()

	body := `{"type":"new-message","data":{"guid":"tapback-1","text":"Liked an image","associatedMessageType":2001,"handle":{"address":"+15551234567"},"chats":[{"guid":"chat-direct","style":45}]}}`
	req := httptest.NewRequest(http.MethodPost, "/bluebubbles/webhook?password=pw", strings.NewReader(body))
	rec := httptest.NewRecorder()

	g.handleWebhook(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected no content, got %d", rec.Code)
	}
	if len(primaryIMessageRequests(chat.requests)) != 0 {
		t.Fatalf("expected no LLM request, got %d", len(primaryIMessageRequests(chat.requests)))
	}
}

func TestIMessageWebhookIgnoresAllTapbackCodes(t *testing.T) {
	codes := []int{2000, 2001, 2002, 2003, 2004, 2005, 3000, 3001, 3002, 3003, 3004, 3005}
	for _, code := range codes {
		for _, asString := range []bool{false, true} {
			name := fmt.Sprintf("%d", code)
			if asString {
				name += " string"
			}
			t.Run(name, func(t *testing.T) {
				bb := newFakeBlueBubbles(t)
				g, b, chat := newIMessageTestGateway(t, bb.server.URL)
				defer b.Shutdown()
				defer bb.server.Close()

				associatedType := fmt.Sprintf("%d", code)
				if asString {
					associatedType = fmt.Sprintf("%q", associatedType)
				}
				body := fmt.Sprintf(`{"type":"new-message","data":{"guid":"tapback-1","text":"Liked an image","associatedMessageType":%s,"handle":{"address":"+15551234567"},"chats":[{"guid":"chat-direct","style":45}]}}`, associatedType)
				rec := postIMessageWebhook(t, g, body)

				if rec.Code != http.StatusNoContent {
					t.Fatalf("expected no content, got %d", rec.Code)
				}
				if waitForPrimaryIMessageRequestCount(chat, 1, 50*time.Millisecond) {
					t.Fatalf("expected no LLM request, got %d", len(chat.primaryRequests()))
				}
			})
		}
	}
}

func TestIMessageWebhookMissingRequiredFieldsSkips(t *testing.T) {
	tests := []struct {
		name string
		body string
		code int
	}{
		{
			name: "missing chat guid",
			body: `{"type":"new-message","data":{"guid":"msg-1","text":"hello","isFromMe":false,"handle":{"address":"+15551234567"}}}`,
			code: http.StatusAccepted,
		},
		{
			name: "missing sender",
			body: `{"type":"new-message","data":{"guid":"msg-1","text":"hello","isFromMe":false,"chats":[{"guid":"chat-direct","style":45}]}}`,
			code: http.StatusAccepted,
		},
		{
			name: "empty text and no attachments",
			body: `{"type":"new-message","data":{"guid":"msg-1","text":"","isFromMe":false,"handle":{"address":"+15551234567"},"chats":[{"guid":"chat-direct","style":45}]}}`,
			code: http.StatusNoContent,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bb := newFakeBlueBubbles(t)
			g, b, chat := newIMessageTestGateway(t, bb.server.URL)
			defer b.Shutdown()
			defer bb.server.Close()

			rec := postIMessageWebhook(t, g, tt.body)

			if rec.Code != tt.code {
				t.Fatalf("expected status %d, got %d", tt.code, rec.Code)
			}
			if waitForPrimaryIMessageRequestCount(chat, 1, 100*time.Millisecond) {
				t.Fatalf("expected no LLM request, got %d", len(chat.primaryRequests()))
			}
		})
	}
}

func TestIMessageReadReceiptNotSentForIgnoredGroupMessage(t *testing.T) {
	bb := newFakeBlueBubbles(t)
	g, b, _ := newIMessageTestGateway(t, bb.server.URL)
	defer b.Shutdown()
	defer bb.server.Close()

	g.processIncomingMessage(webhookMessage{
		GUID:   "msg-1",
		Text:   "hello group",
		Handle: messageHandle{Address: "+15551234567"},
		Chats:  []messageChat{{GUID: "chat;+;group", Style: chatStyleGroup}},
	})

	if bb.waitForPath("/api/v1/chat/chat%3B+%3Bgroup/read") {
		t.Fatalf("expected no read receipt for ignored message, got paths %+v", bb.paths())
	}
}

func TestIMessageTypingAndReadRequirePrivateAPIHelper(t *testing.T) {
	bb := newFakeBlueBubbles(t)
	bb.setCapabilities(false, true)
	g, b, _ := newIMessageTestGateway(t, bb.server.URL)
	defer b.Shutdown()
	defer bb.server.Close()

	g.processIncomingMessage(webhookMessage{
		GUID:   "msg-1",
		Text:   "hello imessage",
		Handle: messageHandle{Address: "+15551234567"},
		Chats:  []messageChat{{GUID: "chat-direct", Style: chatStyleDirect}},
	})

	if bb.waitForPath("/api/v1/chat/chat-direct/typing") {
		t.Fatalf("expected no typing request without private api, got paths %+v", bb.paths())
	}
	if bb.waitForPath("/api/v1/chat/chat-direct/read") {
		t.Fatalf("expected no read receipt without private api, got paths %+v", bb.paths())
	}
}

func TestIMessageCapabilityRetryStopsWhenHelperReady(t *testing.T) {
	bb := newFakeBlueBubbles(t)
	bb.setCapabilities(true, false)
	bb.setHelperReadyAfter(3)
	g, b, _ := newIMessageTestGateway(t, bb.server.URL)
	defer b.Shutdown()
	defer bb.server.Close()

	if !g.refreshBlueBubblesCapabilitiesWithRetry(5, 0) {
		t.Fatal("expected capabilities to become available")
	}
	if attempts := bb.serverInfoRequests(); attempts != 3 {
		t.Fatalf("expected 3 server info attempts, got %d", attempts)
	}
}

func TestIMessageCapabilityRetryStopsAfterLimit(t *testing.T) {
	bb := newFakeBlueBubbles(t)
	bb.setCapabilities(true, false)
	g, b, _ := newIMessageTestGateway(t, bb.server.URL)
	defer b.Shutdown()
	defer bb.server.Close()

	if g.refreshBlueBubblesCapabilitiesWithRetry(5, 0) {
		t.Fatal("expected capabilities to remain unavailable")
	}
	if attempts := bb.serverInfoRequests(); attempts != 5 {
		t.Fatalf("expected 5 server info attempts, got %d", attempts)
	}
}

func TestIMessageEndpointBuilders(t *testing.T) {
	endpoint, err := buildBlueBubblesMessageEndpoint("http://bb/base/", "a/b", "pw")
	if err != nil {
		t.Fatalf("message endpoint: %v", err)
	}
	if !strings.Contains(endpoint, "/base/api/v1/message/a%2Fb") || strings.Contains(endpoint, "a%252Fb") || !strings.Contains(endpoint, "password=pw") || !strings.Contains(endpoint, "with=") {
		t.Fatalf("unexpected message endpoint %q", endpoint)
	}
	attachment, err := buildBlueBubblesAttachmentEndpoint("http://bb", "att/1", "pw")
	if err != nil {
		t.Fatalf("attachment endpoint: %v", err)
	}
	if !strings.Contains(attachment, "/api/v1/attachment/att%2F1/download") || strings.Contains(attachment, "att%252F1") || !strings.Contains(attachment, "password=pw") || !strings.Contains(attachment, "original=true") {
		t.Fatalf("unexpected attachment endpoint %q", attachment)
	}
	chatAction, err := buildBlueBubblesChatActionEndpoint("http://bb/base/", "chat;+;group", "typing", "pw")
	if err != nil {
		t.Fatalf("chat action endpoint: %v", err)
	}
	if !strings.Contains(chatAction, "/base/api/v1/chat/chat%3B+%3Bgroup/typing") || !strings.Contains(chatAction, "password=pw") {
		t.Fatalf("unexpected chat action endpoint %q", chatAction)
	}
}

func TestIMessageEndpointBuildersEncodeSpecialPasswordAndGUIDs(t *testing.T) {
	message, err := buildBlueBubblesMessageEndpoint("http://bb/base/", "a/b c", "TestPass234!")
	if err != nil {
		t.Fatalf("message endpoint: %v", err)
	}
	parsedMessage, err := url.Parse(message)
	if err != nil {
		t.Fatalf("parse message endpoint: %v", err)
	}
	if got := parsedMessage.Query().Get("password"); got != "TestPass234!" {
		t.Fatalf("unexpected message password %q", got)
	}
	if !strings.Contains(parsedMessage.EscapedPath(), "/base/api/v1/message/a%2Fb%20c") || strings.Contains(parsedMessage.EscapedPath(), "%252F") {
		t.Fatalf("unexpected message path %q", parsedMessage.EscapedPath())
	}

	attachment, err := buildBlueBubblesAttachmentEndpoint("http://bb", "att/1 c", "abc&def")
	if err != nil {
		t.Fatalf("attachment endpoint: %v", err)
	}
	parsedAttachment, err := url.Parse(attachment)
	if err != nil {
		t.Fatalf("parse attachment endpoint: %v", err)
	}
	if got := parsedAttachment.Query().Get("password"); got != "abc&def" {
		t.Fatalf("unexpected attachment password %q", got)
	}
	if !strings.Contains(parsedAttachment.EscapedPath(), "/api/v1/attachment/att%2F1%20c/download") || strings.Contains(parsedAttachment.EscapedPath(), "%252F") {
		t.Fatalf("unexpected attachment path %q", parsedAttachment.EscapedPath())
	}

	chatAction, err := buildBlueBubblesChatActionEndpoint("http://bb", "chat;+;group", "typing", "abc&def")
	if err != nil {
		t.Fatalf("chat action endpoint: %v", err)
	}
	parsedChatAction, err := url.Parse(chatAction)
	if err != nil {
		t.Fatalf("parse chat action endpoint: %v", err)
	}
	if got := parsedChatAction.Query().Get("password"); got != "abc&def" {
		t.Fatalf("unexpected chat action password %q", got)
	}
	if !strings.Contains(parsedChatAction.EscapedPath(), "/api/v1/chat/chat%3B+%3Bgroup/typing") || strings.Contains(parsedChatAction.EscapedPath(), "%253B") {
		t.Fatalf("unexpected chat action path %q", parsedChatAction.EscapedPath())
	}
}

func TestChooseContactDisplayNameFallbackOrder(t *testing.T) {
	tests := []struct {
		name     string
		contacts []contactRecord
		expect   string
	}{
		{
			name:     "display name",
			contacts: []contactRecord{{DisplayName: "Alice Display", FirstName: "Alice", LastName: "Person", Nickname: "Al"}},
			expect:   "Alice Display",
		},
		{
			name:     "first last",
			contacts: []contactRecord{{FirstName: "Alice", LastName: "Person", Nickname: "Al"}},
			expect:   "Alice Person",
		},
		{
			name:     "nickname",
			contacts: []contactRecord{{Nickname: "Al"}},
			expect:   "Al",
		},
		{
			name:     "empty",
			contacts: []contactRecord{{}},
			expect:   "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := chooseContactDisplayName(tt.contacts); got != tt.expect {
				t.Fatalf("expected %q, got %q", tt.expect, got)
			}
		})
	}
}

type imFakeChatter struct {
	mu        sync.Mutex
	metadata  requestctx.Metadata
	requests  []llm.ChatRequest
	principal identity.Principal
}

func (f *imFakeChatter) Chat(ctx context.Context, req llm.ChatRequest, cb func(llm.ChatMessage)) (*llm.ChatResponse, error) {
	f.mu.Lock()
	f.requests = append(f.requests, req)
	f.principal, _ = requestctx.PrincipalFromContext(ctx)
	f.metadata = requestctx.MetadataFromContext(ctx)
	f.mu.Unlock()
	if req.Format == "json_object" {
		return &llm.ChatResponse{Model: "test-model", Message: llm.ChatMessage{Role: "assistant", Content: `{"session_updates":{"summary":"","open_threads":[],"decisions":[],"user_goals":[]},"memory_candidates":[]}`}}, nil
	}
	return &llm.ChatResponse{Model: "test-model", Message: llm.ChatMessage{Role: "assistant", Content: "imessage response"}}, nil
}

func (f *imFakeChatter) lastPrincipal() identity.Principal {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.principal
}

func primaryIMessageRequests(requests []llm.ChatRequest) []llm.ChatRequest {
	out := make([]llm.ChatRequest, 0, len(requests))
	for _, req := range requests {
		if req.Format != "json_object" {
			out = append(out, req)
		}
	}
	return out
}

func (f *imFakeChatter) primaryRequests() []llm.ChatRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return primaryIMessageRequests(append([]llm.ChatRequest(nil), f.requests...))
}

func postIMessageWebhook(t *testing.T, g *Gateway, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/bluebubbles/webhook?password=pw", strings.NewReader(body))
	rec := httptest.NewRecorder()
	g.handleWebhook(rec, req)
	return rec
}

func waitForPrimaryIMessageRequests(t *testing.T, chat *imFakeChatter, count int) []llm.ChatRequest {
	t.Helper()
	if !waitForPrimaryIMessageRequestCount(chat, count, time.Second) {
		t.Fatalf("expected %d primary LLM requests, got %d", count, len(chat.primaryRequests()))
	}
	return chat.primaryRequests()
}

func waitForPrimaryIMessageRequestCount(chat *imFakeChatter, count int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if len(chat.primaryRequests()) >= count {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return len(chat.primaryRequests()) >= count
}

type fakeBlueBubbles struct {
	server           *httptest.Server
	mu               sync.Mutex
	sent             []sendTextRequest
	seenPaths        []string
	seenRequests     []fakeRequest
	privateAPI       bool
	helperConnected  bool
	serverInfoCount  int
	helperReadyAfter int
	messageLookup    http.HandlerFunc
}

type fakeRequest struct {
	method string
	path   string
}

func newFakeBlueBubbles(t *testing.T) *fakeBlueBubbles {
	t.Helper()
	bb := &fakeBlueBubbles{}
	bb.privateAPI = true
	bb.helperConnected = true
	bb.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		bb.mu.Lock()
		bb.seenPaths = append(bb.seenPaths, r.URL.EscapedPath())
		bb.seenRequests = append(bb.seenRequests, fakeRequest{method: r.Method, path: r.URL.EscapedPath()})
		privateAPI := bb.privateAPI
		helperConnected := bb.helperConnected
		messageLookup := bb.messageLookup
		if r.URL.Path == "/api/v1/server/info" {
			bb.serverInfoCount++
			if bb.helperReadyAfter > 0 && bb.serverInfoCount >= bb.helperReadyAfter {
				bb.helperConnected = true
				helperConnected = true
			}
		}
		bb.mu.Unlock()
		if messageLookup != nil && (r.URL.Path == "/api/v1/message/query" || (strings.HasPrefix(r.URL.Path, "/api/v1/message/") && r.Method == http.MethodGet)) {
			messageLookup(w, r)
			return
		}
		switch {
		case r.URL.Path == "/api/v1/server/info":
			_ = json.NewEncoder(w).Encode(serverInfoResponse{Data: struct {
				PrivateAPI      bool `json:"private_api"`
				HelperConnected bool `json:"helper_connected"`
			}{PrivateAPI: privateAPI, HelperConnected: helperConnected}})
		case r.URL.Path == "/api/v1/contact/query":
			_, _ = w.Write([]byte(`{"data":[{"displayName":"Alice"}]}`))
		case strings.Contains(r.URL.Path, "/typing"):
			_, _ = w.Write([]byte(`{"data":{"guid":"typing"}}`))
		case r.URL.Path == "/api/v1/message/text":
			var req sendTextRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatalf("decode send request: %v", err)
			}
			bb.mu.Lock()
			bb.sent = append(bb.sent, req)
			bb.mu.Unlock()
			_, _ = w.Write([]byte(`{"data":{"guid":"sent-1"}}`))
		case r.URL.Path == "/api/v1/message/query":
			_, _ = w.Write([]byte(`{"data":[]}`))
		default:
			_, _ = w.Write([]byte(`{"data":{"guid":"ok"}}`))
		}
	}))
	return bb
}

func (bb *fakeBlueBubbles) setCapabilities(privateAPI, helperConnected bool) {
	bb.mu.Lock()
	defer bb.mu.Unlock()
	bb.privateAPI = privateAPI
	bb.helperConnected = helperConnected
}

func (bb *fakeBlueBubbles) setHelperReadyAfter(attempt int) {
	bb.mu.Lock()
	defer bb.mu.Unlock()
	bb.helperReadyAfter = attempt
}

func (bb *fakeBlueBubbles) serverInfoRequests() int {
	bb.mu.Lock()
	defer bb.mu.Unlock()
	return bb.serverInfoCount
}

func (bb *fakeBlueBubbles) paths() []string {
	bb.mu.Lock()
	defer bb.mu.Unlock()
	return append([]string(nil), bb.seenPaths...)
}

func (bb *fakeBlueBubbles) waitForPath(path string) bool {
	deadline := time.Now().Add(250 * time.Millisecond)
	for time.Now().Before(deadline) {
		for _, seen := range bb.paths() {
			if seen == path {
				return true
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}

func (bb *fakeBlueBubbles) waitForMethodPath(method, path string) bool {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		bb.mu.Lock()
		seen := append([]fakeRequest(nil), bb.seenRequests...)
		bb.mu.Unlock()
		for _, req := range seen {
			if req.method == method && req.path == path {
				return true
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}

func (bb *fakeBlueBubbles) orderedMethodPaths() []fakeRequest {
	bb.mu.Lock()
	defer bb.mu.Unlock()
	return append([]fakeRequest(nil), bb.seenRequests...)
}

func (bb *fakeBlueBubbles) sentMessages() []sendTextRequest {
	bb.mu.Lock()
	defer bb.mu.Unlock()
	return append([]sendTextRequest(nil), bb.sent...)
}

func (bb *fakeBlueBubbles) sentMessage() string {
	sent := bb.sentMessages()
	if len(sent) == 0 {
		return ""
	}
	return sent[len(sent)-1].Message
}

func (bb *fakeBlueBubbles) waitForSentCount(count int) bool {
	deadline := time.Now().Add(250 * time.Millisecond)
	for time.Now().Before(deadline) {
		if len(bb.sentMessages()) >= count {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return len(bb.sentMessages()) >= count
}

func newIMessageTestGateway(t *testing.T, blueBubblesURL string) (*Gateway, *broker.Broker, *imFakeChatter) {
	t.Helper()
	log := config.NewLogger(config.LevelError)
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	memories, err := memory.NewProfileStore(context.Background(), dir, "default", log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { memories.Close() })
	links := imessageProfileDirectory(t, dir, log)
	soulPath := filepath.Join(dir, "soul.md")
	if err := os.WriteFile(soulPath, []byte("You are Oswald."), 0o600); err != nil {
		t.Fatalf("write soul fixture: %v", err)
	}
	soulStore := soul.NewProfileStore(dir, "default", soulPath)
	chat := &imFakeChatter{}
	ai := agent.NewAgent(chat, registry.New(log), "test-model", "test-provider", soulStore, memories, budget.ContextBudget{PromptLimit: 100000}, governance.GlobalPolicy{MaxExecutions: 12, MaxToolIterations: 8}, log)
	b := broker.NewBroker(ai, 1, log)
	b.Start()
	commandService, err := commands.NewServiceWithCommands()
	if err != nil {
		t.Fatalf("new command service: %v", err)
	}
	g := &Gateway{
		BlueBubblesURL:      blueBubblesURL,
		BlueBubblesPassword: "pw",
		Links:               links,
		Runtime:             gatewayruntime.Dependencies{Commands: commandService, Log: log},
		Log:                 log,
		Broker:              b,
		messageIndex:        make(map[string]messageContext),
		contactNames:        make(map[string]contactNameCacheEntry),
		coalesceQuiet:       20 * time.Millisecond,
		coalesceMaxHold:     100 * time.Millisecond,
	}
	return g, b, chat
}

func imessageProfileDirectory(t *testing.T, root string, log *config.Logger) *profiles.Directory {
	t.Helper()
	directory, err := profiles.NewDirectory(&config.Config{ProfileRoot: root, ProfileName: "default", BlueBubblesListenPort: "8645", BlueBubblesPolicy: config.AdmissionPolicy{Banned: []string{"+15557654321"}}, BlueBubblesGroupRequireMention: true, ProfileRoutes: []config.ProfileRoute{{Platform: "imessage", UserID: "+15551234567", Profile: "default"}}}, log)
	if err != nil {
		t.Fatal(err)
	}
	return directory
}

func TestIMessageApprovalAskSendsThreadedReply(t *testing.T) {
	bb := newFakeBlueBubbles(t)
	g, b, _ := newIMessageTestGateway(t, bb.server.URL)
	defer b.Shutdown()
	defer bb.server.Close()

	r := &runtimeResponder{
		gateway:             g,
		requestID:           "req-ask",
		chatGUID:            "chat-direct",
		selectedMessageGUID: "msg-9",
		sessionKey:          "imessage:dm:+15551234567",
		senderID:            "+15551234567",
		typingGate:          newTypingGate(),
		typingAllowed:       make(chan struct{}),
	}
	notify := g.approvalAskNotifier(r, "req-ask")
	if notify == nil {
		t.Fatal("no approval asker wired for imessage")
	}
	notify(workspace.EscalationNotice{Reason: "decode-pipe to shell", Command: "cat cache/scratch/payload.b64 | base64 -d | sh"})
	if !bb.waitForSentCount(1) {
		t.Fatalf("approval ask was not sent, got %+v", bb.sentMessages())
	}
	sent := bb.sentMessages()
	if len(sent) != 1 || !strings.Contains(sent[0].Message, "/approve") || !strings.Contains(sent[0].Message, "payload.b64") {
		t.Fatalf("approval ask malformed: %+v", sent)
	}
	if sent[0].SelectedMessageGUID != "msg-9" {
		t.Fatalf("ask lost reply threading: %+v", sent[0])
	}
}

func TestIMessageSilentCommandResponseSendsNothing(t *testing.T) {
	bb := newFakeBlueBubbles(t)
	defer bb.server.Close()
	gate := newTypingGate()
	gate.finish()
	g := &Gateway{BlueBubblesURL: bb.server.URL, BlueBubblesPassword: "pw", Log: config.NewLogger(config.LevelError), messageIndex: make(map[string]messageContext)}
	r := &runtimeResponder{gateway: g, requestID: "silent-test", chatGUID: "chat-direct", sessionKey: "session", senderID: "sender", typingGate: gate}
	if err := r.SendCommandResponse(commands.Result{Text: "  "}); err != nil {
		t.Fatalf("silent command response failed: %v", err)
	}
	if n := len(bb.sentMessages()); n != 0 {
		t.Fatalf("silent command sent %d messages: %+v", n, bb.sentMessages())
	}
	if n := len(bb.orderedMethodPaths()); n != 0 {
		t.Fatalf("silent command hit BlueBubbles: %+v", bb.orderedMethodPaths())
	}
}
