package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

var (
	// ErrTooManyPasskeys is returned when a user holds the maximum already.
	ErrTooManyPasskeys = errors.New("too many passkeys")
	// ErrPasskeyCounter is returned when the signature counter of a passkey
	// did not advance: a copy of the key may be in use.
	ErrPasskeyCounter = errors.New("the passkey's signature counter did not advance")
)

// Passkey confirms dangerous operations of its user (ARCHITECTURE 10.13).
type Passkey struct {
	// ID names the passkey in the console and the API.
	ID           string
	GitHubUserID int64
	// Login is the user's login when the passkey was registered.
	Login string
	Name  string

	CredentialID []byte
	PublicKey    []byte
	Algorithm    int
	SignCount    uint32

	CreatedAt  time.Time
	LastUsedAt *time.Time
}

const passkeyColumns = `id, github_user_id, login, name, credential_id, public_key, algorithm,
	sign_count, created_at, last_used_at`

func scanPasskey(row interface{ Scan(...any) error }) (Passkey, error) {
	var (
		p        Passkey
		created  int64
		lastUsed sql.NullInt64
	)
	if err := row.Scan(&p.ID, &p.GitHubUserID, &p.Login, &p.Name, &p.CredentialID, &p.PublicKey,
		&p.Algorithm, &p.SignCount, &created, &lastUsed); err != nil {
		return Passkey{}, err
	}
	p.CreatedAt, p.LastUsedAt = fromMillis(created), fromNullMillis(lastUsed)
	return p, nil
}

// AddPasskey stores a new passkey. It returns ErrTooManyPasskeys when its
// user has max already, and ErrConflict when the credential is registered.
func (s *Store) AddPasskey(ctx context.Context, p Passkey, max int) error {
	if p.ID == "" || len(p.CredentialID) == 0 {
		return errors.New("add passkey: empty id")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("add passkey: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // a no-op after Commit
	var count int
	if err := tx.QueryRowContext(ctx,
		`SELECT count(*) FROM passkeys WHERE github_user_id = ?`, p.GitHubUserID).Scan(&count); err != nil {
		return fmt.Errorf("add passkey: %w", err)
	}
	if count >= max {
		return ErrTooManyPasskeys
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO passkeys (id, github_user_id, login, name, credential_id, public_key, algorithm, sign_count, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.GitHubUserID, p.Login, p.Name, p.CredentialID, p.PublicKey, p.Algorithm, p.SignCount, toMillis(p.CreatedAt))
	if isUniqueViolation(err) {
		return ErrConflict
	}
	if err != nil {
		return fmt.Errorf("add passkey: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("add passkey: %w", err)
	}
	return nil
}

// ListPasskeys returns the passkeys of a user, oldest first.
func (s *Store) ListPasskeys(ctx context.Context, githubUserID int64) ([]Passkey, error) {
	rows, err := s.ro.QueryContext(ctx,
		`SELECT `+passkeyColumns+` FROM passkeys WHERE github_user_id = ? ORDER BY created_at, id`, githubUserID)
	if err != nil {
		return nil, fmt.Errorf("list passkeys: %w", err)
	}
	defer rows.Close()
	var out []Passkey
	for rows.Next() {
		p, err := scanPasskey(rows)
		if err != nil {
			return nil, fmt.Errorf("list passkeys: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list passkeys: %w", err)
	}
	return out, nil
}

// HasPasskey reports whether the user registered a passkey.
func (s *Store) HasPasskey(ctx context.Context, githubUserID int64) (bool, error) {
	var has bool
	if err := s.ro.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM passkeys WHERE github_user_id = ?)`, githubUserID).Scan(&has); err != nil {
		return false, fmt.Errorf("look for passkeys: %w", err)
	}
	return has, nil
}

// UsePasskey records a verified use of a passkey in a session: the
// signature counter and the time the session was confirmed. It returns
// ErrPasskeyCounter, recording nothing, when the counter did not advance,
// and ErrNotFound when the passkey or the session is gone. A counter that
// stays at zero belongs to a passkey without one.
func (s *Store) UsePasskey(ctx context.Context, id string, signCount uint32, sessionTokenHash string, at time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("use passkey: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // a no-op after Commit
	var stored uint32
	err = tx.QueryRowContext(ctx, `SELECT sign_count FROM passkeys WHERE id = ?`, id).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("use passkey: %w", err)
	}
	if (stored != 0 || signCount != 0) && signCount <= stored {
		return ErrPasskeyCounter
	}
	if _, err := tx.ExecContext(ctx, `UPDATE passkeys SET sign_count = ?, last_used_at = ? WHERE id = ?`,
		signCount, toMillis(at), id); err != nil {
		return fmt.Errorf("use passkey: %w", err)
	}
	if err := confirmSession(ctx, tx, sessionTokenHash, at); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("use passkey: %w", err)
	}
	return nil
}

// ConfirmSession records that a passkey confirmed the session's user.
func (s *Store) ConfirmSession(ctx context.Context, tokenHash string, at time.Time) error {
	return confirmSession(ctx, s.db, tokenHash, at)
}

func confirmSession(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, tokenHash string, at time.Time) error {
	res, err := db.ExecContext(ctx, `UPDATE sessions SET confirmed_at = ? WHERE token_hash = ?`, toMillis(at), tokenHash)
	if err != nil {
		return fmt.Errorf("confirm session: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("confirm session: %w", err)
	} else if n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeletePasskey removes a passkey of a user. It returns ErrNotFound when
// the user has no such passkey.
func (s *Store) DeletePasskey(ctx context.Context, githubUserID int64, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM passkeys WHERE id = ? AND github_user_id = ?`, id, githubUserID)
	if err != nil {
		return fmt.Errorf("delete passkey: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("delete passkey: %w", err)
	} else if n == 0 {
		return ErrNotFound
	}
	return nil
}

// PasskeyUser is a user with registered passkeys.
type PasskeyUser struct {
	GitHubUserID int64
	// Login is the one of the user's newest passkey.
	Login string
	Count int
}

// PasskeyUsers lists the users with passkeys, by login.
func (s *Store) PasskeyUsers(ctx context.Context) ([]PasskeyUser, error) {
	rows, err := s.ro.QueryContext(ctx,
		`SELECT p.github_user_id,
		        (SELECT login FROM passkeys WHERE github_user_id = p.github_user_id ORDER BY created_at DESC, id LIMIT 1) AS name,
		        count(*)
		 FROM passkeys p GROUP BY p.github_user_id ORDER BY name, p.github_user_id`)
	if err != nil {
		return nil, fmt.Errorf("list users with passkeys: %w", err)
	}
	defer rows.Close()
	var out []PasskeyUser
	for rows.Next() {
		var u PasskeyUser
		if err := rows.Scan(&u.GitHubUserID, &u.Login, &u.Count); err != nil {
			return nil, fmt.Errorf("list users with passkeys: %w", err)
		}
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list users with passkeys: %w", err)
	}
	return out, nil
}

// ResetPasskeys deletes every passkey of a user and ends its sessions. It
// reports how many passkeys it deleted.
func (s *Store) ResetPasskeys(ctx context.Context, githubUserID int64) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("reset passkeys: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // a no-op after Commit
	res, err := tx.ExecContext(ctx, `DELETE FROM passkeys WHERE github_user_id = ?`, githubUserID)
	if err != nil {
		return 0, fmt.Errorf("reset passkeys: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("reset passkeys: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE github_user_id = ?`, githubUserID); err != nil {
		return 0, fmt.Errorf("reset passkeys: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("reset passkeys: %w", err)
	}
	return int(n), nil
}
