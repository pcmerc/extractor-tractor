package store

import (
	"context"
	"database/sql"
)

// Setlist is an ordered choice of a user's songs.
type Setlist struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Songs   []string `json:"songs"`   // IDs of jobs, each once
	Version int64    `json:"version"` // for SaveSetlist
}

// Setlists lists the user's own setlists, oldest first.
func (s *Store) Setlists(ctx context.Context, userID int64) ([]Setlist, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, version, COALESCE(job_id, '') FROM setlists
		LEFT JOIN setlist_songs ON setlist_id = id WHERE user_id = ? ORDER BY created_at, id, position`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	lists := []Setlist{}
	for rows.Next() {
		list, song := Setlist{Songs: []string{}}, ""
		if err := rows.Scan(&list.ID, &list.Name, &list.Version, &song); err != nil {
			return nil, err
		}
		if len(lists) == 0 || lists[len(lists)-1].ID != list.ID {
			lists = append(lists, list)
		}
		if song != "" {
			last := &lists[len(lists)-1]
			last.Songs = append(last.Songs, song)
		}
	}
	return lists, rows.Err()
}

// CreateSetlist adds a setlist, as long as the user has fewer than limit.
func (s *Store) CreateSetlist(ctx context.Context, userID int64, id, name string, songs []string, limit int) (Setlist, error) {
	list := Setlist{ID: id, Name: name, Version: 1}
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM setlists WHERE user_id = ?`, userID).Scan(&count); err != nil {
			return err
		}
		if count >= limit {
			return &QuotaError{"setlists"}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO setlists (id, user_id, name, version, created_at) VALUES (?, ?, ?, 1, ?)`,
			id, userID, name, s.now().UnixMilli()); err != nil {
			return err
		}
		var err error
		list.Songs, err = fillSetlist(ctx, tx, userID, id, songs)
		return err
	})
	return list, err
}

// SaveSetlist replaces the name and the songs of one of the user's own setlists.
// It fails with ErrChanged when version is not the latest one, so that nobody
// undoes changes that they haven't seen.
func (s *Store) SaveSetlist(ctx context.Context, userID int64, id string, version int64, name string, songs []string) (Setlist, error) {
	list := Setlist{ID: id, Name: name, Version: version + 1}
	err := s.tx(ctx, func(tx *sql.Tx) error {
		var latest int64
		if err := tx.QueryRowContext(ctx, `SELECT version FROM setlists WHERE id = ? AND user_id = ?`, id, userID).Scan(&latest); err != nil {
			return notFound(err)
		}
		if latest != version {
			return ErrChanged
		}
		if _, err := tx.ExecContext(ctx, `UPDATE setlists SET name = ?, version = ? WHERE id = ?`, name, list.Version, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM setlist_songs WHERE setlist_id = ?`, id); err != nil {
			return err
		}
		var err error
		list.Songs, err = fillSetlist(ctx, tx, userID, id, songs)
		return err
	})
	return list, err
}

// fillSetlist adds the songs to an empty setlist and returns those that it has
// then. It leaves out what isn't a finished song of this user: some may have
// expired since the user saw them.
func fillSetlist(ctx context.Context, tx *sql.Tx, userID int64, id string, songs []string) ([]string, error) {
	added := []string{}
	for _, song := range songs {
		result, err := tx.ExecContext(ctx, `INSERT INTO setlist_songs (setlist_id, position, job_id)
			SELECT ?, ?, id FROM jobs WHERE id = ? AND user_id = ? AND state = 'done' ON CONFLICT DO NOTHING`, id, len(added), song, userID)
		if err != nil {
			return nil, err
		}
		if n, err := result.RowsAffected(); err != nil {
			return nil, err
		} else if n > 0 {
			added = append(added, song)
		}
	}
	return added, nil
}

// DeleteSetlist removes one of the user's own setlists. Its songs stay.
func (s *Store) DeleteSetlist(ctx context.Context, userID int64, id string) error {
	return changed(s.db.ExecContext(ctx, `DELETE FROM setlists WHERE id = ? AND user_id = ?`, id, userID))
}
