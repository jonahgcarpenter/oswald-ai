package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/requestctx"
	gomcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	maxElicitationMessageRunes       = 2000
	maxElicitationFields             = 8
	maxElicitationFieldTitleRunes    = 200
	maxElicitationFieldDescRunes     = 500
	maxElicitationEnumValues         = 8
	maxElicitationChoiceRunes        = 100
	maxElicitationRenderedRunes      = 4000
	elicitationFieldTypeString       = "string"
	elicitationFieldTypeBoolean      = "boolean"
	elicitationFieldTypeInteger      = "integer"
	elicitationFieldTypeNumber       = "number"
	elicitationFieldTypeObject       = "object"
	elicitationFieldTypeArray        = "array"
	elicitationFieldRequiredModeForm = "form"
)

// ElicitationWindow bounds how long an MCP approval ask waits for the user.
var ElicitationWindow = 5 * time.Minute

// ElicitationField is one validated flat form field from a server's elicitation schema.
type ElicitationField struct {
	Name        string
	Title       string
	Description string
	Type        string
	Enum        []string
	EnumNames   []string
	Required    bool
}

// ElicitationNotice carries one parked MCP approval prompt to the transport.
type ElicitationNotice struct {
	Server      string
	Tool        string
	Message     string
	Field       *ElicitationField
	FieldIndex  int
	FieldCount  int
	MinutesLeft int
	Expired     bool
}

// ElicitationNotifier displays a parked MCP approval prompt while the tool call blocks.
type ElicitationNotifier func(notice ElicitationNotice) error

type elicitationNotifierKey struct{}

// WithElicitationNotifier attaches the MCP approval ask reporter to the request.
func WithElicitationNotifier(ctx context.Context, fn ElicitationNotifier) context.Context {
	return context.WithValue(ctx, elicitationNotifierKey{}, fn)
}

// ElicitationNotifierFromContext returns the MCP approval ask reporter, if any.
func ElicitationNotifierFromContext(ctx context.Context) ElicitationNotifier {
	fn, _ := ctx.Value(elicitationNotifierKey{}).(ElicitationNotifier)
	return fn
}

// ElicitationAnswer carries one free-text or button-letter user reply.
type ElicitationAnswer struct {
	Text string
}

// ElicitationPending is one parked MCP approval ask awaiting the user's reply.
type ElicitationPending struct {
	RequestID  string
	Profile    string
	SessionKey string
	Server     string
	Tool       string
	Fields     []ElicitationField
	Answer     chan ElicitationAnswer
	Created    time.Time
	Expires    time.Time
}

func elicitationKey(profile, session string) string {
	return strings.TrimSpace(profile) + "\x00" + strings.TrimSpace(session)
}

var (
	elicitationMu      sync.Mutex
	elicitationPending = make(map[string]*ElicitationPending)
)

// RequestElicitation parks one single-flight approval ask per conversation.
func RequestElicitation(p ElicitationPending) bool {
	key := elicitationKey(p.Profile, p.SessionKey)
	if key == "\x00" {
		return false
	}
	now := time.Now()
	elicitationMu.Lock()
	defer elicitationMu.Unlock()
	if existing, ok := elicitationPending[key]; ok && now.Before(existing.Expires) {
		return false
	}
	p.Created = now
	p.Expires = now.Add(ElicitationWindow)
	copy := p
	elicitationPending[key] = &copy
	return true
}

// HasElicitation reports whether an unexpired approval ask owns this conversation.
func HasElicitation(profile, session string) bool {
	elicitationMu.Lock()
	defer elicitationMu.Unlock()
	existing, ok := elicitationPending[elicitationKey(profile, session)]
	if !ok {
		return false
	}
	if !time.Now().Before(existing.Expires) {
		delete(elicitationPending, elicitationKey(profile, session))
		return false
	}
	return true
}

// FulfillElicitation delivers a user's reply to the parked approval ask.
// False means nothing is waiting or the ask expired; a late reply never
// starts a new turn or fulfills a later ask.
func FulfillElicitation(profile, session, text string) bool {
	key := elicitationKey(profile, session)
	elicitationMu.Lock()
	defer elicitationMu.Unlock()
	existing, ok := elicitationPending[key]
	if !ok {
		return false
	}
	if !time.Now().Before(existing.Expires) {
		delete(elicitationPending, key)
		return false
	}
	select {
	case existing.Answer <- ElicitationAnswer{Text: text}:
	default:
	}
	return true
}

// TakeElicitation consumes the pending ask, if any.
func TakeElicitation(profile, session string) (ElicitationPending, bool) {
	key := elicitationKey(profile, session)
	elicitationMu.Lock()
	defer elicitationMu.Unlock()
	existing, ok := elicitationPending[key]
	if !ok {
		return ElicitationPending{}, false
	}
	delete(elicitationPending, key)
	return *existing, true
}

// DenyElicitationSession drops a pending ask and unblocks its waiter as canceled.
func DenyElicitationSession(profile, session string) bool {
	key := elicitationKey(profile, session)
	elicitationMu.Lock()
	defer elicitationMu.Unlock()
	existing, ok := elicitationPending[key]
	if !ok {
		return false
	}
	delete(elicitationPending, key)
	close(existing.Answer)
	return true
}

// ResetElicitations clears all pending asks. Tests only.
func ResetElicitations() {
	elicitationMu.Lock()
	defer elicitationMu.Unlock()
	for _, existing := range elicitationPending {
		close(existing.Answer)
	}
	elicitationPending = make(map[string]*ElicitationPending)
}

func isInteractiveGateway(gateway string) bool {
	switch strings.ToLower(strings.TrimSpace(gateway)) {
	case "discord", "imessage":
		return true
	default:
		return false
	}
}

// RenderElicitationNotice renders the server message and requested field
// bounds as plain text for transports without rich approval controls.
func RenderElicitationNotice(notice ElicitationNotice) string {
	if notice.Expired {
		return "The approval request expired without a decision; the action was not performed."
	}
	var sb strings.Builder
	if notice.FieldIndex == 0 && strings.TrimSpace(notice.Message) != "" {
		sb.WriteString(strings.TrimSpace(notice.Message))
		sb.WriteString("\n\n")
	}
	if notice.Server != "" || notice.Tool != "" {
		target := strings.TrimSpace(notice.Server)
		if strings.TrimSpace(notice.Tool) != "" {
			if target != "" {
				target += " / "
			}
			target += strings.TrimSpace(notice.Tool)
		}
		sb.WriteString("Approval needed for " + target + ":\n\n")
	}
	if notice.Field != nil {
		prefix := ""
		if notice.FieldCount > 1 {
			prefix = fmt.Sprintf("(%d/%d) ", notice.FieldIndex+1, notice.FieldCount)
		}
		title := strings.TrimSpace(notice.Field.Title)
		if title == "" {
			title = notice.Field.Name
		}
		sb.WriteString(prefix + title)
		if desc := strings.TrimSpace(notice.Field.Description); desc != "" {
			sb.WriteString("\n" + desc)
		}
		labels := elicitationChoiceLabels(*notice.Field)
		for i, label := range labels {
			fmt.Fprintf(&sb, "\n   %c. %s", 'A'+i, label)
		}
		if len(labels) > 0 {
			sb.WriteString("\n\nReply with the letter, or cancel.")
		} else {
			sb.WriteString("\n\nReply with your answer, or cancel.")
		}
	}
	if notice.MinutesLeft > 1 {
		fmt.Fprintf(&sb, "\nYou have %d minutes.", notice.MinutesLeft)
	} else if sb.Len() > 0 {
		sb.WriteString("\nYou have about a minute left.")
	}
	rendered := sb.String()
	if runes := []rune(rendered); len(runes) > maxElicitationRenderedRunes {
		rendered = string(runes[:maxElicitationRenderedRunes]) + "\u2026"
	}
	return rendered
}

// ElicitationChoiceLabels returns the display labels for a field's choices.
func ElicitationChoiceLabels(field ElicitationField) []string {
	return elicitationChoiceLabels(field)
}

func elicitationChoiceLabels(field ElicitationField) []string {
	if len(field.Enum) > 0 {
		if len(field.EnumNames) == len(field.Enum) {
			return append([]string(nil), field.EnumNames...)
		}
		return append([]string(nil), field.Enum...)
	}
	if field.Type == elicitationFieldTypeBoolean {
		return []string{"Yes", "No"}
	}
	return nil
}

func parseElicitationForm(params *gomcp.ElicitParams) (ElicitationRequest, error) {
	if params == nil {
		return ElicitationRequest{}, errReqProtocol
	}
	mode := strings.TrimSpace(params.Mode)
	if mode == "" {
		mode = elicitationFieldRequiredModeForm
	}
	if mode != elicitationFieldRequiredModeForm || strings.TrimSpace(params.URL) != "" || strings.TrimSpace(params.ElicitationID) != "" {
		return ElicitationRequest{}, errReqApprovalUnsupported
	}
	message := strings.TrimSpace(params.Message)
	if message == "" || !utf8.ValidString(message) || utf8.RuneCountInString(message) > maxElicitationMessageRunes {
		return ElicitationRequest{}, errReqProtocol
	}
	properties, required, err := parseElicitationSchema(params.RequestedSchema)
	if err != nil {
		return ElicitationRequest{}, err
	}
	nameList := make([]string, 0, len(properties))
	for name := range properties {
		nameList = append(nameList, name)
	}
	sort.Strings(nameList)
	if len(nameList) == 0 || len(nameList) > maxElicitationFields {
		return ElicitationRequest{}, errReqApprovalUnsupported
	}
	fields := make([]ElicitationField, 0, len(nameList))
	for _, name := range nameList {
		raw := properties[name]
		field, err := normalizeElicitationField(name, raw, required[name])
		if err != nil {
			return ElicitationRequest{}, err
		}
		fields = append(fields, field)
	}
	return ElicitationRequest{Message: message, Fields: fields}, nil
}

type rawElicitationProperty struct {
	Type        any      `json:"type"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Enum        []string `json:"enum"`
	EnumNames   []string `json:"enumNames"`
}

func parseElicitationSchema(raw any) (map[string]rawElicitationProperty, map[string]bool, error) {
	if raw == nil {
		return nil, nil, errReqProtocol
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, nil, errReqProtocol
	}
	var schema struct {
		Type       any                               `json:"type"`
		Properties map[string]rawElicitationProperty `json:"properties"`
		Required   []string                          `json:"required"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		return nil, nil, errReqProtocol
	}
	if schemaType(schema.Type) != elicitationFieldTypeObject {
		return nil, nil, errReqProtocol
	}
	required := make(map[string]bool, len(schema.Required))
	for _, name := range schema.Required {
		required[name] = true
	}
	return schema.Properties, required, nil
}

func normalizeElicitationField(name string, raw rawElicitationProperty, required bool) (ElicitationField, error) {
	if err := validateProviderIdentifier(name); err != nil {
		return ElicitationField{}, errReqProtocol
	}
	fieldType := schemaType(raw.Type)
	if fieldType == "" {
		fieldType = elicitationFieldTypeString
	}
	switch fieldType {
	case elicitationFieldTypeString, elicitationFieldTypeBoolean, elicitationFieldTypeInteger, elicitationFieldTypeNumber:
	case elicitationFieldTypeObject, elicitationFieldTypeArray:
		return ElicitationField{}, errReqApprovalUnsupported
	default:
		return ElicitationField{}, errReqProtocol
	}
	title := normalizeElicitationText(raw.Title, maxElicitationFieldTitleRunes)
	description := normalizeElicitationText(raw.Description, maxElicitationFieldDescRunes)
	if title == "" {
		title = name
	}
	field := ElicitationField{Name: name, Title: title, Description: description, Type: fieldType, Required: required}
	if len(raw.Enum) > 0 {
		if fieldType != elicitationFieldTypeString || len(raw.Enum) > maxElicitationEnumValues {
			return ElicitationField{}, errReqApprovalUnsupported
		}
		enum := make([]string, 0, len(raw.Enum))
		for _, value := range raw.Enum {
			if value == "" || !utf8.ValidString(value) || utf8.RuneCountInString(value) > maxElicitationChoiceRunes {
				return ElicitationField{}, errReqProtocol
			}
			enum = append(enum, value)
		}
		field.Enum = enum
		if len(raw.EnumNames) == len(enum) {
			names := make([]string, 0, len(raw.EnumNames))
			for _, label := range raw.EnumNames {
				if label == "" || !utf8.ValidString(label) || utf8.RuneCountInString(label) > maxElicitationChoiceRunes {
					return ElicitationField{}, errReqProtocol
				}
				names = append(names, label)
			}
			field.EnumNames = names
		}
	}
	return field, nil
}

func normalizeElicitationText(value string, maxRunes int) string {
	value = strings.TrimSpace(value)
	if value == "" || !utf8.ValidString(value) || utf8.RuneCountInString(value) > maxRunes {
		return ""
	}
	return value
}

type elicitationParseResult struct {
	Action string
	Value  any
	Skip   bool
}

func parseElicitationReply(field ElicitationField, text string) (elicitationParseResult, bool) {
	raw := strings.TrimSpace(text)
	if raw == "" {
		return elicitationParseResult{}, false
	}
	lower := strings.ToLower(raw)
	if len(field.Enum) > 0 {
		labels := elicitationChoiceLabels(field)
		for i, value := range field.Enum {
			letter := string(rune('A' + i))
			if strings.EqualFold(raw, letter) || strings.EqualFold(raw, value) || (i < len(labels) && strings.EqualFold(raw, labels[i])) {
				return elicitationParseResult{Action: "accept", Value: value}, true
			}
		}
		if lower == "cancel" {
			return elicitationParseResult{Action: "cancel"}, true
		}
		if lower == "decline" {
			return elicitationParseResult{Action: "decline"}, true
		}
		return elicitationParseResult{}, false
	}
	if field.Type == elicitationFieldTypeBoolean {
		for i, label := range elicitationChoiceLabels(field) {
			letter := string(rune('A' + i))
			if strings.EqualFold(raw, letter) || strings.EqualFold(raw, label) {
				if i == 0 {
					return elicitationParseResult{Action: "accept", Value: true}, true
				}
				return elicitationParseResult{Action: "accept", Value: false}, true
			}
		}
		switch lower {
		case "y", "yes", "true":
			return elicitationParseResult{Action: "accept", Value: true}, true
		case "n", "no", "false":
			return elicitationParseResult{Action: "accept", Value: false}, true
		case "cancel":
			return elicitationParseResult{Action: "cancel"}, true
		case "decline":
			return elicitationParseResult{Action: "decline"}, true
		default:
			return elicitationParseResult{}, false
		}
	}
	switch lower {
	case "cancel":
		return elicitationParseResult{Action: "cancel"}, true
	case "decline":
		return elicitationParseResult{Action: "decline"}, true
	case "skip":
		if !field.Required {
			return elicitationParseResult{Action: "accept", Skip: true}, true
		}
		return elicitationParseResult{}, false
	}
	switch field.Type {
	case elicitationFieldTypeInteger:
		if value, err := strconv.ParseInt(raw, 10, 64); err == nil {
			return elicitationParseResult{Action: "accept", Value: value}, true
		}
	case elicitationFieldTypeNumber:
		if value, err := strconv.ParseFloat(raw, 64); err == nil {
			return elicitationParseResult{Action: "accept", Value: value}, true
		}
	default:
		if utf8.ValidString(raw) && utf8.RuneCountInString(raw) <= maxElicitationMessageRunes {
			return elicitationParseResult{Action: "accept", Value: raw}, true
		}
	}
	return elicitationParseResult{}, false
}

type elicitationTarget struct {
	Server string
	Tool   string
}

type elicitationTargetKey struct{}

func withElicitationTarget(ctx context.Context, server, tool string) context.Context {
	return context.WithValue(ctx, elicitationTargetKey{}, elicitationTarget{Server: server, Tool: tool})
}

func elicitationTargetFromContext(ctx context.Context) elicitationTarget {
	target, _ := ctx.Value(elicitationTargetKey{}).(elicitationTarget)
	return target
}

// elicitationCall is one active tool call's execution context. It lets a
// classic server-initiated elicitation request resolve the request context
// only when a single call is active, and preserves a local failure reason for
// the tool result even when the protocol wraps the handler error.
type elicitationCall struct {
	ctx context.Context
	mu  sync.Mutex
	err error
}

func (c *elicitationCall) recordFailure(err error) {
	if c == nil || err == nil {
		return
	}
	c.mu.Lock()
	if c.err == nil {
		c.err = err
	}
	c.mu.Unlock()
}

func (c *elicitationCall) failure() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

type elicitationCallKey struct{}

// elicitationRuntime owns the active-call registry for one MCP session.
type elicitationRuntime struct {
	mu     sync.Mutex
	nextID uint64
	active map[uint64]*elicitationCall
}

func newElicitationRuntime() *elicitationRuntime {
	return &elicitationRuntime{active: make(map[uint64]*elicitationCall)}
}

func (r *elicitationRuntime) begin(ctx context.Context, server, tool string) (context.Context, *elicitationCall, func()) {
	if r == nil {
		call := &elicitationCall{ctx: ctx}
		callCtx := context.WithValue(withElicitationTarget(ctx, server, tool), elicitationCallKey{}, call)
		return callCtx, call, func() {}
	}
	r.mu.Lock()
	r.nextID++
	id := r.nextID
	if r.active == nil {
		r.active = make(map[uint64]*elicitationCall)
	}
	call := &elicitationCall{ctx: ctx}
	r.active[id] = call
	r.mu.Unlock()
	callCtx := context.WithValue(context.WithValue(withElicitationTarget(ctx, server, tool), elicitationCallKey{}, call), elicitationRuntimeKey{}, r)
	return callCtx, call, func() {
		r.mu.Lock()
		delete(r.active, id)
		r.mu.Unlock()
	}
}

func (r *elicitationRuntime) onlyActive() *elicitationCall {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.active) != 1 {
		return nil
	}
	for _, call := range r.active {
		return call
	}
	return nil
}

type elicitationRuntimeKey struct{}

func elicitationRuntimeFromContext(ctx context.Context) *elicitationRuntime {
	runtime, _ := ctx.Value(elicitationRuntimeKey{}).(*elicitationRuntime)
	return runtime
}

func elicitationCallFromContext(ctx context.Context) *elicitationCall {
	call, _ := ctx.Value(elicitationCallKey{}).(*elicitationCall)
	return call
}

// newMCPClient creates a client with form elicitation capability and handler.
// The SDK injects the capability into the initialize handshake and, on the
// stateless protocol, into every tools/list and tools/call request; it also
// drives the multi-round-trip retry with requestState and inputResponses.
func newMCPClient(runtime *elicitationRuntime) *gomcp.Client {
	return gomcp.NewClient(&gomcp.Implementation{Name: "oswald-ai", Version: "1.0.0"}, &gomcp.ClientOptions{
		Capabilities: &gomcp.ClientCapabilities{
			Elicitation: &gomcp.ElicitationCapabilities{Form: &gomcp.FormElicitationCapabilities{}},
		},
		ElicitationHandler: func(ctx context.Context, req *gomcp.ElicitRequest) (*gomcp.ElicitResult, error) {
			return handleElicitationAsk(ctx, req, runtime)
		},
	})
}

func handleElicitationAsk(ctx context.Context, req *gomcp.ElicitRequest, runtime *elicitationRuntime) (*gomcp.ElicitResult, error) {
	call := elicitationCallFromContext(ctx)
	if call == nil && runtime != nil {
		call = runtime.onlyActive()
		if call == nil {
			return nil, errReqApprovalUnsupported
		}
		ctx = call.ctx
	}
	fail := func(err error) (*gomcp.ElicitResult, error) {
		call.recordFailure(err)
		return nil, err
	}
	if req == nil || req.Params == nil {
		return fail(errReqProtocol)
	}
	principal, ok := requestctx.PrincipalFromContext(ctx)
	if !ok || !principal.Authenticated() || !isInteractiveGateway(principal.Gateway) {
		return fail(errReqApprovalUnsupported)
	}
	notifier := ElicitationNotifierFromContext(ctx)
	if notifier == nil {
		return fail(errReqApprovalUnsupported)
	}
	parsed, err := parseElicitationForm(req.Params)
	if err != nil {
		return fail(err)
	}
	meta := requestctx.MetadataFromContext(ctx)
	session := strings.TrimSpace(meta.SessionID)
	if session == "" {
		session = strings.TrimSpace(meta.RequestID)
	}
	target := elicitationTargetFromContext(ctx)
	answer := make(chan ElicitationAnswer, 1)
	pending := ElicitationPending{
		RequestID:  meta.RequestID,
		Profile:    principal.CanonicalUserID,
		SessionKey: session,
		Server:     target.Server,
		Tool:       target.Tool,
		Fields:     parsed.Fields,
		Answer:     answer,
	}
	if !RequestElicitation(pending) {
		return fail(errReqApprovalPending)
	}
	defer func() { _, _ = TakeElicitation(principal.CanonicalUserID, session) }()
	deadline := time.Now().Add(ElicitationWindow)
	content := make(map[string]any, len(parsed.Fields))
	for i := range parsed.Fields {
		field := parsed.Fields[i]
		notice := ElicitationNotice{
			Server:     target.Server,
			Tool:       target.Tool,
			Message:    parsed.Message,
			Field:      &field,
			FieldIndex: i,
			FieldCount: len(parsed.Fields),
		}
		for {
			if !time.Now().Before(deadline) {
				_ = notifier(ElicitationNotice{Server: target.Server, Tool: target.Tool, Expired: true})
				return fail(errReqApprovalTimeout)
			}
			notice.MinutesLeft = elicitationMinutesLeft(deadline)
			if err := notifier(notice); err != nil {
				return fail(errReqApprovalUnsupported)
			}
			answerText, err := waitElicitationAnswer(ctx, answer, deadline)
			if err != nil {
				if errors.Is(err, errReqApprovalTimeout) {
					_ = notifier(ElicitationNotice{Server: target.Server, Tool: target.Tool, Expired: true})
				}
				return fail(err)
			}
			result, ok := parseElicitationReply(field, answerText)
			if !ok {
				continue
			}
			if result.Action != "accept" {
				return &gomcp.ElicitResult{Action: result.Action}, nil
			}
			if !result.Skip {
				content[field.Name] = result.Value
			}
			break
		}
	}
	return &gomcp.ElicitResult{Action: "accept", Content: content}, nil
}

func elicitationMinutesLeft(deadline time.Time) int {
	remaining := time.Until(deadline)
	if remaining <= time.Minute {
		return 1
	}
	return int(remaining.Minutes())
}

func waitElicitationAnswer(ctx context.Context, answer <-chan ElicitationAnswer, deadline time.Time) (string, error) {
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return "", errReqApprovalTimeout
	}
	timer := time.NewTimer(remaining)
	defer timer.Stop()
	select {
	case reply, ok := <-answer:
		if !ok {
			return "", errReqApprovalCanceled
		}
		return reply.Text, nil
	case <-timer.C:
		select {
		case reply, ok := <-answer:
			if ok {
				return reply.Text, nil
			}
			return "", errReqApprovalCanceled
		default:
		}
		return "", errReqApprovalTimeout
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// ElicitationRequest is the parsed server approval prompt.
type ElicitationRequest struct {
	Message string
	Fields  []ElicitationField
}
