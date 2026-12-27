package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/pcmerc/extractor-tractor/internal/engine"
)

// apart is how far the turns of one user's songs are from each other, in
// milliseconds. Whoever asks for one song then doesn't have to wait for all songs of
// somebody who came earlier.
const apart = 60_000

// StartUpdate queues one of the user's own finished songs to be looked at again. When
// it is waiting for that already, that is ErrTaken.
func (s *Store) StartUpdate(ctx context.Context, userID int64, id string, daily int) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		var used int
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT count FROM usage WHERE user_id = ?1 AND day = ?2 AND kind = 'update'), 0)
			FROM jobs WHERE id = ?3 AND user_id = ?1 AND state = 'done'`, userID, s.day(), id).Scan(&used); err != nil {
			return notFound(err)
		}
		if used >= daily {
			return &QuotaError{"daily"}
		}
		err := changed(tx.ExecContext(ctx, `INSERT INTO updates (job_id, state, turn)
			SELECT ?1, 'queued', MAX(?2, COALESCE(MAX(turn), 0) + ?3) FROM updates WHERE state != 'failed' AND job_id IN (SELECT id FROM jobs WHERE user_id = ?4)
			ON CONFLICT (job_id) DO UPDATE SET state = 'queued', error = '', attempts = 0, turn = excluded.turn WHERE state = 'failed'`,
			id, s.now().UnixMilli(), apart, userID))
		if errors.Is(err, ErrNotFound) {
			return ErrTaken
		}
		if err != nil {
			return err
		}
		return s.count(ctx, tx, userID, "update")
	})
}

// NextUpdate marks a queued update as running and returns the song, or ErrNotFound.
func (s *Store) NextUpdate(ctx context.Context) (Job, error) {
	var job Job
	return job, s.tx(ctx, func(tx *sql.Tx) error {
		var id string
		if err := tx.QueryRowContext(ctx, `UPDATE updates SET state = 'running', attempts = attempts + 1
			WHERE job_id = (SELECT job_id FROM updates WHERE state = 'queued' ORDER BY turn LIMIT 1) RETURNING job_id`).Scan(&id); err != nil {
			return notFound(err)
		}
		var err error
		job, err = scanJob(tx.QueryRowContext(ctx, `SELECT `+jobColumns+` FROM jobs WHERE id = ?`, id))
		return err
	})
}

// FinishUpdate replaces what is known about a song, or says why that failed. The song
// may have been deleted meanwhile, which gives ErrNotFound.
func (s *Store) FinishUpdate(ctx context.Context, id string, result engine.Result, errorCode string) error {
	if errorCode != "" {
		return changed(s.db.ExecContext(ctx, `UPDATE updates SET state = 'failed', error = ? WHERE job_id = ?`, errorCode, id))
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		if err := changed(tx.ExecContext(ctx, `DELETE FROM updates WHERE job_id = ?`, id)); err != nil {
			return err
		}
		return changed(tx.ExecContext(ctx, `UPDATE jobs SET result = ? WHERE id = ? AND state = 'done'`, string(encoded), id))
	})
}

// RequeueUpdate puts an interrupted update back, or fails it after too many attempts.
func (s *Store) RequeueUpdate(ctx context.Context, id string) error {
	return s.requeueUpdates(ctx, `job_id = ?`, id)
}

func (s *Store) requeueUpdates(ctx context.Context, where string, args ...any) error {
	_, err := s.db.ExecContext(ctx, `UPDATE updates SET
			state = CASE WHEN attempts >= ? THEN 'failed' ELSE 'queued' END,
			error = CASE WHEN attempts >= ? THEN 'failed' ELSE '' END
		WHERE state = 'running' AND `+where, append([]any{MaxAttempts, MaxAttempts}, args...)...)
	return err
}
