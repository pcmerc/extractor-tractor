package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"modernc.org/sqlite"
	sqlitelib "modernc.org/sqlite/lib"
)

// ErrInUse means that another process has the database open.
var ErrInUse = errors.New("the database is in use")

// File is the name of the database in its folder.
const File = "extractor.db"

// CopyTo writes a copy of the database, as it is at this moment, to a new one in
// dir. Others can go on using it meanwhile. The copy has nothing of what was deleted.
func (s *Store) CopyTo(ctx context.Context, dir string) error {
	path := filepath.Join(dir, File)
	// Create the file ourselves: SQLite would make it readable by others.
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `VACUUM INTO ?`, path)
	return err
}

// ForgetSessions signs everybody out, and makes the links that were sent to them useless.
func (s *Store) ForgetSessions(ctx context.Context) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM sessions; DELETE FROM tokens`)
		return err
	})
}

// JobStates returns the state of every job.
func (s *Store) JobStates(ctx context.Context) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, state FROM jobs`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	states := map[string]string{}
	for rows.Next() {
		var id, state string
		if err := rows.Scan(&id, &state); err != nil {
			return nil, err
		}
		states[id] = state
	}
	return states, rows.Err()
}

// DropJob deletes a job, whoever it belongs to.
func (s *Store) DropJob(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM jobs WHERE id = ?`, id)
	return err
}

// Check looks for damage in the database.
func (s *Store) Check(ctx context.Context) error {
	var found string
	if err := s.db.QueryRowContext(ctx, `PRAGMA quick_check(1)`).Scan(&found); err != nil {
		return err
	}
	if found != "ok" {
		return fmt.Errorf("the database is damaged: %s", found)
	}
	return nil
}

// Idle returns ErrInUse if somebody else has the database in dir open, such as a
// running server. Everything that belongs to the database is in one file after this.
func Idle(ctx context.Context, dir string) error {
	db, err := Open(ctx, dir)
	if err != nil {
		return err
	}
	defer db.Close()
	db.db.SetMaxOpenConns(1)
	conn, err := db.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	// Leaving the WAL mode is possible only for the last one who uses it.
	var mode string
	_, err = conn.ExecContext(ctx, `PRAGMA busy_timeout = 1000`)
	if err == nil {
		err = conn.QueryRowContext(ctx, `PRAGMA journal_mode = DELETE`).Scan(&mode)
	}
	var known *sqlite.Error
	if errors.As(err, &known) && known.Code()&0xff == sqlitelib.SQLITE_BUSY || err == nil && mode != "delete" {
		return ErrInUse
	}
	return err
}
