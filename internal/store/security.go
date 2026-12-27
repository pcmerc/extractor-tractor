package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/pcmerc/extractor-tractor/internal/auth"
)

// How people get back into their account, and what they need besides the password.
// Everything that opens an account is stored as a hash, or only as its public half.
// The secret of an authenticator app has to be readable, so it comes here encrypted.
const securitySchema = `
-- Confirmed addresses. One address may belong to several accounts.
CREATE TABLE IF NOT EXISTS emails (
	user_id      INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
	address      TEXT NOT NULL COLLATE NOCASE,
	confirmed_at INTEGER NOT NULL
) STRICT;
CREATE INDEX IF NOT EXISTS emails_address ON emails(address);

-- Random secrets that allow one thing, once, for a short time.
CREATE TABLE IF NOT EXISTS tokens (
	hash       BLOB PRIMARY KEY,
	user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	kind       TEXT NOT NULL,
	data       TEXT NOT NULL,
	attempts   INTEGER NOT NULL DEFAULT 0,
	expires_at INTEGER NOT NULL
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS tokens_user ON tokens(user_id, kind);

CREATE TABLE IF NOT EXISTS recovery_codes (
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	hash    BLOB NOT NULL,
	PRIMARY KEY (user_id, hash)
) STRICT, WITHOUT ROWID;

-- Authenticator apps. The last period whose code was used keeps codes from being used
-- twice, and the number of wrong ones since then ends guessing.
CREATE TABLE IF NOT EXISTS authenticators (
	user_id  INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
	secret   BLOB NOT NULL,
	period   INTEGER NOT NULL,
	failures INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE TABLE IF NOT EXISTS passkeys (
	id         BLOB PRIMARY KEY,
	user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	name       TEXT NOT NULL,
	key        BLOB NOT NULL,
	algorithm  INTEGER NOT NULL,
	count      INTEGER NOT NULL,
	transports TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	used_at    INTEGER
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS passkeys_user ON passkeys(user_id);
`

// Kinds of tokens.
const (
	TokenReset         = "reset"         // sets a new password; the data is who made it
	TokenEmail         = "email"         // confirms the address in the data
	TokenSecond        = "second"        // the password was right, the second step is to come
	TokenAuthenticator = "authenticator" // the encrypted secret of an app that is being set up
	TokenPasskey       = "passkey"       // the challenge for a new passkey
)

// MaxPasskeys is how many one user can have.
const MaxPasskeys = 10

// maxFailures is how many codes from an app can be wrong in a row. After that, only a
// passkey or a recovery code helps. Guessing has a chance of 1 in 3000 until then.
const maxFailures = 100

// ErrLocked means that too many codes were wrong.
var ErrLocked = errors.New("too many wrong codes")

// Security is what a user has set up.
type Security struct {
	Email         string // empty if there is none
	RecoveryCodes int    // unused ones
	Authenticator bool
	Passkeys      []Passkey
}

// SecondStep reports whether the password alone isn't enough.
func (s Security) SecondStep() bool { return s.Authenticator || len(s.Passkeys) > 0 }

// Recoverable reports whether the user could get back in without the password.
func (s Security) Recoverable() bool { return s.Email != "" || s.RecoveryCodes > 0 }

// Passkey is the public half of a passkey.
type Passkey struct {
	auth.Passkey
	Name       string
	Transports []string // how the browser can reach the device
	CreatedAt  time.Time
	UsedAt     time.Time // zero if never
}

// Security returns what the user has set up.
func (s *Store) Security(ctx context.Context, userID int64) (Security, error) {
	var security Security
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE((SELECT address FROM emails WHERE user_id = ?1), ''),
			(SELECT COUNT(*) FROM recovery_codes WHERE user_id = ?1), EXISTS (SELECT 1 FROM authenticators WHERE user_id = ?1)`, userID).
		Scan(&security.Email, &security.RecoveryCodes, &security.Authenticator); err != nil {
		return security, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, key, algorithm, count, transports, created_at, COALESCE(used_at, 0) FROM passkeys WHERE user_id = ? ORDER BY created_at, id`, userID)
	if err != nil {
		return security, err
	}
	defer rows.Close()
	for rows.Next() {
		var key Passkey
		var transports string
		var created, used int64
		if err := rows.Scan(&key.ID, &key.Name, &key.Key, &key.Algorithm, &key.Count, &transports, &created, &used); err != nil {
			return security, err
		}
		if transports != "" {
			key.Transports = strings.Split(transports, ",")
		}
		key.CreatedAt = time.Unix(created, 0)
		if used > 0 {
			key.UsedAt = time.Unix(used, 0)
		}
		security.Passkeys = append(security.Passkeys, key)
	}
	return security, rows.Err()
}

// EndSessions signs the user out everywhere except in keep, which may be empty.
func (s *Store) EndSessions(ctx context.Context, userID int64, keep string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ? AND hash != ?`, userID, auth.HashSecret(keep))
	return err
}

// --- Tokens ----------------------------------------------------------------

// CreateToken returns a new secret that can be used once. It replaces older ones of
// its kind, except where several are needed: sign-ins on different devices, and links
// to a new password, or anybody could make somebody else's link useless.
func (s *Store) CreateToken(ctx context.Context, userID int64, kind, data string, valid time.Duration) (string, error) {
	secret := auth.NewSecret()
	return secret, s.tx(ctx, func(tx *sql.Tx) error {
		if kind != TokenSecond && kind != TokenReset {
			if _, err := tx.ExecContext(ctx, `DELETE FROM tokens WHERE user_id = ? AND kind = ?`, userID, kind); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO tokens (hash, user_id, kind, data, expires_at) VALUES (?, ?, ?, ?, ?)`,
			auth.HashSecret(secret), userID, kind, data, s.now().Add(valid).Unix())
		return err
	})
}

const validToken = `hash = ? AND kind = ? AND expires_at > ? AND user_id IN (SELECT id FROM users WHERE disabled = 0)`

// Token returns whose secret this is, and the data that belongs to it. It stays valid.
func (s *Store) Token(ctx context.Context, secret, kind string) (User, string, error) {
	return s.token(ctx, s.db, `SELECT user_id, data FROM tokens WHERE `+validToken, auth.HashSecret(secret), kind, s.now().Unix())
}

// UseToken is Token for the last time.
func (s *Store) UseToken(ctx context.Context, secret, kind string) (user User, data string, err error) {
	err = s.tx(ctx, func(tx *sql.Tx) error {
		user, data, err = s.useToken(ctx, tx, secret, kind)
		return err
	})
	return user, data, err
}

// TryToken is Token for something that can go wrong, and may do so only a few times.
func (s *Store) TryToken(ctx context.Context, secret, kind string, attempts int) (user User, err error) {
	err = s.tx(ctx, func(tx *sql.Tx) error {
		user, _, err = s.token(ctx, tx, `UPDATE tokens SET attempts = attempts + 1 WHERE `+validToken+` AND attempts < ? RETURNING user_id, data`,
			auth.HashSecret(secret), kind, s.now().Unix(), attempts)
		return err
	})
	return user, err
}

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (s *Store) token(ctx context.Context, db querier, query string, args ...any) (User, string, error) {
	var id int64
	var data string
	if err := db.QueryRowContext(ctx, query, args...).Scan(&id, &data); err != nil {
		return User{}, "", notFound(err)
	}
	user, err := scanUser(db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE id = ?`, id))
	return user, data, err
}

func (s *Store) useToken(ctx context.Context, tx *sql.Tx, secret, kind string) (User, string, error) {
	return s.token(ctx, tx, `DELETE FROM tokens WHERE `+validToken+` RETURNING user_id, data`, auth.HashSecret(secret), kind, s.now().Unix())
}

// --- Ways back in ----------------------------------------------------------

// ConfirmEmail sets the address that the token is for, and returns it and the one
// that the user had before.
func (s *Store) ConfirmEmail(ctx context.Context, secret string) (user User, address, before string, err error) {
	err = s.tx(ctx, func(tx *sql.Tx) error {
		if user, address, err = s.useToken(ctx, tx, secret, TokenEmail); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT address FROM emails WHERE user_id = ?), '')`, user.ID).Scan(&before); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO emails (user_id, address, confirmed_at) VALUES (?, ?, ?)
			ON CONFLICT (user_id) DO UPDATE SET address = excluded.address, confirmed_at = excluded.confirmed_at`, user.ID, address, s.now().Unix())
		return err
	})
	return user, address, before, err
}

// RemoveEmail forgets the user's address, also one that isn't confirmed yet, and
// makes links useless that were sent there.
func (s *Store) RemoveEmail(ctx context.Context, userID int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		_, err1 := tx.ExecContext(ctx, `DELETE FROM emails WHERE user_id = ?`, userID)
		_, err2 := tx.ExecContext(ctx, `DELETE FROM tokens WHERE user_id = ? AND kind IN ('email', 'reset')`, userID)
		return errors.Join(err1, err2)
	})
}

// UsersByEmail returns the accounts with this confirmed address that aren't blocked.
func (s *Store) UsersByEmail(ctx context.Context, address string) ([]User, error) {
	return s.users(ctx, `SELECT `+userColumns+` FROM users WHERE disabled = 0 AND id IN (SELECT user_id FROM emails WHERE address = ?) ORDER BY username LIMIT 10`, address)
}

// NewRecoveryCodes returns new codes, which replace all older ones. With ifNone, it
// returns nothing if the user has codes already.
func (s *Store) NewRecoveryCodes(ctx context.Context, userID int64, ifNone bool) (codes []string, err error) {
	err = s.tx(ctx, func(tx *sql.Tx) error {
		codes, err = s.newCodes(ctx, tx, userID, ifNone)
		return err
	})
	return codes, err
}

func (s *Store) newCodes(ctx context.Context, tx *sql.Tx, userID int64, ifNone bool) ([]string, error) {
	var has bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM recovery_codes WHERE user_id = ?)`, userID).Scan(&has); err != nil || has && ifNone {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM recovery_codes WHERE user_id = ?`, userID); err != nil {
		return nil, err
	}
	var codes []string
	for range auth.RecoveryCodes {
		code := auth.NewRecoveryCode()
		if _, err := tx.ExecContext(ctx, `INSERT INTO recovery_codes (user_id, hash) VALUES (?, ?)`, userID, auth.HashSecret(auth.CleanCode(code))); err != nil {
			return nil, err
		}
		codes = append(codes, code)
	}
	return codes, nil
}

// UseRecoveryCode uses up one of the user's codes, or returns ErrNotFound.
func (s *Store) UseRecoveryCode(ctx context.Context, userID int64, code string) error {
	return changed(s.db.ExecContext(ctx, `DELETE FROM recovery_codes WHERE user_id = ? AND hash = ?`, userID, auth.HashSecret(auth.CleanCode(code))))
}

// RecoveryCodeUser returns the user with this name if the code is one of theirs. The
// code stays valid. It takes the same time whatever is wrong.
func (s *Store) RecoveryCodeUser(ctx context.Context, username, code string) (User, error) {
	return scanUser(s.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users JOIN recovery_codes ON recovery_codes.user_id = users.id
		WHERE users.username = ? AND users.disabled = 0 AND recovery_codes.hash = ?`, username, auth.HashSecret(auth.CleanCode(code))))
}

// ResetPassword sets a new password with a link, or with a recovery code of userID if
// the link is empty. It ends all sessions, and uses up the link or the code.
func (s *Store) ResetPassword(ctx context.Context, link string, userID int64, code, passwordHash string) (user User, err error) {
	err = s.tx(ctx, func(tx *sql.Tx) error {
		if link != "" {
			if user, _, err = s.useToken(ctx, tx, link, TokenReset); err != nil {
				return err
			}
			userID = user.ID
		} else {
			if err := changed(tx.ExecContext(ctx, `DELETE FROM recovery_codes WHERE user_id = ? AND hash = ?`, userID, auth.HashSecret(auth.CleanCode(code)))); err != nil {
				return err
			}
			if user, err = scanUser(tx.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE id = ? AND disabled = 0`, userID)); err != nil {
				return err
			}
		}
		return s.setPassword(ctx, tx, userID, passwordHash, "")
	})
	return user, err
}

// --- The second step -------------------------------------------------------

// SetAuthenticator turns on codes from an app, or replaces the app. The secret is
// encrypted by the caller. The period is that of the code that was used to try it.
func (s *Store) SetAuthenticator(ctx context.Context, userID int64, secret []byte, period int64) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO authenticators (user_id, secret, period) VALUES (?, ?, ?)
		ON CONFLICT (user_id) DO UPDATE SET secret = excluded.secret, period = excluded.period, failures = 0`, userID, secret, period)
	return err
}

// Authenticator returns the encrypted secret, or ErrLocked after too many wrong codes.
func (s *Store) Authenticator(ctx context.Context, userID int64) ([]byte, error) {
	var secret []byte
	var failures int
	if err := s.db.QueryRowContext(ctx, `SELECT secret, failures FROM authenticators WHERE user_id = ?`, userID).Scan(&secret, &failures); err != nil {
		return nil, notFound(err)
	}
	if failures >= maxFailures {
		return nil, ErrLocked
	}
	return secret, nil
}

// UseAuthenticator notes that the code of this period was used, or returns
// ErrNotFound if that one or a later one was used before.
func (s *Store) UseAuthenticator(ctx context.Context, userID, period int64) error {
	return changed(s.db.ExecContext(ctx, `UPDATE authenticators SET period = ?1, failures = 0 WHERE user_id = ?2 AND period < ?1 AND failures < ?3`, period, userID, maxFailures))
}

// FailAuthenticator notes a wrong code.
func (s *Store) FailAuthenticator(ctx context.Context, userID int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE authenticators SET failures = failures + 1 WHERE user_id = ?`, userID)
	return err
}

// RemoveAuthenticator turns off codes from an app.
func (s *Store) RemoveAuthenticator(ctx context.Context, userID int64) error {
	return changed(s.db.ExecContext(ctx, `DELETE FROM authenticators WHERE user_id = ?`, userID))
}

// AddPasskey stores a new passkey. If the user has too many, that is ErrQuota.
func (s *Store) AddPasskey(ctx context.Context, userID int64, key Passkey) error {
	err := changed(s.db.ExecContext(ctx, `INSERT INTO passkeys (id, user_id, name, key, algorithm, count, transports, created_at)
		SELECT ?, ?, ?, ?, ?, ?, ?, ? WHERE (SELECT COUNT(*) FROM passkeys WHERE user_id = ?) < ?`,
		key.ID, userID, key.Name, key.Key, key.Algorithm, key.Count, strings.Join(key.Transports, ","), s.now().Unix(), userID, MaxPasskeys))
	switch {
	case isDuplicate(err):
		return ErrTaken
	case errors.Is(err, ErrNotFound):
		return &QuotaError{"passkeys"}
	}
	return err
}

// UsePasskey notes that a passkey was used. If the count changed since it was read,
// two devices have it, and that is ErrNotFound.
func (s *Store) UsePasskey(ctx context.Context, userID int64, key auth.Passkey, count uint32) error {
	return changed(s.db.ExecContext(ctx, `UPDATE passkeys SET count = ?, used_at = ? WHERE id = ? AND user_id = ? AND count = ?`, count, s.now().Unix(), key.ID, userID, key.Count))
}

// RemovePasskey removes one of the user's passkeys.
func (s *Store) RemovePasskey(ctx context.Context, userID int64, id []byte) error {
	return changed(s.db.ExecContext(ctx, `DELETE FROM passkeys WHERE id = ? AND user_id = ?`, id, userID))
}

// RemoveSecondStep makes the password enough again.
func (s *Store) RemoveSecondStep(ctx context.Context, userID int64) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		_, err1 := tx.ExecContext(ctx, `DELETE FROM authenticators WHERE user_id = ?`, userID)
		_, err2 := tx.ExecContext(ctx, `DELETE FROM passkeys WHERE user_id = ?`, userID)
		return errors.Join(err1, err2)
	})
}
