package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/jonahgcarpenter/oswald-ai/internal/platform/config"
)

// SweepProfile expires inactive conversations, prunes ended sessions past
// session_retention with all of their messages, and fails timed-out deliveries
// in bounded transactions. Generation high-water rows and operator files remain.
func (s *ProfileStore) SweepProfile(ctx context.Context) (resultErr error) {
	started := time.Now()
	messageCount, expiredCount, prunedCount, failedCount := int64(0), int64(0), int64(0), int64(0)
	defer func() {
		if s.log != nil {
			status := "ok"
			log := s.log.Server("maintenance")
			emit := log.Debug
			if resultErr != nil {
				status = "error"
				if !errors.Is(resultErr, context.Canceled) {
					emit = log.Warn
				}
			}
			emit("maintenance.profile.complete", "completed profile maintenance", config.F("profile", s.profile), config.F("status", status), config.F("message_deleted_count", messageCount), config.F("session_expired_count", expiredCount), config.F("session_pruned_count", prunedCount), config.F("delivery_failed_count", failedCount), config.F("duration_ms", time.Since(started).Milliseconds()), config.ErrorField(resultErr))
		}
	}()
	tx, err := s.db.SQL().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := float64(s.now().UnixNano()) / 1e9
	// Configured inactivity overrides stored origin_json TTLs for open sessions;
	// without configuration, fall back to each session's recorded TTL.
	configured := 0.0
	if s.sessionInactivity > 0 {
		configured = s.sessionInactivity.Seconds()
	}
	rows, err := tx.QueryContext(ctx, `SELECT id FROM sessions WHERE profile_name=? AND ended_at IS NULL AND CASE WHEN ?>0 THEN last_activity_at+? ELSE last_activity_at+json_extract(origin_json,'$.ttl_seconds') END<=? ORDER BY started_at LIMIT 100`, s.profile, configured, configured, now)
	if err != nil {
		return err
	}
	var expired []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		expired = append(expired, id)
	}
	iterationErr := rows.Err()
	rows.Close()
	if iterationErr != nil {
		return iterationErr
	}
	// Ending a session keeps its transcript and metadata for recall until
	// session_retention prunes the whole session below.
	for _, id := range expired {
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET ended_at=COALESCE(ended_at,?),end_reason=COALESCE(end_reason,'expired'),expiry_finalized=1 WHERE id=?`, now, id); err != nil {
			return err
		}
	}
	rows, err = tx.QueryContext(ctx, `SELECT id FROM sessions WHERE profile_name=? AND ended_at IS NOT NULL AND ended_at+?<=? ORDER BY ended_at,started_at LIMIT 100`, s.profile, s.effectiveSessionPruneAfter().Seconds(), now)
	if err != nil {
		return err
	}
	var targets []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		targets = append(targets, id)
	}
	iterationErr = rows.Err()
	rows.Close()
	if iterationErr != nil {
		return iterationErr
	}
	var deletedMessages int64
	for _, id := range targets {
		deleted, err := pruneSession(ctx, tx, id)
		if err != nil {
			return err
		}
		deletedMessages += deleted
	}
	rows, err = tx.QueryContext(ctx, `SELECT v.key,v.value FROM messages m JOIN state_meta v ON v.key=('oswald:v1:turn:'||m.session_id||':'||m.id) JOIN sessions s ON s.id=m.session_id WHERE s.profile_name=? AND m.role='assistant' AND m.timestamp<=? AND json_extract(v.value,'$.delivery')='pending' ORDER BY m.id LIMIT 100`, s.profile, now-900)
	if err != nil {
		return err
	}
	type failure struct{ key, value string }
	var failures []failure
	for rows.Next() {
		var item failure
		if err := rows.Scan(&item.key, &item.value); err != nil {
			rows.Close()
			return err
		}
		failures = append(failures, item)
	}
	iterationErr = rows.Err()
	rows.Close()
	if iterationErr != nil {
		return iterationErr
	}
	for _, item := range failures {
		state, err := decodeProfileExchange(item.value)
		if err != nil {
			return err
		}
		state.Delivery = "failed"
		encoded, err := json.Marshal(state)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE state_meta SET value=? WHERE key=?`, string(encoded), item.key); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	messageCount, expiredCount, prunedCount, failedCount = deletedMessages, int64(len(expired)), int64(len(targets)), int64(len(failures))
	// Hygiene is separate from canonical cleanup so a later failure cannot erase
	// the committed mutation counts above. This connection uses WAL/NORMAL.
	_, err = s.db.SQL().ExecContext(ctx, `PRAGMA wal_checkpoint(PASSIVE)`)
	return err
}

// pruneSession removes one ended session, its transcript, and its per-session
// metadata. Children are reparented first so the self-referential sessions FK
// keeps lineage intact; session_model_usage cascades on session delete.
func pruneSession(ctx context.Context, tx *sql.Tx, id string) (int64, error) {
	var parent sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT parent_session_id FROM sessions WHERE id=?`, id).Scan(&parent); err != nil {
		return 0, err
	}
	var newParent any
	if parent.Valid && parent.String != "" && parent.String != id {
		newParent = parent.String
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET parent_session_id=? WHERE parent_session_id=?`, newParent, id); err != nil {
		return 0, err
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM messages WHERE session_id=?`, id)
	if err != nil {
		return 0, err
	}
	deleted, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	for _, prefix := range []string{"oswald:v1:turn:", "oswald:v1:compression:", "oswald:v1:campaign:"} {
		if _, err := deleteStateMetaPrefix(ctx, tx, prefix+id+":"); err != nil {
			return 0, err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM state_meta WHERE key IN (?,?)`, snapshotKey(id), profileSummaryKey(id)); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM compression_locks WHERE session_id=?`, id); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE id=?`, id); err != nil {
		return 0, err
	}
	return deleted, nil
}

// StartMaintenance begins immediate-then-hourly sweeping. The returned stop
// function cancels and joins work before the profile database can be closed.
func (s *ProfileStore) StartMaintenance() func() {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			_ = s.SweepProfile(ctx)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return func() { cancel(); <-done }
}

// deleteStateMetaPrefix deletes every key beginning with the ASCII prefix
// using an index range over the primary key.
func deleteStateMetaPrefix(ctx context.Context, tx *sql.Tx, prefix string) (int64, error) {
	if prefix == "" {
		return 0, nil
	}
	upper := prefix[:len(prefix)-1] + string(prefix[len(prefix)-1]+1)
	result, err := tx.ExecContext(ctx, `DELETE FROM state_meta WHERE key>=? AND key<?`, prefix, upper)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}
