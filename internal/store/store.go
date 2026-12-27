// Package store keeps accounts, sessions and jobs in a SQLite database.
//
// Every query about a job takes the ID of the user asking, so that one user can
// never reach another's job by guessing or reusing an ID.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/auth"
	"modernc.org/sqlite"
	sqlitelib "modernc.org/sqlite/lib"
)

var (
	ErrNotFound = errors.New("not found")
	ErrTaken    = errors.New("username is taken")
	ErrInvite   = errors.New("invite is invalid, expired or used")
	ErrQuota    = errors.New("quota reached")
	ErrChanged  = errors.New("changed by someone else meanwhile")
)

// Store is safe for concurrent use, also by several processes: the command line
// tools for users and invites work while the server runs.
type Store struct {
	db  *sql.DB
	now func() time.Time
}

const schema = `
CREATE TABLE IF NOT EXISTS users (
	id         INTEGER PRIMARY KEY,
	username   TEXT NOT NULL UNIQUE COLLATE NOCASE,
	password   TEXT NOT NULL,
	disabled   INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL
) STRICT;

CREATE TABLE IF NOT EXISTS sessions (
	hash       BLOB PRIMARY KEY,
	user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	created_at INTEGER NOT NULL,
	seen_at    INTEGER NOT NULL
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS sessions_user ON sessions(user_id);

CREATE TABLE IF NOT EXISTS invites (
	hash       BLOB PRIMARY KEY,
	note       TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	used_by    INTEGER REFERENCES users(id) ON DELETE SET NULL,
	used_at    INTEGER
) STRICT, WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS jobs (
	id          TEXT PRIMARY KEY,
	user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	title       TEXT NOT NULL,
	model       TEXT NOT NULL,
	state       TEXT NOT NULL CHECK (state IN ('queued', 'running', 'done', 'failed')),
	error       TEXT NOT NULL DEFAULT '',
	attempts    INTEGER NOT NULL DEFAULT 0,
	result      TEXT NOT NULL DEFAULT '',
	created_at  INTEGER NOT NULL,
	finished_at INTEGER,
	expires_at  INTEGER NOT NULL
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS jobs_user ON jobs(user_id, created_at);
CREATE INDEX IF NOT EXISTS jobs_state ON jobs(state, created_at);

-- One link per song that lets others open it. It goes away with the song.
CREATE TABLE IF NOT EXISTS shares (
	job_id     TEXT PRIMARY KEY REFERENCES jobs(id) ON DELETE CASCADE,
	hash       BLOB NOT NULL UNIQUE,
	created_at INTEGER NOT NULL
) STRICT, WITHOUT ROWID;

-- How the owner last practised a song: the settings of the player and the
-- sections they marked, both as JSON. It goes away with the song.
CREATE TABLE IF NOT EXISTS practice (
	job_id   TEXT PRIMARY KEY REFERENCES jobs(id) ON DELETE CASCADE,
	player   TEXT NOT NULL DEFAULT '',
	sections TEXT NOT NULL DEFAULT ''
) STRICT, WITHOUT ROWID;

-- The key and the chords of a song as its owner corrected them, as JSON, or empty
-- once they went back to the estimate. The version tells whether a page that
-- wants to change them has seen the latest ones. It goes away with the song.
CREATE TABLE IF NOT EXISTS corrections (
	job_id  TEXT PRIMARY KEY REFERENCES jobs(id) ON DELETE CASCADE,
	version INTEGER NOT NULL,
	harmony TEXT NOT NULL
) STRICT, WITHOUT ROWID;

-- Splitting the guitar track of a song into lead and rhythm at an outside service.
-- The ID of the job there lets an interrupted one go on without being paid for
-- twice. The user's key for the service is never stored. It goes away with the
-- song.
CREATE TABLE IF NOT EXISTS leads (
	job_id TEXT PRIMARY KEY REFERENCES jobs(id) ON DELETE CASCADE,
	state  TEXT NOT NULL CHECK (state IN ('running', 'done', 'failed')),
	error  TEXT NOT NULL DEFAULT '',
	remote TEXT NOT NULL DEFAULT ''
) STRICT, WITHOUT ROWID;

-- Songs that a newer engine is to look at again. Those with the lowest turn go first.
-- A song leaves this table once it is up to date.
CREATE TABLE IF NOT EXISTS updates (
	job_id   TEXT PRIMARY KEY REFERENCES jobs(id) ON DELETE CASCADE,
	state    TEXT NOT NULL CHECK (state IN ('queued', 'running', 'failed')),
	error    TEXT NOT NULL DEFAULT '',
	attempts INTEGER NOT NULL DEFAULT 0,
	turn     INTEGER NOT NULL
) STRICT, WITHOUT ROWID;

-- Songs in the order in which their owner wants to play them. A song leaves its
-- setlists when it is deleted.
CREATE TABLE IF NOT EXISTS setlists (
	id         TEXT PRIMARY KEY,
	user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	name       TEXT NOT NULL,
	version    INTEGER NOT NULL,
	created_at INTEGER NOT NULL
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS setlists_user ON setlists(user_id);
CREATE TABLE IF NOT EXISTS setlist_songs (
	setlist_id TEXT NOT NULL REFERENCES setlists(id) ON DELETE CASCADE,
	position   INTEGER NOT NULL,
	job_id     TEXT NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
	PRIMARY KEY (setlist_id, job_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS setlist_songs_job ON setlist_songs(job_id);

-- What each user has done today. Kept apart from jobs so that deleting a job
-- does not give its quota back.
CREATE TABLE IF NOT EXISTS usage (
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	day     INTEGER NOT NULL,
	kind    TEXT NOT NULL,
	count   INTEGER NOT NULL,
	PRIMARY KEY (user_id, day, kind)
) STRICT, WITHOUT ROWID;
`

// Open opens or creates the database in dir.
func Open(ctx context.Context, dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "extractor.db")
	// Create the file ourselves: SQLite would make it readable by others.
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	file.Close()
	// Escaped, so that no character in the path can add options of its own.
	name := (&url.URL{Path: filepath.ToSlash(path)}).EscapedPath()
	dsn := "file:" + name + "?_txlock=immediate&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)" +
		"&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)&_pragma=secure_delete(1)&_pragma=trusted_schema(0)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(8)
	if _, err := db.ExecContext(ctx, schema+securitySchema+adminSchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("open database: %w", err)
	}
	return &Store{db: db, now: time.Now}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) tx(ctx context.Context, do func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := do(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// changed turns "no row matched" into ErrNotFound.
func changed(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n > 0 {
		return err
	}
	return ErrNotFound
}

func isDuplicate(err error) bool {
	var known *sqlite.Error
	return errors.As(err, &known) && (known.Code() == sqlitelib.SQLITE_CONSTRAINT_UNIQUE || known.Code() == sqlitelib.SQLITE_CONSTRAINT_PRIMARYKEY)
}

// --- Users ---------------------------------------------------------------

// User is an account.
type User struct {
	ID        int64
	Username  string
	Password  string // encoded hash
	Disabled  bool
	CreatedAt time.Time
}

// CreateUser adds an account. With a non-empty invite, the invite is used up in
// the same transaction, so that it can never create two accounts.
func (s *Store) CreateUser(ctx context.Context, username, passwordHash, invite string) (User, error) {
	now := s.now()
	user := User{Username: username, Password: passwordHash, CreatedAt: now}
	err := s.tx(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `INSERT INTO users (username, password, created_at) VALUES (?, ?, ?)`, username, passwordHash, now.Unix())
		if isDuplicate(err) {
			return ErrTaken
		}
		if err != nil {
			return err
		}
		if user.ID, err = result.LastInsertId(); err != nil || invite == "" {
			return err
		}
		err = changed(tx.ExecContext(ctx, `UPDATE invites SET used_by = ?, used_at = ? WHERE hash = ? AND used_at IS NULL AND expires_at > ?`,
			user.ID, now.Unix(), auth.HashSecret(invite), now.Unix()))
		if errors.Is(err, ErrNotFound) {
			return ErrInvite
		}
		return err
	})
	return user, err
}

func scanUser(row interface{ Scan(...any) error }) (User, error) {
	var user User
	var created int64
	err := row.Scan(&user.ID, &user.Username, &user.Password, &user.Disabled, &created)
	user.CreatedAt = time.Unix(created, 0)
	return user, notFound(err)
}

const userColumns = `users.id, users.username, users.password, users.disabled, users.created_at`

// UserByName finds an account, ignoring letter case.
func (s *Store) UserByName(ctx context.Context, username string) (User, error) {
	return scanUser(s.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE username = ?`, username))
}

// Users lists all accounts.
func (s *Store) Users(ctx context.Context) ([]User, error) {
	return s.users(ctx, `SELECT `+userColumns+` FROM users ORDER BY username`)
}

func (s *Store) users(ctx context.Context, query string, args ...any) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var users []User
	for rows.Next() {
		user, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		users = append(users, user)
	}
	return users, rows.Err()
}

// SetPassword changes a password and ends every session except keep, which may
// be empty. Sign-ins that are under way and links to a new password end too.
func (s *Store) SetPassword(ctx context.Context, userID int64, passwordHash, keep string) error {
	return s.tx(ctx, func(tx *sql.Tx) error { return s.setPassword(ctx, tx, userID, passwordHash, keep) })
}

func (s *Store) setPassword(ctx context.Context, tx *sql.Tx, userID int64, passwordHash, keep string) error {
	if err := changed(tx.ExecContext(ctx, `UPDATE users SET password = ? WHERE id = ?`, passwordHash, userID)); err != nil {
		return err
	}
	_, err1 := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ? AND hash != ?`, userID, auth.HashSecret(keep))
	_, err2 := tx.ExecContext(ctx, `DELETE FROM tokens WHERE user_id = ?`, userID)
	return errors.Join(err1, err2)
}

// SetDisabled blocks or unblocks an account. Blocking ends its sessions.
func (s *Store) SetDisabled(ctx context.Context, userID int64, disabled bool) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if err := changed(tx.ExecContext(ctx, `UPDATE users SET disabled = ? WHERE id = ?`, disabled, userID)); err != nil || !disabled {
			return err
		}
		_, err1 := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID)
		_, err2 := tx.ExecContext(ctx, `DELETE FROM tokens WHERE user_id = ?`, userID)
		return errors.Join(err1, err2)
	})
}

// DeleteUser removes an account and everything recorded about it. The caller
// removes the files of the jobs whose IDs are returned.
func (s *Store) DeleteUser(ctx context.Context, userID int64) (jobs []string, err error) {
	err = s.tx(ctx, func(tx *sql.Tx) error {
		if jobs, err = ids(tx.QueryContext(ctx, `SELECT id FROM jobs WHERE user_id = ?`, userID)); err != nil {
			return err
		}
		return changed(tx.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, userID))
	})
	return jobs, err
}

func ids(rows *sql.Rows, err error) ([]string, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		list = append(list, id)
	}
	return list, rows.Err()
}

// --- Sessions ------------------------------------------------------------

// Sessions end after this long without use, and after this long in any case.
const (
	SessionIdle = 7 * 24 * time.Hour
	SessionMax  = 30 * 24 * time.Hour
)

// CreateSession starts a session and returns its secret.
func (s *Store) CreateSession(ctx context.Context, userID int64) (string, error) {
	secret, now := auth.NewSecret(), s.now().Unix()
	_, err := s.db.ExecContext(ctx, `INSERT INTO sessions (hash, user_id, created_at, seen_at) VALUES (?, ?, ?, ?)`,
		auth.HashSecret(secret), userID, now, now)
	return secret, errors.Join(err, s.saw(ctx, userID))
}

// SessionUser returns the user of a live session.
func (s *Store) SessionUser(ctx context.Context, secret string) (User, error) {
	now, hash := s.now(), auth.HashSecret(secret)
	user, err := scanUser(s.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM sessions JOIN users ON users.id = sessions.user_id
		WHERE sessions.hash = ? AND sessions.seen_at > ? AND sessions.created_at > ? AND NOT users.disabled`,
		hash, now.Add(-SessionIdle).Unix(), now.Add(-SessionMax).Unix()))
	if err != nil {
		return User{}, err
	}
	// Once an hour is enough, and avoids a write for every request.
	err = changed(s.db.ExecContext(ctx, `UPDATE sessions SET seen_at = ? WHERE hash = ? AND seen_at < ?`, now.Unix(), hash, now.Add(-time.Hour).Unix()))
	if errors.Is(err, ErrNotFound) {
		return user, nil
	}
	return user, errors.Join(err, s.saw(ctx, user.ID))
}

// DeleteSession ends a session.
func (s *Store) DeleteSession(ctx context.Context, secret string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE hash = ?`, auth.HashSecret(secret))
	return err
}

// --- Invites -------------------------------------------------------------

// CreateInvite returns a new single-use invite code.
func (s *Store) CreateInvite(ctx context.Context, note string, valid time.Duration) (string, error) {
	code, now := auth.NewSecret(), s.now()
	_, err := s.db.ExecContext(ctx, `INSERT INTO invites (hash, note, created_at, expires_at) VALUES (?, ?, ?, ?)`,
		auth.HashSecret(code), note, now.Unix(), now.Add(valid).Unix())
	return code, err
}

// InviteValid reports whether an invite could be used now.
func (s *Store) InviteValid(ctx context.Context, code string) (bool, error) {
	var ok bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM invites WHERE hash = ? AND used_at IS NULL AND expires_at > ?)`,
		auth.HashSecret(code), s.now().Unix()).Scan(&ok)
	return ok, err
}
