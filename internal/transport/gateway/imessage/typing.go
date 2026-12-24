package imessage

import (
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// defaultBackupTypingStopAfter is the delay before the precautionary typing
// DELETE after a terminal send. The BlueBubbles server is assumed to clear
// the indicator when the reply is sent; the backup only catches the stuck
// case. Tests override it per gateway via typingBackupAfter.
const defaultBackupTypingStopAfter = 2500 * time.Millisecond

// defaultTypingRenewAfter is how often an active indicator is re-posted while
// a turn is in flight. iMessage clears a typing indicator on its own after
// roughly 60s, so a long turn must renew it to stay visible until the reply
// lands. Tests override it per gateway via typingRenewAfter.
const defaultTypingRenewAfter = 25 * time.Second

// backupAfter returns the configured backup stop delay for this gateway.
func (g *Gateway) backupAfter() time.Duration {
	if g != nil && g.typingBackupAfter > 0 {
		return g.typingBackupAfter
	}
	return defaultBackupTypingStopAfter
}

// renewAfter returns the configured indicator refresh interval for this gateway.
func (g *Gateway) renewAfter() time.Duration {
	if g != nil && g.typingRenewAfter > 0 {
		return g.typingRenewAfter
	}
	return defaultTypingRenewAfter
}

// trackTypingActive records a chat with a live indicator so shutdown can
// deliberately clear it. Over-inclusion is harmless: extra DELETEs are idempotent.
func (g *Gateway) trackTypingActive(chatGUID string) {
	if chatGUID == "" {
		return
	}
	g.typingMu.Lock()
	if g.typingActive == nil {
		g.typingActive = make(map[string]struct{})
	}
	g.typingActive[chatGUID] = struct{}{}
	g.typingMu.Unlock()
}

// cancelPendingBackup drops a scheduled backup stop and any armed indicator
// refresh without sending them. A new POST for the same chat supersedes the
// previous turn's timers so back-to-back turns never flicker the indicator
// off or leave a stale refresh running.
func (g *Gateway) cancelPendingBackup(chatGUID string) {
	if chatGUID == "" {
		return
	}
	g.typingMu.Lock()
	if timer, ok := g.typingTimers[chatGUID]; ok && timer != nil {
		timer.Stop()
		delete(g.typingTimers, chatGUID)
	}
	g.stopTypingRenewLocked(chatGUID)
	g.typingMu.Unlock()
}

// stopTypingRenewLocked cancels the pending indicator refresh for a chat and
// bumps its generation so a refresh already in flight cannot re-arm itself.
// Caller holds typingMu.
func (g *Gateway) stopTypingRenewLocked(chatGUID string) {
	if g.typingRenewGen == nil {
		g.typingRenewGen = make(map[string]uint64)
	}
	g.typingRenewGen[chatGUID]++
	if timer, ok := g.typingRenew[chatGUID]; ok && timer != nil {
		timer.Stop()
		delete(g.typingRenew, chatGUID)
	}
}

// armTypingRenew schedules the first indicator refresh for a chat whose
// indicator was just started, replacing any previous schedule. iMessage
// expires a typing indicator after roughly a minute, so a turn that runs
// longer must keep re-posting it until the reply lands or the turn is
// canceled/shut down. Over-inclusion is harmless and never extends a reply.
func (g *Gateway) armTypingRenew(chatGUID, requestID string) {
	if chatGUID == "" {
		return
	}
	g.typingMu.Lock()
	defer g.typingMu.Unlock()
	if g.typingRenewGen == nil {
		g.typingRenewGen = make(map[string]uint64)
	}
	if g.typingRenew == nil {
		g.typingRenew = make(map[string]*time.Timer)
	}
	if timer, ok := g.typingRenew[chatGUID]; ok && timer != nil {
		timer.Stop()
	}
	g.typingRenewGen[chatGUID]++
	gen := g.typingRenewGen[chatGUID]
	log := g.log().With(config.F("request_id", requestID))
	g.typingRenew[chatGUID] = time.AfterFunc(g.renewAfter(), func() {
		g.renewTyping(chatGUID, gen, log)
	})
}

// renewTyping re-posts the typing indicator for a live chat and re-arms the
// next refresh. It stops silently once the generation changes (a newer turn
// or a shutdown) or the chat is no longer active (terminal send or cancel).
func (g *Gateway) renewTyping(chatGUID string, gen uint64, log *config.Logger) {
	g.typingMu.Lock()
	if g.typingRenewGen[chatGUID] != gen {
		g.typingMu.Unlock()
		return
	}
	if _, live := g.typingActive[chatGUID]; !live {
		delete(g.typingRenew, chatGUID)
		g.typingMu.Unlock()
		return
	}
	g.typingMu.Unlock()
	// A terminal send or cancel can land while this POST is in flight. Both
	// clear the chat and stop renewal, so re-check after the POST and clear
	// the freed indicator instead of leaving it to the ~60s server expiry.
	if err := g.startTyping(chatGUID, log); err != nil {
		log.Debug("gateway.typing.renew_failed", "failed to renew BlueBubbles typing indicator", config.F("status", "degraded"), config.ErrorField(err))
	}
	g.typingMu.Lock()
	_, live := g.typingActive[chatGUID]
	g.typingMu.Unlock()
	if !live {
		// The turn ended (terminal send, cancel or shutdown) while this POST
		// was in flight: clear the indicator we just renewed instead of
		// leaving it to the ~60s server expiry.
		if err := g.stopTyping(chatGUID, log); err != nil {
			log.Debug("gateway.typing.stale_renew_stop_failed", "failed to clear a typing indicator renewed after the turn ended", config.F("status", "degraded"), config.ErrorField(err))
		}
		return
	}
	g.typingMu.Lock()
	defer g.typingMu.Unlock()
	if g.typingRenewGen[chatGUID] != gen {
		// A newer turn owns the indicator and its own renewal schedule.
		return
	}
	if _, live := g.typingActive[chatGUID]; !live {
		delete(g.typingRenew, chatGUID)
		return
	}
	g.typingRenew[chatGUID] = time.AfterFunc(g.renewAfter(), func() {
		g.renewTyping(chatGUID, gen, log)
	})
}

// scheduleBackupTypingStop arms the single precautionary DELETE for a chat,
// replacing any pending one. Steer and queue follow-ups never call this —
// only the active turn's terminal send, deliberate cancel, or shutdown stops.
func (g *Gateway) scheduleBackupTypingStop(chatGUID, requestID string) {
	if chatGUID == "" {
		return
	}
	g.typingMu.Lock()
	delete(g.typingActive, chatGUID)
	g.stopTypingRenewLocked(chatGUID)
	if timer, ok := g.typingTimers[chatGUID]; ok && timer != nil {
		timer.Stop()
	}
	if g.typingTimers == nil {
		g.typingTimers = make(map[string]*time.Timer)
	}
	log := g.log().With(config.F("request_id", requestID))
	g.typingTimers[chatGUID] = time.AfterFunc(g.backupAfter(), func() {
		g.typingMu.Lock()
		delete(g.typingTimers, chatGUID)
		g.typingMu.Unlock()
		if err := g.stopTyping(chatGUID, log); err != nil {
			log.Debug("gateway.typing.backup_stop_failed", "precautionary typing delete failed", config.F("status", "degraded"), config.ErrorField(err))
			return
		}
		log.Debug("gateway.typing.backup_stop", "sent precautionary typing delete after send", config.F("status", "ok"))
	})
	g.typingMu.Unlock()
}

// stopTypingNow sends one deliberate DELETE for a chat. Used for cancels and
// shutdown, where no reply was sent so the server cannot have auto-cleared.
func (g *Gateway) stopTypingNow(chatGUID string, scoped ...*config.Logger) error {
	g.cancelPendingBackup(chatGUID)
	return g.stopTyping(chatGUID, scoped...)
}

// StopOutbound sends deliberate typing DELETEs for in-flight chats so a
// shutdown never leaves a stuck indicator. Pending backups are flushed now
// instead of firing mid-shutdown. Best-effort and never fails shutdown.
func (g *Gateway) StopOutbound() {
	g.typingMu.Lock()
	seen := make(map[string]struct{})
	var chats []string
	for guid := range g.typingActive {
		if _, dup := seen[guid]; !dup {
			seen[guid] = struct{}{}
			chats = append(chats, guid)
		}
	}
	for guid, timer := range g.typingTimers {
		if timer != nil {
			timer.Stop()
		}
		if _, dup := seen[guid]; !dup {
			seen[guid] = struct{}{}
			chats = append(chats, guid)
		}
	}
	for guid := range g.typingRenew {
		if timer := g.typingRenew[guid]; timer != nil {
			timer.Stop()
		}
		g.stopTypingRenewLocked(guid)
	}
	for guid := range g.typingActive {
		g.stopTypingRenewLocked(guid)
	}
	g.typingActive = make(map[string]struct{})
	g.typingTimers = make(map[string]*time.Timer)
	g.typingRenew = make(map[string]*time.Timer)
	g.typingMu.Unlock()
	log := g.log()
	for _, guid := range chats {
		if err := g.stopTyping(guid, log); err != nil {
			log.Debug("gateway.typing.shutdown_stop_failed", "failed to clear typing on shutdown", config.F("status", "degraded"), config.ErrorField(err))
		}
	}
	if len(chats) > 0 {
		log.Debug("gateway.typing.shutdown_stop", "cleared in-flight typing indicators on shutdown", config.F("chat_count", len(chats)))
	}
}
