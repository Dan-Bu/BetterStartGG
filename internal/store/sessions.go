package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Session is a logged-in device. Tokens never leave the server: browsers
// only hold an opaque cookie whose sha256 is IDHash.
type Session struct {
	IDHash       string
	UserID       string
	GamerTag     string
	Scopes       string
	AccessToken  string
	RefreshToken string
	ExpiresAt    int64
	IsTO         bool
	Device       string
	CreatedAt    int64
	LastSeen     int64
}

const sessionCols = `id_hash, user_id, gamer_tag, scopes, access_token, refresh_token, expires_at,
	is_to, device, created_at, last_seen`

func scanSession(sc interface{ Scan(...any) error }) (Session, error) {
	var s Session
	err := sc.Scan(&s.IDHash, &s.UserID, &s.GamerTag, &s.Scopes, &s.AccessToken, &s.RefreshToken,
		&s.ExpiresAt, &s.IsTO, &s.Device, &s.CreatedAt, &s.LastSeen)
	if errors.Is(err, sql.ErrNoRows) {
		return s, ErrNotFound
	}
	return s, err
}

// CreateSession stores a new session.
func (s *Store) CreateSession(ctx context.Context, se Session) error {
	now := time.Now().Unix()
	_, err := s.db.ExecContext(ctx, `INSERT INTO sessions(`+sessionCols+`) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		se.IDHash, se.UserID, se.GamerTag, se.Scopes, se.AccessToken, se.RefreshToken, se.ExpiresAt,
		se.IsTO, se.Device, now, now)
	return err
}

// SessionByHash returns a session, or ErrNotFound.
func (s *Store) SessionByHash(ctx context.Context, idHash string) (Session, error) {
	return scanSession(s.db.QueryRowContext(ctx, `SELECT `+sessionCols+` FROM sessions WHERE id_hash = ?`, idHash))
}

// TouchSession records activity.
func (s *Store) TouchSession(ctx context.Context, idHash string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET last_seen = ? WHERE id_hash = ?`, time.Now().Unix(), idHash)
	return err
}

// UpdateSessionTokens stores refreshed tokens.
func (s *Store) UpdateSessionTokens(ctx context.Context, idHash, access, refresh string, expiresAt int64) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE sessions SET access_token = ?, refresh_token = ?, expires_at = ? WHERE id_hash = ?`,
		access, refresh, expiresAt, idHash)
	return err
}

// SetSessionTO records whether the session's user administers the tournament.
func (s *Store) SetSessionTO(ctx context.Context, idHash string, isTO bool) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET is_to = ? WHERE id_hash = ?`, isTO, idHash)
	return err
}

// DeleteSession logs a device out.
func (s *Store) DeleteSession(ctx context.Context, idHash string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id_hash = ?`, idHash)
	return err
}

// LatestTOSession returns the most recently active TO session (its token
// polls start.gg), or ErrNotFound.
func (s *Store) LatestTOSession(ctx context.Context) (Session, error) {
	return scanSession(s.db.QueryRowContext(ctx,
		`SELECT `+sessionCols+` FROM sessions WHERE is_to = 1 ORDER BY last_seen DESC LIMIT 1`))
}

// AllSessions lists sessions (for re-checking TO rights).
func (s *Store) AllSessions(ctx context.Context) ([]Session, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+sessionCols+` FROM sessions`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Session
	for rows.Next() {
		se, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, se)
	}
	return out, rows.Err()
}
