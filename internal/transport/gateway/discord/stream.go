package discord

import (
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/jonahgcarpenter/oswald-ai/internal/agent"
	"github.com/jonahgcarpenter/oswald-ai/internal/app/commands"
	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
	toolbrowser "github.com/jonahgcarpenter/oswald-ai/internal/tools/browser"
	execcode "github.com/jonahgcarpenter/oswald-ai/internal/tools/execute_code"
	toolpatch "github.com/jonahgcarpenter/oswald-ai/internal/tools/patch"
	toolterminal "github.com/jonahgcarpenter/oswald-ai/internal/tools/terminal"
	websearch "github.com/jonahgcarpenter/oswald-ai/internal/tools/web_search"
	writefile "github.com/jonahgcarpenter/oswald-ai/internal/tools/write_file"
	"github.com/jonahgcarpenter/oswald-ai/internal/transport/media"
)

const (
	discordStreamEditInterval     = 800 * time.Millisecond
	discordStreamPreviewDelay     = 4 * time.Second
	discordStreamPreviewInterval  = 3 * time.Second
	discordStreamCursor           = " ▉"
	discordToolArgumentValueLimit = 120
	discordToolStatusRenderLimit  = 2000
	discordWorkingStatus          = "Thinking..."
	discordSteerStatus            = "Steering the current request"
	discordWaitingStatus          = "Waiting for your reply"
)

type discordStreamEvent struct {
	chunk     *agent.StreamChunk
	response  *agent.Response
	errorText string
	result    chan error
	abort     bool
}

type discordToolStatus struct {
	name          string
	running       string
	completed     string
	failed        string
	blockPrefix   string
	blockLanguage string
	blockContent  string
	done          bool
	isError       bool
}

type discordLifecycleMessage struct {
	id          string
	lastDisplay string
}

type discordResponseStream struct {
	responder       *runtimeResponder
	events          chan discordStreamEvent
	startOnce       sync.Once
	editInterval    time.Duration
	previewDelay    time.Duration
	previewInterval time.Duration
	terminalMu      sync.Mutex
	terminal        bool
}

func newDiscordResponseStream(responder *runtimeResponder) *discordResponseStream {
	return &discordResponseStream{
		responder:       responder,
		events:          make(chan discordStreamEvent, 128),
		editInterval:    discordStreamEditInterval,
		previewDelay:    discordStreamPreviewDelay,
		previewInterval: discordStreamPreviewInterval,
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
	rest             *Gateway
	sendNonce        string
	attachmentNonce  string
	stream           *discordResponseStream
	active           strings.Builder
	progressText     string
	progressDirty    bool
	messages         []discordLifecycleMessage
	sealedCount      int
	tool             *discordToolStatus
	replyUsed        bool
	replyMessageID   string
	answerStarted    bool
	previewStartedAt time.Time
	lastPreviewAt    time.Time
	previewDisabled  bool
	nextPreviewAt    time.Time
	attachmentCount  int
	attachmentErr    error
}

func (s *discordStreamState) consume(chunk agent.StreamChunk) {
	switch chunk.Type {
	case agent.ChunkNotice:
		s.sealBoundary(discordWaitingStatus)
		s.pin(chunk.Text, chunk.Ask)
		return
	case agent.ChunkSteer:
		s.sealBoundary(discordSteerStatus)
		return
	case agent.ChunkStatus:
		if s.answerStarted || strings.TrimSpace(chunk.Text) == "" {
			return
		}
		s.tool = nil
		// Newlines survive here so rich asks (fenced code blocks) render
		// multiline. Existing single-line statuses are unaffected.
		s.setProgress(truncateDiscordText(sanitizeDiscordDisplayText(chunk.Text, true), discordToolStatusRenderLimit))
	case agent.ChunkThinking:
		if s.answerStarted || chunk.Text == "" {
			return
		}
		s.tool = nil
		s.setProgress(discordWorkingStatus)
	case agent.ChunkContent:
		if chunk.Text == "" {
			return
		}
		s.active.WriteString(chunk.Text)
		if !s.answerStarted {
			s.answerStarted = true
			s.tool = nil
			s.previewStartedAt = time.Now()
			s.lastPreviewAt = time.Time{}
			if s.activeMessageCount() == 0 {
				s.setProgress(discordWorkingStatus)
			}
		}
	case agent.ChunkToolCall:
		s.active.Reset()
		s.answerStarted = false
		s.previewStartedAt = time.Time{}
		s.lastPreviewAt = time.Time{}
		continuationCleanupErr := s.discardContinuationMessages()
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
		status := discordToolStatusFor(chunk.Tool)
		status.done = true
		status.isError = chunk.Tool.IsError
		s.tool = &status
		s.showTool()
	}
}

func (s *discordStreamState) activeMessageCount() int {
	if s.sealedCount >= len(s.messages) {
		return 0
	}
	return len(s.messages) - s.sealedCount
}

func (s *discordStreamState) sealBoundary(status string) {
	if s.activeMessageCount() > 0 {
		s.showAt(0, status)
		if err := s.discardActiveAfterFirst(); err != nil {
			s.previewDisabled = true
			s.stream.responder.gateway.log().Debug("gateway.stream.preview_failed", "discord lifecycle boundary cleanup degraded", config.F("request_id", s.stream.responder.requestID), config.F("status", "degraded"), config.ErrorField(err))
		}
		if s.sealedCount < len(s.messages) {
			if message := &s.messages[s.sealedCount]; message.lastDisplay == status {
				s.remember(message.id, status)
			}
			s.sealedCount++
		}
	}
	s.resetActiveResponse()
}

func (s *discordStreamState) resetActiveResponse() {
	s.active.Reset()
	s.answerStarted = false
	s.tool = nil
	s.progressText = ""
	s.progressDirty = false
	s.previewStartedAt = time.Time{}
	s.lastPreviewAt = time.Time{}
}

func (s *discordStreamState) setProgress(content string) {
	if strings.TrimSpace(content) == "" {
		return
	}
	s.progressText = truncateDiscordText(content, discordToolStatusRenderLimit)
	s.progressDirty = true
	if s.activeMessageCount() == 0 {
		s.flushProgress()
	}
}

func (s *discordStreamState) flushProgress() {
	if !s.progressDirty || s.progressText == "" {
		return
	}
	s.progressDirty = false
	s.showAt(0, s.progressText)
}

func (s *discordStreamState) flush() {
	if s.progressDirty {
		s.flushProgress()
	}
	if s.answerStarted {
		s.flushPreview()
	}
}

// pin sends a standalone message outside lifecycle tracking so later edits,
// finishes, and aborts never alter or remove it. Parked approval asks use this
// so the request stays in chat after the turn moves on.
func (s *discordStreamState) pin(content string, ask *agent.AskNotice) {
	content = truncateDiscordText(sanitizeDiscordDisplayText(content, true), discordToolStatusRenderLimit)
	if content == "" {
		return
	}
	r := s.stream.responder
	dg := r.gateway
	if ask != nil && ask.Expired {
		if expired, ok := dg.expireAskToken(ask.Kind, r.sessionKey); ok {
			if err := dg.clearAskMessageComponents(expired.channelID, expired.messageID); err != nil {
				dg.log().Debug("gateway.stream.preview_failed", "discord ask expiry cleanup degraded", config.F("request_id", r.requestID), config.F("status", "degraded"))
			}
		}
		ask = nil
	}
	var components []map[string]any
	token := ""
	if ask != nil {
		token = discordAskTokenID()
		components = discordAskComponents(token, ask)
		if len(components) == 0 {
			ask = nil
			token = ""
		}
	}
	id, err := s.sendWithComponents(content, components)
	if err != nil {
		s.previewDisabled = true
		dg.log().Debug("gateway.stream.preview_failed", "discord lifecycle preview degraded", config.F("request_id", r.requestID), config.F("status", "degraded"), config.ErrorField(err))
		return
	}
	if ask != nil && token != "" {
		if previous, ok := dg.expireAskToken(ask.Kind, r.sessionKey); ok {
			_ = dg.clearAskMessageComponents(previous.channelID, previous.messageID)
		}
		dg.registerAskToken(token, discordAskToken{
			kind:        ask.Kind,
			requesterID: r.authorID,
			profile:     r.profile,
			channelID:   r.channelID,
			sessionKey:  r.sessionKey,
			messageID:   id,
			choices:     append([]string(nil), ask.Choices...),
			multiSelect: ask.MultiSelect,
			expiresAt:   time.Now().Add(discordAskTokenLifetime),
		})
	}
	s.remember(id, content)
}

func (s *discordStreamState) showTool() {
	if s.answerStarted || s.tool == nil {
		return
	}
	s.setProgress(s.tool.render())
}

func (s *discordStreamState) flushPreview() {
	if !s.answerStarted || s.active.Len() == 0 {
		return
	}
	now := time.Now()
	if s.previewStartedAt.IsZero() {
		s.previewStartedAt = now
	}
	if s.stream.previewDelay > 0 && now.Sub(s.previewStartedAt) < s.stream.previewDelay {
		return
	}
	if !s.lastPreviewAt.IsZero() && s.stream.previewInterval > 0 && now.Sub(s.lastPreviewAt) < s.stream.previewInterval {
		return
	}
	if s.activeMessageCount() == 0 {
		s.setProgress(discordWorkingStatus)
		return
	}
	s.showAt(0, discordPreviewText(s.active.String()))
	s.lastPreviewAt = now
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

func (s discordToolStatus) render() string {
	status := s.running
	if s.done && s.isError {
		status = s.failed
	} else if s.done {
		status = s.completed
	}
	if s.blockContent == "" {
		return truncateDiscordText(status, discordToolStatusRenderLimit)
	}
	return renderDiscordToolBlock(status, s.blockPrefix, s.blockLanguage, s.blockContent, discordToolStatusRenderLimit)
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
		return actionToolStatus(tool.Name, "Searching the web for "+quoteToolDetail(query), completed, "Web search failed for "+quoteToolDetail(query), tool.DurationMS)
	case toolterminal.Name:
		if command, ok := rawToolStringArgument(tool.Arguments, "command"); ok && strings.TrimSpace(command) != "" {
			return blockToolStatus(tool, name, "bash", "", command)
		}
	case execcode.Name:
		if code, ok := rawToolStringArgument(tool.Arguments, "code"); ok && strings.TrimSpace(code) != "" {
			return blockToolStatus(tool, name, "python", "", code)
		}
	case toolpatch.Name:
		if prefix, diff, ok := patchToolDiff(tool.Arguments); ok {
			return blockToolStatus(tool, name, "diff", prefix, diff)
		}
	case toolbrowser.ConsoleName:
		if expression, ok := rawToolStringArgument(tool.Arguments, "expression"); ok && strings.TrimSpace(expression) != "" {
			return blockToolStatus(tool, name, "js", "", expression)
		}
	case writefile.Name:
		path, _ := rawToolStringArgument(tool.Arguments, "path")
		if content, ok := rawToolStringArgument(tool.Arguments, "content"); ok && strings.TrimSpace(content) != "" {
			return blockToolStatus(tool, name, discordLanguageForPath(path), discordPathPrefix(path), previewWriteContent(content))
		}
	}
	detail := formatMCPToolArguments(tool.Arguments)
	return actionToolStatus(tool.Name, "Running `"+name+"`"+detail, "Completed `"+name+"`"+detail, "Failed `"+name+"`"+detail, tool.DurationMS)
}

func blockToolStatus(tool *agent.ToolStreamPayload, name, language, prefix, content string) discordToolStatus {
	status := actionToolStatus(tool.Name, "Running `"+name+"`", "Completed `"+name+"`", "Failed `"+name+"`", tool.DurationMS)
	status.blockPrefix = prefix
	status.blockLanguage = language
	status.blockContent = content
	return status
}

func rawToolStringArgument(args map[string]interface{}, key string) (string, bool) {
	value, ok := args[key].(string)
	return value, ok
}

func patchToolDiff(args map[string]interface{}) (string, string, bool) {
	oldText, _ := rawToolStringArgument(args, "old_string")
	newText, _ := rawToolStringArgument(args, "new_string")
	if oldText == "" && newText == "" {
		return "", "", false
	}
	lines := make([]string, 0, 8)
	for _, line := range toolDiffLines(oldText) {
		lines = append(lines, "-"+line)
	}
	for _, line := range toolDiffLines(newText) {
		lines = append(lines, "+"+line)
	}
	if len(lines) == 0 {
		return "", "", false
	}
	path, _ := rawToolStringArgument(args, "path")
	return discordPathPrefix(path), strings.Join(lines, "\n"), true
}

func toolDiffLines(value string) []string {
	value = normalizeDiscordCode(value)
	value = strings.TrimSuffix(value, "\n")
	if value == "" {
		return nil
	}
	return strings.Split(value, "\n")
}

func discordPathPrefix(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	return "Path: `" + truncateDiscordText(sanitizeDiscordInline(value), 160) + "`"
}

func previewWriteContent(value string) string {
	const (
		maxLines = 12
		maxUnits = 600
	)
	value = normalizeDiscordCode(value)
	lines := strings.Split(value, "\n")
	truncated := false
	if len(lines) > maxLines {
		lines = lines[:maxLines]
		truncated = true
	}
	preview := strings.Join(lines, "\n")
	if discordContentLength(preview) > maxUnits {
		preview = discordTruncateRunes(preview, maxUnits)
		truncated = true
	}
	if truncated {
		preview = strings.TrimRight(preview, "\n") + "\n… [truncated]"
	}
	return preview
}

func normalizeDiscordCode(value string) string {
	value = strings.ReplaceAll(value, "\r\n", "\n")
	value = strings.ReplaceAll(value, "\r", "\n")
	return strings.TrimRight(value, "\n")
}

func sanitizeDiscordCodeBlock(value string) string {
	value = normalizeDiscordCode(value)
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, value)
}

func renderDiscordToolBlock(status, prefix, language, content string, limit int) string {
	content = sanitizeDiscordCodeBlock(content)
	if strings.TrimSpace(content) == "" {
		return truncateDiscordText(status, limit)
	}
	header := truncateDiscordText(status, limit)
	if prefix != "" {
		remainingPrefix := limit - discordContentLength(header) - 2
		if remainingPrefix < 40 {
			return header
		}
		prefix = truncateDiscordText(prefix, min(remainingPrefix, 240))
		header += "\n\n" + prefix
	}
	remaining := limit - discordContentLength(header) - 2
	if remaining < 20 {
		return header
	}
	block := renderDiscordCodeBlock(language, content, remaining)
	if block == "" {
		return header
	}
	return header + "\n\n" + block
}

func renderDiscordCodeBlock(language, content string, limit int) string {
	content = sanitizeDiscordCodeBlock(content)
	if strings.TrimSpace(content) == "" {
		return ""
	}
	fence := discordCodeFence(content)
	opening := fence + strings.TrimSpace(sanitizeDiscordInline(language)) + "\n"
	closing := "\n" + fence
	overhead := discordContentLength(opening) + discordContentLength(closing)
	if overhead+1 > limit {
		return ""
	}
	available := limit - overhead
	if discordContentLength(content) > available {
		marker := "\n… [truncated]"
		if available <= discordContentLength(marker)+1 {
			return ""
		}
		content = discordTruncateRunes(content, available-discordContentLength(marker)) + marker
	}
	return opening + content + closing
}

func discordCodeFence(content string) string {
	longest, run := 0, 0
	for _, r := range content {
		if r != '`' {
			run = 0
			continue
		}
		run++
		if run > longest {
			longest = run
		}
	}
	length := 3
	if longest >= length {
		length = longest + 1
	}
	return strings.Repeat("`", length)
}

func discordLanguageForPath(value string) string {
	switch strings.ToLower(path.Ext(strings.TrimSpace(value))) {
	case ".go":
		return "go"
	case ".py":
		return "python"
	case ".js", ".mjs", ".cjs":
		return "javascript"
	case ".ts", ".tsx":
		return "typescript"
	case ".json":
		return "json"
	case ".md":
		return "markdown"
	case ".yaml", ".yml":
		return "yaml"
	case ".toml":
		return "toml"
	case ".sh":
		return "bash"
	case ".sql":
		return "sql"
	case ".html", ".htm":
		return "html"
	case ".css":
		return "css"
	case ".xml":
		return "xml"
	case ".rs":
		return "rust"
	case ".java":
		return "java"
	case ".c", ".h":
		return "c"
	case ".cpp", ".cc", ".hpp":
		return "cpp"
	case ".rb":
		return "ruby"
	default:
		return "text"
	}
}

func actionToolStatus(name, running, completed, failed string, durationMS int64) discordToolStatus {
	return discordToolStatus{
		name:      name,
		running:   truncateDiscordText(running+"...", discordToolStatusRenderLimit),
		completed: truncateDiscordText(appendToolDuration(completed, durationMS)+".", discordToolStatusRenderLimit),
		failed:    truncateDiscordText(appendToolDuration(failed, durationMS)+".", discordToolStatusRenderLimit),
	}
}

func appendToolDuration(status string, durationMS int64) string {
	if duration := formatDiscordToolDuration(durationMS); duration != "" {
		return status + " in " + duration
	}
	return status
}

func formatDiscordToolDuration(durationMS int64) string {
	if durationMS <= 0 {
		return ""
	}
	if durationMS < 1000 {
		return fmt.Sprintf("%dms", durationMS)
	}
	seconds := float64(durationMS) / 1000
	if seconds < 10 {
		return fmt.Sprintf("%.1fs", seconds)
	}
	return fmt.Sprintf("%.0fs", seconds)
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
	return s.sendWithComponents(content, nil)
}

func (s *discordStreamState) sendWithComponents(content string, components []map[string]any) (string, error) {
	replyToID := ""
	if !s.replyUsed {
		replyToID = s.stream.responder.replyToID
	}
	if s.sendNonce == "" {
		s.sendNonce = discordNonce()
	}
	dg := s.restGateway()
	payload := map[string]any{"content": content, "nonce": s.sendNonce, "enforce_nonce": true}
	if len(components) > 0 {
		payload["components"] = components
	}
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
