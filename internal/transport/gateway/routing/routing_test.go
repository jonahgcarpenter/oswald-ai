package routing

import (
	"strings"
	"testing"

	"github.com/jonahgcarpenter/oswald-ai/internal/providers/llm"
	"github.com/jonahgcarpenter/oswald-ai/internal/transport/media"
)

func TestDecideIgnoresUninvokedGroupMessage(t *testing.T) {
	decision := Decide(Input{IsGroup: true, Text: "hello"})
	if decision.Action != ActionIgnore {
		t.Fatalf("expected ignore, got %q", decision.Action)
	}
	if decision.Reason != "group_message_without_invocation" {
		t.Fatalf("unexpected reason %q", decision.Reason)
	}
}

func TestCommandRoutingRequiresMentionOnlyInGroups(t *testing.T) {
	tests := []struct {
		name          string
		isGroup       bool
		isMention     bool
		isReplyToBot  bool
		isReplyToSelf bool
		wantAction    Action
	}{
		{name: "direct", wantAction: ActionCommand},
		{name: "mentioned group", isGroup: true, isMention: true, wantAction: ActionCommand},
		{name: "unmentioned group", isGroup: true, wantAction: ActionIgnore},
		{name: "unmentioned group reply", isGroup: true, isReplyToBot: true, wantAction: ActionCommand},
		{name: "mentioned group reply", isGroup: true, isMention: true, isReplyToBot: true, wantAction: ActionCommand},
		{name: "unmentioned group self reply", isGroup: true, isReplyToSelf: true, wantAction: ActionCommand},
		{name: "mentioned group self reply", isGroup: true, isMention: true, isReplyToSelf: true, wantAction: ActionCommand},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			decision := Decide(Input{
				IsGroup: test.isGroup, IsMention: test.isMention, IsReplyToBot: test.isReplyToBot, IsReplyToSelf: test.isReplyToSelf,
				IsCommandAttempt: true, Text: " /connect ",
			})
			if decision.Action != test.wantAction {
				t.Fatalf("action = %q, want %q", decision.Action, test.wantAction)
			}
			preflight := Preflight(PreflightInput{
				IsGroup: test.isGroup, IsMention: test.isMention, IsReplyToBot: test.isReplyToBot, IsReplyToSelf: test.isReplyToSelf, Text: " /connect ",
			})
			if test.wantAction == ActionIgnore && preflight.Action != ActionIgnore {
				t.Fatalf("preflight action = %q, want ignore", preflight.Action)
			}
			if test.wantAction == ActionCommand && preflight.Action == ActionIgnore {
				t.Fatalf("preflight unexpectedly ignored command: %+v", preflight)
			}
			if test.wantAction == ActionCommand && decision.Prompt != "/connect" {
				t.Fatalf("prompt = %q, want /connect", decision.Prompt)
			}
		})
	}
}

func TestDecideAdmitsGroupReplyToSelf(t *testing.T) {
	decision := Decide(Input{IsGroup: true, IsReplyToSelf: true, Text: "time*"})
	if decision.Action != ActionLLM {
		t.Fatalf("expected llm, got %q", decision.Action)
	}
	if preflight := Preflight(PreflightInput{IsGroup: true, IsReplyToSelf: true, Text: "time*"}); preflight.Action == ActionIgnore {
		t.Fatalf("preflight unexpectedly ignored self reply: %+v", preflight)
	}
	plain := Decide(Input{IsGroup: true, Text: "time*"})
	if plain.Action != ActionIgnore || plain.Reason != "group_message_without_invocation" {
		t.Fatalf("expected bare group follow-up to stay ignored: %+v", plain)
	}
}

func TestDecideFallsBackForEmptyPromptWithoutImages(t *testing.T) {
	decision := Decide(Input{Text: " \n\t "})
	if decision.Action != ActionGatewayFallback {
		t.Fatalf("expected fallback, got %q", decision.Action)
	}
	if decision.ResponseText == "" {
		t.Fatal("expected fallback response")
	}
}

func TestBuildPromptCompactsUnsupportedAttachments(t *testing.T) {
	for _, test := range []struct {
		prompt string
		labels []string
		want   string
	}{
		{prompt: " describe this ", labels: []string{" file.pdf ", "", "file.pdf", "archive.zip"}, want: "describe this\n\n[User sent unsupported attachments: file.pdf, archive.zip. They were not saved. You cannot read these file types — ask the user to paste their contents or resend them in a supported format (pdf, txt, md, csv, docx, xlsx, an image, a GIF, or a video).]"},
		{prompt: " ", labels: []string{"notes.txt"}, want: "[User sent an unsupported attachment: notes.txt. It was not saved. You cannot read this file type — ask the user to paste its contents or resend it in a supported format (pdf, txt, md, csv, docx, xlsx, an image, a GIF, or a video).]"},
	} {
		if got := BuildPrompt(test.prompt, nil, test.labels, nil); got != test.want {
			t.Fatalf("prompt=%q want=%q", got, test.want)
		}
	}
}

func TestBuildPromptIncludesReplyImagesAndUnsupportedAttachments(t *testing.T) {
	current := []llm.InputImage{{MimeType: "image/jpeg", Data: "current"}}
	reply := &ReplyContext{
		SenderName:  "Alice",
		Text:        "look at this",
		Images:      []llm.InputImage{{MimeType: "image/png", Data: "reply"}},
		Unsupported: []string{"doc.pdf"},
	}

	decision := Decide(Input{
		Text:               "what is it?",
		CurrentImages:      current,
		CurrentUnsupported: []string{"notes.txt", "notes.txt", " "},
		Reply:              reply,
	})

	if decision.Action != ActionLLM {
		t.Fatalf("expected llm, got %q", decision.Action)
	}
	if len(decision.Images) != 2 {
		t.Fatalf("expected current and reply image, got %d", len(decision.Images))
	}
	want := "[Replying to Alice: \"look at this\" with image; unsupported attachment: doc.pdf]\n\nwhat is it?\n\n[User sent an unsupported attachment: notes.txt. It was not saved. You cannot read this file type — ask the user to paste its contents or resend it in a supported format (pdf, txt, md, csv, docx, xlsx, an image, a GIF, or a video).]"
	if decision.Prompt != want {
		t.Fatalf("unexpected prompt:\n%s", decision.Prompt)
	}
}

func TestBuildPromptImageOnlyAndReplyImageLimit(t *testing.T) {
	current := make([]llm.InputImage, media.MaxImagesPerRequest)
	for i := range current {
		current[i] = llm.InputImage{MimeType: "image/jpeg", Data: "x"}
	}
	reply := &ReplyContext{Images: []llm.InputImage{{MimeType: "image/png", Data: "extra"}}}

	decision := Decide(Input{CurrentImages: current, Reply: reply})
	if len(decision.Images) != media.MaxImagesPerRequest {
		t.Fatalf("expected image cap %d, got %d", media.MaxImagesPerRequest, len(decision.Images))
	}
	if decision.Prompt != "[Replying to image]\n\n[User sent 4 images]" {
		t.Fatalf("unexpected prompt %q", decision.Prompt)
	}
}

func TestBuildPromptDescribesMedia(t *testing.T) {
	video := media.DocumentRef{Path: "/private/ab12.mp4", Filename: "clip.mp4", MIMEType: "video/mp4", DurationSeconds: 12.4, Width: 720, Height: 1280}
	want := "what happens?\n\n[Video attached at: /private/ab12.mp4 ('clip.mp4', 0:12, 720×1280)]"
	if got := BuildPrompt("what happens?", nil, nil, nil, []media.DocumentRef{video}); got != want {
		t.Fatalf("prompt = %q, want %q", got, want)
	}

	gif := media.DocumentRef{Path: "/private/cd34.gif", Filename: "funny.gif", MIMEType: "image/gif", DurationSeconds: 3.2, Width: 480, Height: 270}
	want = "[GIF attached at: /private/cd34.gif ('funny.gif', 0:03, 480×270)]\n" + media.MediaRecipeNote
	if got := BuildPrompt("", nil, nil, nil, []media.DocumentRef{gif}); got != want {
		t.Fatalf("gif prompt = %q, want %q", got, want)
	}

	audio := media.DocumentRef{Path: "/private/ef12.m4a", Filename: "voice.m4a", MIMEType: "audio/mp4", Lane: media.LaneMedia, DurationSeconds: 7.2}
	want = "[Audio attached at: /private/ef12.m4a ('voice.m4a', 0:07)]\n" + media.MediaRecipeNote
	if got := BuildPrompt("", nil, nil, nil, []media.DocumentRef{audio}); got != want {
		t.Fatalf("audio prompt = %q, want %q", got, want)
	}

	attachment := media.DocumentRef{Path: "/private/gh34.zip", Filename: "bundle.zip", MIMEType: "application/zip", Lane: media.LaneAttachment}
	if got := BuildPrompt("", nil, nil, nil, []media.DocumentRef{attachment}); got != "[Attachment cached at: /private/gh34.zip ('bundle.zip')]" {
		t.Fatalf("attachment prompt = %q", got)
	}
}

func TestBuildPromptReplyFileLabel(t *testing.T) {
	reply := &ReplyContext{
		SenderName: "Oswald",
		IsFromBot:  true,
		Documents:  []media.DocumentRef{{Path: "/private/test.txt", Filename: "test.txt", MIMEType: "text/plain", Size: 4}},
	}
	want := "[Replying to Oswald's file]\n\ntranslate it\n\n[File attached at: /private/test.txt ('test.txt')]"
	if got := BuildPrompt("translate it", nil, nil, reply, reply.Documents); got != want {
		t.Fatalf("unexpected prompt %q", got)
	}
}

func TestDecideMergesReplyDocuments(t *testing.T) {
	reply := &ReplyContext{
		SenderName: "Oswald",
		IsFromBot:  true,
		Documents:  []media.DocumentRef{{Path: "/private/test.txt", Filename: "test.txt", MIMEType: "text/plain", Size: 4}},
	}
	decision := Decide(Input{Text: "translate it", Reply: reply, IsReplyToBot: true})
	if decision.Action != ActionLLM {
		t.Fatalf("expected llm, got %q", decision.Action)
	}
	if len(decision.Documents) != 1 || decision.Documents[0].Filename != "test.txt" {
		t.Fatalf("reply documents not merged: %+v", decision.Documents)
	}
	if !strings.Contains(decision.Prompt, "[Replying to Oswald's file]") || !strings.Contains(decision.Prompt, "/private/test.txt") {
		t.Fatalf("prompt missing file reply context: %q", decision.Prompt)
	}
}

func TestBuildPromptIncludesDocuments(t *testing.T) {
	docs := []media.DocumentRef{{Path: "/private/a.pdf", Filename: "a.pdf", MIMEType: "application/pdf"}}
	if got := BuildPrompt("summarize", nil, nil, nil, docs); got != "summarize\n\n[File attached at: /private/a.pdf ('a.pdf')]" {
		t.Fatalf("unexpected prompt %q", got)
	}
}

func TestDecideExposesOnlyDeduplicableBotQuotes(t *testing.T) {
	tests := []struct {
		name  string
		reply *ReplyContext
		want  string
	}{
		{name: "bot text", reply: &ReplyContext{SenderName: "Oswald", IsFromBot: true, Text: "  prior answer \n"}, want: "prior answer"},
		{name: "human text", reply: &ReplyContext{SenderName: "Oswald", Text: "prior answer"}},
		{name: "bot attachment", reply: &ReplyContext{SenderName: "Oswald", IsFromBot: true, Text: "prior answer", Documents: []media.DocumentRef{{Path: "/private/a.txt", Filename: "a.txt"}}}},
		{name: "bot unavailable", reply: &ReplyContext{SenderName: "Oswald", IsFromBot: true, Text: "prior answer", IsUnavailable: true}},
		{name: "bot attachment unavailable", reply: &ReplyContext{SenderName: "Oswald", IsFromBot: true, Text: "prior answer", AttachmentUnavailable: true}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			decision := Decide(Input{Text: "follow up", Reply: tc.reply, IsReplyToBot: true})
			if decision.Action != ActionLLM || decision.ReplyQuote != tc.want {
				t.Fatalf("decision=%+v want reply quote %q", decision, tc.want)
			}
			if !strings.Contains(decision.Prompt, "[Replying to ") {
				t.Fatalf("prompt lost reply block: %q", decision.Prompt)
			}
		})
	}
}

func TestDecideAcceptsDocumentOnlyPrompt(t *testing.T) {
	docs := []media.DocumentRef{{Path: "/private/a.txt", Filename: "a.txt", MIMEType: "text/plain"}}
	decision := Decide(Input{Text: " ", CurrentDocuments: docs})
	if decision.Action != ActionLLM {
		t.Fatalf("expected llm, got %q", decision.Action)
	}
	if len(decision.Documents) != 1 {
		t.Fatalf("expected 1 document, got %d", len(decision.Documents))
	}
	if !strings.Contains(decision.Prompt, "/private/a.txt") {
		t.Fatalf("prompt missing document path: %q", decision.Prompt)
	}
}

func TestCombineDocumentsCapsAtMax(t *testing.T) {
	var current []media.DocumentRef
	for i := 0; i < media.MaxDocumentsPerRequest+2; i++ {
		current = append(current, media.DocumentRef{Path: "/private/a.txt"})
	}
	if got := combineDocuments(current, nil); len(got) != media.MaxDocumentsPerRequest {
		t.Fatalf("expected cap %d, got %d", media.MaxDocumentsPerRequest, len(got))
	}
}
