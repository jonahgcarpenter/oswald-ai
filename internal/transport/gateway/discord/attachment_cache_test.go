package discord

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/agent"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	"github.com/jonahgcarpenter/oswald-ai/internal/transport/media"
)

// TestAttachmentReplyCached proves an outbound file bubble is replyable: the
// attachment message ID is cached as a bot message, and the reply rehydrates
// the attachment URL from the referenced payload so the model receives it.
func TestAttachmentReplyCached(t *testing.T) {
	imageBytes := testDiscordJPEG(t)
	var calls []string
	fetchCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/generated.jpg":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write(imageBytes)
			return
		case r.Method == http.MethodGet:
			fetchCalls++
			http.NotFound(w, r)
			return
		case strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data"):
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Error(err)
			}
			file, header, err := r.FormFile("files[0]")
			if err != nil {
				t.Error(err)
			} else {
				_, _ = io.ReadAll(file)
				_ = file.Close()
			}
			calls = append(calls, "attachment:"+header.Filename)
		default:
			var payload map[string]any
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Error(err)
			}
			calls = append(calls, "text:"+fmt.Sprint(payload["content"]))
		}
		_, _ = w.Write([]byte(fmt.Sprintf(`{"id":"message-%d"}`, len(calls))))
	}))
	defer server.Close()
	dg := &Gateway{Token: "token", APIBaseURL: server.URL, Log: config.NewLogger(config.LevelError), replyIndex: make(map[string]replyContext)}
	responder := newRuntimeResponder(dg, "request", "channel-1", "source-1", "session", "user")
	if err := responder.SendAgentResponse(&agent.Response{Response: "generated", Attachments: []media.OutputAttachment{{Filename: "generated.jpg", MIMEType: "image/jpeg", Data: imageBytes}}}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"attachment:generated.jpg", "text:generated"}; !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls=%v want=%v", calls, want)
	}
	cached, ok := dg.lookupReply("message-1")
	if !ok || !cached.IsFromBot {
		t.Fatalf("attachment message was not cached as bot reply: ok=%v cached=%+v", ok, cached)
	}
	if len(cached.Attachments) != 1 || cached.Attachments[0].Filename != "generated.jpg" {
		t.Fatalf("cached attachment metadata=%+v want filename generated.jpg", cached.Attachments)
	}
	if _, ok := dg.lookupReply("message-2"); !ok {
		t.Fatal("text message was not cached")
	}

	msg := MessageCreate{ID: "reply-1", ChannelID: "channel-1"}
	msg.ReferencedMessage = &struct {
		ID          string       `json:"id"`
		Content     string       `json:"content"`
		Attachments []Attachment `json:"attachments,omitempty"`
		Embeds      []Embed      `json:"embeds,omitempty"`
		Author      struct {
			ID       string `json:"id"`
			Username string `json:"username"`
		} `json:"author"`
	}{ID: "message-1", Attachments: []Attachment{{
		ID: "attachment-1", Filename: "generated.jpg", ContentType: "image/jpeg", Size: len(imageBytes), URL: server.URL + "/generated.jpg",
	}}}
	msg.ReferencedMessage.Author.ID = "bot-1"
	msg.ReferencedMessage.Author.Username = "Oswald"
	re := regexp.MustCompile(`<a?:([^:]+):\d+>`)
	reply := dg.resolveReplyContext(msg, re, nil, "request", "alice")
	if reply == nil || !reply.IsFromBot {
		t.Fatalf("reply to attachment did not resolve as bot reply: %+v", reply)
	}
	if len(reply.Images) != 1 || len(reply.Unsupported) != 0 {
		t.Fatalf("reply images=%d unsupported=%v", len(reply.Images), reply.Unsupported)
	}
	if fetchCalls != 0 {
		t.Fatalf("cached reply fetched the message %d times despite referenced attachments", fetchCalls)
	}
}

func TestAttachmentReplyFetchesCachedImageWhenReferencedPayloadThin(t *testing.T) {
	imageBytes := testDiscordJPEG(t)
	imageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/generated.jpg" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(imageBytes)
	}))
	defer imageServer.Close()

	fetches := 0
	apiServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/channels/channel-1/messages/message-1" {
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bot token" {
			t.Errorf("authorization=%q", got)
		}
		fetches++
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"id":"message-1","content":"","author":{"id":"bot-1","username":"Oswald"},"attachments":[{"id":"attachment-1","filename":"generated.jpg","content_type":"image/jpeg","size":%d,"url":%q}]}`, len(imageBytes), imageServer.URL+"/generated.jpg")
	}))
	defer apiServer.Close()

	dg := &Gateway{Token: "token", APIBaseURL: apiServer.URL, Log: config.NewLogger(config.LevelError), replyIndex: make(map[string]replyContext)}
	dg.rememberReply("message-1", replyContext{
		DisplayName: "Oswald", IsFromBot: true, CreatedAt: time.Now(),
		Attachments: []Attachment{{Filename: "generated.jpg", ContentType: "image/jpeg", Size: len(imageBytes)}},
	})
	msg := MessageCreate{ID: "reply-1", ChannelID: "channel-1"}
	msg.ReferencedMessage = &struct {
		ID          string       `json:"id"`
		Content     string       `json:"content"`
		Attachments []Attachment `json:"attachments,omitempty"`
		Embeds      []Embed      `json:"embeds,omitempty"`
		Author      struct {
			ID       string `json:"id"`
			Username string `json:"username"`
		} `json:"author"`
	}{ID: "message-1"}
	msg.ReferencedMessage.Author.ID = "bot-1"
	msg.ReferencedMessage.Author.Username = "Oswald"

	re := regexp.MustCompile(`<a?:([^:]+):\d+>`)
	reply := dg.resolveReplyContext(msg, re, nil, "request", "alice")
	if reply == nil || !reply.IsFromBot {
		t.Fatalf("reply to attachment did not resolve as bot reply: %+v", reply)
	}
	if len(reply.Images) != 1 || len(reply.Unsupported) != 0 {
		t.Fatalf("reply images=%d unsupported=%v", len(reply.Images), reply.Unsupported)
	}
	if fetches != 1 {
		t.Fatalf("message fetches=%d want 1", fetches)
	}
}
