package store

import (
	"context"
	"errors"
)

// StartLead marks the guitar track of one of the user's own finished songs as
// being split into lead and rhythm. It returns the ID of an earlier attempt at the
// service that can go on, if there is one. When it is being split already, or has
// been, that is ErrTaken.
func (s *Store) StartLead(ctx context.Context, userID int64, id string) (remote string, err error) {
	if _, err := s.Job(ctx, userID, id); err != nil {
		return "", err
	}
	err = s.db.QueryRowContext(ctx, `INSERT INTO leads (job_id, state)
		SELECT id, 'running' FROM jobs WHERE id = ? AND user_id = ? AND state = 'done'
		ON CONFLICT (job_id) DO UPDATE SET state = 'running', error = '' WHERE state = 'failed'
		RETURNING remote`, id, userID).Scan(&remote)
	if err = notFound(err); errors.Is(err, ErrNotFound) {
		err = ErrTaken
	}
	return remote, err
}

// SetLeadRemote remembers the ID of the job at the service, or forgets it when it
// is empty.
func (s *Store) SetLeadRemote(ctx context.Context, id, remote string) error {
	return changed(s.db.ExecContext(ctx, `UPDATE leads SET remote = ? WHERE job_id = ?`, remote, id))
}

// FinishLead records the outcome. The song may have been deleted meanwhile, which
// gives ErrNotFound.
func (s *Store) FinishLead(ctx context.Context, id, errorCode string) error {
	state := Done
	if errorCode != "" {
		state = Failed
	}
	return changed(s.db.ExecContext(ctx, `UPDATE leads SET state = ?, error = ? WHERE job_id = ?`, state, errorCode, id))
}

// InterruptLeads fails all that are running. It is for startup, when nothing can
// actually be running: going on needs the user's key, which only they have.
func (s *Store) InterruptLeads(ctx context.Context, errorCode string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE leads SET state = 'failed', error = ? WHERE state = 'running'`, errorCode)
	return err
}
