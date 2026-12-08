package store

import (
	"context"
	"encoding/json"
)

// SetClaim is a bracket result a player reported. It goes to start.gg only
// once the opponent or a TO confirms it.
type SetClaim struct {
	GroupID    string          `json:"groupId"`
	Identifier string          `json:"identifier"`
	UserID     string          `json:"userId"`
	EntrantID  string          `json:"entrantId"`
	Tag        string          `json:"tag"`
	Report     json.RawMessage `json:"report"`
	State      string          `json:"state"`
	DisputedBy string          `json:"disputedBy,omitempty"`
	CreatedAt  int64           `json:"createdAt"` // Unix ms
}

// SaveClaim inserts or replaces the claim for a set.
func (s *Store) SaveClaim(ctx context.Context, c SetClaim) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO set_claims
		(group_id, identifier, user_id, entrant_id, tag, report, state, disputed_by, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.GroupID, c.Identifier, c.UserID, c.EntrantID, c.Tag, string(c.Report), c.State, c.DisputedBy, c.CreatedAt)
	return err
}

// DeleteClaim removes the claim for a set; it reports whether there was one.
func (s *Store) DeleteClaim(ctx context.Context, groupID, identifier string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM set_claims WHERE group_id = ? AND identifier = ?`, groupID, identifier)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// Claim returns the claim for a set, or ErrNotFound.
func (s *Store) Claim(ctx context.Context, groupID, identifier string) (SetClaim, error) {
	cs, err := s.claims(ctx, `WHERE group_id = ? AND identifier = ?`, groupID, identifier)
	if err != nil {
		return SetClaim{}, err
	}
	if len(cs) == 0 {
		return SetClaim{}, ErrNotFound
	}
	return cs[0], nil
}

// Claims returns all open claims, oldest first.
func (s *Store) Claims(ctx context.Context) ([]SetClaim, error) {
	return s.claims(ctx, `ORDER BY created_at`)
}

func (s *Store) claims(ctx context.Context, where string, args ...any) ([]SetClaim, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT group_id, identifier, user_id, entrant_id, tag, report, state, disputed_by, created_at
		FROM set_claims `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SetClaim{}
	for rows.Next() {
		var c SetClaim
		var rep string
		if err := rows.Scan(&c.GroupID, &c.Identifier, &c.UserID, &c.EntrantID, &c.Tag, &rep, &c.State, &c.DisputedBy, &c.CreatedAt); err != nil {
			return nil, err
		}
		c.Report = json.RawMessage(rep)
		out = append(out, c)
	}
	return out, rows.Err()
}
