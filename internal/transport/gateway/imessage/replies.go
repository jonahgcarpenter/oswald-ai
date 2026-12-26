package imessage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

const replyLookupTimeout = 5 * time.Second
const replyLookupBodyLimit = 1 << 20

var errInvalidReplyResponse = config.NewCodedError("transport_imessage_reply_invalid", "invalid reply response")

// Select the newest conversational message in the anchored thread that is
// strictly older than the incoming reply, then let the caller check authorship.
// BlueBubbles 1.9.11+ validates /api/v1/message/query where-clauses to
// simple field comparisons (no COALESCE, EXISTS, or subselects), so the
// predecessor is fetched with a safelist thread filter and selected locally.
// Server-side Sort DESC preserves raw-date order; local DateCreated (ms) plus
// ROWID only enforces the strictly-older-than-anchor bound. Thread part
// matching tolerates an omitted part on either side, since BlueBubbles and
// macOS can disagree about part metadata for the same thread. The root
// belongs to its thread even though its own thread origin is NULL.
const threadCandidateLimit = 100
const threadCandidateMaxPages = 3

// resolveReply resolves both admission and enrichment, with one bounded lookup
// lifetime. Cache entries establish direct references only, never thread order.
func (g *Gateway) resolveReply(parent context.Context, msg webhookMessage, allowPredecessor bool, requestID string) (result messageContext, found bool) {
	started := time.Now()
	ctx, cancel := context.WithTimeout(parent, replyLookupTimeout)
	defer cancel()
	status := "ok"
	phase, reasonCode := "reference", "resolved"
	cacheCount, remoteCount, directCount, predecessorCount, notFoundCount, rejectedCount, errorCount := 0, 0, 0, 0, 0, 0, 0
	reject := func(reason string) {
		status, reasonCode = "rejected", reason
		rejectedCount++
	}
	defer func() {
		outcome := "complete"
		if errors.Is(ctx.Err(), context.Canceled) {
			status, outcome, errorCount, rejectedCount = "ok", "canceled", 0, 0
			reasonCode = "canceled"
		}
		g.log().Debug("gateway.reply_lookup.complete", "resolved imessage reply context",
			config.F("request_id", requestID), config.F("status", status), config.F("outcome", outcome),
			config.F("phase", phase), config.F("reason_code", reasonCode),
			config.F("duration_ms", time.Since(started).Milliseconds()), config.F("cache_count", cacheCount),
			config.F("remote_count", remoteCount), config.F("direct_count", directCount), config.F("predecessor_count", predecessorCount),
			config.F("not_found_count", notFoundCount), config.F("rejected_count", rejectedCount), config.F("error_count", errorCount))
	}()
	chatGUID := msg.primaryChat().GUID
	// Group thread order, not a selected-bubble association, owns admission and
	// enrichment. Direct references remain available outside threaded groups.
	threaded := allowPredecessor && msg.ThreadOriginatorGUID != ""
	target := msg.replyTargetGUID()
	if threaded {
		target = msg.ThreadOriginatorGUID
	} else if msg.ReplyToGUID != "" {
		target = msg.ReplyToGUID
	}
	if ctx.Err() != nil {
		status, reasonCode, errorCount = "error", "lookup_context_done", 1
		return
	}
	if target == "" || chatGUID == "" {
		reject("missing_reference_scope")
		return
	}
	cached, cachedOK := g.lookupMessage(target)
	if cachedOK && cached.ChatGUID == chatGUID {
		cacheCount++
		if !threaded {
			directCount = 1
			if !cached.IsFromBot {
				reasonCode = "not_eligible_bot"
			}
			return cached, true
		}
	}
	lookup := func(guid string) (messageLookupData, bool) {
		remoteCount++
		data, err := g.fetchReplyMessage(ctx, guid, chatGUID)
		if err != nil {
			status, errorCount = "error", errorCount+1
			reasonCode = "lookup_failed"
			return messageLookupData{}, false
		}
		if data.GUID == "" {
			notFoundCount++
			reasonCode = "message_not_found"
			return data, false
		}
		if data.GUID != guid {
			reject("message_guid_mismatch")
			return messageLookupData{}, false
		}
		if !data.matches(guid, chatGUID) {
			reject("message_chat_mismatch")
			return messageLookupData{}, false
		}
		if data.IsSystemMessage == nil || data.IsServiceMessage == nil {
			reject("message_flags_missing")
			return messageLookupData{}, false
		}
		if !data.conversational() {
			reject("non_conversational_message")
			return messageLookupData{}, false
		}
		return data, true
	}
	data, ok := lookup(target)
	if !ok {
		return
	}
	if !threaded {
		result, found = g.replyContextFromMessage(data, chatGUID), true
		directCount = 1
		// The bot runs on a dedicated Apple ID, so a clean self-authored
		// record is bot authorship: no other device shares the ID.
		// The outbound cache stays as a fast path only; live turns are
		// admitted via the broker in-flight set in inbound instead.
		if !result.IsFromBot {
			reasonCode = "not_eligible_bot"
		}
		return
	}
	// Validate the root without treating its author as the thread's latest author.
	switch {
	case data.OriginalROWID <= 0:
		reject("root_row_missing")
		return
	case data.DateCreated == nil || *data.DateCreated <= 0:
		reject("root_date_missing")
		return
	case data.ThreadOriginatorGUID != "" && data.ThreadOriginatorGUID != data.GUID:
		reject("root_thread_mismatch")
		return
	case msg.GUID == "":
		reject("incoming_guid_missing")
		return
	}
	phase = "anchor"
	anchor, ok := lookup(msg.GUID)
	if !ok {
		return
	}
	switch {
	case anchor.OriginalROWID <= 0:
		reject("anchor_row_missing")
		return
	case anchor.DateCreated == nil || *anchor.DateCreated <= 0:
		reject("anchor_date_missing")
		return
	case anchor.IsFromMe:
		reject("anchor_self_authored")
		return
	case anchor.ThreadOriginatorGUID != msg.ThreadOriginatorGUID:
		reject("anchor_thread_mismatch")
		return
	case msg.ThreadOriginatorPart != "" && anchor.ThreadOriginatorPart != "" && anchor.ThreadOriginatorPart != msg.ThreadOriginatorPart:
		reject("anchor_part_mismatch")
		return
	}
	phase = "predecessor"
	candidates, queryCount, err := g.fetchThreadCandidates(ctx, chatGUID, target)
	remoteCount += queryCount
	if err != nil {
		status, errorCount = "error", errorCount+1
		reasonCode = "lookup_failed"
		return
	}
	// The root belongs to its thread even though its own thread origin is
	// NULL, so it trails the server-ordered candidates as the oldest member.
	p, ok := selectThreadPredecessor(candidates, data, anchor, chatGUID, target)
	if !ok {
		notFoundCount++
		reasonCode = "predecessor_not_found"
		return
	}
	switch {
	case !p.matches(p.GUID, chatGUID):
		reject("predecessor_scope_mismatch")
		return
	case !p.conversational():
		reject("predecessor_not_conversational")
		return
	case p.OriginalROWID <= 0:
		reject("predecessor_row_missing")
		return
	case p.DateCreated == nil || *p.DateCreated <= 0:
		reject("predecessor_date_missing")
		return
	case p.GUID == anchor.GUID || p.OriginalROWID == anchor.OriginalROWID || *p.DateCreated > *anchor.DateCreated || (*p.DateCreated == *anchor.DateCreated && p.OriginalROWID > anchor.OriginalROWID):
		reject("predecessor_order_mismatch")
		return
	case p.GUID != target && (p.ThreadOriginatorGUID != target || (p.ThreadOriginatorPart != "" && anchor.ThreadOriginatorPart != "" && p.ThreadOriginatorPart != anchor.ThreadOriginatorPart)):
		reject("predecessor_thread_mismatch")
		return
	}
	// Server Sort DESC already yields raw-date order; candidates arrive
	// newest-first so the first eligible entry is the predecessor.
	result, found = g.replyContextFromMessage(p, chatGUID), true
	result.IsPredecessor = true
	predecessorCount = 1
	// Same authorship rule as the direct path: the dedicated Apple ID
	// makes a clean self-authored predecessor a bot predecessor.
	if !result.IsFromBot {
		reasonCode = "not_eligible_bot"
	} else {
		reasonCode = "resolved"
	}
	return
}

func (data messageLookupData) matches(guid, chatGUID string) bool {
	if guid == "" || data.GUID != guid || chatGUID == "" {
		return false
	}
	for _, chat := range data.Chats {
		if chat.GUID == chatGUID {
			return true
		}
	}
	return false
}

func (data messageLookupData) conversational() bool {
	typ := strings.Trim(string(data.AssociatedMessageType), "\" \t\r\n")
	return data.IsSystemMessage != nil && !*data.IsSystemMessage && data.IsServiceMessage != nil && !*data.IsServiceMessage &&
		data.ItemType == 0 && (typ == "" || typ == "null" || typ == "0")
}

func (g *Gateway) fetchReplyMessage(ctx context.Context, guid, chatGUID string) (messageLookupData, error) {
	rows, err := g.queryReplyMessages(ctx, messageQueryRequest{
		ChatGUID: chatGUID, Limit: 2, With: []string{"chat", "attachment", "handle"},
		// BlueBubbles reserves :guid for its chatGuid predicate.
		Where: []messageQueryClause{{Statement: "message.guid = :reply_guid", Args: map[string]string{"reply_guid": guid}}},
	})
	if errors.Is(err, errInvalidReplyResponse) {
		return messageLookupData{}, err
	}
	if err == nil && len(rows) > 0 {
		if len(rows) != 1 {
			return messageLookupData{}, errAmbiguousReply
		}
		return rows[0], nil
	}
	if ctx.Err() != nil {
		return messageLookupData{}, ctx.Err()
	}
	endpoint, err := buildBlueBubblesMessageEndpoint(g.BlueBubblesURL, guid, g.BlueBubblesPassword)
	if err != nil {
		return messageLookupData{}, err
	}
	var response messageLookupResponse
	if err := g.replyLookupHTTP(ctx, http.MethodGet, endpoint, nil, &response); err != nil {
		return messageLookupData{}, err
	}
	if response.Error != nil {
		return messageLookupData{}, errReplyProvider
	}
	return response.Data, nil
}

func (g *Gateway) fetchThreadCandidates(ctx context.Context, chatGUID, rootGUID string) ([]messageLookupData, int, error) {
	var out []messageLookupData
	queries := 0
	for page := 0; page < threadCandidateMaxPages; page++ {
		rows, err := g.queryReplyMessages(ctx, messageQueryRequest{
			ChatGUID: chatGUID, Limit: threadCandidateLimit, Offset: page * threadCandidateLimit,
			Sort: "DESC", With: []string{"chat", "attachment", "handle"},
			Where: []messageQueryClause{{Statement: "message.thread_originator_guid = :root", Args: map[string]string{"root": rootGUID}}},
		})
		queries++
		if err != nil {
			return nil, queries, err
		}
		if len(rows) == 0 {
			break
		}
		out = append(out, rows...)
		if len(rows) < threadCandidateLimit {
			break
		}
		if ctx.Err() != nil {
			return nil, queries, ctx.Err()
		}
	}
	return out, queries, nil
}

// selectThreadPredecessor returns the first eligible candidate in
// server-newest-first order: the Chronological thread predecessor strictly
// older than the anchor. Server Sort DESC yields raw-date order, so the
// anchor's own position splits newer from older without needing raw dates
// locally; when the anchor is absent from the page set, millisecond plus
// ROWID bounds apply instead. The root qualifies by GUID even though its
// own thread origin is empty, and trails as the oldest member.
func selectThreadPredecessor(candidates []messageLookupData, root, anchor messageLookupData, chatGUID, rootGUID string) (messageLookupData, bool) {
	ordered := make([]messageLookupData, 0, len(candidates)+1)
	anchorIdx := -1
	for i, p := range candidates {
		if p.GUID != "" && p.GUID == anchor.GUID {
			anchorIdx = i
			break
		}
	}
	if anchorIdx >= 0 {
		ordered = append(ordered, candidates[anchorIdx+1:]...)
	} else {
		ordered = append(ordered, candidates...)
	}
	ordered = append(ordered, root)
	for _, p := range ordered {
		if p.GUID == anchor.GUID || p.GUID == "" {
			continue
		}
		if p.GUID != rootGUID {
			if p.ThreadOriginatorGUID != rootGUID {
				continue
			}
			if p.ThreadOriginatorPart != "" && anchor.ThreadOriginatorPart != "" && p.ThreadOriginatorPart != anchor.ThreadOriginatorPart {
				continue
			}
		}
		if !p.matches(p.GUID, chatGUID) {
			continue
		}
		if !p.conversational() {
			continue
		}
		if p.OriginalROWID <= 0 {
			continue
		}
		if p.DateCreated == nil || *p.DateCreated <= 0 {
			continue
		}
		if anchor.DateCreated == nil || *p.DateCreated > *anchor.DateCreated {
			continue
		}
		if *p.DateCreated == *anchor.DateCreated && p.OriginalROWID >= anchor.OriginalROWID {
			continue
		}
		return p, true
	}
	return messageLookupData{}, false
}

func (g *Gateway) queryReplyMessages(ctx context.Context, payload messageQueryRequest) ([]messageLookupData, error) {
	endpoint, err := buildBlueBubblesEndpoint(g.BlueBubblesURL, "/api/v1/message/query", g.BlueBubblesPassword)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	var response messageQueryResponse
	if err := g.replyLookupHTTP(ctx, http.MethodPost, endpoint, body, &response); err != nil {
		return nil, err
	}
	if response.Error != nil || len(response.Data) > payload.Limit {
		return nil, errInvalidReplyResponse
	}
	return response.Data, nil
}

func (g *Gateway) replyLookupHTTP(ctx context.Context, method, endpoint string, body []byte, result any) error {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := g.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("reply lookup HTTP status %d: %w", resp.StatusCode, errReplyStatus)
	}
	encoded, err := io.ReadAll(io.LimitReader(resp.Body, replyLookupBodyLimit+1))
	if err != nil {
		return err
	}
	if len(encoded) > replyLookupBodyLimit {
		return errInvalidReplyResponse
	}
	if err := json.Unmarshal(encoded, result); err != nil {
		return errInvalidReplyResponse
	}
	return nil
}

func (g *Gateway) replyContextFromMessage(data messageLookupData, chatGUID string) messageContext {
	// Delivery receipts are not required for authorship; group messages may
	// lack them. Explicit errors, corruption, and retraction still block admission.
	// Link-unfurl previews are not user content: keep the URL text, drop the payload.
	realAttachments := filterRealAttachments(data.Attachments, data.BalloonBundleID)
	ctx := messageContext{
		ChatGUID: chatGUID, Text: strings.TrimSpace(data.Text), Attachments: realAttachments,
		IsFromBot: data.IsFromMe && data.SendError != nil && *data.SendError == 0 && !data.IsCorrupt &&
			(data.DateRetracted == nil || *data.DateRetracted == 0) &&
			(strings.TrimSpace(data.Text) != "" || len(realAttachments) > 0),
		CreatedAt: time.Now(),
	}
	if data.IsFromMe {
		ctx.SenderID, ctx.DisplayName = "imessage:self", "Oswald"
	} else {
		ctx.SenderID = strings.TrimSpace(data.Handle.Address)
		if normalized, err := config.NormalizeGatewayIdentifier("imessage", ctx.SenderID); err == nil {
			ctx.SenderID = normalized
		}
		ctx.DisplayName = ctx.SenderID
		if ctx.DisplayName == "" {
			ctx.DisplayName = "someone"
		}
	}
	return ctx
}

// rememberInboundMessage caches inbound message context for reply reconstruction.
func (g *Gateway) rememberInboundMessage(msg webhookMessage, sessionKey, normalizedSenderID, displayName string) {
	if msg.GUID == "" {
		return
	}
	g.rememberMessage(msg.GUID, messageContext{
		SessionKey:  sessionKey,
		ChatGUID:    msg.primaryChat().GUID,
		SenderID:    normalizedSenderID,
		DisplayName: displayName,
		Text:        strings.TrimSpace(msg.Text),
		Attachments: msg.Attachments,
		IsFromBot:   false,
		CreatedAt:   time.Now(),
	})
}

// rememberBotMessage caches bot-authored message context for reply reconstruction.
func (g *Gateway) rememberBotMessage(messageGUID, sessionKey, chatGUID, senderID, text string) {
	g.rememberMessage(messageGUID, messageContext{
		SessionKey:  sessionKey,
		ChatGUID:    chatGUID,
		SenderID:    senderID,
		DisplayName: "Oswald",
		Text:        strings.TrimSpace(text),
		IsFromBot:   true,
		CreatedAt:   time.Now(),
	})
}

// rememberMessage stores reply context in the in-memory fast-path index,
// bounded by TTL plus a byte budget with oldest-first eviction.
func (g *Gateway) rememberMessage(messageGUID string, ctx messageContext) {
	if messageGUID == "" {
		return
	}
	g.messageMu.Lock()
	defer g.messageMu.Unlock()
	now := time.Now()
	g.pruneMessageIndexIfDueLocked(now)
	g.messageIndex[messageGUID] = ctx
	g.evictMessageIndexLocked()
}

// lookupMessage returns cached reply context for a prior message GUID.
func (g *Gateway) lookupMessage(messageGUID string) (messageContext, bool) {
	if messageGUID == "" {
		return messageContext{}, false
	}
	now := time.Now()
	g.messageMu.Lock()
	defer g.messageMu.Unlock()
	g.pruneMessageIndexIfDueLocked(now)
	ctx, ok := g.messageIndex[messageGUID]
	if ok && ctx.CreatedAt.Before(now.Add(-messageIndexTTL)) {
		ok = false
	}
	return ctx, ok
}

func (g *Gateway) pruneMessageIndexIfDueLocked(now time.Time) {
	if !g.messagePruneAt.IsZero() && now.Sub(g.messagePruneAt) < time.Minute {
		return
	}
	cutoff := now.Add(-messageIndexTTL)
	for guid, ctx := range g.messageIndex {
		if ctx.CreatedAt.Before(cutoff) {
			delete(g.messageIndex, guid)
		}
	}
	g.messagePruneAt = now
}

// isCachedBotMessage reports whether the outbound fast-path cache holds the
// given bot GUID in this chat. Admission no longer requires it: the bot's
// dedicated Apple ID makes a clean isFromMe record authoritative, so the
// BlueBubbles lookup is the authority and the cache only skips the round
// trip for recent sends.
func (g *Gateway) isCachedBotMessage(messageGUID, chatGUID string) bool {
	if messageGUID == "" || chatGUID == "" {
		return false
	}
	cached, ok := g.lookupMessage(messageGUID)
	return ok && cached.ChatGUID == chatGUID && cached.IsFromBot
}

// pruneMessageIndexLocked removes expired entries from the in-memory message index.
func (g *Gateway) pruneMessageIndexLocked() {
	cutoff := time.Now().Add(-messageIndexTTL)
	for guid, ctx := range g.messageIndex {
		if ctx.CreatedAt.Before(cutoff) {
			delete(g.messageIndex, guid)
		}
	}
}

// messageContextSize approximates one fast-path entry's RAM footprint from
// its stored strings. Exactness is unnecessary; the budget only needs to
// stop unbounded growth.
func messageContextSize(messageGUID string, ctx messageContext) int {
	total := len(messageGUID) + len(ctx.SessionKey) + len(ctx.ChatGUID) +
		len(ctx.SenderID) + len(ctx.DisplayName) + len(ctx.Text) + 64
	for _, attachment := range ctx.Attachments {
		total += len(attachment.GUID) + len(attachment.MimeType) +
			len(attachment.TransferName) + len(attachment.UTI) + 16
	}
	return total
}

// evictMessageIndexLocked drops oldest-first while the fast-path index
// exceeds its byte budget. The just-stored entry carries the newest
// timestamp, so it survives unless it alone exceeds the budget.
func (g *Gateway) evictMessageIndexLocked() {
	if len(g.messageIndex) == 0 {
		return
	}
	total := 0
	entries := make([]struct {
		guid string
		at   time.Time
		size int
	}, 0, len(g.messageIndex))
	for guid, ctx := range g.messageIndex {
		size := messageContextSize(guid, ctx)
		total += size
		entries = append(entries, struct {
			guid string
			at   time.Time
			size int
		}{guid: guid, at: ctx.CreatedAt, size: size})
	}
	if total <= messageIndexMaxBytes {
		return
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].at.Before(entries[j].at) })
	for _, entry := range entries {
		if total <= messageIndexMaxBytes {
			return
		}
		delete(g.messageIndex, entry.guid)
		total -= entry.size
	}
}

// replyTargetGUID returns the thread root, falling back to an explicit target.
func (m webhookMessage) replyTargetGUID() string {
	if m.ThreadOriginatorGUID != "" {
		return m.ThreadOriginatorGUID
	}
	return m.ReplyToGUID
}
