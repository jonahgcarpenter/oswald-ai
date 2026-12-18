package memory

import (
	"context"
	"testing"
	"time"
)

func sessionIDForGeneration(t *testing.T, s *ProfileStore, key string, generation int) string {
	t.Helper()
	var id string
	if err := s.db.SQL().QueryRowContext(context.Background(), `SELECT id FROM sessions WHERE profile_name=? AND session_key=? AND json_extract(origin_json,'$.generation')=?`, s.profile, key, generation).Scan(&id); err != nil {
		t.Fatalf("session id for generation %d: %v", generation, err)
	}
	return id
}

func TestSessionRetentionSplitsInactivityFromPrune(t *testing.T) {
	s, _ := newProfileStateFixture(t)
	ctx := context.Background()
	key := "discord:dm:123"
	now := time.Unix(1_800_000_000, 0).UTC()
	s.now = func() time.Time { return now }
	s.SetSessionRetention(12*time.Hour, 14*24*time.Hour)

	session, err := s.ResolveSessionContext(ctx, "alice", key, time.Hour)
	if err != nil || !session.IsNewSession || session.Generation != 1 {
		t.Fatalf("first session = %+v err=%v", session, err)
	}
	var ttlSeconds float64
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT json_extract(origin_json,'$.ttl_seconds') FROM sessions WHERE session_key=?`, key).Scan(&ttlSeconds); err != nil || ttlSeconds != (12*time.Hour).Seconds() {
		t.Fatalf("origin ttl = %v err=%v, want configured 12h", ttlSeconds, err)
	}
	first := appendProfileExchange(t, s, session.Generation, "first")
	if err := s.MarkSessionTurnDelivered(ctx, "alice", first.ID); err != nil {
		t.Fatal(err)
	}

	// Activity before 12h refreshes the sliding window, so a session can span days.
	now = now.Add(11 * time.Hour)
	refreshed, err := s.ResolveSessionContext(ctx, "alice", key, time.Hour)
	if err != nil || refreshed.IsNewSession || refreshed.Generation != 1 || !refreshed.StartedAt.Equal(session.StartedAt) {
		t.Fatalf("11h refresh = %+v err=%v", refreshed, err)
	}
	second := appendProfileExchange(t, s, refreshed.Generation, "second")
	if err := s.MarkSessionTurnDelivered(ctx, "alice", second.ID); err != nil {
		t.Fatal(err)
	}
	now = now.Add(11 * time.Hour)
	refreshed, err = s.ResolveSessionContext(ctx, "alice", key, time.Hour)
	if err != nil || refreshed.IsNewSession || refreshed.Generation != 1 {
		t.Fatalf("22h sliding session = %+v err=%v", refreshed, err)
	}

	// After 12h idle the session ends, but its messages are retained.
	now = now.Add(13 * time.Hour)
	endedAt := now
	if err := s.SweepProfile(ctx); err != nil {
		t.Fatal(err)
	}
	oldID := sessionIDForGeneration(t, s, key, 1)
	var reason string
	var finalized int
	var ended float64
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT ended_at,end_reason,expiry_finalized FROM sessions WHERE id=?`, oldID).Scan(&ended, &reason, &finalized); err != nil {
		t.Fatal(err)
	}
	if reason != "expired" || finalized != 1 || secondsToTime(ended).Sub(endedAt).Abs() > time.Second {
		t.Fatalf("expired session ended=%v reason=%q finalized=%d", secondsToTime(ended), reason, finalized)
	}
	var messages int
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM messages WHERE session_id=?`, oldID).Scan(&messages); err != nil || messages != 4 {
		t.Fatalf("expired session messages = %d err=%v, want 4 retained", messages, err)
	}

	// The next message opens a fresh generation while the prior transcript stays.
	next, err := s.ResolveSessionContext(ctx, "alice", key, time.Hour)
	if err != nil || !next.IsNewSession || next.Generation != 2 {
		t.Fatalf("resolved after expiry = %+v err=%v", next, err)
	}

	// The ended session stays prunable only after ended_at + retention.
	now = endedAt.Add(14*24*time.Hour - time.Hour)
	if err := s.SweepProfile(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM messages WHERE session_id=?`, oldID).Scan(&messages); err != nil || messages != 4 {
		t.Fatalf("messages pruned before retention = %d err=%v", messages, err)
	}
	now = endedAt.Add(14*24*time.Hour + time.Hour)
	if err := s.SweepProfile(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM messages WHERE session_id=?`, oldID).Scan(&messages); err != nil || messages != 0 {
		t.Fatalf("messages kept after retention = %d err=%v", messages, err)
	}
	var sessions int
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions WHERE id=?`, oldID).Scan(&sessions); err != nil || sessions != 0 {
		t.Fatalf("ended session kept after retention = %d err=%v", sessions, err)
	}
}

func TestActiveSessionOutlivesPruneAgeWhileRefreshed(t *testing.T) {
	s, _ := newProfileStateFixture(t)
	ctx := context.Background()
	key := "discord:dm:123"
	now := time.Unix(1_800_000_000, 0).UTC()
	s.now = func() time.Time { return now }
	s.SetSessionRetention(12*time.Hour, 14*24*time.Hour)
	session, err := s.ResolveSessionContext(ctx, "alice", key, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	turn := appendProfileExchange(t, s, session.Generation, "long-lived")
	if err := s.MarkSessionTurnDelivered(ctx, "alice", turn.ID); err != nil {
		t.Fatal(err)
	}
	// 30 days of activity, never idle for 12h: the sliding session survives even
	// though its age exceeds the 14-day ended-session prune window.
	for hourBlocks := 1; hourBlocks <= 72; hourBlocks++ {
		now = now.Add(10 * time.Hour)
		resolved, err := s.ResolveSessionContext(ctx, "alice", key, time.Hour)
		if err != nil || resolved.IsNewSession || resolved.Generation != session.Generation {
			t.Fatalf("block %d resolved = %+v err=%v", hourBlocks, resolved, err)
		}
		if hourBlocks == 48 {
			if err := s.SweepProfile(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := s.SweepProfile(ctx); err != nil {
		t.Fatal(err)
	}
	var active, ended, messages int
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FILTER (WHERE ended_at IS NULL),COUNT(*) FILTER (WHERE ended_at IS NOT NULL) FROM sessions`).Scan(&active, &ended); err != nil {
		t.Fatal(err)
	}
	if active != 1 || ended != 0 {
		t.Fatalf("active=%d ended=%d, want one live session", active, ended)
	}
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM messages`).Scan(&messages); err != nil || messages != 2 {
		t.Fatalf("active session messages = %d err=%v, want 2", messages, err)
	}
}

func TestSessionPruneRemovesSessionDataAndReparentsChildren(t *testing.T) {
	s, _ := newProfileStateFixture(t)
	ctx := context.Background()
	key := "discord:dm:123"
	now := time.Unix(1_800_000_000, 0).UTC()
	s.now = func() time.Time { return now }
	s.SetSessionRetention(12*time.Hour, 14*24*time.Hour)

	if _, err := s.ResolveSessionContext(ctx, "alice", key, time.Hour); err != nil {
		t.Fatal(err)
	}
	first := appendProfileExchange(t, s, 1, "first session")
	if err := s.MarkSessionTurnDelivered(ctx, "alice", first.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.BindSessionFileMemory(ctx, "alice", key, 1, "old user", "old memory"); err != nil {
		t.Fatal(err)
	}
	aID := sessionIDForGeneration(t, s, key, 1)
	for _, keyName := range []string{snapshotKey(aID), profileSummaryKey(aID), "oswald:v1:compression:" + aID + ":1:1:v1", "oswald:v1:campaign:" + aID + ":1"} {
		if _, err := s.db.SQL().ExecContext(ctx, `INSERT OR REPLACE INTO state_meta(key,value) VALUES(?,'{}')`, keyName); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.SQL().ExecContext(ctx, `INSERT INTO compression_locks(session_id,holder,acquired_at,expires_at) VALUES(?,'test',?,?)`, aID, now.Unix(), now.Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.SQL().ExecContext(ctx, `INSERT INTO session_model_usage(session_id,model) VALUES(?,'example/model')`, aID); err != nil {
		t.Fatal(err)
	}
	aEndedAt := now
	if err := s.NewSessionContext(ctx, "alice", key); err != nil {
		t.Fatal(err)
	}

	now = now.Add(5 * 24 * time.Hour)
	if _, err := s.ResolveSessionContext(ctx, "alice", key, time.Hour); err != nil {
		t.Fatal(err)
	}
	second := appendProfileExchange(t, s, 2, "second session")
	if err := s.MarkSessionTurnDelivered(ctx, "alice", second.ID); err != nil {
		t.Fatal(err)
	}
	bID := sessionIDForGeneration(t, s, key, 2)
	if _, err := s.db.SQL().ExecContext(ctx, `INSERT OR REPLACE INTO state_meta(key,value) VALUES(?,'{}')`, snapshotKey(bID)); err != nil {
		t.Fatal(err)
	}
	bEndedAt := now
	if err := s.NewSessionContext(ctx, "alice", key); err != nil {
		t.Fatal(err)
	}

	now = now.Add(24 * time.Hour)
	if _, err := s.ResolveSessionContext(ctx, "alice", key, time.Hour); err != nil {
		t.Fatal(err)
	}
	cID := sessionIDForGeneration(t, s, key, 3)

	// Prune only A; B is still within retention and C is active, so both survive
	// and B is reparented to A's (empty) parent.
	now = aEndedAt.Add(14*24*time.Hour + time.Hour)
	if err := s.SweepProfile(ctx); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions WHERE id=?`, aID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("A not pruned: count=%d err=%v", count, err)
	}
	var parent string
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT COALESCE(parent_session_id,'') FROM sessions WHERE id=?`, bID).Scan(&parent); err != nil || parent != "" {
		t.Fatalf("B parent = %q err=%v, want reparented to root", parent, err)
	}
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT COALESCE(parent_session_id,'') FROM sessions WHERE id=?`, cID).Scan(&parent); err != nil || parent != bID {
		t.Fatalf("C parent = %q err=%v, want B", parent, err)
	}
	var messages, metadata, locks, usage int
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM messages WHERE session_id=?`, aID).Scan(&messages); err != nil || messages != 0 {
		t.Fatalf("A messages = %d err=%v", messages, err)
	}
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM state_meta WHERE key IN (?,?,?,?)`, snapshotKey(aID), profileSummaryKey(aID), "oswald:v1:compression:"+aID+":1:1:v1", "oswald:v1:campaign:"+aID+":1").Scan(&metadata); err != nil || metadata != 0 {
		t.Fatalf("A metadata = %d err=%v", metadata, err)
	}
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM state_meta WHERE substr(key,1,?)=?`, len("oswald:v1:turn:"+aID+":"), "oswald:v1:turn:"+aID+":").Scan(&metadata); err != nil || metadata != 0 {
		t.Fatalf("A turn metadata = %d err=%v", metadata, err)
	}
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM compression_locks WHERE session_id=?`, aID).Scan(&locks); err != nil || locks != 0 {
		t.Fatalf("A locks = %d err=%v", locks, err)
	}
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM session_model_usage WHERE session_id=?`, aID).Scan(&usage); err != nil || usage != 0 {
		t.Fatalf("A usage = %d err=%v", usage, err)
	}
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM messages WHERE session_id=?`, bID).Scan(&messages); err != nil || messages != 2 {
		t.Fatalf("B messages = %d err=%v, want intact", messages, err)
	}

	// Once B ages past retention, it is pruned and its child C reparents to B's
	// now-empty parent.
	now = bEndedAt.Add(14*24*time.Hour + time.Hour)
	if err := s.SweepProfile(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions WHERE id=?`, bID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("B not pruned: count=%d err=%v", count, err)
	}
	if err := s.db.SQL().QueryRowContext(ctx, `SELECT COALESCE(parent_session_id,'') FROM sessions WHERE id=?`, cID).Scan(&parent); err != nil || parent != "" {
		t.Fatalf("C parent after B prune = %q err=%v, want root", parent, err)
	}
}

func TestSweepConfiguredInactivityOverridesStoredTTL(t *testing.T) {
	t.Run("shorter configured window expires existing session", func(t *testing.T) {
		s, _ := newProfileStateFixture(t)
		ctx := context.Background()
		key := "discord:dm:123"
		now := time.Unix(1_800_000_000, 0).UTC()
		s.now = func() time.Time { return now }
		if _, err := s.ResolveSessionContext(ctx, "alice", key, 24*time.Hour); err != nil {
			t.Fatal(err)
		}
		s.SetSessionRetention(12*time.Hour, 14*24*time.Hour)
		now = now.Add(13 * time.Hour)
		if err := s.SweepProfile(ctx); err != nil {
			t.Fatal(err)
		}
		var ended int
		if err := s.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions WHERE ended_at IS NOT NULL`).Scan(&ended); err != nil || ended != 1 {
			t.Fatalf("session with stale 24h ttl not ended by 12h config: ended=%d err=%v", ended, err)
		}
	})
	t.Run("longer configured window keeps existing session active", func(t *testing.T) {
		s, _ := newProfileStateFixture(t)
		ctx := context.Background()
		key := "discord:dm:123"
		now := time.Unix(1_800_000_000, 0).UTC()
		s.now = func() time.Time { return now }
		if _, err := s.ResolveSessionContext(ctx, "alice", key, time.Hour); err != nil {
			t.Fatal(err)
		}
		s.SetSessionRetention(24*time.Hour, 14*24*time.Hour)
		now = now.Add(2 * time.Hour)
		if err := s.SweepProfile(ctx); err != nil {
			t.Fatal(err)
		}
		var active int
		if err := s.db.SQL().QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions WHERE ended_at IS NULL`).Scan(&active); err != nil || active != 1 {
			t.Fatalf("session ended despite longer configured window: active=%d err=%v", active, err)
		}
		if _, err := s.ResolveSessionContext(ctx, "alice", key, time.Hour); err != nil {
			t.Fatal(err)
		}
		var generation int
		if err := s.db.SQL().QueryRowContext(ctx, `SELECT generation FROM conversation_generations WHERE session_key=?`, key).Scan(&generation); err != nil || generation != 1 {
			t.Fatalf("existing session generation changed: generation=%d err=%v", generation, err)
		}
	})
}
