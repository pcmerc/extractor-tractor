package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/auth"
	"github.com/pcmerc/extractor-tractor/internal/engine"
	"github.com/pcmerc/extractor-tractor/internal/music"
)

// States of a job.
const (
	Queued  = "queued"
	Running = "running"
	Done    = "done"
	Failed  = "failed"
)

// MaxAttempts is how often a job is started before it counts as failed. A
// second try covers a server restart; more would let a song that crashes the
// server do so for ever.
const MaxAttempts = 2

// never is when a kept song expires: the last second of the year 9999. As an
// ordinary time it needs no exceptions elsewhere, and programs from before songs
// could be kept don't delete them either.
const never = 253402300799

// Harmony is the key and the chords of a song.
type Harmony struct {
	Key    *music.Key    `json:"key"` // nil when unknown
	Chords []music.Chord `json:"chords"`
}

// Job is one song that a user submitted.
type Job struct {
	ID         string
	UserID     int64
	Title      string // as given by the user; for display only
	Model      string
	State      string
	Error      string // an engine error code
	Result     engine.Result
	CreatedAt  time.Time
	FinishedAt time.Time
	ExpiresAt  time.Time
	Kept       bool // stays until the user deletes it
	Shared     bool // others can open it through a link

	// Harmony is what the user made of the engine's estimate in Result, or that
	// estimate itself.
	Harmony
	Corrected      bool
	HarmonyVersion int64 // for SaveHarmony

	Lead   Lead
	Update Update
}

// Update is how far the song is in being updated by a newer engine.
type Update struct {
	State string // Queued, Running, Failed, or empty if it isn't
	Error string // an engine error code
}

// Lead is how far the guitar track has been split into lead and rhythm.
type Lead struct {
	State string // Running, Done, Failed, or empty if nobody asked for it
	Error string // a musicai error code
}

// Quota limits what one user may do. Active and Stored also protect the server
// as a whole, together with Queue.
type Quota struct {
	Active  int // queued or running, per user
	Stored  int // in the library, per user
	Kept    int // of those, exempt from KeepFor
	Daily   int // started per day, per user
	Queue   int // queued, for all users together
	KeepFor time.Duration
}

// QuotaError says which limit was reached.
type QuotaError struct{ Limit string }

func (e *QuotaError) Error() string { return "quota reached: " + e.Limit }
func (e *QuotaError) Unwrap() error { return ErrQuota }

func (s *Store) day() int64 { return s.now().Unix() / 86400 }

// CheckQuota reports whether the user could add a job now.
func (s *Store) CheckQuota(ctx context.Context, userID int64, quota Quota) error {
	return s.tx(ctx, func(tx *sql.Tx) error { return s.checkQuota(ctx, tx, userID, quota) })
}

func (s *Store) checkQuota(ctx context.Context, tx *sql.Tx, userID int64, quota Quota) error {
	var active, stored, today, queue int
	err := tx.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM jobs WHERE user_id = ?1 AND state IN ('queued', 'running')),
		(SELECT COUNT(*) FROM jobs WHERE user_id = ?1),
		(SELECT COALESCE(SUM(count), 0) FROM usage WHERE user_id = ?1 AND day = ?2 AND kind = 'job'),
		(SELECT COUNT(*) FROM jobs WHERE state = 'queued')`, userID, s.day()).Scan(&active, &stored, &today, &queue)
	switch {
	case err != nil:
		return err
	case active >= quota.Active:
		return &QuotaError{"active"}
	case stored >= quota.Stored:
		return &QuotaError{"stored"}
	case today >= quota.Daily:
		return &QuotaError{"daily"}
	case queue >= quota.Queue:
		return &QuotaError{"queue"}
	}
	return nil
}

func (s *Store) count(ctx context.Context, tx *sql.Tx, userID int64, kind string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO usage (user_id, day, kind, count) VALUES (?, ?, ?, 1)
		ON CONFLICT DO UPDATE SET count = count + 1`, userID, s.day(), kind)
	return err
}

// Use counts one use of a daily allowance, or fails when it is used up.
func (s *Store) Use(ctx context.Context, userID int64, kind string, daily int) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		var used int
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(count), 0) FROM usage WHERE user_id = ? AND day = ? AND kind = ?`,
			userID, s.day(), kind).Scan(&used); err != nil {
			return err
		}
		if used >= daily {
			return &QuotaError{"daily"}
		}
		return s.count(ctx, tx, userID, kind)
	})
}

// CreateJob queues a job, checking the quota in the same transaction.
func (s *Store) CreateJob(ctx context.Context, id string, userID int64, title, model string, quota Quota) (Job, error) {
	now := s.now()
	job := Job{ID: id, UserID: userID, Title: title, Model: model, State: Queued, CreatedAt: now, ExpiresAt: now.Add(quota.KeepFor)}
	return job, s.tx(ctx, func(tx *sql.Tx) error {
		if err := s.checkQuota(ctx, tx, userID, quota); err != nil {
			return err
		}
		if err := s.count(ctx, tx, userID, "job"); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO jobs (id, user_id, title, model, state, created_at, expires_at) VALUES (?, ?, ?, ?, 'queued', ?, ?)`,
			id, userID, title, model, now.UnixMilli(), job.ExpiresAt.Unix())
		return err
	})
}

const jobColumns = `id, user_id, title, model, state, error, result, created_at, finished_at, expires_at,
	EXISTS (SELECT 1 FROM shares WHERE shares.job_id = jobs.id),
	COALESCE((SELECT version FROM corrections WHERE corrections.job_id = jobs.id), 0),
	COALESCE((SELECT harmony FROM corrections WHERE corrections.job_id = jobs.id), ''),
	COALESCE((SELECT state FROM leads WHERE leads.job_id = jobs.id), ''),
	COALESCE((SELECT error FROM leads WHERE leads.job_id = jobs.id), ''),
	COALESCE((SELECT state FROM updates WHERE updates.job_id = jobs.id), ''),
	COALESCE((SELECT error FROM updates WHERE updates.job_id = jobs.id), '')`

func scanJob(row interface{ Scan(...any) error }) (Job, error) {
	var job Job
	var result, harmony string
	var created, expires int64
	var finished sql.NullInt64
	if err := row.Scan(&job.ID, &job.UserID, &job.Title, &job.Model, &job.State, &job.Error, &result, &created, &finished, &expires,
		&job.Shared, &job.HarmonyVersion, &harmony, &job.Lead.State, &job.Lead.Error, &job.Update.State, &job.Update.Error); err != nil {
		return Job{}, notFound(err)
	}
	if result != "" {
		if err := json.Unmarshal([]byte(result), &job.Result); err != nil {
			return Job{}, err
		}
	}
	job.Harmony = Harmony{job.Result.Key, job.Result.Chords}
	if job.Corrected = harmony != ""; job.Corrected {
		job.Harmony = Harmony{}
		if err := json.Unmarshal([]byte(harmony), &job.Harmony); err != nil {
			return Job{}, err
		}
	}
	job.CreatedAt, job.ExpiresAt, job.Kept = time.UnixMilli(created), time.Unix(expires, 0), expires == never
	if finished.Valid {
		job.FinishedAt = time.Unix(finished.Int64, 0)
	}
	return job, nil
}

// Job returns one of the user's own jobs.
func (s *Store) Job(ctx context.Context, userID int64, id string) (Job, error) {
	return scanJob(s.db.QueryRowContext(ctx, `SELECT `+jobColumns+` FROM jobs WHERE id = ? AND user_id = ?`, id, userID))
}

// Jobs lists the user's own jobs, newest first.
func (s *Store) Jobs(ctx context.Context, userID int64) ([]Job, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+jobColumns+` FROM jobs WHERE user_id = ? ORDER BY created_at DESC, id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	jobs := []Job{}
	for rows.Next() {
		job, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

// Ahead counts the queued jobs that were submitted before this one.
func (s *Store) Ahead(ctx context.Context, job Job) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM jobs WHERE state = 'queued' AND created_at < ?`, job.CreatedAt.UnixMilli()).Scan(&n)
	return n, err
}

// DeleteJob removes one of the user's own jobs.
func (s *Store) DeleteJob(ctx context.Context, userID int64, id string) error {
	return changed(s.db.ExecContext(ctx, `DELETE FROM jobs WHERE id = ? AND user_id = ?`, id, userID))
}

// RenameJob changes the title of one of the user's own jobs.
func (s *Store) RenameJob(ctx context.Context, userID int64, id, title string) error {
	return changed(s.db.ExecContext(ctx, `UPDATE jobs SET title = ? WHERE id = ? AND user_id = ?`, title, id, userID))
}

// Keep exempts one of the user's own finished songs from expiry, as long as they
// keep fewer than limit.
func (s *Store) Keep(ctx context.Context, userID int64, id string, limit int) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		var expires int64
		var kept int
		if err := tx.QueryRowContext(ctx, `SELECT expires_at, (SELECT COUNT(*) FROM jobs WHERE user_id = ?1 AND expires_at = ?2)
			FROM jobs WHERE user_id = ?1 AND id = ?3 AND state = 'done'`, userID, never, id).Scan(&expires, &kept); err != nil {
			return notFound(err)
		}
		if expires == never {
			return nil
		}
		if kept >= limit {
			return &QuotaError{"kept"}
		}
		_, err := tx.ExecContext(ctx, `UPDATE jobs SET expires_at = ? WHERE id = ?`, never, id)
		return err
	})
}

// StopKeeping lets one of the user's own kept songs expire after keepFor, which
// starts now. Any other song stays as it is.
func (s *Store) StopKeeping(ctx context.Context, userID int64, id string, keepFor time.Duration) error {
	_, err := s.db.ExecContext(ctx, `UPDATE jobs SET expires_at = ? WHERE id = ? AND user_id = ? AND expires_at = ?`,
		s.now().Add(keepFor).Unix(), id, userID, never)
	return err
}

// SaveHarmony replaces the key and the chords of one of the user's own finished
// songs, or goes back to the engine's estimate when harmony is nil. It fails with
// ErrChanged when version is not the latest one, so that nobody undoes changes
// that they haven't seen, and returns the new version.
func (s *Store) SaveHarmony(ctx context.Context, userID int64, id string, version int64, harmony *Harmony) (int64, error) {
	encoded := ""
	if harmony != nil {
		data, err := json.Marshal(harmony)
		if err != nil {
			return 0, err
		}
		encoded = string(data)
	}
	return version + 1, s.tx(ctx, func(tx *sql.Tx) error {
		var latest int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT version FROM corrections WHERE job_id = jobs.id), 0)
			FROM jobs WHERE id = ? AND user_id = ? AND state = 'done'`, id, userID).Scan(&latest); err != nil {
			return notFound(err)
		}
		if latest != version {
			return ErrChanged
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO corrections (job_id, version, harmony) VALUES (?, ?, ?)
			ON CONFLICT DO UPDATE SET version = excluded.version, harmony = excluded.harmony`, id, version+1, encoded)
		return err
	})
}

// Share creates the link secret for one of the user's own finished songs. An
// earlier link stops working. ErrBarred means that an admin doesn't allow it.
func (s *Store) Share(ctx context.Context, userID int64, id string) (string, error) {
	var barred bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM barred WHERE job_id = ?)`, id).Scan(&barred); err != nil {
		return "", err
	} else if barred {
		return "", ErrBarred
	}
	secret := auth.NewSecret()
	return secret, changed(s.db.ExecContext(ctx, `INSERT INTO shares (job_id, hash, created_at)
		SELECT id, ?, ? FROM jobs WHERE id = ? AND user_id = ? AND state = 'done' AND id NOT IN (SELECT job_id FROM barred)
		ON CONFLICT (job_id) DO UPDATE SET hash = excluded.hash, created_at = excluded.created_at`,
		auth.HashSecret(secret), s.now().Unix(), id, userID))
}

// Unshare ends the link to one of the user's own songs, if there is one.
func (s *Store) Unshare(ctx context.Context, userID int64, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM shares WHERE job_id = (SELECT id FROM jobs WHERE id = ? AND user_id = ?)`, id, userID)
	return err
}

// SharedJob returns the song that a link leads to.
func (s *Store) SharedJob(ctx context.Context, secret string) (Job, error) {
	return scanJob(s.db.QueryRowContext(ctx, `SELECT `+jobColumns+` FROM jobs
		WHERE id = (SELECT job_id FROM shares WHERE hash = ?) AND expires_at > ?
			AND user_id IN (SELECT id FROM users WHERE disabled = 0)`, auth.HashSecret(secret), s.now().Unix()))
}

// Practice returns how the user last practised one of their own songs, as JSON
// that SavePractice was given. Both are empty if nothing was saved.
func (s *Store) Practice(ctx context.Context, userID int64, id string) (player, sections string, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT player, sections FROM practice WHERE job_id = (SELECT id FROM jobs WHERE id = ? AND user_id = ?)`,
		id, userID).Scan(&player, &sections)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return player, sections, err
}

// SavePractice remembers the settings of the player, the sections, or both for
// one of the user's own finished songs. An empty string keeps what is there, so
// that a device with an old page can't undo what another one changed since.
func (s *Store) SavePractice(ctx context.Context, userID int64, id, player, sections string) error {
	return changed(s.db.ExecContext(ctx, `INSERT INTO practice (job_id, player, sections)
		SELECT id, ?1, ?2 FROM jobs WHERE id = ?3 AND user_id = ?4 AND state = 'done'
		ON CONFLICT (job_id) DO UPDATE SET player = IIF(?1 = '', player, ?1), sections = IIF(?2 = '', sections, ?2)`,
		player, sections, id, userID))
}

// NextJob marks a queued job as running and returns it, or ErrNotFound. Users
// with fewer running jobs go first, so nobody can fill every slot while others
// wait.
func (s *Store) NextJob(ctx context.Context) (Job, error) {
	return scanJob(s.db.QueryRowContext(ctx, `UPDATE jobs SET state = 'running', attempts = attempts + 1 WHERE id = (
			SELECT id FROM jobs AS next WHERE state = 'queued'
			ORDER BY (SELECT COUNT(*) FROM jobs WHERE user_id = next.user_id AND state = 'running'), created_at LIMIT 1
		) RETURNING `+jobColumns))
}

// FinishJob records the outcome. The job may have been deleted meanwhile, which
// gives ErrNotFound.
func (s *Store) FinishJob(ctx context.Context, id string, result engine.Result, errorCode string) error {
	state, encoded := Failed, ""
	if errorCode == "" {
		state = Done
		data, err := json.Marshal(result)
		if err != nil {
			return err
		}
		encoded = string(data)
	}
	return changed(s.db.ExecContext(ctx, `UPDATE jobs SET state = ?, error = ?, result = ?, finished_at = ? WHERE id = ? AND state = 'running'`,
		state, errorCode, encoded, s.now().Unix(), id))
}

// Requeue puts one interrupted job back, or fails it after too many attempts.
func (s *Store) Requeue(ctx context.Context, id string) error {
	return s.requeue(ctx, `id = ?`, id)
}

// RequeueAll does the same for every running job and update. It is for startup, when
// nothing can actually be running. Updates that failed are forgotten: whatever was
// wrong may be right in the version that is starting.
func (s *Store) RequeueAll(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM updates WHERE state = 'failed'`)
	return errors.Join(err, s.requeue(ctx, `1`), s.requeueUpdates(ctx, `1`))
}

func (s *Store) requeue(ctx context.Context, where string, args ...any) error {
	_, err := s.db.ExecContext(ctx, `UPDATE jobs SET
			state = CASE WHEN attempts >= ? THEN 'failed' ELSE 'queued' END,
			error = CASE WHEN attempts >= ? THEN 'failed' ELSE '' END
		WHERE state = 'running' AND `+where, append([]any{MaxAttempts, MaxAttempts}, args...)...)
	return err
}

// Expire removes everything past its time and returns the IDs of removed jobs.
func (s *Store) Expire(ctx context.Context) ([]string, error) {
	now := s.now()
	expired, err := ids(s.db.QueryContext(ctx, `DELETE FROM jobs WHERE expires_at < ? AND state != 'running' RETURNING id`, now.Unix()))
	_, err1 := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE seen_at < ? OR created_at < ?`, now.Add(-SessionIdle).Unix(), now.Add(-SessionMax).Unix())
	_, err2 := s.db.ExecContext(ctx, `DELETE FROM invites WHERE expires_at < ?`, now.Add(-30*24*time.Hour).Unix())
	_, err3 := s.db.ExecContext(ctx, `DELETE FROM usage WHERE day < ?`, s.day()-7)
	_, err4 := s.db.ExecContext(ctx, `DELETE FROM tokens WHERE expires_at < ?`, now.Unix())
	_, err5 := s.db.ExecContext(ctx, `DELETE FROM notices WHERE created_at < ?`, now.Add(-noticeTime).Unix())
	return expired, errors.Join(err, err1, err2, err3, err4, err5)
}

// JobIDs lists every job, to find files that no longer belong to one.
func (s *Store) JobIDs(ctx context.Context) ([]string, error) {
	return ids(s.db.QueryContext(ctx, `SELECT id FROM jobs`))
}
