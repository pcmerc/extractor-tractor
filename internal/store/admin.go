package store

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"time"
)

// What admins need to look after the site. They see how much there is of everything,
// but which songs people have only once somebody reported one that was shared.
const adminSchema = `
CREATE TABLE IF NOT EXISTS admins (
	user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE
) STRICT;

-- The last day on which somebody used their account. Sessions know that too, but only
-- until they end.
CREATE TABLE IF NOT EXISTS seen (
	user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
	day     INTEGER NOT NULL
) STRICT;

-- What people say about songs that were shared with them. Reports exist only while
-- nobody has dealt with them, and go away with the song.
CREATE TABLE IF NOT EXISTS reports (
	id         INTEGER PRIMARY KEY,
	job_id     TEXT NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
	reporter   INTEGER REFERENCES users(id) ON DELETE SET NULL,
	reason     TEXT NOT NULL,
	text       TEXT NOT NULL,
	contact    TEXT NOT NULL,
	created_at INTEGER NOT NULL
) STRICT;
CREATE INDEX IF NOT EXISTS reports_job ON reports(job_id);

-- Songs that an admin doesn't want to be shared again.
CREATE TABLE IF NOT EXISTS barred (
	job_id TEXT PRIMARY KEY REFERENCES jobs(id) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;

-- What users should know about something that an admin did.
CREATE TABLE IF NOT EXISTS notices (
	id         INTEGER PRIMARY KEY,
	user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	kind       TEXT NOT NULL,
	title      TEXT NOT NULL,
	created_at INTEGER NOT NULL
) STRICT;
CREATE INDEX IF NOT EXISTS notices_user ON notices(user_id);
`

const (
	maxReportsSong = 20   // more than these say nothing new
	maxReports     = 2000 // for all songs together
	noticeTime     = 90 * 24 * time.Hour
)

// ErrBarred means that an admin ended the link to a song for good.
var ErrBarred = errors.New("this song can't be shared")

// --- Admins and accounts -----------------------------------------------------------

// SetAdmin makes somebody an admin, or an ordinary user again.
func (s *Store) SetAdmin(ctx context.Context, userID int64, admin bool) error {
	query := `DELETE FROM admins WHERE user_id = ?`
	if admin {
		query = `INSERT INTO admins (user_id) VALUES (?) ON CONFLICT DO NOTHING`
	}
	_, err := s.db.ExecContext(ctx, query, userID)
	return err
}

// IsAdmin reports whether somebody is an admin.
func (s *Store) IsAdmin(ctx context.Context, userID int64) (admin bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM admins WHERE user_id = ?)`, userID).Scan(&admin)
	return admin, err
}

// Admins lists all admins who can sign in.
func (s *Store) Admins(ctx context.Context) ([]User, error) {
	return s.users(ctx, `SELECT `+userColumns+` FROM users JOIN admins ON admins.user_id = users.id WHERE NOT users.disabled ORDER BY username`)
}

// saw notes that somebody used their account today.
func (s *Store) saw(ctx context.Context, userID int64) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO seen (user_id, day) VALUES (?, ?) ON CONFLICT DO UPDATE SET day = excluded.day WHERE day < excluded.day`, userID, s.day())
	return err
}

// Account is what admins see of a user.
type Account struct {
	User
	Admin      bool
	SecondStep bool
	Email      bool      // whether there is a confirmed address
	Seen       time.Time // the day; zero if unknown
	Jobs       []string  // IDs, to find out how much space they take
}

// Accounts lists up to limit accounts whose names contain search, in the order of
// their names, starting after the one called after.
func (s *Store) Accounts(ctx context.Context, search, after string, limit int) ([]Account, error) {
	pattern := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(search) + "%"
	rows, err := s.db.QueryContext(ctx, `SELECT `+userColumns+`,
			EXISTS (SELECT 1 FROM admins WHERE user_id = users.id),
			EXISTS (SELECT 1 FROM authenticators WHERE user_id = users.id) OR EXISTS (SELECT 1 FROM passkeys WHERE user_id = users.id),
			EXISTS (SELECT 1 FROM emails WHERE user_id = users.id),
			COALESCE((SELECT day FROM seen WHERE user_id = users.id), (SELECT MAX(seen_at) / 86400 FROM sessions WHERE user_id = users.id), 0),
			COALESCE((SELECT GROUP_CONCAT(id) FROM jobs WHERE user_id = users.id), '')
		FROM users WHERE username LIKE ? ESCAPE '\' AND username > ? ORDER BY username LIMIT ?`, pattern, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var accounts []Account
	for rows.Next() {
		var account Account
		var created, day int64
		var jobs string
		if err := rows.Scan(&account.ID, &account.Username, &account.Password, &account.Disabled, &created,
			&account.Admin, &account.SecondStep, &account.Email, &day, &jobs); err != nil {
			return nil, err
		}
		account.CreatedAt = time.Unix(created, 0)
		if day > 0 {
			account.Seen = time.Unix(day*86400, 0)
		}
		if jobs != "" {
			account.Jobs = strings.Split(jobs, ",")
		}
		accounts = append(accounts, account)
	}
	return accounts, rows.Err()
}

// Totals is how much there is on the site.
type Totals struct {
	Users, Songs, Waiting int
	Reported              int // songs
}

// Totals counts what there is on the site.
func (s *Store) Totals(ctx context.Context) (Totals, error) {
	var totals Totals
	err := s.db.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM users), (SELECT COUNT(*) FROM jobs),
			(SELECT COUNT(*) FROM jobs WHERE state IN ('queued', 'running')), (SELECT COUNT(DISTINCT job_id) FROM reports)`).
		Scan(&totals.Users, &totals.Songs, &totals.Waiting, &totals.Reported)
	return totals, err
}

// Reported counts the songs with open reports.
func (s *Store) Reported(ctx context.Context) (songs int, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT COUNT(DISTINCT job_id) FROM reports`).Scan(&songs)
	return songs, err
}

// --- Invites -------------------------------------------------------------------------

// Invite is a code that makes one account. The code itself isn't stored.
type Invite struct {
	ID        string // its hash, which is of no use for signing up
	Note      string
	CreatedAt time.Time
	ExpiresAt time.Time
	UsedBy    string // empty if it wasn't used, or if the account is gone
	UsedAt    time.Time
}

// Invites lists codes that can still be used and those that were, newest first.
func (s *Store) Invites(ctx context.Context) ([]Invite, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT hash, note, invites.created_at, expires_at, COALESCE(username, ''), COALESCE(used_at, 0)
		FROM invites LEFT JOIN users ON users.id = used_by WHERE used_at IS NOT NULL OR expires_at > ?
		ORDER BY used_at IS NOT NULL, invites.created_at DESC, hash LIMIT 200`, s.now().Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var invites []Invite
	for rows.Next() {
		var invite Invite
		var hash []byte
		var created, expires, used int64
		if err := rows.Scan(&hash, &invite.Note, &created, &expires, &invite.UsedBy, &used); err != nil {
			return nil, err
		}
		invite.ID, invite.CreatedAt, invite.ExpiresAt = hex.EncodeToString(hash), time.Unix(created, 0), time.Unix(expires, 0)
		if used > 0 {
			invite.UsedAt = time.Unix(used, 0)
		}
		invites = append(invites, invite)
	}
	return invites, rows.Err()
}

// DeleteInvite makes a code useless that nobody has used.
func (s *Store) DeleteInvite(ctx context.Context, id string) error {
	hash, err := hex.DecodeString(id)
	if err != nil {
		return ErrNotFound
	}
	return changed(s.db.ExecContext(ctx, `DELETE FROM invites WHERE hash = ? AND used_at IS NULL`, hash))
}

// --- Reports --------------------------------------------------------------------------

// Report is what somebody said about a song that was shared with them.
type Report struct {
	Reporter  string // empty if they weren't signed in
	Reason    string
	Text      string
	Contact   string
	CreatedAt time.Time
}

// AddReport stores a report about the song behind a link. The reporter is zero for
// somebody who isn't signed in; a user has one report per song. It returns how many the
// song has now, or a QuotaError if there are too many of them.
func (s *Store) AddReport(ctx context.Context, jobID string, reporter int64, report Report) (number int, err error) {
	err = s.tx(ctx, func(tx *sql.Tx) error {
		var who any
		if reporter != 0 {
			who = reporter
			if _, err := tx.ExecContext(ctx, `DELETE FROM reports WHERE job_id = ? AND reporter = ?`, jobID, reporter); err != nil {
				return err
			}
		}
		var all int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(job_id = ?), 0) FROM reports`, jobID).Scan(&all, &number); err != nil {
			return err
		}
		if number >= maxReportsSong || all >= maxReports {
			return &QuotaError{"reports"}
		}
		number++
		return changed(tx.ExecContext(ctx, `INSERT INTO reports (job_id, reporter, reason, text, contact, created_at) SELECT id, ?, ?, ?, ?, ? FROM jobs WHERE id = ?`,
			who, report.Reason, report.Text, report.Contact, s.now().Unix(), jobID))
	})
	return number, err
}

// ReportedSong is a song with open reports, oldest first.
type ReportedSong struct {
	Job
	Owner   User
	Reports []Report
}

// ReportedSongs lists the songs with open reports. Those that wait longest come first.
func (s *Store) ReportedSongs(ctx context.Context, limit int) ([]ReportedSong, error) {
	list, err := ids(s.db.QueryContext(ctx, `SELECT job_id FROM reports GROUP BY job_id ORDER BY MIN(id) LIMIT ?`, limit))
	if err != nil {
		return nil, err
	}
	var songs []ReportedSong
	for _, id := range list {
		song, err := s.ReportedSong(ctx, id)
		if errors.Is(err, ErrNotFound) {
			continue // somebody was quicker
		}
		if err != nil {
			return nil, err
		}
		songs = append(songs, song)
	}
	return songs, nil
}

const isReported = ` AND EXISTS (SELECT 1 FROM reports WHERE job_id = jobs.id)`

// ReportedSong returns a song if somebody reported it and nobody has dealt with that.
func (s *Store) ReportedSong(ctx context.Context, id string) (ReportedSong, error) {
	var song ReportedSong
	var err error
	if song.Job, err = scanJob(s.db.QueryRowContext(ctx, `SELECT `+jobColumns+` FROM jobs WHERE id = ?`+isReported, id)); err != nil {
		return song, err
	}
	if song.Owner, err = scanUser(s.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE id = ?`, song.UserID)); err != nil {
		return song, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT COALESCE(username, ''), reason, text, contact, reports.created_at
		FROM reports LEFT JOIN users ON users.id = reporter WHERE job_id = ? ORDER BY reports.id`, id)
	if err != nil {
		return song, err
	}
	defer rows.Close()
	for rows.Next() {
		var report Report
		var created int64
		if err := rows.Scan(&report.Reporter, &report.Reason, &report.Text, &report.Contact, &created); err != nil {
			return song, err
		}
		report.CreatedAt = time.Unix(created, 0)
		song.Reports = append(song.Reports, report)
	}
	return song, rows.Err()
}

// DismissReports closes the reports about a song and changes nothing else.
func (s *Store) DismissReports(ctx context.Context, id string) error {
	return changed(s.db.ExecContext(ctx, `DELETE FROM reports WHERE job_id = ?`, id))
}

// Kinds of notices.
const (
	NoticeDeleted = "deleted" // the song with this title
	NoticeBarred  = "barred"  // the link to it ended for good
	NoticeLink    = "link"    // there was a link to a new password
)

// BarReported ends the link to a reported song for good and tells its owner.
func (s *Store) BarReported(ctx context.Context, id string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if err := s.noticeAbout(ctx, tx, id, NoticeBarred); err != nil {
			return err
		}
		_, err1 := tx.ExecContext(ctx, `INSERT INTO barred (job_id) VALUES (?) ON CONFLICT DO NOTHING`, id)
		_, err2 := tx.ExecContext(ctx, `DELETE FROM shares WHERE job_id = ?`, id)
		_, err3 := tx.ExecContext(ctx, `DELETE FROM reports WHERE job_id = ?`, id)
		return errors.Join(err1, err2, err3)
	})
}

// DeleteReported deletes a reported song and tells its owner. The caller removes the
// files.
func (s *Store) DeleteReported(ctx context.Context, id string) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if err := s.noticeAbout(ctx, tx, id, NoticeDeleted); err != nil {
			return err
		}
		return changed(tx.ExecContext(ctx, `DELETE FROM jobs WHERE id = ?`, id))
	})
}

func (s *Store) noticeAbout(ctx context.Context, tx *sql.Tx, id, kind string) error {
	return changed(tx.ExecContext(ctx, `INSERT INTO notices (user_id, kind, title, created_at) SELECT user_id, ?, title, ? FROM jobs WHERE id = ?`+isReported, kind, s.now().Unix(), id))
}

// --- Notices ----------------------------------------------------------------------------

// Notice tells a user about something that an admin did.
type Notice struct {
	Kind      string
	Title     string
	CreatedAt time.Time
}

// AddNotice leaves a notice that isn't about a song.
func (s *Store) AddNotice(ctx context.Context, userID int64, kind string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO notices (user_id, kind, title, created_at) VALUES (?, ?, '', ?)`, userID, kind, s.now().Unix())
	return err
}

// Notices lists the newest notices that a user hasn't put away.
func (s *Store) Notices(ctx context.Context, userID int64) ([]Notice, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT kind, title, created_at FROM notices WHERE user_id = ? ORDER BY id DESC LIMIT 10`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var notices []Notice
	for rows.Next() {
		var notice Notice
		var created int64
		if err := rows.Scan(&notice.Kind, &notice.Title, &created); err != nil {
			return nil, err
		}
		notice.CreatedAt = time.Unix(created, 0)
		notices = append(notices, notice)
	}
	return notices, rows.Err()
}

// ClearNotices puts all notices of a user away.
func (s *Store) ClearNotices(ctx context.Context, userID int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM notices WHERE user_id = ?`, userID)
	return err
}
