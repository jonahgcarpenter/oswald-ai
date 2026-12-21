package discord

import (
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/jonahgcarpenter/oswald-ai/internal/agent"
	"github.com/jonahgcarpenter/oswald-ai/internal/app/commands"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	websearch "github.com/jonahgcarpenter/oswald-ai/internal/tools/web_search"
	"github.com/jonahgcarpenter/oswald-ai/internal/transport/media"
)

const (
	discordStreamEditInterval     = 800 * time.Millisecond
	discordStreamCursor           = " ▉"
	discordThinkingRenderLimit    = 2000
	discordThinkingRetentionLimit = 8000
	discordToolArgumentValueLimit = 120
	discordToolStatusRenderLimit  = 2000
	discordSteerStatus            = "Steering the current request"
)

type discordStreamEvent struct {
	chunk     *agent.StreamChunk
	response  *agent.Response
	errorText string
	result    chan error
	abort     bool
}

type discordToolStatus struct {
	name      string
	running   string
	completed string
	failed    string
	done      bool
	isError   bool
}

type discordLifecycleMessage struct {
	id          string
	lastDisplay string
}

type discordResponseStream struct {
	responder    *runtimeResponder
	events       chan discordStreamEvent
	startOnce    sync.Once
	editInterval time.Duration
	terminalMu   sync.Mutex
	terminal     bool
}

func newDiscordResponseStream(responder *runtimeResponder) *discordResponseStream {
	return &discordResponseStream{
		responder:    responder,
		events:       make(chan discordStreamEvent, 128),
		editInterval: discordStreamEditInterval,
	}
}

func (s *discordResponseStream) start() {
	s.startOnce.Do(func() { go s.run() })
}

func (s *discordResponseStream) Push(chunk agent.StreamChunk) {
	s.terminalMu.Lock()
	terminal := s.terminal
	s.terminalMu.Unlock()
	if terminal {
		return
	}
	s.start()
	// Only the authoritative final response owns attachment delivery.
	chunk.Attachments = nil
	event := discordStreamEvent{chunk: &chunk}
	s.events <- event
}

func (s *discordResponseStream) Finish(response *agent.Response) error {
	return s.terminalEvent(discordStreamEvent{response: response})
}

func (s *discordResponseStream) Fail(text string) error {
	return s.terminalEvent(discordStreamEvent{errorText: text})
}

func (s *discordResponseStream) Abort() error {
	return s.terminalEvent(discordStreamEvent{abort: true})
}

func (s *discordResponseStream) terminalEvent(event discordStreamEvent) error {
	s.terminalMu.Lock()
	if s.terminal {
		s.terminalMu.Unlock()
		return nil
	}
	s.terminal = true
	s.terminalMu.Unlock()
	s.start()
	event.result = make(chan error, 1)
	s.events <- event
	return <-event.result
}

func (s *discordResponseStream) run() {
	ticker := time.NewTicker(s.editInterval)
	defer ticker.Stop()

	state := discordStreamState{stream: s}
	for {
		select {
		case event := <-s.events:
			if event.chunk != nil {
				state.consume(*event.chunk)
				continue
			}
			if event.response != nil {
				event.result <- s.responder.gateway.deliverFinal(&state, event.response)
				return
			}
			if event.abort {
				event.result <- state.discardLifecycleMessages()
				return
			}
			if event.result != nil {
				event.result <- state.fail(event.errorText)
				return
			}
		case <-ticker.C:
			state.flush()
		}
	}
}

type discordStreamState struct {
	rest            *Gateway
	sendNonce       string
	attachmentNonce string
	stream          *discordResponseStream
	active          strings.Builder
	thinking        string
	frozenThinking  string
	messages        []discordLifecycleMessage
	sealedCount     int
	tool            *discordToolStatus
	replyUsed       bool
	replyMessageID  string
	answerStarted   bool
	thinkingStarted bool
	thinkingDirty   bool
	thinkingTrimmed bool
	frozenTrimmed   bool
	previewDisabled bool
	nextPreviewAt   time.Time
	attachmentCount int
	attachmentErr   error
}

func (s *discordStreamState) consume(chunk agent.StreamChunk) {
	switch chunk.Type {
	case agent.ChunkNotice:
		s.pin(chunk.Text)
		return
	case agent.ChunkSteer:
		s.sealSteerBoundary()
		return
	case agent.ChunkStatus:
		if s.answerStarted || strings.TrimSpace(chunk.Text) == "" {
			return
		}
		s.tool = nil
		s.thinking = ""
		s.frozenThinking = ""
		s.thinkingStarted = false
		s.thinkingDirty = false
		s.thinkingTrimmed = false
		s.frozenTrimmed = false
		// Newlines survive here so rich asks (fenced code blocks) render
		// multiline. Existing single-line statuses are unaffected.
		s.show(truncateDiscordText(sanitizeDiscordDisplayText(chunk.Text, true), discordToolStatusRenderLimit))
	case agent.ChunkThinking:
		if s.answerStarted {
			return
		}
		if chunk.Text == "" {
			return
		}
		firstThinkingChunk := !s.thinkingStarted
		if !s.thinkingStarted {
			s.thinking = ""
			s.frozenThinking = ""
			s.thinkingTrimmed = false
			s.frozenTrimmed = false
			s.thinkingStarted = true
			s.tool = nil
		}
		s.appendThinking(chunk.Text)
		if firstThinkingChunk {
			s.showThinking()
		}
	case agent.ChunkContent:
		if chunk.Text == "" {
			return
		}
		s.active.WriteString(chunk.Text)
		if !s.answerStarted {
			s.answerStarted = true
			s.thinking = ""
			s.frozenThinking = ""
			s.thinkingStarted = false
			s.thinkingDirty = false
			s.thinkingTrimmed = false
			s.frozenTrimmed = false
			s.tool = nil
			s.show(strings.TrimSpace(discordStreamCursor))
		}
	case agent.ChunkToolCall:
		s.active.Reset()
		s.answerStarted = false
		continuationCleanupErr := s.discardContinuationMessages()
		if s.thinkingStarted {
			s.frozenThinking = latestThinkingParagraph(s.thinking)
			s.frozenTrimmed = s.thinkingTrimmed
		} else {
			s.frozenThinking = ""
			s.frozenTrimmed = false
		}
		s.thinking = ""
		s.thinkingStarted = false
		s.thinkingDirty = false
		s.thinkingTrimmed = false
		if chunk.Tool != nil && chunk.Tool.Name != "" {
			status := discordToolStatusFor(chunk.Tool)
			s.tool = &status
		}
		s.showTool()
		if continuationCleanupErr != nil {
			s.previewDisabled = true
			s.stream.responder.gateway.log().Debug("gateway.stream.preview_failed", "discord lifecycle continuation cleanup degraded", config.F("request_id", s.stream.responder.requestID), config.F("status", "degraded"), config.ErrorField(continuationCleanupErr))
		}
	case agent.ChunkToolResult:
		if chunk.Tool == nil || chunk.Tool.Name == "" {
			return
		}
		if s.tool == nil || s.tool.name != chunk.Tool.Name {
			status := discordToolStatusFor(chunk.Tool)
			s.tool = &status
		}
		s.tool.done = true
		s.tool.isError = chunk.Tool.IsError
		s.frozenThinking = ""
		s.frozenTrimmed = false
		s.showTool()
	}
}

func (s *discordStreamState) activeMessageCount() int {
	if s.sealedCount >= len(s.messages) {
		return 0
	}
	return len(s.messages) - s.sealedCount
}

func (s *discordStreamState) sealSteerBoundary() {
	if s.activeMessageCount() > 0 {
		s.showAt(0, discordSteerStatus)
		if err := s.discardActiveAfterFirst(); err != nil {
			s.previewDisabled = true
			s.stream.responder.gateway.log().Debug("gateway.stream.preview_failed", "discord steer boundary cleanup degraded", config.F("request_id", s.stream.responder.requestID), config.F("status", "degraded"), config.ErrorField(err))
		}
		if s.sealedCount < len(s.messages) {
			if message := &s.messages[s.sealedCount]; message.lastDisplay == discordSteerStatus {
				s.remember(message.id, discordSteerStatus)
			}
			s.sealedCount++
		}
	}
	s.resetActiveResponse()
}

func (s *discordStreamState) resetActiveResponse() {
	s.active.Reset()
	s.answerStarted = false
	s.thinking = ""
	s.frozenThinking = ""
	s.thinkingStarted = false
	s.thinkingDirty = false
	s.thinkingTrimmed = false
	s.frozenTrimmed = false
	s.tool = nil
}

func (s *discordStreamState) appendThinking(text string) {
	s.thinking += text
	runes := []rune(s.thinking)
	if len(runes) > discordThinkingRetentionLimit {
		s.thinking = string(runes[len(runes)-discordThinkingRetentionLimit:])
		s.thinkingTrimmed = true
	}
	s.thinkingDirty = true
}

func (s *discordStreamState) flush() {
	if s.answerStarted {
		s.flushAnswer()
		return
	}
	if s.thinkingDirty {
		s.showThinking()
	}
}

func (s *discordStreamState) showThinking() {
	if s.answerStarted || !s.thinkingStarted {
		return
	}
	paragraph := latestThinkingParagraph(s.thinking)
	if paragraph == "" {
		return
	}
	s.show(formatThinkingParagraph(paragraph, s.thinkingTrimmed, true, discordThinkingRenderLimit))
	s.thinkingDirty = false
}

// pin sends a standalone message outside lifecycle tracking so later edits,
// finishes, and aborts never alter or remove it. Parked approval asks use this
// so the request stays in chat after the turn moves on.
func (s *discordStreamState) pin(content string) {
	content = truncateDiscordText(sanitizeDiscordDisplayText(content, true), discordToolStatusRenderLimit)
	if content == "" {
		return
	}
	id, err := s.send(content)
	if err != nil {
		s.previewDisabled = true
		s.stream.responder.gateway.log().Debug("gateway.stream.preview_failed", "discord lifecycle preview degraded", config.F("request_id", s.stream.responder.requestID), config.F("status", "degraded"), config.ErrorField(err))
		return
	}
	s.remember(id, content)
}

func (s *discordStreamState) showTool() {
	if s.answerStarted || s.tool == nil {
		return
	}
	status := s.tool.running
	if s.tool.done && s.tool.isError {
		status = s.tool.failed
	} else if s.tool.done {
		status = s.tool.completed
	}
	if !s.tool.done && s.frozenThinking != "" {
		status = composeRunningToolStatus(s.frozenThinking, s.frozenTrimmed, status)
	}
	s.show(truncateDiscordText(status, discordToolStatusRenderLimit))
}

func (s *discordStreamState) flushAnswer() {
	if !s.answerStarted || s.active.Len() == 0 {
		return
	}
	chunks := splitMessage(s.active.String(), 2000)
	activeCount := s.activeMessageCount()
	for i, chunk := range chunks {
		display := chunk
		if i == len(chunks)-1 {
			display = discordPreviewText(chunk)
		}
		if i < activeCount && display == s.messages[s.sealedCount+i].lastDisplay {
			continue
		}
		// Pace lifecycle updates: one changed message per flush tick so a long
		// answer cannot burst several Discord edits at once.
		s.showAt(i, display)
		return
	}
}

func (s *discordStreamState) show(content string) {
	s.showAt(0, content)
}

func (s *discordStreamState) showAt(index int, content string) {
	activeCount := s.activeMessageCount()
	if s.previewDisabled || content == "" || index < 0 || index > activeCount {
		return
	}
	if !s.nextPreviewAt.IsZero() && time.Now().Before(s.nextPreviewAt) {
		return
	}
	absolute := s.sealedCount + index
	if index < activeCount && content == s.messages[absolute].lastDisplay {
		return
	}

	var err error
	if index == activeCount {
		messageID, sendErr := s.send(content)
		err = sendErr
		if err == nil {
			s.messages = append(s.messages, discordLifecycleMessage{id: messageID, lastDisplay: content})
		}
	} else {
		err = s.stream.responder.gateway.editMessage(s.stream.responder.channelID, s.messages[absolute].id, content)
		if err == nil {
			s.messages[absolute].lastDisplay = content
		}
	}
	if err != nil {
		var rateLimit discordRateLimitError
		if errors.As(err, &rateLimit) {
			delay := rateLimit.retryAfter
			if delay <= 0 {
				delay = time.Second
			}
			s.nextPreviewAt = time.Now().Add(delay)
			s.stream.responder.gateway.log().Debug("gateway.stream.preview_rate_limited", "deferred discord lifecycle preview edit", config.F("request_id", s.stream.responder.requestID), config.F("status", "degraded"), config.F("retry_after_ms", delay.Milliseconds()))
			return
		}
		s.previewDisabled = true
		s.stream.responder.gateway.log().Debug("gateway.stream.preview_failed", "discord lifecycle preview degraded", config.F("request_id", s.stream.responder.requestID), config.F("status", "degraded"), config.ErrorField(err))
		return
	}
	s.nextPreviewAt = time.Time{}
	s.stream.responder.stopTypingIndicator()
}

func discordPreviewText(text string) string {
	limit := 2000 - discordContentLength(discordStreamCursor) - discordContentLength("\n```")
	chunks := splitMessage(text, limit)
	if len(chunks) == 0 {
		return strings.TrimSpace(discordStreamCursor)
	}
	preview := chunks[0]
	if strings.Count(preview, "```")%2 != 0 {
		preview += "\n```"
	}
	return preview + discordStreamCursor
}

func latestThinkingParagraph(text string) string {
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	lines := strings.Split(normalized, "\n")
	current := make([]string, 0, len(lines))
	last := ""
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			if paragraph := strings.TrimSpace(strings.Join(current, "\n")); paragraph != "" {
				last = paragraph
			}
			current = current[:0]
			continue
		}
		current = append(current, line)
	}
	if paragraph := strings.TrimSpace(strings.Join(current, "\n")); paragraph != "" {
		return paragraph
	}
	return last
}

func formatThinkingParagraph(paragraph string, omitted, cursor bool, limit int) string {
	paragraph = sanitizeDiscordDisplayText(paragraph, true)
	if paragraph == "" || limit <= 0 {
		return ""
	}
	render := func(text string, showOmission bool) string {
		lines := make([]string, 0, strings.Count(text, "\n")+2)
		if showOmission {
			lines = append(lines, "-# [earlier part omitted]")
		}
		for _, line := range strings.Split(text, "\n") {
			lines = append(lines, "-# "+line)
		}
		if cursor && len(lines) > 0 {
			lines[len(lines)-1] += discordStreamCursor
		}
		return strings.Join(lines, "\n")
	}

	if full := render(paragraph, omitted); discordContentLength(full) <= limit {
		return full
	}

	runes := []rune(paragraph)
	low, high := 0, len(runes)-1
	best := ""
	for low <= high {
		mid := low + (high-low)/2
		candidate := strings.TrimLeftFunc(string(runes[mid:]), unicode.IsSpace)
		rendered := render(candidate, true)
		if discordContentLength(rendered) <= limit {
			best = rendered
			high = mid - 1
		} else {
			low = mid + 1
		}
	}
	return best
}

func composeRunningToolStatus(paragraph string, omitted bool, status string) string {
	status = truncateDiscordText(status, discordToolStatusRenderLimit)
	separator := "\n\n"
	thinkingBudget := discordToolStatusRenderLimit - discordContentLength(status) - discordContentLength(separator)
	thinking := formatThinkingParagraph(paragraph, omitted, false, thinkingBudget)
	if thinking == "" {
		return status
	}
	return thinking + separator + status
}

func discordToolStatusFor(tool *agent.ToolStreamPayload) discordToolStatus {
	name := sanitizeDiscordInline(tool.Name)
	query := toolStringArgument(tool.Arguments, "query")
	if tool.WebSearch != nil && tool.WebSearch.Query != "" {
		query = tool.WebSearch.Query
	}

	switch tool.Name {
	case websearch.Name:
		completed := "Searched the web for " + quoteToolDetail(query)
		if tool.WebSearch != nil && tool.WebSearch.IsDegraded {
			completed += " with limited sources"
		}
		return actionToolStatus(tool.Name, "Searching the web for "+quoteToolDetail(query), completed, "Web search failed for "+quoteToolDetail(query))
	default:
		detail := formatMCPToolArguments(tool.Arguments)
		return actionToolStatus(tool.Name, "Running `"+name+"`"+detail, "Completed `"+name+"`"+detail, "Failed `"+name+"`"+detail)
	}
}

func actionToolStatus(name, running, completed, failed string) discordToolStatus {
	return discordToolStatus{
		name:      name,
		running:   truncateDiscordText(running+"...", discordToolStatusRenderLimit),
		completed: truncateDiscordText(completed+".", discordToolStatusRenderLimit),
		failed:    truncateDiscordText(failed+".", discordToolStatusRenderLimit),
	}
}

func toolStringArgument(args map[string]interface{}, key string) string {
	value, _ := args[key].(string)
	return strings.TrimSpace(value)
}

func quoteToolDetail(value string) string {
	value = sanitizeDiscordDisplayText(value, false)
	if value == "" {
		value = "the requested information"
	}
	return strconv.Quote(truncateDiscordText(value, discordToolArgumentValueLimit))
}

func formatMCPToolArguments(args map[string]interface{}) string {
	keys := make([]string, 0, len(args))
	for key := range args {
		if !isSensitiveToolArgument(key) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		value, ok := formatToolArgumentValue(args[key])
		if !ok {
			continue
		}
		parts = append(parts, sanitizeDiscordInline(key)+"="+value)
	}
	if len(parts) == 0 {
		return ""
	}
	return " with " + strings.Join(parts, ", ")
}

func formatToolArgumentValue(value interface{}) (string, bool) {
	switch typed := value.(type) {
	case string:
		return quoteToolDetail(typed), true
	case bool:
		return strconv.FormatBool(typed), true
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64), true
	case float32:
		return strconv.FormatFloat(float64(typed), 'f', -1, 32), true
	case int:
		return strconv.Itoa(typed), true
	case int64:
		return strconv.FormatInt(typed, 10), true
	case []string:
		values := make([]string, 0, min(len(typed), 4))
		for i, item := range typed {
			if i == 4 {
				break
			}
			values = append(values, quoteToolDetail(item))
		}
		return "[" + strings.Join(values, ", ") + "]", true
	case []interface{}:
		values := make([]string, 0, min(len(typed), 4))
		for i, item := range typed {
			if i == 4 {
				break
			}
			formatted, ok := formatToolArgumentValue(item)
			if !ok {
				return "", false
			}
			values = append(values, formatted)
		}
		return "[" + strings.Join(values, ", ") + "]", true
	default:
		return "", false
	}
}

func isSensitiveToolArgument(key string) bool {
	normalized := strings.ToLower(strings.TrimSpace(key))
	normalized = strings.NewReplacer("-", "_", ".", "_", " ", "_").Replace(normalized)
	for _, fragment := range []string{"auth", "bearer", "credential", "password", "passwd", "passphrase", "secret", "token", "cookie", "header", "key", "jwt", "session"} {
		if strings.Contains(normalized, fragment) {
			return true
		}
	}
	return false
}

func sanitizeDiscordInline(value string) string {
	value = sanitizeDiscordDisplayText(value, false)
	return strings.ReplaceAll(value, "`", "'")
}

func sanitizeDiscordDisplayText(value string, preserveNewlines bool) string {
	value = strings.Map(func(r rune) rune {
		if r == '\n' && preserveNewlines {
			return r
		}
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, value)
	if !preserveNewlines {
		value = strings.Join(strings.Fields(value), " ")
	}
	value = strings.ReplaceAll(value, "@", "@\u200b")
	return strings.TrimSpace(value)
}

func truncateDiscordText(value string, limit int) string {
	if discordContentLength(value) <= limit {
		return value
	}
	if limit <= 3 {
		return ""
	}
	suffix := "..."
	prefix := discordTruncateRunes(value, limit-discordContentLength(suffix))
	state := scanDiscordFenceState(prefix, discordFenceState{})
	if state.open {
		fenceSuffix := "\n...\n```"
		if discordContentLength(fenceSuffix) < limit {
			candidate := discordTruncateRunes(value, limit-discordContentLength(fenceSuffix))
			if scanDiscordFenceState(candidate, discordFenceState{}).open {
				return candidate + fenceSuffix
			}
		}
		closeSuffix := "\n```"
		candidate := discordTruncateRunes(value, limit-discordContentLength(closeSuffix))
		if scanDiscordFenceState(candidate, discordFenceState{}).open {
			return candidate + closeSuffix
		}
	}
	return prefix + suffix
}

func (s *discordStreamState) finish(response *agent.Response) (resultErr error) {
	if transientDelivery(s.attachmentErr) {
		s.attachmentErr = nil
	}
	attachmentErr := s.deliverRemainingAttachments(response.Attachments)
	if transientDelivery(attachmentErr) {
		return attachmentErr
	}
	// A permanently failed attachment must not suppress the authoritative text.
	// Put text errors first so a transient text failure still retries with its progress intact.
	defer func() { resultErr = errors.Join(resultErr, attachmentErr) }()
	responseText := response.Response
	chunks := splitMessage(responseText, 2000)
	log := s.stream.responder.gateway.log()
	log.Debug("gateway.response.prepared", "prepared discord response", config.F("request_id", s.stream.responder.requestID), config.F("chunk_count", len(chunks)), config.F("response_chars", len(responseText)), config.F("model", response.Model))

	sealed := s.sealedCount
	if sealed > len(s.messages) {
		sealed = len(s.messages)
	}
	for i, chunk := range chunks {
		absolute := sealed + i
		if absolute == len(s.messages) {
			s.messages = append(s.messages, discordLifecycleMessage{})
		}
		message := &s.messages[absolute]
		if message.id != "" && message.lastDisplay != chunk {
			err := s.restGateway().editMessage(s.stream.responder.channelID, message.id, chunk)
			if errors.Is(err, discordHTTPError(404)) {
				if message.id == s.replyMessageID {
					s.replyUsed, s.replyMessageID = false, ""
				}
				message.id = ""
			} else if err != nil {
				return err
			}
		}
		if message.id == "" {
			id, err := s.send(chunk)
			if err != nil {
				return err
			}
			message.id = id
		}
		message.lastDisplay = chunk
		s.remember(message.id, chunk)
	}
	for i := len(s.messages) - 1; i >= sealed+len(chunks); i-- {
		if err := s.delete(s.messages[i].id, true); err != nil {
			return err
		}
		s.messages = s.messages[:i]
	}
	status := "ok"
	if attachmentErr != nil {
		status = "degraded"
	}
	log.Debug("gateway.response.sent", "sent discord response", config.F("request_id", s.stream.responder.requestID), config.F("chunk_count", len(chunks)), config.F("status", status))
	return nil
}

func (s *discordStreamState) deliverRemainingAttachments(attachments []media.OutputAttachment) error {
	if s.attachmentErr != nil {
		return s.attachmentErr
	}
	if err := media.ValidateOutputAttachments(attachments); err != nil {
		return err
	}
	if s.attachmentCount > len(attachments) {
		return errStreamCount
	}
	return s.deliverAttachments(attachments[s.attachmentCount:])
}

func (s *discordStreamState) deliverAttachments(attachments []media.OutputAttachment) error {
	if s.attachmentErr != nil {
		return s.attachmentErr
	}
	if err := media.ValidateOutputAttachments(attachments); err != nil {
		s.attachmentErr = err
		return err
	}
	for i := range attachments {
		replyToID := ""
		if !s.replyUsed {
			replyToID = s.stream.responder.replyToID
		}
		if s.attachmentNonce == "" {
			s.attachmentNonce = discordNonce()
		}
		id, err := s.restGateway().sendAttachmentNonce(s.stream.responder.channelID, commands.Result{Attachments: attachments[i : i+1]}, replyToID, s.attachmentNonce)
		if err != nil {
			s.attachmentErr = err
			return err
		}
		s.rememberAttachment(id, attachments[i])
		s.replyUsed = true
		s.attachmentNonce = ""
		s.attachmentCount++
	}
	return nil
}

func (s *discordStreamState) fail(text string) error {
	// This is a new text-only error response, not the final attachment inventory
	// for the interrupted generation. Keep message/reply progress, not attachment failures.
	s.attachmentCount, s.attachmentErr, s.attachmentNonce = 0, nil, ""
	return s.stream.responder.gateway.deliverFinal(s, &agent.Response{Response: text})
}

func (s *discordStreamState) discardLifecycleMessages() error {
	if s.sealedCount > len(s.messages) {
		s.sealedCount = len(s.messages)
	}
	messages := append([]discordLifecycleMessage(nil), s.messages[s.sealedCount:]...)
	s.messages = s.messages[:s.sealedCount]
	var deleteErr error
	for i := len(messages) - 1; i >= 0; i-- {
		if err := s.delete(messages[i].id, true); err != nil {
			deleteErr = errors.Join(deleteErr, fmt.Errorf("delete lifecycle message %d: %w", i+1, err))
		}
	}
	for _, message := range messages {
		if message.id == s.replyMessageID {
			s.replyUsed = false
			s.replyMessageID = ""
			break
		}
	}
	return deleteErr
}

func (s *discordStreamState) discardContinuationMessages() error {
	return s.discardActiveAfterFirst()
}

func (s *discordStreamState) discardActiveAfterFirst() error {
	if s.activeMessageCount() <= 1 {
		return nil
	}
	base := s.sealedCount
	kept := append([]discordLifecycleMessage(nil), s.messages[:base+1]...)
	var deleteErr error
	for i, message := range s.messages[base+1:] {
		if err := s.delete(message.id, false); err != nil {
			deleteErr = errors.Join(deleteErr, fmt.Errorf("delete continuation lifecycle message %d: %w", i+2, err))
			kept = append(kept, message)
		}
	}
	s.messages = kept
	return deleteErr
}

func (s *discordStreamState) send(content string) (string, error) {
	replyToID := ""
	if !s.replyUsed {
		replyToID = s.stream.responder.replyToID
	}
	if s.sendNonce == "" {
		s.sendNonce = discordNonce()
	}
	dg := s.restGateway()
	payload := map[string]any{"content": content, "nonce": s.sendNonce, "enforce_nonce": true}
	if replyToID != "" {
		payload["message_reference"] = map[string]string{"message_id": replyToID}
	}
	created, err := dg.doMessageJSON("POST", fmt.Sprintf("%s/channels/%s/messages", dg.apiBaseURL(), s.stream.responder.channelID), payload)
	messageID := created.ID
	if err == nil && messageID == "" {
		err = io.ErrUnexpectedEOF
	}
	// An ambiguous preview create may have succeeded with different content.
	if err == nil && s.previewDisabled {
		err = dg.editMessage(s.stream.responder.channelID, messageID, content)
	}
	if err == nil {
		s.sendNonce = ""
		if !s.replyUsed {
			s.replyMessageID = messageID
		}
		s.replyUsed = true
	}
	return messageID, err
}

func (s *discordStreamState) delete(messageID string, releaseReply bool) error {
	err := s.restGateway().deleteMessage(s.stream.responder.channelID, messageID)
	if errors.Is(err, discordHTTPError(404)) {
		err = nil
	}
	if err == nil && releaseReply && messageID == s.replyMessageID {
		s.replyUsed = false
		s.replyMessageID = ""
	}
	return err
}

func (s *discordStreamState) restGateway() *Gateway {
	if s.rest != nil {
		return s.rest
	}
	return s.stream.responder.gateway
}

func (s *discordStreamState) remember(messageID, text string) {
	if messageID == "" {
		return
	}
	r := s.stream.responder
	r.gateway.rememberReply(messageID, replyContext{
		SessionKey: r.sessionKey, ChannelID: r.channelID, SenderID: r.authorID,
		DisplayName: "Oswald", Text: text, IsFromBot: true, CreatedAt: time.Now(),
	})
}

// rememberAttachment caches an outbound attachment message so a reply to the
// file bubble resolves as a bot reply even when the referenced payload is
// thin. Only filename metadata survives the send; the bytes stay server-side,
// so enrichment reports the label as unsupported rather than re-fetching.
func (s *discordStreamState) rememberAttachment(messageID string, attachment media.OutputAttachment) {
	if messageID == "" {
		return
	}
	r := s.stream.responder
	r.gateway.rememberReply(messageID, replyContext{
		SessionKey: r.sessionKey, ChannelID: r.channelID, SenderID: r.authorID,
		DisplayName: "Oswald", Text: "",
		Attachments: []Attachment{{Filename: attachment.Filename, ContentType: attachment.MIMEType, Size: len(attachment.Data)}},
		IsFromBot:   true, CreatedAt: time.Now(),
	})
}
