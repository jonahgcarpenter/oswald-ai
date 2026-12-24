package discord

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

const discordCompletionReactionEmoji = "✅"

// addCompletionReaction adds one best-effort checkmark to a user's triggering
// message. It is never retried and never fails the already-delivered answer.
func (dg *Gateway) addCompletionReaction(channelID, messageID string) error {
	channelID = strings.TrimSpace(channelID)
	messageID = strings.TrimSpace(messageID)
	if channelID == "" || messageID == "" {
		return errReactionTarget
	}
	endpoint := fmt.Sprintf("%s/channels/%s/messages/%s/reactions/%s/@me",
		dg.apiBaseURL(), url.PathEscape(channelID), url.PathEscape(messageID), url.PathEscape(discordCompletionReactionEmoji))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, endpoint, nil)
	if err != nil {
		return fmt.Errorf("%w: %v", errReactionFailed, err)
	}
	req.Header.Set("Authorization", "Bot "+dg.Token)
	resp, err := dg.httpClient(5 * time.Second).Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", errReactionFailed, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("%w: HTTP %d", errReactionFailed, resp.StatusCode)
	}
	return nil
}

func (r *runtimeResponder) addCompletionReaction(targetMessageID string) {
	if r == nil || r.gateway == nil || strings.TrimSpace(targetMessageID) == "" {
		return
	}
	if !r.gateway.reactionOnCompleteFor(r.profile) {
		return
	}
	if err := r.gateway.addCompletionReaction(r.channelID, targetMessageID); err != nil {
		r.gateway.log().Debug("gateway.reaction.failed", "failed to add Discord completion reaction",
			config.F("request_id", r.requestID), config.F("status", "degraded"), config.ErrorField(err))
	}
}
