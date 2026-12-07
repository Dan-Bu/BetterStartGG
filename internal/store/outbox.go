package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// GetSet returns one stored set, or ErrNotFound.
func (s *Store) GetSet(ctx context.Context, groupID, identifier string) (SetRow, error) {
	var r SetRow
	var data string
	err := s.db.QueryRowContext(ctx,
		`SELECT group_id, identifier, id, state, updated_at, data FROM sets WHERE group_id = ? AND identifier = ?`,
		groupID, identifier).Scan(&r.GroupID, &r.Identifier, &r.ID, &r.State, &r.UpdatedAt, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	r.Data = json.RawMessage(data)
	return r, err
}

// PutSet writes a set unconditionally (local optimistic changes and
// authoritative mutation responses).
func (s *Store) PutSet(ctx context.Context, r SetRow) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO sets(group_id, identifier, id, state, updated_at, data) VALUES(?, ?, ?, ?, ?, ?)
		 ON CONFLICT(group_id, identifier) DO UPDATE SET
		   id = excluded.id, state = excluded.state, updated_at = excluded.updated_at, data = excluded.data`,
		r.GroupID, r.Identifier, r.ID, r.State, r.UpdatedAt, string(r.Data))
	return err
}

// Outbox statuses.
const (
	OutboxPending   = "pending"   // waiting to be sent
	OutboxDone      = "done"      // applied on start.gg
	OutboxConflict  = "conflict"  // start.gg changed meanwhile; TO decides
	OutboxFailed    = "failed"    // start.gg rejected it
	OutboxCancelled = "cancelled" // discarded by the TO
)

// OutboxItem is one queued start.gg action.
type OutboxItem struct {
	ID           int64           `json:"id"`
	CreatedAt    int64           `json:"createdAt"`
	Kind         string          `json:"kind"`
	GroupID      string          `json:"groupId"`
	Identifier   string          `json:"identifier"`
	Payload      json.RawMessage `json:"payload"`
	ActorSession string          `json:"-"`
	ActorName    string          `json:"actorName"`
	BaseState    int             `json:"baseState"`
	BaseWinner   *int64          `json:"baseWinner,omitempty"`
	Status       string          `json:"status"`
	Attempts     int             `json:"attempts"`
	LastError    string          `json:"lastError,omitempty"`
	DoneAt       *int64          `json:"doneAt,omitempty"`
}

const outboxCols = `id, created_at, kind, group_id, identifier, payload, actor_session, actor_name,
	base_state, base_winner, status, attempts, last_error, done_at`

func scanOutbox(sc interface{ Scan(...any) error }) (OutboxItem, error) {
	var it OutboxItem
	var payload string
	err := sc.Scan(&it.ID, &it.CreatedAt, &it.Kind, &it.GroupID, &it.Identifier, &payload, &it.ActorSession,
		&it.ActorName, &it.BaseState, &it.BaseWinner, &it.Status, &it.Attempts, &it.LastError, &it.DoneAt)
	it.Payload = json.RawMessage(payload)
	return it, err
}

// Enqueue stores a new pending action together with the optimistic local
// versions of its set and of the sets that follow from it, atomically.
func (s *Store) Enqueue(ctx context.Context, it OutboxItem, local ...SetRow) (OutboxItem, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return it, err
	}
	defer tx.Rollback()
	it.CreatedAt = time.Now().Unix()
	it.Status = OutboxPending
	res, err := tx.ExecContext(ctx,
		`INSERT INTO outbox(created_at, kind, group_id, identifier, payload, actor_session, actor_name,
		   base_state, base_winner, status) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		it.CreatedAt, it.Kind, it.GroupID, it.Identifier, string(it.Payload), it.ActorSession, it.ActorName,
		it.BaseState, it.BaseWinner, it.Status)
	if err != nil {
		return it, err
	}
	if it.ID, err = res.LastInsertId(); err != nil {
		return it, err
	}
	for _, r := range local {
		if _, err := tx.ExecContext(ctx,
			`UPDATE sets SET state = ?, updated_at = ?, data = ? WHERE group_id = ? AND identifier = ?`,
			r.State, r.UpdatedAt, string(r.Data), r.GroupID, r.Identifier); err != nil {
			return it, err
		}
	}
	return it, tx.Commit()
}

// NextPending returns the oldest pending action, or ErrNotFound.
func (s *Store) NextPending(ctx context.Context) (OutboxItem, error) {
	it, err := scanOutbox(s.db.QueryRowContext(ctx,
		`SELECT `+outboxCols+` FROM outbox WHERE status = ? ORDER BY id LIMIT 1`, OutboxPending))
	if errors.Is(err, sql.ErrNoRows) {
		return it, ErrNotFound
	}
	return it, err
}

// OutboxByID returns one action, or ErrNotFound.
func (s *Store) OutboxByID(ctx context.Context, id int64) (OutboxItem, error) {
	it, err := scanOutbox(s.db.QueryRowContext(ctx, `SELECT `+outboxCols+` FROM outbox WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return it, ErrNotFound
	}
	return it, err
}

// SetOutboxStatus updates an action's status and error.
func (s *Store) SetOutboxStatus(ctx context.Context, id int64, status, lastError string) error {
	var doneAt any
	if status != OutboxPending {
		doneAt = time.Now().Unix()
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE outbox SET status = ?, last_error = ?, done_at = ?, attempts = attempts + (CASE WHEN ? = '' THEN 0 ELSE 1 END)
		 WHERE id = ?`, status, lastError, doneAt, lastError, id)
	return err
}

// ListOutbox returns open actions (pending, conflict, failed) plus the most
// recent finished ones, newest first.
func (s *Store) ListOutbox(ctx context.Context, recentDone int) ([]OutboxItem, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+outboxCols+` FROM outbox WHERE status IN (?, ?, ?)
		UNION ALL
		SELECT * FROM (SELECT `+outboxCols+` FROM outbox WHERE status IN (?, ?) ORDER BY id DESC LIMIT ?)
		ORDER BY id DESC`,
		OutboxPending, OutboxConflict, OutboxFailed, OutboxDone, OutboxCancelled, recentDone)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OutboxItem
	for rows.Next() {
		it, err := scanOutbox(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// OpenActionsFor returns unfinished (pending, conflict, failed) actions for a
// set, oldest first. Their local effect is kept until they are settled.
func (s *Store) OpenActionsFor(ctx context.Context, groupID, identifier string) ([]OutboxItem, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+outboxCols+` FROM outbox WHERE group_id = ? AND identifier = ? AND status IN (?, ?, ?) ORDER BY id`,
		groupID, identifier, OutboxPending, OutboxConflict, OutboxFailed)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OutboxItem
	for rows.Next() {
		it, err := scanOutbox(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// AuditEntry is one line of the audit log.
type AuditEntry struct {
	ID     int64           `json:"id"`
	At     int64           `json:"at"`
	Actor  string          `json:"actor"`
	Device string          `json:"device"`
	Action string          `json:"action"`
	Detail json.RawMessage `json:"detail"`
}

// Audit appends to the audit log.
func (s *Store) Audit(ctx context.Context, actor, device, action string, detail any) error {
	b, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO audit(at, actor, device, action, detail) VALUES(?, ?, ?, ?, ?)`,
		time.Now().Unix(), actor, device, action, string(b))
	return err
}

// ListAudit returns the newest audit entries.
func (s *Store) ListAudit(ctx context.Context, limit int) ([]AuditEntry, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, at, actor, device, action, detail FROM audit ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditEntry
	for rows.Next() {
		var e AuditEntry
		var d string
		if err := rows.Scan(&e.ID, &e.At, &e.Actor, &e.Device, &e.Action, &d); err != nil {
			return nil, err
		}
		e.Detail = json.RawMessage(d)
		out = append(out, e)
	}
	return out, rows.Err()
}

// SetOutboxPayload replaces an action's payload (conflict resolution).
func (s *Store) SetOutboxPayload(ctx context.Context, id int64, payload []byte) error {
	_, err := s.db.ExecContext(ctx, `UPDATE outbox SET payload = ? WHERE id = ?`, string(payload), id)
	return err
}

// GroupsWithOpenActions returns the phase groups that have unfinished actions.
func (s *Store) GroupsWithOpenActions(ctx context.Context) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT DISTINCT group_id FROM outbox WHERE status IN (?, ?, ?)`, OutboxPending, OutboxConflict, OutboxFailed)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var g string
		if err := rows.Scan(&g); err != nil {
			return nil, err
		}
		out[g] = true
	}
	return out, rows.Err()
}

// SetOutboxActor changes who an action is sent as (a TO taking over a
// player's report that start.gg refused).
func (s *Store) SetOutboxActor(ctx context.Context, id int64, session, name string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE outbox SET actor_session = ?, actor_name = ? WHERE id = ?`, session, name, id)
	return err
}
