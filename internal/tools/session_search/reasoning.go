package session_search

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/jonahgcarpenter/oswald-ai/internal/session/memory"
	"github.com/jonahgcarpenter/oswald-ai/internal/tools/governance"
)

// reasoningDetail returns one bounded chunk of a stored assistant reasoning
// trace. Callers page with reasoning_offset until reasoning_has_more is false.
func reasoningDetail(ctx context.Context, ownerStore *memory.ProfileStore, peers map[string]*memory.ProfileStore, owner, liveSessionID, sessionID string, messageID int64, offset, limit int) (governance.Result, error) {
	if offset < 0 {
		return governance.Result{}, errReasoningOffset
	}
	if limit <= 0 {
		limit = defaultReasoningLimit
	}
	if limit > maxReasoningLimit {
		limit = maxReasoningLimit
	}
	matches := findSessionStores(ctx, ownerStore, peers, owner, sessionID)
	if len(matches) == 0 {
		return governance.Result{}, errSessionNotFound
	}
	target := matches[0]
	profile := target.Profile
	group := ""
	var role, reasoning string
	found := false
	if _, _, ok := parseGroupKey(target.Key); ok {
		source, groupID, ownerOnly, err := groupReadAccess(ctx, ownerStore, owner, liveSessionID, target.Key, target.Profile)
		if err != nil {
			return governance.Result{}, err
		}
		members, chatName, _, err := collectGroupMembers(ctx, ownerStore, peers, owner, liveSessionID, source, groupID, ownerOnly)
		if err != nil {
			return governance.Result{}, err
		}
		type candidate struct {
			store     *memory.ProfileStore
			profile   string
			sessionID string
		}
		candidates := make([]candidate, 0, len(members)+1)
		candidates = append(candidates, candidate{store: target.Store, profile: target.Profile, sessionID: target.SessionID})
		for _, member := range members {
			if member.profile == target.Profile && member.member.SessionID == target.SessionID {
				continue
			}
			candidates = append(candidates, candidate{store: member.store, profile: member.profile, sessionID: member.member.SessionID})
		}
		for _, candidate := range candidates {
			candidateRole, candidateReasoning, ok, err := candidate.store.MessageReasoning(ctx, candidate.profile, candidate.sessionID, messageID)
			if err != nil {
				return governance.Result{}, fmt.Errorf("session_search: %w", err)
			}
			if ok {
				profile, role, reasoning, found = candidate.profile, candidateRole, candidateReasoning, true
				break
			}
		}
		if !found {
			return governance.Result{}, errReasoningMissing
		}
		group = groupLabel(source, groupID, chatName)
	} else {
		if target.Profile != owner {
			return governance.Result{}, errGroupNotFound
		}
		if liveSessionID != "" {
			shared, err := target.Store.SharesLineage(ctx, target.Profile, liveSessionID, target.SessionID)
			if err != nil {
				return governance.Result{}, fmt.Errorf("session_search: %w", err)
			}
			if shared {
				return governance.Result{}, errReadLineage
			}
		}
		var err error
		role, reasoning, found, err = target.Store.MessageReasoning(ctx, target.Profile, target.SessionID, messageID)
		if err != nil {
			return governance.Result{}, fmt.Errorf("session_search: %w", err)
		}
		if !found || role != "assistant" || strings.TrimSpace(reasoning) == "" {
			return governance.Result{}, errReasoningMissing
		}
	}
	if role != "assistant" || strings.TrimSpace(reasoning) == "" {
		return governance.Result{}, errReasoningMissing
	}
	runes := []rune(reasoning)
	total := len(runes)
	if offset > total {
		offset = total
	}
	end := min(total, offset+limit)
	chunk := string(runes[offset:end])
	envelope := reasoningEnvelope{
		Success:             true,
		Mode:                "reasoning",
		SessionID:           sessionID,
		Profile:             profile,
		Group:               group,
		MessageID:           messageID,
		Reasoning:           chunk,
		ReasoningOffset:     offset,
		ReturnedChars:       utf8.RuneCountInString(chunk),
		ReasoningTotalChars: total,
		ReasoningHasMore:    end < total,
	}
	if envelope.ReasoningHasMore {
		envelope.NextReasoningOffset = end
	}
	content, err := marshalBounded(envelope)
	if err != nil {
		return governance.Result{}, err
	}
	return governance.Result{Content: content, Outcome: governance.OutcomeProductive}, nil
}
